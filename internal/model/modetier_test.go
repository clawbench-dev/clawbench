package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The mode-tier table is the app's answer to "is this agent's mode the same
// grant as that one?". Two functions carry the whole contract and neither had a
// test, so the diff-coverage gate caught the gap: a typo in a table key, or a
// normalization that stops folding "dont-ask"/"dontAsk", would silently demote
// a mode to TierUnknown — the UI would then show it as its own separate level
// and a user switching agents would lose the warning that they just widened
// their permissions.

// normalizeModeID is the part that makes one table row serve three spellings.
func TestNormalizeModeID(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"dontAsk", "dontask"},
		{"dont-ask", "dontask"},
		{"dont_ask", "dontask"},
		{"dont ask", "dontask"},
		{"DontAsk", "dontask"},
		{"  dontAsk  ", "dontask"},
		{"DONT-ASK", "dontask"},
		{"acceptEdits", "acceptedits"},
		{"accept-edits", "acceptedits"},
		// Already normalized input is returned unchanged, not re-mangled.
		{"plan", "plan"},
		{"", ""},
		// Only '-' '_' and ' ' are separators; any other punctuation is a real
		// character and must survive, or two distinct ids could collide.
		{"a.b", "a.b"},
		{"a/b", "a/b"},
	}
	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			if got := normalizeModeID(c.in); got != c.want {
				t.Fatalf("normalizeModeID(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

// ModeTier: a registered backend + a registered id answers that id's tier,
// through any of its spellings, and everything else answers TierUnknown rather
// than guessing.
func TestModeTier(t *testing.T) {
	cases := []struct {
		name      string
		backendID string
		modeID    string
		want      int
	}{
		{"exact id", "claude", "plan", TierReadOnly},
		{"camelCase folds to the table key", "claude", "acceptEdits", TierAutoEdit},
		{"hyphenated spelling folds", "claude", "accept-edits", TierAutoEdit},
		{"surrounding space is trimmed", "claude", "  bypasspermissions ", TierFullAccess},
		{"the builtin agent's own mode constants", "builtin", ModeFull, TierFullAccess},
		{"a second builtin constant", "builtin", ModeRead, TierReadOnly},

		// Fail to TierUnknown, never to a guessed level.
		{"unregistered backend", "no-such-agent", "plan", TierUnknown},
		{"unregistered mode on a known backend", "claude", "no-such-mode", TierUnknown},
		{"empty backend", "", "plan", TierUnknown},
		{"empty mode", "claude", "", TierUnknown},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ModeTier(c.backendID, c.modeID); got != c.want {
				t.Fatalf("ModeTier(%q, %q) = %d, want %d",
					c.backendID, c.modeID, got, c.want)
			}
		})
	}
}

// A mode that expresses something other than a permission grant must stay
// untiered. Claude's "auto" is the documented case: it is not the same grant as
// another agent's identically named mode, so placing it on the scale would
// state a permission fact the table cannot back up.
func TestModeTierLeavesNonPermissionModesUntiered(t *testing.T) {
	for _, c := range []struct{ backendID, modeID string }{
		{"claude", "auto"},
		{"codex", "agent"},
		{"zcode", "guarded"},
		{"mimo", "compose"},
	} {
		if got := ModeTier(c.backendID, c.modeID); got != TierUnknown {
			t.Fatalf("ModeTier(%q, %q) = %d, want TierUnknown: this mode is not "+
				"a rung on the permission scale", c.backendID, c.modeID, got)
		}
	}
}

// Every tier in the table must be one of the five documented constants. A
// hand-written 5 or a 0-by-typo would sort into the UI as a level that does not
// exist.
func TestModeTierTableOnlyUsesDefinedTiers(t *testing.T) {
	valid := map[int]string{
		TierUnknown:    "TierUnknown",
		TierReadOnly:   "TierReadOnly",
		TierAskFirst:   "TierAskFirst",
		TierAutoEdit:   "TierAutoEdit",
		TierFullAccess: "TierFullAccess",
	}
	for backendID, tiers := range modeTierByID {
		for modeID, tier := range tiers {
			if _, ok := valid[tier]; !ok {
				t.Fatalf("backend %q mode %q has tier %d, which is not a defined "+
					"Tier* constant", backendID, modeID, tier)
			}
		}
	}
}

// TestTieredModeIDs pins the listing helper: it reports every mode that HAS a
// tier for a known backend, and nothing for an unknown one (so the pinning test
// in the backend packages fails loudly instead of silently passing empty).
func TestTieredModeIDs(t *testing.T) {
	ids := TieredModeIDs("codex")
	require.ElementsMatch(t, []string{"readonly", "workspacewrite", "agentfullaccess"}, ids)

	require.Empty(t, TieredModeIDs("no-such-backend"))

	// A backend with an empty tier map is known but has no tiered modes.
	require.Empty(t, TieredModeIDs("copilot"))
}
