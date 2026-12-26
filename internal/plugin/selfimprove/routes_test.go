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

// ── POST /api/self-improve/memory/{id}/scope（升为全局 / 降为项目） ──────────

func TestServeMemoryScope_PromoteAndDemote(t *testing.T) {
	useTestDB(t)
	now := time.Now()
	_, _, err := core.UpsertMemory(core.MemoryEntry{
		Scope: core.ScopeProject, ProjectID: 1, Kind: core.MemoryFact,
		Subject: "产物目录", Content: "输出到 .clawbench-web/",
		Sources: []core.MemorySource{{SessionID: "s", MessageID: 1, Quote: "q", At: now}},
	}, now)
	require.NoError(t, err)
	project, _ := core.ListMemory(core.ScopeProject, 1)
	require.Len(t, project, 1)
	id := project[0].ID

	// 升为全局
	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/"+id+"/scope?project_id=1",
		strings.NewReader(`{"scope":"global"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	ServeMemoryAction(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	global, _ := core.ListMemory(core.ScopeGlobal, 0)
	require.Len(t, global, 1)
	p2, _ := core.ListMemory(core.ScopeProject, 1)
	assert.Empty(t, p2, "a promotion is a move")

	// 降为项目
	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/"+id+"/scope?project_id=1",
		strings.NewReader(`{"scope":"project"}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	ServeMemoryAction(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	global2, _ := core.ListMemory(core.ScopeGlobal, 0)
	assert.Empty(t, global2)
	p3, _ := core.ListMemory(core.ScopeProject, 1)
	require.Len(t, p3, 1)
}

func TestServeMemoryScope_Errors(t *testing.T) {
	useTestDB(t)
	now := time.Now()
	_, _, err := core.UpsertMemory(core.MemoryEntry{
		Scope: core.ScopeGlobal, Kind: core.MemoryFact, Subject: "称呼", Content: "叫用户泷泽",
		Sources: []core.MemorySource{{SessionID: "s", MessageID: 1, Quote: "q", At: now}},
	}, now)
	require.NoError(t, err)
	global, _ := core.ListMemory(core.ScopeGlobal, 0)
	require.Len(t, global, 1)
	id := global[0].ID

	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/"+id+"/scope?project_id=1",
			strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		ServeMemoryAction(w, req)
		return w
	}
	// 未知 scope → 400
	assert.Equal(t, http.StatusBadRequest, post(`{"scope":"everywhere"}`).Code)
	// 降为项目但当前目录没有项目 → 400（没有地方可落）
	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/"+id+"/scope",
		strings.NewReader(`{"scope":"project"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	ServeMemoryAction(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	// 不存在的 id → 404
	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/mem-nope/scope?project_id=1",
		strings.NewReader(`{"scope":"global"}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	ServeMemoryAction(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
	// GET 不允许
	req = httptest.NewRequest(http.MethodGet, "/api/self-improve/memory/"+id+"/scope?project_id=1", http.NoBody)
	w = httptest.NewRecorder()
	ServeMemoryAction(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// ── POST /api/self-improve/run/stop ─────────────────────────────────────────

func TestServeRunStop_NothingRunningIsOK(t *testing.T) {
	useTestDB(t)
	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/run/stop", http.NoBody)
	w := httptest.NewRecorder()
	ServeRunStop(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"stopped":false`)

	req = httptest.NewRequest(http.MethodGet, "/api/self-improve/run/stop", http.NoBody)
	w = httptest.NewRecorder()
	ServeRunStop(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// A negative limit is a client error: "use the default" is 0, not -1.
func TestServeRun_NegativeLimitIs400(t *testing.T) {
	useTestDB(t)
	orig := model.ConfigInstance.SelfImprove
	t.Cleanup(func() { model.ConfigInstance.SelfImprove = orig })
	model.ConfigInstance.SelfImprove.Enabled = true

	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/run",
		strings.NewReader(`{"projectId":1,"limit":-5}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	ServeRun(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// The run dialog's number reaches the pass: the source is asked for EXACTLY
// that many sessions. Without a source installed the pass fails immediately
// and the limit is never exercised — so this installs a fake that records the
// limit it was handed.
func TestServeRun_AcceptsPerPassLimit(t *testing.T) {
	useTestDB(t)
	orig := model.ConfigInstance.SelfImprove
	t.Cleanup(func() { model.ConfigInstance.SelfImprove = orig })
	model.ConfigInstance.SelfImprove.Enabled = true

	src := &limitRecordingSource{}
	core.SetSessionSource(src)
	t.Cleanup(func() { core.SetSessionSource(nil) })

	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/run",
		strings.NewReader(`{"projectId":1,"limit":50}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	ServeRun(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && core.Default().StatusOf(1).Running {
		time.Sleep(10 * time.Millisecond)
	}
	assert.Equal(t, []int{50}, src.limits, "the run dialog's limit must reach ListPending")
}

// limitRecordingSource is the smallest SessionSource that records the limit it
// was asked for. Empty lists mean the pass ends at once.
type limitRecordingSource struct {
	limits []int
}

func (s *limitRecordingSource) ListPending(_ int64, limit int) ([]core.SourceSession, error) {
	s.limits = append(s.limits, limit)
	return nil, nil
}
func (s *limitRecordingSource) Counts(int64) (core.WorkCounts, error) { return core.WorkCounts{}, nil }
func (s *limitRecordingSource) ReadMessages(string) ([]core.SourceMessage, error) {
	return nil, nil
}
func (s *limitRecordingSource) RecordImprovement(core.SessionImprovement) error { return nil }

// ── 回收站单条彻底删除（卡片上的删除图标） ───────────────────────────────

func TestServeMemoryPurge_DeletedEntryOnly(t *testing.T) {
	useTestDB(t)
	now := time.Now()
	_, _, err := core.UpsertMemory(core.MemoryEntry{
		Scope: core.ScopeProject, ProjectID: 1, Kind: core.MemoryFact,
		Subject: "要删的", Content: "进回收站了",
		Sources: []core.MemorySource{{SessionID: "s", MessageID: 1, Quote: "q", At: now}},
	}, now)
	require.NoError(t, err)
	project, _ := core.ListMemory(core.ScopeProject, 1)
	require.Len(t, project, 1)
	id := project[0].ID

	// 还在生效列表里 → 409（不能跳过归档那一步直接扔掉）。
	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/"+id+"/purge?project_id=1", http.NoBody)
	w := httptest.NewRecorder()
	ServeMemoryAction(w, req)
	assert.Equal(t, http.StatusConflict, w.Code)

	// 先进回收站，再彻底删掉。
	require.NoError(t, core.DeleteMemory(core.ScopeProject, 1, id, core.DeletedByUser, "", now))
	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/"+id+"/purge?project_id=1", http.NoBody)
	w = httptest.NewRecorder()
	ServeMemoryAction(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	left, _ := core.ListMemory(core.ScopeProject, 1)
	assert.Empty(t, left, "the purged entry is gone for good")
}

func TestServeMemoryPurge_UnknownIDIs404(t *testing.T) {
	useTestDB(t)
	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/mem-nope/purge?project_id=1", http.NoBody)
	w := httptest.NewRecorder()
	ServeMemoryAction(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
	// GET 不允许。
	req = httptest.NewRequest(http.MethodGet, "/api/self-improve/memory/mem-nope/purge?project_id=1", http.NoBody)
	w = httptest.NewRecorder()
	ServeMemoryAction(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// ── POST /api/self-improve/memory/{id}/pin（图钉） ───────────────────────────

func TestServeMemoryPin_ToggleAndDeleteRefused(t *testing.T) {
	useTestDB(t)
	now := time.Now()
	_, _, err := core.UpsertMemory(core.MemoryEntry{
		Scope: core.ScopeProject, ProjectID: 1, Kind: core.MemoryFact,
		Subject: "产物目录", Content: "输出到 .clawbench-web/",
		Sources: []core.MemorySource{{SessionID: "s", MessageID: 1, Quote: "q", At: now}},
	}, now)
	require.NoError(t, err)
	project, _ := core.ListMemory(core.ScopeProject, 1)
	require.Len(t, project, 1)
	id := project[0].ID

	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/"+id+"/pin?project_id=1",
			strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		ServeMemoryAction(w, req)
		return w
	}

	w := post(`{"pinned":true}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var got core.MemoryEntry
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.True(t, got.Pinned)

	// 钉住后：用户自己删除仍然可以（钉住只挡 AI）。
	req := httptest.NewRequest(http.MethodDelete, "/api/self-improve/memory/"+id+"?project_id=1", http.NoBody)
	w = httptest.NewRecorder()
	ServeMemoryAction(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	assert.True(t, memoryByID(t, core.ScopeProject, 1, id).Archived())
	require.NoError(t, core.RestoreMemory(core.ScopeProject, 1, id, now))

	// AI 删（deleted_by=ai）被拒 409，条目仍在生效列表。
	req = httptest.NewRequest(http.MethodDelete, "/api/self-improve/memory/"+id+"?project_id=1&deleted_by=ai", http.NoBody)
	w = httptest.NewRecorder()
	ServeMemoryAction(w, req)
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.True(t, memoryByID(t, core.ScopeProject, 1, id).Live())

	// 取消钉住后 AI 也能删。
	w = post(`{"pinned":false}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var unpinned core.MemoryEntry
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &unpinned))
	assert.False(t, unpinned.Pinned)
	req = httptest.NewRequest(http.MethodDelete, "/api/self-improve/memory/"+id+"?project_id=1&deleted_by=ai", http.NoBody)
	w = httptest.NewRecorder()
	ServeMemoryAction(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	assert.True(t, memoryByID(t, core.ScopeProject, 1, id).Archived())
}

func TestServeMemoryPin_Errors(t *testing.T) {
	useTestDB(t)
	// 不存在的 id → 404
	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/mem-nope/pin?project_id=1",
		strings.NewReader(`{"pinned":true}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	ServeMemoryAction(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
	// GET 不允许
	req = httptest.NewRequest(http.MethodGet, "/api/self-improve/memory/mem-nope/pin?project_id=1", http.NoBody)
	w = httptest.NewRecorder()
	ServeMemoryAction(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestServeDeletedSkillPurge(t *testing.T) {
	useTestDB(t)
	_, err := core.CreateManagedSkill(core.ScopeProject, 1, "gone", "要删的", "# 要删的\n")
	require.NoError(t, err)
	require.NoError(t, core.DeleteManagedSkill(core.ScopeProject, 1, "gone", core.DeletedByUser, ""))

	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/deleted-skills/gone/purge?project_id=1", http.NoBody)
	w := httptest.NewRecorder()
	ServeDeletedSkillsAction(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Empty(t, core.ListDeletedSkills(1))

	// 已经删干净了 → 404，不是静默成功。
	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/deleted-skills/gone/purge?project_id=1", http.NoBody)
	w = httptest.NewRecorder()
	ServeDeletedSkillsAction(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}
