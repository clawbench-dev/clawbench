package model

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// CatalogURL is the authoritative third-party model catalog (models.dev —
// the same source OpenCode embeds). It is a single JSON document keyed by
// provider id, each entry carrying the provider's model list with context
// limits and pricing.
const CatalogURL = "https://models.dev/api.json"

// catalogURL is CatalogURL, overridable in tests.
var catalogURL = CatalogURL

// CatalogTTL is how long a snapshot is considered fresh. The catalog changes
// on the order of days, so a week keeps us current without re-downloading ~6 MB
// on every boot.
const CatalogTTL = 7 * 24 * time.Hour

// CatalogModel is one model in the snapshot. Limits are best-effort: the
// catalog omits them for some entries.
type CatalogModel struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Context int    `json:"context,omitempty"`
	Output  int    `json:"output,omitempty"`
	// InputPrice / OutputPrice are USD per million tokens, as published by
	// models.dev. Zero means the catalog has no price for this entry (or the
	// provider bills by subscription, which the upstream marks as 0/0).
	InputPrice  float64 `json:"inputPrice,omitempty"`
	OutputPrice float64 `json:"outputPrice,omitempty"`
	// Vision marks a model that accepts image input (models.dev
	// modalities.input includes "image"). Only the built-in agent reads it: it
	// decides whether a read of a PNG becomes an image part or an explanation
	// that this model cannot see pictures. External CLIs decide that
	// themselves and ignore this flag.
	Vision bool `json:"vision,omitempty"`
}

// CatalogProvider is one provider in the snapshot, reduced to the fields this
// app can use (the same protocol filter as the embedded presets).
type CatalogProvider struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Protocol string         `json:"protocol"`
	BaseURL  string         `json:"baseUrl"`
	Models   []CatalogModel `json:"models"`
}

// Catalog is the on-disk/in-memory snapshot.
type Catalog struct {
	FetchedAt time.Time                  `json:"fetched_at"`
	Source    string                     `json:"source"`
	Providers map[string]CatalogProvider `json:"providers"`
	// PriceSchema records which extraction schema produced this snapshot.
	// Older files (0) predate price parsing and are refetched once — see
	// CatalogStale.
	PriceSchema int `json:"price_schema,omitempty"`
}

var (
	catalogPtr atomic.Pointer[Catalog]
	// catalogMu serializes refreshes; readers never take it.
	catalogMu sync.Mutex
	// catalogRefresh is the single in-flight refresh, so a burst of callers
	// (startup + a manual click) shares one download.
	catalogRefresh *catalogFlight
)

type catalogFlight struct {
	done chan struct{}
	cat  *Catalog
	err  error
	// waiters counts the callers that joined this flight. It is only read by
	// tests (see CatalogFlightWaitersForTest) so they can wait for a second
	// caller to actually attach before letting the download finish — without
	// it, releasing the server races the joiner's first instruction and the
	// "both callers share one download" assertion becomes flaky.
	waiters atomic.Int32
}

// CatalogFlightWaitersForTest reports how many callers have joined the
// in-flight refresh (0 when none is in flight). Test-only.
func CatalogFlightWaitersForTest() int32 {
	catalogMu.Lock()
	defer catalogMu.Unlock()
	if catalogRefresh == nil {
		return 0
	}
	return catalogRefresh.waiters.Load()
}

// ReplaceCatalog swaps the in-memory snapshot. Production loads it from disk or
// the network; tests use it to install a fixture (or clear one).
func ReplaceCatalog(cat *Catalog) {
	catalogPtr.Store(cat)
}

// CatalogSnapshot returns the current snapshot, or nil when none is loaded.
func CatalogSnapshot() *Catalog {
	return catalogPtr.Load()
}

