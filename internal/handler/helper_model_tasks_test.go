package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/service"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// PATCH 一个场景自己的模型（helper_model.tasks.<scene>）。
//
// 这条路径是「每个场景单独配」的全部入口：辅助模型页的每一行、各模块设置
// 面板里的那一行、工具页的翻译两行发的都是它。这里的测试存在的原因是它曾经
// 整个不通 —— helper_model.tasks 被当成"可 PATCH 的叶子"登记进白名单，
// validatePatchFields 于是对每一次请求都回
// `field 'helper_model.tasks' must be a scalar value, not an object`，
// 用户点哪一行都没反应，而所有既有测试还都是绿的（它们只覆盖了 model 层的
// 纯函数，没有一条走 handler）。
func patchHelperModelTasks(t *testing.T, tasks map[string]any) {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"helper_model": map[string]any{"tasks": tasks},
	})
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	require.Equal(t, http.StatusOK, w.Code, "PATCH scene model should succeed: %s", w.Body.String())
}

// testHelperProvider registers a provider that can back an auxiliary model and
// returns its id.
func testHelperProvider(t *testing.T, baseURL string, models ...string) int64 {
	t.Helper()
	pid := int64(4242)
	model.ReplaceProviders([]*model.Provider{{
		ID:       pid,
		Name:     "test-gw",
		Protocol: model.ProviderProtocolOpenAI,
		BaseURL:  baseURL,
		APIKey:   "sk-test",
		Models:   models,
	}})
	t.Cleanup(func() { model.ReplaceProviders(nil) })
	return pid
}

// 一个场景的模型要能真的存下来 —— 这是「每个场景单独配」的基本断言。
func TestHelperModelTasks_PatchSucceeds(t *testing.T) {
	cleanup := setupPersistTestEnv(t)
	defer cleanup()
	pid := testHelperProvider(t, "https://gw.example/v1")

	patchHelperModelTasks(t, map[string]any{
		"next_step": map[string]any{"provider_id": pid, "model": "gpt-4o-mini"},
	})

	stored, ok := model.ConfigInstance.HelperModel.Tasks[model.SummaryTaskNextStep]
	require.True(t, ok, "the scene's own model must be stored")
	require.NotNil(t, stored.ProviderID)
	assert.Equal(t, pid, *stored.ProviderID)
	assert.Equal(t, "gpt-4o-mini", stored.Model)
}

// 只改一个场景不能把别的场景一起抹掉（PATCH 是按 key 逐个处理的）。
func TestHelperModelTasks_PatchLeavesOtherScenesAlone(t *testing.T) {
	cleanup := setupPersistTestEnv(t)
	defer cleanup()
	pid := testHelperProvider(t, "https://gw.example/v1")

	patchHelperModelTasks(t, map[string]any{
		"next_step":   map[string]any{"provider_id": pid, "model": "a"},
		"auto_rename": map[string]any{"provider_id": pid, "model": "b"},
	})
	patchHelperModelTasks(t, map[string]any{
		"next_step": map[string]any{"provider_id": pid, "model": "c"},
	})

	tasks := model.ConfigInstance.HelperModel.Tasks
	require.Len(t, tasks, 2, "both scenes must survive")
	assert.Equal(t, "c", tasks[model.SummaryTaskNextStep].Model)
	assert.Equal(t, "b", tasks[model.SummaryTaskAutoRename].Model,
		"the scene not in the second patch must keep its value")
}

// null 清掉一个场景 → 它回到跟随通用辅助模型。
//
// 必须是「真的删掉」，不能留下一个 tasks.<scene>: {} 的空条目：那个条目会
// 写进 config.yaml，用户看得见却没人读（buildConfigHelperTasks 跳过
// ProviderID == nil 的条目），正是这次改动注释里说要避免的陷阱。
func TestHelperModelTasks_NullClearsTheScene(t *testing.T) {
	cleanup := setupPersistTestEnv(t)
	defer cleanup()
	pid := testHelperProvider(t, "https://gw.example/v1")

	patchHelperModelTasks(t, map[string]any{
		"next_step": map[string]any{"provider_id": pid, "model": "gpt-4o-mini"},
	})
	require.Len(t, model.ConfigInstance.HelperModel.Tasks, 1)

	patchHelperModelTasks(t, map[string]any{"next_step": nil})

	_, still := model.ConfigInstance.HelperModel.Tasks[model.SummaryTaskNextStep]
	assert.False(t, still, "the scene entry must be deleted, not emptied")
	assert.Empty(t, model.ConfigInstance.HelperModel.Tasks,
		"no empty entry may be left behind")
}

