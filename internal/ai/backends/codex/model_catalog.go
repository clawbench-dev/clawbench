package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/platform"
)

// ---------------------------------------------------------------------------
// codex model catalog
// ---------------------------------------------------------------------------
//
// codex resolves every model id against a catalog: `model_catalog_json` in
// config.toml, else the catalog bundled in the binary. A slug that is not in
// it is still sent to the endpoint (with fallback metadata) but never appears
// in `model/list` — which is the list codex-acp hands out over ACP, and thus
// the list ClawBench treats as "what this agent can run".
//
// That is how a bound provider's models became unreachable: the user's file
// pinned a stale catalog of a previous gateway (`deepseek-v4-flash`,
// `deepseek-v4-pro`), codex announced exactly those, ClawBench skipped the
// switch to the model the user had picked (it was "not offered by the agent"),
// and codex ran its own default instead — `modelNotFound` on every turn.
//
// Binding a provider therefore also writes the catalog codex reads: the
// provider's curated models are listed, everything else is hidden. The entry
// of a model codex knows is copied verbatim (its prompt, efforts and window
// are codex's own); a model it has never heard of is copied from the default
// entry the way codex-acp does it.
//
// The catalog is derived from `codex debug models --bundled` — the same
// interface codex-acp uses — so it cannot drift from the installed CLI.

// modelCatalogFile is where ClawBench keeps the generated catalog. One file is
// enough: a config-file backend can only be bound to one provider at a time.
func modelCatalogPath() string {
	return filepath.Join(model.DataDir, "providers", "codex-models.json")
}

// Visibility values codex's catalog uses. "list" shows the model, "none" keeps
// the entry (codex still resolves sub-agent and review models) without offering
// it to the user.
const (
	catalogVisibilityListed = "list"
	catalogVisibilityHidden = "none"
)

// catalogReadTimeout bounds the bundled-catalog read. The command answered in
// ~70ms on a warm install; a cold start of the binary is what this budget is
// for.
const catalogReadTimeout = 20 * time.Second

// readBundledCatalog is a variable so tests supply a fixed catalog instead of
// spawning the real codex binary (which CI does not have).
var readBundledCatalog = bundledModelCatalog

// catalogEntry keeps every field of a catalog entry verbatim. Re-marshalling
// untouched fields is what makes the copied entries valid: codex rejects a
// catalog whose entries lost fields (base instructions in particular) and
// silently falls back to its bundled list.
type catalogEntry map[string]json.RawMessage

// modelCatalog is the document codex reads from `model_catalog_json`.
type modelCatalog struct {
	Models []catalogEntry `json:"models"`
}

