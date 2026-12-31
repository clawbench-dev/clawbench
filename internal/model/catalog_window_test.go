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

// TestCatalogConsensusContextWindow pins the last-resort fallback: for an
// endpoint the catalog cannot name, the value MOST catalog providers publish
// for the same model id is the default. The mode (not the minimum) is the
// guess, and a tie goes to the smaller window.
func TestCatalogConsensusContextWindow(t *testing.T) {
	withCatalogSnapshot(t, []CatalogProvider{
		{ID: "a", Models: []CatalogModel{{ID: "m", Context: 200000}}},
		{ID: "b", Models: []CatalogModel{{ID: "m", Context: 200000}}},
		{ID: "c", Models: []CatalogModel{{ID: "m", Context: 128000}}},
		{ID: "d", Models: []CatalogModel{{ID: "tie", Context: 200000}}},
		{ID: "e", Models: []CatalogModel{{ID: "tie", Context: 128000}}},
		{ID: "f", Models: []CatalogModel{{ID: "none"}}},
	})
	require.Equal(t, 200000, CatalogConsensusContextWindow("m"),
		"the window most providers publish wins, not the smallest")
	require.Equal(t, 128000, CatalogConsensusContextWindow("tie"),
		"a tie goes to the smaller window")
	require.Zero(t, CatalogConsensusContextWindow("none"),
		"no published window is unknown, not tiny")
	require.Zero(t, CatalogConsensusContextWindow("never-heard-of"))
	require.Zero(t, CatalogConsensusContextWindow(""))

	require.Equal(t, map[string]int{"m": 200000},
		CatalogWindowsForProvider(nil, []string{"m", "m", "none", "never-heard-of"}),
		"duplicates and unknown ids are handled")

	// A provider row the catalog names takes ITS entry over the consensus —
	// the same value a turn would use, not a different number on screen.
	withCatalogSnapshot(t, []CatalogProvider{
		{ID: "wide", Models: []CatalogModel{{ID: "m", Context: 1000000}}},
		{ID: "narrow", Models: []CatalogModel{{ID: "m", Context: 128000}}},
		{ID: "narrow2", Models: []CatalogModel{{ID: "m", Context: 128000}}},
	})
	require.Equal(t, map[string]int{"m": 1000000},
		CatalogWindowsForProvider(&Provider{PresetID: "wide"}, []string{"m"}),
		"the provider's own catalog entry outranks the consensus")
	require.Equal(t, map[string]int{"m": 128000},
		CatalogWindowsForProvider(&Provider{BaseURL: "http://127.0.0.1:8321/v1"}, []string{"m"}),
		"an unnamed endpoint gets the consensus")

	ReplaceCatalog(nil)
	require.Zero(t, CatalogConsensusContextWindow("m"))
}

