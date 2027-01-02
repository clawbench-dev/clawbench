package ai

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"clawbench/internal/model"
)

// ---------------------------------------------------------------------------
// ACPConn Prompt — send prompts and apply config options
// ---------------------------------------------------------------------------

// ErrUserStoppedTurn marks an explicit stop, including "interrupt and send".
// Ordinary context cancellation also occurs during shutdown and internal cleanup.
var ErrUserStoppedTurn = errors.New("user stopped turn")

// configOptionSpec describes a config option to set before a prompt.
type configOptionSpec struct {
	configID string // "model", "thinkingEffort", "mode", or an agent-declared id
	value    string // the value from ChatRequest
	label    string // log label, e.g. "model", "thinking_effort", "mode"
	// isBool marks an agent-declared boolean option, which must be sent with the
	// boolean form of the RPC (a string value is rejected).
	isBool bool
	// updateCurrent mirrors the value into the session cache so the drawer's
	// current selection follows without waiting for the agent's notification.
	// Only set for agent-declared options: mode/model/effort have their own
	// bookkeeping below.
	updateCurrent bool
}

// Prompt sends a prompt on the ACP session and forwards events to streamCh.
//
//nolint:gocognit,gocyclo // 会话内 prompt 的整条状态机（重放等待、后台轮、看门狗、取消），顺序分支多，拆分反而打散 defer 与超时约束
func (c *ACPConn) Prompt(ctx context.Context, prompt []acp.ContentBlock, streamCh chan<- StreamEvent, req ChatRequest) error {
	promptTotalStart := time.Now()
	defer func() {
		slog.Info("acp perf: Prompt.total", "clawbench_sid", c.clawbenchSID, "elapsed", time.Since(promptTotalStart))
	}()

	// If a LoadSession replay (sync or acp-load) is in progress, wait for it to
	// finish before sending this prompt. Otherwise loadSessionActive would hijack
	// this prompt's SessionUpdate notifications into the replay buffer instead of
	// routing them to the live stream (streamCh), so the user's reply would never
	// surface. Wait, then proceed — do not corrupt the ongoing replay.
	if err := c.waitForLoadSessionDone(); err != nil {
		return err
	}

	c.mu.Lock()
	client := c.client
	conn := c.conn
	acpSID := c.acpSID
	c.lastUsed = time.Now()
	c.mu.Unlock()
	if conn == nil || acpSID == "" {
		return fmt.Errorf("acp: connection not initialized")
	}

	var background *promptBackgroundWork
	routeRegistered := client != nil
	if client != nil {
		slog.Info("acp conn: RegisterSession starting", "clawbench_sid", c.clawbenchSID, "acp_sid", acpSID)
		var release func()
		var err error
		background, release, err = client.registerPrompt(ctx, acpSID, streamCh)
		if err != nil {
			return err
		}
		defer release()
		defer func() {
			if routeRegistered {
				client.UnregisterSession(acpSID)
			}
		}()
	}

	// Clear stale plan state from the previous turn
	c.SetCachedPlanState(nil)

	// Reset the per-turn _meta extension accumulator so stale metadata from a
	// previous turn cannot leak into this one's message-level metadata.
	c.getAndClearMetaAccum()
	// Reset the per-turn requestId set for the same reason: it must describe
	// THIS turn only, since it becomes the replay baseline when the turn
	// completes (see ACPConn.turnRequestIDs).
	c.resetTurnRequestIDs()
	c.resetThinkingCloseState()

	// Reset the stall baseline and in-flight tool state for this turn so the
	// watchdog counts progress from now, and a leftover in-flight tool from a
	// previous turn can't suppress it. Both timestamps are set: the any-event
	// one feeds the idle sweep, the model-progress one feeds the stall
	// watchdog (housekeeping notifications must not count as progress).
	c.TouchSessionUpdate()
	c.TouchModelProgress()
	c.SetToolInFlight(false)
	// Reset the per-turn model-output counter: a turn that ends with
	// stopReason=end_turn but zero output events never ran the model.
	c.ResetTurnOutput()
	// Allow one compaction report for this turn. A long session can compact more
	// than once, and each compaction needs its own re-injection on the following
	// turn — a latch that stayed set after the first would swallow the second.
	// Clears the pending usage-drop retry too: it describes the PREVIOUS turn's
	// compaction, which has already had its turn to be delivered.
	c.ClearCompactionState()

	// Apply config options: model, thinkingEffort, mode
	// Each is skipped if unchanged or unsupported; if a config kills the connection,
	// we return a configKilledConnectionError so the caller can retry.
	// Config ids are resolved to what the agent itself advertised
	// (resolveWireConfigID) with the historical hardcoded ids as fallback —
	// agents differ (claude-agent-acp: "effort" vs legacy "thinkingEffort").
	//
	// Model goes first (as before) but through its own dispatch: a backend may
	// honor session/set_model instead of a "model" config option, in which case
	// the config-option path would silently do nothing. See applyModelSelection.
	if err := c.applyModelSelection(ctx, acpSID, req.Model); err != nil {
		return err
	}
	if err := c.applyTurnConfigOptions(ctx, acpSID, req); err != nil {
		return err
	}

	// Send prompt. DO NOT add a hard timeout here — see acp_pool.go for rationale.
	// Create a derived context that can be cancelled when the process dies,
	// so conn.Prompt doesn't hang indefinitely if the agent is killed.
	promptCtx, promptCancel := context.WithCancel(ctx)
	chain := newPromptChain(promptCtx, func(ctx context.Context, blocks []acp.ContentBlock) (acp.PromptResponse, error) {
		return conn.Prompt(ctx, acp.PromptRequest{SessionId: acp.SessionId(acpSID), Prompt: blocks})
	})
	// Start the first leg BEFORE the chain is visible on the connection, so a
	// concurrent SteerPrompt always finds a running prompt to chain onto.
	firstLeg := chain.start(prompt)
	c.mu.Lock()
	c.promptCancel = promptCancel
	c.promptChain = chain
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.promptCancel = nil
		c.promptChain = nil
		c.mu.Unlock()
		promptCancel()
		chain.wait()
	}()

	// No-progress watchdog: conn.Prompt has no hard timeout (the agent process
	// is expected to send SessionUpdates), and the idle sweep skips running
	// sessions, so a hung-but-alive agent would otherwise block the session
	// forever. If the prompt makes no progress (no SessionUpdate and no
	// in-flight tool) for the stall window, cancel the prompt and kill the
	// agent process so the connection is not reused in its stuck state.
	stopWatchdog := c.startStallWatchdog(promptCtx, func() {
		promptCancel()
		c.killAndMarkDead() // kill process but preserve acpSID for recovery
	})
	defer stopWatchdog()

	promptStart := time.Now()
	slog.Info("acp conn: conn.Prompt starting", "clawbench_sid", c.clawbenchSID, "acp_sid", acpSID)
	// A mid-turn message can take the turn over from this prompt, so the response
	// that ends the turn is the last one of the chain, not necessarily the first.
	var handedOver *acp.Usage
	resp, err := chain.finish(firstLeg, func(superseded acp.PromptResponse) {
		handedOver = c.noteHandedOverPrompt(handedOver, superseded)
	})
	c.applyHandedOverUsage(handedOver, &resp, err)
	slog.Info("acp conn: conn.Prompt done", "clawbench_sid", c.clawbenchSID, "acp_sid", acpSID, "elapsed", time.Since(promptStart), "error", err)

	if err != nil {
		if ctx.Err() != nil {
			slog.Info("acp conn: prompt cancelled", "clawbench_sid", c.clawbenchSID, "acp_sid", acpSID)
			// A cancelled turn still consumed tokens and credit. The agent has
			// already billed for every model call it made before the cancel
			// landed, and the per-turn accumulator holds those figures — but
			// the PromptResponse that normally carries them never arrives, so
			// without this the whole turn is dropped from the ledger (measured
			// on a production DB: 1672 cancelled assistant messages, 1287 with
			// an all-zero metadata row and only 11 with real usage).
			c.emitCancelledTurnUsage(streamCh)
			c.handlePromptCancel(conn)
			return ctx.Err()
		}
		return c.classifyPromptError(err, conn, acpSID)
	}

	c.emitRefusalWarningIfRefused(resp, streamCh, acpSID)

	// A structurally successful turn that produced no output and billed no
	// tokens means the agent accepted the prompt but never ran the model. The
	// ACP protocol cannot express this (StopReason has no "skipped" value and
	// PromptResponse carries no content field), so it is inferred here.
	//
	// Treated as a retryable connection failure rather than an empty answer:
	// retrying the same prompt against the same unhealthy agent fails again,
	// while respawning the agent and resuming the session fixes it. Checked
	// BEFORE emitPromptTailMetadata because that call consumes the accumulated
	// _meta — and its stale trace fields would otherwise be persisted as if
	// this turn had really completed.
	//
	// Slash commands are exempt: ACP agents route them to their own
	// CommandExecutor instead of the LLM, so "no model output" is the expected
	// result there and respawning would be wrong. Agents normally emit their
	// command output as a chunk (which also trips the output counter), but a
	// command that prints nothing must not be mistaken for a wedged agent.
	if !IsACPSlashCommand(promptText(prompt)) {
		if in, out, total := promptResponseTokens(resp, c); looksLikeAgentNoRun(string(resp.StopReason), c.TurnOutputEvents(), in, out, total) {
			slog.Error("acp conn: turn produced no model output",
				"clawbench_sid", c.clawbenchSID, "acp_sid", acpSID,
				"stop_reason", resp.StopReason,
				"elapsed", time.Since(promptStart))
			// Kill the agent so the caller's retry respawns it and recovers the
			// session via ResumeSession. acpSID is preserved for that recovery.
			c.killAndMarkDead()
			return &agentNoRunError{stopReason: string(resp.StopReason), wallMs: int(time.Since(promptStart).Milliseconds())}
		}
	}

	if resp.StopReason == acp.StopReasonEndTurn && background != nil {
		await := client.detachBackground && (req.AwaitBackground || getSessionCruise(c.clawbenchSID))
		detach := client.detachBackground && !await && background.commands == nil
		if detach {
			for {
				cleanup, detached := client.tryDetachPrompt(acpSID, background, func(emit func(StreamEvent)) {
					c.emitPromptTailMetadataTo(resp, emit)
				})
				if detached {
					routeRegistered = false
					stopWatchdog()
					cleanup()
					return nil
				}
				if err = background.waitFor(promptCtx, conn.Done(), true, false); err != nil {
					break
				}
			}
		} else {
			err = background.waitFor(promptCtx, conn.Done(), false, await)
		}
		if err != nil {
			if ctx.Err() != nil {
				stopWatchdog()
				resp.StopReason = acp.StopReasonCancelled
				c.cancelBackgroundReply(ctx, client, conn, acpSID, background, detach)
			}
			// An accepted prompt must never be retried on a follow-up disconnect.
			err = fmt.Errorf("%w: %w", errBackgroundFollowup, err)
		}
	}
	c.emitPromptTailMetadata(resp, streamCh)
	return err
}

