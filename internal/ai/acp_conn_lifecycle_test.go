package ai

import (
	"encoding/json"
	"slices"
	"testing"

	acp "github.com/coder/acp-go-sdk"

	"clawbench/internal/model"
)

func TestInitializeBackgroundDetachCapabilities(t *testing.T) {
	for _, detach := range []bool{false, true} {
		req := buildInitializeRequest(nil, detach)
		var meta struct {
			Air struct{ Capabilities []string }
		}
		if err := json.Unmarshal(req.ClientCapabilities.Meta["jetbrains"], &meta); err != nil {
			t.Fatal(err)
		}
		want := []string{"asyncTasks"}
		if detach {
			want = append(want, "backgroundSubagents")
		}
		if !slices.Equal(want, meta.Air.Capabilities) {
			t.Fatalf("detach=%v: capabilities = %v, want %v", detach, meta.Air.Capabilities, want)
		}
	}
}

func TestInitializeAdvertisesBackendClientExtensions(t *testing.T) {
	previous := LookupACPBehaviorFn
	t.Cleanup(func() { LookupACPBehaviorFn = previous })
	LookupACPBehaviorFn = func(backend string) *ACPBehavior {
		switch backend {
		case "test-backend":
			return &ACPBehavior{ClientCapabilitiesMeta: func(*model.Agent) acp.Meta {
				return acp.Meta{"test_extension": json.RawMessage(`true`)}
			}}
		case "gated-backend":
			// Declares the extension only when the agent runs the adapter
			// that accepts it.
			return &ACPBehavior{ClientCapabilitiesMeta: func(agent *model.Agent) acp.Meta {
				if agent != nil && agent.AcpCommand == "adapter-with-extension" {
					return acp.Meta{"gated_extension": json.RawMessage(`true`)}
				}
				return nil
			}}
		}
		return nil
	}

	initMeta := func(agent *model.Agent) acp.Meta {
		t.Helper()
		data, err := json.Marshal(buildInitializeRequest(agent, false))
		if err != nil {
			t.Fatal(err)
		}
		var wire struct {
			ClientCapabilities struct {
				Meta acp.Meta `json:"_meta"`
			} `json:"clientCapabilities"`
		}
		if err := json.Unmarshal(data, &wire); err != nil {
			t.Fatal(err)
		}
		return wire.ClientCapabilities.Meta
	}

	got := initMeta(&model.Agent{ID: "custom", Backend: "test-backend"})
	if string(got["test_extension"]) != "true" || len(got["jetbrains"]) == 0 {
		t.Fatalf("Initialize must advertise the backend extension and AIR, got %v", got)
	}
	other := initMeta(&model.Agent{Backend: "other"})
	if _, leaked := other["test_extension"]; leaked {
		t.Fatal("backend extension leaked into another backend's Initialize")
	}

	// Negative: the adapter does not accept the extension, so the key must
	// not be sent even though the backend declares the hook.
	unsupported := initMeta(&model.Agent{Backend: "gated-backend", AcpCommand: "adapter-without-extension"})
	if _, sent := unsupported["gated_extension"]; sent {
		t.Fatal("extension sent to an adapter that does not declare it")
	}
	supported := initMeta(&model.Agent{Backend: "gated-backend", AcpCommand: "adapter-with-extension"})
	if string(supported["gated_extension"]) != "true" {
		t.Fatal("extension not sent to an adapter that declares it")
	}
}

// ---------------------------------------------------------------------------
// advertiseTerminalCapability — CodeBuddy background-task compatibility
// ---------------------------------------------------------------------------

func TestAdvertiseTerminalCapability_CodeBuddyHidden(t *testing.T) {
	ResetAdvertiseTerminalForTest()
	defer ResetAdvertiseTerminalForTest()

	defer model.SetBackendRegistryForTest([]model.BackendSpec{
		{Backend: "codebuddy", HideTerminalCapability: true},
	})()
	agent := &model.Agent{ID: "cb-agent", Backend: "codebuddy"}
	if got := advertiseTerminalCapability(agent); got {
		t.Error("advertiseTerminalCapability(codebuddy) = true, want false (Terminal capability must be hidden for CodeBuddy so its TaskOutput registry stays consistent)")
	}
}

