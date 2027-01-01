package model

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"
	"sync"
)

// Provider protocols. The protocol decides which environment variables a
// backend receives (see provider_env.go) and which request shape the upstream
// endpoint speaks.
const (
	ProviderProtocolAnthropic = "anthropic"
	ProviderProtocolOpenAI    = "openai"
	ProviderProtocolGemini    = "gemini"
	// ProviderProtocolPrivate is not a wire protocol at all: it marks a
	// credential for the backend's OWN service (CodeBuddy's account token).
	// There is no request shape to choose — the backend knows it — so the form
	// hides every parameter that only matters for a third-party endpoint, and
	// the env builder injects the backend's own variable plus its switches.
	//
	// BaseURL is normally empty here. Backends whose own service address is
	// enterprise-defined (CodeBuddy's dedicated/self-hosted editions) declare
	// OwnServiceEndpoint and read it as that address.
	ProviderProtocolPrivate = "private"
)

// Provider deployments: which edition of the backend's own service an
// own-service (private-protocol) provider talks to.
//
// Empty means "the backend's default edition", which for CodeBuddy is its
// hosted service — that is what every row written before this field existed
// gets, so old rows keep working unchanged.
const (
	ProviderDeploymentInternal    = "internal"
	ProviderDeploymentIOA         = "ioa"
	ProviderDeploymentCloudhosted = "cloudhosted"
	ProviderDeploymentSelfhosted  = "selfhosted"
)

// Provider auth modes. "auto" lets the protocol decide (x-api-key for
// Anthropic-style endpoints, Bearer for OpenAI-compatible ones). The explicit
// modes exist because many third-party Anthropic-compatible gateways only
// accept one of the two headers.
const (
	ProviderAuthAuto   = "auto"
	ProviderAuthAPIKey = "x-api-key"
	ProviderAuthBearer = "bearer"
)

// Provider kinds. A custom row is a service the user configured (endpoint +
// key). An official row is the backend vendor's own token, stored here so it
// travels through the same credential and binding paths; it is named
// "<Backend> 官方 Token" and carries no endpoint.
const (
	ProviderKindCustom   = "custom"
	ProviderKindOfficial = "official"
)

