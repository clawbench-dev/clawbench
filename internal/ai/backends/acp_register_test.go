package backends_test

import (
	"testing"

	"clawbench/internal/ai"
	"clawbench/internal/ai/backends"
	_ "clawbench/internal/ai/backends/all"
)

// mustLookup is a test helper that returns the plugin or fails immediately.
// It avoids SA5011 nil-pointer warnings by returning a non-nil pointer.
func mustLookup(t *testing.T, id string) *backends.BackendPlugin {
	t.Helper()
	p := backends.Lookup(id)
	if p == nil {
		t.Fatalf("expected %s plugin to be registered after init", id)
	}
	return p
}

// mustACP is a test helper that returns the ACP config or fails immediately.
func mustACP(t *testing.T, p *backends.BackendPlugin) *backends.ACPPlugin {
	t.Helper()
	if p.ACP == nil {
		t.Fatalf("expected %s ACP to be registered after init", p.ID)
	}
	return p.ACP
}

// TestACPInitRegistration verifies that each backend's init() correctly
// registers ACP mapping data via backends.Register().
// This test does NOT call ResetForTest() — it validates the real init state.
func TestACPInitRegistration(t *testing.T) {
	t.Run("kimi", func(t *testing.T) {
		p := mustLookup(t, "kimi")
		ACP := mustACP(t, p)

		// Verify ToolCallIDPrefixes
		prefixes := ACP.ToolCallIDPrefixes
		if prefixes == nil {
			t.Fatal("expected kimi ToolCallIDPrefixes to be non-nil")
		}
		expectedPrefixes := map[string]string{
			"read_file": "Read", "list_directory": "LS", "glob": "Glob",
			"run_shell_command": "Bash", "ask": "AskUserQuestion",
			"write_file": "Write", "edit_file": "Edit", "replace": "Edit",
			"search_file": "Grep", "search_directory": "Grep",
		}
		for k, v := range expectedPrefixes {
			if prefixes[k] != v {
				t.Errorf("ToolCallIDPrefixes[%q] = %q, want %q", k, prefixes[k], v)
			}
		}
		if len(prefixes) != len(expectedPrefixes) {
			t.Errorf("ToolCallIDPrefixes has %d entries, want %d", len(prefixes), len(expectedPrefixes))
		}

		// Kimi ACP has no InputRemaps (nil), falls back to generic via LookupACPRemaps
		if ACP.InputRemaps != nil {
			t.Errorf("expected nil InputRemaps for kimi ACP, got %v", ACP.InputRemaps)
		}
	})

	t.Run("opencode", func(t *testing.T) {
		p := mustLookup(t, "opencode")
		ACP := mustACP(t, p)

		// OpenCode declares no table of its own: its field names are the shared
		// generic set, which LookupACPRemaps falls back to.
		if ACP.InputRemaps != nil {
			t.Errorf("expected nil InputRemaps for opencode (shared generic set), got %v", ACP.InputRemaps)
		}
		remaps := backends.LookupACPRemaps("opencode")
		expected := map[string]string{
			"oldString": "old_string", "newString": "new_string", "replaceAll": "replace_all",
		}
		for k, v := range expected {
			if remaps[k] != v {
				t.Errorf("LookupACPRemaps(opencode)[%q] = %q, want %q", k, remaps[k], v)
			}
		}
		// OpenCode has no ToolCallIDPrefixes
		if ACP.ToolCallIDPrefixes != nil {
			t.Errorf("expected nil ToolCallIDPrefixes for opencode, got %v", ACP.ToolCallIDPrefixes)
		}
	})

	t.Run("claude", func(t *testing.T) {
		p := mustLookup(t, "claude")
		// Claude ACP uses generic remaps (no ACP plugin registered)
		if p.ACP != nil {
			t.Fatal("expected nil ACP plugin for claude (redundant InputRemaps removed)")
		}
		remaps := backends.LookupACPRemaps("claude")
		if remaps == nil {
			t.Fatal("expected generic fallback remaps for claude")
		}
		if remaps["filePath"] != "file_path" {
			t.Errorf("expected generic filePath->file_path for claude, got %q", remaps["filePath"])
		}
	})

	t.Run("codebuddy", func(t *testing.T) {
		p := mustLookup(t, "codebuddy")
		// Codebuddy declares no input remaps (its mixed camelCase fields are the
		// shared generic set), but it DOES need a spawn hook for the legacy
		// ~/.codebuddy/.mcp.json injection and the own-service --settings
		// override.
		if p.ACP == nil || p.ACP.SpawnHooks == nil {
			t.Fatal("expected an ACP plugin with SpawnHooks for codebuddy")
		}
		if p.ACP.InputRemaps != nil {
			t.Errorf("expected nil InputRemaps for codebuddy (shared generic set), got %v", p.ACP.InputRemaps)
		}
		remaps := backends.LookupACPRemaps("codebuddy")
		if remaps["oldString"] != "old_string" {
			t.Errorf("expected generic oldString->old_string for codebuddy, got %q", remaps["oldString"])
		}
	})

	t.Run("grok", func(t *testing.T) {
		p := mustLookup(t, "grok")
		// Grok registers its own ACP plugin with tool mapping + input remaps.
		if p.ACP == nil {
			t.Fatal("expected ACP plugin for grok")
		}
		remaps := backends.LookupACPRemaps("grok")
		if remaps == nil {
			t.Fatal("expected grok-specific remaps")
		}
		if remaps["filePath"] != "file_path" {
			t.Errorf("expected filePath->file_path for grok, got %q", remaps["filePath"])
		}
		if remaps["replaceAll"] != "replace_all" {
			t.Errorf("expected replaceAll->replace_all for grok, got %q", remaps["replaceAll"])
		}
		if prefixes := backends.LookupACPToolCallIDPrefixes("grok"); len(prefixes) == 0 {
			t.Error("expected grok toolCallID prefixes to be registered")
		}
	})

	t.Run("antigravity", func(t *testing.T) {
		p := mustLookup(t, "antigravity")
		// Antigravity ACP uses generic remaps (no ACP plugin registered)
		if p.ACP != nil {
			t.Fatal("expected nil ACP plugin for antigravity (redundant InputRemaps removed)")
		}
		remaps := backends.LookupACPRemaps("antigravity")
		if remaps == nil {
			t.Fatal("expected generic fallback remaps for antigravity")
		}
		if remaps["filePath"] != "file_path" {
			t.Errorf("expected generic filePath->file_path for antigravity, got %q", remaps["filePath"])
		}
		if p.Spec.DefaultCmd != "agy" {
			t.Errorf("expected DefaultCmd agy, got %q", p.Spec.DefaultCmd)
		}
		if p.Spec.AcpCommand != "agy acp" {
			t.Errorf("expected AcpCommand agy acp (native subcommand), got %q", p.Spec.AcpCommand)
		}
		if !p.Spec.ACPLoadSession {
			t.Error("expected ACPLoadSession=true for antigravity (agy acp advertises loadSession:true)")
		}
		// LoginCmd drives the AUTH_REQUIRED message. `agy acp` refuses
		// session/new with -32000 until the CLI is signed in; without a LoginCmd
		// the user only sees the agent's bare "Authentication required" and has
		// no idea what to run.
		if p.Spec.LoginCmd != "agy acp --login" {
			t.Errorf("expected LoginCmd agy acp --login, got %q", p.Spec.LoginCmd)
		}
	})

	t.Run("pi", func(t *testing.T) {
		p := mustLookup(t, "pi")
		ACP := mustACP(t, p)

		// Pi reaches ACP through the upstream pi-acp bridge. The adapter forwards
		// Pi's native tool arguments, so rawInput is `path` + camelCase edit
		// fields rather than the generic snake_case shape.
		if p.Spec.AcpCommand != "npx -y pi-acp@latest" {
			t.Errorf("expected AcpCommand npx -y pi-acp@latest, got %q", p.Spec.AcpCommand)
		}
		// pi-acp advertises loadSession and implements session/load, so the
		// explicit acp-load endpoint must be allowed to use it. (Its lack of the
		// non-standard session/resume RPC is a separate capability and is handled
		// at runtime by the automatic recovery fallback, not by this flag.)
		if !p.Spec.ACPLoadSession {
			t.Error("expected ACPLoadSession=true for pi (pi-acp implements session/load)")
		}
		// The table stays minimal on purpose: nested edits[] cannot be handled by
		// the flat generic ACP remap, so Pi uses a tool-aware parser in internal/ai
		// instead (see parsePiACPToolCall / normalizePiACPInput).
		expected := map[string]string{
			"path": "file_path",
		}
		for k, v := range expected {
			if ACP.InputRemaps[k] != v {
				t.Errorf("InputRemaps[%q] = %q, want %q", k, ACP.InputRemaps[k], v)
			}
		}
		if len(ACP.InputRemaps) != len(expected) {
			t.Errorf("InputRemaps has %d entries, want %d", len(ACP.InputRemaps), len(expected))
		}
	})

	t.Run("hermes", func(t *testing.T) {
		p := mustLookup(t, "hermes")
		ACP := mustACP(t, p)

		// Hermes encodes the tool name at the START of the title, not in the
		// toolCallID, so it registers ToolTitlePrefixes and no ToolCallIDPrefixes.
		if ACP.ToolCallIDPrefixes != nil {
			t.Error("expected nil ToolCallIDPrefixes for hermes (toolCallID is opaque 'tc-<hex>')")
		}
		if ACP.ToolTitlePrefixes["todo_list"] != "TodoWrite" {
			t.Errorf("expected todo_list->TodoWrite, got %q", ACP.ToolTitlePrefixes["todo_list"])
		}
		if ACP.ToolTitlePrefixes["delegate_task"] != "Agent" {
			t.Errorf("expected delegate_task->Agent, got %q", ACP.ToolTitlePrefixes["delegate_task"])
		}
		// Hermes declares no remap table: its field names are the shared
		// generic set.
		if ACP.InputRemaps != nil {
			t.Errorf("expected nil InputRemaps for hermes (shared generic set), got %v", ACP.InputRemaps)
		}
		if remaps := backends.LookupACPRemaps("hermes"); remaps["oldString"] != "old_string" {
			t.Errorf("expected generic oldString->old_string for hermes, got %q", remaps["oldString"])
		}
	})
}