// registerPrompt reserves the route while checking both possible sources of
// session/cancel. The SDK can still be writing a foreground cancel after the
// service releases its runner, and an adopted turn can reserve its own write.
func (c *ClawBenchACPClient) registerPrompt(ctx context.Context, sid string, ch chan<- StreamEvent) (*promptBackgroundWork, func(), error) {
	for {
		c.mu.Lock()
		if err := ctx.Err(); err != nil {
			c.mu.Unlock()
			return nil, nil, err
		}
		if c.lifetime.Err() != nil {
			c.mu.Unlock()
			return nil, nil, errors.New("acp: peer disconnected before prompt")
		}
		pending := c.promptDone
		if pending == nil {
			pending = c.backgroundCancelDone
		}
		if pending == nil {
			done := make(chan struct{})
			c.promptDone = done
			work := c.registerSessionLocked(sid, ch)
			c.mu.Unlock()
			return work, func() {
				c.mu.Lock()
				c.promptDone = nil
				close(done)
				c.mu.Unlock()
			}, nil
		}
		c.mu.Unlock()
		select {
		case <-pending:
		case <-ctx.Done():
		case <-c.lifetime.Done():
		}
	}
}

func (c *ACPConn) cancelBackgroundReply(ctx context.Context, client *ClawBenchACPClient, conn *acp.ClientSideConnection, sid string, work *promptBackgroundWork, detach bool) {
	if errors.Is(context.Cause(ctx), ErrUserStoppedTurn) {
		client.mu.Lock()
		work.mu.Lock()
		owned := client.backgroundWork[sid] == work
		active, sawTurn := work.hasTurn(), work.sawTurn
		work.mu.Unlock()
		client.mu.Unlock()
		if !owned {
			return
		}
		if active {
			// The RPC returned successfully, so the SDK will not send a cancel.
			// Prompt still holds its slot through this write and route cleanup.
			sendBackgroundTurnCancel(client.lifetime, conn, sid)
		}
		// Its terminal frame can win the race with the stop. There is then
		// nothing to cancel on the wire, and no reason to kill the process.
		if sawTurn {
			return
		}
	}
	if detach || client.hasEarlierBackgroundWork(work) {
		return
	}
	// A prompt still waiting on finite background work retains the legacy stop.
	c.mu.Lock()
	if c.conn == conn {
		c.killAndMarkDeadLocked()
	}
	c.mu.Unlock()
}

