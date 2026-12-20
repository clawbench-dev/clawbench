package service

import (
	"os"
	"strings"
	"testing"

	"clawbench/internal/mcpserver"
	"clawbench/internal/model"
)

// withDataDirForRecovery points model.DataDir at a temp directory so the tool
// switches are read from a file this test controls (and never from the real
// data directory).
func withDataDirForRecovery(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	orig := model.DataDir
	model.DataDir = dir
	t.Cleanup(func() { model.DataDir = orig })
	return dir
}

// recoveryAgent is an agent that can call export_session: the built-in backend
// supports MCP, no server has been unpicked (ServerPicked defaults to on), and
// the tool switch file is missing (= everything enabled).
func recoveryAgent(id string) *model.Agent {
	return &model.Agent{ID: id, Name: "builtin", Backend: builtinBackendID}
}

// TestBuiltinRecoveryPointer_NamesSessionAndBoundary pins the core of the
// pointer: the model is told WHERE the folded turns still live (the session id)
// and HOW FAR the summary reaches (the boundary message id), plus which tool
// gets it back.
//
// Without the ids the model would have to guess or search; a search returns
// passages, not the verbatim requirement it is missing.
func TestBuiltinRecoveryPointer_NamesSessionAndBoundary(t *testing.T) {
	withDataDirForRecovery(t)
	withAgents(t, map[string]*model.Agent{"rec-1": recoveryAgent("rec-1")})

	got := builtinRecoveryPointer("sess-rec", builtinSummary{Text: "sum", UpToMessageID: 42}, "rec-1")
	if got == "" {
		t.Fatal("a summary with a boundary must produce a pointer")
	}
	for _, want := range []string{"export_session", "sess-rec", "message_id=42"} {
		if !strings.Contains(got, want) {
			t.Fatalf("pointer must name %q, got:\n%s", want, got)
		}
	}
}

// TestBuiltinRecoveryPointer_NoSummaryOrBoundary pins the "nothing was folded"
// cases: a pointer without a summary would advertise an archive that stands for
// nothing, and a boundary is what says how much of the transcript it covers.
func TestBuiltinRecoveryPointer_NoSummaryOrBoundary(t *testing.T) {
	withDataDirForRecovery(t)
	withAgents(t, map[string]*model.Agent{"rec-1": recoveryAgent("rec-1")})

	cases := []struct {
		name  string
		prior builtinSummary
	}{
		{"never compacted", builtinSummary{}},
		{"summary without a boundary", builtinSummary{Text: "sum"}},
		{"boundary without a summary", builtinSummary{UpToMessageID: 42}},
	}
	for _, tc := range cases {
		if got := builtinRecoveryPointer("sess-rec", tc.prior, "rec-1"); got != "" {
			t.Fatalf("%s: no pointer expected, got:\n%s", tc.name, got)
		}
	}
}

// TestBuiltinRecoveryPointer_NeedsTheTool pins both gates that decide whether
// export_session actually exists for this model. Pointing at a tool the agent
// cannot call turns a missing detail into a loop of failed tool calls the user
// reads as a broken agent.
func TestBuiltinRecoveryPointer_NeedsTheTool(t *testing.T) {
	prior := builtinSummary{Text: "sum", UpToMessageID: 42}

	t.Run("built-in MCP server unpicked", func(t *testing.T) {
		withDataDirForRecovery(t)
		agent := recoveryAgent("rec-2")
		agent.MCPServers = model.MCPServerPolicy{Unpicked: []string{model.BuiltinMCPServerName}}
		withAgents(t, map[string]*model.Agent{"rec-2": agent})

		if got := builtinRecoveryPointer("sess-rec", prior, "rec-2"); got != "" {
			t.Fatalf("an unpicked built-in server means no export_session, got:\n%s", got)
		}
	})

	t.Run("tool switched off", func(t *testing.T) {
		dir := withDataDirForRecovery(t)
		withAgents(t, map[string]*model.Agent{"rec-3": recoveryAgent("rec-3")})
		writeToolSwitches(t, dir, `{"disabled":["export_session"]}`)

		if got := builtinRecoveryPointer("sess-rec", prior, "rec-3"); got != "" {
			t.Fatalf("a disabled tool must not be advertised, got:\n%s", got)
		}
	})

	t.Run("unknown agent", func(t *testing.T) {
		withDataDirForRecovery(t)
		withAgents(t, map[string]*model.Agent{})

		if got := builtinRecoveryPointer("sess-rec", prior, "nope"); got != "" {
			t.Fatalf("an agent we cannot resolve gets no pointer, got:\n%s", got)
		}
	})

	t.Run("broken switch file", func(t *testing.T) {
		dir := withDataDirForRecovery(t)
		withAgents(t, map[string]*model.Agent{"rec-4": recoveryAgent("rec-4")})
		writeToolSwitches(t, dir, `{not json`)

		if got := builtinRecoveryPointer("sess-rec", prior, "rec-4"); got != "" {
			t.Fatalf("an unreadable switch file must fail closed, got:\n%s", got)
		}
	})

	t.Run("empty session id", func(t *testing.T) {
		withDataDirForRecovery(t)
		withAgents(t, map[string]*model.Agent{"rec-5": recoveryAgent("rec-5")})

		if got := builtinRecoveryPointer("", prior, "rec-5"); got != "" {
			t.Fatalf("without a session id there is nothing to point at, got:\n%s", got)
		}
	})
}