// CatalogStale reports whether the snapshot is missing or older than TTL.
func CatalogStale() bool {
	cat := CatalogSnapshot()
	if cat == nil {
		return true
	}
	if time.Since(cat.FetchedAt) > CatalogTTL {
		return true
	}
	// A snapshot written by an older parser is missing whatever fields were
	// added since. Without this check it would keep the app on stale data for
	// up to a full TTL after the upgrade, which reads as "the feature does not
	// work" — exactly how vision support first shipped: the snapshot predated
	// the modalities field, so every model looked text-only and the built-in
	// agent refused to open images. Keyed on the schema marker rather than on
	// "is some field empty" so a catalog that genuinely lacks a field cannot
	// force a download on every boot.
	return cat.PriceSchema < CatalogPriceSchema
}

// CatalogPriceSchema is bumped whenever the fields extracted from models.dev
// change — prices (1), vision modalities (2) — so older snapshots are
// refetched once instead of being read with silently missing data.
//
// The name is historical: it marks the extraction schema, not just prices.
const CatalogPriceSchema = 2

// CatalogPath is where the snapshot lives.
func CatalogPath() string {
	return filepath.Join(DataDir, "catalog", "models.json")
}

// LoadCatalogFromDisk reads the snapshot written by a previous run. A missing
// or corrupt file is not an error: it just means the catalog is unavailable
// until a refresh succeeds.
//
// When the data dir has no usable snapshot (a fresh install in a network that
// cannot reach models.dev), the snapshot compiled into the binary is used
// instead, so the built-in agent still knows which models read images. Whichever
// of the two is newer wins.
func LoadCatalogFromDisk() error {
	builtin := BuiltinCatalog()
	disk, diskErr := readCatalogFile()
	if diskErr != nil {
		return diskErr
	}
	switch {
	case disk == nil:
		catalogPtr.Store(builtin)
		return nil
	case builtin != nil && builtin.FetchedAt.After(disk.FetchedAt):
		catalogPtr.Store(builtin)
		return nil
	default:
		catalogPtr.Store(disk)
		return nil
	}
}

// readCatalogFile reads and parses the snapshot in the data dir. A missing file
// is (nil, nil); a file that cannot be read or parsed is an error.
func readCatalogFile() (*Catalog, error) {
	data, err := os.ReadFile(CatalogPath())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var cat Catalog
	if err := json.Unmarshal(data, &cat); err != nil {
		return nil, fmt.Errorf("parse model catalog: %w", err)
	}
	return &cat, nil
}

// ParseCatalogDocument reduces a raw models.dev api.json document to the
// snapshot this app stores. Exported for the build-time generator.
func ParseCatalogDocument(body []byte) (*Catalog, error) {
	return parseCatalog(body)
}

// MarshalCatalog encodes a snapshot the way writeCatalog stores it. Exported
// for the build-time generator so the embedded file has the same shape as the
// runtime one.
func MarshalCatalog(cat *Catalog) ([]byte, error) {
	return json.Marshal(cat)
}

// CatalogModelsForPreset returns the catalog models for a provider created
// from a preset. Nil when the preset is unknown or the snapshot is absent.
func CatalogModelsForPreset(presetID string) []AgentModel {
	cat := CatalogSnapshot()
	if cat == nil || presetID == "" {
		return nil
	}
	p, ok := cat.Providers[presetID]
	if !ok || len(p.Models) == 0 {
		return nil
	}
	out := make([]AgentModel, 0, len(p.Models))
	for i, m := range p.Models {
		out = append(out, AgentModel{ID: m.ID, Name: m.Name, Default: i == 0})
	}
	return out
}