// TestACPLookupAfterInit verifies LookupACPRemaps and LookupACPToolCallIDPrefixes
// work correctly with the real init state.
func TestACPLookupAfterInit(t *testing.T) {
	t.Run("kimi_remaps_fallback", func(t *testing.T) {
		// Kimi has nil InputRemaps, so LookupACPRemaps falls back to generic
		remaps := backends.LookupACPRemaps("kimi")
		if remaps == nil {
			t.Fatal("expected generic fallback remaps for kimi")
		}
		if remaps["oldString"] != "old_string" {
			t.Errorf("expected generic fallback oldString->old_string, got %q", remaps["oldString"])
		}
	})

	t.Run("kimi_prefixes", func(t *testing.T) {
		prefixes := backends.LookupACPToolCallIDPrefixes("kimi")
		if prefixes == nil {
			t.Fatal("expected non-nil prefixes for kimi")
		}
		if prefixes["read_file"] != "Read" {
			t.Errorf("expected read_file->Read, got %q", prefixes["read_file"])
		}
	})

	t.Run("opencode_remaps", func(t *testing.T) {
		remaps := backends.LookupACPRemaps("opencode")
		if remaps == nil {
			t.Fatal("expected non-nil remaps for opencode")
		}
		if remaps["oldString"] != "old_string" {
			t.Errorf("expected oldString->old_string, got %q", remaps["oldString"])
		}
		if remaps["replaceAll"] != "replace_all" {
			t.Errorf("expected replaceAll->replace_all, got %q", remaps["replaceAll"])
		}
	})

	t.Run("claude_remaps_fallback", func(t *testing.T) {
		// Claude has no ACP plugin, so LookupACPRemaps falls back to generic
		remaps := backends.LookupACPRemaps("claude")
		if remaps == nil {
			t.Fatal("expected generic fallback remaps for claude")
		}
		if remaps["oldString"] != "old_string" {
			t.Errorf("expected generic fallback oldString->old_string, got %q", remaps["oldString"])
		}
	})

	t.Run("nonexistent_fallback", func(t *testing.T) {
		remaps := backends.LookupACPRemaps("nonexistent_backend")
		if remaps == nil {
			t.Fatal("expected generic fallback remaps for nonexistent backend")
		}
		if remaps["oldString"] != "old_string" {
			t.Errorf("expected generic fallback oldString->old_string, got %q", remaps["oldString"])
		}
	})

	t.Run("nonexistent_prefixes_nil", func(t *testing.T) {
		prefixes := backends.LookupACPToolCallIDPrefixes("nonexistent_backend")
		if prefixes != nil {
			t.Errorf("expected nil prefixes for nonexistent backend, got %v", prefixes)
		}
	})

	t.Run("hermes_title_prefixes", func(t *testing.T) {
		prefixes := backends.LookupACPTitlePrefixes("hermes")
		if prefixes == nil {
			t.Fatal("expected non-nil title prefixes for hermes")
		}
		if prefixes["memory"] != "save_memory" {
			t.Errorf("expected memory->save_memory, got %q", prefixes["memory"])
		}
	})

	t.Run("nonexistent_title_prefixes_nil", func(t *testing.T) {
		if prefixes := backends.LookupACPTitlePrefixes("nonexistent_backend"); prefixes != nil {
			t.Errorf("expected nil title prefixes for nonexistent backend, got %v", prefixes)
		}
	})

	t.Run("backend_without_title_prefixes_nil", func(t *testing.T) {
		// kimi registers only ToolCallIDPrefixes, so its title map must be nil.
		if prefixes := backends.LookupACPTitlePrefixes("kimi"); prefixes != nil {
			t.Errorf("expected nil title prefixes for kimi, got %v", prefixes)
		}
	})

	t.Run("hermes_model_switch_method", func(t *testing.T) {
		if got := backends.LookupACPModelSwitchMethod("hermes"); got != backends.ACPModelSwitchSetModel {
			t.Errorf("expected hermes model switch method %q, got %q", backends.ACPModelSwitchSetModel, got)
		}
	})

	t.Run("default_backend_model_switch_method_empty", func(t *testing.T) {
		// kimi honors a "model" config option, so it declares no method.
		if got := backends.LookupACPModelSwitchMethod("kimi"); got != "" {
			t.Errorf("expected empty model switch method for kimi, got %q", got)
		}
	})

	t.Run("nonexistent_model_switch_method_empty", func(t *testing.T) {
		if got := backends.LookupACPModelSwitchMethod("nonexistent_backend"); got != "" {
			t.Errorf("expected empty model switch method for nonexistent backend, got %q", got)
		}
	})
}

