package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"clawbench/internal/i18n"
	"clawbench/internal/model"
)

// ACPBackend implements the AIBackend interface using the Agent Client Protocol.
// Each ClawBench session gets its own dedicated agent process (one-to-one model).
//
//   - Each ClawBench session = one agent subprocess (acp-stdio)
//   - Agent processes are never idle-reaped
//   - If the process dies, it is respawned and the session is recovered via ResumeSession
//   - Cancel marks the connection as dead; next prompt triggers respawn + ResumeSession
type ACPBackend struct {
	agent *model.Agent // resolved agent config
}

// NewACPBackend creates a new ACPBackend for the given agent.
// The agent must have AcpCommand set (indicating ACP support).
func NewACPBackend(agent *model.Agent) (*ACPBackend, error) {
	if !agent.SupportsACP() {
		return nil, fmt.Errorf("acp backend: agent %q does not support acp-stdio transport (no acp_command)", agent.ID)
	}
	return &ACPBackend{agent: agent}, nil
}

// Name returns the backend identifier.
func (b *ACPBackend) Name() string {
	return b.agent.Backend
}

// ExecuteStream runs the ACP agent and returns a channel of streaming events.
//
// Flow: GetOrCreateConn → (ResumeSession or NewSession) → emit cached state → Prompt
// On peer disconnect during Prompt, automatically retries once after respawn + ResumeSession.
func (b *ACPBackend) ExecuteStream(ctx context.Context, req ChatRequest) (<-chan StreamEvent, error) { //nolint:gocognit,gocyclo // complex ACP protocol handler, refactoring would reduce readability
	ch := make(chan StreamEvent, streamChanSize)

	go func() {
		defer close(ch)

		streamStart := time.Now()

		// Step 1: Get or create a dedicated connection for this session
		mgr := GetACPConnManager()
		connStart := time.Now()
		if req.WorkDir == "" {
			slog.Warn("acp: WorkDir is EMPTY in ChatRequest, ACP process will inherit server CWD",
				slog.String("session_id", req.SessionID),
				slog.String("agent_id", b.agent.ID))
		}
		conn, isNew, err := mgr.GetOrCreateConn(ctx, b.agent, req.SessionID, req.WorkDir)
		slog.Info("acp: GetOrCreateConn done", "session_id", req.SessionID, "agent_id", b.agent.ID, "is_new", isNew, "elapsed", time.Since(connStart), "error", err)
		if err != nil {
			// The agent process may have just been killed (e.g. OOM/LMK), or a
			// stale-alive race caused LoadSession to hit a dead connection.
			// Retry once — a fresh respawn + LoadSession/ResumeSession usually
			// restores the session, so we don't fail the user's turn on a
			// transient disconnect.
			if isACPPeerDisconnected(err) {
				slog.Warn("acp: connection lost, retrying GetOrCreateConn once",
					"session_id", req.SessionID, "agent_id", b.agent.ID, "error", err)
				conn, isNew, err = mgr.GetOrCreateConn(ctx, b.agent, req.SessionID, req.WorkDir)
			}
			if err != nil && shouldStartFreshSession(err, req.HasConversationHistory) {
				// The session cannot be served as-is. Two cases reach here:
				//   - the agent said it no longer HAS the session (business
				//     error, e.g. opencode's -32602 "session not found" after a
				//     restart — issue #669). Its copy of the context is already
				//     gone, so a fresh session loses nothing that still exists;
				//     refusing instead leaves the user permanently unable to
				//     talk to that agent (a group member would never speak again).
				//   - a peer disconnect with no conversation history to preserve.
				// Rebuilding a session that DOES have history after a mere
				// disconnect is still forbidden (amnesia prevention) — that
				// case is surfaced as an error below.
				slog.Error("acp: session recovery failed, starting new session",
					"session_id", req.SessionID, "agent_id", b.agent.ID, "error", err)
				if fb := mgr.NewSessionFallback(ctx, b.agent, req.SessionID, req.WorkDir); fb != nil {
					conn, isNew, err = fb, true, nil
					forwardACPEvent(ch, sessionResetNotice())
				}
			}
		}
		if err != nil {
			// An Initialize timeout means the agent process never reached
			// protocol readiness. It is not a disconnect, so it was already
			// excluded from the retry above (isACPPeerDisconnected returns
			// false for it) — retrying the same handshake would just burn a
			// second full timeout. Surface it with its own reason so the UI
			// says "the agent failed to start" instead of the misleading
			// "AI backend exited abnormally", and without the raw SDK blob
			// (the cause is all JSON) that would otherwise reach the user.
			var initTimeout *acpInitTimeoutError
			if errors.As(err, &initTimeout) {
				slog.Error("acp: agent failed to initialize",
					"session_id", req.SessionID, "agent_id", b.agent.ID,
					"timeout", initTimeout.Timeout(), "error", err)
				forwardACPEvent(ch, StreamEvent{
					Type:        "error",
					Error:       fmt.Sprintf("The agent did not start within %s", initTimeout.Timeout()),
					Reason:      ReasonAgentInitTimeout,
					ErrorSource: "agent",
				})
				return
			}
			// ACP connection failed — surface the error directly.
			// Do NOT fall back to another implementation: an agent with an ACP
			// command runs over ACP, and silent fallback hides real problems
			// (e.g., NewSession timeout).
			if authErr := asACPAuthRequired(err); authErr != nil {
				// Some agents gate session creation on a signed-in account and
				// answer with a non-standard JSON-RPC code (Command Code uses
				// -32000 AUTH_REQUIRED). The raw SDK blob is unreadable and does
				// not tell the user what to do, so translate it into the login
				// instruction the agent's own docs give.
				slog.Warn("acp: agent requires login",
					"agent_id", b.agent.ID, "code", authErr.Code, "error", err)
				forwardACPEvent(ch, StreamEvent{
					Type:        "error",
					Error:       acpAuthRequiredMessage(b.agent, authErr),
					Reason:      ReasonAuthRequired,
					ErrorCode:   authErr.Code,
					ErrorSource: "agent",
					LoginCmd:    acpLoginCommand(b.agent),
					LoginHint:   acpLoginHint(b.agent),
					Backend:     b.agent.Backend,
					LoginQR:     acpLoginQRSupported(b.agent),
				})
				return
			}
			slog.Error("acp: connection failed", "agent_id", b.agent.ID, "error", err)
			forwardACPEvent(ch, StreamEvent{Type: "error", Error: fmt.Sprintf("acp: connection: %v", err), Reason: ReasonBackendExit})
			return
		}

		// A brand-new agent session has no context, so this turn must carry the
		// system prompt (skills, user identity, media rules). See
		// applyFreshSessionResumeRule.
		applyFreshSessionResumeRule(&req, isNew)

		acpSessionID := conn.AcpSID()

		// Sync autoApprove from DB to ACPConn before prompt,
		// so RequestPermission callbacks use the correct state.
		conn.SetAutoApprove(getSessionAutoApprove(req.SessionID))

		// Pre-apply user's mode/thinkingEffort/model selection to the SESSION
		// cache BEFORE emitting WS events, so the frontend sees the user's
		// choice (e.g. "plan") instead of the agent's default (e.g.
		// "bypassPermissions") during streaming. The actual RPC to set the
		// config is still done inside Prompt().
		//
		// Only the session cache is written. The agent-level capability
		// registry holds options, never a current value: it is shared by every
		// session of the agent, so writing this turn's pick there made another
		// session's config_update carry it (see SessionConfigState).
		if req.Mode != "" {
			conn.UpdateCachedCurrent("mode", req.Mode)
		}
		if req.ThinkingEffort != "" {
			conn.UpdateCachedCurrent("thought_level", req.ThinkingEffort)
		}
		// Model: without this the first model_list_update (emitted in step 2,
		// before Prompt applies the selection in step 3) reports the AGENT's
		// current model, so the picker would appear to ignore the user's choice
		// for one turn. applyExtractedState preserves a pre-existing selection
		// over the agent's default, so this is safe for new sessions too.
		if req.Model != "" {
			conn.UpdateCachedCurrent("model", req.Model)
		}

		// Step 2: Handle new vs recovered session
		slog.Info("acp perf: ExecuteStream.step2_emitSession_start", "session_id", req.SessionID, "is_new", isNew, "after_GetOrCreateConn", time.Since(streamStart))
		b.emitSessionAndCacheState(conn, isNew, ch)

		// Schedule delayed commands re-emit for CodeBuddy (plugin race fix, issue #383).
		// CodeBuddy's PluginManager finishes loading ~3s after NewSession, then sends
		// an updated AvailableCommandsUpdate with plugin skills. Re-emit commands after
		// codebuddyPluginLoadDelay so the frontend sees the complete list.
		var cancelCmdTimer func()
		if delay := commandsReEmitDelay(b.agent); delay > 0 {
			cancelCmdTimer = conn.ScheduleCommandsReEmit(ch, delay)
		}
		if cancelCmdTimer != nil {
			defer cancelCmdTimer()
		}

		// Step 3: Send prompt
		slog.Info("acp perf: ExecuteStream.step3_Prompt_start", "session_id", req.SessionID, "after_emitSession", time.Since(streamStart))
		// Skills are injected upstream in req.SystemPrompt by
		// service.AppendSkillsSection (see service/chat_request.go and
		// service/scheduler.go), so every entry point — chat and scheduled
		// tasks — sees the same table.
		promptBlocks := b.buildPromptBlocks(req)
		err = conn.Prompt(ctx, promptBlocks, ch, req)
		if err != nil {
			if ctx.Err() != nil {
				slog.Info("acp: prompt cancelled", "session_id", req.SessionID, "acp_sid", acpSessionID)
				forwardACPEvent(ch, StreamEvent{Type: "done"})
				return
			}

			// If the error is a retryable disconnect (peer disconnect or config-killed
			// connection), retry once after respawn + ResumeSession.
			//
			// agentNoRunError joins this set: the turn ended "successfully" but the
			// model was never called, which the ACP protocol cannot signal. The
			// connection has already been marked dead by Prompt, so the respawn
			// below is what actually clears the stuck agent.
			if isACPPeerDisconnected(err) || isConfigKilledConnection(err) || isAgentNoRun(err) {
				slog.Warn("acp: prompt failed, retrying after respawn",
					"session_id", req.SessionID, "acp_sid", acpSessionID, "error", err)

				// The first Prompt may have already streamed partial content events
				// into ch, which SessionExecutor has accumulated into blocks. The
				// retry Prompt will re-emit the full response from scratch, so those
				// stale blocks would be duplicated by AccumulateBlock. Send a
				// content_reset event so SessionExecutor clears its state before
				// processing the retry's output.
				forwardACPEvent(ch, StreamEvent{Type: "content_reset"})

				// If a config option killed the connection, skip that config on retry
				// to avoid crashing the respawned process with the same value.
				var configKilled *configKilledConnectionError
				if errors.As(err, &configKilled) {
					switch configKilled.ConfigID() {
					case "model":
						slog.Warn("acp: skipping model config on retry (caused previous crash)",
							"model", configKilled.Value(), "session_id", req.SessionID)
						req.Model = ""
					case "thinkingEffort":
						slog.Warn("acp: skipping thinking_effort config on retry (caused previous crash)",
							"thinking_effort", configKilled.Value(), "session_id", req.SessionID)
						req.ThinkingEffort = ""
					case "mode":
						slog.Warn("acp: skipping mode config on retry (caused previous crash)",
							"mode", configKilled.Value(), "session_id", req.SessionID)
						req.Mode = ""
					}
				}

				conn2, isNew2, retryErr := mgr.GetOrCreateConn(ctx, b.agent, req.SessionID, req.WorkDir)
				if retryErr != nil {
					forwardACPEvent(ch, StreamEvent{Type: "error", Error: fmt.Sprintf("acp: prompt: %v (retry respawn failed: %v)", err, retryErr), Reason: ReasonBackendExit})
					return
				}
				// Re-emit session/cache state for the respawned connection
				b.emitSessionAndCacheState(conn2, isNew2, ch)
				// Re-sync autoApprove for the respawned connection
				conn2.SetAutoApprove(getSessionAutoApprove(req.SessionID))
				// The retry may also have landed on a brand-new session (the
				// pool entry can be gone, or the persisted id cleared), and a
				// new session needs the system prompt like the first attempt.
				applyFreshSessionResumeRule(&req, isNew2)
				promptBlocks2 := b.buildPromptBlocks(req)
				retryPromptErr := conn2.Prompt(ctx, promptBlocks2, ch, req)
				if retryPromptErr != nil {
					if ctx.Err() != nil {
						slog.Info("acp: prompt cancelled after retry", "session_id", req.SessionID)
						forwardACPEvent(ch, StreamEvent{Type: "done"})
						return
					}
					// A retry that again ran no model means the agent is
					// reproducibly skipping the turn — surface it as such (with
					// its own reason code) instead of a generic backend exit, so
					// the user gets the actionable message rather than a
					// misleading "AI returned no content".
					if isAgentNoRun(retryPromptErr) {
						slog.Error("acp: agent ran no model request on both attempts",
							"session_id", req.SessionID,
							"original_error", err.Error(),
							"retry_error", retryPromptErr.Error())
						forwardACPEvent(ch, StreamEvent{
							Type:        "warning",
							Content:     "The agent did not run this request",
							Reason:      ReasonAgentNoRun,
							ErrorSource: "agent",
						})
						forwardACPEvent(ch, StreamEvent{Type: "done"})
						return
					}
					slog.Error("acp: retry also failed after respawn",
						"session_id", req.SessionID,
						"original_error", err.Error(),
						"retry_error", retryPromptErr.Error())
					forwardACPEvent(ch, StreamEvent{Type: "error", Error: fmt.Sprintf("acp: prompt: %v (retry also failed: %v)", err, retryPromptErr), Reason: ReasonBackendExit})
					return
				}
				// Retry succeeded
				forwardACPEvent(ch, StreamEvent{Type: "done"})
				return
			}

			// Non-fatal prompt error (e.g., API returned malformed response,
			// agent cancelled the turn). The agent process is still alive and
			// the connection is usable — surface as an amber warning card so
			// the user can retry without losing the session.
			//
			// Extract human-readable error message from ACP RequestError.
			// RequestError.Error() returns the full JSON blob which is not
			// useful to the end user — we want the code and just the .Message
			// field (e.g. "Internal error: Upstream request failed: [invalid_request_error] Insufficient Balance").
			acpErrCode, acpHTTPStatus := acpErrorDetails(err)
			// A prompt error that says "out of credit" is classified separately:
			// the remedy is the user's, and auto-continue must not re-send it.
			// OpenCode answers this over ACP as -32603 whose data carries
			// errorName=provider.quota (verified against 2.2.6).
			warn := StreamEvent{
				Type:        "warning",
				Content:     acpErrorText(err),
				Reason:      promptErrorReason(err),
				ErrorCode:   acpErrCode,
				HTTPStatus:  acpHTTPStatus,
				ErrorSource: "agent",
			}
			if warn.Reason == ReasonAuthRequired {
				acpAuthFields(&warn, b.agent)
			}
			forwardACPEvent(ch, warn)
			forwardACPEvent(ch, StreamEvent{Type: "done"})
			return
		}

		// Step 4: Prompt completed normally
		slog.Info("acp perf: ExecuteStream.step4_done", "session_id", req.SessionID, "total_elapsed", time.Since(streamStart))
		forwardACPEvent(ch, StreamEvent{Type: "done"})
	}()

	return ch, nil
}

