package wechat

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/push/common"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestMonitor_ExpiredStopsPromptly is the guard on the -14 handling.
//
// The iLink SDK's Monitor sleeps for a full hour after a -14 before retrying,
// which would leave a silently dead bot with no visible cause. The manager
// cancels its own context instead, so the loop exits immediately, the expired
// state becomes visible, and Push* stops attempting sends with a dead token.
func TestMonitor_ExpiredStopsPromptly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ret": 0, "errcode": -14, "errmsg": "session expired"})
	}))
	defer srv.Close()

	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{}

	mgr := NewManager(&model.WeChatConfig{BotToken: "tok", BaseURL: srv.URL})
	SetManager(mgr)
	defer SetManager(nil)

	start := time.Now()
	require.NoError(t, mgr.Start())

	// The whole point: this must finish in seconds, not after the SDK's 1-hour
	// sleep. A 30-second budget is generous and still fails loudly if the
	// cancellation is ever removed.
	//
	// Note the started flag is NOT asserted right after Start(): the monitor
	// goroutine can already have hit -14 and retired before this test gets a
	// turn (it did on Windows CI), so that assertion measured goroutine
	// scheduling, not the behavior. Waiting for it to go down is what the
	// guard is about.
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if !mgr.isStarted() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	elapsed := time.Since(start)
	require.False(t, mgr.isStarted(), "the monitor must retire after -14 (took %s)", elapsed)
	assert.Less(t, elapsed, 10*time.Second, "the -14 path must not wait for the SDK's 1-hour sleep")

	st := mgr.Status()
	assert.Equal(t, "expired", st.State, "the UI must be able to tell the user to re-scan")
	assert.Contains(t, st.LastError, "-14")
}

// TestMonitor_PersistsSyncBuf verifies the cursor is written when the server
// hands one back, so a restart resumes instead of replaying the backlog.
func TestMonitor_PersistsSyncBuf(t *testing.T) {
	dir := t.TempDir()
	origDataDir := model.DataDir
	model.DataDir = dir
	defer func() { model.DataDir = origDataDir }()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ret":             0,
			"get_updates_buf": "cursor-42",
			"msgs":            []any{},
		})
	}))
	defer srv.Close()

	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{}

	mgr := NewManager(&model.WeChatConfig{BotToken: "tok", BaseURL: srv.URL})
	SetManager(mgr)
	defer SetManager(nil)

	require.NoError(t, mgr.Start())

	// The cursor must become readable with the value the server handed back.
	//
	// Poll rather than sample once: the mock answers instantly, so the monitor
	// publishes the cursor many times a second, and on Windows a publish that
	// lands while the file is open for reading makes that read fail (the
	// replace is not one atomic step there). Retrying observes the same
	// guarantee without depending on where in that window the sample falls.
	require.Eventually(t, func() bool { return loadSyncBuf("") == "cursor-42" },
		5*time.Second, 10*time.Millisecond,
		"the cursor must be persisted so a restart resumes instead of replaying the backlog")
	mgr.Stop()
}

// TestMonitor_DispatchesInbound proves the handler is wired to the loop.
func TestMonitor_DispatchesInbound(t *testing.T) {
	dir := t.TempDir()
	origDataDir := model.DataDir
	model.DataDir = dir
	defer func() { model.DataDir = origDataDir }()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ret": 0,
			"msgs": []any{map[string]any{
				"message_type":  1,
				"from_user_id":  "u1",
				"context_token": "ctx-1",
				"item_list": []any{map[string]any{
					"type":      4, // file: unsupported path, so no session is needed
					"file_item": map[string]any{},
				}},
			}},
		})
	}))
	defer srv.Close()

	origDB := db
	defer func() { db = origDB }()
	mock := &mockDB{}
	db = mock

	mgr := NewManager(&model.WeChatConfig{BotToken: "tok", BaseURL: srv.URL})
	SetManager(mgr)
	defer SetManager(nil)

	require.NoError(t, mgr.Start())

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if mock.tokenFor("u1") == "ctx-1" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	assert.Equal(t, "ctx-1", mock.tokenFor("u1"), "the inbound handler must run and persist the token")
	mgr.Stop()
}

var _ common.ConnectedClientChecker = (*mockClientChecker)(nil)

// TestMonitor_StopLeavesNoTempFiles pins the observable half of the Stop-join
// guarantee: saveSyncBuf writes a `.tmp` sibling and renames it, and Stop waits
// for the monitor goroutine so no half-written file is left behind when Stop
// returns. Whether the join itself is exercised depends on how far a poll cycle
// gets before the cancel lands (the SDK offers no seam to park OnBufUpdate), so
// this pins only the invariant, not the race that motivated the join.
func TestMonitor_StopLeavesNoTempFiles(t *testing.T) {
	dir := t.TempDir()
	origDataDir := model.DataDir
	model.DataDir = dir
	defer func() { model.DataDir = origDataDir }()

	var n atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ret":             0,
			"get_updates_buf": fmt.Sprintf("cursor-%d", n.Add(1)),
			"msgs":            []any{},
		})
	}))
	defer srv.Close()

	origDB := db
	defer func() { db = origDB }()
	db = &mockDB{}

	mgr := NewManager(&model.WeChatConfig{BotToken: "tok", BaseURL: srv.URL})
	SetManager(mgr)
	defer SetManager(nil)

	require.NoError(t, mgr.Start())
	require.Eventually(t, func() bool { return loadSyncBuf("") != "" },
		5*time.Second, 5*time.Millisecond, "the monitor must write a cursor before Stop")

	mgr.Stop()
	assertNoTempLeftovers(t, filepath.Dir(syncBufPath("")))
}

// assertNoTempLeftovers fails if saveSyncBuf's intermediate file is present.
func assertNoTempLeftovers(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return
	}
	require.NoError(t, err)
	for _, e := range entries {
		assert.False(t, strings.HasSuffix(e.Name(), ".tmp"),
			"a cursor write was still in flight when Stop returned: %s", e.Name())
	}
}