// CatalogOutputLimitForModel returns the output-token limit the catalog
// publishes for a model id, or 0 when the snapshot has no entry for it.
//
// The match is by model id alone, across every provider in the snapshot, and
// when several providers disagree the SMALLEST limit wins — the same rule
// ModelContextWindow uses, for the same reason: the value is a ceiling for a
// request, and an endpoint asked for more than it serves answers with a hard
// 400. Taking the largest instead sent max_tokens=1048576 to opencode.ai
// because one unrelated provider in the snapshot publishes that number for the
// same model id; the endpoint serves 384000 and refused every turn with
// "[400001] request parameters are malformed".
//
// This is the fallback for callers that do not know which provider ROW serves
// the model. A caller that has the row uses CatalogOutputLimitForProvider,
// which reads that endpoint's own number first.
//
// The value is a static published number, not a live capability probe: no
// provider's /v1/models response carries it (they return id/name/created only,
// and Anthropic has no model list endpoint at all), so the snapshot is the only
// place it can come from.
func CatalogOutputLimitForModel(modelID string) int {
	cat := CatalogSnapshot()
	if cat == nil || modelID == "" {
		return 0
	}
	bare := bareModelID(cat, modelID)
	limit := 0
	for _, p := range cat.Providers {
		for _, m := range p.Models {
			if m.ID != bare || m.Output <= 0 {
				continue
			}
			if limit == 0 || m.Output < limit {
				limit = m.Output
			}
		}
	}
	return limit
}

// CatalogOutputLimitForProvider returns the output-token limit the catalog
// publishes for modelID at one provider ROW, or 0 when it cannot name one for
// that endpoint.
//
// The provider row is the authority. presetID is the models.dev provider id the
// row was created from and names the catalog entry exactly; a hand-written row
// has none, so the endpoint's host is matched instead (the path is written by
// hand and differs from the catalog's). Several catalog providers can share a
// host — opencode and opencode-go both live on opencode.ai — and their numbers
// can disagree, so the SMALLEST limit among them is the only safe answer.
//
// Zero means "no provider-specific answer"; the caller falls back to
// CatalogOutputLimitForModel.
func CatalogOutputLimitForProvider(presetID, baseURL, modelID string) int {
	cat := CatalogSnapshot()
	if cat == nil || modelID == "" {
		return 0
	}
	bare := bareModelID(cat, modelID)
	if id := strings.ToLower(strings.TrimSpace(presetID)); id != "" {
		if p, ok := cat.Providers[id]; ok {
			if n := providerOutputLimit(p, bare); n > 0 {
				return n
			}
		}
	}
	host := hostOf(baseURL)
	if host == "" {
		return 0
	}
	limit := 0
	for _, p := range cat.Providers {
		if hostOf(p.BaseURL) != host {
			continue
		}
		n := providerOutputLimit(p, bare)
		if n <= 0 {
			continue
		}
		if limit == 0 || n < limit {
			limit = n
		}
	}
	return limit
}

// providerOutputLimit reads one model's published output limit out of one
// catalog provider.
func providerOutputLimit(p CatalogProvider, modelID string) int {
	for _, m := range p.Models {
		if m.ID == modelID {
			return m.Output
		}
	}
	return 0
}

