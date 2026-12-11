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
	if agent.Backend == backend && (backend != model.CustomACPBackend || agent.AcpCommand == strings.TrimSpace(in.AcpCommand)) {
		return agent, nil
	}

	spec := model.FindSpecByBackend(backend)
	if spec == nil && backend != model.CustomACPBackend {
		return nil, fmt.Errorf("unknown backend %q", backend)
	}

	acpCommand := ""
	builtin := false
	if spec != nil {
		acpCommand = spec.AcpCommand
		builtin = spec.Builtin
	} else {
		acpCommand = strings.TrimSpace(in.AcpCommand)
		if acpCommand == "" {
			return nil, fmt.Errorf("custom ACP backend requires a command")
		}
		if len(acpCommand) > 4096 {
			return nil, fmt.Errorf("ACP command is too long")
		}
	}

	// Keep the provider binding only when the new backend can use the same
	// endpoint protocol. Otherwise the agent would point at a provider that
	// injects the wrong environment variables.
	var providerID *int64
	if agent.ProviderID != nil {
		if p := model.GetProvider(*agent.ProviderID); p != nil && model.ProviderEnvSupportedProvider(backend, p) {
			providerID = agent.ProviderID
		} else {
			slog.Info("switch backend: clearing incompatible provider", "agent", agent.ID, "backend", backend, "provider", *agent.ProviderID)
		}
	}

	// Cheap check before taking the write lock; re-checked inside the tx.
	if running, err := AgentHasRunningSessions(agent.ID); err != nil {
		return nil, err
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
			thinking_effort_by_model = '{}', preferred_config_options = '{}', preferred_mode = '',
			acp_initialized = 0,
			acp_available_modes = '[]', acp_thinking_efforts_by_model = '{}',
			acp_available_commands = '[]', acp_available_models = '[]',
			acp_config_options = '', acp_extra_config_options = '{}',
			acp_mcp_http = 0, acp_mcp_sse = 0,
			acp_delete_session_probed = 0, acp_delete_session_confirmed = 0,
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

	updated := model.UpdateAgent(agent.ID, func(a *model.Agent) {
		a.Backend = backend
		a.AcpCommand = acpCommand
		a.ProviderID = providerID
		a.Models = nil
		a.PreferredModel = ""
		a.ThinkingEffort = ""
		a.ThinkingEffortLevels = nil
		a.PreferredThinkingEffort = ""
		a.ThinkingEffortByModel = nil
		a.PreferredConfigOptions = nil
		a.PreferredMode = ""
		a.ACPInitialized = false
		a.BuiltinBackend = builtin
		a.BackendHasSpec = spec != nil
		a.SupportsMidTurn = model.BackendSupportsMidTurn(backend)
		a.SupportsQRLogin = model.BackendSupportsQRLogin(backend)
		a.LoginHint = model.BackendLoginHint(backend)
		a.Transport = a.DeriveTransport()
		a.RuntimeSystemPrompt = model.ComposeSystemPrompt(a.CustomSystemPrompt, a.BuiltinBackend)
	})
	slog.Info("agent backend switched", "agent", agent.ID, "from", agent.Backend, "to", backend)
	return updated, nil
}
