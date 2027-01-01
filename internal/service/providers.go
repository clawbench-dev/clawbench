package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"

	"clawbench/internal/agentstore"
	"clawbench/internal/dbutil"
	"clawbench/internal/model"
	"clawbench/internal/store"
)

// ProvidersDDL creates the model-provider table.
//
// A provider is a named endpoint + credential that agents reference by id. The
// definition lives here (one row, one key); an agent only stores the reference,
// so rotating a key is one edit instead of one edit per agent — the same split
// MCP servers use.

// providerWriteMu serializes provider read-modify-write sequences.
var providerWriteMu sync.Mutex

var (
	// ErrProviderNotFound is returned when the id does not exist.
	ErrProviderNotFound = errors.New("provider not found")
	// ErrProviderNameTaken is returned when the name collides with another row.
	ErrProviderNameTaken = errors.New("provider name already taken")
	// ErrProviderInUse is returned when agents still reference the provider.
	ErrProviderInUse = errors.New("provider is referenced by agents")
	// ErrProviderUsedBySummary is returned when the shared AI-summary model
	// references the provider and the operation would break it (delete, or a
	// protocol the summarizer cannot speak).
	ErrProviderUsedBySummary = errors.New("provider is used by the AI summary model")
	// ErrProviderInvalid is returned for malformed field values.
	ErrProviderInvalid = errors.New("invalid provider")
)

// ProviderPatch holds optional provider updates. Nil means "leave alone";
// ClearAPIKey is the only way to remove a stored secret.
type ProviderPatch struct {
	Name           *string
	Protocol       *string
	BaseURL        *string
	APIKey         *string
	ClearAPIKey    bool
	AuthMode       *string
	PresetID       *string
	Models         *[]string
	DefaultModel   *string
	ContextWindows *map[string]int
	// VisionOverrides replaces the user's per-model vision map; nil = leave alone.
	VisionOverrides *map[string]bool
	WireAPI         *string
	Deployment      *string
	Backend         *string
	Kind            *string
}

// LoadProvidersIntoMemory loads every provider row into the in-memory snapshot
// the spawn paths read. Called once at startup and after every mutation.
func LoadProvidersIntoMemory() error {
	providers, err := listProvidersFromDB(store.ReadDB())
	if err != nil {
		return err
	}
	model.ReplaceProviders(providers)
	return nil
}