// hostOf returns the lower-cased host of an endpoint URL, or "" when the value
// is not a URL. Only the host is compared: a hand-written row's path differs
// from the catalog's.
func hostOf(baseURL string) string {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// OutputTokenBudget is the max_tokens to request for one model call on modelID
// when the caller has no cap of its own.
//
// It exists because an UNSET max_tokens means "whatever the provider defaults
// to", and that default is often smaller than one reasoning round: a reasoning
// model spends the budget thinking first, so the endpoint returns empty content
// (or a half-written answer) with finish_reason=length. Asking for the model's
// own limit fixes that.
//
// A published limit is used AS-IS, with no ceiling of our own. The old 16k cap
// turned an ordinary reply that asked for several large tool calls at once into
// finish_reason=length: every call in it was then refused as "truncated" while
// the model could have written all of them. pi requests the model's own number
// here for the same reason.
//
// An unknown model (a local proxy, an id the catalog has never seen) gets
// DefaultOutputTokenBudget, which is only an upper bound — a model that does not
// need it stops earlier.
func OutputTokenBudget(modelID string) int {
	if limit := CatalogOutputLimitForModel(modelID); limit > 0 {
		return clampOutputToWindow(limit, modelID)
	}
	return DefaultOutputTokenBudget
}

// OutputTokenBudgetForProvider is OutputTokenBudget for a concrete provider
// row: the number THAT endpoint publishes for the model, falling back to the
// model-level minimum and finally to DefaultOutputTokenBudget.
//
// The distinction is not cosmetic. The same model id is published by dozens of
// providers whose limits disagree (64000 … 1048576 for one id today), so a
// lookup across all of them cannot produce a number any particular endpoint is
// known to accept — only the provider row being called can.
func OutputTokenBudgetForProvider(p *Provider, modelID string) int {
	if p == nil {
		return OutputTokenBudget(modelID)
	}
	limit := CatalogOutputLimitForProvider(p.PresetID, p.BaseURL, modelID)
	if limit <= 0 {
		return OutputTokenBudget(modelID)
	}
	return clampOutputToWindow(limit, modelID)
}

// clampOutputToWindow bounds an output budget by the model's context window.
//
// Some catalog entries publish an output limit EQUAL to the window (1048576 for
// a 1048576 window today), which no endpoint accepts as max_tokens — the window
// covers the input as well, so a request can never ask for more output than the
// whole conversation may hold.
func clampOutputToWindow(limit int, modelID string) int {
	if window := ModelContextWindow(modelID); window > 0 && limit > window {
		return window
	}
	return limit
}

// DefaultOutputTokenBudget is what a model with no catalog entry gets.
//
// It is a fallback, not a ceiling: 16384 covers a long reasoning round plus a
// long answer without asking an endpoint for a number it may reject or reserve
// quota against.
const DefaultOutputTokenBudget = 16384

// ModelContextWindow returns the context window (in tokens) the catalog
// publishes for a model id, or 0 when the snapshot has no entry for it.
//
// Like CatalogOutputLimitForModel the match is by model id alone across every
// provider, and when several providers disagree the SMALLEST wins. That is only
// used to CLAMP an output budget (see clampOutputToWindow), where being
// conservative is free.
//
// It is deliberately NOT the lookup for compaction or any other per-turn
// decision: the cross-provider minimum is the number of some OTHER provider
// that happens to publish the same model id (a single third-party 750000 entry
// shrank a 1M endpoint's budget), so ModelTokenWindowForProvider — user value >
// endpoint report > this provider's own catalog entry > catalog consensus >
// unknown — is the entry point for those. The id must be the model's own name;
// scoped forms go through ModelTokenWindowForProvider as well.
//
// It survives only as the conservative ceiling clampOutputToWindow applies to
// an output budget, where a smaller number is always safe; the compaction
// window can legitimately be larger (the consensus), so the two can differ.
func ModelContextWindow(modelID string) int {
	cat := CatalogSnapshot()
	if cat == nil || modelID == "" {
		return 0
	}
	bare := bareModelID(cat, modelID)
	window := 0
	for _, p := range cat.Providers {
		for _, m := range p.Models {
			if m.ID != bare || m.Context <= 0 {
				continue
			}
			if window == 0 || m.Context < window {
				window = m.Context
			}
		}
	}
	return window
}

// CatalogContextWindowForProvider returns the context window (in tokens) the
// catalog publishes for modelID at ONE provider row, or 0 when it cannot name
// one for that endpoint.
//
// Same rule as CatalogOutputLimitForProvider: the provider row is the
// authority (preset id names the entry exactly; a hand-written row is matched
// by host, smallest among providers sharing it), because the same id is
// published by dozens of providers whose windows disagree (750000 … 1048576
// for deepseek-v4.1-flash today). Taking the SMALLEST across every provider
// (ModelContextWindow) made a 1M-window session on opencode.ai compact against
// 750000 — 75% of that was 562500 measured tokens, so a healthy session was
// compacted over and over.
func CatalogContextWindowForProvider(presetID, baseURL, modelID string) int {
	cat := CatalogSnapshot()
	if cat == nil || modelID == "" {
		return 0
	}
	bare := bareModelID(cat, modelID)
	if id := strings.ToLower(strings.TrimSpace(presetID)); id != "" {
		if p, ok := cat.Providers[id]; ok {
			if n := providerContextWindow(p, bare); n > 0 {
				return n
			}
		}
	}
	host := hostOf(baseURL)
	if host == "" {
		return 0
	}
	window := 0
	for _, p := range cat.Providers {
		if hostOf(p.BaseURL) != host {
			continue
		}
		n := providerContextWindow(p, bare)
		if n <= 0 {
			continue
		}
		if window == 0 || n < window {
			window = n
		}
	}
	return window
}

// CatalogConsensusContextWindow returns the context window (in tokens) most
// providers in the catalog publish for modelID, or 0 when no provider publishes
// one.
//
// This is the LAST fallback for an endpoint the catalog cannot name (a
// self-hosted gateway under no catalog provider): the same model id is resold
// by many providers, and the value most of them agree on is the best guess
// available. The mode — not the minimum — is used on purpose: one third-party
// entry publishing 750000 for a 1M model used to shrink a healthy session's
// budget (ModelContextWindow's cross-provider minimum). Ties go to the SMALLER
// window, which compacts a bit early rather than asking an endpoint for more
// than it can hold.
func CatalogConsensusContextWindow(modelID string) int {
	cat := CatalogSnapshot()
	if cat == nil || modelID == "" {
		return 0
	}
	bare := bareModelID(cat, modelID)
	counts := map[int]int{}
	for _, p := range cat.Providers {
		if n := providerContextWindow(p, bare); n > 0 {
			counts[n]++
		}
	}
	best, bestCount := 0, 0
	for n, c := range counts {
		if c > bestCount || (c == bestCount && n < best) {
			best, bestCount = n, c
		}
	}
	return best
}

// CatalogWindowsForProvider resolves the catalog default window for a list of
// model ids at one provider row, keyed by id. It follows the SAME chain as
// ModelTokenWindowForProvider's catalog levels: the entry for THIS provider
// row first, then the consensus across every provider. That is what the model
// picker shows as its placeholder, so the number on screen is the number a
// turn would actually use. Ids with no answer are absent from the map.
func CatalogWindowsForProvider(p *Provider, ids []string) map[string]int {
	out := map[string]int{}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		w := 0
		if p != nil {
			w = CatalogContextWindowForProvider(p.PresetID, p.BaseURL, id)
		}
		if w <= 0 {
			w = CatalogConsensusContextWindow(id)
		}
		if w > 0 {
			out[id] = w
		}
	}
	return out
}