// emitCancelledTurnUsage emits the turn-final metadata event for a prompt that
// was cancelled before its PromptResponse arrived.
//
// Everything else on this path already survived the cancel: partial content was
// streamed, tool calls were persisted, and the accumulated _meta (token
// counters, cache splits, credit) is still sitting in the per-turn accumulator.
// Only the PromptResponse — the sole carrier of the metadata event — is
// missing, so a cancelled turn used to reach chat_metadata as an all-zero row
// while the agent had already billed for it.
//
// Nothing is emitted when there is nothing to record: a turn cancelled before
// its first model call consumed nothing, and an all-zero metadata row would
// only inflate the message count in the stats panel.
//
// The event is forwarded like every other ACP event (non-blocking). The
// executor has usually already left its event loop by the time this runs, so
// the event waits in the channel buffer for Finalize's drain — which is why
// that drain must adopt metadata events, not just session_capture.
func (c *ACPConn) emitCancelledTurnUsage(streamCh chan<- StreamEvent) {
	meta := &Metadata{}

	// Cost: agents that report money (Claude, OpenCode) carry it on the final
	// usage_update of the turn, which reached cachedUsageState. Same guard as
	// the PromptResponse path — CodeBuddy's cost field holds credit, not money,
	// and is persisted through the accumulator below instead.
	backendID := c.BackendID()
	if cached := c.GetCachedUsageState(); cached != nil && cached.Cost > 0 && !costFieldCarriesCredit(backendID) {
		meta.CostUSD = cached.Cost
		meta.CostCumulative = true
		meta.CostSessionTotal = cached.Cost
	}

	acc := c.getAndClearMetaAccum()
	hasAccum := acc.HasData()
	if hasAccum {
		applyMetaExtractionToMetadata(meta, acc)
		// The cancel ends the turn's identity too: without promoting this
		// turn's requestId the replay filter keeps the PREVIOUS turn's
		// baseline, and the next turn's chunks can be mistaken for a replay.
		c.setLastCompletedRequestID(meta.RequestID)
	}
	if !hasAccum && meta.CostUSD <= 0 {
		return
	}

	// Report the cancel itself, so the record says why the turn ended instead
	// of looking like a truncated normal completion.
	meta.StopReason = string(acp.StopReasonCancelled)

	slog.Info("acp conn: cancelled turn usage",
		"clawbench_sid", c.clawbenchSID,
		"input_tokens", meta.InputTokens,
		"output_tokens", meta.OutputTokens,
		"total_tokens", meta.TotalTokens,
		"credit", meta.Credit,
		"cost_usd", meta.CostUSD)

	// This is the ONLY carrier of a cancelled turn's usage — the PromptResponse
	// that normally carries it never arrives — so it must not be dropped just
	// because the consumer is momentarily behind. `metadata` is not in
	// criticalStreamEvents (a dropped metadata event is normally cosmetic), and
	// the plain forwardACPEvent path would discard it on a full channel, which
	// is most likely exactly when a long turn was cancelled (largest backlog).
	//
	// Blocking is safe HERE because this runs on the caller's goroutine after
	// conn.Prompt returned, NOT on the SDK's shared notification goroutine
	// (that is what criticalEventBlockingSafe protects). emitCriticalStreamEvent
	// still tries a non-blocking send first, so the common case adds no latency.
	emitCriticalStreamEvent(streamCh, acpNotificationSource, StreamEvent{Type: "metadata", Meta: meta})
}

// promptText returns the concatenated text of the prompt's text blocks. Used to
// tell a slash command (which never reaches the model) from a real user prompt.
func promptText(blocks []acp.ContentBlock) string {
	var b strings.Builder
	for i := range blocks {
		if blocks[i].Text != nil {
			b.WriteString(blocks[i].Text.Text)
		}
	}
	return b.String()
}

