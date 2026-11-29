package doubao

import (
	"testing"

	"clawbench/internal/ai/backends"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDoubaoBackendPlugin_Registered(t *testing.T) {
	plugin := backends.Lookup("doubao")
	require.NotNil(t, plugin, "doubao should be registered in the backends registry")
	assert.Equal(t, "doubao", plugin.ID)
}

func TestDoubaoBackendPlugin_SpecFields(t *testing.T) {
	plugin := backends.Lookup("doubao")
	require.NotNil(t, plugin)

	spec := plugin.Spec
	assert.Equal(t, "doubao", spec.ID)
	assert.Equal(t, "doubao", spec.Backend)
	assert.Equal(t, "doubao", spec.DefaultCmd)
	assert.Equal(t, "Doubao", spec.Name)
	// `doubao --acp` is the documented ACP mode (alias `doubao acp serve`);
	// `--acp` is the shorter, stable form.
	assert.Equal(t, "doubao --acp", spec.AcpCommand)
	assert.True(t, spec.ACPLoadSession, "initialize advertises loadSession:true")
	assert.Equal(t, "npm install -g @bytedance/doubao-cli --foreground-scripts", spec.InstallCmd)
	assert.Equal(t, "doubao login", spec.LoginCmd)
	assert.Equal(t, "doubao login --qr=png", spec.QRLoginCmd)
	assert.NotZero(t, spec.SortOrder)
	// Measured on 2.38.4: any stdio MCP server makes session/new fail, so the
	// backend must not receive the user's MCP list at all.
	assert.True(t, spec.MCPUnsupported,
		"MCP servers cannot start in this CLI; injecting them fails every session/new")
	assert.Empty(t, spec.NativeSkillsDirs,
		"no home-level skill directory was verified; declaring one would stop ClawBench from injecting skills")
}

// Doubao speaks plain ACP: tools arrive with ACP `kind` values and canonical
// config options (model / thought_level), so it needs no per-backend mapping,
// no behavior hooks, no model source and no mid-turn policy.
func TestDoubaoBackendPlugin_NoBackendSpecificHooks(t *testing.T) {
	plugin := backends.Lookup("doubao")
	require.NotNil(t, plugin)

	assert.Nil(t, plugin.ACP)
	assert.Nil(t, plugin.Behavior)
	assert.Nil(t, plugin.ModelSource)
	assert.Nil(t, plugin.ListSessions, "session/list is advertised at initialize")
	assert.Nil(t, plugin.MidTurn, "the CLI has no steering method; messages queue")
	assert.Nil(t, plugin.MidTurnInProcess)
	assert.Nil(t, plugin.Implementation)
}

// The account session is created by a QR scan from the Doubao mobile app; there
// is no API key and no custom endpoint, so provider binding must be explicitly
// declared impossible rather than left unclassified.
func TestDoubaoBackendPlugin_NoProviderBinding(t *testing.T) {
	plugin := backends.Lookup("doubao")
	require.NotNil(t, plugin)
	require.NotNil(t, plugin.ProviderEnv)
	assert.Nil(t, plugin.ProviderEnv.Anthropic)
	assert.Nil(t, plugin.ProviderEnv.OpenAI)
	assert.Nil(t, plugin.ProviderEnv.Gemini)
	assert.Empty(t, plugin.ProviderEnv.KeyOnly)
	assert.Empty(t, plugin.ProviderEnv.OwnServiceEnv)
	assert.False(t, plugin.ProviderEnv.ConfigOnly)
}

func TestDoubaoBackendPlugin_OrphanPattern(t *testing.T) {
	plugin := backends.Lookup("doubao")
	require.NotNil(t, plugin)
	assert.Equal(t, "doubao", plugin.OrphanCmdline.Binary)
	assert.Equal(t, "--acp", plugin.OrphanCmdline.Arg)
}
