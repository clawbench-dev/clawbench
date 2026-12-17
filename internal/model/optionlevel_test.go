package model

import (
	"sort"
	"testing"
)

// The option-level tables are the one place that decides what a backend's own
// mode / effort id MEANS. The UI only renders the label it is handed, so a row
// that answers LevelUnknown silently degrades the picker to the agent's own
// wording, and a row that answers the wrong level states a permission fact we
// cannot verify. These tests pin the three layers in order.

func TestModeLevel_BackendTableWins(t *testing.T) {
	cases := []struct {
		name     string
		backend  string
		modeID   string
		reported string
		want     string
	}{
		{"claude plan", "claude", "plan", "Plan", ModeLevelReadOnly},
		{"claude accept edits", "claude", "acceptEdits", "Accept Edits", ModeLevelAutoEdit},
		{"claude auto is its own level", "claude", "auto", "Auto", ModeLevelAuto},
		{"codebuddy dontAsk", "codebuddy", "dontAsk", "Don't Ask", ModeLevelDontAsk},
		{"codex agent full access", "codex", "agentFullAccess", "Agent (full access)", ModeLevelFullAccess},
		{"cursor ask is not read-only", "cursor", "ask", "Ask", ModeLevelAsk},
		{"zcode guarded is off the scale", "zcode", "guarded", "Guarded", ModeLevelGuarded},
		{"mimo compose is backend-specific", "mimo", "compose", "Compose", ModeLevelCompose},
		// Spelling differences must not change the answer: the same backend
		// spells the same idea two ways across versions.
		{"dont-ask spelling", "commandcode", "dont-ask", "", ModeLevelDontAsk},
		{"dont_ask spelling", "commandcode", "dont_ask", "", ModeLevelDontAsk},
		{"DONT ASK spelling", "commandcode", "DONT ASK", "", ModeLevelDontAsk},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ModeLevel(c.backend, c.modeID, c.reported); got != c.want {
				t.Errorf("ModeLevel(%q, %q, %q) = %q, want %q", c.backend, c.modeID, c.reported, got, c.want)
			}
		})
	}
}

func TestModeLevel_FallsBackToReportedName(t *testing.T) {
	// A backend with no table of its own (or a custom ACP agent whose ids are
	// whatever the tool invented) is answered by the reported NAME, so one row
	// works across backends.
	cases := []struct {
		name     string
		backend  string
		modeID   string
		reported string
		want     string
	}{
		{"unclassified backend, known name", "custom-acp", "some-id", "Ask", ModeLevelAsk},
		{"unclassified backend, full access", "custom-acp", "x", "Full access", ModeLevelUnrestricted},
		{"bypass approvals alias", "custom-acp", "x", "Bypass Approvals", ModeLevelBypass},
		{"auto review name", "custom-acp", "x", "Auto review", ModeLevelAutoReview},
		{"empty backend, known name", "", "x", "Don't Ask", ModeLevelDontAsk},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ModeLevel(c.backend, c.modeID, c.reported); got != c.want {
				t.Errorf("ModeLevel(%q, %q, %q) = %q, want %q", c.backend, c.modeID, c.reported, got, c.want)
			}
		})
	}
}

func TestModeLevel_UnknownAnswersLevelUnknown(t *testing.T) {
	// Neither table knows it: answer "unknown" so the UI shows the agent's own
	// label verbatim instead of guessing a permission fact.
	cases := []struct {
		backend  string
		modeID   string
		reported string
	}{
		{"custom-acp", "turbo", "Turbo"},
		{"claude", "nonexistent-mode", "Nonexistent"},
		{"", "", ""},
	}
	for _, c := range cases {
		if got := ModeLevel(c.backend, c.modeID, c.reported); got != LevelUnknown {
			t.Errorf("ModeLevel(%q, %q, %q) = %q, want LevelUnknown", c.backend, c.modeID, c.reported, got)
		}
	}
}