// Provider is a user-configured model provider (endpoint + credentials) that
// agents can reference instead of configuring their CLI by hand.
//
// APIKey is never serialized: the settings page only learns whether a key is
// set (see the handler's response DTO). This mirrors the Forge credentials
// contract — a stored secret is write-only.
type Provider struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	// Kind separates a user-configured service from the backend's own token.
	// Empty is allowed and means the same as "custom".
	Kind     string `json:"kind,omitempty"`
	BaseURL  string `json:"baseUrl"`
	APIKey   string `json:"-"`
	AuthMode string `json:"authMode"`
	// PresetID is the models.dev provider id this row was created from ("" for
	// a hand-written endpoint). It is the only reliable link from a user row to
	// the authoritative catalog: ids there are provider keys, not hosts.
	PresetID string `json:"presetId,omitempty"`
	// Models is the model set this endpoint actually serves. Agents bound to
	// the provider inherit it, so a picker can never offer a model the endpoint
	// rejects. Empty = "not curated": fall back to discovery.
	Models []string `json:"models,omitempty"`
	// ModelWindows are the context-window sizes (tokens) the endpoint itself
	// reported for its models when its model list was probed (OpenRouter
	// `context_length`, Gemini `inputTokenLimit`, vLLM `max_model_len` …).
	// They outrank the models.dev catalog because they describe THIS endpoint.
	// Empty when the endpoint reports no window (most OpenAI-compatible ones).
	ModelWindows map[string]int `json:"modelWindows,omitempty"`
	// ContextWindows are the context-window sizes the USER configured for
	// individual models of this provider (id → tokens, the per-model "上下文窗口"
	// input next to each model in the picker). They win over everything else:
	// a self-hosted gateway that reports nothing and sits under no catalog
	// entry has no other way to learn its window, and the value a person typed
	// is the only number anyone actually knows. Empty = not configured.
	ContextWindows map[string]int `json:"contextWindows,omitempty"`
	// VisionOverrides are the USER's per-model answers to "can this model read
	// images" (id → true/false). They outrank the models.dev catalog, which is
	// the only other source: an intranet install that cannot download the
	// catalog marks every model text-only, and a model the catalog has never
	// heard of has no answer at all. Empty = not configured, fall back to the
	// catalog.
	VisionOverrides map[string]bool `json:"visionOverrides,omitempty"`
	// DefaultModel is the model a bound agent uses when it has no preference of
	// its own. Must be one of Models (Normalized enforces it).
	DefaultModel string `json:"defaultModel,omitempty"`
	// WireAPI is the OpenAI wire protocol a Responses-first client has to speak
	// to this endpoint: "responses" (default) or "chat".
	//
	// Only codex reads it, and it is written into codex's managed config block.
	// A gateway that serves only /chat/completions (DeepSeek, MiniMax, most
	// self-hosted ones) 404s on /responses, so binding it while the block said
	// "responses" made every codex turn fail with no visible reason.
	WireAPI string `json:"wireApi,omitempty"`
	// Deployment selects the edition of the backend's own service this
	// own-service provider talks to ("" = the backend's default edition).
	// Only meaningful for the private protocol; see ProviderDeployment*.
	Deployment string `json:"deployment,omitempty"`
	// Backend names the backend whose own service this credential belongs to.
	// Required for the private protocol and meaningless everywhere else: four
	// backends share that protocol, and without this a Cursor key could be
	// bound to a CodeBuddy agent — accepted at bind time, failing every turn.
	Backend string `json:"backend,omitempty"`

	CreatedAt string `json:"createdAt,omitempty"`
	UpdatedAt string `json:"updatedAt,omitempty"`
}

// Normalized returns a copy with trimmed values and every optional field
// resolved to its documented default. Callers persist the normalized form so a
// row never stores an empty protocol or auth mode.
func (p Provider) Normalized() Provider {
	p.Name = strings.TrimSpace(p.Name)
	p.Protocol = strings.ToLower(strings.TrimSpace(p.Protocol))
	p.Kind = strings.ToLower(strings.TrimSpace(p.Kind))
	if p.Kind == "" {
		p.Kind = ProviderKindCustom
	}
	p.BaseURL = strings.TrimSpace(p.BaseURL)
	p.APIKey = strings.TrimSpace(p.APIKey)
	p.AuthMode = strings.ToLower(strings.TrimSpace(p.AuthMode))
	p.PresetID = strings.TrimSpace(p.PresetID)
	p.Models = normalizeModelIDs(p.Models)
	p.ModelWindows = normalizeModelWindows(p.ModelWindows)
	p.ContextWindows = normalizeModelWindows(p.ContextWindows)
	p.VisionOverrides = normalizeVisionOverrides(p.VisionOverrides)
	p.DefaultModel = strings.TrimSpace(p.DefaultModel)
	if len(p.Models) == 0 {
		p.DefaultModel = ""
	} else if p.DefaultModel == "" || !containsString(p.Models, p.DefaultModel) {
		p.DefaultModel = p.Models[0]
	}
	if p.AuthMode == "" {
		p.AuthMode = ProviderAuthAuto
	}
	p.WireAPI = strings.ToLower(strings.TrimSpace(p.WireAPI))
	if p.WireAPI == "" {
		p.WireAPI = ProviderWireResponses
	}
	p.Deployment = strings.ToLower(strings.TrimSpace(p.Deployment))
	p.Backend = strings.ToLower(strings.TrimSpace(p.Backend))
	return p
}

// ValidProviderKind reports whether kind names a provider kind this build
// understands. Empty is valid and means "custom".
func ValidProviderKind(kind string) bool {
	switch kind {
	case "", ProviderKindCustom, ProviderKindOfficial:
		return true
	}
	return false
}