// 「全部用同一个」= 清空所有场景自己的配置。
func TestHelperModelTasks_ClearAll(t *testing.T) {
	cleanup := setupPersistTestEnv(t)
	defer cleanup()
	pid := testHelperProvider(t, "https://gw.example/v1")

	patchHelperModelTasks(t, map[string]any{
		"next_step":   map[string]any{"provider_id": pid, "model": "a"},
		"auto_rename": map[string]any{"provider_id": pid, "model": "b"},
	})
	require.Len(t, model.ConfigInstance.HelperModel.Tasks, 2)

	body := `{"helper_model":{"tasks_cleared":true}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)
	require.Equal(t, http.StatusOK, w.Code, "PATCH tasks_cleared should succeed: %s", w.Body.String())

	assert.Empty(t, model.ConfigInstance.HelperModel.Tasks,
		"「全部用同一个」= clears every scene's own config")
}

// 不认识的场景名要被拒，而不是存下来（存了也没人读）。
func TestHelperModelTasks_UnknownSceneIsRejected(t *testing.T) {
	cleanup := setupPersistTestEnv(t)
	defer cleanup()
	pid := testHelperProvider(t, "https://gw.example/v1")

	body := fmt.Sprintf(
		`{"helper_model":{"tasks":{"not_a_scene":{"provider_id":%d,"model":"m"}}}}`, pid)
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code,
		"an unknown scene name must be rejected, not stored")
}

// 绑定一个不能用的提供商也要拒（协议不支持 / 没端点 / 模型不在清单）。
func TestHelperModelTasks_InvalidProviderIsRejected(t *testing.T) {
	cleanup := setupPersistTestEnv(t)
	defer cleanup()
	pid := testHelperProvider(t, "https://gw.example/v1", "only-this-model")

	body := fmt.Sprintf(
		`{"helper_model":{"tasks":{"next_step":{"provider_id":%d,"model":"not-in-list"}}}}`, pid)
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)

	assert.Equal(t, http.StatusBadRequest, w.Code,
		"a model the provider does not serve must be rejected")
}

// 第一次给场景配模型时 Tasks 是 nil —— 直接赋值会 panic。
func TestHelperModelTasks_FirstPatchDoesNotPanic(t *testing.T) {
	cleanup := setupPersistTestEnv(t)
	defer cleanup()
	pid := testHelperProvider(t, "https://gw.example/v1")

	// 明确先清成 nil：零值 Config 的 Tasks 本来就是 nil。
	model.ConfigInstance.HelperModel.Tasks = nil

	require.NotPanics(t, func() {
		patchHelperModelTasks(t, map[string]any{
			"next_step": map[string]any{"provider_id": pid, "model": "gpt-4o-mini"},
		})
	}, "writing the first scene must not panic on a nil map")
}

// GET /api/config 要把场景表回显出来（设置页据此显示「已单独配 N / 10」）。
func TestHelperModelTasks_GetEchoesTasks(t *testing.T) {
	cleanup := setupPersistTestEnv(t)
	defer cleanup()
	pid := testHelperProvider(t, "https://gw.example/v1")

	patchHelperModelTasks(t, map[string]any{
		"next_step": map[string]any{"provider_id": pid, "model": "gpt-4o-mini"},
	})

	req := httptest.NewRequest(http.MethodGet, "/api/config", nil)
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)
	require.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	helperModel, ok := resp["helper_model"].(map[string]any)
	require.True(t, ok, "GET must carry helper_model")
	tasks, ok := helperModel["tasks"].(map[string]any)
	require.True(t, ok, "GET must carry helper_model.tasks")

	entry, ok := tasks["next_step"].(map[string]any)
	require.True(t, ok, "the scene just patched must be echoed")
	assert.Equal(t, "gpt-4o-mini", entry["model"])
}

// 只配场景模型（tasks.app_ask）、通用辅助模型留空：顺便问问必须能用。
func TestAskOnce_SceneOnlyAppAskIsConfigured(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"scene answer"}}]}`))
	}))
	defer srv.Close()
	model.ReplaceProviders([]*model.Provider{{
		ID: 4242, Name: "ask-gw", Protocol: model.ProviderProtocolOpenAI,
		BaseURL: srv.URL, APIKey: "sk-test", Models: []string{"ask-model"},
	}})
	prev := model.ConfigInstance.HelperModel
	t.Cleanup(func() { model.ConfigInstance.HelperModel = prev; model.ReplaceProviders(nil) })

	pid := int64(4242)
	// 通用留空，只配 app_ask。
	model.ConfigInstance.HelperModel = model.HelperModelConfig{
		Tasks: map[model.SummaryTask]model.SummaryTaskConfig{
			model.SummaryTaskAppAsk: {ProviderID: &pid, Model: "ask-model"},
		},
	}
	answer, err := askOnce(context.Background(), "what is this")
	require.NoError(t, err, "a scene-only app_ask config must be usable")
	assert.Equal(t, "scene answer", answer)

	// 场景换成别的（如只配 next_step）时 app_ask 仍应报未配置。
	model.ConfigInstance.HelperModel = model.HelperModelConfig{
		Tasks: map[model.SummaryTask]model.SummaryTaskConfig{
			model.SummaryTaskNextStep: {ProviderID: &pid, Model: "ask-model"},
		},
	}
	_, err = askOnce(context.Background(), "what is this")
	assert.ErrorIs(t, err, service.ErrSummaryModelNotConfigured)
}

