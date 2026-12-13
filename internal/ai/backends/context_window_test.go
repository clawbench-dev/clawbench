package backends_test

import (
	"testing"

	"clawbench/internal/model"

	_ "clawbench/internal/ai/backends/all"
)

// TestContextWindowAssumption pins the one backend whose adapter reports token
// counts but never a window (issue #790). The value is a per-backend fact, so
// it must come from that backend's Spec rather than a switch in the shared
// prompt path.
func TestContextWindowAssumption(t *testing.T) {
	for _, id := range []string{"qoder", "qodercn"} {
		if got := model.BackendContextWindow(id); got != 200000 {
			t.Errorf("BackendContextWindow(%q) = %d, want 200000", id, got)
		}
	}
	// Every other backend either reports a real window or has none to assume.
	for _, id := range []string{"claude", "codex", "opencode", "no-such-backend", ""} {
		if got := model.BackendContextWindow(id); got != 0 {
			t.Errorf("BackendContextWindow(%q) = %d, want 0 (no assumption)", id, got)
		}
	}
}