// emitSessionAndCacheState emits session_capture + cached ACP state events to the stream channel.
func (b *ACPBackend) emitSessionAndCacheState(conn *ACPConn, isNew bool, ch chan<- StreamEvent) {
	acpSessionID := conn.AcpSID()

	if isNew {
		// New session — emit session_capture for handler to persist ACP session ID
		forwardACPEvent(ch, StreamEvent{Type: "session_capture", Content: acpSessionID})
		conn.CacheNewSessionState()
	} else {
		conn.MergeResumedSessionState()
	}

	// Emit mode/thinking/model state on every stream start so the frontend
	// can populate chips regardless of whether the session is new or resumed.
	conn.EmitSessionStateEvents(ch)

	// config_update is still re-emitted every stream because the frontend
	// resets config state on session switch and config covers more than just mode.
	// Its current value comes from THIS session (SessionConfigState), never from
	// the agent-level registry.
	if configState := conn.SessionConfigState(); configState != nil {
		slog.Debug("acp: re-emitting cached config_update", "config_id", configState.ConfigID, "current", configState.CurrentID)
		forwardACPEvent(ch, StreamEvent{Type: "config_update", Config: configState})
	}

	// Emit commands_update if cached from available_commands_update.
	conn.EmitCommandsUpdate(ch)

	// Re-emit cached plan state so the frontend populates the plan panel
	// on reconnect/respawn without waiting for a new plan_update event.
	if planState := conn.GetCachedPlanState(); planState != nil {
		forwardACPEvent(ch, StreamEvent{Type: "plan_update", Plan: planState})
	}

	// Re-emit the cached Agent Team snapshot so the team panel repopulates on
	// reconnect/respawn. Unlike the plan, no per-turn reset clears it, so a
	// session with a live team keeps showing it across turns.
	if teamState := conn.GetCachedTeamState(); teamState != nil {
		forwardACPEvent(ch, StreamEvent{Type: "team_update", Team: teamState})
	}
}

