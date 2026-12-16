package selfimprove

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clawbench/internal/model"
	core "clawbench/internal/selfimprove"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func useTempDataDir(t *testing.T) {
	t.Helper()
	old := model.DataDir
	model.DataDir = t.TempDir()
	t.Cleanup(func() { model.DataDir = old })
}

func TestServeStatus_WorksWhenDisabled(t *testing.T) {
	useTempDataDir(t)
	model.ConfigInstance.SelfImprove.Enabled = false
	req := httptest.NewRequest(http.MethodGet, "/api/self-improve/status", http.NoBody)
	w := httptest.NewRecorder()
	ServeStatus(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	var got core.Summary
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.False(t, got.Enabled)
}

func TestServeMemory_EditAndArchive(t *testing.T) {
	useTempDataDir(t)
	_, _, err := core.UpsertMemory(core.MemoryEntry{
		Scope:     core.ScopeProject,
		ProjectID: 4,
		Kind:      core.MemoryFact,
		Subject:   "产物目录",
		Content:   "产物必须叫 .clawbench-web/。",
		Sources:   []core.MemorySource{{SessionID: "s", MessageID: 1, Quote: "q", At: time.Now()}},
	}, time.Now())
	require.NoError(t, err)

	// List: global empty, project has the entry.
	req := httptest.NewRequest(http.MethodGet, "/api/self-improve/memory?project_id=4", http.NoBody)
	w := httptest.NewRecorder()
	ServeMemory(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	var list struct {
		Global  []core.MemoryEntry `json:"global"`
		Project []core.MemoryEntry `json:"project"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	assert.Empty(t, list.Global)
	require.Len(t, list.Project, 1)
	id := list.Project[0].ID

	// PATCH with no subject keeps the existing topic.
	req = httptest.NewRequest(http.MethodPatch, "/api/self-improve/memory/"+id+"?project_id=4",
		strings.NewReader(`{"content":"产物必须叫 .clawbench-web/，别用通用名。"}`))
	w = httptest.NewRecorder()
	ServeMemoryAction(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	got := memoryByID(t, core.ScopeProject, 4, id)
	assert.Equal(t, "产物目录", got.Subject)
	assert.Contains(t, got.Content, "别用通用名")

	// DELETE archives instead of purging.
	req = httptest.NewRequest(http.MethodDelete, "/api/self-improve/memory/"+id+"?project_id=4", http.NoBody)
	w = httptest.NewRecorder()
	ServeMemoryAction(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	assert.True(t, memoryByID(t, core.ScopeProject, 4, id).Archived())
}

func TestServeMemoryAction_UnknownIDIs404(t *testing.T) {
	useTempDataDir(t)
	req := httptest.NewRequest(http.MethodDelete, "/api/self-improve/memory/nope", http.NoBody)
	w := httptest.NewRecorder()
	ServeMemoryAction(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func memoryByID(t *testing.T, scope core.Scope, projectID int64, id string) core.MemoryEntry {
	t.Helper()
	list, err := core.ListMemory(scope, projectID)
	require.NoError(t, err)
	for _, e := range list {
		if e.ID == id {
			return e
		}
	}
	require.FailNow(t, "memory not found", id)
	return core.MemoryEntry{}
}

// ── POST /api/self-improve/sessions/{id}/summary ────────────────────────────

func TestServeSessionSummary_MethodAndPath(t *testing.T) {
	useTempDataDir(t)

	req := httptest.NewRequest(http.MethodGet, "/api/self-improve/sessions/s1/summary", http.NoBody)
	w := httptest.NewRecorder()
	ServeSessionSummary(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/sessions/s1", http.NoBody)
	w = httptest.NewRecorder()
	ServeSessionSummary(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// A session id that does not exist is 404, not a generic conflict: the button
// is on a session the user is looking at, so "gone" is a real possibility
// (deleted in another tab) and must not read as "the feature refused".
//
// The store lookup is swapped so this does not need a database; the assertion
// is on the exact code (a NotEqual(200) would have been satisfied by any
// failure, which is how this test passed while not testing 404 at all).
func TestServeSessionSummary_UnknownSessionIs404(t *testing.T) {
	useTempDataDir(t)
	stubSource(t)
	orig := sessionProjectID
	sessionProjectID = func(string) (int64, bool, error) { return 0, false, nil }
	t.Cleanup(func() { sessionProjectID = orig })

	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/sessions/nope/summary", http.NoBody)
	w := httptest.NewRecorder()
	ServeSessionSummary(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), "SessionNotFound")
}

// A session id that cannot name a session (slash, dot-segments, garbage) is
// refused before any query runs.
func TestServeSessionSummary_InvalidSessionIDIs404(t *testing.T) {
	useTempDataDir(t)
	stubSource(t)
	orig := sessionProjectID
	called := false
	sessionProjectID = func(string) (int64, bool, error) { called = true; return 1, true, nil }
	t.Cleanup(func() { sessionProjectID = orig })

	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/sessions/../etc/summary", http.NoBody)
	w := httptest.NewRecorder()
	ServeSessionSummary(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.False(t, called, "an impossible id must not reach the query")
}

// emptySource is the smallest SessionSource that lets the handler get past the
// "database is not ready" guard without installing a real database reader.
type emptySource struct{}

func (emptySource) ListPending(int64, int) ([]core.SourceSession, error) { return nil, nil }
func (emptySource) Counts(int64) (core.WorkCounts, error)                { return core.WorkCounts{}, nil }
func (emptySource) ReadMessages(string) ([]core.SourceMessage, error)    { return nil, nil }
func (emptySource) RecordImprovement(core.SessionImprovement) error      { return nil }

// stubSource installs emptySource for one test and restores the real one (nil)
// afterwards, so no other case in this package inherits it.
func stubSource(t *testing.T) {
	t.Helper()
	core.SetSessionSource(emptySource{})
	t.Cleanup(func() { core.SetSessionSource(nil) })
}
