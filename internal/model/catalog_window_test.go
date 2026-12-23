package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// withCatalogSnapshot installs a catalog for the duration of one test and
// restores the previous one.
func withCatalogSnapshot(t *testing.T, providers []CatalogProvider) {
	t.Helper()
	prev := CatalogSnapshot()
	t.Cleanup(func() { ReplaceCatalog(prev) })
	cat := &Catalog{}
	if providers != nil {
		cat.Providers = make(map[string]CatalogProvider, len(providers))
		for _, p := range providers {
			cat.Providers[p.ID] = p
		}
	}
	ReplaceCatalog(cat)
}

// TestModelContextWindow pins the rule that makes this value safe to use as a
// budget: the SMALLEST published window wins when providers disagree, because a
// caller assuming more than the endpoint really has gets a hard API error
// mid-conversation. Unknown is 0, never a guess.
func TestModelContextWindow(t *testing.T) {
	withCatalogSnapshot(t, []CatalogProvider{
		{ID: "p1", Models: []CatalogModel{
			{ID: "wide", Context: 200000},
			{ID: "narrow", Context: 128000},
			{ID: "nocontext", Context: 0},
		}},
		{ID: "p2", Models: []CatalogModel{
			{ID: "narrow", Context: 32000}, // disagrees: the smaller one must win
			{ID: "p1/narrow", Context: 1},  // a prefixed id is a different entry
		}},
	})

	require.Equal(t, 200000, ModelContextWindow("wide"))
	require.Equal(t, 32000, ModelContextWindow("narrow"),
		"the smallest published window is the safe budget")
	require.Zero(t, ModelContextWindow("nocontext"), "a missing window is unknown, not tiny")
	require.Zero(t, ModelContextWindow("never-heard-of"))
	require.Zero(t, ModelContextWindow(""), "an empty id cannot match anything")

	// A "<provider>/<model>" form resolves to the bare id when the prefix names
	// a catalog provider — several backends address models that way.
	require.Equal(t, 32000, ModelContextWindow("p1/narrow"),
		"the provider prefix must be stripped when it names a provider")

	// No catalog at all is the "unknown" case too, not a panic.
	ReplaceCatalog(nil)
	require.Zero(t, ModelContextWindow("wide"))
}

// TestOutputTokenBudget pins that a published limit is requested AS-IS: no
// ceiling of our own. A 16k cap used to cut an ordinary reply that asked for
// several large tool calls at once, and every call in it was then refused as
// truncated.
func TestOutputTokenBudget(t *testing.T) {
	withCatalogSnapshot(t, []CatalogProvider{
		{ID: "p1", Models: []CatalogModel{
			{ID: "small", Output: 4096},
			{ID: "huge", Output: DefaultOutputTokenBudget * 4},
			{ID: "unset", Output: 0},
		}},
	})

	require.Equal(t, 4096, OutputTokenBudget("small"))
	require.Equal(t, DefaultOutputTokenBudget*4, OutputTokenBudget("huge"),
		"a published limit must not be clamped")
	require.Equal(t, DefaultOutputTokenBudget, OutputTokenBudget("unset"),
		"an unset limit falls back, which is only an upper bound")
	require.Equal(t, DefaultOutputTokenBudget, OutputTokenBudget("never-heard-of"))
}

// TestAgentEffectiveModeID: the built-in agent has no agent to ask for its mode,
// so an unset preference must fall back to the mode its tool grant expresses —
// otherwise every new built-in session starts with nothing selected. An ACP agent
// must stay empty (the agent reports its own default at session/new).
func TestAgentEffectiveModeID(t *testing.T) {
	acp := &Agent{PreferredMode: ""}
	require.Empty(t, acp.EffectiveModeID())

	// Zero-value policy = every capability off; Normalized() then expresses the
	// read-only default rather than an empty string.
	builtin := &Agent{BuiltinBackend: true}
	require.Equal(t, builtin.ToolPolicy.Normalized().DefaultMode(), builtin.EffectiveModeID())
	require.NotEmpty(t, builtin.EffectiveModeID())

	// An explicit preference always wins.
	builtin.PreferredMode = "plan"
	require.Equal(t, "plan", builtin.EffectiveModeID())
	acp.PreferredMode = "yolo"
	require.Equal(t, "yolo", acp.EffectiveModeID())
}

// TestModelTokenWindow_ResolvesPickerIds pins why compaction ran at all on a
// model picked through the picker: such an id carries a "p<id>:" scope that the
// catalog does not know, so a raw lookup answers "unknown" — and an unknown
// window turns compaction OFF.
func TestModelTokenWindow_ResolvesPickerIds(t *testing.T) {
	withCatalogSnapshot(t, []CatalogProvider{
		{ID: "cat-provider", Models: []CatalogModel{{ID: "scoped-model", Context: 1000000}}},
	})

	scoped := ProviderScopedModelID(6, "scoped-model")
	require.Equal(t, "p6:scoped-model", scoped)
	require.Zero(t, ModelContextWindow(scoped),
		"the raw lookup is what used to be called, and it cannot see the scope")
	require.Equal(t, 1000000, ModelTokenWindow(scoped),
		"the scoped id must resolve to the model's own window")

	require.Equal(t, 1000000, ModelTokenWindow("scoped-model"))
	require.Equal(t, 1000000, ModelTokenWindow("cat-provider/scoped-model"))
	require.Zero(t, ModelTokenWindow("p6:never-heard-of"))
	require.Zero(t, ModelTokenWindow(""))
}