// TestCatalogContextWindowForProvider pins the fix for a 1M-window session that
// compacted against 750000 and compacted over and over.
//
// ModelContextWindow takes the SMALLEST window published for the id across every
// provider (750000 for deepseek-v4.1-flash today, from one third-party entry)
// even when the endpoint being called publishes 1000000. The gate at 75% of
// 750000 fired on a healthy 576k conversation, and compaction could not fold
// anything — so every tool round paid for another summary call.
func TestCatalogContextWindowForProvider(t *testing.T) {
	withCatalogSnapshot(t, []CatalogProvider{
		{
			ID: "opencode", BaseURL: "https://opencode.ai/zen/go",
			Models: []CatalogModel{{ID: "deepseek-v4.1-flash", Context: 1000000}},
		},
		{
			ID: "regolo-ai", BaseURL: "https://api.regolo.ai/v1",
			Models: []CatalogModel{{ID: "deepseek-v4.1-flash", Context: 750000}},
		},
		{
			ID: "opencode-go", BaseURL: "https://opencode.ai/inference/go/v1",
			Models: []CatalogModel{{ID: "deepseek-v4.1-flash", Context: 300000}},
		},
	})
	// The cross-provider lookup stays the conservative minimum.
	require.Equal(t, 300000, ModelContextWindow("deepseek-v4.1-flash"))

	// The serving endpoint decides: opencode publishes 1000000 for the id.
	require.Equal(t, 1000000, CatalogContextWindowForProvider("opencode", "https://opencode.ai/zen/go", "deepseek-v4.1-flash"))

	// A hand-written row has no preset id: the host decides, and both opencode
	// entries live on opencode.ai, so the smallest window there wins.
	require.Equal(t, 300000, CatalogContextWindowForProvider("", "https://opencode.ai/zen/go", "deepseek-v4.1-flash"))

	// An endpoint the catalog cannot name answers 0 (unknown), never a guess.
	require.Zero(t, CatalogContextWindowForProvider("", "http://127.0.0.1:18321/v1", "deepseek-v4.1-flash"))
	require.Zero(t, CatalogContextWindowForProvider("", "", "deepseek-v4.1-flash"))
	require.Zero(t, CatalogContextWindowForProvider("opencode", "https://opencode.ai/zen/go", "never-heard-of"))
}

// TestModelTokenWindowForProvider_ScopedPickWins pins that a picker id ("p<id>:")
// names its own provider row: the user's explicit pick beats the row passed in.
func TestModelTokenWindowForProvider_ScopedPickWins(t *testing.T) {
	withCatalogSnapshot(t, []CatalogProvider{
		{ID: "wide", Models: []CatalogModel{{ID: "m", Context: 1000000}}},
		{ID: "narrow", Models: []CatalogModel{{ID: "m", Context: 128000}}},
	})
	require.Equal(t, 1000000, ModelTokenWindowForProvider("m", &Provider{PresetID: "wide"}),
		"the provider row's catalog entry decides")

	// A scoped id names its own provider row, which wins over the row passed in.
	ReplaceProviders([]*Provider{
		{ID: 1, Name: "wide-row", PresetID: "wide"},
		{ID: 2, Name: "narrow-row", PresetID: "narrow"},
	})
	t.Cleanup(func() { ReplaceProviders(nil) })
	require.Equal(t, 1000000, ModelTokenWindowForProvider(ProviderScopedModelID(1, "m"), &Provider{PresetID: "narrow"}),
		"the picker scope names the provider the user picked")
	require.Equal(t, 128000, ModelTokenWindowForProvider(ProviderScopedModelID(2, "m"), &Provider{PresetID: "wide"}))

	require.Zero(t, ModelTokenWindowForProvider("m", nil),
		"no provider row means unknown: no cross-provider guess")
}

// TestModelTokenWindowForProvider_ConfiguredWins pins the precedence chain:
// what the USER configured for a model > what the endpoint itself reported >
// the catalog entry for THIS provider > the catalog consensus across providers
// (a default) > unknown (0, no compaction).
func TestModelTokenWindowForProvider_ConfiguredWins(t *testing.T) {
	withCatalogSnapshot(t, []CatalogProvider{
		{ID: "p1", Models: []CatalogModel{{ID: "m", Context: 128000}}},
	})
	p := &Provider{
		ID: 1, PresetID: "p1", ModelWindows: map[string]int{"m": 400000},
		ContextWindows: map[string]int{"m": 250000},
	}

	require.Equal(t, 250000, p.ConfiguredContextWindow("m"))
	require.Equal(t, 400000, p.ReportedContextWindow("m"))
	require.Equal(t, 250000, ModelTokenWindowForProvider("m", p),
		"the user's configured window wins over everything else")

	// Without a configured value the endpoint's own report decides.
	reported := &Provider{ID: 2, PresetID: "p1", ModelWindows: map[string]int{"m": 400000}}
	require.Equal(t, 400000, ModelTokenWindowForProvider("m", reported),
		"the endpoint's own report outranks the catalog")
	require.Equal(t, 400000, reported.ReportedContextWindow("some-alias/m"),
		"the reported map is keyed by the endpoint's own id, which some backends prefix")
	require.Zero(t, reported.ReportedContextWindow("other"))
	require.Zero(t, (*Provider)(nil).ReportedContextWindow("m"))

	// Only the catalog entry for this provider is left.
	require.Equal(t, 128000, ModelTokenWindowForProvider("m", &Provider{ID: 3, PresetID: "p1"}),
		"no configured or reported value falls back to this provider's catalog entry")

	// A row the snapshot cannot name falls back to the catalog consensus — a
	// DEFAULT, not another provider's minimum — and only an id no provider
	// publishes stays UNKNOWN.
	require.Equal(t, 128000, ModelTokenWindowForProvider("m", &Provider{ID: 4, BaseURL: "http://127.0.0.1:8321/v1"}),
		"an unnamed endpoint takes the catalog consensus as its default window")
	require.Zero(t, ModelTokenWindowForProvider("unknown-windowless", &Provider{ID: 5}))
}

