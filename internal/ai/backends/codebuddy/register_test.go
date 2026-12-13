package codebuddy

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/ai/backends"
	"clawbench/internal/model"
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

// The account form's edition picker is driven by this declaration. Dropping it
// would silently hide the picker for the only backend that has editions, and
// the form would fall back to the credential-only layout.
func TestRegistration_DeclaresOwnServiceDeployments(t *testing.T) {
	p := backends.Lookup("codebuddy")
	require.NotNil(t, p, "the codebuddy package must register itself in init()")
	require.NotNil(t, p.ProviderEnv)

	assert.Equal(t, []string{
		"",
		model.ProviderDeploymentInternal,
		model.ProviderDeploymentIOA,
		model.ProviderDeploymentCloudhosted,
		model.ProviderDeploymentSelfhosted,
	}, p.ProviderEnv.OwnServiceDeployments)
	assert.True(t, model.ProviderSupportsDeployment("codebuddy"),
		"the edition env switch and the declared list must stay in sync")
}
