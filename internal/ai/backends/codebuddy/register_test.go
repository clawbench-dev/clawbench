package codebuddy

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/ai/backends"
)

// CodeBuddy has no `login` subcommand: `codebuddy login` is parsed as a prompt
// and opens a session instead of signing in. The hint must send users to the
// TUI's `/login` (or the API-key env var). This used to say "运行 codebuddy
// login", which sent users down a path that could never log them in.
func TestRegistration_LoginHintDoesNotNameANonExistentSubcommand(t *testing.T) {
	p := backends.Lookup("codebuddy")
	require.NotNil(t, p, "the codebuddy package must register itself in init()")

	assert.Contains(t, p.Spec.LoginHint, "/login")
	assert.NotContains(t, p.Spec.LoginHint, "codebuddy login")
	assert.Empty(t, p.Spec.LoginCmd, "no terminal command signs CodeBuddy in on its own")
}