// ValidDeployment reports whether deployment names an edition this build
// understands. Empty is valid: it means the backend's default edition.
func ValidDeployment(deployment string) bool {
	switch deployment {
	case "", ProviderDeploymentInternal, ProviderDeploymentIOA,
		ProviderDeploymentCloudhosted, ProviderDeploymentSelfhosted:
		return true
	}
	return false
}

// DeploymentNeedsEndpoint reports whether this edition's service address is
// enterprise-defined, so a provider for it must carry one.
func DeploymentNeedsEndpoint(deployment string) bool {
	return deployment == ProviderDeploymentCloudhosted || deployment == ProviderDeploymentSelfhosted
}

// ValidProtocol reports whether protocol is one this build understands.
func ValidProtocol(protocol string) bool {
	switch protocol {
	case ProviderProtocolAnthropic, ProviderProtocolOpenAI, ProviderProtocolGemini, ProviderProtocolPrivate:
		return true
	}
	return false
}

// ValidAuthMode reports whether mode is one this build understands.
func ValidAuthMode(mode string) bool {
	switch mode {
	case ProviderAuthAuto, ProviderAuthAPIKey, ProviderAuthBearer:
		return true
	}
	return false
}

// Wire protocols codex can be told to speak. "responses" is the OpenAI
// Responses API (codex's default); "chat" is plain /chat/completions, which is
// all most compatible gateways implement.
const (
	ProviderWireResponses = "responses"
	ProviderWireChat      = "chat"
)

// ValidWireAPI reports whether api is a wire protocol codex understands.
func ValidWireAPI(api string) bool {
	switch api {
	case ProviderWireResponses, ProviderWireChat:
		return true
	}
	return false
}

// Providers are read on every turn (CLI spawn, ACP version gate) and written
// only through the settings API, so an in-memory snapshot with copy-on-write
// replacement is enough — and it keeps the spawn path off the database.
var (
	providersMu   sync.RWMutex
	providersByID map[int64]*Provider
	providerList  []*Provider
)

// ReplaceProviders atomically swaps in a new provider snapshot. The list is
// copied and sorted by name so every reader sees a stable order.
func ReplaceProviders(list []*Provider) {
	byID := make(map[int64]*Provider, len(list))
	ordered := make([]*Provider, 0, len(list))
	for _, p := range list {
		if p == nil {
			continue
		}
		normalized := p.Normalized()
		copied := normalized
		byID[copied.ID] = &copied
		ordered = append(ordered, &copied)
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].Name != ordered[j].Name {
			return ordered[i].Name < ordered[j].Name
		}
		return ordered[i].ID < ordered[j].ID
	})

	providersMu.Lock()
	defer providersMu.Unlock()
	providersByID = byID
	providerList = ordered
}

// ListProviders returns the current snapshot in display order.
func ListProviders() []*Provider {
	providersMu.RLock()
	defer providersMu.RUnlock()
	out := make([]*Provider, len(providerList))
	copy(out, providerList)
	return out
}

// GetProvider returns the provider with the given id, or nil.
func GetProvider(id int64) *Provider {
	if id <= 0 {
		return nil
	}
	providersMu.RLock()
	defer providersMu.RUnlock()
	return providersByID[id]
}

// AgentProvider resolves the provider an agent references. nil means the agent
// uses its CLI's own configuration (no injection).
//
// Resolution goes through GetAgent every time: agents are replaced wholesale by
// a refresh, so a cached *Agent would keep a stale provider binding.
func AgentProvider(agentID string) *Provider {
	agent := GetAgent(agentID)
	if agent == nil || agent.ProviderID == nil {
		return nil
	}
	return GetProvider(*agent.ProviderID)
}