// shouldNewSessionFallback reports whether a failed session recovery should
// fall back to a brand-new session. We only do so when the session has NO
// conversation history at all (no user or assistant messages). If the session
// already has any messages, rebuilding it with a fresh ACP session would drop
// the agent's memory of the prior conversation — so instead we surface the
// error and let the user retry, preserving the original session mapping.
func shouldNewSessionFallback(hasHistory bool) bool {
	return !hasHistory
}

// applyFreshSessionResumeRule marks a request that will run on a BRAND-NEW agent
// session as a non-resume, so the turn carries the system prompt (skills, user
// identity, media rules).
//
// Resume only suppresses that re-injection, and its other consumers are CLI-side,
// so clearing it here has no other effect. It must be applied at every point that
// can hand back a fresh session: the first connection, a rebuild after the agent
// lost the old session, and a prompt-retry respawn.
//
// The prompt may already carry the user-identity section (BuildChatRequest puts it
// there for turns that look like a resume); one duplicated section is harmless
// next to sending no system prompt at all.
func applyFreshSessionResumeRule(req *ChatRequest, isNew bool) {
	if isNew {
		req.Resume = false
	}
}

// sessionResetNotice builds the user-visible warning emitted when a turn
// continues on a brand-new session because the agent no longer had the old one.
//
// The reason is ReasonSessionReset, NOT ReasonBackendExit: this turn is about to
// run normally, so auto-continue must not re-send it (which would duplicate the
// answer) and a group member's turn must still count as clean (its seen_cursor
// advances; an abnormal result would re-inject the same context next round).
// The text is localized here because the frontend renders the block's Text
// whenever it has no i18n label for the reason.
func sessionResetNotice() StreamEvent {
	return StreamEvent{
		Type:    "warning",
		Content: i18n.T(i18n.LocalizerForLocale(model.Language), "ACPSessionRecoveredNew"),
		Reason:  ReasonSessionReset,
	}
}

