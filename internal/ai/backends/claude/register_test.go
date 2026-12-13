package claude

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/ai/backends"
)

// Claude Code has no bare `claude login`; the terminal command is
// `claude auth login` (verified on 2.1.310), and `/login` works inside the TUI.
func TestRegistration_LoginHintNamesAuthLogin(t *testing.T) {
	p := backends.Lookup("claude")
	require.NotNil(t, p, "the claude package must register itself in init()")

	assert.Contains(t, p.Spec.LoginHint, "claude auth login")
	assert.NotContains(t, p.Spec.LoginHint, "claude login")
}
