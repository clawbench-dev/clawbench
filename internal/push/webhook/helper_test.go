package webhook

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"clawbench/internal/model"
)

// The SMS helper scene follows the helper model table: its own binding wins,
// an unset one falls back to the general helper model.
func TestSMSUsesHelperModelScene(t *testing.T) {
	prevTasks := model.ConfigInstance.HelperModel.Tasks
	prevProviders := model.ListProviders()
	t.Cleanup(func() {
		model.ConfigInstance.HelperModel.Tasks = prevTasks
		model.ReplaceProviders(prevProviders)
	})
	var got atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Model string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		got.Store(req.Model)
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"摘要"}}]}`)
	}))
	defer srv.Close()
	general, scene := int64(44), int64(45)
	model.ReplaceProviders([]*model.Provider{
		{ID: general, Name: "general", Protocol: model.ProviderProtocolOpenAI, BaseURL: srv.URL},
		{ID: scene, Name: "scene", Protocol: model.ProviderProtocolOpenAI, BaseURL: srv.URL},
	})
	model.ConfigInstance.HelperModel = model.HelperModelConfig{ProviderID: &general, Model: "general-model"}

	run := func() string {
		got.Store("")
		if out := (completion{name: "会话", reply: longReply}).summary(context.Background(), "done", nil); out != "会话 · 摘要" {
			t.Fatalf("summary = %q", out)
		}
		return got.Load().(string)
	}
	model.ConfigInstance.HelperModel.Tasks = nil
	if m := run(); m != "general-model" {
		t.Fatalf("fallback model = %q, want general helper model", m)
	}
	model.SetHelperModelTask(model.SummaryTaskSMSSummary, &scene, "sms-scene-model")
	if m := run(); m != "sms-scene-model" {
		t.Fatalf("scene model = %q, want its own binding", m)
	}
}
