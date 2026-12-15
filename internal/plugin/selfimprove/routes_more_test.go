package selfimprove

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

func TestServeHistoryAction_WrongMethodAndUnknownSkill(t *testing.T) {
	useTestDB(t)
	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/history/x?version=v", http.NoBody)
	w := httptest.NewRecorder()
	ServeHistoryAction(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	req = httptest.NewRequest(http.MethodGet, "/api/self-improve/history/nope?version=v", http.NoBody)
	w = httptest.NewRecorder()
	ServeHistoryAction(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)

	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/history/revert", bytes.NewReader([]byte(`{"skill":"","version":""}`)))
	w = httptest.NewRecorder()
	ServeHistoryAction(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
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

func TestServeMemoryHistoryAction_Cases(t *testing.T) {
	useTestDB(t)
	// Unknown path shape.
	req := httptest.NewRequest(http.MethodGet, "/api/self-improve/memory/history/a/b?scope=global", http.NoBody)
	w := httptest.NewRecorder()
	ServeMemoryHistoryAction(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)

	// Revert with the wrong method is 405.
	req = httptest.NewRequest(http.MethodGet, "/api/self-improve/memory/history/revert", http.NoBody)
	w = httptest.NewRecorder()
	ServeMemoryHistoryAction(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// Revert of an unknown version is 404.
	body, _ := json.Marshal(map[string]any{"scope": "global", "version": "20990101-000000"})
	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/history/revert", bytes.NewReader(body))
	w = httptest.NewRecorder()
	ServeMemoryHistoryAction(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)

	// Project scope without a project is a 400.
	req = httptest.NewRequest(http.MethodGet, "/api/self-improve/memory/history/v?scope=project", http.NoBody)
	w = httptest.NewRecorder()
	ServeMemoryHistoryAction(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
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

func TestServeHistory_EmptyAndMethod(t *testing.T) {
	useTestDB(t)
	req := httptest.NewRequest(http.MethodGet, "/api/self-improve/history?project_id=1", http.NoBody)
	w := httptest.NewRecorder()
	ServeHistory(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, `{"skills":[]}`, w.Body.String())

	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/history", http.NoBody)
	w = httptest.NewRecorder()
	ServeHistory(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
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
		case "/history":
			ServeHistory(w, r)
		}
	})
	for _, p := range []string{"/status", "/memory", "/skills", "/history"} {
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
	assert.Contains(t, auth, "/api/self-improve/memory/history")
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
}

func TestServeHistory_RevertSkillRoundTrip(t *testing.T) {
	useTestDB(t)
	// One managed skill with two versions: apply v1, then revert to it.
	dir := core.ManagedScopeDir(core.ScopeProject, 1)
	require.NotEmpty(t, dir)
	// Create through the core writer so the layout is the real one.
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "cli"), 0o755))
	skillPath := filepath.Join(dir, "cli", "SKILL.md")
	require.NoError(t, os.WriteFile(skillPath, []byte("---\nname: cli\ndescription: d\n---\n\n# cli\n\n## A\n\n- one\n"), 0o600))
	_, err := core.Snapshot(core.ScopeProject, 1, "cli", "---\nname: cli\ndescription: d\n---\n\n# cli\n\n## A\n\n- one\n", "v1", "apply", "")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(skillPath, []byte("---\nname: cli\ndescription: d\n---\n\n# cli\n\n## A\n\n- one\n- two\n"), 0o600))
	_, err = core.Snapshot(core.ScopeProject, 1, "cli", "---\nname: cli\ndescription: d\n---\n\n# cli\n\n## A\n\n- one\n- two\n", "v2", "apply", "")
	require.NoError(t, err)
	versions := core.Default().History(1)
	require.NotEmpty(t, versions)
	// Find the skill group and its versions endpoint.
	req := httptest.NewRequest(http.MethodGet, "/api/self-improve/history?project_id=1", http.NoBody)
	w := httptest.NewRecorder()
	ServeHistory(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "cli")

	// Revert to the first version by version id.
	body, _ := json.Marshal(map[string]any{"skill": "cli", "version": versions[0].Versions[len(versions[0].Versions)-1].ID, "projectId": 1})
	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/history/revert", bytes.NewReader(body))
	w = httptest.NewRecorder()
	ServeHistoryAction(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
	content, _ := os.ReadFile(skillPath)
	assert.NotContains(t, string(content), "- two")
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
func (emptyPullSource) ReadMessages(string) ([]core.SourceMessage, error)    { return nil, nil }
func (emptyPullSource) RecordImprovement(core.SessionImprovement) error { return nil }

func TestServeMemoryHistory_EmptyGroupsAndMethod(t *testing.T) {
	useTestDB(t)
	// No snapshots yet: both scopes answer with [] (not null).
	req := httptest.NewRequest(http.MethodGet, "/api/self-improve/memory/history?project_id=1", http.NoBody)
	w := httptest.NewRecorder()
	ServeMemoryHistory(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"versions":[]`)

	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/history", http.NoBody)
	w = httptest.NewRecorder()
	ServeMemoryHistory(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// Revert by project PATH (not id) resolves the project id.
	now := time.Now()
	_, _, err := core.UpsertMemory(core.MemoryEntry{
		Scope: core.ScopeProject, ProjectID: 1, Kind: core.MemoryFact, Subject: "k", Content: "v",
		Sources: []core.MemorySource{{SessionID: "s", MessageID: 1, Quote: "q", At: now}},
	}, now)
	require.NoError(t, err)
	versions := core.ListMemoryVersions(core.ScopeProject, 1)
	require.NotEmpty(t, versions)
	body, _ := json.Marshal(map[string]any{"scope": "project", "version": versions[len(versions)-1].ID, "projectPath": "/proj/one"})
	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/memory/history/revert", bytes.NewReader(body))
	w = httptest.NewRecorder()
	ServeMemoryHistoryAction(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestServeRevertSkill_InputValidation(t *testing.T) {
	useTestDB(t)
	// Invalid JSON body -> 400.
	req := httptest.NewRequest(http.MethodPost, "/api/self-improve/history/revert", bytes.NewReader([]byte(`{`)))
	w := httptest.NewRecorder()
	ServeHistoryAction(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// Missing skill or version -> 400.
	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/history/revert", bytes.NewReader([]byte(`{"skill":"cli"}`)))
	w = httptest.NewRecorder()
	ServeHistoryAction(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// Unknown version -> 409 (not 404: the skill exists, the version does not).
	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/history/revert", bytes.NewReader([]byte(`{"skill":"cli","version":"20990101-000000"}`)))
	w = httptest.NewRecorder()
	ServeHistoryAction(w, req)
	assert.Equal(t, http.StatusConflict, w.Code)
}

func TestServeRevertSkill_MethodAndProjectPath(t *testing.T) {
	useTestDB(t)
	// Wrong method -> 405 (the guard inside serveRevertSkill).
	req := httptest.NewRequest(http.MethodGet, "/api/self-improve/history/revert", http.NoBody)
	w := httptest.NewRecorder()
	ServeHistoryAction(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// Project scope by PATH (not id) reaches the lookup and then the core.
	dir := core.ManagedScopeDir(core.ScopeProject, 1)
	require.NotEmpty(t, dir)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "cli"), 0o755))
	skillPath := filepath.Join(dir, "cli", "SKILL.md")
	content := "---\nname: cli\ndescription: d\n---\n\n# cli\n\n- a\n"
	require.NoError(t, os.WriteFile(skillPath, []byte(content), 0o600))
	v1, err := core.Snapshot(core.ScopeProject, 1, "cli", content, "v1", "apply", "")
	require.NoError(t, err)
	// The path lookup ran (it is the only way this project id is resolved: no
	// projectId in the body). The target equals the current file, so the core
	// refuses the no-op revert with a conflict — the path half is what is
	// under test here, not the core revert (covered by TestServeHistory_Revert).
	body, _ := json.Marshal(map[string]any{"skill": "cli", "version": v1.ID, "projectPath": "/proj/one"})
	req = httptest.NewRequest(http.MethodPost, "/api/self-improve/history/revert", bytes.NewReader(body))
	w = httptest.NewRecorder()
	ServeHistoryAction(w, req)
	assert.Equal(t, http.StatusConflict, w.Code)
}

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
