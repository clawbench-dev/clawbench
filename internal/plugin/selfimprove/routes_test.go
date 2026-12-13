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

func TestServeSuggestions_FiltersByStatus(t *testing.T) {
	useTempDataDir(t)
	now := time.Now()
	require.NoError(t, core.SaveSuggestion(core.Suggestion{
		ID: "a", ProjectID: 3, Status: core.StatusPending, CreatedAt: now,
	}))
	require.NoError(t, core.SaveSuggestion(core.Suggestion{
		ID: "b", ProjectID: 3, Status: core.StatusRejected, CreatedAt: now,
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/self-improve/suggestions?status=pending&project_id=3", nil)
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
	req := httptest.NewRequest(http.MethodGet, "/api/self-improve/status", nil)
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