// providerContextWindow reads one model's published context window out of one
// catalog provider.
func providerContextWindow(p CatalogProvider, modelID string) int {
	for _, m := range p.Models {
		if m.ID == modelID {
			return m.Context
		}
	}
	return 0
}

// ModelTokenWindowForProvider is the window lookup for a request whose serving
// provider row is known. Order of trust, and NOTHING after it:
//
//  1. what the USER configured for that model on this provider
//     (Provider.ContextWindows),
//  2. what the endpoint itself reported for it when its model list was probed
//     (Provider.ModelWindows),
//  3. what the models.dev catalog publishes for THIS provider row,
//  4. the window most catalog providers publish for the same model id
//     (CatalogConsensusContextWindow) — the default for a self-hosted endpoint
//     the catalog cannot name.
//
// 0 means unknown, and unknown means NO automatic compaction (the
// conversation grows until the endpoint refuses it, and only the overflow
// recovery path folds then). There is deliberately no cross-provider minimum:
// a minimum over every provider that happens to publish the same model id let
// a single third-party 750000 entry shrink a 1M-window endpoint's budget and
// compact a healthy session over and over. A consensus is used instead, and
// the user's own configured value always outranks it.
//
// id may carry a picker scope ("p2:<model>"); when it does, that provider wins
// over the row passed in, since the scope is the user's explicit pick.
func ModelTokenWindowForProvider(id string, p *Provider) int {
	if pid, bare, ok := ParseProviderScopedModelID(id); ok {
		// ParseProviderScopedModelID succeeds only for a positive provider id.
		id = bare
		if sp := GetProvider(pid); sp != nil {
			p = sp
		}
	}
	if p == nil {
		return 0
	}
	if w := p.ConfiguredContextWindow(id); w > 0 {
		return w
	}
	if w := p.ReportedContextWindow(id); w > 0 {
		return w
	}
	if w := CatalogContextWindowForProvider(p.PresetID, p.BaseURL, id); w > 0 {
		return w
	}
	return CatalogConsensusContextWindow(id)
}