func TestAdvertiseTerminalCapability_OtherBackendsAdvertised(t *testing.T) {
	ResetAdvertiseTerminalForTest()
	defer ResetAdvertiseTerminalForTest()

	for _, backend := range []string{"claude", "opencode", "kimi", "codex", "qoder"} {
		agent := &model.Agent{ID: backend + "-agent", Backend: backend}
		if got := advertiseTerminalCapability(agent); !got {
			t.Errorf("advertiseTerminalCapability(%q) = false, want true (Terminal capability should stay advertised)", backend)
		}
	}
}

func TestAdvertiseTerminalCapability_NilAgentAdvertised(t *testing.T) {
	ResetAdvertiseTerminalForTest()
	defer ResetAdvertiseTerminalForTest()

	if got := advertiseTerminalCapability(nil); !got {
		t.Error("advertiseTerminalCapability(nil) = false, want true (default should advertise)")
	}
}

func TestAdvertiseTerminalCapability_TestOverrideWins(t *testing.T) {
	// The test override must take precedence so integration tests can force
	// either behavior for regression checks.
	SetAdvertiseTerminalForTest(true)
	defer ResetAdvertiseTerminalForTest()

	codebuddy := &model.Agent{ID: "cb-agent", Backend: "codebuddy"}
	if got := advertiseTerminalCapability(codebuddy); !got {
		t.Error("test override true should force Terminal advertised even for CodeBuddy")
	}
}

// ---------------------------------------------------------------------------
// advertiseReadTextFileCapability — CodeBuddy image-Read compatibility
// ---------------------------------------------------------------------------

func TestAdvertiseReadTextFileCapability_CodeBuddyHidden(t *testing.T) {
	ResetAdvertiseReadTextFileForTest()
	defer ResetAdvertiseReadTextFileForTest()

	defer model.SetBackendRegistryForTest([]model.BackendSpec{
		{Backend: "codebuddy", HideReadTextFileCapability: true},
	})()
	agent := &model.Agent{ID: "cb-agent", Backend: "codebuddy"}
	if got := advertiseReadTextFileCapability(agent); got {
		t.Error("advertiseReadTextFileCapability(codebuddy) = true, want false (CodeBuddy must be forced onto its native ReadTool so image Reads emit an image block instead of proxied mojibake text)")
	}
}

func TestAdvertiseReadTextFileCapability_OtherBackendsAdvertised(t *testing.T) {
	ResetAdvertiseReadTextFileForTest()
	defer ResetAdvertiseReadTextFileForTest()

	for _, backend := range []string{"claude", "opencode", "kimi", "codex", "qoder"} {
		agent := &model.Agent{ID: backend + "-agent", Backend: backend}
		if got := advertiseReadTextFileCapability(agent); !got {
			t.Errorf("advertiseReadTextFileCapability(%q) = false, want true (only CodeBuddy swaps its Read tool on this capability)", backend)
		}
	}
}

func TestAdvertiseReadTextFileCapability_NilAgentAdvertised(t *testing.T) {
	ResetAdvertiseReadTextFileForTest()
	defer ResetAdvertiseReadTextFileForTest()

	if got := advertiseReadTextFileCapability(nil); !got {
		t.Error("advertiseReadTextFileCapability(nil) = false, want true (default should advertise)")
	}
}

func TestAdvertiseReadTextFileCapability_TestOverrideWins(t *testing.T) {
	SetAdvertiseReadTextFileForTest(true)
	defer ResetAdvertiseReadTextFileForTest()

	codebuddy := &model.Agent{ID: "cb-agent", Backend: "codebuddy"}
	if got := advertiseReadTextFileCapability(codebuddy); !got {
		t.Error("test override true should force fs.readTextFile advertised even for CodeBuddy")
	}
}