// TestBuildChatRequest_PrependsRecoveryPointer pins the wiring: a built-in turn
// whose session was compacted carries the pointer, and the user's own text is
// still there after it.
func TestBuildChatRequest_PrependsRecoveryPointer(t *testing.T) {
	setupTestDBForBuiltinHistory(t)
	dir := withDataDirForRecovery(t)
	withAgents(t, map[string]*model.Agent{"rec-6": recoveryAgent("rec-6")})
	writeToolSwitches(t, dir, `{"disabled":[]}`)

	seedHistory(t, "sess-pointer", [][2]string{
		{"user", "old question"}, {"assistant", "old answer"},
	})
	history := buildBuiltinHistory("sess-pointer", 0, builtinSummary{})
	SetBuiltinSummary("sess-pointer", builtinSummaryHeuristic(history, len(history)-1))

	req := BuildChatRequest("改那一行", "sess-pointer", "/proj", builtinBackendID, "rec-6", "", "", "", "/proj", false)
	if !strings.HasPrefix(req.Prompt, "[This conversation was compacted") {
		t.Fatalf("the pointer must lead the prompt, got:\n%s", req.Prompt)
	}
	if !strings.Contains(req.Prompt, "session_id=sess-pointer") {
		t.Fatalf("the pointer must name the session, got:\n%s", req.Prompt)
	}
	if !strings.HasSuffix(strings.TrimSpace(req.Prompt), "改那一行") {
		t.Fatalf("the user's own message must survive, got:\n%s", req.Prompt)
	}
}

// TestBuildChatRequest_NoPointerOnCompactCommand pins that a /compact turn is
// left alone: it runs no model round (nothing to point at), and prepending
// anything would stop IsCompactCommand / the slash-command checks from seeing
// the command.
func TestBuildChatRequest_NoPointerOnCompactCommand(t *testing.T) {
	setupTestDBForBuiltinHistory(t)
	dir := withDataDirForRecovery(t)
	withAgents(t, map[string]*model.Agent{"rec-7": recoveryAgent("rec-7")})
	writeToolSwitches(t, dir, `{"disabled":[]}`)

	seedHistory(t, "sess-compact-pointer", [][2]string{
		{"user", "old question"}, {"assistant", "old answer"},
	})
	history := buildBuiltinHistory("sess-compact-pointer", 0, builtinSummary{})
	SetBuiltinSummary("sess-compact-pointer", builtinSummaryHeuristic(history, len(history)-1))

	req := BuildChatRequest("/compact", "sess-compact-pointer", "/proj", builtinBackendID, "rec-7", "", "", "", "/proj", false)
	if !req.ForceCompact {
		t.Fatal("a /compact turn must still be recognised as the command")
	}
	if strings.TrimSpace(req.Prompt) != "/compact" {
		t.Fatalf("the /compact prompt must be left untouched, got:\n%s", req.Prompt)
	}
}

// TestBuildChatRequest_NoPointerWithoutCompaction pins the negative side on the
// real entry point: an uncompacted session must not pay the pointer's tokens.
func TestBuildChatRequest_NoPointerWithoutCompaction(t *testing.T) {
	setupTestDBForBuiltinHistory(t)
	dir := withDataDirForRecovery(t)
	withAgents(t, map[string]*model.Agent{"rec-8": recoveryAgent("rec-8")})
	writeToolSwitches(t, dir, `{"disabled":[]}`)

	seedHistory(t, "sess-plain", [][2]string{
		{"user", "q"}, {"assistant", "a"},
	})

	req := BuildChatRequest("hello", "sess-plain", "/proj", builtinBackendID, "rec-8", "", "", "", "/proj", false)
	if strings.Contains(req.Prompt, "export_session") {
		t.Fatalf("no compaction means no pointer, got:\n%s", req.Prompt)
	}
}

// writeToolSwitches writes the tool-switch file the MCP server reads.
func writeToolSwitches(t *testing.T, dataDir, body string) {
	t.Helper()
	if err := os.WriteFile(mcpserver.ToolsPath(dataDir), []byte(body), 0o600); err != nil {
		t.Fatalf("write tool switches: %v", err)
	}
}
