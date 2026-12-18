package service

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/store"
)

// SwitchBackendInput is one "change the AI behind this agent" request.
type SwitchBackendInput struct {
	AgentID string
	Backend string
	// AcpCommand is required only for the custom-acp backend; registered
	// backends take their command from the backend spec.
	AcpCommand string
}

// SwitchAgentBackend changes which AI backend an agent runs on, in place.
//
// The agent keeps its id, name, persona, skills, MCP policy, tool grant and
// source (an app-provided agent stays app-provided). Only backend-specific
// state is cleared: model list, default model, thinking effort, ACP probes and
// every conversation's native session id / context_state. The next turn
// rebuilds its context from chat_history, so no message is lost.
//
// Doing it in place rather than "create a new agent and delete the old" keeps
// chat_history / chat_metadata (which attribute usage by agent id) and every
// session / task / group membership pointing at a live row. The user-visible
// result is the same: the same expert, now running a different AI.
func SwitchAgentBackend(ctx context.Context, in SwitchBackendInput) (*model.Agent, error) {
	agent := model.GetAgent(in.AgentID)
	if agent == nil {
		return nil, fmt.Errorf("agent %s not found", in.AgentID)
	}
	backend := strings.TrimSpace(in.Backend)
	if backend == "" {
		return nil, fmt.Errorf("backend is required")
	}

	// No-op when the target is already in effect.
	if isSameBackend(agent, backend, in.AcpCommand) {
		return agent, nil
	}

	acpCommand, err := switchTarget(backend, in.AcpCommand)
	if err != nil {
		return nil, err
	}

	providerID := retainedProviderID(agent, backend)

	// Cheap check before taking the write lock; re-checked inside the tx.
	if running, runErr := AgentHasRunningSessions(agent.ID); runErr != nil {
		return nil, runErr
	} else if running {
		return nil, ErrAgentHasRunningSessions
	}

	tx, err := store.WriteBegin()
	if err != nil {
		return nil, err
	}
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }()

	runningIDs := runningSessionIDsIncludingGroupMembers()
	if running, err := anySessionOfAgentRunning(ctx, tx, agent.ID, runningIDs); err != nil {
		return nil, err
	} else if running {
		return nil, ErrAgentHasRunningSessions
	}

	var providerArg any
	if providerID != nil {
		providerArg = *providerID
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE agents SET
			backend = ?, acp_command = ?, provider_id = ?,
			models = '[]', preferred_model = '',
			thinking_effort = '', preferred_thinking_effort = '', thinking_effort_levels = '[]',
			preferred_config_options = '{}', preferred_mode = '',
			acp_initialized = 0,
			acp_available_modes = '[]', acp_thinking_efforts_by_model = '{}',
			acp_available_commands = '[]', acp_available_models = '[]',
			acp_config_options = '', acp_extra_config_options = '{}',
			acp_mcp_http = 0, acp_mcp_sse = 0,
			acp_delete_session_probed = 0, acp_delete_session_confirmed = 0,
			acp_fork_session_probed = 0, acp_fork_session_confirmed = 0,
			updated_at = CURRENT_TIMESTAMP
		WHERE id = ?`,
		backend, acpCommand, providerArg, agent.ID,
	); err != nil {
		return nil, fmt.Errorf("switch agent backend: update agent: %w", err)
	}

	// Every conversation restarts its native session on the new backend. The
	// takeover marker also forces resume=false for CLIs that would otherwise
	// `--continue` into whatever session they last ran in this directory.
	if _, err := tx.ExecContext(ctx, `
		UPDATE chat_sessions SET
			backend = ?,
			model = '',
			external_session_id = '',
			agent_takeover_from = ?,
			context_state = CASE
				WHEN context_state IS NULL OR context_state = '' THEN '{}'
				ELSE json_remove(context_state, '$.mode', '$.thinkingEffort', '$.usage')
			END,
			updated_at = CURRENT_TIMESTAMP
		WHERE agent_id = ? AND removed = 0`,
		backend, agent.Name, agent.ID,
	); err != nil {
		return nil, fmt.Errorf("switch agent backend: reset sessions: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("switch agent backend: commit: %w", err)
	}

	// After the commit: the old processes belong to the old backend.
	if agent.SupportsACP() {
		ai.GetACPConnManager().CloseConnsByAgentID(agent.ID)
	}
	// The transaction cleared the persisted fork capability; drop the in-process
	// "already probed" guard too, or the new backend would never be probed.
	ai.ResetForkProbe(agent.ID)
	// Forget what the OLD backend reported about this agent (its model list,
	// modes, thinking levels, commands). Without this the new backend inherits
	// the previous AI's answers, and its first handshake is skipped as "already
	// refreshed" — the agent then shows the old backend's models indefinitely.
	ai.GetAgentCapabilityRegistry().Forget(agent.ID)

	// Only the backend's own state is assigned here: every field that is a
	// property of the backend (model sources, provider protocols, login hints,
	// transport, the composed prompt …) is recomputed by UpdateAgent itself.
	updated := model.UpdateAgent(agent.ID, func(a *model.Agent) {
		a.Backend = backend
		a.AcpCommand = acpCommand
		a.ProviderID = providerID
		a.Models = nil
		a.PreferredModel = ""
		a.ThinkingEffort = ""
		a.ThinkingEffortLevels = nil
		a.PreferredThinkingEffort = ""
		a.PreferredConfigOptions = nil
		a.PreferredMode = ""
		a.ACPInitialized = false
	})
	slog.Info("agent backend switched", "agent", agent.ID, "from", agent.Backend, "to", backend)
	return updated, nil
}

// isSameBackend reports whether the requested backend is already in effect.
func isSameBackend(agent *model.Agent, backend, acpCmd string) bool {
	if agent.Backend != backend {
		return false
	}
	if backend != model.CustomACPBackend {
		return true
	}
	return agent.AcpCommand == strings.TrimSpace(acpCmd)
}

// switchTarget resolves the command a backend runs on. Whether the backend is
// the in-process one, and whether it has a registered spec, is a property of
// the backend itself and is derived by model.Agent when the agent is updated.
func switchTarget(backend, acpCmd string) (acpCommand string, err error) {
	spec := model.FindSpecByBackend(backend)
	if spec == nil && backend != model.CustomACPBackend {
		return "", fmt.Errorf("unknown backend %q", backend)
	}
	if spec != nil {
		return spec.AcpCommand, nil
	}
	cmd := strings.TrimSpace(acpCmd)
	if cmd == "" {
		return "", fmt.Errorf("custom ACP backend requires a command")
	}
	if len(cmd) > 4096 {
		return "", fmt.Errorf("ACP command is too long")
	}
	return cmd, nil
}

// retainedProviderID keeps the provider binding only when the new backend can
// use the same endpoint protocol. Otherwise the agent would point at a provider
// that injects the wrong environment variables.
func retainedProviderID(agent *model.Agent, backend string) *int64 {
	if agent.ProviderID == nil {
		return nil
	}
	if p := model.GetProvider(*agent.ProviderID); p != nil && model.ProviderEnvSupportedProvider(backend, p) {
		return agent.ProviderID
	}
	slog.Info("switch backend: clearing incompatible provider", "agent", agent.ID, "backend", backend, "provider", *agent.ProviderID)
	return nil
}
