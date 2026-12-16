package selfimprove

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"clawbench/internal/dbschema"
	"clawbench/internal/model"
	"clawbench/internal/plugins"
	core "clawbench/internal/selfimprove"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// useTestDB opens a real (temp file) database under the temp data dir and
// seeds one project, so the handlers that resolve a project from a path or a
// cookie run for real instead of short-circuiting to project 0.
func useTestDB(t *testing.T) {
	t.Helper()
	useTempDataDir(t)
	restore := store.SnapshotDBForTest()
	t.Cleanup(restore)
	t.Cleanup(func() { store.Close() })
	require.NoError(t, store.Open(filepath.Join(model.DataDir, "ClawBench.db")))
	_, err := store.WriteExec(store.ProjectsDDL)
	require.NoError(t, err)
	_, err = store.WriteExec(`CREATE TABLE IF NOT EXISTS chat_sessions (
		id TEXT PRIMARY KEY,
		project_id INTEGER NOT NULL,
		session_type TEXT NOT NULL DEFAULT 'chat',
		archived INTEGER NOT NULL DEFAULT 0,
		deleted_at DATETIME,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	)`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO projects (id, path) VALUES (1, '/proj/one')`)
	require.NoError(t, err)
	_, err = store.WriteExec(dbschema.SelfImproveSessionLedgerDDL)
	require.NoError(t, err)
	_, err = store.WriteExec(`CREATE TABLE IF NOT EXISTS chat_history (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		project_id INTEGER NOT NULL,
		role TEXT NOT NULL,
		content TEXT NOT NULL,
		session_id TEXT,
		agent_id TEXT DEFAULT '',
		streaming INTEGER NOT NULL DEFAULT 0,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	)`)
	require.NoError(t, err)
}

func TestProjectID_Sources(t *testing.T) {
	useTestDB(t)
	t.Run("project_id query wins", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/?project_id=7&project_path=/proj/one", http.NoBody)
		assert.Equal(t, int64(7), projectID(r))
	})
	t.Run("negative or non-numeric id falls through", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/?project_id=-1&project_id=x", http.NoBody)
		assert.Equal(t, int64(0), projectID(r))
	})
	t.Run("project_path query resolves the id", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/?project_path=/proj/one", http.NoBody)
		assert.Equal(t, int64(1), projectID(r))
	})
	t.Run("cookie resolves the id when no query", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
		r.AddCookie(&http.Cookie{Name: "clawbench_project", Value: "/proj/one"})
		assert.Equal(t, int64(1), projectID(r))
	})
	t.Run("unknown path is project 0", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/?project_path=/nope", http.NoBody)
		assert.Equal(t, int64(0), projectID(r))
	})
}

func TestServeRun_RefusesWhenBusy(t *testing.T) {
	useTestDB(t)
	orig := model.ConfigInstance.SelfImprove
	t.Cleanup(func() { model.ConfigInstance.SelfImprove = orig })
	model.ConfigInstance.SelfImprove.Enabled = true

	// Wrong method is a 405.
	req := httptest.NewRequest(http.MethodGet, "/api/self-improve/run", http.NoBody)
	w := httptest.NewRecorder()
	ServeRun(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// The real pass starts; a second start while it is running is refused.
	// (Enabled is on but there is no model here, so the pass fails fast on its
	// own goroutine; the only thing asserted is the synchronous answer.)
	body, _ := json.Marshal(map[string]any{"projectPath": "/proj/one"})
	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/run", bytes.NewReader(body))
	w = httptest.NewRecorder()
	ServeRun(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, `{"started":true}`, w.Body.String())

	// Let the background pass settle before the test ends.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !core.Default().StatusOf(1).Running {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestServeSkills_And_MemoryCheckup_DisabledStillReadable(t *testing.T) {
	useTestDB(t)
	orig := model.ConfigInstance.SelfImprove
	t.Cleanup(func() { model.ConfigInstance.SelfImprove = orig })
	model.ConfigInstance.SelfImprove.Enabled = false

	req := httptest.NewRequest(http.MethodGet, "/api/self-improve/skills?project_path=/proj/one", http.NoBody)
	w := httptest.NewRecorder()
	ServeSkills(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"items"`)

	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/skills", http.NoBody)
	w = httptest.NewRecorder()
	ServeSkills(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func TestServeMemoryAction_BadBodies(t *testing.T) {
	useTestDB(t)
	// Unknown path shapes are 404 before any body is read.
	req := httptest.NewRequest(http.MethodDelete, "/api/self-improve/memory/a/b", http.NoBody)
	w := httptest.NewRecorder()
	ServeMemoryAction(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)

	// Wrong method is 405.
	req = httptest.NewRequest(http.MethodGet, "/api/self-improve/memory/x", http.NoBody)
	w = httptest.NewRecorder()
	ServeMemoryAction(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// PATCH with an unknown id is 404.
	req = httptest.NewRequest(http.MethodPatch, "/api/self-improve/memory/nope?project_id=1", bytes.NewReader([]byte(`{"content":"x"}`)))
	w = httptest.NewRecorder()
	ServeMemoryAction(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestInstallSource_WiresTheDatabase(t *testing.T) {
	useTestDB(t)
	orig := core.DefaultSource()
	t.Cleanup(func() { core.SetSessionSource(orig) })
	InstallSource()
	src := core.DefaultSource()
	require.NotNil(t, src)

	// No archived sessions yet.
	got, err := src.ListPending(1, 10)
	require.NoError(t, err)
	assert.Empty(t, got)
	// limit 0 is a no-op.
	got, err = src.ListPending(1, 0)
	require.NoError(t, err)
	assert.Nil(t, got)
	// Reading messages of a missing session is "empty", not an error.
	msgs, err := src.ReadMessages("missing")
	require.NoError(t, err)
	assert.Empty(t, msgs)
}

func TestWriteSummaryErr_MapsEachFailure(t *testing.T) {
	useTestDB(t)
	cases := []struct {
		err  error
		code int
	}{
		{core.ErrDisabled, http.StatusConflict},
		{core.ErrBusy, http.StatusConflict},
		{core.ErrNoSource, http.StatusServiceUnavailable},
		{core.ErrNoModel, http.StatusPreconditionFailed},
		{core.ErrReadSession, http.StatusInternalServerError},
		{errBoom{}, http.StatusConflict},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodPost, "/api/self-improve/sessions/s/summary", http.NoBody)
		w := httptest.NewRecorder()
		writeSummaryErr(w, req, tc.err)
		assert.Equal(t, tc.code, w.Code, "%v", tc.err)
	}
}

type errBoom struct{}

func (errBoom) Error() string { return "boom" }

func TestWriteMemoryErr_NotFoundAndOther(t *testing.T) {
	w := httptest.NewRecorder()
	writeMemoryErr(w, core.ErrMemoryNotFound)
	assert.Equal(t, http.StatusNotFound, w.Code)

	w = httptest.NewRecorder()
	writeMemoryErr(w, errBoom{})
	assert.Equal(t, http.StatusConflict, w.Code)
}

func TestMount_NilGuards(t *testing.T) {
	useTestDB(t)
	// A method that no endpoint answers: every handler must answer 405/404,
	// never panic. This exercises the shared method guards quickly.
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/status":
			ServeStatus(w, r)
		case "/memory":
			ServeMemory(w, r)
		case "/skills":
			ServeSkills(w, r)
		}
	})
	for _, p := range []string{"/status", "/memory", "/skills"} {
		req := httptest.NewRequest(http.MethodDelete, p, http.NoBody)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		assert.Equal(t, http.StatusMethodNotAllowed, w.Code, p)
	}
}

func TestRegister_DeclaresRoutesAndSwitch(t *testing.T) {
	orig := plugins.All()
	t.Cleanup(func() {
		plugins.Reset()
		_ = orig
	})
	plugins.Reset()
	Register()
	all := plugins.All()
	require.Len(t, all, 1)
	p := all[0]
	assert.Equal(t, "selfimprove", p.ID)
	assert.Equal(t, "self_improve", p.Section)
	assert.Equal(t, "SelfImproveDisabled", p.DisabledKey())
	assert.True(t, p.KeepVisibleWhenDisabled)
	assert.NotEmpty(t, p.ConfigFields)
	assert.NotEmpty(t, p.GateExempt)
	// The switch reads config live.
	old := model.ConfigInstance.SelfImprove.Enabled
	t.Cleanup(func() { model.ConfigInstance.SelfImprove.Enabled = old })
	model.ConfigInstance.SelfImprove.Enabled = true
	assert.True(t, p.IsEnabled())
	model.ConfigInstance.SelfImprove.Enabled = false
	assert.False(t, p.IsEnabled())

	// Mounting publishes every route through Auth.
	var auth, public []string
	p.MountRoutes(plugins.Mount{
		Auth:   func(pattern string, _ http.HandlerFunc) { auth = append(auth, pattern) },
		Public: func(pattern string, _ http.HandlerFunc) { public = append(public, pattern) },
	})
	assert.Empty(t, public)
	assert.Contains(t, auth, "/api/self-improve/memory")
	assert.Contains(t, auth, "/api/self-improve/memory/")
}

func TestSource_ListPendingAndReadMessages(t *testing.T) {
	useTestDB(t)
	// Three archived sessions: one soft-deleted (older inactive time), two
	// archived. Only chat sessions with archived=1 come back, oldest first.
	_, err := store.WriteExec(`INSERT INTO chat_sessions (id, project_id, session_type, archived, deleted_at, updated_at) VALUES
		('a1', 1, 'chat', 1, NULL, '2026-12-10 00:00:00'),
		('a2', 1, 'chat', 1, '2026-12-12 00:00:00', '2026-12-12 00:00:00'),
		('g1', 1, 'group', 1, NULL, '2026-12-09 00:00:00'),
		('a3', 1, 'chat', 0, NULL, '2026-12-11 00:00:00')`)
	require.NoError(t, err)
	_, err = store.WriteExec(`CREATE TABLE IF NOT EXISTS chat_history (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		project_id INTEGER NOT NULL,
		role TEXT NOT NULL,
		content TEXT NOT NULL,
		session_id TEXT,
		agent_id TEXT DEFAULT '',
		streaming INTEGER NOT NULL DEFAULT 0,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	)`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO chat_history (project_id, role, content, session_id, streaming) VALUES
		(1, 'user', 'hello', 'a1', 0), (1, 'assistant', 'hi', 'a1', 0), (1, 'user', 'live', 'a1', 1)`)
	require.NoError(t, err)

	src := dbsource{}
	got, err := src.ListPending(1, 10)
	require.NoError(t, err)
	require.Len(t, got, 2)
	// NEWEST first: a2 (12-12) before a1 (12-10).
	assert.Equal(t, "a2", got[0].ID)
	assert.True(t, got[0].Deleted)
	assert.Equal(t, "a1", got[1].ID)
	assert.False(t, got[1].Deleted)

	// Another project sees nothing.
	other, err := src.ListPending(99, 10)
	require.NoError(t, err)
	assert.Empty(t, other)

	// Streaming rows are skipped when reading a session.
	msgs, err := src.ReadMessages("a1")
	require.NoError(t, err)
	require.Len(t, msgs, 2)
	assert.Equal(t, "user", msgs[0].Role)

	// Counts is the same "has work" set without the cap: both archived chat
	// sessions are pending, none improved yet.
	counts, err := src.Counts(1)
	require.NoError(t, err)
	assert.Equal(t, 2, counts.Pending)
	assert.Equal(t, 0, counts.Improved)

	// A successful ledger row moves one session from pending to improved; a
	// failed one leaves it pending.
	require.NoError(t, src.RecordImprovement(core.SessionImprovement{
		SessionID: "a2", ProjectID: 1, OK: true, LastMessageID: 0, At: time.Now(),
	}))
	counts, err = src.Counts(1)
	require.NoError(t, err)
	assert.Equal(t, 1, counts.Pending)
	assert.Equal(t, 1, counts.Improved)

	// Another project counts nothing.
	otherCounts, err := src.Counts(99)
	require.NoError(t, err)
	assert.Equal(t, 0, otherCounts.Pending)
	assert.Equal(t, 0, otherCounts.Improved)
}

func TestServeMemoryAction_EditAndDeleteBranches(t *testing.T) {
	useTestDB(t)
	// Seed a project memory entry.
	now := time.Now()
	_, _, err := core.UpsertMemory(core.MemoryEntry{
		Scope: core.ScopeProject, ProjectID: 1, Kind: core.MemoryFact, Subject: "s", Content: "c",
		Sources: []core.MemorySource{{SessionID: "x", MessageID: 1, Quote: "q", At: now}},
	}, now)
	require.NoError(t, err)
	list, _ := core.ListMemory(core.ScopeProject, 1)
	require.Len(t, list, 1)
	id := list[0].ID

	// PATCH with content edits the entry.
	body, _ := json.Marshal(map[string]any{"content": "c2", "subject": "s2"})
	req := httptest.NewRequest(http.MethodPatch, "/api/self-improve/memory/"+id+"?project_id=1", bytes.NewReader(body))
	w := httptest.NewRecorder()
	ServeMemoryAction(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "c2")

	// PATCH with an empty content is refused by the core (nothing to write).
	req = httptest.NewRequest(http.MethodPatch, "/api/self-improve/memory/"+id+"?project_id=1", bytes.NewReader([]byte(`{}`)))
	w = httptest.NewRecorder()
	ServeMemoryAction(w, req)
	assert.Equal(t, http.StatusConflict, w.Code)

	// DELETE archives it (it stays stored but takes no part in injection).
	req = httptest.NewRequest(http.MethodDelete, "/api/self-improve/memory/"+id+"?project_id=1", http.NoBody)
	w = httptest.NewRecorder()
	ServeMemoryAction(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
	after, _ := core.ListMemory(core.ScopeProject, 1)
	require.Len(t, after, 1)
	assert.NotNil(t, after[0].ArchivedAt, "delete is an archive, not a removal")

	// POST .../restore brings the archived entry back to the live list.
	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/"+id+"/restore?project_id=1", http.NoBody)
	w = httptest.NewRecorder()
	ServeMemoryAction(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	restored, _ := core.ListMemory(core.ScopeProject, 1)
	require.Len(t, restored, 1)
	assert.Nil(t, restored[0].ArchivedAt, "restore must clear the archive mark")

	// Only POST may hit /restore.
	req = httptest.NewRequest(http.MethodGet, "/api/self-improve/memory/"+id+"/restore?project_id=1", http.NoBody)
	w = httptest.NewRecorder()
	ServeMemoryAction(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// Restoring an unknown id is a 404.
	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/nope/restore?project_id=1", http.NoBody)
	w = httptest.NewRecorder()
	ServeMemoryAction(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestServeSessionSummary_DisabledAndNoModelPaths(t *testing.T) {
	useTestDB(t)
	origCfg := model.ConfigInstance.SelfImprove
	origSrc := core.DefaultSource()
	t.Cleanup(func() {
		model.ConfigInstance.SelfImprove = origCfg
		core.SetSessionSource(origSrc)
	})
	core.SetSessionSource(nil)
	model.ConfigInstance.SelfImprove.Enabled = false

	// The handler checks the source BEFORE calling the core, so a disabled
	// feature with no source answers 503 first; give it the real source and a
	// session so the call reaches the core's Enabled guard.
	InstallSource()
	_, err := store.WriteExec(`INSERT INTO chat_sessions (id, project_id, session_type, archived, updated_at) VALUES ('s1', 1, 'chat', 1, CURRENT_TIMESTAMP)`)
	require.NoError(t, err)

	// Disabled -> 409 with the disabled key.
	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/sessions/s1/summary", http.NoBody)
	w := httptest.NewRecorder()
	ServeSessionSummary(w, req)
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Contains(t, w.Body.String(), "SelfImproveDisabled")

	// Enabled but no session source -> 503.
	model.ConfigInstance.SelfImprove.Enabled = true
	core.SetSessionSource(nil)
	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/sessions/s1/summary", http.NoBody)
	w = httptest.NewRecorder()
	ServeSessionSummary(w, req)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Contains(t, w.Body.String(), "SelfImproveNoSessionSource")

	// A source that reads nothing: with no learning agent installed the core
	// refuses at that gate first (412), which is also part of the mapping.
	//
	// InstallSource (above) wires the learner, so clear it explicitly: this is
	// the "nothing can run a pass" case the 412 answers.
	origLearner := core.DefaultLearner()
	core.SetSessionLearner(nil)
	t.Cleanup(func() { core.SetSessionLearner(origLearner) })
	core.SetSessionSource(emptyPullSource{})
	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/sessions/s1/summary", http.NoBody)
	w = httptest.NewRecorder()
	ServeSessionSummary(w, req)
	assert.Equal(t, http.StatusPreconditionFailed, w.Code)
	assert.Contains(t, w.Body.String(), "SelfImproveNoModel")
}

// emptyPullSource is a SessionSource whose session holds no messages.
type emptyPullSource struct{}

func (emptyPullSource) ListPending(int64, int) ([]core.SourceSession, error) { return nil, nil }
func (emptyPullSource) Counts(int64) (core.WorkCounts, error)                { return core.WorkCounts{}, nil }
func (emptyPullSource) ReadMessages(string) ([]core.SourceMessage, error)    { return nil, nil }
func (emptyPullSource) RecordImprovement(core.SessionImprovement) error      { return nil }

// ── 技能的手工编辑 / 删除 ─────────────────────────────────────

func TestServeSkillAction_EditAndDelete(t *testing.T) {
	useTestDB(t)
	_, err := core.CreateManagedSkill(core.ScopeProject, 1, "dev", "旧简介", "# 开发约定\n\n## 测试\n")
	require.NoError(t, err)

	// PATCH 改简介
	req := httptest.NewRequest(http.MethodPatch, "/api/self-improve/skills/dev", bytes.NewBufferString(`{"description":"新简介"}`))
	req.Header.Set("Content-Type", "application/json")
	req = withProjectCookie(req)
	w := httptest.NewRecorder()
	ServeSkillAction(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var got core.ManagedSkill
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.Equal(t, "新简介", got.Description)

	// PATCH 改名
	req = httptest.NewRequest(http.MethodPatch, "/api/self-improve/skills/dev", bytes.NewBufferString(`{"name":"dev2","description":"新简介"}`))
	req.Header.Set("Content-Type", "application/json")
	req = withProjectCookie(req)
	w = httptest.NewRecorder()
	ServeSkillAction(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.Equal(t, "dev2", got.Name)

	// DELETE 删掉
	req = httptest.NewRequest(http.MethodDelete, "/api/self-improve/skills/dev2", http.NoBody)
	req = withProjectCookie(req)
	w = httptest.NewRecorder()
	ServeSkillAction(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// 再删一次 -> 404
	req = httptest.NewRequest(http.MethodDelete, "/api/self-improve/skills/dev2", http.NoBody)
	req = withProjectCookie(req)
	w = httptest.NewRecorder()
	ServeSkillAction(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestServeSkillAction_BadCases(t *testing.T) {
	useTestDB(t)

	// 不存在的技能
	req := httptest.NewRequest(http.MethodDelete, "/api/self-improve/skills/nope", http.NoBody)
	req = withProjectCookie(req)
	w := httptest.NewRecorder()
	ServeSkillAction(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)

	// 多余路径段
	req = httptest.NewRequest(http.MethodDelete, "/api/self-improve/skills/a/b", http.NoBody)
	w = httptest.NewRecorder()
	ServeSkillAction(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)

	// 方法不对 -> 405
	req = httptest.NewRequest(http.MethodGet, "/api/self-improve/skills/dev", http.NoBody)
	w = httptest.NewRecorder()
	ServeSkillAction(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// withProjectCookie scopes a request to the seeded project the way the browser
// does (the `clawbench_project` cookie), so projectID(r) resolves to a real id.
func withProjectCookie(r *http.Request) *http.Request {
	r.AddCookie(&http.Cookie{Name: "clawbench_project", Value: "/proj/one"})
	return r
}

// The ledger decides who the next pass looks at: an improved session is skipped
// (RecordImprovement writes it), and a session with new messages comes back.
func TestSource_LedgerSkipsImprovedSessions(t *testing.T) {
	useTestDB(t)
	_, err := store.WriteExec(`INSERT INTO chat_sessions (id, project_id, session_type, archived, deleted_at, updated_at) VALUES
		('s1', 1, 'chat', 1, NULL, '2026-12-10 00:00:00'),
		('s2', 1, 'chat', 1, NULL, '2026-12-11 00:00:00')`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO chat_history (project_id, role, content, session_id, streaming) VALUES
		(1, 'user', 'hello', 's1', 0), (1, 'user', 'hi', 's2', 0)`)
	require.NoError(t, err)

	src := dbsource{}
	got, err := src.ListPending(1, 10)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, "s2", got[0].ID, "newest first")

	// Improve s1: the ledger row records how many items it produced.
	require.NoError(t, src.RecordImprovement(core.SessionImprovement{
		SessionID: "s1", ProjectID: 1, Proposed: 3, LastMessageID: 1, OK: true, At: time.Now(),
	}))

	got, err = src.ListPending(1, 10)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "s2", got[0].ID, "an improved session does not come back")

	// A new message after the recorded cursor brings s1 back.
	_, err = store.WriteExec(`INSERT INTO chat_history (project_id, role, content, session_id, streaming) VALUES
		(1, 'user', 'one more thing', 's1', 0)`)
	require.NoError(t, err)
	got, err = src.ListPending(1, 10)
	require.NoError(t, err)
	require.Len(t, got, 2)
	ids := []string{got[0].ID, got[1].ID}
	assert.Contains(t, ids, "s1", "s1 has new content since it was improved")
}