func TestFileSystemCapabilities_ReadHiddenWriteKept(t *testing.T) {
	// Regression guard: the fix must hide ONLY fs.readTextFile. CodeBuddy gates
	// Write/Edit/MultiEdit on fs.writeTextFile, and their callEdit path reads
	// the file through the client directly (not via isSupportRead), so hiding
	// the read capability must not also hide writes — otherwise edits would
	// stop flowing through ClawBench's fs handlers.
	ResetAdvertiseReadTextFileForTest()
	defer ResetAdvertiseReadTextFileForTest()
	defer model.SetBackendRegistryForTest([]model.BackendSpec{
		{Backend: "codebuddy", HideReadTextFileCapability: true},
	})()

	codebuddy := &model.Agent{ID: "cb-agent", Backend: "codebuddy"}
	got := fileSystemCapabilities(codebuddy)
	if got.ReadTextFile {
		t.Error("fs.readTextFile must be hidden for CodeBuddy (native ReadTool must handle image Reads)")
	}
	if !got.WriteTextFile {
		t.Error("fs.writeTextFile must stay advertised so Write/Edit keep using ClawBench's fs handlers")
	}

	// Other backends keep both.
	claude := fileSystemCapabilities(&model.Agent{ID: "claude-agent", Backend: "claude"})
	if !claude.ReadTextFile || !claude.WriteTextFile {
		t.Errorf("other backends must keep both fs capabilities, got %+v", claude)
	}
}

func TestBuildInitializeRequest_CapabilitiesAreWired(t *testing.T) {
	// This is the wiring guard the per-helper tests cannot provide: the
	// capability decisions only matter if they actually reach the Initialize
	// request that spawnLocked sends. Without asserting on the built request,
	// reverting the call site to a hard-coded literal would leave every other
	// unit test green (the only production-path coverage is build-tagged
	// integration, which CI never runs).
	ResetAdvertiseReadTextFileForTest()
	ResetAdvertiseTerminalForTest()
	defer ResetAdvertiseReadTextFileForTest()
	defer ResetAdvertiseTerminalForTest()

	defer model.SetBackendRegistryForTest([]model.BackendSpec{
		{Backend: "codebuddy", HideTerminalCapability: true, HideReadTextFileCapability: true},
	})()

	codebuddy := &model.Agent{ID: "cb-agent", Backend: "codebuddy"}
	req := buildInitializeRequest(codebuddy, false)

	if req.ClientCapabilities.Fs.ReadTextFile {
		t.Error("CodeBuddy Initialize request must NOT advertise fs.readTextFile (image Reads would be proxied as text)")
	}
	if !req.ClientCapabilities.Fs.WriteTextFile {
		t.Error("CodeBuddy Initialize request must still advertise fs.writeTextFile")
	}
	if req.ClientCapabilities.Terminal {
		t.Error("CodeBuddy Initialize request must NOT advertise Terminal (background-task registry incompatibility)")
	}
	if req.ClientInfo == nil || req.ClientInfo.Name != "clawbench" {
		t.Errorf("Initialize request must identify the client, got %+v", req.ClientInfo)
	}
	// Form elicitation is backend-independent: OpenCode's question tool refuses
	// to send the form at all unless the client advertises it, and answers the
	// model with "the question couldn't be shown" (#633). Advertising it while
	// no handler exists would be worse, so acp_elicitation.go implements the
	// other half.
	if req.ClientCapabilities.Elicitation == nil || req.ClientCapabilities.Elicitation.Form == nil {
		t.Error("Initialize request must advertise form elicitation (OpenCode question tool)")
	}
	// Plan operations are backend-independent too: schema 1.32 sends
	// plan_update/plan_removed only to clients that advertise them, and
	// acp_events.go now renders both.
	if req.ClientCapabilities.Plan == nil {
		t.Error("Initialize request must advertise plan operations (plan_update/plan_removed)")
	}
	if req.ClientCapabilities.Session == nil ||
		req.ClientCapabilities.Session.ConfigOptions == nil ||
		req.ClientCapabilities.Session.ConfigOptions.Boolean == nil {
		t.Error("Initialize request must advertise boolean config options")
	}

	// A non-CodeBuddy agent must get the full capability set — proves the
	// request is built per-agent rather than from a constant.
	other := buildInitializeRequest(&model.Agent{ID: "claude-agent", Backend: "claude"}, false)
	if !other.ClientCapabilities.Fs.ReadTextFile || !other.ClientCapabilities.Terminal {
		t.Errorf("non-CodeBuddy agent must advertise fs.readTextFile + Terminal, got %+v", other.ClientCapabilities)
	}
}
