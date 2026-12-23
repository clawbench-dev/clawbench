package terminal

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/plugins"
	"clawbench/internal/quickaccess"
	"clawbench/internal/terminal"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// decodeRespJSON is already defined in testutil_test.go but we need json for QuickCommand
var _ = json.Marshal // ensure json is used

func TestTerminalStatusRouteRequiresAuth(t *testing.T) {
	origToken := model.SessionToken
	origMgr := GetTerminalManager()
	t.Cleanup(func() {
		model.SessionToken = origToken
		SetTerminalManager(origMgr)
	})

	model.SessionToken = "test-token"
	model.CookieToken = "test-token"
	SetTerminalManager(nil)

	mux := http.NewServeMux()
	// 路由由插件自己挂（MountTerminalRoutes），鉴权由 Mount.Auth 套上。
	// 这条测试验证的正是"terminal 的接口都是经 Auth 注册的"——直接构造
	// Mount 比走 handler 的 RegisterRoutes 更贴近现在的装配方式。
	MountTerminalRoutes(plugins.Mount{
		Auth: func(pattern string, h http.HandlerFunc) {
			mux.HandleFunc(pattern, middleware.Auth(h))
		},
		Public: func(pattern string, h http.HandlerFunc) { mux.HandleFunc(pattern, h) },
	})

	req := httptest.NewRequest(http.MethodGet, "/api/terminal/status", http.NoBody)
	req.RemoteAddr = "203.0.113.10:12345"
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected terminal status to require auth, got status %d body %s", w.Code, w.Body.String())
	}
}

func TestTerminalWebSocketRejectsInvalidCwdBeforeUpgrade(t *testing.T) {
	origMgr := GetTerminalManager()
	t.Cleanup(func() {
		curMgr := GetTerminalManager()
		if curMgr != nil && curMgr != origMgr {
			curMgr.Close()
		}
		SetTerminalManager(origMgr)
	})

	projectDir := t.TempDir()
	SetTerminalManager(terminal.NewManager(model.TerminalConfig{
		Enabled:      true,
		IdleTimeout:  "1m",
		BufferLines:  100,
		MaxLineBytes: 65536,
		MaxBufferMB:  4,
	}, 20000))

	req := httptest.NewRequest(http.MethodGet, "/api/terminal/ws?cwd=../../etc", http.NoBody)
	withProjectCookie(req, projectDir)
	w := callHandler(TerminalWebSocket, req)

	if w.Code != http.StatusForbidden {
		t.Fatalf("expected invalid cwd to be rejected before websocket upgrade, got status %d body %s", w.Code, w.Body.String())
	}
}

// The file manager can browse project-external directories and offers "open
// terminal here" there, so an ABSOLUTE cwd is a legitimate target. It must be
// accepted (the handler used to route it through model.ValidatePath, which
// JOINS — "/tmp" became "<project>/tmp" and the terminal opened in the wrong
// place). A cwd outside every configured root is still rejected.
func TestTerminalWebSocketCwdAcceptsAbsoluteInsideRoots(t *testing.T) {
	origMgr := GetTerminalManager()
	t.Cleanup(func() {
		curMgr := GetTerminalManager()
		if curMgr != nil && curMgr != origMgr {
			curMgr.Close()
		}
		SetTerminalManager(origMgr)
	})

	// Pin the roots so the assertion is explicit about what "inside a configured
	// root" means. A real absolute path under the root is used rather than a
	// POSIX literal like "/tmp": filepath.IsAbs("/tmp") is false on Windows, so
	// that literal would take the relative branch and never exercise the
	// absolute-cwd handling this test is about.
	rootDir := t.TempDir()
	absCwd := filepath.Join(rootDir, "sub")
	require.NoError(t, os.MkdirAll(absCwd, 0o755))
	origRoots := model.RootPaths
	model.RootPaths = []string{rootDir}
	t.Cleanup(func() { model.RootPaths = origRoots })

	projectDir := t.TempDir()
	SetTerminalManager(terminal.NewManager(model.TerminalConfig{
		Enabled:      true,
		IdleTimeout:  "1m",
		BufferLines:  100,
		MaxLineBytes: 65536,
		MaxBufferMB:  4,
	}, 20000))

	// The cwd validation happens before the WebSocket upgrade, so an accepted
	// path proceeds to the handshake and fails there (not with 403).
	req := httptest.NewRequest(http.MethodGet, "/api/terminal/ws?cwd="+url.QueryEscape(absCwd), http.NoBody)
	withProjectCookie(req, projectDir)
	w := callHandler(TerminalWebSocket, req)

	if w.Code == http.StatusForbidden {
		t.Fatalf("absolute cwd inside a configured root must not be rejected as invalid, got 403 body %s", w.Body.String())
	}
}

