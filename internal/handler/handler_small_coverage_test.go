package handler

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/skill"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServeCardAnswerBodyAndProjectErrors(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	// Invalid JSON body.
	req := projectCookie(httptest.NewRequest(http.MethodPost, "/api/cards/answer",
		strings.NewReader("{not-json")), env.ProjectDir)
	req.Header.Set("Content-Type", "application/json")
	assertStatus(t, callHandler(ServeCardAnswer, req), http.StatusBadRequest)

	// Missing project cookie.
	req = newRequest(t, http.MethodPost, "/api/cards/answer", map[string]any{
		"sessionId": "s", "cardId": "c",
	})
	assertStatus(t, callHandler(ServeCardAnswer, req), http.StatusForbidden)

	// Session belongs to a different project.
	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "T", "", "", "default", "chat")
	require.NoError(t, err)
	req = projectCookie(newRequest(t, http.MethodPost, "/api/cards/answer", map[string]any{
		"sessionId": sessionID, "cardId": "c",
		"answers": []map[string]any{{"id": "q1", "selected": []string{"A"}}},
	}), env.WatchDir+"/other-project")
	assertStatus(t, callHandler(ServeCardAnswer, req), http.StatusNotFound)
}

func TestServeAgentsCreateFailureDefaultBranch(t *testing.T) {
	defer setupAgentTestEnv(t)()

	if _, err := store.WriteDB().Exec(`CREATE TRIGGER block_agent_insert BEFORE INSERT ON agents
		BEGIN SELECT RAISE(ABORT, 'boom'); END`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	req := newRequest(t, http.MethodPost, "/api/agents", map[string]any{
		"harness_id": "codebuddy", "name": "Broken Create",
	})
	assertStatus(t, callHandler(ServeAgents, req), http.StatusInternalServerError)
}

func TestServeAgentsCreateCustomACPReservedName(t *testing.T) {
	defer setupAgentTestEnv(t)()

	origNick := model.UserNickname
	model.UserNickname = "老板"
	t.Cleanup(func() { model.UserNickname = origNick })

	req := newRequest(t, http.MethodPost, "/api/agents", map[string]any{
		"name": "老板", "acp_command": "my-acp --serve",
	})
	rec := callHandler(ServeAgents, req)
	assertStatus(t, rec, http.StatusConflict)
	assert.Contains(t, rec.Body.String(), "AgentNameReserved")
}

func TestServeSecretRotateError(t *testing.T) {
	defer setupSecretsHandlerTest(t)()

	origDataDir := model.DataDir
	model.DataDir = ""
	t.Cleanup(func() { model.DataDir = origDataDir })

	req := newRequest(t, http.MethodPost, "/api/secrets/rotate-key", nil)
	assertStatus(t, callHandler(ServeSecretRotate, req), http.StatusInternalServerError)
}

func TestServeSkillsWriteBodyAndProjectErrors(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	// Body larger than the limit makes ReadAll fail.
	big := bytes.Repeat([]byte("a"), maxSkillsWriteBody+1)
	req := httptest.NewRequest(http.MethodPost, "/api/skills/write", bytes.NewReader(big))
	assertStatus(t, callHandler(ServeSkillsWrite, req), http.StatusBadRequest)

	// A project cookie that cannot be resolved is rejected.
	if _, err := store.WriteDB().Exec("DROP TABLE projects"); err != nil {
		t.Fatalf("drop projects: %v", err)
	}
	req = newRequest(t, http.MethodPost, "/api/skills/write", map[string]any{})
	req = withProjectCookie(req, "/some/project")
	assertStatus(t, callHandler(ServeSkillsWrite, req), http.StatusBadRequest)
}

func TestCertFingerprintNil(t *testing.T) {
	assert.Equal(t, "", certFingerprint(nil))
}

func TestAutoProbeEmptyIDHelpers(t *testing.T) {
	resetAutoProbeBookkeeping("")
	clearACPInitialized("")
	clearHarnessACPInitialized("")
	resetAgentRuntimeState("")
}

func TestAutoProbeHelperPersistenceErrors(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	if _, err := env.OrigDB.Exec("DROP TABLE agents"); err != nil {
		t.Fatalf("drop agents: %v", err)
	}
	if _, err := env.OrigDB.Exec("DROP TABLE harnesses"); err != nil {
		t.Fatalf("drop harnesses: %v", err)
	}
	// Both helpers log the persistence failure instead of aborting.
	clearACPInitialized("cov-agent")
	clearHarnessACPInitialized("cov-h")
}

func TestAppOwnedAgentIDs(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	model.Agents["app-agent"] = &model.Agent{ID: "app-agent", Name: "App Agent", SourceApp: "app-x"}
	model.AgentList = append(model.AgentList, model.Agents["app-agent"])

	assert.Equal(t, []string{"app-agent"}, appOwnedAgentIDs("app-x"))
	assert.Empty(t, appOwnedAgentIDs("other"))
}

func TestPruneAllChecklistsErrors(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	origDataDir := model.DataDir
	model.DataDir = t.TempDir()
	t.Cleanup(func() { model.DataDir = origDataDir })
	skill.ResetForTest()
	t.Cleanup(skill.ResetForTest)
	skill.Global().ScanAll()

	if _, err := store.WriteDB().Exec("DROP TABLE agents"); err != nil {
		t.Fatalf("drop agents: %v", err)
	}
	// Every prune fails against the missing table; each failure is logged and
	// the loop continues instead of panicking or aborting.
	pruneAllChecklists()
}