// ProviderEnvVersion fingerprints the provider environment an agent would get
// right now. ACP connections compare it before reuse: when the user edits a
// provider (or rebinds an agent) the running process still carries the old
// environment, so it must be respawned. Empty means "no provider".
//
// Every field that reaches the spawned process belongs here. WireAPI is written
// into codex's config file, which the process reads once at startup, so
// changing it without changing the fingerprint left a live connection talking
// the old wire API while the file already said otherwise.
//
// The curated model list and the agent's pinned model belong here only for
// backends that render them into the inline config content — that is the only
// way either value reaches the spawned process. Adding them unconditionally
// would respawn every ACP connection on a model-pick change for backends where
// the value has no effect on the environment at all.
func ProviderEnvVersion(agentID string) string {
	p := AgentProvider(agentID)
	if p == nil {
		return ""
	}
	declared := ""
	if spec, ok := providerEnvSpec(backendOf(agentID)); ok {
		switch {
		case spec.InlineConfigEnv != "":
			declared = strings.Join(p.Models, ",")
			if agent := GetAgent(agentID); agent != nil {
				declared += "\x00" + agent.PreferredModel
			}
		case spec.ConfigOnly && spec.ConfigFileTarget != "":
			// A config-file backend has the provider's default model and its
			// generated model catalog written into the file (codex: `model` and
			// `model_catalog_json`), and the process reads that file once at
			// startup — so editing the model list without respawning left a live
			// connection running the previous list, exactly like the inline
			// config case above.
			declared = p.DefaultModel + "\x00" + strings.Join(p.Models, ",")
		}
	}
	// Deployment is part of the fingerprint because it becomes an environment
	// variable (which edition of the backend's own service to talk to): editing
	// only the edition must respawn a live connection, not wait for a restart.
	// Backend is here for the same reason: it selects which own service the
	// credential belongs to, so rebinding it must not leave a live process
	// holding the previous service's credentials.
	sum := sha256.Sum256([]byte(strings.Join([]string{
		p.Name, p.Protocol, p.BaseURL, p.APIKey, p.AuthMode, p.WireAPI, p.Backend, p.Deployment, declared,
	}, "\x00")))
	return hex.EncodeToString(sum[:8])
}

// backendOf returns the backend id of an agent, or "" when it is unknown.
func backendOf(agentID string) string {
	if agent := GetAgent(agentID); agent != nil {
		return agent.Backend
	}
	return ""
}