func listProvidersFromDB(db dbutil.Reader) ([]*model.Provider, error) {
	rows, err := db.Query(`SELECT id, name, protocol, base_url, api_key, auth_mode, preset_id,
		models, default_model, wire_api, deployment, backend, kind, model_windows, context_windows, vision_overrides, created_at, updated_at FROM providers`)
	if err != nil {
		return nil, fmt.Errorf("query providers: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []*model.Provider
	for rows.Next() {
		p := &model.Provider{}
		var createdAt, updatedAt sql.NullString
		var modelsJSON, windowsJSON, configuredJSON, visionJSON string
		if err := rows.Scan(&p.ID, &p.Name, &p.Protocol, &p.BaseURL, &p.APIKey, &p.AuthMode, &p.PresetID,
			&modelsJSON, &p.DefaultModel, &p.WireAPI, &p.Deployment, &p.Backend, &p.Kind, &windowsJSON, &configuredJSON, &visionJSON, &createdAt, &updatedAt); err != nil {
			return nil, fmt.Errorf("scan provider: %w", err)
		}
		p.Models = decodeModelIDs(modelsJSON)
		p.ModelWindows = decodeModelWindows(windowsJSON)
		p.ContextWindows = decodeModelWindows(configuredJSON)
		p.VisionOverrides = decodeVisionOverrides(visionJSON)
		p.CreatedAt = createdAt.String
		p.UpdatedAt = updatedAt.String
		out = append(out, p)
	}
	return out, rows.Err()
}

// ListProviders returns the current rows in display order.
func ListProviders() ([]*model.Provider, error) {
	return listProvidersFromDB(store.ReadDB())
}

// GetProvider reads one provider from the database.
func GetProvider(id int64) (*model.Provider, error) {
	p := &model.Provider{}
	var createdAt, updatedAt sql.NullString
	var modelsJSON, windowsJSON, configuredJSON, visionJSON string
	err := store.ReadDB().QueryRow(`SELECT id, name, protocol, base_url, api_key, auth_mode, preset_id,
		models, default_model, wire_api, deployment, backend, kind, model_windows, context_windows, vision_overrides, created_at, updated_at FROM providers WHERE id = ?`, id).
		Scan(&p.ID, &p.Name, &p.Protocol, &p.BaseURL, &p.APIKey, &p.AuthMode, &p.PresetID,
			&modelsJSON, &p.DefaultModel, &p.WireAPI, &p.Deployment, &p.Backend, &p.Kind, &windowsJSON, &configuredJSON, &visionJSON, &createdAt, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrProviderNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get provider: %w", err)
	}
	p.Models = decodeModelIDs(modelsJSON)
	p.ModelWindows = decodeModelWindows(windowsJSON)
	p.ContextWindows = decodeModelWindows(configuredJSON)
	p.VisionOverrides = decodeVisionOverrides(visionJSON)
	p.CreatedAt = createdAt.String
	p.UpdatedAt = updatedAt.String
	return p, nil
}

// CreateProvider validates and inserts a new provider, then refreshes the
// in-memory snapshot.
func CreateProvider(p model.Provider) (*model.Provider, error) {
	p = p.Normalized()
	if err := validateProviderFields(p); err != nil {
		return nil, err
	}
	if providerNameTaken(p.Name, 0) {
		return nil, ErrProviderNameTaken
	}

	res, err := store.WriteExec(`INSERT INTO providers (name, protocol, base_url, api_key, auth_mode, preset_id, models, default_model, wire_api, deployment, backend, kind, model_windows, context_windows, vision_overrides)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, p.Name, p.Protocol, p.BaseURL, p.APIKey, p.AuthMode, p.PresetID,
		encodeModelIDs(p.Models), p.DefaultModel, p.WireAPI, p.Deployment, p.Backend, p.Kind, encodeModelWindows(p.ModelWindows), encodeModelWindows(p.ContextWindows), encodeVisionOverrides(p.VisionOverrides))
	if err != nil {
		if isUniqueConstraint(err) {
			return nil, ErrProviderNameTaken
		}
		return nil, fmt.Errorf("insert provider: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("provider id: %w", err)
	}
	created, err := GetProvider(id)
	if err != nil {
		return nil, err
	}
	if err := LoadProvidersIntoMemory(); err != nil {
		slog.Warn("provider cache reload failed", "error", err)
	}
	return created, nil
}

// UpdateProvider applies a partial update. A protocol change is rejected when
// any bound agent's backend cannot speak the new protocol — otherwise those
// agents would start failing every turn with no way to tell why.
func UpdateProvider(id int64, patch ProviderPatch) (*model.Provider, error) {
	// Read-modify-write across two statements: two clients editing the same
	// provider at once would each read the old row and the later UPDATE would
	// silently revert the other's field. The whole write goes through one
	// process, so a mutex is the right scope (multi-process access to one
	// database is not a supported deployment).
	providerWriteMu.Lock()
	defer providerWriteMu.Unlock()

	current, err := GetProvider(id)
	if err != nil {
		return nil, err
	}
	next := applyVisionOverridePatch(applyContextWindowPatch(applyProviderPatch(*current, patch), patch), patch)
	// The reported context windows describe ONE endpoint. Moving the row to a
	// different endpoint (or preset) makes the stored numbers misleading, and
	// they outrank the catalog in every window lookup — a 1M-window endpoint
	// left behind a 2M number would compact against the wrong denominator until
	// someone re-probes the picker. Drop them here; the next probe refills them.
	if endpointMoved(*current, next) {
		next.ModelWindows = nil
	}
	if verr := validateProviderFields(next); verr != nil {
		return nil, verr
	}
	if providerNameTaken(next.Name, id) {
		return nil, ErrProviderNameTaken
	}
	if verr := validateProviderUpdate(id, *current, next); verr != nil {
		return nil, verr
	}

	if _, werr := store.WriteExec(`UPDATE providers SET name = ?, protocol = ?, base_url = ?,
		api_key = ?, auth_mode = ?, preset_id = ?, models = ?, default_model = ?, wire_api = ?,
		deployment = ?, backend = ?, kind = ?, model_windows = ?, context_windows = ?, vision_overrides = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
		next.Name, next.Protocol, next.BaseURL, next.APIKey, next.AuthMode, next.PresetID,
		encodeModelIDs(next.Models), next.DefaultModel, next.WireAPI, next.Deployment, next.Backend, next.Kind,
		encodeModelWindows(next.ModelWindows), encodeModelWindows(next.ContextWindows), encodeVisionOverrides(next.VisionOverrides), id); werr != nil {
		if isUniqueConstraint(werr) {
			return nil, ErrProviderNameTaken
		}
		return nil, fmt.Errorf("update provider: %w", werr)
	}
	updated, err := GetProvider(id)
	if err != nil {
		return nil, err
	}
	if rerr := LoadProvidersIntoMemory(); rerr != nil {
		slog.Warn("provider cache reload failed", "error", rerr)
	}
	// Config-file backends keep a copy of the endpoint on disk; re-apply so an
	// edited base URL or key reaches them without waiting for a restart.
	if rerr := ReconcileProviderConfigs(); rerr != nil {
		slog.Warn("reconcile provider configs after update failed", "error", rerr)
	}
	return updated, nil
}

// validateProviderUpdate rejects a patch that would break something outside the
// provider row itself: bound agents that cannot speak the new protocol, or the
// shared AI-summary binding left without an endpoint. Split out of UpdateProvider
// to keep its branch count in budget.
func validateProviderUpdate(id int64, current, next model.Provider) error {
	if next.Protocol != current.Protocol {
		if summaryUsesProvider(id) && next.Protocol != model.ProviderProtocolAnthropic && next.Protocol != model.ProviderProtocolOpenAI {
			return ErrProviderUsedBySummary
		}
		incompatible, err := agentsIncompatibleWithProvider(id, next)
		if err != nil {
			return err
		}
		if len(incompatible) > 0 {
			return &ProviderProtocolConflictError{AgentNames: incompatible}
		}
	}
	// Clearing the endpoint has the same effect as switching to a protocol the
	// summarizer cannot speak: the binding still looks configured while every
	// summary call has nowhere to go. Refuse it while the summary model uses
	// this provider (the handler-level PATCH check only covers the bind step).
	if next.BaseURL == "" && summaryUsesProvider(id) {
		return ErrProviderUsedBySummary
	}
	// A config-directory backend resolves model ids against the list the file
	// declares, so emptying the list breaks every agent bound to it — the same
	// failure the bind-time check prevents, reached by editing the provider
	// instead. Only checked when the list actually became empty, so an unrelated
	// edit to a row that was already empty is not blocked here (those agents are
	// caught by the bind-time check when they rebind).
	if len(next.Models) == 0 && next.DefaultModel == "" && len(current.Models) > 0 {
		agents, err := agentsUsingConfigDirBackend(id)
		if err != nil {
			return err
		}
		if len(agents) > 0 {
			return &ProviderModelsConflictError{AgentNames: agents}
		}
	}
	return nil
}

// ProviderModelsConflictError reports agents that would break if a provider's
// model list were emptied.
type ProviderModelsConflictError struct {
	AgentNames []string
}

func (e *ProviderModelsConflictError) Error() string {
	return fmt.Sprintf("provider model list cannot be emptied while these agents use it: %s",
		strings.Join(e.AgentNames, ", "))
}

// agentsUsingConfigDirBackend lists the agents bound to the provider whose
// backend needs the model list on disk.
//
// Reads BOTH the database and the in-memory snapshot. The database is the
// durable truth, but the snapshot is what the spawn path resolves providers
// against, and the two can disagree for a moment after a rebind (or in tests
// that publish agents directly). Missing an agent here means letting the edit
// through and breaking that agent's next turn, so the union is the safe answer.
func agentsUsingConfigDirBackend(providerID int64) ([]string, error) {
	seen := make(map[string]struct{})
	var names []string
	add := func(name, backend string) {
		if !model.ProviderUsesConfigDir(backend) {
			return
		}
		if _, ok := seen[name]; ok {
			return
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}

	// The vendor lives on the agent's harness row (agents.harness_id); the
	// LEFT JOIN keeps an agent with a dangling harness reference visible with an
	// empty vendor, which simply matches no config-dir backend.
	rows, err := store.ReadDB().Query(
		`SELECT a.name, COALESCE(h.vendor, '') FROM agents a
		   LEFT JOIN harnesses h ON h.id = a.harness_id
		  WHERE a.provider_id = ? ORDER BY a.name`, providerID,
	)
	if err != nil {
		return nil, fmt.Errorf("list provider agents: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var name, vendor string
		if err := rows.Scan(&name, &vendor); err != nil {
			return nil, err
		}
		add(name, vendor)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for _, a := range model.GetAgentList() {
		if a.ProviderID != nil && *a.ProviderID == providerID {
			add(a.Name, a.Backend)
		}
	}
	sort.Strings(names)
	return names, nil
}

// applyProviderPatch overlays the non-nil fields and normalizes the result.
// Split out of UpdateProvider to keep its branch count in budget.
func applyProviderPatch(current model.Provider, patch ProviderPatch) model.Provider {
	next := current
	if patch.Name != nil {
		next.Name = *patch.Name
	}
	if patch.Protocol != nil {
		next.Protocol = *patch.Protocol
	}
	if patch.BaseURL != nil {
		next.BaseURL = *patch.BaseURL
	}
	if patch.AuthMode != nil {
		next.AuthMode = *patch.AuthMode
	}
	if patch.PresetID != nil {
		next.PresetID = *patch.PresetID
	}
	if patch.Models != nil {
		next.Models = *patch.Models
	}
	if patch.DefaultModel != nil {
		next.DefaultModel = *patch.DefaultModel
	}

	if patch.WireAPI != nil {
		next.WireAPI = *patch.WireAPI
	}
	if patch.Deployment != nil {
		next.Deployment = *patch.Deployment
	}
	if patch.Backend != nil {
		next.Backend = *patch.Backend
	}
	if patch.Kind != nil {
		next.Kind = *patch.Kind
	}
	if patch.ClearAPIKey {
		next.APIKey = ""
	} else if patch.APIKey != nil && *patch.APIKey != "" {
		next.APIKey = *patch.APIKey
	}
	return next.Normalized()
}

// applyContextWindowPatch overlays the user's per-model window map onto next.
// Split out of applyProviderPatch to keep its branch count in budget.
func applyContextWindowPatch(next model.Provider, patch ProviderPatch) model.Provider {
	if patch.ContextWindows != nil {
		// Normalized() again: the patch is applied AFTER applyProviderPatch's
		// own normalization, so invalid values (0, negative, absurd) would
		// otherwise be stored as-is.
		next.ContextWindows = *patch.ContextWindows
		next = next.Normalized()
	}
	return next
}

// applyVisionOverridePatch overlays the user's per-model vision map onto next,
// re-normalizing so blank keys are dropped. Split out for the same reason as
// applyContextWindowPatch.
func applyVisionOverridePatch(next model.Provider, patch ProviderPatch) model.Provider {
	if patch.VisionOverrides != nil {
		next.VisionOverrides = *patch.VisionOverrides
		next = next.Normalized()
	}
	return next
}

// endpointMoved reports whether a patch points the row at a different endpoint
// (or preset), which invalidates everything the old endpoint reported about
// itself. Split out of applyProviderPatch to keep its branch count in budget.
func endpointMoved(current, next model.Provider) bool {
	return next.BaseURL != current.BaseURL || next.PresetID != current.PresetID
}

// DeleteProvider removes a provider.
//
// detachAgents is the settings page's "delete anyway": the user has been shown
// which agents reference the provider and confirmed, so those bindings are
// cleared in the same transaction (provider_id = NULL, the agents fall back to
// their CLI's own config). Without it a referenced provider is refused, so a
// caller that did not ask cannot leave an agent pointing at a missing row.
func DeleteProvider(id int64, detachAgents bool) error {
	count, err := CountAgentsByProvider(id)
	if err != nil {
		return err
	}
	if count > 0 && !detachAgents {
		return ErrProviderInUse
	}
	if summaryUsesProvider(id) {
		return ErrProviderUsedBySummary
	}
	detached := count > 0
	// The transaction is its own function so the write mutex is released before
	// the cache reload and config reconcile below — those touch files and the
	// model cache, and must not block every other DB writer.
	if err := deleteProviderRow(id, detached); err != nil {
		return err
	}
	if err := LoadProvidersIntoMemory(); err != nil {
		slog.Warn("provider cache reload failed", "error", err)
	}
	if detached {
		// The bindings are gone from the DB; the in-memory agent cache and any
		// config file / private config dir still carrying this provider's
		// endpoint and key must follow. Reconcile is the same path an explicit
		// unbind takes, so a leftover plaintext key is removed too.
		if err := agentstore.LoadAgentsIntoMemory(); err != nil {
			slog.Warn("agent cache reload after provider detach failed", "error", err)
		}
		if err := ReconcileProviderConfigs(); err != nil {
			slog.Warn("reconcile provider configs after provider detach failed", "error", err)
		}
	}
	return nil
}

// deleteProviderRow clears the bindings (when asked) and removes the provider in
// one transaction, so a failure cannot leave agents unbound but the provider
// still present.
func deleteProviderRow(id int64, detachAgents bool) error {
	tx, err := store.WriteBegin()
	if err != nil {
		return fmt.Errorf("delete provider: %w", err)
	}
	defer store.WriteUnlock()
	if detachAgents {
		if _, execErr := tx.ExecContext(context.Background(), "UPDATE agents SET provider_id = NULL WHERE provider_id = ?", id); execErr != nil {
			_ = tx.Rollback()
			return fmt.Errorf("detach agents from provider: %w", execErr)
		}
	}
	res, err := tx.ExecContext(context.Background(), "DELETE FROM providers WHERE id = ?", id)
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("delete provider: %w", err)
	}
	if rows, _ := res.RowsAffected(); rows == 0 {
		_ = tx.Rollback()
		return ErrProviderNotFound
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("delete provider: %w", err)
	}
	return nil
}

// CountAgentsByProvider counts agents referencing the provider.
func CountAgentsByProvider(id int64) (int, error) {
	var count int
	if err := store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM agents WHERE provider_id = ?", id,
	).Scan(&count); err != nil {
		return 0, fmt.Errorf("count agents by provider: %w", err)
	}
	return count, nil
}

// ProviderUsageCounts returns how many agents reference each provider, keyed by
// provider id. One query for the whole list (the settings page renders a badge
// per row).
func ProviderUsageCounts() (map[int64]int, error) {
	rows, err := store.ReadDB().Query(
		"SELECT provider_id, COUNT(*) FROM agents WHERE provider_id IS NOT NULL GROUP BY provider_id",
	)
	if err != nil {
		return nil, fmt.Errorf("provider usage counts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make(map[int64]int)
	for rows.Next() {
		var id int64
		var count int
		if err := rows.Scan(&id, &count); err != nil {
			return nil, err
		}
		out[id] = count
	}
	return out, rows.Err()
}

// ProviderAgentNames lists the agents referencing the provider, for error
// details and the settings UI.
func ProviderAgentNames(id int64) ([]string, error) {
	rows, err := store.ReadDB().Query("SELECT name FROM agents WHERE provider_id = ? ORDER BY name", id)
	if err != nil {
		return nil, fmt.Errorf("list provider agents: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// ProviderAgentNamesAll is the list-page counterpart: one query for every
// provider, keyed by provider id. The settings list shows who uses each
// provider, so a per-row query would be N round trips for one screen.
func ProviderAgentNamesAll() (map[int64][]string, error) {
	rows, err := store.ReadDB().Query(
		"SELECT provider_id, name FROM agents WHERE provider_id IS NOT NULL ORDER BY name",
	)
	if err != nil {
		return nil, fmt.Errorf("list provider agents: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make(map[int64][]string)
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = append(out[id], name)
	}
	return out, rows.Err()
}

// ProviderProtocolConflictError reports agents that cannot use the new
// protocol. It is a typed error so the handler can put the names in the
// response detail.
type ProviderProtocolConflictError struct {
	AgentNames []string
}

func (e *ProviderProtocolConflictError) Error() string {
	return fmt.Sprintf("provider protocol is not supported by agents: %s", strings.Join(e.AgentNames, ", "))
}

func agentsIncompatibleWithProvider(providerID int64, next model.Provider) ([]string, error) {
	// The vendor comes from the agent's harness row now (agents.backend moved
	// there in the harness split).
	rows, err := store.ReadDB().Query(
		`SELECT a.name, COALESCE(h.vendor, '') FROM agents a
		   LEFT JOIN harnesses h ON h.id = a.harness_id
		  WHERE a.provider_id = ? ORDER BY a.name`, providerID,
	)
	if err != nil {
		return nil, fmt.Errorf("list provider agents: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var name, vendor string
		if err := rows.Scan(&name, &vendor); err != nil {
			return nil, err
		}
		if !model.ProviderEnvSupportedProvider(vendor, &next) {
			names = append(names, name)
		}
	}
	return names, rows.Err()
}

// ProviderFieldError is an ErrProviderInvalid that names the field the user has
// to change, using the same name the client sent (the JSON field).
//
// Without it every validation failure folded into `{Reason: …}`, so the
// settings form could not branch on the field: its "this protocol cannot
// express that auth mode" message was unreachable and the user got the raw
// reason with internal identifiers in it instead.
type ProviderFieldError struct {
	// Field is the wire field name, e.g. "authMode".
	Field string
	// Reason is the English explanation, for logs and non-UI callers.
	Reason string
}

func (e *ProviderFieldError) Error() string {
	return ErrProviderInvalid.Error() + ": " + e.Reason
}

// Unwrap keeps errors.Is(err, ErrProviderInvalid) working for every existing
// caller (writeProviderError, tests).
func (e *ProviderFieldError) Unwrap() error { return ErrProviderInvalid }

// fieldBackend / fieldDeployment are the API field names of a provider's
// backend and edition, used in the field errors below (and by the client to
// highlight the control).
const (
	fieldBackend    = "backend"
	fieldDeployment = "deployment"
)

func validateProviderFields(p model.Provider) error {
	if p.Name == "" {
		return &ProviderFieldError{Field: "name", Reason: "name is required"}
	}
	if !model.ValidProtocol(p.Protocol) {
		return &ProviderFieldError{Field: "protocol", Reason: fmt.Sprintf("unknown protocol %q", p.Protocol)}
	}
	if !model.ValidAuthMode(p.AuthMode) {
		return &ProviderFieldError{Field: "authMode", Reason: fmt.Sprintf("unknown auth mode %q", p.AuthMode)}
	}
	if !model.ValidProviderKind(p.Kind) {
		return &ProviderFieldError{Field: "kind", Reason: fmt.Sprintf("unknown provider kind %q", p.Kind)}
	}
	// The private protocol has no endpoint and no header of its own: the backend
	// injects its fixed credential variable, so the auth mode is meaningless
	// there and must not be validated against a protocol table that does not
	// contain it.
	if p.Protocol == model.ProviderProtocolPrivate {
		if err := validatePrivateProvider(p); err != nil {
			return err
		}
	} else if err := validateNonPrivateProvider(p); err != nil {
		return err
	}
	if !model.ValidWireAPI(p.WireAPI) {
		return &ProviderFieldError{Field: "wireApi", Reason: fmt.Sprintf("unknown wire api %q", p.WireAPI)}
	}
	if !model.ValidDeployment(p.Deployment) {
		return &ProviderFieldError{Field: fieldDeployment, Reason: fmt.Sprintf("unknown deployment %q", p.Deployment)}
	}
	// An edition only means something for the backend's own service; on a
	// third-party endpoint it would sit there looking configured and change
	// nothing.
	if p.Deployment != "" && p.Protocol != model.ProviderProtocolPrivate {
		return &ProviderFieldError{Field: fieldDeployment, Reason: "only the private protocol selects a deployment"}
	}
	return nil
}

// validateNonPrivateProvider checks the rules that apply to a provider speaking a
// public wire protocol (anthropic / openai / gemini) rather than a backend's own
// service. The private protocol has its own set in validatePrivateProvider.
func validateNonPrivateProvider(p model.Provider) error {
	// A vendor token keeps the vendor's native protocol (a Claude token is an
	// ordinary anthropic provider) but still belongs to that backend: it only
	// works against the vendor's own service, so binding it elsewhere would
	// fail every turn. Any other provider naming a backend is a mistake.
	//
	// The owner is mandatory rather than optional: without it the row would
	// be an ordinary API key that any backend's agent could bind, which is
	// not what "vendor token" means and is how a row written before owners
	// existed would slip through.
	if p.Backend != "" {
		if p.Kind != model.ProviderKindOfficial {
			return &ProviderFieldError{Field: fieldBackend, Reason: "only the private protocol belongs to a backend"}
		}
		if !model.BackendSupportsOfficialToken(p.Backend) {
			return &ProviderFieldError{Field: fieldBackend, Reason: fmt.Sprintf("backend %q has no official token", p.Backend)}
		}
	} else if p.Kind == model.ProviderKindOfficial {
		return &ProviderFieldError{Field: fieldBackend, Reason: "an official token must name its backend"}
	}
	if !model.ProtocolSupportsAuthMode(p.Protocol, p.AuthMode) {
		return &ProviderFieldError{
			Field:  "authMode",
			Reason: fmt.Sprintf("no backend supports %s auth for the %s protocol", p.AuthMode, p.Protocol),
		}
	}
	return nil
}

// validatePrivateProvider checks the fields that only an own-service credential
// has: which backend it belongs to, its edition, and whether that edition needs
// a customer-defined address.
//
// The auth mode decides which variable the CLI reads, so a mode no backend can
// express for this protocol is a dead row: it saved fine and then failed every
// turn. The bind-time check (handler) still guards rows that predate this rule.
func validatePrivateProvider(p model.Provider) error {
	// Four backends share this protocol, so the row must say which one it
	// belongs to: without that, a Cursor key binds to a CodeBuddy agent and
	// only fails on the first turn.
	if p.Backend == "" {
		return &ProviderFieldError{Field: fieldBackend, Reason: "an own-service credential must name its backend"}
	}
	if !model.ProviderSupportsOwnService(p.Backend) {
		return &ProviderFieldError{Field: fieldBackend, Reason: fmt.Sprintf("backend %q has no own service", p.Backend)}
	}
	if p.Deployment != "" && !model.ProviderSupportsDeployment(p.Backend) {
		return &ProviderFieldError{Field: fieldDeployment, Reason: fmt.Sprintf("backend %q has no selectable edition", p.Backend)}
	}
	// An enterprise edition of the backend's own service lives at an address
	// the customer defines, so it MUST carry one. Every other edition must not:
	// nothing would read it, and the row would look configured while the
	// request still went to the default host.
	if model.DeploymentNeedsEndpoint(p.Deployment) {
		if strings.TrimSpace(p.BaseURL) == "" {
			return &ProviderFieldError{Field: "baseUrl", Reason: "this deployment needs a service address"}
		}
	} else if strings.TrimSpace(p.BaseURL) != "" {
		return &ProviderFieldError{Field: "baseUrl", Reason: "this deployment takes no endpoint"}
	}
	return nil
}

func providerNameTaken(name string, excludeID int64) bool {
	var count int
	if err := store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM providers WHERE name = ? AND id != ?", name, excludeID,
	).Scan(&count); err != nil {
		// A lookup failure must not let a duplicate through.
		return true
	}
	return count > 0
}

func isUniqueConstraint(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "unique constraint")
}

// summaryUsesProvider reports whether any auxiliary model is bound to the
// provider: the 通用辅助模型 itself, or one of the scenes that named its own.
//
// The scene bindings have to be checked too — a provider a scene points at is
// just as load-bearing as the general one. Deleting it would leave that scene
// pointing at a row that no longer exists (SummaryEndpoint reads that as "not
// configured"), so the feature would silently stop working.
//
// The bindings live in config.yaml, so the check reads the in-memory config
// rather than a table. The 自我提升模型 is one of those scenes now, so it needs
// no branch of its own.
func summaryUsesProvider(id int64) bool {
	if pid := model.ConfigInstance.HelperModel.ProviderID; pid != nil && *pid == id {
		return true
	}
	for _, task := range model.SummaryTaskOrder() {
		if pid := model.TaskBinding(task.ID).ProviderID; pid != nil && *pid == id {
			return true
		}
	}
	return false
}

// encodeModelIDs stores the curated model list as JSON. The column is TEXT so
// an empty list is "[]" rather than NULL, which keeps the read path branch-free.
func encodeModelIDs(models []string) string {
	data, err := json.Marshal(models)
	if err != nil || len(models) == 0 {
		return "[]"
	}
	return string(data)
}

// encodeModelWindows stores the reported context windows as a JSON object.
// An empty map is stored as "{}" so the column is never NULL and readers need
// no NULL branch.
func encodeModelWindows(windows map[string]int) string {
	if len(windows) == 0 {
		return "{}"
	}
	data, err := json.Marshal(windows)
	if err != nil {
		return "{}"
	}
	return string(data)
}

func decodeModelWindows(raw string) map[string]int {
	if raw == "" || raw == "{}" {
		return nil
	}
	var out map[string]int
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// encodeVisionOverrides stores the user's per-model vision answers as a JSON
// object. An empty map is stored as "{}" so the column is never NULL.
func encodeVisionOverrides(overrides map[string]bool) string {
	if len(overrides) == 0 {
		return "{}"
	}
	data, err := json.Marshal(overrides)
	if err != nil {
		return "{}"
	}
	return string(data)
}

func decodeVisionOverrides(raw string) map[string]bool {
	if raw == "" || raw == "{}" {
		return nil
	}
	var out map[string]bool
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// SetProviderModelWindows records the context windows an endpoint reported for
// its models (discovered while probing its model list) and refreshes the
// in-memory snapshot, so the next turn's compaction gate sees them without a
// restart.
//
// Only windows are written — the rest of the row is left alone, so a probe
// racing with a settings edit cannot revert the user's other fields.
// An empty map clears the stored windows (the endpoint stopped reporting them).
//
// When the stored value is already identical this does NOTHING (no write, no
// cache rebuild): the model picker probes on every open, so an endpoint that
// reports windows would otherwise rewrite the row and rebuild the whole
// provider snapshot each time the picker is shown.
func SetProviderModelWindows(id int64, windows map[string]int) error {
	if id <= 0 {
		return ErrProviderNotFound
	}
	normalized := model.Provider{ModelWindows: windows}.Normalized().ModelWindows
	providerWriteMu.Lock()
	defer providerWriteMu.Unlock()
	current, err := GetProvider(id)
	if err != nil {
		return err
	}
	if sameModelWindows(current.ModelWindows, normalized) {
		return nil
	}
	if _, err := store.WriteExec(
		"UPDATE providers SET model_windows = ? WHERE id = ?",
		encodeModelWindows(normalized), id,
	); err != nil {
		return fmt.Errorf("update provider model windows: %w", err)
	}
	if err := LoadProvidersIntoMemory(); err != nil {
		slog.Warn("provider cache reload failed", "error", err)
	}
	return nil
}

// sameModelWindows reports whether two reported-window maps are identical.
func sameModelWindows(a, b map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func decodeModelIDs(raw string) []string {
	if raw == "" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}
