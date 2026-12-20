package codex

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ---------------------------------------------------------------------------
// Catalog rendering
// ---------------------------------------------------------------------------

// A bound provider's models are the ones codex lists. Entries codex itself
// knows are kept (hidden) so internal slugs — its review model and friends —
// still resolve; the provider's own order is what the list shows.
func TestCatalogForProviderModels_ListsOnlyProviderModels(t *testing.T) {
	bundled := modelCatalog{Models: []catalogEntry{
		testCatalogEntry("gpt-6.1-sol", catalogVisibilityListed, 1),
		testCatalogEntry("gpt-6-astra", catalogVisibilityListed, 2),
	}}

	got, err := catalogForProviderModels(bundled, []string{"gpt-6.1-sol", "gpt-6.3-astra"})
	require.NoError(t, err)

	bySlug := map[string]catalogEntry{}
	for _, e := range got.Models {
		bySlug[e.string("slug")] = e
	}
	require.Len(t, bySlug, 3, "two bundled entries plus the model codex never heard of")

	assert.Equal(t, catalogVisibilityListed, bySlug["gpt-6.1-sol"].string("visibility"))
	assert.Equal(t, catalogVisibilityHidden, bySlug["gpt-6-astra"].string("visibility"),
		"an entry the provider does not curate must not be offered")

	unknown, ok := bySlug["gpt-6.3-astra"]
	require.True(t, ok, "a provider model codex does not know must still be listed")
	assert.Equal(t, catalogVisibilityListed, unknown.string("visibility"))
	assert.Equal(t, "gpt-6.3-astra", unknown.string("display_name"))
	assert.Equal(t, "You are Codex.", unknown.string("base_instructions"),
		"base instructions are copied from the template: codex rejects a catalog without them")
	assert.Equal(t, "null", string(unknown["description"]))
	assert.Equal(t, "null", string(unknown["default_reasoning_level"]))
	assert.Equal(t, "[]", string(unknown["supported_reasoning_levels"]),
		"nothing here knows whether the endpoint's model supports reasoning levels")
	assert.Greater(t, unknown.int("priority"), bySlug["gpt-6-astra"].int("priority"),
		"a model codex does not know sorts after the ones it does")
}