// normalizeModelIDs trims, drops empties and removes duplicates while keeping
// the user's order (the first entry becomes the default).
func normalizeModelIDs(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func containsString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// MaxReportedContextWindow bounds a window an endpoint reports for its models.
//
// A reported window is the denominator of the compaction threshold, so a
// nonsensical value (a typo'd 100000000) would switch compaction off until the
// endpoint itself refuses a prompt. Anything above this is treated as "not
// reported" — no real model today is anywhere near 16M tokens.
const MaxReportedContextWindow = 16_000_000

// normalizeModelWindows trims keys and drops values that cannot be a window.
// A non-positive number (or an absurd one, above MaxReportedContextWindow)
// means "the endpoint did not report one".
//
// Gemini lists its models as "models/<name>" while callers often use the bare
// name, so the "models/" prefix is stripped here to give both forms one key.
// Keys are applied in sorted order, so two entries that collapse onto the same
// key always resolve the same way.
func normalizeModelWindows(in map[string]int) map[string]int {
	if len(in) == 0 {
		return nil
	}
	keys := make([]string, 0, len(in))
	for k := range in {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make(map[string]int, len(in))
	for _, k := range keys {
		v := in[k]
		if v <= 0 || v > MaxReportedContextWindow {
			continue
		}
		k = strings.TrimSpace(k)
		k = strings.TrimPrefix(k, "models/")
		if k == "" {
			continue
		}
		if _, taken := out[k]; taken {
			continue
		}
		out[k] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ReportedContextWindow returns the context window THIS endpoint reported for
// modelID, or 0 when it reported none.
//
// The reported map is keyed by the endpoint's own model id with any "models/"
// prefix stripped (see normalizeModelWindows), while callers pass the id the way
// their backend addresses it: bare, "models/<name>", or "<provider>/<model>".
// Both forms are normalized before the lookup.
func (p *Provider) ReportedContextWindow(modelID string) int {
	if p == nil {
		return 0
	}
	return modelWindowLookup(p.ModelWindows, modelID)
}

// ConfiguredContextWindow returns the context window the USER configured for
// modelID on this provider, or 0 when none was configured.
func (p *Provider) ConfiguredContextWindow(modelID string) int {
	if p == nil {
		return 0
	}
	return modelWindowLookup(p.ContextWindows, modelID)
}

// VisionOverride returns the vision answer the USER configured for modelID on
// this provider. ok is false when the user configured nothing for that id (the
// catalog decides then); a configured false is a real answer ("this model is
// text-only") and comes back as (false, true).
func (p *Provider) VisionOverride(modelID string) (value bool, ok bool) {
	if p == nil {
		return false, false
	}
	return visionOverrideLookup(p.VisionOverrides, modelID)
}

// normalizeVisionOverrides trims keys and drops empty ones, using the same
// id forms as normalizeModelWindows ("models/" prefix stripped, sorted key
// order so two spellings that collapse onto one key resolve the same way).
func normalizeVisionOverrides(in map[string]bool) map[string]bool {
	if len(in) == 0 {
		return nil
	}
	keys := make([]string, 0, len(in))
	for k := range in {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make(map[string]bool, len(in))
	for _, k := range keys {
		k = strings.TrimSpace(k)
		k = strings.TrimPrefix(k, "models/")
		if k == "" {
			continue
		}
		if _, taken := out[k]; taken {
			continue
		}
		out[k] = in[k]
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// visionOverrideLookup resolves modelID in a vision-override map, accepting the
// bare id, a "models/"-prefixed one, and a "<provider>/<model>" form — the same
// candidate set modelWindowLookup tries.
func visionOverrideLookup(overrides map[string]bool, modelID string) (bool, bool) {
	if len(overrides) == 0 || modelID == "" {
		return false, false
	}
	bare := strings.TrimPrefix(modelID, "models/")
	candidates := []string{modelID, bare}
	if i := strings.LastIndex(modelID, "/"); i >= 0 && i+1 < len(modelID) {
		candidates = append(candidates, modelID[i+1:])
	}
	for _, c := range append([]string{}, candidates...) {
		candidates = append(candidates, "models/"+strings.TrimPrefix(c, "models/"))
	}
	for _, c := range candidates {
		if v, ok := overrides[c]; ok {
			return v, true
		}
	}
	return false, false
}

// modelWindowLookup resolves modelID in a reported-window map, accepting the
// bare id, a "models/"-prefixed one, and a "<provider>/<model>" form.
func modelWindowLookup(windows map[string]int, modelID string) int {
	if len(windows) == 0 || modelID == "" {
		return 0
	}
	bare := strings.TrimPrefix(modelID, "models/")
	candidates := []string{modelID, bare}
	if i := strings.LastIndex(modelID, "/"); i >= 0 && i+1 < len(modelID) {
		candidates = append(candidates, modelID[i+1:])
	}
	// A map that was filled in without going through Normalized may still carry
	// the "models/" prefix on its keys (Gemini's own spelling): try every form
	// with that prefix too.
	for _, c := range append([]string{}, candidates...) {
		candidates = append(candidates, "models/"+strings.TrimPrefix(c, "models/"))
	}
	for _, c := range candidates {
		if w := windows[c]; w > 0 {
			return w
		}
	}
	return 0
}

// Provider returns the provider this agent is bound to, or nil.
func (a *Agent) Provider() *Provider {
	if a == nil || a.ProviderID == nil {
		return nil
	}
	return GetProvider(*a.ProviderID)
}