// shouldStartFreshSession reports whether a failed session recovery may be
// retried immediately on a brand-new session.
//
// The amnesia rule is not abandoned here — it is refined by WHAT the agent said:
//
//   - "The session does not exist" (errSessionGone) means the agent's copy of the
//     context is already gone. There is nothing left to preserve, so starting
//     fresh loses nothing, while refusing leaves the session permanently broken
//     (issue #669: a group member whose in-memory session died with the backend
//     process could never speak again).
//   - Any other failure keeps the old rule: only a peer disconnect on a session
//     with NO history may be rebuilt, because there a retry could still recover
//     the conversation and rebuilding would lose it.
func shouldStartFreshSession(err error, hasHistory bool) bool {
	if err == nil {
		// isACPPeerDisconnected dereferences the error.
		return false
	}
	if errors.Is(err, errSessionGone) {
		return true
	}
	return isACPPeerDisconnected(err) && shouldNewSessionFallback(hasHistory)
}

// acpErrorText formats an ACP error for the UI warning banner, preserving both
// the JSON-RPC error code and the human-readable message. For a RequestError we
// emit "ACP error <code>: <message>" instead of err.Error()'s raw JSON blob
// (which is noisy and unhelpful to the end user). Non-RequestError errors fall
// through to err.Error() unchanged.
//
// A RawRPCError (raw JSON-RPC side channel) is formatted the same way, but its
// data.details is PREFERRED over the generic message: agents put the actionable
// cause there (Hermes: "GitHub Copilot is not connected: ... `hermes auth add
// github-copilot`"), and the frontend renders only this text for a
// request_failed warning — the structured error_detail is not appended for that
// reason, so folding details in here is what makes the message reach the user.
func acpErrorText(err error) string {
	var reqErr *acp.RequestError
	if errors.As(err, &reqErr) {
		return fmt.Sprintf("ACP error %d: %s", reqErr.Code, reqErr.Message)
	}
	var rawErr *RawRPCError
	if errors.As(err, &rawErr) {
		msg := rawErr.Message
		if detail := rawRPCErrorDetail(rawErr.Data); detail != "" {
			msg = detail
		}
		return fmt.Sprintf("ACP error %d: %s", rawErr.Code, msg)
	}
	return err.Error()
}