// TestCatalogOutputLimitForProvider pins the query that read ONE provider row's
// published output limit.
//
// The model id alone is not enough: dozens of providers publish the same id with
// limits that disagree (64000 … 1048576 in today's snapshot), so the endpoint
// being called is the only entry whose number it is known to accept. The preset
// id names that entry exactly; a hand-written row has none, so its host is
// matched (the path is written by hand), and when several providers share a host
// the smallest limit wins.
func TestCatalogOutputLimitForProvider(t *testing.T) {
	withCatalogSnapshot(t, []CatalogProvider{
		{
			ID: "opencode-go", BaseURL: "https://opencode.ai/inference/go/openai/v1",
			Models: []CatalogModel{{ID: "deepseek", Output: 384000, Context: 1000000}},
		},
		{
			ID: "opencode", BaseURL: "https://opencode.ai/inference/openai/v1",
			Models: []CatalogModel{{ID: "deepseek", Output: 300000, Context: 1000000}},
		},
		{
			ID: "digitalocean", BaseURL: "https://inference.do-ai.run/v1",
			Models: []CatalogModel{{ID: "deepseek", Output: 1048576, Context: 1048576}},
		},
	})

	// A hand-written row with no preset id: the host decides, and both
	// opencode entries live on it, so the smaller limit is the safe answer.
	require.Equal(t, 300000,
		CatalogOutputLimitForProvider("", "https://opencode.ai/zen/go", "deepseek"))

	// A preset names its catalog entry exactly, even when others disagree.
	require.Equal(t, 1048576,
		CatalogOutputLimitForProvider("digitalocean", "https://inference.do-ai.run/v1", "deepseek"))
	require.Equal(t, 384000,
		CatalogOutputLimitForProvider("opencode-go", "https://opencode.ai/inference/go/openai/v1", "deepseek"))

	// A host the catalog does not know and no preset: no provider-specific
	// answer, and the caller falls back to the model-level minimum.
	require.Zero(t, CatalogOutputLimitForProvider("", "http://127.0.0.1:18321/v1", "deepseek"))
	require.Zero(t, CatalogOutputLimitForProvider("", "http://[::1", "deepseek"),
		"a malformed base URL names no host, so no provider")
	require.Zero(t, CatalogOutputLimitForProvider("", "", "deepseek"))
	require.Zero(t, CatalogOutputLimitForProvider("opencode-go", "", "never-heard-of"))
}

// TestOutputTokenBudgetForProvider pins the fix for a turn that failed on every
// attempt: the request carried max_tokens=1048576 because the lookup took the
// LARGEST number published for the model id anywhere in the snapshot
// (digitalocean 1048576), while opencode.ai — the endpoint really called —
// serves 384000 and answered "[400001] request parameters are malformed".
func TestOutputTokenBudgetForProvider(t *testing.T) {
	withCatalogSnapshot(t, []CatalogProvider{
		{
			ID: "opencode-go", BaseURL: "https://opencode.ai/inference/go/openai/v1",
			Models: []CatalogModel{{ID: "deepseek", Output: 384000, Context: 1000000}},
		},
		{
			ID: "digitalocean", BaseURL: "https://inference.do-ai.run/v1",
			Models: []CatalogModel{{ID: "deepseek", Output: 1048576, Context: 1048576}},
		},
	})

	opencode := &Provider{BaseURL: "https://opencode.ai/zen/go"}
	require.Equal(t, 384000, OutputTokenBudgetForProvider(opencode, "deepseek"),
		"the endpoint's own limit, not the largest published for the model id")

	require.Equal(t, 384000, OutputTokenBudgetForProvider(nil, "deepseek"),
		"no provider row falls back to the model-level minimum")

	require.Equal(t, DefaultOutputTokenBudget,
		OutputTokenBudgetForProvider(&Provider{BaseURL: "http://127.0.0.1:18321/v1"}, "never-heard-of"),
		"an unknown model keeps the conservative fallback")

	// A published limit larger than the model's window is clamped: the window
	// covers input + output, so a request cannot ask for more output than the
	// whole conversation may hold.
	withCatalogSnapshot(t, []CatalogProvider{
		{
			ID: "tiny", BaseURL: "https://tiny.example/v1",
			Models: []CatalogModel{{ID: "m", Output: 999999, Context: 32000}},
		},
	})
	require.Equal(t, 32000,
		OutputTokenBudgetForProvider(&Provider{PresetID: "tiny", BaseURL: "https://tiny.example/v1"}, "m"))
}
