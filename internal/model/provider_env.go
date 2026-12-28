package model

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// ProtocolEnv names the environment variables one backend reads for a given
// wire protocol.
//
// BaseURL/APIKey/AuthToken are the canonical trio: most CLIs accept a base URL
// override plus either an x-api-key style key or a Bearer token. Leaving a
// field empty means that backend does not read such a variable.
type ProtocolEnv struct {
	BaseURL   string
	APIKey    string
	AuthToken string
	// Extra is injected verbatim (name → value) for backends that need an
	// additional switch to honor the override.
	Extra map[string]string
}

// ProviderEnvSpec is how one backend receives a provider.
//
// ConfigOnly backends cannot be redirected by environment variables alone: the
// endpoint lives in a CLI config file, and only the secret is passed through
// the environment (the file references the variable). Those backends are
// handled by the config-file writer; BuildProviderEnv still returns the secret
// so the spawned process can resolve it.
type ProviderEnvSpec struct {
	Anthropic *ProtocolEnv
	OpenAI    *ProtocolEnv
	Gemini    *ProtocolEnv

	// KeyOnly is the variable a backend reads when it accepts credentials but
	// no endpoint override (cursor, commandcode, ...).
	KeyOnly string

	// ConfigOnly marks backends whose endpoint is written to a config file.
	ConfigOnly bool
	// ConfigProtocols lists the protocols a ConfigOnly backend's file format
	// can express (e.g. codex understands OpenAI wire APIs only).
	ConfigProtocols []string
	// ConfigFileTarget is the config file this backend reads its provider from,
	// relative to the user's home (".codex/config.toml"), or "" when it declares
	// none.
	//
	// Declared here rather than in a switch in model.ProviderConfigPaths so a
	// new config-file backend only edits its own registration: the mapping used
	// to live there behind `if backendID == "codex"`, which meant a second such
	// backend got a nil path list and had its binding silently do nothing.
	ConfigFileTarget string
	// ConfigFileApply writes the provider into that file, and ConfigFileRestore
	// puts the user's own settings back.
	//
	// Two hooks rather than one because restoring is not the inverse of a fresh
	// write: these backends EDIT a file the user (and possibly another tool)
	// already owns, so undoing our change needs its own record of what was
	// there. The shared layer owns the lock, the file write and the sequencing;
	// the format and the bookkeeping are the backend's, because only it knows
	// what its own file means.
	//
	// A backend that declares ConfigOnly but no applier cannot be given a
	// provider: the writer refuses instead of reporting success on a file it
	// never touched.
	ConfigFileApply   func(p *Provider) error
	ConfigFileRestore func() error

	// ConfigDirEnv names the environment variable that relocates this backend's
	// whole config directory (Kimi Code's KIMI_CODE_HOME, pi's PI_CODING_AGENT_DIR,
	// codebuddy's CODEBUDDY_CONFIG_DIR).
	//
	// A relocatable directory is strictly better than editing the user's own
	// file (ConfigOnly): each agent gets a private copy, so two agents of the
	// same backend can point at different providers, and nothing outside
	// ClawBench's data directory is ever modified.
	ConfigDirEnv string
	// ConfigDirFile is the file (relative to that directory) ClawBench owns.
	// Every other entry in the directory is symlinked back to the user's own
	// config dir, so their login state, skills and history stay visible.
	ConfigDirFile string
	// ConfigDirDeclaresModels marks backends whose config file has to LIST the
	// models: the CLI resolves an id against that declaration, so a provider
	// block with no models is invisible.
	//
	// Deliberately a per-backend flag rather than implied by ConfigDirFile:
	// claude's settings.json carries only an endpoint and a credential, and the
	// model is chosen per session, so requiring a list there would refuse a
	// provider that works fine.
	ConfigDirDeclaresModels bool
	// ConfigDirProtocols lists the protocols this backend's config file can
	// express. Empty means "same as ConfigProtocols".
	ConfigDirProtocols []string
	// ConfigDirProviderID is the provider key ClawBench registers inside the
	// file. Backends that address a model as "<provider>/<model>" (pi) also use
	// it as the picker prefix; see ConfigDirAddressPrefix.
	ConfigDirProviderID string
	// ConfigDirAddressPrefix marks backends that resolve a model id as
	// "<providerID>/<model>" instead of taking the bare id. The picker must
	// hand out the prefixed form, exactly like opencode's InlineConfigProviderIDs.
	ConfigDirAddressPrefix bool
	// ConfigDirSecretInFile marks backends whose config file has no
	// environment-variable reference syntax, so the API key must be written to
	// disk in clear text. The file is 0600 inside ClawBench's data directory,
	// which is where the key already lives in the database.
	ConfigDirSecretInFile bool
	// UserConfigDir is the path of the backend's own config directory,
	// relative to the user's home, that ClawBench symlinks the per-agent copy
	// back to (".kimi-code", ".pi/agent", ".codebuddy", ".claude").
	//
	// Declared here rather than in a switch in internal/service so that a new
	// relocatable backend only edits its own registration: the service layer
	// used to keep this mapping, which meant forgetting it produced a silent
	// "no symlinks" directory and a login-less CLI.
	//
	// Empty means the backend's config dir is not under the user's home; in that
	// case the per-agent directory is created empty and nothing is linked.
	UserConfigDir string
	// ConfigDirRender renders the file ClawBench owns inside that directory
	// from the bound provider.
	//
	// The format is the CLI's own, so it belongs beside the backend that reads
	// it. A backend that declares ConfigDirEnv/ConfigDirFile but no renderer
	// cannot be given a provider: the writer refuses instead of leaving a file
	// the CLI would misread.
	ConfigDirRender func(p *Provider) ([]byte, error)

	// OwnServiceEnv names the variable a config-directory backend reads
	// when a provider carries NO endpoint. Such a provider means the backend's
	// own official service (a CodeBuddy account token, say): the config file
	// cannot express it because it needs a URL per model, so the config-directory
	// writer is skipped and the credential goes in through the environment.
	//
	// Empty means the backend has no such mode and a provider without an endpoint
	// keeps going down its normal path.
	OwnServiceEnv string
	// OwnServiceExtra is injected verbatim alongside OwnServiceEnv, for
	// the fixed switches that mode needs (CodeBuddy's cloudhosted deployment).
	// OwnServiceEditionEnv, when set, overrides the matching entry.
	OwnServiceExtra map[string]string
	// OwnServiceEditionEnv names the variable that selects WHICH edition of the
	// backend's own service to talk to. A provider's Deployment overrides the
	// default in OwnServiceExtra; empty Deployment keeps the default.
	OwnServiceEditionEnv string
	// OwnServiceDeployments lists the editions of the backend's own service a
	// provider may choose, in display order. "" is the default hosted edition.
	//
	// This is display metadata for the account form: the VALUES are the
	// backend's own (CodeBuddy's internal / ioa / cloudhosted / selfhosted) and
	// the wire switch is OwnServiceEditionEnv. Declaring the list here means a
	// second backend with editions does not have to edit a Vue file, and the
	// form renders whatever the backend declares instead of naming one.
	OwnServiceDeployments []string
	// OwnServiceEndpoint marks backends whose own service address is defined by
	// the customer (CodeBuddy's dedicated / self-hosted editions). Only then may
	// a private provider carry a BaseURL — the address is handed to the CLI by
	// the spawn path, since the environment has no variable for it.
	OwnServiceEndpoint bool

	// InlineConfigEnv names an environment variable that takes config CONTENT	// (not a path). It exists for backends that validate a model id against
	// their own provider catalog before sending anything: the endpoint
	// variables above redirect where requests go, but they do not ADD models to
	// that catalog, so a provider model outside it is rejected (opencode:
	// "model not found") before the request ever reaches the endpoint. Declaring
	// the provider's models in the config content is what makes them real.
	InlineConfigEnv string
	// InlineConfigProviderIDs maps a wire protocol to the config provider id
	// this backend registers the models under (opencode: "clawbench-openai" /
	// "clawbench-anthropic"). Required whenever InlineConfigEnv is set; a
	// protocol absent here is left undeclared rather than guessed.
	//
	// A dedicated id, NOT the backend's built-in one, because the backend
	// addresses a declared model as "<provider>/<declared key>" — reusing the
	// built-in id would make a curated id that already carries that prefix
	// addressable only as "openai/openai/…". With our own id the prefix is
	// unambiguous: "<our id>/<curated id verbatim>".
	InlineConfigProviderIDs map[string]string

	// InProcess marks a backend that calls the provider endpoint from THIS
	// process (the built-in agent) instead of handing credentials to a spawned
	// CLI.
	//
	// It changes one thing: an auth mode is never wrong, because no credential
	// variable has to exist. Every other check still applies — the protocol
	// list is what makes the agent bindable in the first place.
	InProcess bool

	// ModelEnv names the variable that carries the model id this process must
	// use at STARTUP. It exists for backends that resolve the model before a
	// session exists, so the picker's per-session choice cannot reach them:
	//
	//   - qwen's OpenAI auth refuses session/new ("configure a model first")
	//     unless OPENAI_MODEL is set, and the request keeps that id — a static
	//     name would make every agent ask for a model the endpoint may not serve.
	//   - copilot's BYOK refuses to start without COPILOT_PROVIDER_MODEL_ID.
	//
	// The value is the agent's pinned model when it comes from the provider,
	// else the provider's DefaultModel. It is a process-level default, not a
	// substitute for session-level switching: a backend that also advertises
	// models over ACP still lets the session override it.
	ModelEnv string
}

