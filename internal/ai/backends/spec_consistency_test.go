package backends_test

import (
	"strings"
	"testing"

	"clawbench/internal/ai/backends"
	_ "clawbench/internal/ai/backends/all"
)

// The per-backend SpecFields tests used to pin every field of each spec
// verbatim in its own package. The invariants that actually catch a
// copy-paste or drift bug belong together here; value-specific pins that
// encode a measured fact (a login hint wording, a CLI flag, an install
// command) stay in their backend's own test.
func TestSpecInvariants(t *testing.T) {
	all := backends.All()
	if len(all) == 0 {
		t.Fatal("no backends registered at init")
	}
	for _, p := range all {
		if p == nil {
			t.Error("nil plugin in registry")
			continue
		}
		// Test-registered stand-ins without a spec are not product backends.
		if p.Spec.ID == "" {
			continue
		}
		if p.Spec.ID == "builtin" {
			continue // the in-process builtin agent is not a CLI: no command to spawn
		}
		if p.Spec.Backend != p.Spec.ID {
			t.Errorf("%s: Spec.Backend = %q, must equal Spec.ID (ACP dispatch keys on it)", p.ID, p.Spec.Backend)
		}
		if p.Spec.DefaultCmd == "" {
			t.Errorf("%s: empty DefaultCmd", p.ID)
		}
		if p.Spec.Name == "" {
			t.Errorf("%s: empty Spec.Name", p.ID)
		}
		// npx bridges legitimately spawn a fetched adapter rather than the CLI
		// they drive; every other ACP command must invoke the detected binary.
		if p.Spec.AcpCommand != "" && !strings.Contains(p.Spec.AcpCommand, "npx ") {
			fields := strings.Fields(p.Spec.AcpCommand)
			if len(fields) == 0 || fields[0] != p.Spec.DefaultCmd {
				t.Errorf("%s: AcpCommand %q must start with DefaultCmd %q (detection checks one binary, spawn must use it)",
					p.ID, p.Spec.AcpCommand, p.Spec.DefaultCmd)
			}
		}
	}
}
