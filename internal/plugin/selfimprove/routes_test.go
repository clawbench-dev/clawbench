package selfimprove

import (
	"bytes"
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

func TestServeSuggestions_FiltersByStatus(t *testing.T) {
	useTempDataDir(t)
	now := time.Now()
	require.NoError(t, core.SaveSuggestion(core.Suggestion{
		ID: "a", ProjectID: 3, Status: core.StatusPending, CreatedAt: now,
	}))
	require.NoError(t, core.SaveSuggestion(core.Suggestion{
		ID: "b", ProjectID: 3, Status: core.StatusRejected, CreatedAt: now,
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/self-improve/suggestions?status=pending&project_id=3", http.NoBody)
	w := httptest.NewRecorder()
	ServeSuggestions(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	var body struct {
		Items []core.Suggestion `json:"items"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Len(t, body.Items, 1)
	assert.Equal(t, "a", body.Items[0].ID)
}

func TestServeSuggestionAction_Decide(t *testing.T) {
	useTempDataDir(t)
	require.NoError(t, core.SaveSuggestion(core.Suggestion{
		ID: "sg-1", ProjectID: 0, Status: core.StatusPending, CreatedAt: time.Now(),
	}))
	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/suggestions/sg-1/decision",
		strings.NewReader(`{"decision":"accept"}`))
	w := httptest.NewRecorder()
	ServeSuggestionAction(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	got, ok, err := core.GetSuggestion("sg-1")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, core.StatusAgreed, got.Status)
}

func TestServeSuggestionAction_RejectsUnknownDecision(t *testing.T) {
	useTempDataDir(t)
	require.NoError(t, core.SaveSuggestion(core.Suggestion{
		ID: "sg-2", Status: core.StatusPending, CreatedAt: time.Now(),
	}))
	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/suggestions/sg-2/decision",
		strings.NewReader(`{"decision":"approve"}`))
	w := httptest.NewRecorder()
	ServeSuggestionAction(w, req)
	assert.Equal(t, http.StatusConflict, w.Code)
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

func TestServeHistory_Revert(t *testing.T) {
	useTempDataDir(t)
	_, err := core.CreateManagedSkill(core.ScopeGlobal, 0, "dev", "开发约定", "## 测试\n\n- 新规则")
	require.NoError(t, err)
	first, err := core.Snapshot(core.ScopeGlobal, 0, "dev", "## 测试\n\n- 旧规则", "最初创建", "initial", "")
	require.NoError(t, err)

	body, _ := json.Marshal(map[string]any{"skill": "dev", "version": first.ID})
	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/history/revert", strings.NewReader(string(body)))
	w := httptest.NewRecorder()
	ServeHistoryAction(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	_, content, err := core.ReadManagedSkill(core.ScopeGlobal, 0, "dev")
	require.NoError(t, err)
	assert.Contains(t, content, "- 旧规则")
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

func TestServeMemoryCheckup_ReportsLiveEntries(t *testing.T) {
	useTempDataDir(t)
	save := func(scope core.Scope, pid int64, subject string) {
		_, _, err := core.UpsertMemory(core.MemoryEntry{
			Scope: scope, ProjectID: pid, Kind: core.MemoryFact, Subject: subject,
			Content: subject + " 的说明。",
			Sources: []core.MemorySource{{SessionID: "s", MessageID: 1, Quote: "q", At: time.Now()}},
		}, time.Now())
		require.NoError(t, err)
	}
	save(core.ScopeGlobal, 0, "全局约定")
	save(core.ScopeProject, 9, "项目约定")

	req := httptest.NewRequest(http.MethodGet, "/api/self-improve/memory/checkup?project_id=9", http.NoBody)
	w := httptest.NewRecorder()
	ServeMemoryCheckup(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	var rep core.Checkup
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rep))
	assert.False(t, rep.At.IsZero())
	assert.Equal(t, 1, rep.Global.Live)
	assert.Equal(t, 1, rep.Project.Live)
	// Empty hint slices must be [] on the wire, not null.
	assert.NotContains(t, w.Body.String(), `"stale":null`)
	assert.NotContains(t, w.Body.String(), `"mergeHints":null`)
}

func TestServeMemoryHistory_ListReadRevert(t *testing.T) {
	useTempDataDir(t)
	// Two snapshots: the first is taken by Upsert's pre-write snapshot (empty
	// list), the second by a manual edit's pre-write snapshot.
	_, _, err := core.UpsertMemory(core.MemoryEntry{
		Scope: core.ScopeGlobal, Kind: core.MemoryFact, Subject: "产物目录",
		Content: "产物必须叫 .clawbench-web/。",
		Sources: []core.MemorySource{{SessionID: "s", MessageID: 1, Quote: "q", At: time.Now()}},
	}, time.Now())
	require.NoError(t, err)
	list, err := core.ListMemory(core.ScopeGlobal, 0)
	require.NoError(t, err)
	require.Len(t, list, 1)
	id := list[0].ID
	_, err = core.EditMemory(core.ScopeGlobal, 0, id, "产物目录", "改过的内容。", time.Now().Add(time.Second))
	require.NoError(t, err)

	// List: one group for global, versions present, newest first.
	req := httptest.NewRequest(http.MethodGet, "/api/self-improve/memory/history", http.NoBody)
	w := httptest.NewRecorder()
	ServeMemoryHistory(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	var hist struct {
		Memories []memoryHistoryGroup `json:"memories"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &hist))
	require.Len(t, hist.Memories, 1)
	assert.Equal(t, core.ScopeGlobal, hist.Memories[0].Scope)
	require.NotEmpty(t, hist.Memories[0].Versions)
	newest := hist.Memories[0].Versions[0]
	assert.True(t, newest.Current, "the newest snapshot is the current state")
	// The oldest snapshot is the state right after the first write, i.e. the
	// content the edit replaced.
	oldest := hist.Memories[0].Versions[len(hist.Memories[0].Versions)-1]

	req = httptest.NewRequest(http.MethodGet, "/api/self-improve/memory/history/"+oldest.ID+"?scope=global", http.NoBody)
	w = httptest.NewRecorder()
	ServeMemoryHistoryAction(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	var detail struct {
		Entries []core.MemoryEntry `json:"entries"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &detail))
	require.Len(t, detail.Entries, 1)
	assert.Contains(t, detail.Entries[0].Content, ".clawbench-web")

	// Revert to that version: the edited content is gone.
	body, _ := json.Marshal(map[string]any{"scope": "global", "version": oldest.ID})
	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/history/revert", bytes.NewReader(body))
	w = httptest.NewRecorder()
	ServeMemoryHistoryAction(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, `{"reverted":true}`, w.Body.String())
	list, err = core.ListMemory(core.ScopeGlobal, 0)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Contains(t, list[0].Content, ".clawbench-web")
	assert.NotContains(t, list[0].Content, "改过的内容")
}

func TestServeMemoryHistory_UnknownVersionIs404(t *testing.T) {
	useTempDataDir(t)
	req := httptest.NewRequest(http.MethodGet, "/api/self-improve/memory/history/20990101-000000?scope=global", http.NoBody)
	w := httptest.NewRecorder()
	ServeMemoryHistoryAction(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)

	body, _ := json.Marshal(map[string]any{"scope": "global", "version": "20990101-000000"})
	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/history/revert", bytes.NewReader(body))
	w = httptest.NewRecorder()
	ServeMemoryHistoryAction(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestServeMemoryHistory_UnknownScopeIs400(t *testing.T) {
	useTempDataDir(t)
	req := httptest.NewRequest(http.MethodGet, "/api/self-improve/memory/history/20990101-000000?scope=bogus", http.NoBody)
	w := httptest.NewRecorder()
	ServeMemoryHistoryAction(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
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
func (emptySource) ReadMessages(string) ([]core.SourceMessage, error)    { return nil, nil }

// stubSource installs emptySource for one test and restores the real one (nil)
// afterwards, so no other case in this package inherits it.
func stubSource(t *testing.T) {
	t.Helper()
	core.SetSessionSource(emptySource{})
	t.Cleanup(func() { core.SetSessionSource(nil) })
}