// providerEnvRegistry is the single place that knows which environment
// variables each backend honors. Entries are registered by the backend plugins
// (BackendPlugin.ProviderEnv) at init; model cannot import them, so the data
// travels through RegisterProviderEnvSpec.
//
// Every registered backend must have an entry (the coverage test in
// internal/ai/backends enforces both directions), and an entry with no
// protocols and no KeyOnly means "this backend cannot take a provider".
//
// Evidence for each row is recorded in docs/spec/features/model-providers.md;
// do not add a guess — an unverified variable silently does nothing, which is
// exactly the failure mode this registry exists to avoid.
var (
	providerEnvMu       sync.RWMutex
	providerEnvRegistry = map[string]ProviderEnvSpec{
		// User-defined ACP agents all share one backend id and cannot take a
		// provider override: the endpoint belongs to whatever the agent's own
		// CLI is configured with. No plugin owns this id (custom agents are
		// created at runtime), so its entry stays here.
		"custom-acp": {},
	}
)

// RegisterProviderEnvSpec records how a backend receives a provider. Called by
// the backend registry for every plugin that declares ProviderEnv.
func RegisterProviderEnvSpec(backendID string, spec ProviderEnvSpec) {
	providerEnvMu.Lock()
	defer providerEnvMu.Unlock()
	providerEnvRegistry[backendID] = spec
}

// providerEnvSpec returns the registered spec for a backend.
func providerEnvSpec(backendID string) (ProviderEnvSpec, bool) {
	providerEnvMu.RLock()
	defer providerEnvMu.RUnlock()
	spec, ok := providerEnvRegistry[backendID]
	return spec, ok
}

// providerEnvSpecs returns a snapshot of every registered spec, for the few
// callers that need to iterate (protocol-wide checks, coverage tests).
func providerEnvSpecs() []ProviderEnvSpec {
	providerEnvMu.RLock()
	defer providerEnvMu.RUnlock()
	out := make([]ProviderEnvSpec, 0, len(providerEnvRegistry))
	for _, spec := range providerEnvRegistry {
		out = append(out, spec)
	}
	return out
}

// ConfigFileBackends lists the backends that declare a config FILE (as opposed
// to a config directory), in no particular order.
//
// Callers use it to reconcile every such backend without naming one: a restart
// must undo a stale provider block for every config-file backend, not only the
// one that happens to be hard-coded at the call site.
func ConfigFileBackends() []string {
	providerEnvMu.RLock()
	defer providerEnvMu.RUnlock()
	var out []string
	for id, spec := range providerEnvRegistry {
		if spec.ConfigOnly && spec.ConfigFileTarget != "" {
			out = append(out, id)
		}
	}
	return out
}

// ProtoEnv builds one protocol row. Exported because each backend's plugin
// declares its own row, and using a constructor keeps the declarations free of
// field assignments that credential scanners mistake for secrets (the strings
// are environment variable NAMES, never keys).
func ProtoEnv(baseURL, apiKey, authToken string) *ProtocolEnv {
	return &ProtocolEnv{BaseURL: baseURL, APIKey: apiKey, AuthToken: authToken}
}

