package builtintask

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"clawbench/internal/agentcore"
	"clawbench/internal/model"
	"clawbench/internal/testfixtures"
)

// TestBuiltinAgentAvailable_ReportsWhyNot pins the three independent reasons the
// built-in agent can be unusable.
//
// The caller shows a different remedy for each ("install it", "enable it", "bind
// a provider"), so collapsing them into one error would leave the user guessing.
func TestBuiltinAgentAvailable_ReportsWhyNot(t *testing.T) {
	tests := []struct {
		name  string
		agent *model.Agent
		want  string
	}{
		{name: "absent", agent: nil, want: "not installed"},
		{name: "disabled", agent: &model.Agent{ID: BuiltinAgentID, Disabled: true}, want: "disabled"},
		{name: "no provider", agent: &model.Agent{ID: BuiltinAgentID}, want: "模型提供商"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			testfixtures.WithAgentMap(t)
			if tc.agent == nil {
				delete(model.Agents, BuiltinAgentID)
			} else {
				model.Agents[BuiltinAgentID] = tc.agent
			}

			_, err := BuiltinAgentAvailableErr()
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q in %q", tc.want, err.Error())
			}
			if BuiltinAgentAvailable() {
				t.Fatal("BuiltinAgentAvailable must agree with BuiltinAgentAvailableErr")
			}
		})
	}
}

func TestBuiltinAgentAvailable_TrueWithProvider(t *testing.T) {
	testfixtures.WithAgentMap(t)
	pid := int64(1)
	model.ReplaceProviders([]*model.Provider{{
		ID: pid, Name: "test", Protocol: model.ProviderProtocolOpenAI,
		BaseURL: "http://127.0.0.1:1", APIKey: "k", Models: []string{"m"}, DefaultModel: "m",
	}})
	t.Cleanup(func() { model.ReplaceProviders(nil) })
	model.Agents[BuiltinAgentID] = &model.Agent{ID: BuiltinAgentID, ProviderID: &pid}

	if !BuiltinAgentAvailable() {
		t.Fatal("an enabled agent with a provider must be available")
	}
	if _, err := BuiltinAgentAvailableErr(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

// TestBuiltinAgentForModel_ScopedOverrideSkipsProviderBinding pins why the
// model-aware variant exists: a provider-scoped override ("p7:model") names its
// own provider, so requiring the agent's own binding would refuse a task whose
// model the user configured elsewhere.
func TestBuiltinAgentForModel_ScopedOverrideSkipsProviderBinding(t *testing.T) {
	testfixtures.WithAgentMap(t)
	model.Agents[BuiltinAgentID] = &model.Agent{ID: BuiltinAgentID}

	if _, err := BuiltinAgentForModel(""); err == nil {
		t.Fatal("without an override and without a provider binding it must refuse")
	}
	agent, err := BuiltinAgentForModel("p7:cheap-model")
	if err != nil {
		t.Fatalf("a provider-scoped override must not need the agent's own provider: %v", err)
	}
	if agent == nil || agent.ID != BuiltinAgentID {
		t.Fatalf("expected the built-in agent, got %v", agent)
	}
}

// TestRunBuiltinAgentTaskStats_ReturnsCountersAndEvents covers the stats entry
// point: the self-improvement pass needs both the run counters and the event
// stream (its write counts come from the tool events, not from the prose).
func TestRunBuiltinAgentTaskStats_ReturnsCountersAndEvents(t *testing.T) {
	var round atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		round.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"done"}}]}`+"\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	testfixtures.WithBuiltinAgent(t, srv.URL, model.ToolPolicy{Allow: []string{model.CapFSRead}})

	var events []agentcore.EventKind
	got, res, err := RunBuiltinAgentTaskStats(context.Background(), BuiltinAgentTask{
		Prompt:  "x",
		WorkDir: t.TempDir(),
		Policy:  model.ToolPolicy{Allow: []string{model.CapFSRead}},
	}, func(ev agentcore.Event) {
		events = append(events, ev.Kind)
	})
	if err != nil {
		t.Fatalf("run failed: %v", err)
	}
	if !strings.Contains(got, "done") {
		t.Fatalf("expected the model's answer, got %q", got)
	}
	if res.Rounds != 1 {
		t.Fatalf("expected 1 round, got %d", res.Rounds)
	}
	if res.StopReason != agentcore.StopComplete {
		t.Fatalf("expected a complete stop, got %q", res.StopReason)
	}
	if len(events) == 0 {
		t.Fatal("onEvent must receive the run's events")
	}
}

func TestContextWindowFor_OverrideAndFallback(t *testing.T) {
	if got := contextWindowFor(4096, "test-model", nil); got != 4096 {
		t.Fatalf("an explicit override must win, got %d", got)
	}
	// With no override it falls back to the model's published window. A model
	// the catalog does not know reports 0, which is the documented "unknown".
	if got := contextWindowFor(0, "definitely-not-in-the-catalog", nil); got != 0 {
		t.Fatalf("an unknown model must report 0, got %d", got)
	}
	// The serving provider's own reported window outranks the catalog and the
	// override still outranks both.
	p := &model.Provider{PresetID: "nope", ModelWindows: map[string]int{"reported": 300000}}
	if got := contextWindowFor(0, "reported", p); got != 300000 {
		t.Fatalf("the endpoint's reported window must be used, got %d", got)
	}
	if got := contextWindowFor(2048, "reported", p); got != 2048 {
		t.Fatalf("the explicit override still wins over the reported window, got %d", got)
	}
}

// TestBuiltinAgentIDMatchesTestFixtures pins the two constants together:
// internal/testfixtures cannot import this package (this package's own tests
// import it), so it mirrors the id instead.
func TestBuiltinAgentIDMatchesTestFixtures(t *testing.T) {
	if BuiltinAgentID != testfixtures.BuiltinAgentID {
		t.Fatalf("builtintask.BuiltinAgentID = %q, testfixtures.BuiltinAgentID = %q", BuiltinAgentID, testfixtures.BuiltinAgentID)
	}
}
