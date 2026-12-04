package qodercn

import (
	"testing"

	"clawbench/internal/ai"
	"clawbench/internal/ai/backends"
)

// Issue #790: the CN build reads its own prefixed variable. Injecting the
// international name would be a no-op, so the exact key matters.
func TestSpawnEnvExposesCNTokenUsage(t *testing.T) {
	env := spawnEnv(ai.ACPSpawnContext{})
	if len(env) != 1 || env[0] != "QODERCN_EXPOSE_TOKEN_USAGE=1" {
		t.Fatalf("spawnEnv = %v, want [QODERCN_EXPOSE_TOKEN_USAGE=1]", env)
	}
}

func TestRegisteredPluginDeclaresTokenUsageSpawnHook(t *testing.T) {
	p := backends.Lookup("qodercn")
	if p == nil {
		t.Fatal("qodercn backend is not registered")
	}
	hooks := backends.LookupACPSpawnHooks("qodercn")
	if hooks == nil || hooks.Env == nil {
		t.Fatal("qodercn must declare an ACP spawn Env hook")
	}
	got := hooks.Env(ai.ACPSpawnContext{})
	found := false
	for _, kv := range got {
		if kv == "QODERCN_EXPOSE_TOKEN_USAGE=1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("spawn hook env = %v, missing QODERCN_EXPOSE_TOKEN_USAGE=1", got)
	}
	for _, kv := range got {
		if kv == "QODER_EXPOSE_TOKEN_USAGE=1" {
			t.Fatal("CN build must not receive the international variable name")
		}
	}
}