// ProviderEnvBackends lists every backend that has a provider-env entry. Used
// by the coverage test to keep the registry and the backend registry in sync.
func ProviderEnvBackends() []string {
	providerEnvMu.RLock()
	defer providerEnvMu.RUnlock()
	out := make([]string, 0, len(providerEnvRegistry))
	for id := range providerEnvRegistry {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// HasProviderEnvEntry reports whether backendID is classified at all. An entry
// with no protocols still counts: it records the deliberate "cannot take a
// provider" decision instead of leaving the backend unclassified.
func HasProviderEnvEntry(backendID string) bool {
	_, ok := providerEnvSpec(backendID)
	return ok
}

// ProviderEnvSupported reports whether the backend can receive a provider with
// this protocol (an empty protocol asks "any protocol at all").
func ProviderEnvSupported(backendID, protocol string) bool {
	spec, ok := providerEnvSpec(backendID)
	if !ok {
		return false
	}
	if protocol == "" {
		return spec.any()
	}
	if spec.supportsProtocol(protocol) {
		return true
	}
	// A key-only backend accepts any provider that carries no endpoint: the
	// protocol is irrelevant when all we do is pass the credential through.
	return spec.KeyOnly != "" && !spec.ConfigOnly
}

// BackendIsKeyOnly reports whether the backend consumes only a credential:
// it has no endpoint slot at all, so a provider bound to it must carry no
// base_url (see BuildProviderEnv).
func BackendIsKeyOnly(backendID string) bool {
	spec, ok := providerEnvSpec(backendID)
	return ok && spec.KeyOnly != "" && !spec.ConfigOnly
}

// ProviderEnvSupportedProvider mirrors BuildProviderEnv's decision for a whole
// provider row.
//
// ProviderEnvSupported only knows the protocol, so for a key-only backend it
// answers "yes" even when the provider carries an endpoint — the binding is
// accepted, then every turn fails with "backend X does not support the Y
// protocol" because BuildProviderEnv takes the key-only branch only when the
// endpoint is empty. Callers that hold the row must use this instead.
func ProviderEnvSupportedProvider(backendID string, p *Provider) bool {
	if p == nil {
		return false
	}
	spec, ok := providerEnvSpec(backendID)
	if !ok {
		return false
	}
	// An own-service credential belongs to exactly one backend. Binding it
	// elsewhere would look fine and fail on the first turn (a rejected token),
	// so it is refused here.
	if p.Protocol == ProviderProtocolPrivate && p.Backend != "" && p.Backend != backendID {
		return false
	}
	// A vendor token is the same story from the other side: it was issued for
	// that backend's service, so a different backend can only use it as a plain
	// key against an endpoint it was never meant for.
	if p.Kind == ProviderKindOfficial && p.Backend != "" && p.Backend != backendID {
		return false
	}
	// An own-service provider carrying an address only makes sense where the
	// backend can actually use one. Everywhere else the address would be
	// dropped and the request would still go to the default host.
	if p.Protocol == ProviderProtocolPrivate && p.BaseURL != "" && !spec.OwnServiceEndpoint {
		return false
	}
	if spec.supportsProtocol(p.Protocol) {
		return true
	}
	return spec.KeyOnly != "" && !spec.ConfigOnly && p.BaseURL == ""
}

// ProviderConfigDirModelsError explains why backendID cannot take this provider
// row, or returns nil when it can.
//
// A config-directory backend's file has to DECLARE the models: the CLI resolves
// an id against that declaration, so a provider block with no models is
// invisible and every turn fails at spawn. The write path already refuses such a
// row (applyProviderConfigDir), but that refusal lands at bind time as a bare
// 500 "InternalError" — the user gets no idea that the provider is simply
// missing its model list. Checking here names the actual problem while the user
// is still on the form that can fix it.
//
// The predicate mirrors providerModelIDs exactly: the curated list, falling back
// to the default model. Anything the writer accepts must pass here, or a
// provider that writes fine would be rejected by the binding.
func ProviderConfigDirModelsError(backendID string, p *Provider) error {
	if p == nil || !ProviderConfigDirDeclaresModels(backendID) {
		return nil
	}
	// A credential-only provider never reaches the config file, so its model
	// list is not required (and would be meaningless: the backend's own service
	// publishes the models).
	if ProviderOwnServiceMode(backendID, p) {
		return nil
	}
	for _, id := range p.Models {
		if strings.TrimSpace(id) != "" {
			return nil
		}
	}
	if strings.TrimSpace(p.DefaultModel) != "" {
		return nil
	}
	return fmt.Errorf("backend %q needs the provider to declare at least one model", backendID)
}

// ProviderAuthModeError explains why backendID cannot express the provider's
// auth mode, or returns nil when it can.
//
// This is the bind-time counterpart of keyEnvVar: an auth mode the backend has
// no variable for used to be accepted at every entry point (create, edit,
// bind) and only failed on the first turn, with nothing pointing at the auth
// mode as the cause. Key-only and config-file backends take the credential (or
// the config file) and never read an auth mode, so no mode can be wrong there.
func ProviderAuthModeError(backendID, protocol, authMode string) error {
	spec, ok := providerEnvSpec(backendID)
	if !ok {
		return fmt.Errorf("backend %q does not support model providers", backendID)
	}
	pe := protocolEnvFor(spec, protocol)
	if pe == nil {
		if spec.ConfigOnly || spec.KeyOnly != "" || spec.supportsConfigDirProtocol(protocol) {
			return nil
		}
		return fmt.Errorf("backend %q does not support the %s protocol", backendID, protocol)
	}
	// An in-process backend reads the credential from the database and calls
	// the endpoint itself: there is no variable to match an auth mode against,
	// and every mode it can express is one the HTTP client can send.
	if spec.InProcess {
		return nil
	}
	if authModeFits(pe, authMode) {
		return nil
	}
	switch authMode {
	case ProviderAuthBearer:
		return fmt.Errorf("backend %q does not support Bearer auth for the %s protocol", backendID, protocol)
	case ProviderAuthAPIKey:
		return fmt.Errorf("backend %q does not support x-api-key auth for the %s protocol", backendID, protocol)
	default:
		return fmt.Errorf("backend %q has no credential variable for the %s protocol", backendID, protocol)
	}
}

// ProtocolSupportsAuthMode reports whether ANY backend that reads an auth mode
// can express it for the protocol.
//
// A provider row is not tied to a backend, so create/update cannot check one.
// This answers the only question they can: whether the pair is dead everywhere.
// Config-file and key-only backends are skipped because they ignore the auth
// mode — they neither prove nor disprove that the pair works.
func ProtocolSupportsAuthMode(protocol, authMode string) bool {
	for _, spec := range providerEnvSpecs() {
		pe := protocolEnvFor(spec, protocol)
		if pe != nil && authModeFits(pe, authMode) {
			return true
		}
	}
	return false
}

// authModeFits mirrors keyEnvVar's choice without building the message: it is
// the single predicate behind both the bind-time error and the protocol-level
// check, so the two can never disagree.
func authModeFits(pe *ProtocolEnv, authMode string) bool {
	switch authMode {
	case ProviderAuthBearer:
		return pe.AuthToken != ""
	case ProviderAuthAPIKey:
		return pe.APIKey != ""
	default:
		return pe.APIKey != "" || pe.AuthToken != ""
	}
}

// any reports whether the spec can take a provider at all.
func (s ProviderEnvSpec) any() bool {
	return s.Anthropic != nil || s.OpenAI != nil || s.Gemini != nil || s.KeyOnly != "" || s.ConfigOnly
}

// supportsProtocol reports whether the spec has a slot for the protocol.
// Config-file protocols are checked first: a ConfigOnly backend has no
// ProtocolEnv entry, but its file format still expresses a protocol.
func (s ProviderEnvSpec) supportsProtocol(protocol string) bool {
	// The private protocol is not a wire protocol: only backends that declare
	// their own official service (OwnServiceEnv) can take it.
	if protocol == ProviderProtocolPrivate {
		return s.OwnServiceEnv != ""
	}
	for _, p := range s.ConfigProtocols {
		if p == protocol {
			return true
		}
	}
	for _, p := range s.configDirProtocols() {
		if p == protocol {
			return true
		}
	}
	switch protocol {
	case ProviderProtocolAnthropic:
		return s.Anthropic != nil
	case ProviderProtocolOpenAI:
		return s.OpenAI != nil
	case ProviderProtocolGemini:
		return s.Gemini != nil
	}
	return false
}

// configDirProtocols is ConfigDirProtocols with its documented default applied.
func (s ProviderEnvSpec) configDirProtocols() []string {
	if s.ConfigDirEnv == "" || s.ConfigDirFile == "" {
		return nil
	}
	if len(s.ConfigDirProtocols) > 0 {
		return s.ConfigDirProtocols
	}
	return s.ConfigProtocols
}

// supportsConfigDirProtocol reports whether the backend's config-dir file format
// can express the protocol.
func (s ProviderEnvSpec) supportsConfigDirProtocol(protocol string) bool {
	for _, p := range s.configDirProtocols() {
		if p == protocol {
			return true
		}
	}
	return false
}

// ProviderUsesConfigFile reports whether the backend receives its endpoint
// through a config file rather than environment variables. Those bindings need
// an explicit user confirmation because they modify files outside ClawBench.
func ProviderUsesConfigFile(backendID string) bool {
	spec, ok := providerEnvSpec(backendID)
	return ok && spec.ConfigOnly
}

// ProviderUsesConfigDir reports whether the backend can be given a private
// config DIRECTORY per agent.
//
// This is the stronger form of ProviderUsesConfigFile: instead of editing the
// user's own file (a single global one, so two agents cannot disagree), the
// whole directory is relocated into ClawBench's data dir, so every agent owns
// its own copy and the user's file is never touched.
func ProviderUsesConfigDir(backendID string) bool {
	spec, ok := providerEnvSpec(backendID)
	return ok && spec.ConfigDirEnv != "" && spec.ConfigDirFile != ""
}

// ProviderSupportsOwnService reports whether backendID declares an own service,
// i.e. whether a private-protocol provider may name it as its owner.
func ProviderSupportsOwnService(backendID string) bool {
	spec, ok := providerEnvSpec(backendID)
	return ok && spec.OwnServiceEnv != ""
}

// ProviderSupportsDeployment reports whether backendID's own service has more
// than one edition to choose from (CodeBuddy's China / iOA / dedicated /
// self-hosted variants).
func ProviderSupportsDeployment(backendID string) bool {
	spec, ok := providerEnvSpec(backendID)
	return ok && spec.OwnServiceEditionEnv != ""
}

// ProviderDeploymentOption is one edition a backend's own service offers, in
// the form the settings UI renders. NeedsEndpoint comes from the shared rule
// (DeploymentNeedsEndpoint) so the client does not repeat it.
type ProviderDeploymentOption struct {
	Value         string `json:"value"`
	NeedsEndpoint bool   `json:"needs_endpoint"`
}

// ProviderDeployments returns the editions backendID declares, in display
// order, or nil when it has no edition concept.
//
// The list is meaningless without the wire switch, so a spec that lists
// editions but declares no OwnServiceEditionEnv is treated as having none: a
// picker whose choice never reaches the process is worse than no picker.
func ProviderDeployments(backendID string) []ProviderDeploymentOption {
	spec, ok := providerEnvSpec(backendID)
	if !ok || spec.OwnServiceEditionEnv == "" || len(spec.OwnServiceDeployments) == 0 {
		return nil
	}
	out := make([]ProviderDeploymentOption, 0, len(spec.OwnServiceDeployments))
	for _, v := range spec.OwnServiceDeployments {
		out = append(out, ProviderDeploymentOption{Value: v, NeedsEndpoint: DeploymentNeedsEndpoint(v)})
	}
	return out
}

// ProviderOwnServiceMode reports whether this provider means the backend's own
// official service: the private protocol, for a backend that declares
// OwnServiceEnv. That mode bypasses the config-directory writer (whose file
// format needs an endpoint per model) and injects the credential, plus the
// backend's fixed switches, through the environment.
//
// A provider with a real protocol is never own-service, even on such a backend:
// it is a normal custom-endpoint binding and keeps going through the config file.
func ProviderOwnServiceMode(backendID string, p *Provider) bool {
	if p == nil || p.Protocol != ProviderProtocolPrivate {
		return false
	}
	spec, ok := providerEnvSpec(backendID)
	return ok && spec.OwnServiceEnv != ""
}

// ProviderNeedsConfigWrite reports whether binding a provider to this backend
// modifies a file on disk. Callers use it to ask for consent and to know
// whether a binding needs the reconcile pass.
func ProviderNeedsConfigWrite(backendID string) bool {
	return ProviderUsesConfigFile(backendID) || ProviderUsesConfigDir(backendID)
}

// ProviderConfigDirEnv returns the variable that relocates the backend's config
// directory, or "" when the backend has no such switch.
func ProviderConfigDirEnv(backendID string) string {
	spec, ok := providerEnvSpec(backendID)
	if !ok {
		return ""
	}
	return spec.ConfigDirEnv
}

// ProviderConfigDirFile returns the file ClawBench owns inside that directory.
func ProviderConfigDirFile(backendID string) string {
	spec, ok := providerEnvSpec(backendID)
	if !ok {
		return ""
	}
	return spec.ConfigDirFile
}

// ProviderConfigFileHooks returns the backend's config-FILE writer and restorer.
//
// (nil, nil) means the backend declares no such hooks — either it does not use a
// config file at all, or it declares one without a writer, which the caller must
// treat as an error rather than a no-op: a binding persisted on top of a file
// nobody wrote is a binding the CLI never learns about.
func ProviderConfigFileHooks(backendID string) (apply func(p *Provider) error, restore func() error) {
	spec, ok := providerEnvSpec(backendID)
	if !ok {
		return nil, nil
	}
	return spec.ConfigFileApply, spec.ConfigFileRestore
}

// ProviderConfigSecretInFile reports whether the backend's config file forces
// the API key to be written in clear text (no ${ENV} reference syntax).
func ProviderConfigSecretInFile(backendID string) bool {
	spec, ok := providerEnvSpec(backendID)
	return ok && spec.ConfigDirSecretInFile
}

// ProviderConfigDirDeclaresModels reports whether the backend's config file has
// to list the models it serves. See ConfigDirDeclaresModels.
func ProviderConfigDirDeclaresModels(backendID string) bool {
	spec, ok := providerEnvSpec(backendID)
	return ok && ProviderUsesConfigDir(backendID) && spec.ConfigDirDeclaresModels
}

// ProviderConfigProviderID returns the provider key ClawBench registers inside
// a config-directory backend's file.
func ProviderConfigProviderID(backendID string) string {
	spec, ok := providerEnvSpec(backendID)
	if !ok || spec.ConfigDirProviderID == "" {
		return "clawbench"
	}
	return spec.ConfigDirProviderID
}

// ProviderUserConfigDir returns the backend's own config directory relative to
// the user's home (".kimi-code", ".claude", …), or "" when it declares none.
//
// The caller joins it onto the home directory; keeping it relative is what lets
// tests point $HOME at a temp dir.
func ProviderUserConfigDir(backendID string) string {
	spec, ok := providerEnvSpec(backendID)
	if !ok {
		return ""
	}
	return spec.UserConfigDir
}

// ProviderHasConfigDirRenderer reports whether the backend can render the file
// ClawBench owns inside its config directory. A backend with a relocatable
// directory but no renderer cannot take a provider at all.
func ProviderHasConfigDirRenderer(backendID string) bool {
	spec, ok := providerEnvSpec(backendID)
	return ok && spec.ConfigDirRender != nil
}

// ProviderRenderConfigDirFile produces the content of the file ClawBench owns
// inside the backend's config directory. Returns an error when the backend
// declares no renderer or the provider cannot be expressed in its format.
func ProviderRenderConfigDirFile(backendID string, p *Provider) ([]byte, error) {
	spec, ok := providerEnvSpec(backendID)
	if !ok || spec.ConfigDirRender == nil {
		return nil, fmt.Errorf("backend %q has no config-dir writer", backendID)
	}
	return spec.ConfigDirRender(p)
}

// ProviderConfigDisplayPath is the path shown in the consent dialog: the
// per-agent file for a config-directory backend, or the shared file list for a
// config-file backend.
//
// Computed here rather than in the handler because the model already owns the
// directory layout decision; the client must not have to rebuild it.
func ProviderConfigDisplayPath(backendID, agentID string) string {
	if ProviderUsesConfigDir(backendID) {
		return filepath.Join(DataDir, "providers", "agents", agentID, ProviderConfigDirFile(backendID))
	}
	if ProviderUsesConfigFile(backendID) {
		paths := ProviderConfigPaths(backendID)
		return strings.Join(paths, ", ")
	}
	return ""
}

// ProviderConfigPaths lists the files a config-file backend needs ClawBench to
// modify. An empty list means the backend needs no file consent.
//
// Kept in the model layer so both the handler and the display path agree on the
// layout.
func ProviderConfigPaths(backendID string) []string {
	spec, ok := providerEnvSpec(backendID)
	if !ok || !spec.ConfigOnly || spec.ConfigFileTarget == "" {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	return []string{filepath.Join(home, spec.ConfigFileTarget)}
}

// SupportedProtocols lists the protocols a backend can be pointed at. An empty
// list means the backend cannot take a provider (only a bare key at most).
func SupportedProtocols(backendID string) []string {
	spec, ok := providerEnvSpec(backendID)
	if !ok {
		return nil
	}
	var out []string
	if spec.Anthropic != nil {
		out = append(out, ProviderProtocolAnthropic)
	}
	if spec.OpenAI != nil {
		out = append(out, ProviderProtocolOpenAI)
	}
	if spec.Gemini != nil {
		out = append(out, ProviderProtocolGemini)
	}
	out = append(out, spec.ConfigProtocols...)
	// Config-directory backends express protocols through their file even when
	// they have no environment-variable slot for them (kimi's anthropic type).
	// Without this the picker hides a protocol the backend can actually run.
	out = append(out, spec.configDirProtocols()...)
	// The private protocol belongs to backends with their own official service
	// (CodeBuddy's account token); other backends must not offer it.
	if spec.OwnServiceEnv != "" {
		out = append(out, ProviderProtocolPrivate)
	}
	return dedupeSorted(out)
}

// BackendSupportsCustomProvider reports whether a provider with an address and
// a key can be bound (a custom provider). A private-only backend (cursor,
// commandcode, kiro, trae) does not qualify: its address is fixed, and its
// credential is the official-token source instead. The built-in agent counts
// because it calls the endpoint itself.
func BackendSupportsCustomProvider(backendID string) bool {
	for _, p := range SupportedProtocols(backendID) {
		if p != ProviderProtocolPrivate {
			return true
		}
	}
	spec := FindSpecByBackend(backendID)
	return spec != nil && spec.Builtin
}

// ProviderMethods lists the delivery channels this backend declares, in a
// stable order: env, config-dir, config-file, inline-config, own-service,
// in-process.
//
// This is the taxonomy a reader used to have to reconstruct by noticing which
// ProviderEnvSpec fields were non-empty. An entry means "a bound provider can
// reach the spawned process this way"; a backend may declare several.
//
// An empty result means no provider can reach it (openclaw: the provider
// belongs to its Gateway; qoder: no channel exists).
func ProviderMethods(backendID string) []string {
	spec, ok := providerEnvSpec(backendID)
	if !ok {
		return nil
	}
	var out []string
	if spec.Anthropic.anyVar() || spec.OpenAI.anyVar() || spec.Gemini.anyVar() {
		out = append(out, ProviderMethodEnv)
	}
	if spec.ConfigDirEnv != "" && spec.ConfigDirFile != "" {
		out = append(out, ProviderMethodConfigDir)
	}
	if spec.ConfigOnly {
		out = append(out, ProviderMethodConfigFile)
	}
	if spec.InlineConfigEnv != "" {
		out = append(out, ProviderMethodInlineConfig)
	}
	if spec.OwnServiceEnv != "" {
		out = append(out, ProviderMethodOwnService)
	}
	if spec.InProcess {
		out = append(out, ProviderMethodInProcess)
	}
	return out
}

// anyVar reports whether this protocol row names at least one variable. A row
// with no variable names is not an env channel: the built-in agent declares
// both protocols that way because it calls the endpoint itself.
func (pe *ProtocolEnv) anyVar() bool {
	return pe != nil && (pe.BaseURL != "" || pe.APIKey != "" || pe.AuthToken != "")
}

// dedupeSorted sorts and removes duplicates, so a protocol declared by both an
// env slot and the config-dir file is listed once.
func dedupeSorted(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	sort.Strings(in)
	out := in[:0]
	var last string
	for i, v := range in {
		if i > 0 && v == last {
			continue
		}
		last = v
		out = append(out, v)
	}
	return out
}

// BuildProviderEnv renders the environment entries for one backend/provider
// pair. A nil provider means "no injection".
//
// An unsupported backend or protocol returns an error rather than an empty
// slice: silently starting the process with its own credentials would look like
// the provider was applied while every request still went to the old endpoint.
//
// pinnedModel is the model the agent may actually run (its preference). Some
// backends only accept ids their own catalog declares, and the provider's list
// is the set the endpoint serves — so a pinned id outside that list must be
// declared too, or the user can save it and still fail every turn. Empty means
// "no pin"; the provider's whole list is declared either way.
func BuildProviderEnv(backendID string, p *Provider, pinnedModel string) ([]string, error) {
	if p == nil {
		return nil, nil
	}
	spec, ok := providerEnvSpec(backendID)
	if !ok {
		return nil, fmt.Errorf("backend %q does not support model providers", backendID)
	}
	// An in-process backend (the built-in agent) reads the credential from the
	// database and calls the endpoint itself. There is no spawned process to
	// hand variables to, so the environment is empty by construction — NOT a
	// silently-dropped binding: the caller passes the provider object straight
	// to the HTTP client.
	if spec.InProcess {
		return nil, nil
	}
	if p.APIKey == "" {
		return nil, fmt.Errorf("provider %q has no API key", p.Name)
	}
	if env, handled, err := credentialOnlyEnv(backendID, spec, p, pinnedModel); handled || err != nil {
		return env, err
	}

	pe := protocolEnvFor(spec, p.Protocol)
	if pe == nil {
		return nil, fmt.Errorf("backend %q does not support the %s protocol", backendID, p.Protocol)
	}
	keyVar, err := keyEnvVar(backendID, pe, p)
	if err != nil {
		return nil, err
	}
	if p.BaseURL == "" {
		return withModelEnv(spec, p, pinnedModel,
			withInlineConfig(spec, p, pinnedModel, []string{keyVar + "=" + p.APIKey})), nil
	}
	env := make([]string, 0, 3+len(pe.Extra))
	env = append(env, pe.BaseURL+"="+p.BaseURL, keyVar+"="+p.APIKey)
	for name, value := range pe.Extra {
		env = append(env, name+"="+value)
	}
	sort.Strings(env)
	return withModelEnv(spec, p, pinnedModel, withInlineConfig(spec, p, pinnedModel, env)), nil
}

// credentialOnlyEnv renders the two paths that carry a credential WITHOUT a
// protocol endpoint, and reports whether one of them applied:
//
//   - own service (CodeBuddy's account token): the request goes to the
//     backend's own endpoint, so the protocol is irrelevant;
//   - key-only / config-only: the CLI reads its credential from a file or a
//     single variable and has no endpoint slot at all.
//
// handled=false means the caller must continue down the protocol path.
func credentialOnlyEnv(backendID string, spec ProviderEnvSpec, p *Provider, pinnedModel string) ([]string, bool, error) {
	if ProviderOwnServiceMode(backendID, p) {
		env, err := ownServiceEnv(backendID, spec, p)
		if err != nil {
			return nil, true, err
		}
		return withModelEnv(spec, p, pinnedModel, env), true, nil
	}
	if spec.ConfigOnly || (spec.KeyOnly != "" && p.BaseURL == "" && protocolEnvFor(spec, p.Protocol) == nil) {
		env, err := keyOnlyEnv(backendID, spec, p)
		if err != nil {
			return nil, true, err
		}
		return withModelEnv(spec, p, pinnedModel, env), true, nil
	}
	return nil, false, nil
}

// withModelEnv appends the startup model variable for backends that resolve the
// model before any session exists (see ProviderEnvSpec.ModelEnv).
//
// The pinned model wins only when THIS provider serves it. The pin comes from
// the agent's preference, which can outlive the provider it was chosen under
// (rebinding the agent to another endpoint leaves the old id behind), and
// handing that id to a process-level variable makes every turn fail against the
// new endpoint instead of falling back to a model it does serve. Otherwise the
// provider's own default is used. Both empty means "the provider declares no
// model", and nothing is appended — the backend then fails its own startup check
// with a message about the missing model, which is more useful than naming a
// model the endpoint never served.
func withModelEnv(spec ProviderEnvSpec, p *Provider, pinnedModel string, env []string) []string {
	if spec.ModelEnv == "" {
		return env
	}
	modelID := p.DefaultModel
	if pinnedModel != "" && containsString(p.Models, pinnedModel) {
		modelID = pinnedModel
	}
	if modelID == "" {
		return env
	}
	return append(env, spec.ModelEnv+"="+modelID)
}

// ownServiceEnv renders the environment for an own-service provider: the
// backend's credential variable plus its switches, with the provider's chosen
// edition overriding the backend's default.
//
// The service address (the enterprise editions' domain) is deliberately NOT
// part of this: no backend declares an environment variable for it, so the
// spawn path hands it to the CLI. A backend that cannot do that refuses the row
// here rather than silently dropping the address.
func ownServiceEnv(backendID string, spec ProviderEnvSpec, p *Provider) ([]string, error) {
	if p.Backend != "" && p.Backend != backendID {
		return nil, fmt.Errorf("provider %q belongs to backend %q, not %q", p.Name, p.Backend, backendID)
	}
	if p.BaseURL != "" && !spec.OwnServiceEndpoint {
		return nil, fmt.Errorf("backend %q cannot point its own service at %q", backendID, p.BaseURL)
	}
	switches := make(map[string]string, len(spec.OwnServiceExtra)+1)
	for name, value := range spec.OwnServiceExtra {
		switches[name] = value
	}
	if spec.OwnServiceEditionEnv != "" && p.Deployment != "" {
		switches[spec.OwnServiceEditionEnv] = p.Deployment
	}
	env := make([]string, 0, 1+len(switches))
	env = append(env, spec.OwnServiceEnv+"="+p.APIKey)
	for name, value := range switches {
		env = append(env, name+"="+value)
	}
	sort.Strings(env)
	return env, nil
}

// withInlineConfig appends the backend's inline config-content variable when the
// spec declares one and there is at least one model to declare.
//
// The models are declared under the config provider id for the protocol (see
// InlineConfigProviderIDs), with the endpoint and credential taken from the SAME
// environment variables the spawn already sets. That indirection is deliberate:
// the secret is never written into the content, so it cannot leak through a
// process listing, and the endpoint stays a single source of truth.
//
// Declared set = the provider's curated list plus pinnedModel when it is not in
// that list. The pin is accepted by PATCH on purpose (a bound provider makes the
// model list advisory), so it has to become real here — otherwise the "custom
// model" escape hatch saves an id the backend then refuses to resolve.
//
// Nothing to declare means no content at all: an empty provider block would
// merely shadow the user's own backend configuration.
func withInlineConfig(spec ProviderEnvSpec, p *Provider, pinnedModel string, env []string) []string {
	if spec.InlineConfigEnv == "" {
		return env
	}
	providerID, ok := spec.InlineConfigProviderIDs[p.Protocol]
	if !ok {
		return env
	}
	ids := declaredModelIDs(p, pinnedModel, providerID)
	if len(ids) == 0 {
		return env
	}
	pe := protocolEnvFor(spec, p.Protocol)
	if pe == nil {
		return env
	}
	content, ok := inlineConfigJSON(p, pe, providerID, ids)
	if !ok {
		return env
	}
	return append(env, spec.InlineConfigEnv+"="+content)
}

// declaredModelIDs is the set of model ids to declare to the backend: the
// provider's curated list, plus the pinned model when it is not already covered.
//
// Both are used VERBATIM. The curated list holds the ids the endpoint serves,
// including a namespace the gateway itself uses ("openai/gpt-4o" on an
// OpenRouter-style endpoint) — the backend sends the declared key to the
// endpoint unchanged, so rewriting it would send an id the endpoint rejects.
//
// The pin comes from the picker, which prefixes the curated id with the config
// provider id (ProviderModelIDFor). That prefix is ours, so it is removed before
// the comparison — otherwise the same model would be declared twice.
func declaredModelIDs(p *Provider, pinnedModel, providerID string) []string {
	ids := make([]string, 0, len(p.Models)+1)
	for _, id := range p.Models {
		if id = strings.TrimSpace(id); id != "" {
			ids = append(ids, id)
		}
	}
	pin := strings.TrimPrefix(strings.TrimSpace(pinnedModel), providerID+"/")
	if pin != "" && !containsString(ids, pin) {
		ids = append(ids, pin)
	}
	return ids
}

// inlineConfigJSON renders the provider block. ok is false when the value could
// not be encoded, which only happens for inputs the caller never produces.
func inlineConfigJSON(p *Provider, pe *ProtocolEnv, providerID string, ids []string) (string, bool) {
	keyVar := pe.APIKey
	if p.AuthMode == ProviderAuthBearer {
		keyVar = pe.AuthToken
	}
	models := make(map[string]any, len(ids))
	for _, id := range ids {
		// tool_call must be on: a model declared without it is advertised but
		// cannot call tools, which turns every coding turn into a chat reply.
		models[id] = map[string]any{"name": id, "tool_call": true}
	}
	// {env:NAME} is opencode's own interpolation syntax, and it is the only one
	// that works for a provider we declare ourselves: "${NAME}" resolves inside
	// opencode's BUILT-IN provider definitions but is passed through literally
	// for a custom provider (verified against 2.2.6 — the request went out with
	// "Bearer ${OPENAI_API_KEY}").
	opts := map[string]any{"apiKey": "{env:" + keyVar + "}"}
	// Only reference the endpoint variable when the spawn actually sets it: a
	// provider with no base_url (an official API key) leaves it unset, and an
	// unresolved reference would either fail to parse or override opencode's own
	// default endpoint with garbage.
	if p.BaseURL != "" {
		opts["baseURL"] = "{env:" + pe.BaseURL + "}"
	}
	// npm names the wire adapter. A provider opencode does not know needs it
	// explicitly: without it the ACP surface still lists the models and
	// set_config_option still succeeds, but the actual turn dies with
	// "Unsupported package for <provider>/<model>" and NOT ONE BYTE reaches the
	// endpoint. Reusing a built-in provider id used to imply it; a dedicated id
	// does not (verified against 2.2.6).
	provider := map[string]any{
		"npm":     npmForProtocol(p.Protocol),
		"name":    "ClawBench " + p.Name,
		"options": opts,
		"models":  models,
	}
	block := map[string]any{"provider": map[string]any{providerID: provider}}
	content, err := json.Marshal(block)
	if err != nil {
		return "", false
	}
	return string(content), true
}

// npmForProtocol is the wire adapter opencode must load for a protocol. An
// unknown protocol returns "" and the caller declares nothing — the binding was
// already rejected earlier, so this is only a safety net.
func npmForProtocol(protocol string) string {
	switch protocol {
	case ProviderProtocolOpenAI:
		return "@ai-sdk/openai-compatible"
	case ProviderProtocolAnthropic:
		return "@ai-sdk/anthropic"
	case ProviderProtocolGemini:
		return "@ai-sdk/google"
	}
	return ""
}

// keyOnlyEnv renders the credential-only form used by backends that accept a
// key but no endpoint override.
func keyOnlyEnv(backendID string, spec ProviderEnvSpec, p *Provider) ([]string, error) {
	if spec.KeyOnly == "" {
		return nil, fmt.Errorf("backend %q does not support the %s protocol", backendID, p.Protocol)
	}
	return []string{spec.KeyOnly + "=" + p.APIKey}, nil
}

func protocolEnvFor(spec ProviderEnvSpec, protocol string) *ProtocolEnv {
	switch protocol {
	case ProviderProtocolAnthropic:
		return spec.Anthropic
	case ProviderProtocolOpenAI:
		return spec.OpenAI
	case ProviderProtocolGemini:
		return spec.Gemini
	}
	return nil
}

// keyEnvVar picks the variable that carries the credential, honoring the
// provider's auth mode. An explicitly requested mode that the backend cannot
// express is an error — falling back would send the key in the wrong header.
func keyEnvVar(backendID string, pe *ProtocolEnv, p *Provider) (string, error) {
	if err := ProviderAuthModeError(backendID, p.Protocol, p.AuthMode); err != nil {
		return "", err
	}
	switch p.AuthMode {
	case ProviderAuthBearer:
		return pe.AuthToken, nil
	case ProviderAuthAPIKey:
		return pe.APIKey, nil
	default:
		if pe.APIKey != "" {
			return pe.APIKey, nil
		}
		return pe.AuthToken, nil
	}
}

// ProviderModelIDFor renders a provider model id in the form the backend
// actually accepts.
//
// Most backends take the bare id the endpoint serves. opencode does not: its
// model ids are "<provider>/<model>", so a bare id is unusable in a picker and
// in a turn alike (issue #651). Callers that build a picker entry, or that
// declare the model to the backend, must go through this so the two agree.
//
// A protocol the backend cannot express, or one with no provider id mapping,
// returns the id unchanged — the caller's own validation already rejected those
// combinations.
func ProviderModelIDFor(backendID, protocol, id string) string {
	spec, ok := providerEnvSpec(backendID)
	if !ok {
		return id
	}
	// Config-dir backends that address models as "<provider>/<model>" (pi) use
	// their own registered provider key as the prefix.
	if spec.ConfigDirAddressPrefix && id != "" {
		providerID := ProviderConfigProviderID(backendID)
		if strings.HasPrefix(id, providerID+"/") {
			return id
		}
		return providerID + "/" + id
	}
	if spec.InlineConfigProviderIDs == nil {
		return id
	}
	providerID, ok := spec.InlineConfigProviderIDs[protocol]
	if !ok || providerID == "" || id == "" {
		return id
	}
	if strings.HasPrefix(id, providerID+"/") {
		return id
	}
	return providerID + "/" + id
}

// ProviderBareModelID is the inverse of ProviderModelIDFor: it drops the
// "<provider>/" namespace so a wire-form id can be compared with the provider's
// stored list.
func ProviderBareModelID(backendID, protocol, id string) string {
	spec, ok := providerEnvSpec(backendID)
	if !ok {
		return id
	}
	if spec.ConfigDirAddressPrefix {
		return strings.TrimPrefix(id, ProviderConfigProviderID(backendID)+"/")
	}
	if spec.InlineConfigProviderIDs == nil {
		return id
	}
	providerID, ok := spec.InlineConfigProviderIDs[protocol]
	if !ok || providerID == "" {
		return id
	}
	return strings.TrimPrefix(id, providerID+"/")
}

// ProviderPickerModels renders the provider's curated list as picker entries,
// with ids in the form this backend accepts. Nil when the agent is unbound or
// the provider has not curated models.
func (a *Agent) ProviderPickerModels() []AgentModel {
	p := a.Provider()
	if p == nil || len(p.Models) == 0 {
		return nil
	}
	out := make([]AgentModel, 0, len(p.Models))
	for _, id := range p.Models {
		out = append(out, AgentModel{
			ID:      ProviderModelIDFor(a.Backend, p.Protocol, id),
			Name:    id,
			Default: id == p.DefaultModel,
		})
	}
	return out
}

// Provider-scoped model ids.
//
// A backend that calls the endpoint itself (the built-in agent) can offer
// models from SEVERAL providers at once, so a bare model id stops being
// unambiguous: two providers may serve the same name, and the turn has to know
// which endpoint and credential to use. The picker therefore hands out
// "<pN>:<model>" and every reader resolves the provider from that prefix.
//
// A plain id stays valid: it means "the agent's bound provider", which is what
// every session created before this existed holds, and what a single-provider
// backend keeps using.
const providerScopedModelPrefix = "p"

// ProviderScopedModelID renders the picker form of a model that belongs to a
// provider. Empty or non-positive provider ids leave the model id untouched.
func ProviderScopedModelID(providerID int64, modelID string) string {
	if providerID <= 0 || modelID == "" {
		return modelID
	}
	return providerScopedModelPrefix + strconv.FormatInt(providerID, 10) + ":" + modelID
}

// ParseProviderScopedModelID splits a provider-scoped id into its provider and
// the bare model id. ok=false for a plain id, so callers can fall back to the
// agent's binding without treating the whole string as a model name.
func ParseProviderScopedModelID(id string) (providerID int64, modelID string, ok bool) {
	if !strings.HasPrefix(id, providerScopedModelPrefix) {
		return 0, id, false
	}
	rest := id[len(providerScopedModelPrefix):]
	sep := strings.IndexByte(rest, ':')
	if sep <= 0 {
		return 0, id, false
	}
	n, err := strconv.ParseInt(rest[:sep], 10, 64)
	if err != nil || n <= 0 {
		return 0, id, false
	}
	bare := rest[sep+1:]
	if bare == "" {
		return 0, id, false
	}
	return n, bare, true
}

// ProviderModelName is the display form of a model id: the provider scope is
// stripped, so a chip or a list row shows the model's own name.
func ProviderModelName(id string) string {
	if _, bare, ok := ParseProviderScopedModelID(id); ok {
		return bare
	}
	return id
}

// ResolveProviderForModel answers the two things a turn needs from a model id:
// which provider serves it, and the bare name to put on the wire.
//
// A scoped id names its own provider — that is the user's explicit pick, so it
// wins over the agent's binding. A plain id (or a scoped one whose provider was
// deleted) falls back to the binding, which is what every pre-existing session
// and every single-provider backend relies on.
func (a *Agent) ResolveProviderForModel(modelID string) (*Provider, string) {
	if pid, bare, ok := ParseProviderScopedModelID(modelID); ok {
		if p := GetProvider(pid); p != nil {
			return p, bare
		}
		return a.Provider(), bare
	}
	return a.Provider(), modelID
}

// SelectableProviderModels lists the models of EVERY configured provider this
// agent's backend can actually talk to.
//
// Only for backends that call the endpoint themselves (ProviderEnvSpec.
// InProcess): an external CLI is spawned with one endpoint, so offering it a
// second provider would hand the user a choice that cannot take effect. For
// those the bound provider's list stays the only one (see ProviderPickerModels).
//
// A provider is skipped when the backend has no slot for its protocol, or when
// its credential cannot be sent the way the provider demands. Private-protocol
// providers (a backend's own service token) are never offered to another
// backend: the token is issued for that service alone.
//
// Empty when nothing qualifies — the caller then keeps the agent's existing
// list rather than replacing it with an empty one.
func (a *Agent) SelectableProviderModels() []AgentModel {
	if a == nil {
		return nil
	}
	spec, ok := providerEnvSpec(a.Backend)
	if !ok || !spec.InProcess {
		return nil
	}
	var out []AgentModel
	for _, p := range ListProviders() {
		if p == nil || len(p.Models) == 0 {
			continue
		}
		if !selectableProvider(a.Backend, spec, p) {
			continue
		}
		for _, id := range p.Models {
			out = append(out, AgentModel{
				ID:         ProviderScopedModelID(p.ID, id),
				Name:       id,
				Default:    id == p.DefaultModel,
				Provider:   p.Name,
				ProviderID: p.ID,
			})
		}
	}
	return out
}

// selectableProvider reports whether this backend can run a provider's models.
//
// It mirrors the checks the binding endpoint applies, so a model offered in the
// picker is one the turn can actually use: same protocol slot, and an auth mode
// the client can send.
func selectableProvider(backendID string, spec ProviderEnvSpec, p *Provider) bool {
	if p.Protocol == ProviderProtocolPrivate {
		// An own-service credential belongs to one backend's service. Only that
		// backend may use it, and only when the provider names it.
		return p.Backend != "" && p.Backend == backendID
	}
	if p.Kind == ProviderKindOfficial && p.Backend != "" && p.Backend != backendID {
		return false
	}
	if !providerEnvSupportsProtocol(spec, p.Protocol) {
		return false
	}
	return ProviderAuthModeError(backendID, p.Protocol, p.AuthMode) == nil
}

// ApplyProviderModels makes the bound provider's curated list THE model list of
// the agent, replacing whatever the agent's own discovery reported.
//
// The curated list is what the endpoint serves; the agent's own list is what
// the CLI believes it can run (a skeleton catalog, an ACP handshake). Keeping
// both put ids into the picker the endpoint cannot answer for: codex announced
// a stale local catalog while the picker offered the gateway's models, the
// chosen id was skipped as "not offered by the agent", and every turn went out
// with the wrong model (`modelNotFound`). A provider with no curated list
// leaves the resolved list alone — the binding then only supplies an endpoint
// and the CLI still knows its own models.
//
// Every channel that ships a model list must go through this: GET /api/agents,
// the manual model refresh, and the ACP event enrichment the chat drawer reads
// (issue #651). It lives here, on the model, because both the HTTP handlers and
// the ACP event enrichment build the same list and must not each re-implement
// the rule.
//
// The result keeps exactly ONE default: the resolved list's pick when the
// provider offers that exact id, else the provider's own default. `resolved`
// has already been normalised (ResolveModels picks the session's current
// model), and the provider entries carry their own Default flag — leaving both
// set would give the picker two "default" rows and let a frontend
// `find(m => m.default)` fallback move a session off the model it is actually
// running.
func (a *Agent) ApplyProviderModels(resolved []AgentModel) []AgentModel {
	pm := a.ProviderPickerModels()
	if len(pm) == 0 {
		return resolved
	}
	preferred := ""
	for _, m := range resolved {
		if m.Default {
			preferred = m.ID
			break
		}
	}
	seen := make(map[string]struct{}, len(pm))
	out := make([]AgentModel, 0, len(pm))
	for _, m := range pm {
		if _, ok := seen[m.ID]; ok {
			continue
		}
		seen[m.ID] = struct{}{}
		out = append(out, m)
	}
	defaultID := ""
	if _, ok := seen[preferred]; ok {
		defaultID = preferred
	} else {
		for _, m := range out {
			if m.Default {
				defaultID = m.ID
				break
			}
		}
	}
	if defaultID == "" {
		defaultID = out[0].ID
	}
	for i := range out {
		out[i].Default = out[i].ID == defaultID
	}
	return out
}

// ProviderSecretEnvName is the variable a config file references when the
// backend supports environment references, so the key never has to be written
// to disk. It is also the variable the spawn site sets.
//
// Same name codex's managed block uses (its env_key): one variable for every
// config-file backend keeps the spawn log readable and means a backend switch
// does not silently orphan the reference.
func ProviderSecretEnvName() string {
	return "CLAWBENCH_PROVIDER_API_KEY"
}

// ConfigDirEnvForAgent is the seam that lets model.BuildProviderEnv hand a
// config-directory backend its private directory without importing service
// (which would be a cycle: service imports model).
//
// It is set by service.init to applyProviderConfigDir. A nil value means no
// writer is registered (tests that do not exercise this path, or a backend
// whose config-dir support is compiled out), in which case the binding fails
// loudly rather than silently falling back to the user's own config.
var ConfigDirEnvForAgent func(backend, agentID string, p *Provider) ([]string, error)

// ProviderEnvForAgent resolves the agent's provider and renders its environment
// in one step, which is what every spawn site needs.
//
// The agent's preferred model rides along because a backend that validates ids
// against its own catalog needs the pin declared too, not only the curated list
// (see withInlineConfig). A pin that is one of the agent's own models is left
// out: the backend resolves it natively, and declaring it would advertise that
// model through the provider (see Agent.providerDeclarablePin).
func ProviderEnvForAgent(agentID, backendID string) ([]string, error) {
	p := AgentProvider(agentID)
	if p == nil {
		return nil, nil
	}
	pinned := ""
	if agent := GetAgent(agentID); agent != nil {
		pinned = agent.providerDeclarablePin()
	}
	return BuildProviderEnvForAgent(agentID, backendID, p, pinned)
}

// BuildProviderEnvForAgent is BuildProviderEnv plus the config-directory
// branch, which needs the agent id (the directory is per agent).
//
// Keeping the agent id out of BuildProviderEnv itself is deliberate: that
// function is also called by the provider connectivity test, which has no agent
// and must not write any file.
func BuildProviderEnvForAgent(agentID, backendID string, p *Provider, pinnedModel string) ([]string, error) {
	if p == nil {
		return nil, nil
	}
	if ProviderUsesConfigDir(backendID) && !ProviderOwnServiceMode(backendID, p) {
		if ConfigDirEnvForAgent == nil {
			return nil, fmt.Errorf("backend %q needs a config file but no writer is registered", backendID)
		}
		env, err := ConfigDirEnvForAgent(backendID, agentID, p)
		if err != nil {
			return nil, err
		}
		// Backends that can reference an environment variable for the secret
		// still need it in the environment; the ones that cannot ignore it.
		if !ProviderConfigSecretInFile(backendID) {
			env = append(env, ProviderSecretEnvName()+"="+p.APIKey)
		}
		// A config-directory backend can still need the model at startup; the
		// file it owns is not always the thing that names it.
		spec, _ := providerEnvSpec(backendID)
		return withModelEnv(spec, p, pinnedModel, env), nil
	}
	return BuildProviderEnv(backendID, p, pinnedModel)
}

// RedactProviderEnv hides credential values so a spawn log can name the
// variables without leaking the key.
func RedactProviderEnv(env []string) []string {
	out := make([]string, len(env))
	for i, entry := range env {
		name, _, found := strings.Cut(entry, "=")
		if !found {
			out[i] = entry
			continue
		}
		out[i] = name + "=***"
	}
	return out
}

// ProviderModelIDs returns the provider's curated model list, falling back to
// its default model when the list is empty.
//
// Config-file backends must declare at least one model: a provider block with
// no models is invisible to the CLI. Exported because the per-backend config-dir
// renderers live in their own sub-packages and all need this same fallback.
func ProviderModelIDs(p *Provider) []string {
	if p == nil {
		return nil
	}
	out := make([]string, 0, len(p.Models))
	for _, id := range p.Models {
		if id = strings.TrimSpace(id); id != "" {
			out = append(out, id)
		}
	}
	if len(out) == 0 && strings.TrimSpace(p.DefaultModel) != "" {
		out = append(out, strings.TrimSpace(p.DefaultModel))
	}
	return out
}

// ProviderConfigJSONNameKey is the model-display-name key inside the generated
// JSON config documents (every config-dir backend that writes JSON uses "name").
const ProviderConfigJSONNameKey = "name"