// Without a listed template entry there is nothing to copy base instructions
// from, and a catalog of hand-made entries is one codex silently discards — so
// the caller is told instead.
func TestCatalogForProviderModels_NoTemplateIsAnError(t *testing.T) {
	bundled := modelCatalog{Models: []catalogEntry{
		{ // no base_instructions
			"slug":       json.RawMessage(`"gpt-6.1-sol"`),
			"visibility": json.RawMessage(`"list"`),
		},
	}}
	_, err := catalogForProviderModels(bundled, []string{"gpt-6.3-astra"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "base instructions")
}

// A provider that curates no models only supplies an endpoint; codex keeps its
// own list, and nothing is written — an empty provider list would otherwise
// hide every model codex knows.
func TestWriteCatalogForProvider_NoCuratedModelsWritesNothing(t *testing.T) {
	setupCodexConfig(t)

	path, ok := writeCatalogForProvider(testProvider())
	assert.False(t, ok)
	assert.Empty(t, path)
	_, err := os.Stat(modelCatalogPath())
	assert.True(t, os.IsNotExist(err), "no catalog may be written for a provider with no model list")
}

func TestWriteCatalogForProvider_WritesTheCatalogFile(t *testing.T) {
	setupCodexConfig(t)

	path, ok := writeCatalogForProvider(testProviderWithModels("gpt-6.1-sol", "gpt-6.3-astra"))
	require.True(t, ok)
	assert.Equal(t, modelCatalogPath(), path)

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var written modelCatalog
	require.NoError(t, json.Unmarshal(data, &written))
	listed := []string{}
	for _, e := range written.Models {
		if e.string("visibility") == catalogVisibilityListed {
			listed = append(listed, e.string("slug"))
		}
	}
	assert.Equal(t, []string{"gpt-6.1-sol", "gpt-6.3-astra"}, listed)
}

// codex's own catalog being unreadable is not a reason to fail the binding:
// the caller pins the model and leaves model_catalog_json alone.
func TestWriteCatalogForProvider_UnreadableCatalogIsSkipped(t *testing.T) {
	setupCodexConfig(t)
	orig := readBundledCatalog
	readBundledCatalog = func() (modelCatalog, error) {
		return modelCatalog{}, fmt.Errorf("codex CLI not found on PATH")
	}
	t.Cleanup(func() { readBundledCatalog = orig })

	_, ok := writeCatalogForProvider(testProviderWithModels("gpt-6.1-sol"))
	assert.False(t, ok)
	_, err := os.Stat(modelCatalogPath())
	assert.True(t, os.IsNotExist(err))
}

func TestProviderDefaultModel(t *testing.T) {
	p := testProviderWithModels("gpt-6.1-sol", "gpt-6.3-astra")
	assert.Equal(t, "gpt-6.1-sol", providerDefaultModel(p))

	p.DefaultModel = "gpt-6.3-astra"
	assert.Equal(t, "gpt-6.3-astra", providerDefaultModel(p))

	p.DefaultModel = "gone"
	assert.Equal(t, "gpt-6.1-sol", providerDefaultModel(p), "a default outside the list falls back to the first model")

	assert.Empty(t, providerDefaultModel(testProvider()))
}

// ---------------------------------------------------------------------------
// Pinning model + catalog in config.toml
// ---------------------------------------------------------------------------

// The failing case: the user's file pinned `model = "deepseek-v4-flash"` and a
// catalog holding only that gateway's models, while the picker offered the
// bound provider's models. codex then announced the deepseek list, ClawBench
// skipped the switch, and every turn left with a model the endpoint does not
// serve. Binding must pin both keys as well.
func TestApplyProvider_PinsProviderModelAndCatalog(t *testing.T) {
	cfg := setupCodexConfig(t)
	writeConfig(t, cfg,
		"model = \"deepseek-v4-flash\"\n"+
			"model_provider = \"deepseek\"\n"+
			"model_catalog_json = \"~/.codex/models.json\"\n")

	require.NoError(t, ApplyProvider(testProviderWithModels("gpt-6.1-sol", "gpt-6.3-astra")))

	got := readConfig(t, cfg)
	assert.Contains(t, got, `model = "gpt-6.1-sol"`, "codex must start on a model the provider serves")
	assert.Contains(t, got, `model_catalog_json = "`+modelCatalogPath()+`"`)
	assert.NotContains(t, got, "deepseek-v4-flash")
	_, err := os.Stat(modelCatalogPath())
	assert.NoError(t, err, "the catalog the key points at must exist")

	state, err := loadState()
	require.NoError(t, err)
	fs := state[cfg]
	assert.Equal(t, `"deepseek-v4-flash"`, fs.OriginalModel)
	assert.True(t, fs.HadModel)
	assert.Equal(t, `"gpt-6.1-sol"`, fs.AppliedModel)
	assert.Equal(t, `"~/.codex/models.json"`, fs.OriginalModelCatalog)
	assert.True(t, fs.HadModelCatalog)
}

func TestRestoreProvider_PutsModelAndCatalogBack(t *testing.T) {
	cfg := setupCodexConfig(t)
	writeConfig(t, cfg,
		"model = \"deepseek-v4-flash\"\n"+
			"model_provider = \"deepseek\"\n"+
			"model_catalog_json = \"~/.codex/models.json\"\n")

	require.NoError(t, ApplyProvider(testProviderWithModels("gpt-6.1-sol")))
	require.NoError(t, RestoreProvider())

	got := readConfig(t, cfg)
	assert.NotContains(t, got, blockStart)
	assert.Contains(t, got, `model = "deepseek-v4-flash"`)
	assert.Contains(t, got, `model_catalog_json = "~/.codex/models.json"`)
	_, err := os.Stat(modelCatalogPath())
	assert.True(t, os.IsNotExist(err), "the generated catalog goes with the binding")

	state, err := loadState()
	require.NoError(t, err)
	assert.NotContains(t, state, cfg)
}

// Keys the user never had are dropped rather than left behind.
func TestRestoreProvider_RemovesModelKeysTheUserNeverHad(t *testing.T) {
	cfg := setupCodexConfig(t)
	writeConfig(t, cfg, "model_provider = \"deepseek\"\n")

	require.NoError(t, ApplyProvider(testProviderWithModels("gpt-6.1-sol")))
	require.NoError(t, RestoreProvider())

	got := readConfig(t, cfg)
	assert.NotContains(t, got, "model_catalog_json")
	assert.NotContains(t, got, `model = `)
	assert.Contains(t, got, `model_provider = "deepseek"`)
}

// Another tool may have chosen a model since our apply; that choice is newer
// than our record, so restore leaves it alone (same rule as model_provider).
func TestRestoreProvider_LeavesForeignModelAlone(t *testing.T) {
	cfg := setupCodexConfig(t)
	writeConfig(t, cfg, "model_provider = \"deepseek\"\n")

	require.NoError(t, ApplyProvider(testProviderWithModels("gpt-6.1-sol")))
	edited := strings.Replace(readConfig(t, cfg), `model = "gpt-6.1-sol"`, `model = "gpt-6-astra"`, 1)
	writeConfig(t, cfg, edited)

	require.NoError(t, RestoreProvider())

	got := readConfig(t, cfg)
	assert.Contains(t, got, `model = "gpt-6-astra"`)
}

// With codex's catalog unreadable the model pin still lands — it alone fixes
// the reported failure (codex runs the provider's default instead of the stale
// one) — and the user's own model_catalog_json is left untouched.
func TestApplyProvider_WithoutCatalogStillPinsModel(t *testing.T) {
	cfg := setupCodexConfig(t)
	orig := readBundledCatalog
	readBundledCatalog = func() (modelCatalog, error) {
		return modelCatalog{}, fmt.Errorf("codex CLI not found on PATH")
	}
	t.Cleanup(func() { readBundledCatalog = orig })
	writeConfig(t, cfg, "model = \"deepseek-v4-flash\"\nmodel_catalog_json = \"~/.codex/models.json\"\n")

	require.NoError(t, ApplyProvider(testProviderWithModels("gpt-6.1-sol")))

	got := readConfig(t, cfg)
	assert.Contains(t, got, `model = "gpt-6.1-sol"`)
	assert.Contains(t, got, `model_catalog_json = "~/.codex/models.json"`, "an unwritable catalog must not be repointed")
}

// A provider whose model list was emptied only supplies an endpoint again, so
// the pins we wrote must go: leaving `model` on an id nobody serves is the
// original failure all over again.
func TestApplyProvider_EmptyModelListUnpinsModelAndCatalog(t *testing.T) {
	cfg := setupCodexConfig(t)
	writeConfig(t, cfg, "model = \"deepseek-v4-flash\"\nmodel_catalog_json = \"~/.codex/models.json\"\n")

	require.NoError(t, ApplyProvider(testProviderWithModels("gpt-6.1-sol")))
	require.Contains(t, readConfig(t, cfg), `model = "gpt-6.1-sol"`)

	require.NoError(t, ApplyProvider(testProvider()))

	got := readConfig(t, cfg)
	assert.Contains(t, got, `model = "deepseek-v4-flash"`)
	assert.Contains(t, got, `model_catalog_json = "~/.codex/models.json"`)
	_, err := os.Stat(modelCatalogPath())
	assert.True(t, os.IsNotExist(err), "the catalog nothing points at is dropped")
}

// A second bind (provider edited: new default model) repoints `model` but keeps
// the original the user had the first time, instead of recording our own value
// as theirs.
func TestApplyProvider_SecondBindKeepsTheUsersOriginal(t *testing.T) {
	cfg := setupCodexConfig(t)
	writeConfig(t, cfg, "model = \"deepseek-v4-flash\"\n")

	require.NoError(t, ApplyProvider(testProviderWithModels("gpt-6.1-sol")))
	require.NoError(t, ApplyProvider(testProviderWithModels("gpt-6.3-astra")))

	assert.Contains(t, readConfig(t, cfg), `model = "gpt-6.3-astra"`)
	state, err := loadState()
	require.NoError(t, err)
	assert.Equal(t, `"deepseek-v4-flash"`, state[cfg].OriginalModel,
		"the original stays the user's model, not the one we wrote last time")

	require.NoError(t, RestoreProvider())
	assert.Contains(t, readConfig(t, cfg), `model = "deepseek-v4-flash"`)
}
