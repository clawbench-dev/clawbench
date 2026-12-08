package qoder

import (
	"clawbench/internal/ai"
)

// exposeTokenUsageEnv is injected into every Qoder ACP process.
//
// Without it the CLI answers session/prompt with a zeroed
// PromptResponse.usage ({inputTokens:0, outputTokens:0, ...}) and never sends
// a usage_update notification, so the session's context panel stays empty and
// chat_metadata.token columns are all 0 (issue #790). With the variable set,
// the same turn reports real counters (verified on qodercli 1.1.101: a single
// "hi" returned inputTokens 21951 / outputTokens 3 / cachedReadTokens 21945).
const exposeTokenUsageEnv = "QODER_EXPOSE_TOKEN_USAGE=1" //nolint:gosec // an environment variable name, not a credential

// spawnHooks returns Qoder's spawn-time environment customization.
func spawnHooks() *ai.ACPSpawnHooks {
	return &ai.ACPSpawnHooks{Env: spawnEnv}
}

func spawnEnv(ai.ACPSpawnContext) []string {
	return []string{exposeTokenUsageEnv}
}
