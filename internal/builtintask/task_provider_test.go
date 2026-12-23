package builtintask

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/testfixtures"

	"github.com/stretchr/testify/require"
)

// builtinAgentClient is called with an agent that already passed
// builtinAgentAvailable, but it re-checks the provider: the endpoint is chosen
// here, and a nil provider would otherwise be dereferenced. Keeping the check
// local means the function is safe to call on its own.
func TestBuiltinAgentClient_RequiresAProvider(t *testing.T) {
	testfixtures.WithAgentMap(t)

	_, _, err := BuiltinAgentClient(&model.Agent{
		ID:      BuiltinAgentID,
		Name:    "ClawBench Agent",
		Backend: BuiltinAgentID,
	})
	require.Error(t, err, "an agent without a bound provider has no endpoint to call")
}

// TestRunBuiltinAgentTask_OutputBudgetComesFromTheProviderRow pins which of the
// conflicting catalog numbers a background task requests.
//
// The same model id is published by dozens of providers whose output limits
// disagree (64000 … 1048576 for deepseek-v4.1-flash in today's snapshot). A
// lookup across all of them once took the LARGEST, so a task asked opencode.ai
// for max_tokens=1048576 against its own 384000 limit and every call came back
// "[400001] request parameters are malformed". The budget belongs to the
// provider row being called.
func TestRunBuiltinAgentTask_OutputBudgetComesFromTheProviderRow(t *testing.T) {
	testfixtures.WithAgentMap(t)

	var requested atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var sent struct {
			MaxTokens int `json:"max_tokens"`
		}
		_ = json.NewDecoder(r.Body).Decode(&sent)
		requested.Store(int64(sent.MaxTokens))
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"ok"}}]}`+"\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	prevCatalog := model.CatalogSnapshot()
	model.ReplaceCatalog(&model.Catalog{Providers: map[string]model.CatalogProvider{
		"opencode-go":  {ID: "opencode-go", Models: []model.CatalogModel{{ID: "test-model", Output: 384000, Context: 1000000}}},
		"digitalocean": {ID: "digitalocean", Models: []model.CatalogModel{{ID: "test-model", Output: 1048576, Context: 1048576}}},
	}})
	t.Cleanup(func() { model.ReplaceCatalog(prevCatalog) })

	prevProviders := model.ListProviders()
	model.ReplaceProviders([]*model.Provider{{
		ID: 1, Name: "called", Protocol: model.ProviderProtocolOpenAI,
		// The fake endpoint speaks chat completions.
		WireAPI: model.ProviderWireChat,
		BaseURL: srv.URL, APIKey: "k", PresetID: "opencode-go",
		Models: []string{"test-model"}, DefaultModel: "test-model",
	}})
	t.Cleanup(func() { model.ReplaceProviders(prevProviders) })

	pid := int64(1)
	model.Agents[BuiltinAgentID] = &model.Agent{
		ID: BuiltinAgentID, Name: "ClawBench Agent", Backend: BuiltinAgentID,
		ProviderID: &pid, PreferredModel: "test-model",
		ToolPolicy: model.ToolPolicy{Allow: []string{model.CapFSRead}},
	}

	if _, err := RunBuiltinAgentTask(context.Background(), BuiltinAgentTask{
		Prompt: "x",
		Policy: model.ToolPolicy{Allow: []string{model.CapFSRead}},
	}); err != nil {
		t.Fatalf("run failed: %v", err)
	}
	require.Equal(t, int64(384000), requested.Load(),
		"the task must request the called provider's limit, not the largest published for the model id")
}