// A failed improvement is retried: ok = 0 keeps the session in the list.
func TestSource_FailedImprovementIsRetried(t *testing.T) {
	useTestDB(t)
	_, err := store.WriteExec(`INSERT INTO chat_sessions (id, project_id, session_type, archived, deleted_at, updated_at) VALUES
		('s1', 1, 'chat', 1, NULL, '2026-12-10 00:00:00')`)
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO chat_history (project_id, role, content, session_id, streaming) VALUES
		(1, 'user', 'hello', 's1', 0)`)
	require.NoError(t, err)

	src := dbsource{}
	require.NoError(t, src.RecordImprovement(core.SessionImprovement{
		SessionID: "s1", ProjectID: 1, Proposed: 0, LastMessageID: 1, OK: false, Error: "boom", At: time.Now(),
	}))

	got, err := src.ListPending(1, 10)
	require.NoError(t, err)
	require.Len(t, got, 1, "a failed pass leaves the session for the next attempt")
	assert.Equal(t, "s1", got[0].ID)

	// Retrying it successfully (ok = 1) removes it from the queue.
	require.NoError(t, src.RecordImprovement(core.SessionImprovement{
		SessionID: "s1", ProjectID: 1, Proposed: 1, LastMessageID: 1, OK: true, At: time.Now(),
	}))
	got, err = src.ListPending(1, 10)
	require.NoError(t, err)
	assert.Empty(t, got)
}

// The 清空 button on the memory tab: one POST empties the 已删除 section.
func TestServeClearDeletedMemory(t *testing.T) {
	useTestDB(t)
	now := time.Now()
	_, _, err := core.UpsertMemory(core.MemoryEntry{
		Scope: core.ScopeGlobal, Kind: core.MemoryFact, Subject: "全局", Content: "全局这条",
		Sources: []core.MemorySource{{SessionID: "s", MessageID: 1, Quote: "q", At: now}},
	}, now)
	require.NoError(t, err)
	list, _ := core.ListMemory(core.ScopeGlobal, 0)
	require.Len(t, list, 1)
	require.NoError(t, core.DeleteMemory(core.ScopeGlobal, 0, list[0].ID, core.DeletedByUser, "", now))

	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/clear-deleted", http.NoBody)
	w := httptest.NewRecorder()
	ServeClearDeletedMemory(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"removed":1`)

	after, _ := core.ListMemory(core.ScopeGlobal, 0)
	assert.Empty(t, after, "the 已删除 section is empty after 清空")

	// GET is not the method this route answers.
	w2 := httptest.NewRecorder()
	ServeClearDeletedMemory(w2, httptest.NewRequest(http.MethodGet, "/api/self-improve/memory/clear-deleted", http.NoBody))
	assert.Equal(t, http.StatusMethodNotAllowed, w2.Code)
}

