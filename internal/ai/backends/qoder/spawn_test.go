package qoder

import (
	"testing"

	"clawbench/internal/ai"
	"clawbench/internal/ai/backends"
)

// Issue #790: without QODER_EXPOSE_TOKEN_USAGE the CLI reports a zeroed
// PromptResponse.usage and no usage_update, so the context panel stays empty.
func TestSpawnEnvExposesTokenUsage(t *testing.T) {
	env := spawnEnv(ai.ACPSpawnContext{})
	if len(env) != 1 || env[0] != "QODER_EXPOSE_TOKEN_USAGE=1" {
		t.Fatalf("spawnEnv = %v, want [QODER_EXPOSE_TOKEN_USAGE=1]", env)
	}
}

// The hook must actually be wired onto the registered plugin — spawnEnv being
// correct is useless if the lifecycle never calls it.
func TestRegisteredPluginDeclaresTokenUsageSpawnHook(t *testing.T) {
	p := backends.Lookup("qoder")
	if p == nil {
		t.Fatal("qoder backend is not registered")
	}
	hooks := backends.LookupACPSpawnHooks("qoder")
	if hooks == nil || hooks.Env == nil {
		t.Fatal("qoder must declare an ACP spawn Env hook")
	}
	got := hooks.Env(ai.ACPSpawnContext{})
	found := false
	for _, kv := range got {
		if kv == "QODER_EXPOSE_TOKEN_USAGE=1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("spawn hook env = %v, missing QODER_EXPOSE_TOKEN_USAGE=1", got)
	}
}