func TestTerminalWebSocketCwdRejectsAbsoluteOutsideRoots(t *testing.T) {
	origMgr := GetTerminalManager()
	t.Cleanup(func() {
		curMgr := GetTerminalManager()
		if curMgr != nil && curMgr != origMgr {
			curMgr.Close()
		}
		SetTerminalManager(origMgr)
	})

	projectDir := t.TempDir()
	// Narrow the roots so a path outside them is unambiguous.
	origRoots := model.RootPaths
	model.RootPaths = []string{projectDir}
	t.Cleanup(func() { model.RootPaths = origRoots })

	SetTerminalManager(terminal.NewManager(model.TerminalConfig{
		Enabled:      true,
		IdleTimeout:  "1m",
		BufferLines:  100,
		MaxLineBytes: 65536,
		MaxBufferMB:  4,
	}, 20000))

	outside := t.TempDir()
	req := httptest.NewRequest(http.MethodGet, "/api/terminal/ws?cwd="+outside, http.NoBody)
	withProjectCookie(req, projectDir)
	w := callHandler(TerminalWebSocket, req)

	if w.Code != http.StatusForbidden {
		t.Fatalf("absolute cwd outside every root must be rejected, got status %d body %s", w.Code, w.Body.String())
	}
}

// ---------- TerminalStatus ----------

// A disabled terminal has no Manager at all: the feature being off means the
// plugin never calls Start, so there is nothing to ask.
//
// The two capability fields must still report the REAL platform answers. The
// settings switch greys itself out on platform_supported === false, so
// hard-coding false here made "switched off" indistinguishable from "this OS
// cannot run a terminal": turning the terminal off left the switch "enabled but
// unsupported" and the dock tab gone until a page reload. Only `enabled` is
// false — that is the one fact a missing manager actually proves.
func TestTerminalStatus_NilManager(t *testing.T) {
	origMgr := GetTerminalManager()
	t.Cleanup(func() { SetTerminalManager(origMgr) })
	SetTerminalManager(nil)

	req := newRequest(t, http.MethodGet, "/api/terminal/status", nil)
	w := callHandler(TerminalStatus, req)
	assertOK(t, w)

	var result map[string]any
	decodeRespJSON(t, w.Body, &result)
	assert.Equal(t, false, result["enabled"])
	assert.Equal(t, terminal.PlatformSupported(), result["platform_supported"],
		"platform capability must come from the platform, not from 'no manager'")
	assert.Equal(t, terminal.CwdProbeSupported(), result["cwd_probe_supported"])
}

func TestTerminalStatus_AllSessions(t *testing.T) {
	origMgr := GetTerminalManager()
	t.Cleanup(func() {
		curMgr := GetTerminalManager()
		if curMgr != nil && curMgr != origMgr {
			curMgr.Close()
		}
		SetTerminalManager(origMgr)
	})

	SetTerminalManager(terminal.NewManager(model.TerminalConfig{
		Enabled:      true,
		IdleTimeout:  "1m",
		BufferLines:  100,
		MaxLineBytes: 65536,
		MaxBufferMB:  4,
	}, 20000))

	req := newRequest(t, http.MethodGet, "/api/terminal/status", nil)
	w := callHandler(TerminalStatus, req)
	assertOK(t, w)

	var result map[string]any
	decodeRespJSON(t, w.Body, &result)
	assert.Equal(t, true, result["enabled"])
	// platform_supported mirrors runtimeGOOS != "windows" — on Linux test machines it's true
	assert.Contains(t, result, "platform_supported")
	// cwd_probe_supported mirrors the /proc-based live-cwd probe (Linux/Android only).
	// It is a SERVER-side capability: the browser may run on macOS while the server
	// runs on Linux, so the frontend must not infer it from navigator.userAgent.
	assert.Equal(t, terminal.CwdProbeSupported(), result["cwd_probe_supported"])
	// No active sessions — AllSessionStatus returns nil slice which marshals to null
	_, ok := result["sessions"]
	assert.True(t, ok, "sessions field should be present")
	// session_count should be present in the response
	_, ok = result["session_count"]
	assert.True(t, ok, "session_count field should be present")
}