// TestProviderNormalized_DropsNonPositiveWindows pins that a reported window of
// 0 (or a negative number) is stored as "not reported", never as a zero-token
// window that would compact every message.
func TestProviderNormalized_DropsNonPositiveWindows(t *testing.T) {
	p := Provider{Name: "x", Protocol: ProviderProtocolOpenAI, ModelWindows: map[string]int{
		"good": 200000, "zero": 0, "negative": -1, " ": 1000,
	}}.Normalized()
	require.Equal(t, map[string]int{"good": 200000}, p.ModelWindows)
	require.Nil(t, Provider{Name: "y"}.Normalized().ModelWindows,
		"an empty map normalizes to nil so DB JSON stays '{}'")
}

// TestProviderNormalized_StripsGeminiModelsPrefixAndBoundsWindow pins two
// normalizations that keep a reported window usable:
//
//   - Gemini lists models as "models/<name>" but callers pass the bare name
//     (Gemini's request path strips it), so both forms must map to one key.
//   - A window above MaxReportedContextWindow is junk (a typo'd 1e8 would
//     switch compaction off), so it is dropped rather than trusted.
func TestProviderNormalized_StripsGeminiModelsPrefixAndBoundsWindow(t *testing.T) {
	p := Provider{Name: "x", Protocol: ProviderProtocolOpenAI, ModelWindows: map[string]int{
		"models/gemini-x": 1048576,
		"huge":            MaxReportedContextWindow + 1,
		"fine":            200000,
	}}.Normalized()
	require.Equal(t, map[string]int{
		"gemini-x": 1048576,
		"fine":     200000,
	}, p.ModelWindows)

	require.Equal(t, 1048576, p.ReportedContextWindow("gemini-x"))
	require.Equal(t, 1048576, p.ReportedContextWindow("models/gemini-x"))
	require.Equal(t, 1048576, p.ReportedContextWindow("cat/gemini-x"))
	require.Zero(t, p.ReportedContextWindow("huge"))
}

// TestModelTokenWindowForAgent_ResolvesThroughTheAgentsBinding pins the entry
// point the chat/task callers use: the model id may be scoped ("p2:<model>") and
// the provider row comes from the agent's binding.
func TestModelTokenWindowForAgent_ResolvesThroughTheAgentBinding(t *testing.T) {
	withCatalogSnapshot(t, []CatalogProvider{
		{ID: "wide", Models: []CatalogModel{{ID: "m", Context: 1000000}}},
		{ID: "narrow", Models: []CatalogModel{{ID: "m", Context: 128000}}},
	})
	ReplaceProviders([]*Provider{
		{ID: 1, Name: "wide-row", PresetID: "wide", ModelWindows: map[string]int{"m": 900000}},
		{ID: 2, Name: "narrow-row", PresetID: "narrow"},
	})
	t.Cleanup(func() { ReplaceProviders(nil) })

	bound := int64(2)
	agent := &Agent{ID: "a", ProviderID: &bound}
	require.Equal(t, 128000, ModelTokenWindowForAgent(agent, "m"),
		"the bound provider's catalog entry decides")
	require.Equal(t, 900000, ModelTokenWindowForAgent(agent, ProviderScopedModelID(1, "m")),
		"a picker-scoped id names its own provider, whose reported window wins")
	require.Equal(t, 900000, ModelTokenWindowForAgent(nil, ProviderScopedModelID(1, "m")),
		"no agent still resolves the scope")
	require.Zero(t, ModelTokenWindowForAgent(nil, "never-heard-of"))
}