// promptResponseTokens resolves the turn's token counters from the
// PromptResponse usage and, when that is absent, the accumulated per-turn _meta.
// CodeBuddy reports no PromptResponse.Usage at all (has_usage=false) and carries
// its counters on session/update _meta instead, so both sources must be checked
// before concluding a turn billed nothing.
func promptResponseTokens(resp acp.PromptResponse, c *ACPConn) (input, output, total int) {
	if resp.Usage != nil {
		input = int(resp.Usage.InputTokens)
		output = int(resp.Usage.OutputTokens)
	}
	accIn, accOut, accTotal := c.peekMetaAccumUsage()
	return max(input, accIn), max(output, accOut), max(input+output, accTotal)
}

// emitRefusalWarningIfRefused surfaces a structured warning event when the
// agent refused the prompt (stopReason="refusal" — model unresolvable, upstream
// error, or declined request). The agent streams NO content blocks for a
// refusal, so without this check the executor would classify the turn as
// "AI returned no content" (reason=empty) — a misleading dead-end that hides
// the real cause and offers no actionable error code.
func (c *ACPConn) emitRefusalWarningIfRefused(resp acp.PromptResponse, streamCh chan<- StreamEvent, acpSID string) {
	if resp.StopReason != acp.StopReasonRefusal {
		return
	}
	// The agent's own reason, when it reports one. A -32603 is a placeholder
	// that explains nothing; a backend that stashes the real cause in _meta
	// declares RefusalDetail and it is used instead.
	detail := ""
	if c.agent != nil {
		if b := acpBehavior(c.agent.Backend); b != nil && b.RefusalDetail != nil {
			detail = b.RefusalDetail(MetaAny(resp.Meta))
		}
	}
	slog.Warn("acp conn: prompt refused by agent",
		"clawbench_sid", c.clawbenchSID, "acp_sid", acpSID,
		"stop_reason", resp.StopReason, "detail", detail)
	httpStatus := acpHTTPStatusFromMeta(MetaAny(resp.Meta))
	forwardACPEvent(streamCh, StreamEvent{
		Type:        "warning",
		Content:     "AI request refused by the agent (model unavailable or upstream error)",
		Reason:      ReasonRefused,
		ErrorCode:   -32603, // JSON-RPC internal error (matches CodeBuddy refusal rpcCode)
		HTTPStatus:  httpStatus,
		ErrorSource: "agent",
		ErrorDetail: detail,
	})
}

// emitPromptTailMetadata emits the turn-final metadata event from a successful
// PromptResponse. PromptResponse.Usage (UNSTABLE) carries token counts and the
// ACP-standard stopReason (Claude/Codex report it here, e.g. "end_turn"), so
// when usage or _meta extensions are present the full metadata + usage_update
// pair is emitted. Without PromptResponse usage/meta, the accumulated per-agent
// _meta from session/update notifications (or the bare stopReason) is still
// persisted so the message record reflects why the turn ended.
func (c *ACPConn) emitPromptTailMetadata(resp acp.PromptResponse, streamCh chan<- StreamEvent) {
	c.emitPromptTailMetadataTo(resp, func(ev StreamEvent) { forwardACPEvent(streamCh, ev) })
}

func (c *ACPConn) emitPromptTailMetadataTo(resp acp.PromptResponse, emit func(StreamEvent)) {
	if resp.Usage != nil || len(resp.Meta) > 0 {
		c.emitPromptResponseUsageTo(resp.Usage, MetaAny(resp.Meta), resp.StopReason, emit)
		return
	}
	if acc := c.getAndClearMetaAccum(); acc != nil {
		// No PromptResponse usage/meta, but the turn accumulated per-agent _meta
		// extensions from session/update notifications (e.g. CodeBuddy usage).
		// Persist them so the message-level metadata reflects the turn.
		meta := &Metadata{}
		applyMetaExtractionToMetadata(meta, acc)
		if resp.StopReason != "" {
			meta.StopReason = string(resp.StopReason)
		}
		// Record this turn's requestId as the completed-turn baseline for the
		// replayed-chunk filter in mapACPSessionUpdate (see lastCompletedRequestID).
		c.setLastCompletedRequestID(meta.RequestID)
		emit(StreamEvent{Type: "metadata", Meta: meta})
		return
	}
	if resp.StopReason != "" {
		// No usage/meta at all (rare), but still persist the stop reason so the
		// message record is complete.
		emit(StreamEvent{Type: "metadata", Meta: &Metadata{
			StopReason: string(resp.StopReason),
		}})
	}
}

// classifyPromptError maps a conn.Prompt error to the appropriate wrapped
// error. When the agent process is dead the crash diagnostics are collected
// and appended so the caller can surface exit code/signal/stderr; a stale
// prompt is prevented from killing a respawned connection via
// markDeadIfCurrent (only clears alive if still the active connection).
func (c *ACPConn) classifyPromptError(err error, conn *acp.ClientSideConnection, acpSID string) error {
	if !c.IsAlive() {
		diag := c.collectCrashDiagnostics()
		c.markDeadIfCurrent(conn)

		slog.Error("acp conn: prompt failed (peer disconnected)",
			"clawbench_sid", c.clawbenchSID, "acp_sid", acpSID,
			"exit_code", diag.ExitCode, "signal", diag.Signal,
			"ppid", diag.ParentPID, "rss_mb", diag.VMRSSKB/1024, "fds", diag.FDCount,
			"stderr_tail", diag.StderrTail)

		return fmt.Errorf("acp: prompt: %w%s", err, diag.String())
	}

	slog.Warn("acp conn: prompt failed but agent still alive",
		"clawbench_sid", c.clawbenchSID, "acp_sid", acpSID, "error", err)
	return fmt.Errorf("acp: prompt: %w", err)
}