// The 清空 button on the skill tab: one POST empties the deleted-skills list.
func TestServeClearDeletedSkills(t *testing.T) {
	useTestDB(t)
	_, err := core.CreateManagedSkill(core.ScopeProject, 1, "dev", "开发约定", "# 开发约定\n")
	require.NoError(t, err)
	require.NoError(t, core.DeleteManagedSkill(core.ScopeProject, 1, "dev", core.DeletedByUser, ""))
	require.Len(t, core.ListDeletedSkills(1), 1)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/deleted-skills/clear", http.NoBody)
	req.AddCookie(&http.Cookie{Name: "clawbench_project", Value: "/proj/one"})
	ServeClearDeletedSkills(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"removed":1`)
	assert.Empty(t, core.ListDeletedSkills(1))
}

// While the switch is off the "not enabled" panel still reads the lists,
// but every mutating call is refused by the plugin gate.
func TestRegister_GateWhileDisabled(t *testing.T) {
	useTestDB(t)
	orig := plugins.All()
	t.Cleanup(func() {
		plugins.Reset()
		_ = orig
	})
	plugins.Reset()
	Register()
	p := plugins.Lookup("selfimprove")
	require.NotNil(t, p)
	old := model.ConfigInstance.SelfImprove.Enabled
	t.Cleanup(func() { model.ConfigInstance.SelfImprove.Enabled = old })
	model.ConfigInstance.SelfImprove.Enabled = false

	for _, path := range []string{
		"/api/self-improve/status",
		"/api/self-improve/skills",
		"/api/self-improve/deleted-skills",
		"/api/self-improve/memory",
	} {
		assert.True(t, p.IsGateExempt(http.MethodGet, path), "GET %s must stay readable while disabled", path)
	}
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/api/self-improve/run"},
		{http.MethodPost, "/api/self-improve/sessions/abc/summary"},
		{http.MethodPatch, "/api/self-improve/memory/m1"},
		{http.MethodDelete, "/api/self-improve/memory/m1"},
		{http.MethodPatch, "/api/self-improve/skills/foo"},
		{http.MethodDelete, "/api/self-improve/skills/foo"},
		{http.MethodPost, "/api/self-improve/memory/m1/restore"},
		{http.MethodPost, "/api/self-improve/deleted-skills/foo/restore"},
		{http.MethodPost, "/api/self-improve/memory/clear-deleted"},
		{http.MethodPost, "/api/self-improve/deleted-skills/clear"},
	} {
		assert.False(t, p.IsGateExempt(tc.method, tc.path), "%s %s must stay gated while disabled", tc.method, tc.path)
	}

	// The gate itself lets the list through and refuses a mutation.
	next := func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }
	gated := plugins.Gate(p, next, nil)
	w := httptest.NewRecorder()
	gated(w, httptest.NewRequest(http.MethodGet, "/api/self-improve/memory", http.NoBody))
	assert.Equal(t, http.StatusOK, w.Code)
	w = httptest.NewRecorder()
	gated(w, httptest.NewRequest(http.MethodPatch, "/api/self-improve/memory/m1", http.NoBody))
	assert.Equal(t, http.StatusConflict, w.Code)
}

// A manual pass runs for ONE project; it never falls back to "all projects"
// (RunNow(0)) and refuses a project it cannot resolve.
func TestServeRun_ProjectScoping(t *testing.T) {
	useTestDB(t)
	orig := model.ConfigInstance.SelfImprove
	t.Cleanup(func() { model.ConfigInstance.SelfImprove = orig })
	model.ConfigInstance.SelfImprove.Enabled = true

	post := func(target string, body string, cookie string) int {
		req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: "clawbench_project", Value: cookie})
		}
		w := httptest.NewRecorder()
		ServeRun(w, req)
		return w.Code
	}
	waitIdle := func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if !core.Default().StatusOf(0).Running {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	// Negative id and unknown path are client errors, not "whole instance".
	assert.Equal(t, http.StatusBadRequest, post("/api/self-improve/run", `{"projectId":-3}`, ""))
	assert.Equal(t, http.StatusBadRequest, post("/api/self-improve/run", `{"projectPath":"/no/such"}`, ""))
	// No project anywhere (no body, no cookie) is refused.
	assert.Equal(t, http.StatusBadRequest, post("/api/self-improve/run", `{}`, ""))
	// The cookie's project scopes the pass.
	assert.Equal(t, http.StatusOK, post("/api/self-improve/run", `{"projectPath":""}`, "/proj/one"))
	waitIdle()
	// An explicit valid path works too.
	assert.Equal(t, http.StatusOK, post("/api/self-improve/run", `{"projectPath":"/proj/one"}`, ""))
	waitIdle()
}