func TestModeLevel_BackendTableIsNotOverriddenByName(t *testing.T) {
	// The definition side answers first and is never re-asked by name: cursor's
	// "ask" is ModeLevelAsk even though its reported name would match the same
	// row, and codex's "agent" is autoReview even when the label says "Agent".
	if got := ModeLevel("codex", "agent", "Agent"); got != ModeLevelAutoReview {
		t.Errorf("codex agent = %q, want %q", got, ModeLevelAutoReview)
	}
	if got := ModeLevel("claude", "plan", "Auto"); got != ModeLevelReadOnly {
		t.Errorf("claude plan = %q, want %q (the backend's own id wins over the reported name)", got, ModeLevelReadOnly)
	}
}

func TestEffortLevel_BackendTableThenFallback(t *testing.T) {
	cases := []struct {
		name     string
		backend  string
		effortID string
		want     string
	}{
		{"claude xhigh", "claude", "xhigh", EffortLevelXHigh},
		{"claude max", "claude", "max", EffortLevelMax},
		{"claude high with different case", "claude", "HIGH", EffortLevelHigh},
		{"kimi off", "kimi", "off", EffortLevelOff},
		{"dsh max", "dsh", "max", EffortLevelMax},
		// A backend absent from the definition table is answered by the shared
		// vocabulary (the ACP-only ones, whose list arrives over the wire).
		{"unknown backend, shared spelling", "some-acp-only", "medium", EffortLevelMedium},
		{"unknown backend, none maps to off", "some-acp-only", "none", EffortLevelOff},
		{"unknown backend, extra-high maps to xhigh", "some-acp-only", "extra-high", EffortLevelXHigh},
		{"unknown backend, extra_high spelling", "some-acp-only", "extra_high", EffortLevelXHigh},
		{"unknown backend, adaptive", "some-acp-only", "adaptive", EffortLevelAdaptive},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := EffortLevel(c.backend, c.effortID); got != c.want {
				t.Errorf("EffortLevel(%q, %q) = %q, want %q", c.backend, c.effortID, got, c.want)
			}
		})
	}
}

func TestEffortLevel_UnknownAnswersLevelUnknown(t *testing.T) {
	for _, c := range []struct{ backend, id string }{
		{"claude", "turbo"},
		{"some-acp-only", "turbo"},
		{"", ""},
	} {
		if got := EffortLevel(c.backend, c.id); got != LevelUnknown {
			t.Errorf("EffortLevel(%q, %q) = %q, want LevelUnknown", c.backend, c.id, got)
		}
	}
}

func TestModeIDsWithLevel_DeclaresEveryBackendTable(t *testing.T) {
	// The ids a backend declares are what the drift test pins against the modes
	// the agent actually advertises; a backend with no table answers nil so the
	// caller can tell "no picker" from "empty picker".
	ids := ModeIDsWithLevel("claude")
	sort.Strings(ids)
	want := []string{"acceptedits", "auto", "bypasspermissions", "default", "plan"}
	if len(ids) != len(want) {
		t.Fatalf("claude mode ids = %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Errorf("claude mode ids = %v, want %v", ids, want)
			break
		}
	}
	// A backend whose table exists but is empty answers an empty slice, not nil:
	// it HAS a mode picker, it just declares nothing.
	if got := ModeIDsWithLevel("cline"); got == nil || len(got) != 0 {
		t.Errorf("cline mode ids = %v, want an empty non-nil slice", got)
	}
	// A backend with no table at all answers nil.
	if got := ModeIDsWithLevel("no-such-backend"); got != nil {
		t.Errorf("unknown backend mode ids = %v, want nil", got)
	}
}

func TestEffortIDsWithLevel_DeclaresEveryBackendTable(t *testing.T) {
	ids := EffortIDsWithLevel("claude")
	sort.Strings(ids)
	want := []string{"high", "low", "max", "medium", "xhigh"}
	if len(ids) != len(want) {
		t.Fatalf("claude effort ids = %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Errorf("claude effort ids = %v, want %v", ids, want)
			break
		}
	}
	if got := EffortIDsWithLevel("no-such-backend"); got != nil {
		t.Errorf("unknown backend effort ids = %v, want nil", got)
	}
}