// TestModelTokenWindowForProvider_FallsBackToCatalogConsensus pins the
// last-resort rule: a self-hosted endpoint the catalog cannot name falls back to
// the window MOST providers publish for the same model id (a default the user
// can still override), and only a model no provider publishes stays UNKNOWN
// (0, no compaction).
//
// The cross-provider MINIMUM is what this must not do: a single third-party
// 750000 entry for the same model id used to shrink a 1M endpoint's budget on
// p1 and compact a healthy session over and over.
func TestModelTokenWindowForProvider_FallsBackToCatalogConsensus(t *testing.T) {
	withCatalogSnapshot(t, []CatalogProvider{
		{
			ID: "opencode", BaseURL: "https://opencode.ai/zen/go",
			Models: []CatalogModel{{ID: "deepseek-v4.1-flash", Context: 1000000}},
		},
		{
			ID: "regolo-ai", BaseURL: "https://api.regolo.ai/v1",
			Models: []CatalogModel{{ID: "deepseek-v4.1-flash", Context: 750000}},
		},
		{
			ID: "third", BaseURL: "https://third.example/v1",
			Models: []CatalogModel{{ID: "deepseek-v4.1-flash", Context: 1000000}},
		},
	})
	custom := &Provider{ID: 1, Name: "本地模型网关", BaseURL: "http://127.0.0.1:8321/v1"}

	require.Equal(t, 1000000, ModelTokenWindowForProvider("deepseek-v4.1-flash", custom),
		"a custom endpoint takes the catalog consensus, not the smallest number")
	require.Equal(t, 1000000, ModelTokenWindowForProvider("p1:deepseek-v4.1-flash", custom))

	// A model no provider publishes is still UNKNOWN.
	require.Zero(t, ModelTokenWindowForProvider("never-heard-of", custom))

	// A window the user fills in outranks the consensus.
	custom.ContextWindows = map[string]int{"deepseek-v4.1-flash": 256000}
	require.Equal(t, 256000, ModelTokenWindowForProvider("deepseek-v4.1-flash", custom))

	// An endpoint whose host IS in the catalog keeps using that entry.
	opencode := &Provider{ID: 2, Name: "opencode", BaseURL: "https://opencode.ai/zen/go"}
	require.Equal(t, 1000000, ModelTokenWindowForProvider("deepseek-v4.1-flash", opencode))
}

// TestConfiguredWindowAcceptsTheIdFormsARequestUses pins that a value the user
// typed for one spelling of the model id is found for the others too.
func TestConfiguredWindowAcceptsTheIdFormsARequestUses(t *testing.T) {
	p := &Provider{ContextWindows: map[string]int{"models/gemini-x": 1048576}}
	require.Equal(t, 1048576, p.ConfiguredContextWindow("models/gemini-x"))
	require.Equal(t, 1048576, p.ConfiguredContextWindow("gemini-x"))
	require.Equal(t, 1048576, p.ConfiguredContextWindow("cat/gemini-x"))
	require.Zero(t, p.ConfiguredContextWindow("other"))
	require.Zero(t, (*Provider)(nil).ConfiguredContextWindow("gemini-x"))
}
