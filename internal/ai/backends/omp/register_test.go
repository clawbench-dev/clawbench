package omp

import (
	"strings"
	"testing"

	"clawbench/internal/ai/backends"
	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOMPBackendPlugin_RegisteredInBackends(t *testing.T) {
	plugin := backends.Lookup("omp")
	require.NotNil(t, plugin, "omp should be registered in backends registry")
	assert.Equal(t, "omp", plugin.ID)
}

func TestOMPBackendPlugin_SpecFields(t *testing.T) {
	plugin := backends.Lookup("omp")
	require.NotNil(t, plugin)

	assert.Equal(t, "omp", plugin.Spec.ID)
	assert.Equal(t, "omp", plugin.Spec.Backend)
	assert.Equal(t, "omp", plugin.Spec.DefaultCmd)
	assert.Equal(t, "OMP", plugin.Spec.Name)
	// No bridge adapter: OMP ships its own ACP subcommand.
	assert.Equal(t, "omp acp", plugin.Spec.AcpCommand)
	// Both packages come from npm in one step: `omp` alone is a bun bundle, and
	// omp.sh's installer redirects to raw.githubusercontent.com, which some
	// networks cannot reach.
	assert.Equal(t, "npm install -g bun @oh-my-pi/pi-coding-agent", plugin.Spec.InstallCmd)
	assert.Equal(t, "omp", plugin.Spec.LoginCmd, "the TUI's /login is the sign-in surface")
	assert.NotEmpty(t, plugin.Spec.LoginHint)
	assert.NotZero(t, plugin.Spec.SortOrder)
}

// session/load is implemented (initialize advertises loadSession: true), so the
// explicit acp-load / acp-sync endpoints must attempt it.
func TestOMPBackendPlugin_AdvertisesLoadSession(t *testing.T) {
	plugin := backends.Lookup("omp")
	require.NotNil(t, plugin)
	assert.True(t, plugin.Spec.ACPLoadSession, "omp implements session/load")
}

// OMP renders its own <skills> listing from <agentDir>/skills, project
// .omp/skills, .agent/.agents/skills and the .claude/.codex/.opencode skill
// providers, so ClawBench must not inject a second copy. Unlike Pi it DOES read
// ~/.agents/skills, so that directory is declared too.
func TestOMPBackendPlugin_LoadsNativeSkills(t *testing.T) {
	plugin := backends.Lookup("omp")
	require.NotNil(t, plugin)
	assert.True(t, plugin.Spec.AutoLoadsNativeSkills)
	assert.Equal(t, []string{".omp/agent/skills", ".agents/skills"}, plugin.Spec.NativeSkillsDirs)
}

// The agent offers off/auto/low/medium/high as its thought_level values; the
// picker sends one of these strings verbatim, so a mismatch is a dead control.
func TestOMPBackendPlugin_ThinkingLevelsMatchAgent(t *testing.T) {
	plugin := backends.Lookup("omp")
	require.NotNil(t, plugin)
	assert.Equal(t, []string{"off", "auto", "low", "medium", "high"}, plugin.Spec.ThinkingEffortLevels)
}

// OMP answers {outcome:"injected"} to _session/steering mid-turn and sends no
// user_message_chunk echo, so the injected message merges into the running reply.
func TestOMPBackendPlugin_SupportsMidTurnSteering(t *testing.T) {
	plugin := backends.Lookup("omp")
	require.NotNil(t, plugin)
	assert.NotNil(t, plugin.MidTurn, "omp advertises _meta.steering.supported")
	assert.False(t, plugin.MidTurnSplitsReply, "no echo boundary → merge, not split")
}

// The title matcher appends the colon itself ("<key>:"), so a key that already
// ends with one would never match.
func TestOMPBackendPlugin_ToolTitlePrefixesHaveNoTrailingColon(t *testing.T) {
	plugin := backends.Lookup("omp")
	require.NotNil(t, plugin)
	require.NotNil(t, plugin.ACP)

	want := map[string]string{
		"read":  "Read",
		"write": "Write",
		"edit":  "Edit",
		"grep":  "Grep",
		"glob":  "Glob",
	}
	assert.Equal(t, want, plugin.ACP.ToolTitlePrefixes)
	for key := range plugin.ACP.ToolTitlePrefixes {
		assert.False(t, strings.HasSuffix(key, ":"), "prefix %q must not carry the colon", key)
	}
}

func TestOMPBackendPlugin_RemapsPathToFilePath(t *testing.T) {
	plugin := backends.Lookup("omp")
	require.NotNil(t, plugin)
	require.NotNil(t, plugin.ACP)
	assert.Equal(t, "file_path", plugin.ACP.InputRemaps["path"])
}

// A provider bound through ClawBench must reach OMP through a private agent
// directory: OMP resolves a model id against its own catalog, so an env-only
// binding leaves the model unknown and the turn falls back to OMP's default
// (measured 2026-12-13: set_config_option answered "Unknown ACP model").
func TestOMPBackendPlugin_AcceptsProviderBinding(t *testing.T) {
	assert.True(t, model.ProviderEnvSupported("omp", model.ProviderProtocolAnthropic))
	assert.True(t, model.ProviderEnvSupported("omp", model.ProviderProtocolOpenAI))

	plugin := backends.Lookup("omp")
	require.NotNil(t, plugin)
	require.NotNil(t, plugin.ProviderEnv)
	assert.Equal(t, "PI_CODING_AGENT_DIR", plugin.ProviderEnv.ConfigDirEnv)
	assert.Equal(t, "models.json", plugin.ProviderEnv.ConfigDirFile)
	assert.Equal(t, "clawbench", plugin.ProviderEnv.ConfigDirProviderID)
	assert.True(t, plugin.ProviderEnv.ConfigDirAddressPrefix, "model ids are provider/model")
	assert.True(t, plugin.ProviderEnv.ConfigDirDeclaresModels, "models must be listed in models.json")
	assert.Equal(t, ".omp/agent", plugin.ProviderEnv.UserConfigDir, "auth agent.db and sessions are symlinked back")
	assert.NotNil(t, plugin.ProviderEnv.ConfigDirRender)
}