// ModelTokenWindowForAgent resolves the window for a model id the way a turn
// on this agent will actually use it: the provider the id names (or the agent's
// binding) decides. Unknown is 0, which turns automatic compaction off.
func ModelTokenWindowForAgent(a *Agent, modelID string) int {
	if a == nil {
		// A picker-scoped id names its own provider; a bare id without an
		// agent has no provider row and therefore no window.
		return ModelTokenWindowForProvider(modelID, nil)
	}
	p, bare := a.ResolveProviderForModel(modelID)
	return ModelTokenWindowForProvider(bare, p)
}

// bareModelID strips a "<provider>/" prefix when it names a catalog provider.
//
// Several backends address a model as "<provider>/<model>" (opencode, pi).
// The catalog knows the bare id, so the prefix is only stripped when it
// actually names a provider — otherwise a model id that legitimately contains a
// slash would be truncated.
func bareModelID(cat *Catalog, modelID string) string {
	if i := strings.LastIndex(modelID, "/"); i >= 0 && i+1 < len(modelID) {
		if _, ok := cat.Providers[modelID[:i]]; ok {
			return modelID[i+1:]
		}
	}
	return modelID
}

// ModelSupportsVisionForProvider is the vision answer for a request served by a
// known provider row: the USER's per-model override on that row wins, then the
// catalog. protocol is the wire protocol the request speaks (the row's own,
// except for a helper model whose protocol was derived from its endpoint).
//
// A user override is the only way to teach the app about a model the catalog
// does not know, and the only way to recover in a network that cannot download
// the catalog at all — every model would otherwise read as text-only.
func ModelSupportsVisionForProvider(p *Provider, protocol, modelID string) bool {
	if p != nil {
		if v, ok := p.VisionOverride(modelID); ok {
			return v
		}
	}
	return ModelSupportsVision(protocol, modelID)
}

// ModelSupportsVision reports whether the catalog knows this model accepts
// image input.
//
// Only the built-in agent consults it, and it must fail CLOSED: an unknown
// model returns false. Sending an image to a model that cannot read one
// produces a hard API error the user cannot diagnose, whereas wrongly saying
// "this model cannot see images" costs only a degraded answer.
//
// A provider-specific lookup is not needed: the same model id carries the same
// input modalities wherever it is served, and a self-hosted gateway serving a
// known id keeps that capability. A model absent from the catalog stays
// text-only until the snapshot learns about it.
func ModelSupportsVision(protocol, modelID string) bool {
	cat := CatalogSnapshot()
	if cat == nil || modelID == "" {
		return false
	}
	bare := bareModelID(cat, modelID)
	for _, p := range cat.Providers {
		// A provider for another wire protocol may publish the same id with
		// different capabilities; only the matching protocol counts.
		if protocol != "" && p.Protocol != protocol {
			continue
		}
		for _, m := range p.Models {
			if m.ID == bare && m.Vision {
				return true
			}
		}
	}
	return false
}

// CatalogProviderForPreset returns the provider entry itself (used by the
// provider-models endpoint when the live probe fails).
func CatalogProviderForPreset(presetID string) *CatalogProvider {
	cat := CatalogSnapshot()
	if cat == nil || presetID == "" {
		return nil
	}
	p, ok := cat.Providers[presetID]
	if !ok {
		return nil
	}
	return &p
}