// acpHTTPStatusFromMeta scans a PromptResponse._meta map for an upstream HTTP
// status. Some agents embed it (e.g. {"httpStatus":500}); returns 0 when absent.
func acpHTTPStatusFromMeta(meta map[string]any) int {
	if meta == nil {
		return 0
	}
	for _, key := range []string{"httpStatus", "http_status", "status"} {
		if v, ok := meta[key]; ok {
			if f, ok := v.(float64); ok {
				return int(f)
			}
			if i, ok := v.(int); ok {
				return i
			}
		}
	}
	// Nested _meta.data / _meta.error payloads.
	if data, ok := meta["data"].(map[string]any); ok {
		return acpHTTPStatusFromMeta(data)
	}
	if data, ok := meta["error"].(map[string]any); ok {
		return acpHTTPStatusFromMeta(data)
	}
	return 0
}

// applyPromptResponseUsageToMetadata copies the ACP-standard PromptResponse.Usage
// counters onto meta and normalizes the cache split to match the chat_metadata
// ledger convention (InputTokens = full prompt including cache, CacheHitTokens =
// cached read, CacheMissTokens = uncached input).
//
// Standard ACP backends like Antigravity (agy acp) report cached tokens OUTSIDE
// InputTokens (TotalTokens = Input + Output + CachedRead + CachedWrite, or
// + Thought when reasoning is excluded from Output). Checking that identity
// prevents double-counting backends whose InputTokens already includes cache.
// Thought stays a separate counter either way (the ledger has its own column),
// so a row whose Total includes it still adds up.
//
// When TotalTokens is absent or matches neither identity, the raw counters are
// kept but the hit/miss split is left EMPTY on purpose: guessing there used to
// produce "hit=8000, miss=0, input=1000", which the UI renders as a 100% cache
// hit rate. An absent split hides the hit-rate row instead (see
// web/src/utils/usageDisplay.ts cacheHitRate).
//
// Precedence: emitPromptResponseUsage applies this FIRST and the per-agent
// _meta extraction SECOND; applyTokenUsageTo only overlays non-zero fields, so
// _meta wins on any shared counter. Do not reorder those two calls.
func applyPromptResponseUsageToMetadata(meta *Metadata, usage *acp.Usage) {
	if meta == nil || usage == nil {
		return
	}
	cachedRead := ptrInt64Val(usage.CachedReadTokens)
	cachedWrite := ptrInt64Val(usage.CachedWriteTokens)
	thought := ptrInt64Val(usage.ThoughtTokens)
	inputTokens := int(usage.InputTokens)
	outputTokens := int(usage.OutputTokens)
	totalTokens := int(usage.TotalTokens)

	meta.InputTokens = inputTokens
	meta.OutputTokens = outputTokens
	meta.TotalTokens = totalTokens
	meta.CachedReadTokens = cachedRead
	meta.CachedWriteTokens = cachedWrite
	meta.ThoughtTokens = thought

	cachedTotal := cachedRead + cachedWrite
	if cachedTotal <= 0 || totalTokens <= 0 {
		return
	}
	// The two conventions, each optionally reporting Thought outside Output.
	cacheOutside := totalTokens == inputTokens+outputTokens+cachedTotal ||
		(thought > 0 && totalTokens == inputTokens+outputTokens+cachedTotal+thought)
	cacheInside := totalTokens == inputTokens+outputTokens ||
		(thought > 0 && totalTokens == inputTokens+outputTokens+thought)
	switch {
	case cacheOutside:
		meta.CacheHitTokens = cachedRead
		meta.CacheMissTokens = inputTokens
		meta.InputTokens = inputTokens + cachedTotal
	case cacheInside && inputTokens >= cachedTotal:
		meta.CacheHitTokens = cachedRead
		meta.CacheMissTokens = inputTokens - cachedTotal
	}
}

// emitPromptResponseUsage emits metadata and usage_update events from a
// PromptResponse.Usage (UNSTABLE ACP feature), the ACP-standard stopReason,
// and PromptResponse._meta extensions. The metadata event ensures
// InputTokens/OutputTokens (and any per-agent _meta detail) are persisted to
// chat_metadata and embedded in chat_history.content JSON. The usage_update
// event updates the frontend's context usage chip in real time.
//
// respMeta carries the per-agent _meta extensions from the PromptResponse
// (Claude/Codex quota.token_count, CodeBuddy codebuddy.ai/* trace). The
// accumulated turn-level _meta (from session/update notifications) is merged
// in as well so the metadata event reflects the richest observed values.
// stopReason is the ACP-standard PromptResponse.stopReason (Claude/Codex
// report it here, e.g. "end_turn"); it is persisted on the metadata record.
func (c *ACPConn) emitPromptResponseUsage(usage *acp.Usage, respMeta map[string]any, stopReason acp.StopReason, streamCh chan<- StreamEvent) {
	c.emitPromptResponseUsageTo(usage, respMeta, stopReason, func(ev StreamEvent) { forwardACPEvent(streamCh, ev) })
}

