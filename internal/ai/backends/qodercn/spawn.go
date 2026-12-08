package qodercn

import (
	"clawbench/internal/ai"
)

// exposeTokenUsageEnv is injected into every Qoder CN ACP process.
//
// Same CLI codebase as the international build (only the brand constant
// differs), so it reads the CN-prefixed variable. Without it
// PromptResponse.usage is all zeros and no usage_update is sent, leaving the
// session's context panel empty (issue #790). The name is NOT interchangeable
// with the international QODER_EXPOSE_TOKEN_USAGE — the two builds keep
// separate variable namespaces.
const exposeTokenUsageEnv = "QODERCN_EXPOSE_TOKEN_USAGE=1" //nolint:gosec // an environment variable name, not a credential

// spawnHooks returns Qoder CN's spawn-time environment customization.
func spawnHooks() *ai.ACPSpawnHooks {
	return &ai.ACPSpawnHooks{Env: spawnEnv}
}

func spawnEnv(ai.ACPSpawnContext) []string {
	return []string{exposeTokenUsageEnv}
}