// RefreshCatalog downloads the catalog and replaces the snapshot. Concurrent
// callers share one download.
func RefreshCatalog(ctx context.Context) (*Catalog, error) {
	catalogMu.Lock()
	if catalogRefresh != nil {
		flight := catalogRefresh
		flight.waiters.Add(1)
		catalogMu.Unlock()
		select {
		case <-flight.done:
			return flight.cat, flight.err
		case <-ctx.Done():
			// Give the slot back: this caller never receives the result, so
			// leaving it counted would make "how many callers are waiting on
			// this flight" report a joiner that already left. Tests use that
			// number to decide when it is safe to let the download finish, and
			// a stale count there releases the server before the real joiner
			// has attached — which is a second download, the thing this
			// function exists to prevent.
			flight.waiters.Add(-1)
			return nil, ctx.Err()
		}
	}
	flight := &catalogFlight{done: make(chan struct{})}
	catalogRefresh = flight
	catalogMu.Unlock()

	cat, err := fetchCatalog(ctx)

	// Publish the result BEFORE clearing the in-flight slot.
	//
	// The other order leaves a window where a joiner sees "no flight" (the slot
	// is already nil) while this flight has not produced its result yet — so it
	// starts a SECOND download. That is the exact doubling this function exists
	// to prevent, and it is what made the "concurrent callers share one
	// download" test flaky on CI: the window is short but the assertion is
	// exact. Closing done first also gives every joiner that grabbed the flight
	// pointer a happens-before edge on cat/err.
	flight.cat, flight.err = cat, err
	close(flight.done)

	catalogMu.Lock()
	catalogRefresh = nil
	catalogMu.Unlock()

	if err != nil {
		return nil, err
	}
	catalogPtr.Store(cat)
	if werr := writeCatalog(cat); werr != nil {
		slog.Warn("failed to persist model catalog", "error", werr)
	}
	return cat, nil
}

func fetchCatalog(ctx context.Context) (*Catalog, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, catalogURL, http.NoBody)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch model catalog: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch model catalog: HTTP %d", resp.StatusCode)
	}
	// The document is ~6 MB today; 32 MiB leaves room to grow without letting a
	// hostile/broken mirror exhaust memory.
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, fmt.Errorf("read model catalog: %w", err)
	}
	return parseCatalog(body)
}

// catalogDocument mirrors the parts of models.dev/api.json we consume. Unknown
// fields are ignored; a provider we cannot classify is skipped.
type catalogDocument map[string]struct {
	NPM    string `json:"npm"`
	Name   string `json:"name"`
	API    string `json:"api"`
	Models map[string]struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Limit struct {
			Context int `json:"context"`
			Output  int `json:"output"`
		} `json:"limit"`
		// Cost is the per-million-token price. Providers that bill by
		// subscription publish 0/0 here; those are dropped in parseCatalog so a
		// "$0" tag never reaches the picker.
		Cost struct {
			Input  float64 `json:"input"`
			Output float64 `json:"output"`
		} `json:"cost"`
		// Modalities lists the input/output kinds a model accepts, e.g.
		// {"input":["text","image"],"output":["text"]}. Only "image" in the
		// input list matters here: it is what decides whether the built-in
		// agent's read tool may return a picture.
		Modalities struct {
			Input  []string `json:"input"`
			Output []string `json:"output"`
		} `json:"modalities"`
	} `json:"models"`
}