func (c *ACPConn) emitPromptResponseUsageTo(usage *acp.Usage, respMeta map[string]any, stopReason acp.StopReason, emit func(StreamEvent)) {
	backendID := c.BackendID()

	// Start from PromptResponse.Usage. usage may be nil when only _meta
	// extensions are present (e.g. CodeBuddy reports no PromptResponse.Usage).
	// Capture the turn-level accumulation once and reuse it for both the
	// metadata event and the usage_update payload.
	meta := &Metadata{}
	applyPromptResponseUsageToMetadata(meta, usage)

	// The PromptResponse carries no cost, but agents like Claude report it on
	// the final usage_update of the turn (e.g. cost=0.1568 USD) which reached
	// cachedUsageState. Persist that to the message metadata so
	// chat_metadata.cost_usd is populated for ACP agents too — otherwise only
	// CLI stream parsers ever set CostUSD and ACP rows stay 0.
	//
	// CodeBuddy is excluded: its usage_update.cost carries credit, not money
	// (see costFieldCarriesCredit). The real credit is persisted separately
	// from _meta.usage.credit below.
	//
	// ACP defines this field as the session's CUMULATIVE cost, so the message
	// metadata records that fact (CostCumulative) and the ledger converts it to
	// a per-turn delta before storing — otherwise SUM(cost_usd) over the stats
	// window counts the running total once per message (measured: 2.8× on
	// Claude, 2.0× on OpenCode).
	cachedUsage := c.GetCachedUsageState()
	if cachedUsage != nil && cachedUsage.Cost > 0 && !costFieldCarriesCredit(backendID) {
		meta.CostUSD = cachedUsage.Cost
		meta.CostCumulative = true
		meta.CostSessionTotal = cachedUsage.Cost
	}

	// Persist the ACP-standard stop reason (Claude/Codex report it here, not in
	// _meta) so the message record reflects why the turn ended.
	if stopReason != "" {
		meta.StopReason = string(stopReason)
	}
	acc := c.getAndClearMetaAccum()
	// Apply the per-agent _meta extensions from the PromptResponse FIRST and the
	// turn-level accumulation SECOND — but note applyTokenUsageTo only overlays
	// non-zero fields, so ordering decides precedence for fields both carry.
	//
	// The PromptResponse snapshot is the authoritative END-OF-TURN value; the
	// accumulation holds whatever the mid-turn session/update notifications
	// reported, which for Claude/Codex can be a per-model counter with a
	// different (cumulative) aggregation unit. Applying the accumulation last
	// let that counter overwrite the sane end-of-turn numbers — observed as
	// single messages claiming 2.4M/6.5M input tokens in a 200k-window session.
	// Apply the accumulation first so the response wins on every shared field.
	if acc != nil {
		applyMetaExtractionToMetadata(meta, acc)
	}
	if ext := extractMetaUsage(backendID, respMeta); ext != nil {
		applyMetaExtractionToMetadata(meta, ext)
	}
	// NOTE: a large per-turn token count is NOT an anomaly. One agentic turn
	// issues many model calls (one per tool round), and these counters are the
	// sum over them: a measured 6.5M-token turn in a 200k-window session came
	// from ~30 calls of ~217k each, which is exactly the window. An earlier
	// "implausible snapshot" guard here discarded such turns and destroyed real
	// usage — do not reintroduce one without proving the counter is
	// session-cumulative rather than per-turn.
	// Record this turn's requestId as the completed-turn baseline for the
	// replayed-chunk filter in mapACPSessionUpdate (see lastCompletedRequestID).
	// meta.RequestID is the genuine turn requestId here because the filter has
	// already kept any stale previous-turn chunk from polluting metaAccum.
	c.setLastCompletedRequestID(meta.RequestID)

	slog.Info("acp conn: PromptResponse.Usage",
		"clawbench_sid", c.clawbenchSID,
		"has_usage", usage != nil,
		"meta_input_tokens", meta.InputTokens,
		"meta_output_tokens", meta.OutputTokens,
		"meta_total_tokens", meta.TotalTokens,
		"meta_cached_read_tokens", meta.CachedReadTokens,
		"meta_cached_write_tokens", meta.CachedWriteTokens,
		"meta_thought_tokens", meta.ThoughtTokens)

	// Emit metadata event for persistence (SessionExecutor captures these)
	emit(StreamEvent{Type: "metadata", Meta: meta})

	// Also update UsageState so the context chip shows input/output tokens.
	// cachedUsageState may be nil on the first prompt that returns a Usage
	// before any UsageUpdate notification (UNSTABLE feature) — fall back to
	// zero values to avoid a nil pointer dereference. cachedUsage was already
	// read above when building the metadata event; reuse it here.
	cached := cachedUsage
	var used, size int
	var cost float64
	var currency string
	if cached != nil {
		used = cached.Used
		size = cached.Size
		// Same guard as the metadata path above: a cached cost for CodeBuddy is
		// a credit value, not money, and this payload is forwarded to the
		// frontend and persisted into chat_sessions.context_state.usage.cost.
		// Leaving it unguarded would rely on the connection cache always being
		// clean, which is not an invariant anything enforces.
		if !costFieldCarriesCredit(backendID) {
			cost = cached.Cost
			currency = cached.Currency
		}
	}
	usageState := &UsageState{
		Used:     used,
		Size:     size,
		Cost:     cost,
		Currency: currency,
	}
	if usage != nil {
		usageState.InputTokens = int(usage.InputTokens)
		usageState.OutputTokens = int(usage.OutputTokens)
		usageState.TotalTokens = int(usage.TotalTokens)
		usageState.CachedReadTokens = ptrInt64Val(usage.CachedReadTokens)
		usageState.CachedWriteTokens = ptrInt64Val(usage.CachedWriteTokens)
		usageState.ThoughtTokens = ptrInt64Val(usage.ThoughtTokens)
	}
	// Merge per-agent _meta usage detail (e.g. Claude/Codex quota, CodeBuddy
	// credit) into the usage_update payload so the frontend sees it live.
	if ext := extractMetaUsage(backendID, respMeta); ext != nil {
		applyMetaExtractionToUsageState(usageState, ext)
	}
	if acc != nil {
		applyMetaExtractionToUsageState(usageState, acc)
	}
	// Fallback for the context chip: when no usable window numbers are cached
	// (cachedUsageState nil on the first prompt), backfill used from this turn's
	// usageByCategory breakdown — CodeBuddy's authoritative context occupancy —
	// before forwarding. InputTokens is deliberately NOT used as a fallback: it
	// is the session-cumulative input (per ACP spec), not the current context
	// occupancy, so it can exceed the window and would corrupt the used/size
	// ratio the frontend renders. A size stays 0 until a real notification
	// reports the window (the frontend drops size=0 events, so a fresh session
	// simply shows no context chip until then).
	//
	// The exception is a backend that never sends usage_update at all (Qoder,
	// issue #790): there it derives used/size from this turn's own input —
	// see applyTurnInputAsContext.
	applyTurnInputAsContext(usageState, acc, backendID)
	if usageState.Used <= 0 {
		if sum := sumCategory(usageState.UsageByCategory); sum > 0 {
			usageState.Used = int(sum)
		}
	}
	emit(StreamEvent{Type: "usage_update", Usage: usageState})
	// Merge, don't overwrite (same rationale as mapACPSessionUpdate): a turn
	// whose cached window was regressed to 0 must not wipe a previously-known
	// non-zero window still held by the connection.
	c.SetCachedUsageState(MergeUsageState(c.GetCachedUsageState(), usageState))
}

