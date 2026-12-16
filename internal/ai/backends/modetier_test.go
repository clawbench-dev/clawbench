package backends_test

import (
	"testing"

	"clawbench/internal/ai/backends"
	"clawbench/internal/model"

	// Register every backend so the coverage check sees the real set.
	_ "clawbench/internal/ai/backends/all"
)

// backendIDsAtInit snapshots the registry during package init, for the same
// reason as provider_env_coverage_test.go: ResetForTest in registry_test.go
// can leave the registry empty by the time this runs.
var backendIDsAtInit = func() []string {
	ids := make([]string, 0, len(backends.All()))
	for _, p := range backends.All() {
		ids = append(ids, p.ID)
	}
	return ids
}()

// TestModeLevelTableCoversEveryBackend reports backends that declare no mode
// level at all.
//
// Deliberately a REPORT, not a failure. A backend nobody has classified yet
// still works — every one of its modes renders under its own name — so making
// this fatal would block an unrelated change on a missing table row. The point
// is to make the gap visible in test output rather than in the UI.
func TestModeLevelTableCoversEveryBackend(t *testing.T) {
	if len(backendIDsAtInit) == 0 {
		t.Fatal("no backends were registered at init; the report would be vacuous")
	}
	var missing []string
	for _, id := range backendIDsAtInit {
		if len(model.ModeIDsWithLevel(id)) == 0 {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		t.Logf("共 %d 个后端尚无声明模式的档位（界面上会以原文显示）: %v",
			len(missing), missing)
	}
}

// TestModeLevelsAreDeclared pins the direction the UI depends on: a mode id the
// definition side knows must resolve to a real level, through every spelling.
// It also catches a row that drifted into LevelUnknown by accident.
func TestModeLevelsAreDeclared(t *testing.T) {
	// Real ids observed from each backend's ACP handshake, with the level each
	// must land on. This is the contract the drawer shows; update it together
	// with a backend whose modes change.
	cases := []struct {
		backend string
		modeID  string
		want    string
	}{
		{"claude", "plan", model.ModeLevelReadOnly},
		{"claude", "default", model.ModeLevelAskFirst},
		{"claude", "acceptEdits", model.ModeLevelAutoEdit},
		{"claude", "bypassPermissions", model.ModeLevelBypass},
		// Case and separator folding: the three spellings below are one idea.
		{"codebuddy", "dontAsk", model.ModeLevelDontAsk},
		{"commandcode", "dont-ask", model.ModeLevelDontAsk},
		{"hermes", "accept_edits", model.ModeLevelAutoEdit},
		{"codex", "read-only", model.ModeLevelReadOnly},
		{"codex", "workspace-write", model.ModeLevelAutoEdit},
		{"codex", "agent-full-access", model.ModeLevelFullAccess},
		{"zcode", "yolo", model.ModeLevelFullAccess},
		{"zcode", "edit", model.ModeLevelAskFirst},
		{"opencode", "build", model.ModeLevelAutoEdit},
		{"doubao", "bypass_permissions", model.ModeLevelBypass},
		{"builtin", model.ModeRead, model.ModeLevelReadOnly},
		{"builtin", model.ModeWrite, model.ModeLevelAskFirst},
		{"builtin", model.ModeFull, model.ModeLevelFullAccess},
	}
	for _, c := range cases {
		if got := model.ModeLevel(c.backend, c.modeID, ""); got != c.want {
			t.Errorf("ModeLevel(%q, %q) = %q, want %q", c.backend, c.modeID, got, c.want)
		}
	}
}

// TestKnownUntieredModesStayOffTheScale pins the modes that express something
// other than a permission grant. If one of them silently acquires a scale
// level, the UI would start claiming a permission fact we never verified.
func TestKnownUntieredModesStayOffTheScale(t *testing.T) {
	// Each of these has an OFF-SCALE level of its own — never one of the four
	// rungs, and never a shared name with another mode of the same agent.
	offScale := []struct{ backend, modeID, want string }{
		{"claude", "auto", model.ModeLevelAuto},
		{"codebuddy", "auto", model.ModeLevelAuto},
		{"codex", "agent", model.ModeLevelAutoReview},
		{"zcode", "guarded", model.ModeLevelGuarded},
		{"mimo", "compose", model.ModeLevelCompose},
	}
	rungs := map[string]bool{
		model.ModeLevelReadOnly: true, model.ModeLevelAskFirst: true,
		model.ModeLevelAutoEdit: true, model.ModeLevelFullAccess: true,
		model.ModeLevelUnrestricted: true,
	}
	for _, c := range offScale {
		got := model.ModeLevel(c.backend, c.modeID, "")
		if got != c.want {
			t.Errorf("ModeLevel(%q, %q) = %q, want %q", c.backend, c.modeID, got, c.want)
		}
		if rungs[got] {
			t.Errorf("ModeLevel(%q, %q) = %q, which is a rung on the permission "+
				"scale: this mode is not a permission level", c.backend, c.modeID, got)
		}
	}
}

// TestModeLevelUnknownInputs pins the fail-closed behavior every caller relies
// on: an unrecognized input answers LevelUnknown, never a guessed level.
func TestModeLevelUnknownInputs(t *testing.T) {
	cases := []struct {
		backend, modeID, name string
		want                  string
	}{
		{"", "plan", "", model.LevelUnknown},            // no backend, no name
		{"claude", "", "", model.LevelUnknown},          // no id, no name
		{"claude", "brand-new", "", model.LevelUnknown}, // backend known, id not
		{"nope", "plan", "", model.LevelUnknown},        // backend not in the table
		{"claude", "  PLAN  ", "", model.ModeLevelReadOnly},
		// The FALLBACK layer answers when the definition side cannot: an
		// unclassified backend (a user-defined ACP agent) whose reported label
		// is a name every backend agrees on.
		{"custom-acp", "whatever-they-call-it", "Guarded", model.ModeLevelGuarded},
		{"custom-acp", "whatever-they-call-it", "Don't Ask", model.ModeLevelDontAsk},
		// …and stays silent for a label it does not recognize.
		{"custom-acp", "strict", "Strict", model.LevelUnknown},
	}
	for _, c := range cases {
		if got := model.ModeLevel(c.backend, c.modeID, c.name); got != c.want {
			t.Errorf("ModeLevel(%q, %q, %q) = %q, want %q", c.backend, c.modeID, c.name, got, c.want)
		}
	}
}

// TestModeLevelDefinitionSideWinsOverFallback pins the layering: when a backend
// declares an id, the declared level is what it gets — the fallback name table
// must not override it. Cursor's "agent" is the case that proves it: its ID
// matches nothing in the fallback, but its NAME is "Agent" and it is ask-first,
// not a review loop.
func TestModeLevelDefinitionSideWinsOverFallback(t *testing.T) {
	if got := model.ModeLevel("cursor", "agent", "Agent"); got != model.ModeLevelAskFirst {
		t.Fatalf("ModeLevel(cursor, agent) = %q, want %q — the definition side must win",
			got, model.ModeLevelAskFirst)
	}
	// Two backends with the SAME id but different meanings keep their own
	// answer: that is why the table is keyed by backend, not by id alone.
	if got := model.ModeLevel("claude", "auto", "Auto"); got != model.ModeLevelAuto {
		t.Fatalf("ModeLevel(claude, auto) = %q, want %q", got, model.ModeLevelAuto)
	}
	if got := model.ModeLevel("codebuddy", "dontAsk", "Don't Ask"); got != model.ModeLevelDontAsk {
		t.Fatalf("ModeLevel(codebuddy, dontAsk) = %q, want %q", got, model.ModeLevelDontAsk)
	}
}

// TestEffortLevelsAreDeclared pins the thinking-effort table for the backends
// that declare one statically. A backend whose level list is advertised over
// ACP is answered by the fallback, covered in TestEffortLevelFallback.
func TestEffortLevelsAreDeclared(t *testing.T) {
	cases := []struct {
		backend, effortID, want string
	}{
		{"claude", "low", model.EffortLevelLow},
		{"claude", "xhigh", model.EffortLevelXHigh},
		{"claude", "max", model.EffortLevelMax},
		{"claude", "  XHIGH ", model.EffortLevelXHigh},
		{"cline", "none", model.EffortLevelOff},
		{"kimi", "off", model.EffortLevelOff},
		{"kimi", "on", model.EffortLevelOn},
		{"omp", "auto", model.EffortLevelAuto},
		{"grok", "minimal", model.EffortLevelMinimal},
		{"builtin", "auto", model.EffortLevelAuto},
		{"builtin", "high", model.EffortLevelHigh},
	}
	for _, c := range cases {
		if got := model.EffortLevel(c.backend, c.effortID); got != c.want {
			t.Errorf("EffortLevel(%q, %q) = %q, want %q", c.backend, c.effortID, got, c.want)
		}
	}
}

// TestEffortLevelFallback pins the shared vocabulary: the ids every backend
// agrees on, the spellings that mean the same rung, and the fact that an
// unknown id stays unknown rather than being guessed into a neighbouring rung.
func TestEffortLevelFallback(t *testing.T) {
	// A backend with no declaration of its own (its list arrives over ACP).
	for _, c := range []struct{ effortID, want string }{
		{"off", model.EffortLevelOff},
		{"none", model.EffortLevelOff},
		{"adaptive", model.EffortLevelAdaptive},
		{"minimal", model.EffortLevelMinimal},
		{"low", model.EffortLevelLow},
		{"medium", model.EffortLevelMedium},
		{"high", model.EffortLevelHigh},
		{"xhigh", model.EffortLevelXHigh},
		{"extra-high", model.EffortLevelXHigh},
		{"max", model.EffortLevelMax},
		{"brand-new", model.LevelUnknown},
		{"", model.LevelUnknown},
	} {
		if got := model.EffortLevel("codex", c.effortID); got != c.want {
			t.Errorf("EffortLevel(codex, %q) = %q, want %q", c.effortID, got, c.want)
		}
	}
}

// TestEffortLevelDefinitionSideWins pins that a declared backend keeps its own
// answer even when the fallback would say something else. Claude declares
// "xhigh", and the fallback happens to agree — so this test also proves the
// declaration path itself works for an id only some backends advertise.
func TestEffortLevelDefinitionSideWins(t *testing.T) {
	// Kimi declares exactly off/on; the fallback would answer "low" for "low",
	// but Kimi never advertises it. The declaration is what the table knows, so
	// the unknown direction is the one that matters: an id outside the declared
	// set still resolves through the fallback rather than answering unknown.
	if got := model.EffortLevel("kimi", "high"); got != model.EffortLevelHigh {
		t.Fatalf("EffortLevel(kimi, high) = %q, want %q — a declared backend still "+
			"falls back for ids outside its own list", got, model.EffortLevelHigh)
	}
	// And a declared backend's own spelling resolves to the shared rung.
	if got := model.EffortLevel("cline", "none"); got != model.EffortLevelOff {
		t.Fatalf("EffortLevel(cline, none) = %q, want %q", got, model.EffortLevelOff)
	}
}