func TestTerminalStatus_WithSessionID(t *testing.T) {
	origMgr := GetTerminalManager()
	t.Cleanup(func() {
		curMgr := GetTerminalManager()
		if curMgr != nil && curMgr != origMgr {
			curMgr.Close()
		}
		SetTerminalManager(origMgr)
	})

	SetTerminalManager(terminal.NewManager(model.TerminalConfig{
		Enabled:      true,
		IdleTimeout:  "1m",
		BufferLines:  100,
		MaxLineBytes: 65536,
		MaxBufferMB:  4,
	}, 20000))

	req := newRequest(t, http.MethodGet, "/api/terminal/status?session=missing-session", nil)
	w := callHandler(TerminalStatus, req)
	assertOK(t, w)

	var result map[string]any
	decodeRespJSON(t, w.Body, &result)
	assert.Equal(t, true, result["enabled"])
	assert.Equal(t, false, result["hasSession"])
	assert.Equal(t, "missing-session", result["sessionId"])
	assert.Equal(t, "", result["cwd"])
	assert.Equal(t, false, result["running"])
	// The probe capability is reported even when the session does not exist —
	// it describes the platform, not the session.
	assert.Equal(t, terminal.CwdProbeSupported(), result["cwd_probe_supported"])
}

// ---------- TerminalClose ----------