// contextWindowForBackend is the context window assumed for backends that
// report token counts without ever reporting a window (see
// model.BackendSpec.ContextWindow). 0 means "no assumption".
func contextWindowForBackend(backendID string) int {
	return model.BackendContextWindow(backendID)
}

// applyTurnInputAsContext fills used/size from the turn's input when the agent
// never reported a context window (see contextWindowForBackend).
//
// used = the LAST model call's input tokens. The merged accumulators report the
// turn SUM (that is deliberate — the token ledger wants the sum), and the
// PromptResponse.Usage snapshot is also a sum over the turn's calls, so
// neither can stand in for occupancy. The per-model _meta counter is the one
// snapshot latest-merge keeps, i.e. the final call. It is only used when it
// cannot exceed the turn's own total, so a backend whose "sum" is really just
// the last call (single-call turn) still works.
func applyTurnInputAsContext(state *UsageState, acc *MetaExtraction, backendID string) {
	if state == nil || state.Size > 0 {
		return
	}
	size := contextWindowForBackend(backendID)
	if size <= 0 {
		return
	}
	used := 0
	if acc != nil && acc.Usage != nil {
		used = acc.Usage.InputTokens
	}
	if used > state.InputTokens {
		// The snapshot outgrew the turn total — it describes a different
		// request than this turn; do not trust it as occupancy.
		used = 0
	}
	if used <= 0 {
		// Last resort: the turn made a single call, so its total input is
		// that call's input. Avoid claiming a window the used side cannot
		// back (the frontend would draw a full bar at 0%).
		used = state.InputTokens
	}
	if used <= 0 || used > size {
		return
	}
	state.Used = used
	state.Size = size
}

// ptrIntVal dereferences a *int, returning 0 for nil.

// ptrInt64Val is ptrIntVal for the 64-bit counters the v0.20 SDK uses.
func ptrInt64Val(p *int64) int {
	if p == nil {
		return 0
	}
	return int(*p)
}

// setConfigOptionWithCrashCheck sets a config option, checking whether it killed
// the connection. Returns a configKilledConnectionError if the connection died
// after the call, so the caller can skip that config on retry.
func (c *ACPConn) setConfigOptionWithCrashCheck(ctx context.Context, acpSID string, cfg configOptionSpec) error {
	if !c.shouldSetConfig(cfg.configID, cfg.value) {
		slog.Debug("acp conn: set_config_option skipped (unchanged)",
			"config_id", cfg.configID, "value", cfg.value,
			"clawbench_sid", c.clawbenchSID, "acp_sid", acpSID)
		return nil
	}

	configStart := time.Now()
	slog.Info("acp conn: set_config_option starting",
		"config_id", cfg.configID, "label", cfg.label, "value", cfg.value,
		"clawbench_sid", c.clawbenchSID, "acp_sid", acpSID)
	var setErr error
	if cfg.isBool {
		parsed, ok := parseBoolConfigValue(cfg.value)
		if !ok {
			slog.Warn("acp conn: skipping non-boolean value for boolean config option",
				"config_id", cfg.configID, "value", cfg.value)
			return nil
		}
		setErr = c.setSessionConfigOptionBool(ctx, acpSID, cfg.configID, parsed)
	} else {
		setErr = c.setSessionConfigOption(ctx, acpSID, cfg.configID, cfg.value)
	}
	slog.Info("acp conn: set_config_option done",
		"config_id", cfg.configID, "label", cfg.label, "value", cfg.value,
		"clawbench_sid", c.clawbenchSID, "acp_sid", acpSID, "elapsed", time.Since(configStart), "error", setErr)

	if !c.IsAlive() {
		diag := c.collectCrashDiagnostics()
		slog.Error("acp conn: set_config_option killed connection",
			"config_id", cfg.configID, "label", cfg.label, "value", cfg.value,
			"clawbench_sid", c.clawbenchSID, "acp_sid", acpSID,
			"exit_code", diag.ExitCode, "signal", diag.Signal,
			"ppid", diag.ParentPID, "rss_mb", diag.VMRSSKB/1024, "fds", diag.FDCount,
			"stderr_tail", diag.StderrTail)
		return errConfigKilledConnectionWithDiag(cfg.configID, cfg.value, diag)
	}

	// A value the agent explicitly refused must not be recorded as set: the
	// session would report a level it never accepted, and dedup would suppress
	// every retry (issue #552). The turn continues with whatever the agent
	// already has, which is the only thing that is actually true.
	if isInvalidConfigValue(setErr) {
		slog.Warn("acp conn: agent refused config value, continuing with its own",
			"config_id", cfg.configID, "label", cfg.label, "value", cfg.value,
			"clawbench_sid", c.clawbenchSID, "error", setErr)
		return nil
	}

	c.markConfigSet(cfg.configID, cfg.value)

	// For mode: also update cache so GET /api/ai/chat returns the correct mode.
	if cfg.configID == "mode" && !c.IsConfigUnsupported("mode") {
		c.UpdateCachedCurrent("mode", cfg.value)
	}
	// For model: the click-time switch (PATCH /api/ai/session/update) goes
	// through this path, and the session cache must follow — otherwise the
	// thinking-level list (which is per MODEL) would be resolved against the
	// model the session just left, and the response would return the old list.
	if cfg.configID == "model" && !c.IsConfigUnsupported("model") {
		c.UpdateCachedCurrent("model", cfg.value)
	}
	if cfg.updateCurrent && !c.IsConfigUnsupported(cfg.configID) {
		c.UpdateCachedCurrent(cfg.configID, cfg.value)
	}

	return nil
}

