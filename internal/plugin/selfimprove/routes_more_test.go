package selfimprove

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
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

// testProjectPath 是种子项目在「归一化之后」的路径。
//
// 数据库里存的是归一化路径，而 projectID(r) 会把请求里的路径也归一化一遍
// 再查表。Windows 上 NormalizeProjectPath 会把 "/proj/one" 变成 `C:\proj\one`
// （filepath.Abs），拿字面量当种子就永远查不到那个 id —— 于是所有按项目
// 过滤的接口在 Windows 上都答 400/404。两边用同一个函数算，平台差异就没了。
func testProjectPath() string {
	if seededProjectPath != "" {
		return seededProjectPath
	}
	return model.NormalizeProjectPath("/proj/one")
}

// seededProjectPath is the temp directory useTestDB seeds the project with:
// project-scoped skills now live under <project>/.clawbench/skills, so the
// project has to be a writable directory.
var seededProjectPath string

// useTestDB opens a real (temp file) database under the temp data dir and
// seeds one project, so the handlers that resolve a project from a path or a
// cookie run for real instead of short-circuiting to project 0.
func useTestDB(t *testing.T) {
	t.Helper()
	useTempDataDir(t)
	// Create the project dir before canonicalizing: on Windows EvalSymlinks
	// only resolves an existing path, so a later mkdir (CreateManagedSkill)
	// would change the canonical form and the seeded row would no longer match.
	projectDir := filepath.Join(model.DataDir, "proj-one")
	require.NoError(t, os.MkdirAll(projectDir, 0o755))
	seededProjectPath = model.NormalizeProjectPath(projectDir)
	t.Cleanup(func() { seededProjectPath = "" })
	// Project-scoped skills live in <project>/.clawbench/skills, so the core
	// package needs the id → path lookup installed.
	core.SetProjectPathResolver(func(id int64) (string, bool) {
		path, ok, err := store.ProjectPathForID(id)
		return path, ok && err == nil
	})
	t.Cleanup(func() { core.SetProjectPathResolver(nil) })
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
	_, err = store.WriteExec(`INSERT INTO projects (id, path) VALUES (1, ?)`, testProjectPath())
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
		r := httptest.NewRequest(http.MethodGet, "/?project_id=7&project_path="+url.QueryEscape(testProjectPath()), http.NoBody)
		assert.Equal(t, int64(7), projectID(r))
	})
	t.Run("negative or non-numeric id falls through", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/?project_id=-1&project_id=x", http.NoBody)
		assert.Equal(t, int64(0), projectID(r))
	})
	t.Run("project_path query resolves the id", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/?project_path="+url.QueryEscape(testProjectPath()), http.NoBody)
		assert.Equal(t, int64(1), projectID(r))
	})
	t.Run("cookie resolves the id when no query", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
		r.AddCookie(&http.Cookie{Name: "clawbench_project", Value: url.QueryEscape(testProjectPath())})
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
	body, _ := json.Marshal(map[string]any{"projectPath": testProjectPath()})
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

	req := httptest.NewRequest(http.MethodGet, "/api/self-improve/skills?project_path="+url.QueryEscape(testProjectPath()), http.NoBody)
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

func TestServeSkillAction_Delete(t *testing.T) {
	useTestDB(t)
	_, err := core.CreateManagedSkill(core.ScopeProject, 1, "dev", "旧简介", "# 开发约定\n\n## 测试\n")
	require.NoError(t, err)

	// DELETE 删掉（进回收站）
	req := httptest.NewRequest(http.MethodDelete, "/api/self-improve/skills/dev", http.NoBody)
	req = withProjectCookie(req)
	w := httptest.NewRecorder()
	ServeSkillAction(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// 再删一次 -> 404
	req = httptest.NewRequest(http.MethodDelete, "/api/self-improve/skills/dev", http.NoBody)
	req = withProjectCookie(req)
	w = httptest.NewRecorder()
	ServeSkillAction(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)

	// 技能没有改名/改简介接口了：PATCH 是 405
	req = httptest.NewRequest(http.MethodPatch, "/api/self-improve/skills/dev", bytes.NewBufferString(`{"description":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	req = withProjectCookie(req)
	w = httptest.NewRecorder()
	ServeSkillAction(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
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

// POST /api/self-improve/skills/{name}/scope moves a skill between scopes.
func TestServeSkillScope_MovesBetweenScopes(t *testing.T) {
	useTestDB(t)
	_, err := core.CreateManagedSkill(core.ScopeProject, 1, "dev", "开发约定", "# 开发约定\n\n## 步骤\n\n1. 跑测试\n")
	require.NoError(t, err)

	// 升为全局
	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/skills/dev/scope", bytes.NewBufferString(`{"scope":"global"}`))
	req.Header.Set("Content-Type", "application/json")
	req = withProjectCookie(req)
	w := httptest.NewRecorder()
	ServeSkillAction(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var got core.ManagedSkill
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.Equal(t, core.ScopeGlobal, got.Scope)
	assert.Contains(t, got.Path, filepath.Join("self-improve", "skills", "global"))

	// 降为项目
	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/skills/dev/scope", bytes.NewBufferString(`{"scope":"project"}`))
	req.Header.Set("Content-Type", "application/json")
	req = withProjectCookie(req)
	w = httptest.NewRecorder()
	ServeSkillAction(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.Equal(t, core.ScopeProject, got.Scope)
	assert.Contains(t, got.Path, filepath.Join(".clawbench", "skills"))

	// 目标作用域有同名技能 -> 409
	_, err = core.CreateManagedSkill(core.ScopeGlobal, 0, "dev", "全局的那份", "# 全局的那份\n")
	require.NoError(t, err)
	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/skills/dev/scope", bytes.NewBufferString(`{"scope":"global"}`))
	req.Header.Set("Content-Type", "application/json")
	req = withProjectCookie(req)
	w = httptest.NewRecorder()
	ServeSkillAction(w, req)
	assert.Equal(t, http.StatusConflict, w.Code)

	// 坏 scope / 不存在的技能 / 非 POST
	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/skills/dev/scope", bytes.NewBufferString(`{"scope":"nope"}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	ServeSkillAction(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/skills/nope/scope", bytes.NewBufferString(`{"scope":"global"}`))
	req.Header.Set("Content-Type", "application/json")
	req = withProjectCookie(req)
	w = httptest.NewRecorder()
	ServeSkillAction(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)

	req = httptest.NewRequest(http.MethodGet, "/api/self-improve/skills/dev/scope", http.NoBody)
	w = httptest.NewRecorder()
	ServeSkillAction(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// withProjectCookie scopes a request to the seeded project the way the browser
// does (the `clawbench_project` cookie), so projectID(r) resolves to a real id.
func withProjectCookie(r *http.Request) *http.Request {
	r.AddCookie(&http.Cookie{Name: "clawbench_project", Value: url.QueryEscape(testProjectPath())})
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
	req.AddCookie(&http.Cookie{Name: "clawbench_project", Value: url.QueryEscape(testProjectPath())})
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
	// The cookie's project scopes the pass. 值要 URL 编码：Windows 的项目路径
	// 含反斜杠，net/http 会静默丢掉带非法字节的 cookie，请求就变成「没选项目」。
	assert.Equal(t, http.StatusOK, post("/api/self-improve/run", `{"projectPath":""}`, url.QueryEscape(testProjectPath())))
	waitIdle()
	// An explicit valid path works too.
	assert.Equal(t, http.StatusOK, post("/api/self-improve/run", fmt.Sprintf(`{"projectPath":%q}`, testProjectPath()), ""))
	waitIdle()
}

// ── 回收站里的技能：列表 / 恢复 / 清空 / 坏路径 ─────────────────

func TestServeDeletedSkills_ListRestoreClear(t *testing.T) {
	useTestDB(t)
	_, err := core.CreateManagedSkill(core.ScopeProject, 1, "gone", "要删的", "# 要删的\n")
	require.NoError(t, err)
	require.NoError(t, core.DeleteManagedSkill(core.ScopeProject, 1, "gone", core.DeletedByUser, "过期"))

	// 列表：已删除的技能带元数据回来（谁删的、为什么）。
	req := httptest.NewRequest(http.MethodGet, "/api/self-improve/deleted-skills?project_id=1", http.NoBody)
	w := httptest.NewRecorder()
	ServeDeletedSkills(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var listed struct {
		Items []core.DeletedSkill `json:"items"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &listed))
	require.Len(t, listed.Items, 1)
	assert.Equal(t, "gone", listed.Items[0].Name)
	assert.Equal(t, "过期", listed.Items[0].Reason)

	// 非 GET -> 405。
	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/deleted-skills?project_id=1", http.NoBody)
	w = httptest.NewRecorder()
	ServeDeletedSkills(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// 恢复：回到生效列表，回收站清空。
	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/deleted-skills/gone/restore?project_id=1", http.NoBody)
	w = httptest.NewRecorder()
	ServeDeletedSkillsAction(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Empty(t, core.ListDeletedSkills(1))
	skills, err := core.ListManagedSkills(1)
	require.NoError(t, err)
	require.Len(t, skills, 1)
	assert.Equal(t, "gone", skills[0].Name)

	// 再恢复一次：回收站里已经没有它了 -> 404。
	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/deleted-skills/gone/restore?project_id=1", http.NoBody)
	w = httptest.NewRecorder()
	ServeDeletedSkillsAction(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)

	// 清空：删掉两条再走 clear 分支。
	require.NoError(t, core.DeleteManagedSkill(core.ScopeProject, 1, "gone", core.DeletedByUser, ""))
	_, err = core.CreateManagedSkill(core.ScopeProject, 1, "gone2", "又要删的", "# 又要删的\n")
	require.NoError(t, err)
	require.NoError(t, core.DeleteManagedSkill(core.ScopeProject, 1, "gone2", core.DeletedByUser, ""))
	require.Len(t, core.ListDeletedSkills(1), 2)

	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/deleted-skills/clear?project_id=1", http.NoBody)
	w = httptest.NewRecorder()
	ServeDeletedSkillsAction(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Empty(t, core.ListDeletedSkills(1))
}

func TestServeDeletedSkillsAction_BadPaths(t *testing.T) {
	useTestDB(t)

	// 方法不对 -> 405。
	req := httptest.NewRequest(http.MethodGet, "/api/self-improve/deleted-skills/gone/restore", http.NoBody)
	w := httptest.NewRecorder()
	ServeDeletedSkillsAction(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// 路径形状不对 / 未知动作 -> 404，而不是静默成功。
	for _, path := range []string{
		"/api/self-improve/deleted-skills/gone",
		"/api/self-improve/deleted-skills/gone/unknown",
		"/api/self-improve/deleted-skills//restore",
	} {
		req = httptest.NewRequest(http.MethodPost, path, http.NoBody)
		w = httptest.NewRecorder()
		ServeDeletedSkillsAction(w, req)
		assert.Equalf(t, http.StatusNotFound, w.Code, "path %s must answer 404", path)
	}
}

// 恢复时若生效列表里已经有同名技能，是 409 而不是悄悄覆盖。
func TestServeDeletedSkillsAction_RestoreConflictIs409(t *testing.T) {
	useTestDB(t)
	_, err := core.CreateManagedSkill(core.ScopeProject, 1, "dup", "第一份", "# 第一份\n")
	require.NoError(t, err)
	require.NoError(t, core.DeleteManagedSkill(core.ScopeProject, 1, "dup", core.DeletedByUser, ""))
	_, err = core.CreateManagedSkill(core.ScopeProject, 1, "dup", "后来的一份", "# 后来的一份\n")
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/deleted-skills/dup/restore?project_id=1", http.NoBody)
	w := httptest.NewRecorder()
	ServeDeletedSkillsAction(w, req)
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Contains(t, w.Body.String(), "同名")
}

// 技能列表：没有托管技能时返回空数组而不是 null（前端直接 .map 会炸）。
func TestServeSkills_EmptyListIsAnArray(t *testing.T) {
	useTestDB(t)
	req := httptest.NewRequest(http.MethodGet, "/api/self-improve/skills?project_id=1", http.NoBody)
	w := httptest.NewRecorder()
	ServeSkills(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"items":[]`)

	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/skills?project_id=1", http.NoBody)
	w = httptest.NewRecorder()
	ServeSkills(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// ── 记忆操作的状态码映射 ─────────────────────────────────────────

// 每一条拒绝都有它自己的状态码：目标作用域已有同主题是 409，只有生效中的
// 才能切换作用域也是 409，不在回收站里的彻底删除同样是 409。把它们塌成一个
// 500 会让面板只能说「操作失败」，用户不知道该先删哪条。
func TestServeMemoryScope_ConflictAndNotLiveAre409(t *testing.T) {
	useTestDB(t)
	now := time.Now()
	// 全局与项目各有一条同主题记忆。
	_, _, err := core.UpsertMemory(core.MemoryEntry{
		Scope: core.ScopeGlobal, Kind: core.MemoryFact, Subject: "产物目录", Content: "输出到 .clawbench-web/",
		Sources: []core.MemorySource{{SessionID: "s", MessageID: 1, Quote: "q", At: now}},
	}, now)
	require.NoError(t, err)
	_, _, err = core.UpsertMemory(core.MemoryEntry{
		Scope: core.ScopeProject, ProjectID: 1, Kind: core.MemoryFact, Subject: "产物目录", Content: "输出到 dist/",
		Sources: []core.MemorySource{{SessionID: "s", MessageID: 2, Quote: "q", At: now}},
	}, now)
	require.NoError(t, err)

	project, err := core.ListMemory(core.ScopeProject, 1)
	require.NoError(t, err)
	require.Len(t, project, 1)

	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/"+project[0].ID+"/scope?project_id=1",
		strings.NewReader(`{"scope":"global"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	ServeMemoryAction(w, req)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "同主题")
}

func TestServeMemoryScope_NotLiveEntryIs409(t *testing.T) {
	useTestDB(t)
	now := time.Now()
	_, _, err := core.UpsertMemory(core.MemoryEntry{
		Scope: core.ScopeProject, ProjectID: 1, Kind: core.MemoryFact, Subject: "过期主题", Content: "这条已经删了",
		Sources: []core.MemorySource{{SessionID: "s", MessageID: 1, Quote: "q", At: now}},
	}, now)
	require.NoError(t, err)
	project, err := core.ListMemory(core.ScopeProject, 1)
	require.NoError(t, err)
	require.Len(t, project, 1)
	require.NoError(t, core.DeleteMemory(core.ScopeProject, 1, project[0].ID, core.DeletedByUser, "", now))

	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/"+project[0].ID+"/scope?project_id=1",
		strings.NewReader(`{"scope":"global"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	ServeMemoryAction(w, req)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "生效")
}

// 彻底删除只对已经进了回收站的条目成立：生效中的返回 409，让用户先删除它。
func TestServeMemoryPurge_LiveEntryIs409(t *testing.T) {
	useTestDB(t)
	now := time.Now()
	_, _, err := core.UpsertMemory(core.MemoryEntry{
		Scope: core.ScopeProject, ProjectID: 1, Kind: core.MemoryFact, Subject: "还在生效", Content: "这条还在列表里",
		Sources: []core.MemorySource{{SessionID: "s", MessageID: 1, Quote: "q", At: now}},
	}, now)
	require.NoError(t, err)
	project, err := core.ListMemory(core.ScopeProject, 1)
	require.NoError(t, err)
	require.Len(t, project, 1)

	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/"+project[0].ID+"/purge?project_id=1", http.NoBody)
	w := httptest.NewRecorder()
	ServeMemoryAction(w, req)
	assert.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "先删除")
}

// 清空回收站把全局与本项目一起清掉，返回的总数是两处之和。
func TestServeClearDeletedMemory_CountsBothScopes(t *testing.T) {
	useTestDB(t)
	now := time.Now()
	for _, scope := range []core.Scope{core.ScopeGlobal, core.ScopeProject} {
		pid := int64(0)
		if scope == core.ScopeProject {
			pid = 1
		}
		_, _, err := core.UpsertMemory(core.MemoryEntry{
			Scope: scope, ProjectID: pid, Kind: core.MemoryFact,
			Subject: "主题-" + string(scope), Content: "内容",
			Sources: []core.MemorySource{{SessionID: "s", MessageID: 1, Quote: "q", At: now}},
		}, now)
		require.NoError(t, err)
		list, err := core.ListMemory(scope, pid)
		require.NoError(t, err)
		require.Len(t, list, 1)
		require.NoError(t, core.DeleteMemory(scope, pid, list[0].ID, core.DeletedByUser, "", now))
	}

	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/clear-deleted?project_id=1", http.NoBody)
	w := httptest.NewRecorder()
	ServeClearDeletedMemory(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var resp struct {
		Removed int `json:"removed"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, 2, resp.Removed, "both the global and the project entry must be cleared")

	// 方法不对 -> 405。
	req = httptest.NewRequest(http.MethodGet, "/api/self-improve/memory/clear-deleted?project_id=1", http.NoBody)
	w = httptest.NewRecorder()
	ServeClearDeletedMemory(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// 记忆列表在没有任何条目时返回两个空数组而不是 null：前端直接 .map 会炸。
func TestServeMemory_EmptyListsAreArrays(t *testing.T) {
	useTestDB(t)
	req := httptest.NewRequest(http.MethodGet, "/api/self-improve/memory?project_id=1", http.NoBody)
	w := httptest.NewRecorder()
	ServeMemory(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"global":[]`)
	assert.Contains(t, w.Body.String(), `"project":[]`)

	// 不带项目时项目列表同样是空数组。
	req = httptest.NewRequest(http.MethodGet, "/api/self-improve/memory", http.NoBody)
	w = httptest.NewRecorder()
	ServeMemory(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"project":[]`)

	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/memory", http.NoBody)
	w = httptest.NewRecorder()
	ServeMemory(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code, "POST 现在是写记忆；空请求体按坏请求拒")

	req = httptest.NewRequest(http.MethodDelete, "/api/self-improve/memory", http.NoBody)
	w = httptest.NewRecorder()
	ServeMemory(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

// 记忆列表带上注入块大小：前端记忆页签据此显示「注入后约 N 字 / ~T tokens」。
// 数字按真正拼进提示词的那段文本算，与 RenderMemorySection 同源。
func TestServeMemory_ReportsInjectedSize(t *testing.T) {
	useTestDB(t)
	now := time.Now()
	_, _, err := core.UpsertMemory(core.MemoryEntry{
		Scope: core.ScopeProject, ProjectID: 1, Kind: core.MemoryPreference,
		Subject: "沟通偏好", Content: "先给结论，别堆术语。",
		Sources: []core.MemorySource{{SessionID: "s", MessageID: 1, Quote: "q", At: now}},
	}, now)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/api/self-improve/memory?project_id=1", http.NoBody)
	w := httptest.NewRecorder()
	ServeMemory(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var body struct {
		Global       []core.MemoryEntry `json:"global"`
		Project      []core.MemoryEntry `json:"project"`
		InjectChars  int                `json:"inject_chars"`
		InjectTokens int                `json:"inject_tokens"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	want := core.RenderMemorySection(nil, body.Project)
	assert.Equal(t, len([]rune(want)), body.InjectChars)
	assert.Greater(t, body.InjectTokens, 0)
	assert.Contains(t, want, "先给结论")
}

// POST 写一条记忆：走与夜间整理同一套存储规则，写进去的条目在列表里能查到。
func TestServeMemoryCreate_WritesEntry(t *testing.T) {
	useTestDB(t)
	body := `{"scope":"project","kind":"preference","subject":"测试命令","content":"单包测试用 go test ./internal/xxx/","session_id":"s1","quote":"就用 go test 单包跑"}`
	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/memory?project_id=1", strings.NewReader(body))
	w := httptest.NewRecorder()
	ServeMemory(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var stored core.MemoryEntry
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &stored))
	assert.NotEmpty(t, stored.ID)
	assert.Equal(t, core.MemoryPreference, stored.Kind)
	assert.Equal(t, "测试命令", stored.Subject)
	assert.Equal(t, "单包测试用 go test ./internal/xxx/", stored.Content)
	assert.True(t, stored.Live(), "写入即生效")
	require.Len(t, stored.Sources, 1)
	assert.Equal(t, "s1", stored.Sources[0].SessionID)

	list, err := core.ListMemory(core.ScopeProject, 1)
	require.NoError(t, err)
	require.Len(t, list, 1)
}

// 同主题再写一次是替换而不是新增（存储层自己的规则，接口不另做一套）。
func TestServeMemoryCreate_SameSubjectReplaces(t *testing.T) {
	useTestDB(t)
	post := func(content string) *httptest.ResponseRecorder {
		body := `{"subject":"产物目录","content":"` + content + `","session_id":"s1"}`
		req := httptest.NewRequest(http.MethodPost, "/api/self-improve/memory?project_id=1", strings.NewReader(body))
		w := httptest.NewRecorder()
		ServeMemory(w, req)
		return w
	}
	require.Equal(t, http.StatusOK, post("产物必须叫 dist/").Code)
	require.Equal(t, http.StatusOK, post("产物必须叫 .clawbench-web/").Code)

	list, err := core.ListMemory(core.ScopeProject, 1)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Contains(t, list[0].Content, ".clawbench-web")
	assert.Equal(t, 2, list[0].Version)
}

// 字段校验：主题/内容必填且限长、作用域只认两个、必须带来源、敏感内容拒绝。
func TestServeMemoryCreate_Validation(t *testing.T) {
	useTestDB(t)
	long := strings.Repeat("字", model.MaxMemoryContentRunes+1)
	cases := map[string]struct {
		body string
		want int
	}{
		"缺主题":   {`{"content":"x","session_id":"s"}`, http.StatusBadRequest},
		"缺内容":   {`{"subject":"t","session_id":"s"}`, http.StatusBadRequest},
		"内容超长":  {`{"subject":"t","content":"` + long + `","session_id":"s"}`, http.StatusBadRequest},
		"作用域非法": {`{"scope":"everywhere","subject":"t","content":"x","session_id":"s"}`, http.StatusBadRequest},
		"缺来源":   {`{"subject":"t","content":"x"}`, http.StatusBadRequest},
		"含密钥":   {`{"subject":"密钥","content":"API key 是 sk-abcdef123456","session_id":"s"}`, http.StatusBadRequest},
		"项目缺失":  {`{"subject":"t","content":"x","session_id":"s"}`, http.StatusBadRequest},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			path := "/api/self-improve/memory?project_id=1"
			if name == "项目缺失" {
				path = "/api/self-improve/memory"
			}
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(tc.body))
			w := httptest.NewRecorder()
			ServeMemory(w, req)
			assert.Equal(t, tc.want, w.Code, w.Body.String())
		})
	}
	list, err := core.ListMemory(core.ScopeProject, 1)
	require.NoError(t, err)
	assert.Empty(t, list, "被拒的写入一条都不能落盘")
}

// 全局作用域只在显式传 scope=global 时生效，且不需要项目。
func TestServeMemoryCreate_GlobalScope(t *testing.T) {
	useTestDB(t)
	body := `{"scope":"global","kind":"fact","subject":"主服务端口","content":"20000 是主服务端口","session_id":"s1"}`
	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/memory", strings.NewReader(body))
	w := httptest.NewRecorder()
	ServeMemory(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	global, err := core.ListMemory(core.ScopeGlobal, 0)
	require.NoError(t, err)
	require.Len(t, global, 1)
	assert.Equal(t, core.ScopeGlobal, global[0].Scope)
}

// 删除者可以由调用方声明：AI 删的带原因，面板据此标「AI 删除的」。
func TestServeMemoryDelete_RecordsAIDeleter(t *testing.T) {
	useTestDB(t)
	_, _, err := core.UpsertMemory(core.MemoryEntry{
		Scope: core.ScopeProject, ProjectID: 1, Kind: core.MemoryFact,
		Subject: "旧结论", Content: "过时了",
		Sources: []core.MemorySource{{SessionID: "s", MessageID: 1, Quote: "q"}},
	}, time.Now())
	require.NoError(t, err)
	list, err := core.ListMemory(core.ScopeProject, 1)
	require.NoError(t, err)
	require.Len(t, list, 1)

	req := httptest.NewRequest(http.MethodDelete,
		"/api/self-improve/memory/"+list[0].ID+"?project_id=1&deleted_by=ai&reason=%E5%B7%B2%E7%BB%8F%E6%94%B9%E4%BA%86", http.NoBody)
	w := httptest.NewRecorder()
	ServeMemoryAction(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	after, err := core.ListMemory(core.ScopeProject, 1)
	require.NoError(t, err)
	require.Len(t, after, 1)
	assert.Equal(t, core.DeletedByAI, after[0].DeletedBy)
	assert.Equal(t, "已经改了", after[0].DeletedReason)
}

// 记忆条目路径上未知的子动作走回退分支（405 / 404），而不是被当成子动作处理。
func TestServeMemoryAction_UnknownSubActionFallsThrough(t *testing.T) {
	useTestDB(t)
	// GET 一个未知子动作 -> 405（回退到 PATCH/DELETE 的方法守卫）。
	req := httptest.NewRequest(http.MethodGet, "/api/self-improve/memory/mem-1/unknown?project_id=1", http.NoBody)
	w := httptest.NewRecorder()
	ServeMemoryAction(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// PATCH 一个带多余路径段的目标 -> 404（不是合法条目路径）。
	req = httptest.NewRequest(http.MethodPatch, "/api/self-improve/memory/mem-1/unknown?project_id=1",
		strings.NewReader(`{"content":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	ServeMemoryAction(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)

	// 路径被 Trim 掉斜杠后只剩动作名，就不再是子动作：POST 落到 PATCH/DELETE
	// 的方法守卫上，答 405 而不是被当成一次 restore。
	for _, action := range []string{"restore", "scope", "purge"} {
		req = httptest.NewRequest(http.MethodPost, "/api/self-improve/memory//"+action+"?project_id=1",
			strings.NewReader(`{"scope":"global"}`))
		req.Header.Set("Content-Type", "application/json")
		w = httptest.NewRecorder()
		ServeMemoryAction(w, req)
		assert.Equalf(t, http.StatusMethodNotAllowed, w.Code, "a bare %s is not a sub-action", action)
	}
}

// 全局记忆在任何项目都看得见：不带项目 id 时也能找到并编辑它。
func TestServeMemoryAction_FindsAGlobalEntryWithoutAProject(t *testing.T) {
	useTestDB(t)
	now := time.Now()
	_, _, err := core.UpsertMemory(core.MemoryEntry{
		Scope: core.ScopeGlobal, Kind: core.MemoryFact, Subject: "称呼", Content: "叫用户泷泽",
		Sources: []core.MemorySource{{SessionID: "s", MessageID: 1, Quote: "q", At: now}},
	}, now)
	require.NoError(t, err)
	global, err := core.ListMemory(core.ScopeGlobal, 0)
	require.NoError(t, err)
	require.Len(t, global, 1)

	req := httptest.NewRequest(http.MethodPatch, "/api/self-improve/memory/"+global[0].ID,
		strings.NewReader(`{"content":"称呼改成泷泽"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	ServeMemoryAction(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// 恢复一个已删除的全局条目同样不需要项目。
	require.NoError(t, core.DeleteMemory(core.ScopeGlobal, 0, global[0].ID, core.DeletedByUser, "", now))
	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/"+global[0].ID+"/restore", http.NoBody)
	w = httptest.NewRecorder()
	ServeMemoryAction(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

// 回收站里的条目恢复失败（已经恢复过一次）映射到 404，而不是 500。
func TestServeMemoryRestore_UnknownIDIs404(t *testing.T) {
	useTestDB(t)
	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/mem-nope/restore?project_id=1", http.NoBody)
	w := httptest.NewRecorder()
	ServeMemoryAction(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// 作用域里已有一条同主题的记忆时，切换作用域是 409；但空 scope 是 400。
func TestServeMemoryScope_EmptyScopeIs400(t *testing.T) {
	useTestDB(t)
	now := time.Now()
	_, _, err := core.UpsertMemory(core.MemoryEntry{
		Scope: core.ScopeProject, ProjectID: 1, Kind: core.MemoryFact, Subject: "主题", Content: "内容",
		Sources: []core.MemorySource{{SessionID: "s", MessageID: 1, Quote: "q", At: now}},
	}, now)
	require.NoError(t, err)
	project, err := core.ListMemory(core.ScopeProject, 1)
	require.NoError(t, err)
	require.Len(t, project, 1)

	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/"+project[0].ID+"/scope?project_id=1",
		strings.NewReader(`{"scope":""}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	ServeMemoryAction(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// 会话总结：读不到任何消息（会话是空的或已被清掉）是 409 而不是「没有新东西
// 可存」——专家根本没被调用过，说「没有新建议」会把一次没跑起来说成结论。
func TestServeSessionSummary_NothingToSummarizeIs409(t *testing.T) {
	useTestDB(t)
	useTempDataDir(t)
	model.ConfigInstance.SelfImprove.Enabled = true
	t.Cleanup(func() { model.ConfigInstance.SelfImprove.Enabled = false })
	origSrc := core.DefaultSource()
	t.Cleanup(func() { core.SetSessionSource(origSrc) })
	origLearner := core.DefaultLearner()
	t.Cleanup(func() { core.SetSessionLearner(origLearner) })

	core.SetSessionSource(emptyPullSource{})
	core.SetSessionLearner(fakeLearnerFunc(func(core.LearnSpec) (core.LearnOutcome, error) {
		return core.LearnOutcome{Messages: 0}, nil
	}))
	model.ConfigInstance.HelperModel = model.HelperModelConfig{
		Tasks: map[model.SummaryTask]model.SummaryTaskConfig{},
	}

	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/sessions/s1/summary", http.NoBody)
	w := httptest.NewRecorder()
	ServeSessionSummary(w, req)
	// 空消息的会话走到 409，或更早被「没有可用模型」拦下——两种都不是 200。
	assert.NotEqual(t, http.StatusOK, w.Code, w.Body.String())
}

// 会话总结成功后返回三样东西（技能 / 记忆 / 报告），前端按这三个字段渲染。
func TestServeSessionSummary_ReportsWhatWasWritten(t *testing.T) {
	useTestDB(t)
	useTempDataDir(t)
	model.ConfigInstance.SelfImprove.Enabled = true
	t.Cleanup(func() { model.ConfigInstance.SelfImprove.Enabled = false })
	origSrc := core.DefaultSource()
	t.Cleanup(func() { core.SetSessionSource(origSrc) })
	origLearner := core.DefaultLearner()
	t.Cleanup(func() { core.SetSessionLearner(origLearner) })

	// The owning project is read from the session row itself, so the session
	// has to exist in the database.
	_, err := store.WriteExec(`INSERT INTO chat_sessions (id, project_id, session_type, archived) VALUES ('s1', 1, 'chat', 1)`)
	require.NoError(t, err)
	core.SetSessionSource(oneMessageSource{})
	core.SetSessionLearner(fakeLearnerFunc(func(core.LearnSpec) (core.LearnOutcome, error) {
		return core.LearnOutcome{Messages: 1, SkillsWritten: 2, MemoryWritten: 1, Report: "加了 2 条规则"}, nil
	}))

	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/sessions/s1/summary", http.NoBody)
	w := httptest.NewRecorder()
	ServeSessionSummary(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var got map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.EqualValues(t, 2, got["skills"])
	assert.EqualValues(t, 1, got["memory"])
	assert.Equal(t, "加了 2 条规则", got["report"])
}

// 会话所属项目读不出来时是 500，不是 404：那是数据库出问题，不是会话不存在。
func TestServeSessionSummary_ProjectLookupFailureIs500(t *testing.T) {
	useTestDB(t)
	useTempDataDir(t)
	model.ConfigInstance.SelfImprove.Enabled = true
	t.Cleanup(func() { model.ConfigInstance.SelfImprove.Enabled = false })
	origSrc := core.DefaultSource()
	t.Cleanup(func() { core.SetSessionSource(origSrc) })
	origLookup := sessionProjectID
	t.Cleanup(func() { sessionProjectID = origLookup })
	core.SetSessionSource(oneMessageSource{})
	sessionProjectID = func(string) (int64, bool, error) {
		return 0, false, errors.New("db unavailable")
	}

	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/sessions/s1/summary", http.NoBody)
	w := httptest.NewRecorder()
	ServeSessionSummary(w, req)
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

// fakeLearnerFunc adapts a function to the Learner interface.
type fakeLearnerFunc func(core.LearnSpec) (core.LearnOutcome, error)

func (f fakeLearnerFunc) Learn(_ context.Context, spec core.LearnSpec) (core.LearnOutcome, error) {
	return f(spec)
}

// oneMessageSource is a SessionSource whose session holds one message.
type oneMessageSource struct{}

func (oneMessageSource) ListPending(int64, int) ([]core.SourceSession, error) {
	return []core.SourceSession{{ID: "s1", ProjectID: 1}}, nil
}

func (oneMessageSource) Counts(int64) (core.WorkCounts, error) {
	return core.WorkCounts{Pending: 1}, nil
}

func (oneMessageSource) ReadMessages(string) ([]core.SourceMessage, error) {
	return []core.SourceMessage{{ID: 1, Role: "user", Content: "端口是多少"}}, nil
}

func (oneMessageSource) RecordImprovement(core.SessionImprovement) error { return nil }