func parseCatalog(body []byte) (*Catalog, error) {
	var doc catalogDocument
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("parse model catalog: %w", err)
	}
	cat := &Catalog{
		FetchedAt:   time.Now().UTC(),
		Source:      catalogURL,
		Providers:   make(map[string]CatalogProvider, len(doc)),
		PriceSchema: CatalogPriceSchema,
	}
	for id, entry := range doc {
		protocol := protocolForNPM(entry.NPM)
		baseURL := strings.TrimSpace(entry.API)
		if !strings.HasPrefix(baseURL, "http") {
			// models.dev omits `api` for providers that rely on their SDK's
			// built-in endpoint (the official Anthropic/OpenAI/Google entries).
			baseURL = catalogDefaultBaseURL(id)
		}
		if protocol == "" || len(entry.Models) == 0 {
			continue
		}
		if protocol == ProviderProtocolAnthropic && strings.HasSuffix(baseURL, "/v1") {
			baseURL = strings.TrimSuffix(baseURL, "/v1")
		}
		models := make([]CatalogModel, 0, len(entry.Models))
		for modelID, m := range entry.Models {
			mid := m.ID
			if mid == "" {
				mid = modelID
			}
			name := strings.TrimSpace(m.Name)
			if name == "" {
				name = mid
			}
			models = append(models, CatalogModel{
				ID: mid, Name: name, Context: m.Limit.Context, Output: m.Limit.Output,
				InputPrice: m.Cost.Input, OutputPrice: m.Cost.Output,
				Vision: containsString(m.Modalities.Input, "image"),
			})
		}
		sort.Slice(models, func(i, j int) bool { return models[i].Name < models[j].Name })
		cat.Providers[id] = CatalogProvider{
			ID: id, Name: entry.Name, Protocol: protocol, BaseURL: baseURL, Models: models,
		}
	}
	if len(cat.Providers) == 0 {
		return nil, fmt.Errorf("model catalog contains no usable providers")
	}
	return cat, nil
}

// catalogDefaultBaseURL fills in the endpoint models.dev leaves implicit for
// the official providers. Unknown ids stay empty: guessing a host would point a
// third-party provider at someone else's API.
func catalogDefaultBaseURL(providerID string) string {
	switch providerID {
	case "anthropic":
		return "https://api.anthropic.com"
	case "openai":
		return "https://api.openai.com/v1"
	case "google":
		return "https://generativelanguage.googleapis.com"
	}
	return ""
}

func protocolForNPM(npm string) string {
	switch npm {
	case "@ai-sdk/anthropic":
		return ProviderProtocolAnthropic
	case "@ai-sdk/openai", "@ai-sdk/openai-compatible":
		return ProviderProtocolOpenAI
	case "@ai-sdk/google", "@ai-sdk/google-vertex":
		return ProviderProtocolGemini
	}
	return ""
}

func writeCatalog(cat *Catalog) error {
	path := CatalogPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(cat)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// RefreshCatalogIfStale fetches in the background when the snapshot is missing
// or old. Startup calls this so a slow download never delays boot.
func RefreshCatalogIfStale() {
	if !CatalogStale() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		if _, err := RefreshCatalog(ctx); err != nil {
			slog.Warn("model catalog refresh failed", "error", err)
		}
	}()
}

// CatalogVisionForIDs returns, for each model id the catalog knows, whether it
// accepts image input — the default the picker shows on a per-model vision
// checkbox before the user has configured anything.
//
// Unlike ModelSupportsVision (which fails closed for the turn path), an id the
// catalog does not know is simply ABSENT from the map: the picker renders an
// unchecked box either way, and the absence tells the UI "unknown" rather than
// "known to be text-only".
func CatalogVisionForIDs(protocol string, ids []string) map[string]bool {
	out := map[string]bool{}
	cat := CatalogSnapshot()
	if cat == nil {
		return out
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] || id == "" {
			continue
		}
		seen[id] = true
		bare := bareModelID(cat, id)
		known, vision := false, false
		for _, p := range cat.Providers {
			if protocol != "" && p.Protocol != protocol {
				continue
			}
			for _, m := range p.Models {
				if m.ID != bare {
					continue
				}
				known = true
				if m.Vision {
					vision = true
				}
			}
		}
		if known {
			out[id] = vision
		}
	}
	return out
}