// applyTurnConfigOptions applies the thinking effort, mode and generic
// agent-declared options in that order.
//
// Model goes first (its own dispatch, see applyModelSelection above), then the
// well-known options, then the agent's generic ones — those are model-scoped, so
// the model must already be the one this turn runs before the agent validates
// them (issue #746).
func (c *ACPConn) applyTurnConfigOptions(ctx context.Context, acpSID string, req ChatRequest) error {
	configs := []configOptionSpec{
		{configID: c.resolveWireConfigID("thought_level", "thinkingEffort"), value: req.ThinkingEffort, label: "thinking_effort"},
		{configID: c.resolveWireConfigID("mode", "mode"), value: req.Mode, label: "mode"},
	}
	for _, cfg := range configs {
		if cfg.value == "" {
			continue
		}
		if err := c.setConfigOptionWithCrashCheck(ctx, acpSID, cfg); err != nil {
			return err
		}
	}
	return c.applyExtraConfigOptionsAtTurn(ctx, acpSID, req.ConfigOptions)
}

// parseBoolConfigValue parses the wire form of a boolean config option.
// ok=false means the stored value is not a boolean; the caller skips that option
// instead of failing the whole turn over a stale pick.
func parseBoolConfigValue(value string) (parsed, ok bool) {
	v, err := strconv.ParseBool(value)
	if err != nil {
		return false, false
	}
	return v, true
}

// applyExtraConfigOptionsAtTurn applies the user's generic config-option picks
// before the prompt (issue #746).
//
// Only ids the agent advertises for the model now running are sent. A pick can
// outlive the model it was made under (the session keeps its stored value when
// the model changes), and an option the model does not offer is either rejected
// (-32602) or silently rewritten — neither is worth a round trip on every turn.
// Unchanged values are skipped by the existing dedup in shouldSetConfig.
func (c *ACPConn) applyExtraConfigOptionsAtTurn(ctx context.Context, acpSID string, picks map[string]string) error {
	if len(picks) == 0 {
		return nil
	}
	advertised := c.GetExtraConfigOptions()
	if advertised == nil {
		// A brand-new session learns its list during session/new, but the
		// response may omit configOptions (and a resume often does), leaving the
		// connection with nothing while the agent-level cache already knows what
		// this model offers. Without this fallback a pick inherited from a
		// previous session would never be applied (issue #746).
		advertised = GetAgentCapabilityRegistry().GetExtraConfigOptions(c.AgentID(), c.GetCurrentModelID())
	}
	known := make(map[string]ExtraConfigOption, len(advertised))
	for _, extra := range advertised {
		known[extra.ConfigID] = extra
	}
	ids := make([]string, 0, len(picks))
	for id := range picks {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		value := picks[id]
		opt, ok := known[id]
		if value == "" || !ok {
			continue
		}
		if err := c.setConfigOptionWithCrashCheck(ctx, acpSID, configOptionSpec{
			configID:      id,
			value:         value,
			label:         id,
			isBool:        opt.Type == "boolean",
			updateCurrent: true,
		}); err != nil {
			return err
		}
	}
	return nil
}

// loadWaitTimeout bounds how long Prompt will wait for a LoadSession replay to
// finish before failing. Package-level so tests can shrink it.
var loadWaitTimeout = 10 * time.Second

// waitForLoadSessionDone blocks until loadSessionActive is cleared (a LoadSession
// replay finished), up to loadWaitTimeout. It prevents a user prompt's
// notifications from being hijacked into the replay buffer during sync/acp-load.
func (c *ACPConn) waitForLoadSessionDone() error {
	deadline := time.Now().Add(loadWaitTimeout)
	for c.loadSessionActive.Load() {
		if time.Now().After(deadline) {
			return fmt.Errorf("acp: session is still loading (LoadSession replay in progress), try again shortly")
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil
}

// handlePromptCancel processes a user-initiated prompt cancellation.
// Only marks the connection dead if the ACP process has actually died
// (conn.Done() is closed). When the process is still alive, the connection
// is preserved so the next Prompt can reuse it directly without a slow
// kill+respawn+LoadSession cycle that can timeout (60s).
func (c *ACPConn) handlePromptCancel(conn *acp.ClientSideConnection) {
	c.mu.Lock()
	if !c.isAliveLocked() {
		c.mu.Unlock()
		c.markDeadIfCurrent(conn)
	} else {
		c.mu.Unlock()
		slog.Info("acp conn: prompt cancelled but process still alive, keeping connection",
			"clawbench_sid", c.clawbenchSID, "acp_sid", c.acpSID)
	}
}