// TestCriticalSpecWiring guards the specs that replaced a hard-coded backend
// name in the shared ACP lifecycle. Each of these degrades SILENTLY when lost:
// opencode sessions stop recovering after a restart (or get rejected with
// "does not belong to cwd"), codebuddy loses the user's ~/.codebuddy MCP tools,
// opencode subagent permission asks hang the session.
func TestCriticalSpecWiring(t *testing.T) {
	oc := mustLookup(t, "opencode")
	if !oc.Spec.ACPRecoversByReportedCwd {
		t.Error("opencode must declare ACPRecoversByReportedCwd: session_move relocates the session, and resume rejects a stale cwd")
	}
	if oc.ACP == nil || oc.ACP.SpawnHooks == nil || oc.ACP.SpawnHooks.Env == nil {
		t.Error("opencode must declare spawn Env hooks (OPENCODE_PERMISSION workaround for subagent permission asks)")
	}

	cb := mustLookup(t, "codebuddy")
	if cb.ACP == nil || cb.ACP.SpawnHooks == nil || cb.ACP.SpawnHooks.Args == nil {
		t.Error("codebuddy must declare spawn Args hooks (--mcp-config for ~/.codebuddy/.mcp.json, --settings for own-service)")
	}
	if cb.ACP.SpawnHooks.Env != nil {
		t.Error("codebuddy needs no extra env; declaring one would apply to every codebuddy spawn")
	}

	// Qoder / Qoder CN: the CLI reports zero usage unless its
	// token-usage variable is set. Losing the hook is silent — the context
	// panel simply stays empty (issue #790) — so pin it here.
	for id, want := range map[string]string{
		"qoder":   "QODER_EXPOSE_TOKEN_USAGE=1",
		"qodercn": "QODERCN_EXPOSE_TOKEN_USAGE=1",
	} {
		p := mustLookup(t, id)
		if p.ACP == nil || p.ACP.SpawnHooks == nil || p.ACP.SpawnHooks.Env == nil {
			t.Fatalf("%s must declare spawn Env hooks (token usage reporting)", id)
		}
		env := p.ACP.SpawnHooks.Env(ai.ACPSpawnContext{})
		if len(env) != 1 || env[0] != want {
			t.Errorf("%s spawn env = %v, want [%s]", id, env, want)
		}
	}

	// No workaround may leak onto another backend: the hooks are resolved
	// by backend id, so an unexpected declaration is a copy-paste bug.
	allowedHooks := map[string]bool{
		"opencode": true, "codebuddy": true, "qoder": true, "qodercn": true,
	}
	for _, p := range backends.All() {
		if allowedHooks[p.ID] {
			continue
		}
		if p.Spec.ACPRecoversByReportedCwd {
			t.Errorf("%s must not declare ACPRecoversByReportedCwd (only opencode relocates sessions)", p.ID)
		}
		if p.ACP != nil && p.ACP.SpawnHooks != nil {
			t.Errorf("%s must not declare spawn hooks", p.ID)
		}
	}

	// The steering policy must stay attached to the two adapters that expose it.
	for _, id := range []string{"claude", "codex"} {
		if p := mustLookup(t, id); p.MidTurn == nil {
			t.Errorf("%s must keep its _session/steering mid-turn policy", id)
		}
	}
}
