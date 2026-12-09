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

// TestModeTierTableCoversEveryBackend reports backends that have no entry in
// the tier table.
//
// Deliberately a REPORT, not a failure. A backend nobody has classified yet
// still works — every one of its modes renders under its own name — so making
// this fatal would block an unrelated change on a missing table row. The point
// is to make the gap visible in test output rather than in the UI.
func TestModeTierTableCoversEveryBackend(t *testing.T) {
	if len(backendIDsAtInit) == 0 {
		t.Fatal("no backends were registered at init; the report would be vacuous")
	}
	var missing []string
	for _, id := range backendIDsAtInit {
		if len(model.TieredModeIDs(id)) == 0 {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		t.Logf("共 %d 个后端尚无可归入四档的模式（界面上会以原文显示）: %v",
			len(missing), missing)
	}
}

// TestModeTierIdsAreTiered pins the direction the UI depends on: a mode id
// this table knows must resolve to a real tier, and the four-level order must
// hold. It also catches a row that drifted into TierUnknown by accident.
func TestModeTierIdsAreTiered(t *testing.T) {
	// Real ids observed from each backend's ACP handshake, with the tier each
	// must land on. This is the contract the drawer shows; update it together
	// with a backend whose modes change.
	cases := []struct {
		backend string
		modeID  string
		want    int
	}{
		{"claude", "plan", model.TierReadOnly},
		{"claude", "default", model.TierAskFirst},
		{"claude", "acceptEdits", model.TierAutoEdit},
		{"claude", "bypassPermissions", model.TierFullAccess},
		// Case and separator folding: the three spellings below are one idea.
		{"codebuddy", "dontAsk", model.TierFullAccess},
		{"commandcode", "dont-ask", model.TierFullAccess},
		{"hermes", "accept_edits", model.TierAutoEdit},
		{"codex", "read-only", model.TierReadOnly},
		{"codex", "workspace-write", model.TierAutoEdit},
		{"codex", "agent-full-access", model.TierFullAccess},
		{"zcode", "yolo", model.TierFullAccess},
		{"zcode", "edit", model.TierAskFirst},
		{"opencode", "build", model.TierAutoEdit},
		{"doubao", "bypass_permissions", model.TierFullAccess},
		{"builtin", model.ModeRead, model.TierReadOnly},
		{"builtin", model.ModeWrite, model.TierAskFirst},
		{"builtin", model.ModeFull, model.TierFullAccess},
	}
	for _, c := range cases {
		if got := model.ModeTier(c.backend, c.modeID); got != c.want {
			t.Errorf("ModeTier(%q, %q) = %d, want %d", c.backend, c.modeID, got, c.want)
		}
	}
}

// TestKnownUntieredModesStayUntiered pins the modes that were deliberately
// left off the scale. If one of them silently acquires a tier, the UI would
// start claiming a permission level we never verified.
func TestKnownUntieredModesStayUntiered(t *testing.T) {
	untiered := []struct{ backend, modeID string }{
		{"claude", "auto"},
		{"codebuddy", "auto"},
		{"codex", "agent"},
		{"zcode", "guarded"},
		{"mimo", "compose"},
	}
	for _, c := range untiered {
		if got := model.ModeTier(c.backend, c.modeID); got != model.TierUnknown {
			t.Errorf("ModeTier(%q, %q) = %d, want TierUnknown (this mode is not a "+
				"permission level and must keep its own name)", c.backend, c.modeID, got)
		}
	}
}

// TestModeTierUnknownInputs pins the fail-open-to-unknown behaviour every
// caller relies on: an unrecognised input answers TierUnknown, never a tier.
func TestModeTierUnknownInputs(t *testing.T) {
	cases := []struct{ backend, modeID string }{
		{"", "plan"},              // no backend
		{"claude", ""},            // no id
		{"claude", "brand-new"},   // backend known, id not
		{"nope", "plan"},          // backend not in the table
		{"claude", "  PLAN  "},    // space, still tiered
	}
	wantTiers := []int{model.TierUnknown, model.TierUnknown, model.TierUnknown, model.TierUnknown, model.TierReadOnly}
	for i, c := range cases {
		if got := model.ModeTier(c.backend, c.modeID); got != wantTiers[i] {
			t.Errorf("ModeTier(%q, %q) = %d, want %d", c.backend, c.modeID, got, wantTiers[i])
		}
	}
}