func TestEffortLevels_FallsBackToTheIdItself(t *testing.T) {
	// effortLevels is how a backend whose ids already ARE the shared vocabulary
	// declares its list. An id the vocabulary does not know is kept as its own
	// level so the picker still shows something rather than LevelUnknown.
	got := effortLevels("low", "turbo-mode")
	if got["low"] != EffortLevelLow {
		t.Errorf("low = %q, want %q", got["low"], EffortLevelLow)
	}
	if got["turbomode"] != "turbomode" {
		t.Errorf("an unknown id must keep its own (normalized) key as its level, got %q", got["turbomode"])
	}
}

func TestNormalizeOptionKey_FoldsSpellingDifferences(t *testing.T) {
	// One table row has to cover every spelling a backend may use, otherwise the
	// picker shows an untranslated row for one version of the same agent.
	cases := []struct {
		in, want string
	}{
		{"dontAsk", "dontask"},
		{"Don't Ask", "dontask"},
		{"don’t ask", "dontask"}, // typographic apostrophe: non-ASCII bytes dropped
		{"dont-ask", "dontask"},
		{"dont_ask", "dontask"},
		{"DONT ASK", "dontask"},
		{"  Accept Edits  ", "acceptedits"},
		{"acceptEdits", "acceptedits"},
		{"accept_edits", "acceptedits"},
		{"agentFullAccess", "agentfullaccess"},
		{"", ""},
		{"全角", ""}, // no ASCII key can carry these
	}
	for _, c := range cases {
		if got := normalizeOptionKey(c.in); got != c.want {
			t.Errorf("normalizeOptionKey(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestOptionLevelTables_KeysAreAlreadyNormalized(t *testing.T) {
	// A key written in a form normalizeOptionKey would rewrite can never be
	// looked up, so the row would be dead weight that silently answers unknown.
	for backend, levels := range modeLevelByID {
		for id := range levels {
			if normalized := normalizeOptionKey(id); normalized != id {
				t.Errorf("modeLevelByID[%q] key %q is not normalized (want %q)", backend, id, normalized)
			}
		}
	}
	for backend, levels := range effortLevelByBackend {
		for id := range levels {
			if normalized := normalizeOptionKey(id); normalized != id {
				t.Errorf("effortLevelByBackend[%q] key %q is not normalized (want %q)", backend, id, normalized)
			}
		}
	}
	for name := range modeLevelByName {
		if normalized := normalizeOptionKey(name); normalized != name {
			t.Errorf("modeLevelByName key %q is not normalized (want %q)", name, normalized)
		}
	}
	for id := range effortLevelFallback {
		if normalized := normalizeOptionKey(id); normalized != id {
			t.Errorf("effortLevelFallback key %q is not normalized (want %q)", id, normalized)
		}
	}
}

func TestModeLevelByName_OnlyNamesAnOffScaleOrScaledLevel(t *testing.T) {
	// Every row must answer a level the client has a label for; an empty or
	// misspelled constant would render as an empty picker row.
	known := map[string]bool{
		LevelUnknown:          true,
		ModeLevelReadOnly:     true,
		ModeLevelAskFirst:     true,
		ModeLevelAutoEdit:     true,
		ModeLevelFullAccess:   true,
		ModeLevelUnrestricted: true,
		ModeLevelAuto:         true,
		ModeLevelAutoReview:   true,
		ModeLevelGuarded:      true,
		ModeLevelCompose:      true,
		ModeLevelAsk:          true,
		ModeLevelDontAsk:      true,
		ModeLevelBypass:       true,
	}
	for name, level := range modeLevelByName {
		if !known[level] {
			t.Errorf("modeLevelByName[%q] = %q, which is not a declared level constant", name, level)
		}
	}
	for backend, levels := range modeLevelByID {
		for id, level := range levels {
			if !known[level] || level == LevelUnknown {
				t.Errorf("modeLevelByID[%q][%q] = %q, which is not a declared level constant", backend, id, level)
			}
		}
	}
}