// 「全部用同一个」的控制键 tasks_cleared 不能被写进 config.yaml。
func TestHelperModelTasks_ClearAllDoesNotPersistControlKey(t *testing.T) {
	cleanup := setupPersistTestEnv(t)
	defer cleanup()
	pid := testHelperProvider(t, "https://gw.example/v1")

	patchHelperModelTasks(t, map[string]any{
		"next_step": map[string]any{"provider_id": pid, "model": "a"},
	})
	body := `{"helper_model":{"tasks_cleared":true}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)
	require.Equal(t, http.StatusOK, w.Code, "PATCH tasks_cleared should succeed: %s", w.Body.String())

	data, err := os.ReadFile(filepath.Join(model.DataDir, "config", "config.yaml"))
	require.NoError(t, err)
	assert.NotContains(t, string(data), "tasks_cleared",
		"tasks_cleared is a PATCH instruction, not config; it must not reach config.yaml")
}

// 清空通用辅助模型（provider_id: null）时必须同时清掉 legacy api/format：
// 内存里 SummaryEndpoint 不再回落到旧端点，磁盘上的旧键也要删掉。
func TestHelperModel_ProviderNullClearsLegacyEndpoint(t *testing.T) {
	cleanup := setupPersistTestEnv(t)
	defer cleanup()

	prev := model.ConfigInstance.HelperModel
	t.Cleanup(func() { model.ConfigInstance.HelperModel = prev })
	model.ConfigInstance.HelperModel = model.HelperModelConfig{
		Model:  "old-model",
		Format: "openai",
		API:    model.APIConfig{BaseURL: "https://legacy.example/v1", Key: "k"},
	}
	// 磁盘上也有旧块（模拟升级自 ai_summary 的安装）。
	cfgPath := filepath.Join(model.DataDir, "config", "config.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(cfgPath), 0o755))
	require.NoError(t, os.WriteFile(cfgPath, []byte("helper_model:\n  model: old-model\n  format: openai\n  api:\n    base_url: https://legacy.example/v1\n    key: k\n"), 0o600))

	body := `{"helper_model":{"provider_id":null,"model":""}}`
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	w := callHandler(ServeConfig, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	assert.False(t, model.ConfigInstance.HelperModel.SummaryConfigured(),
		"clearing provider_id must make the model unconfigured, even with a legacy api block")
	assert.Empty(t, model.ConfigInstance.HelperModel.API.BaseURL)
	assert.Empty(t, model.ConfigInstance.HelperModel.Format)

	data, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "legacy.example", "the legacy api block must be removed from disk")
}

func patchRawConfig(t *testing.T, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPatch, "/api/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	withAuthCookie(req, model.SessionToken)
	return callHandler(ServeConfig, req)
}

// 场景条目没有 provider_id（只带 model）或 model 非字符串都要 400，不能静默丢弃。
func TestHelperModelTasks_InvalidShapesRejected(t *testing.T) {
	cleanup := setupPersistTestEnv(t)
	defer cleanup()
	pid := testHelperProvider(t, "https://gw.example/v1", "only-model")

	w := patchRawConfig(t, `{"helper_model":{"tasks":{"next_step":{"model":"gpt-4o"}}}}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, "model without provider_id must be rejected")
	assert.Empty(t, model.ConfigInstance.HelperModel.Tasks)

	w = patchRawConfig(t, fmt.Sprintf(`{"helper_model":{"tasks":{"next_step":{"provider_id":%d,"model":123}}}}`, pid))
	assert.Equal(t, http.StatusBadRequest, w.Code, "a non-string model must be rejected")

	// provider_id null means "clear the scene": a model echoed alongside it is
	// ignored rather than rejected (older clients send the whole entry).
	w = patchRawConfig(t, fmt.Sprintf(`{"helper_model":{"tasks":{"next_step":{"provider_id":%d,"model":"only-model"}}}}`, pid))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	w = patchRawConfig(t, `{"helper_model":{"tasks":{"next_step":{"provider_id":null,"model":"x"}}}}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	_, ok := model.ConfigInstance.HelperModel.Tasks[model.SummaryTaskNextStep]
	assert.False(t, ok, "provider_id null clears the scene entry even when a model is echoed")

	w = patchRawConfig(t, fmt.Sprintf(`{"helper_model":{"tasks":{"next_step":{"provider_id":%d,"model":"only-model"}}}}`, pid))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "only-model", model.ConfigInstance.HelperModel.Tasks[model.SummaryTaskNextStep].Model)

	// 换提供商但沿用旧 model：旧 model 不在新提供商的模型表里 → 400，不能绕过校验。
	model.ReplaceProviders([]*model.Provider{
		{ID: pid, Name: "test-gw", Protocol: model.ProviderProtocolOpenAI, BaseURL: "https://gw.example/v1", APIKey: "k", Models: []string{"only-model"}},
		{ID: 4243, Name: "other-gw", Protocol: model.ProviderProtocolOpenAI, BaseURL: "https://gw2.example/v1", APIKey: "k", Models: []string{"other-model"}},
	})
	w = patchRawConfig(t, `{"helper_model":{"tasks":{"next_step":{"provider_id":4243}}}}`)
	assert.Equal(t, http.StatusBadRequest, w.Code, "carried-over model must be validated against the new provider")
	assert.Equal(t, "only-model", model.ConfigInstance.HelperModel.Tasks[model.SummaryTaskNextStep].Model,
		"a rejected patch must not change the stored entry")

	// 新提供商的清单里没有旧 model 时（未列清单），沿用旧 model 可以成功。
	model.ReplaceProviders([]*model.Provider{
		{ID: pid, Name: "test-gw", Protocol: model.ProviderProtocolOpenAI, BaseURL: "https://gw.example/v1", APIKey: "k", Models: []string{"only-model"}},
		{ID: 4243, Name: "other-gw", Protocol: model.ProviderProtocolOpenAI, BaseURL: "https://gw2.example/v1", APIKey: "k"},
	})
	w = patchRawConfig(t, `{"helper_model":{"tasks":{"next_step":{"provider_id":4243}}}}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	entry := model.ConfigInstance.HelperModel.Tasks[model.SummaryTaskNextStep]
	require.NotNil(t, entry.ProviderID)
	assert.Equal(t, int64(4243), *entry.ProviderID)
	assert.Equal(t, "only-model", entry.Model, "switching provider without a model keeps the stored model")
}