func (e catalogEntry) string(key string) string {
	raw, ok := e[key]
	if !ok {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	return s
}

func (e catalogEntry) int(key string) int {
	raw, ok := e[key]
	if !ok {
		return 0
	}
	var n int
	if err := json.Unmarshal(raw, &n); err != nil {
		return 0
	}
	return n
}

func (e catalogEntry) setString(key, value string) {
	raw, _ := json.Marshal(value)
	e[key] = raw
}

func (e catalogEntry) setInt(key string, value int) {
	raw, _ := json.Marshal(value)
	e[key] = raw
}

func (e catalogEntry) setNull(key string) {
	e[key] = json.RawMessage("null")
}

func (e catalogEntry) setRaw(key string, raw json.RawMessage) {
	e[key] = raw
}

func (e catalogEntry) clone() catalogEntry {
	out := make(catalogEntry, len(e))
	for k, v := range e {
		out[k] = v
	}
	return out
}

// bundledModelCatalog asks the installed CLI for the catalog it ships with.
func bundledModelCatalog() (modelCatalog, error) {
	codexPath := platform.ResolveCLIPath("codex")
	if codexPath == "" {
		return modelCatalog{}, fmt.Errorf("codex CLI not found on PATH")
	}
	ctx, cancel := context.WithTimeout(context.Background(), catalogReadTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, codexPath, "debug", "models", "--bundled").Output()
	if err != nil {
		return modelCatalog{}, fmt.Errorf("codex debug models --bundled: %w", err)
	}
	var catalog modelCatalog
	if err := json.Unmarshal(out, &catalog); err != nil {
		return modelCatalog{}, fmt.Errorf("parse codex model catalog: %w", err)
	}
	if len(catalog.Models) == 0 {
		return modelCatalog{}, fmt.Errorf("codex printed no model catalog")
	}
	return catalog, nil
}

// catalogForProviderModels renders the catalog for a bound provider: its
// curated models are the ones codex lists, in the provider's order, and every
// other entry is hidden rather than removed (codex resolves internal slugs such
// as its review model against this same document).
func catalogForProviderModels(bundled modelCatalog, providerModels []string) (modelCatalog, error) {
	template, ok := catalogTemplate(bundled)
	if !ok {
		return modelCatalog{}, fmt.Errorf("codex catalog has no listed entry with base instructions to copy")
	}
	wanted := make(map[string]struct{}, len(providerModels))
	for _, id := range providerModels {
		wanted[id] = struct{}{}
	}
	out := make([]catalogEntry, 0, len(bundled.Models)+len(providerModels))
	listed := make(map[string]struct{}, len(providerModels))
	for _, entry := range bundled.Models {
		slug := entry.string("slug")
		if slug == "" {
			continue
		}
		entry = entry.clone()
		if _, ok := wanted[slug]; ok {
			entry.setString("visibility", catalogVisibilityListed)
			listed[slug] = struct{}{}
		} else {
			entry.setString("visibility", catalogVisibilityHidden)
		}
		out = append(out, entry)
	}
	// A model codex has never heard of. Copying the template keeps the base
	// instructions a model needs to be accepted at all; the reasoning levels
	// are cleared because nothing here knows whether the endpoint's model
	// supports them (this mirrors codex-acp, which reports none for a model
	// outside codex's own catalog).
	priority := 99
	for _, id := range providerModels {
		if _, ok := listed[id]; ok {
			continue
		}
		entry := template.clone()
		entry.setString("slug", id)
		entry.setString("display_name", id)
		entry.setNull("description")
		entry.setNull("default_reasoning_level")
		entry.setRaw("supported_reasoning_levels", json.RawMessage("[]"))
		entry.setNull("model_messages")
		entry.setNull("upgrade")
		entry.setNull("availability_nux")
		entry.setInt("priority", priority)
		entry.setString("visibility", catalogVisibilityListed)
		priority++
		out = append(out, entry)
	}
	return modelCatalog{Models: out}, nil
}

// catalogTemplate picks the entry a model codex does not know is copied from:
// the first listed entry that carries base instructions, lowest priority first
// — the same choice codex-acp makes.
func catalogTemplate(bundled modelCatalog) (catalogEntry, bool) {
	var best catalogEntry
	bestPriority := 0
	for _, entry := range bundled.Models {
		if entry.string("visibility") != catalogVisibilityListed {
			continue
		}
		if _, has := entry["base_instructions"]; !has {
			continue
		}
		priority := entry.int("priority")
		if best == nil || priority < bestPriority {
			best, bestPriority = entry, priority
		}
	}
	return best, best != nil
}

// writeCatalogForProvider writes the catalog for a bound provider and returns
// its path. ok=false means there is nothing to point codex at: either the
// provider curates no models (the binding then only supplies an endpoint and
// codex keeps its own list) or the CLI's catalog could not be read.
func writeCatalogForProvider(p *model.Provider) (string, bool) {
	models := model.ProviderModelIDs(p)
	if len(models) == 0 {
		return "", false
	}
	bundled, err := readBundledCatalog()
	if err != nil {
		slog.Warn("codex: provider model catalog not written, codex keeps its own model list",
			"provider", p.Name, "error", err)
		return "", false
	}
	catalog, err := catalogForProviderModels(bundled, models)
	if err != nil {
		slog.Warn("codex: provider model catalog not written, codex keeps its own model list",
			"provider", p.Name, "error", err)
		return "", false
	}
	data, err := json.Marshal(catalog)
	if err != nil {
		slog.Warn("codex: provider model catalog not written", "provider", p.Name, "error", err)
		return "", false
	}
	path := modelCatalogPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		slog.Warn("codex: provider model catalog not written", "path", path, "error", err)
		return "", false
	}
	if err := model.WriteFileAtomic(path, data); err != nil {
		slog.Warn("codex: provider model catalog not written", "path", path, "error", err)
		return "", false
	}
	return path, true
}

// removeProviderCatalog drops the generated catalog. Only the file this package
// writes is removed; a catalog the user configured themselves is never touched.
func removeProviderCatalog() {
	if err := os.Remove(modelCatalogPath()); err != nil && !os.IsNotExist(err) {
		slog.Warn("codex: could not remove the generated model catalog",
			"path", modelCatalogPath(), "error", err)
	}
}

// providerDefaultModel is the model codex should start with while a provider
// is bound: the provider's default when it is on the list, else the first model
// it curates.
func providerDefaultModel(p *model.Provider) string {
	models := model.ProviderModelIDs(p)
	if len(models) == 0 {
		return ""
	}
	if p != nil && p.DefaultModel != "" {
		for _, id := range models {
			if id == p.DefaultModel {
				return id
			}
		}
	}
	return models[0]
}