// rawRPCErrorDetail extracts a human-readable cause from a raw JSON-RPC error's
// data payload. Returns "" when there is nothing more specific than the generic
// message. Known shapes: {"details":"..."} and {"message":"..."}.
func rawRPCErrorDetail(data json.RawMessage) string {
	if len(data) == 0 {
		return ""
	}
	var payload struct {
		Details string `json:"details"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return ""
	}
	if details := strings.TrimSpace(payload.Details); details != "" {
		return details
	}
	return strings.TrimSpace(payload.Message)
}

// acpErrorDetails extracts the structured JSON-RPC error code and any upstream
// HTTP status from an ACP error. Returns (code, httpStatus) with zero values
// when the error carries no such information. The HTTP status is parsed from
// the RequestError.Data blob (e.g. CodeBuddy refusal payloads embed
// {"httpStatus":500} there); when absent, code is still surfaced so the
// frontend can display "ACP error -32603" even without an HTTP status.
//
// A RawRPCError (raw channel) contributes its code the same way, so a failed
// session/set_model shows "-32602" on the warning card.
func acpErrorDetails(err error) (code int, httpStatus int) {
	var rawErr *RawRPCError
	if errors.As(err, &rawErr) {
		return rawErr.Code, 0
	}
	var reqErr *acp.RequestError
	if !errors.As(err, &reqErr) {
		return 0, 0
	}
	if len(reqErr.Data) == 0 {
		return reqErr.Code, 0
	}
	// Try known shapes: {"httpStatus":500} or {"details":"... httpStatus=500 ..."}.
	if dataMap := acpErrorDataMap(reqErr.Data); dataMap != nil {
		if hs, ok := dataMap["httpStatus"].(float64); ok {
			httpStatus = int(hs)
		}
	}
	return reqErr.Code, httpStatus
}

// Ensure compile-time interface compliance
var _ AIBackend = (*ACPBackend)(nil)

// promptErrorReason picks the warning reason for a non-fatal prompt error.
//
// Quota/limit failures get their own reason because the remedy belongs to the
// user and auto-continue must not re-send them (see retryableWarningReasons).
func promptErrorReason(err error) string {
	if isACPQuotaError(err) {
		return ReasonQuotaExhausted
	}
	if isACPAuthError(err) {
		return ReasonAuthRequired
	}
	return ReasonRequestFailed
}

// isACPAuthError reports whether a prompt error means the agent has no usable
// credential. Some agents start the session happily and only fail at request
// time, so there is no -32000 to catch: oh-my-pi answers -32603 with the
// provider's own "401 invalid api key" text (and usually an httpStatus of 401
// in the error data). Without this the banner would show a raw provider blob
// and offer a retry that cannot possibly work.
func isACPAuthError(err error) bool {
	if _, httpStatus := acpErrorDetails(err); httpStatus == 401 {
		return true
	}
	return isAuthErrorText(acpErrorText(err))
}

// acpAuthFields copies the backend's sign-in affordance onto an auth event, so a
// prompt-time auth failure gets the same "copy the login command" banner as a
// connection-time AUTH_REQUIRED.
func acpAuthFields(evt *StreamEvent, agent *model.Agent) {
	evt.LoginCmd = acpLoginCommand(agent)
	evt.LoginHint = acpLoginHint(agent)
	evt.Backend = agent.Backend
	evt.LoginQR = acpLoginQRSupported(agent)
}

// isACPQuotaError reports whether a prompt error means the account is out of
// credit or over its plan limit, i.e. the user must act before a retry can
// possibly succeed.
//
// Recognized shapes (verified against opencode 2.2.6):
//   - HTTP 402 in the RequestError data, or
//   - data.errorName naming one of OpenCode's own limit types
//     (provider.quota / provider.rate-limit / …), or
//   - a message containing one of the limit phrases.
//
// The agent's own error text is scanned ONLY here, on the transport-level error
// object. Assistant content is never inspected, so a model discussing quotas
// cannot trip this.
//
// NOTE on provider.rate-limit: it is treated as non-retryable because the agent
// has already exhausted its own retry budget by the time it reports a prompt
// error (measured: opencode retries a persistent 429 eleven times over ~85s
// before returning). That is verified for opencode only; other agents are
// assumed to behave the same, and the worst case of being wrong is that the
// user retries by hand instead of automatically.
func isACPQuotaError(err error) bool {
	var reqErr *acp.RequestError
	if !errors.As(err, &reqErr) {
		return false
	}
	// Data may be a map OR a JSON-encoded string (see acpErrorDetails), so the
	// structured fields are read through a normalizer rather than a bare type
	// assertion — otherwise the 402/errorName fast paths silently do nothing for
	// the string form and only the text match remains.
	data := acpErrorDataMap(reqErr.Data)
	if hs, ok := data["httpStatus"].(float64); ok && int(hs) == 402 {
		return true
	}
	if name, ok := data["errorName"].(string); ok && OpenCodeLimitTypes[strings.ToLower(name)] {
		return true
	}
	haystack := reqErr.Message + " " + string(reqErr.Data)
	return isLimitErrorText(haystack)
}

// acpErrorDataMap normalizes a RequestError's Data into a map. The SDK keeps
// the payload as raw JSON (v0.20), and some agents double-encode it — the
// payload is a JSON string that holds the JSON object.
func acpErrorDataMap(data json.RawMessage) map[string]any {
	if len(data) == 0 {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err == nil {
		return m
	}
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil
	}
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil
	}
	return m
}

// acpAuthRequiredCode is ACP's AuthenticationRequired error code. It sits in
// the -32000..-32099 range the ACP schema reserves for protocol-level errors
// (below JSON-RPC's own -32700..-32603), and the SDK exposes it as
// acp.NewAuthRequired. Command Code returns it from session/new when no account
// credential is present (cli.mjs hn.AUTH_REQUIRED = -32000).
const acpAuthRequiredCode = -32000

// asACPAuthRequired returns the underlying JSON-RPC error when err reports
// "authentication required", or nil.
//
// The error reaching here has been wrapped several times by the connection
// layer ("acp: session/new: {...}"), so this uses errors.As rather than a string
// match — the code is the only stable signal (the message text is the agent's
// own wording and may change).
func asACPAuthRequired(err error) *acp.RequestError {
	var reqErr *acp.RequestError
	if errors.As(err, &reqErr) && reqErr.Code == acpAuthRequiredCode {
		return reqErr
	}
	return nil
}

// acpAuthRequiredMessage renders the user-facing login instruction for an agent
// that refused the session because nobody is signed in.
//
// The command comes from the backend spec so the message names the real binary
// (e.g. `cmdc login`). Agents that do not declare LoginCmd fall back to a
// generic instruction plus the agent's own message, which is still far more
// useful than the raw JSON-RPC blob.
func acpAuthRequiredMessage(agent *model.Agent, reqErr *acp.RequestError) string {
	loc := i18n.LocalizerForLocale(model.Language)
	command := acpLoginCommand(agent)
	if command == "" {
		// No declared login command: keep the agent's own wording, which usually
		// names its CLI ("Run `cmd login` in a terminal first."). Joined with a
		// space rather than ":" or "()": both halves are already complete
		// sentences ending in a period, so any extra separator double-punctuates.
		return fmt.Sprintf("%s %s", i18n.T(loc, "ACPAuthRequiredGeneric"), reqErr.Message)
	}
	return i18n.T(loc, "ACPAuthRequired", map[string]interface{}{"Command": command})
}

// acpLoginCommand returns the backend's declared sign-in command, or "".
//
// Exported only to this package's event construction: the command is sent as a
// STRUCTURED field alongside the message so the client can offer "copy the
// command" instead of scraping it back out of localized prose (which breaks the
// moment the wording changes or the locale differs).
func acpLoginCommand(agent *model.Agent) string {
	if agent == nil {
		return ""
	}
	return model.BackendLoginCmd(agent.Backend)
}

// acpLoginQRSupported reports whether the backend can sign in from inside the
// app (a QR the client can render) rather than only through a terminal command.
// It is a separate field on the event because the two answers come from
// different spec fields and the client renders different actions for them.
func acpLoginQRSupported(agent *model.Agent) bool {
	if agent == nil {
		return false
	}
	spec := model.FindSpecByBackend(agent.Backend)
	return spec != nil && spec.QRLoginCmd != ""
}

// acpLoginHint returns the backend-declared sign-in instruction carried on an
// auth_required event. Empty for agents without a backend spec (custom ACP).
func acpLoginHint(agent *model.Agent) string {
	if agent == nil {
		return ""
	}
	return model.BackendLoginHint(agent.Backend)
}