func TestTerminalClose_NilManager(t *testing.T) {
	origMgr := GetTerminalManager()
	t.Cleanup(func() { SetTerminalManager(origMgr) })
	SetTerminalManager(nil)

	req := newRequest(t, http.MethodPost, "/api/terminal/close", nil)
	w := callHandler(TerminalClose, req)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestTerminalClose_DisabledManager(t *testing.T) {
	origMgr := GetTerminalManager()
	t.Cleanup(func() {
		curMgr := GetTerminalManager()
		if curMgr != nil && curMgr != origMgr {
			curMgr.Close()
		}
		SetTerminalManager(origMgr)
	})

	SetTerminalManager(terminal.NewManager(model.TerminalConfig{
		Enabled: false,
	}, 20000))

	req := newRequest(t, http.MethodPost, "/api/terminal/close", nil)
	w := callHandler(TerminalClose, req)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

func TestTerminalClose_AllSessions(t *testing.T) {
	origMgr := GetTerminalManager()
	t.Cleanup(func() {
		curMgr := GetTerminalManager()
		if curMgr != nil && curMgr != origMgr {
			curMgr.Close()
		}
		SetTerminalManager(origMgr)
	})

	SetTerminalManager(terminal.NewManager(model.TerminalConfig{
		Enabled:      true,
		IdleTimeout:  "1m",
		BufferLines:  100,
		MaxLineBytes: 65536,
		MaxBufferMB:  4,
	}, 20000))

	req := newRequest(t, http.MethodPost, "/api/terminal/close", nil)
	w := callHandler(TerminalClose, req)
	assertOK(t, w)

	var result map[string]any
	decodeRespJSON(t, w.Body, &result)
	assert.Equal(t, true, result["success"])
}

// ---------- ServeQuickCommands ----------

func TestServeQuickCommands_ListEmpty(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/terminal/quick-commands", nil)
	w := callHandler(ServeQuickCommands, req)
	assertOK(t, w)

	var items []quickaccess.QuickCommand
	decodeRespJSON(t, w.Body, &items)
	assert.NotNil(t, items, "should return empty array, not nil")
	assert.Empty(t, items)
}

func TestServeQuickCommands_Create(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	body := map[string]any{
		"label":        "Build",
		"command":      "go build ./...",
		"hidden":       false,
		"auto_execute": false,
	}
	req := newRequest(t, http.MethodPost, "/api/terminal/quick-commands", body)
	w := callHandler(ServeQuickCommands, req)
	assert.Equal(t, http.StatusCreated, w.Code)

	var result map[string]any
	decodeRespJSON(t, w.Body, &result)
	assert.Equal(t, "Build", result["label"])
	assert.Equal(t, "go build ./...", result["command"])
}

func TestServeQuickCommands_CreateValidation(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	tests := []struct {
		name string
		body map[string]any
	}{
		{"empty label", map[string]any{"label": "", "command": "cmd"}},
		{"empty command", map[string]any{"label": "Test", "command": ""}},
		{"label too long", map[string]any{"label": string(make([]byte, 101)), "command": "cmd"}},
		{"command too long", map[string]any{"label": "Test", "command": string(make([]byte, 4097))}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := newRequest(t, http.MethodPost, "/api/terminal/quick-commands", tt.body)
			w := callHandler(ServeQuickCommands, req)
			assert.Equal(t, http.StatusBadRequest, w.Code)
		})
	}
}

func TestServeQuickCommands_ListWithItems(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	_, err := quickaccess.AddQuickCommand("Build", "go build ./...", false, false, "")
	require.NoError(t, err)
	_, err = quickaccess.AddQuickCommand("Test", "go test ./...", false, true, "")
	require.NoError(t, err)

	req := newRequest(t, http.MethodGet, "/api/terminal/quick-commands", nil)
	w := callHandler(ServeQuickCommands, req)
	assertOK(t, w)

	var items []quickaccess.QuickCommand
	decodeRespJSON(t, w.Body, &items)
	assert.Len(t, items, 2)
}

func TestServeQuickCommands_MethodNotAllowed(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodDelete, "/api/terminal/quick-commands", nil)
	w := callHandler(ServeQuickCommands, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// ---------- ServeQuickCommands project scoping ----------

func TestServeQuickCommands_ListFiltersByProjectCookie(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	_, _ = quickaccess.AddQuickCommand("全局", "g", false, false, "")
	_, _ = quickaccess.AddQuickCommand("项目A", "a", false, false, "/proj/a")

	req := newRequest(t, http.MethodGet, "/api/terminal/quick-commands", nil)
	w := callHandler(ServeQuickCommands, req)
	assertOK(t, w)
	var global []quickaccess.QuickCommand
	decodeRespJSON(t, w.Body, &global)
	assert.Len(t, global, 1)
	assert.Equal(t, "全局", global[0].Label)

	req = withProjectCookie(newRequest(t, http.MethodGet, "/api/terminal/quick-commands", nil), "/proj/a")
	w = callHandler(ServeQuickCommands, req)
	assertOK(t, w)
	var proj []quickaccess.QuickCommand
	decodeRespJSON(t, w.Body, &proj)
	assert.Len(t, proj, 2)
}

func TestServeQuickCommands_CreateProjectOnlyRequiresCookie(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	body := map[string]any{"label": "项目", "command": "cmd", "project_only": true}
	req := newRequest(t, http.MethodPost, "/api/terminal/quick-commands", body)
	w := callHandler(ServeQuickCommands, req)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestServeQuickCommands_CreateProjectOnlyWithCookie(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	body := map[string]any{"label": "项目", "command": "cmd", "project_only": true}
	req := withProjectCookie(newRequest(t, http.MethodPost, "/api/terminal/quick-commands", body), "/proj/y")
	w := callHandler(ServeQuickCommands, req)
	assert.Equal(t, http.StatusCreated, w.Code)

	global, _ := quickaccess.GetQuickCommands("")
	assert.Len(t, global, 0)
	proj, _ := quickaccess.GetQuickCommands("/proj/y")
	assert.Len(t, proj, 1)
	assert.True(t, proj[0].ProjectOnly)
}

// ---------- ServeQuickCommandByID ----------

func TestServeQuickCommandByID_Update(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	id, err := quickaccess.AddQuickCommand("Old", "old cmd", false, false, "")
	require.NoError(t, err)

	body := map[string]any{
		"label":        "New",
		"command":      "new cmd",
		"hidden":       true,
		"auto_execute": true,
	}
	req := newRequest(t, http.MethodPut, "/api/terminal/quick-commands/"+fmt.Sprint(id), body)
	w := callHandler(ServeQuickCommandByID, req)
	assertOK(t, w)
}

func TestServeQuickCommandByID_Delete(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	id, err := quickaccess.AddQuickCommand("Delete", "rm -rf /", false, false, "")
	require.NoError(t, err)

	req := newRequest(t, http.MethodDelete, "/api/terminal/quick-commands/"+fmt.Sprint(id), nil)
	w := callHandler(ServeQuickCommandByID, req)
	assertOK(t, w)
}

func TestServeQuickCommandByID_UpdateProjectOnlyWithoutCookie(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	id, _ := quickaccess.AddQuickCommand("Old", "old", false, false, "")

	body := map[string]any{"label": "项目", "command": "cmd", "project_only": true}
	req := newRequest(t, http.MethodPut, "/api/terminal/quick-commands/"+fmt.Sprint(id), body)
	w := callHandler(ServeQuickCommandByID, req)
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestServeQuickCommandByID_UpdateProjectOnlyWithCookie(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	id, _ := quickaccess.AddQuickCommand("Old", "old", false, false, "")

	body := map[string]any{"label": "项目", "command": "cmd", "project_only": true}
	req := withProjectCookie(newRequest(t, http.MethodPut, "/api/terminal/quick-commands/"+fmt.Sprint(id), body), "/proj/w")
	w := callHandler(ServeQuickCommandByID, req)
	assertOK(t, w)

	global, _ := quickaccess.GetQuickCommands("")
	assert.Len(t, global, 0)
	proj, _ := quickaccess.GetQuickCommands("/proj/w")
	assert.Len(t, proj, 1)
	assert.True(t, proj[0].ProjectOnly)
}

func TestServeQuickCommandByID_InvalidID(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPut, "/api/terminal/quick-commands/notanumber", map[string]any{"label": "X", "command": "Y"})
	w := callHandler(ServeQuickCommandByID, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeQuickCommandByID_MethodNotAllowed(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/terminal/quick-commands/1", nil)
	w := callHandler(ServeQuickCommandByID, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// ---------- GetTerminalManager / SetTerminalManager concurrent access ----------

func TestGetTerminalManager_ConcurrentAccess(t *testing.T) {
	origMgr := GetTerminalManager()
	t.Cleanup(func() { SetTerminalManager(origMgr) })

	// Create a test manager
	mgr := terminal.NewManager(model.TerminalConfig{
		Enabled:      true,
		IdleTimeout:  "1m",
		BufferLines:  100,
		MaxLineBytes: 65536,
		MaxBufferMB:  4,
	}, 20000)
	t.Cleanup(func() { mgr.Close() })

	done := make(chan struct{})

	// Concurrent setter goroutine
	go func() {
		defer func() { done <- struct{}{} }()
		for range 100 {
			SetTerminalManager(mgr)
		}
	}()

	// Concurrent reader goroutine
	go func() {
		defer func() { done <- struct{}{} }()
		for range 100 {
			_ = GetTerminalManager()
		}
	}()

	// Wait for both goroutines to finish (no data race = test passes under -race)
	<-done
	<-done

	// Verify we can still get a valid manager after concurrent access
	result := GetTerminalManager()
	assert.NotNil(t, result)
}

// ---------- ServeTerminalHistory ----------

func TestServeTerminalHistory_ListEmpty(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/terminal/history", nil)
	w := callHandler(ServeTerminalHistory, req)
	assertOK(t, w)

	var items []terminal.TerminalCommand
	decodeRespJSON(t, w.Body, &items)
	assert.NotNil(t, items, "should return empty array, not nil")
	assert.Empty(t, items)
}

func TestServeTerminalHistory_ListAfterRecord(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	_, err := terminal.RecordTerminalCommand("git status", "")
	require.NoError(t, err)

	req := newRequest(t, http.MethodGet, "/api/terminal/history", nil)
	w := callHandler(ServeTerminalHistory, req)
	assertOK(t, w)

	var items []terminal.TerminalCommand
	decodeRespJSON(t, w.Body, &items)
	require.Len(t, items, 1)
	assert.Equal(t, "git status", items[0].Command)
	assert.Equal(t, 1, items[0].UseCount)
}

func TestServeTerminalHistory_SearchQuery(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	_, err := terminal.RecordTerminalCommand("git status", "")
	require.NoError(t, err)
	_, err = terminal.RecordTerminalCommand("ls -la", "")
	require.NoError(t, err)

	req := newRequest(t, http.MethodGet, "/api/terminal/history?q=git", nil)
	w := callHandler(ServeTerminalHistory, req)
	assertOK(t, w)

	var items []terminal.TerminalCommand
	decodeRespJSON(t, w.Body, &items)
	require.Len(t, items, 1)
	assert.Equal(t, "git status", items[0].Command)
}

func TestServeTerminalHistory_Clear(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	_, err := terminal.RecordTerminalCommand("git status", "")
	require.NoError(t, err)

	req := newRequest(t, http.MethodDelete, "/api/terminal/history", nil)
	w := callHandler(ServeTerminalHistory, req)
	assertOK(t, w)

	items, err := terminal.ListTerminalCommands("", "", 10)
	require.NoError(t, err)
	assert.Empty(t, items)
}

func TestServeTerminalHistory_MethodNotAllowed(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodPut, "/api/terminal/history", nil)
	w := callHandler(ServeTerminalHistory, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestServeTerminalHistoryByID_Delete(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	_, err := terminal.RecordTerminalCommand("git status", "")
	require.NoError(t, err)
	items, err := terminal.ListTerminalCommands("", "", 10)
	require.NoError(t, err)
	require.Len(t, items, 1)

	req := newRequest(t, http.MethodDelete, fmt.Sprintf("/api/terminal/history/%d", items[0].ID), nil)
	w := callHandler(ServeTerminalHistoryByID, req)
	assertOK(t, w)

	items, err = terminal.ListTerminalCommands("", "", 10)
	require.NoError(t, err)
	assert.Empty(t, items)
}

func TestServeTerminalHistoryByID_InvalidID(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodDelete, "/api/terminal/history/not-a-number", nil)
	w := callHandler(ServeTerminalHistoryByID, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServeTerminalHistoryByID_Sync(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	// Point every history source at files we control rather than whatever this
	// machine's real shell history happens to contain. ShellHistoryFiles honors
	// $HISTFILE on every platform and visits HOME's files as well, so both are
	// redirected: $HISTFILE alone would still import the real ~/.bash_history,
	// and $HOME alone imports nothing on Windows (os.UserHomeDir reads
	// USERPROFILE there).
	home := t.TempDir()
	historyFile := filepath.Join(home, "synced-history")
	require.NoError(t, os.WriteFile(historyFile, []byte("git status\nls -la\n"), 0o600))
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "xdg"))
	t.Setenv("HISTFILE", historyFile)

	req := newRequest(t, http.MethodPost, "/api/terminal/history/sync", nil)
	w := callHandler(ServeTerminalHistoryByID, req)
	assertOK(t, w)

	var result map[string]any
	decodeRespJSON(t, w.Body, &result)
	assert.Equal(t, float64(2), result["added"], "both lines of the controlled history file must be imported")

	items, err := terminal.ListTerminalCommands("", "", 10)
	require.NoError(t, err)
	assert.Len(t, items, 2)
}

func TestServeTerminalHistoryByID_SyncRejectsGet(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/api/terminal/history/sync", nil)
	w := callHandler(ServeTerminalHistoryByID, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}
