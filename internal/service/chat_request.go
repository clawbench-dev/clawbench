package service

import (
	"log/slog"
	"strings"
	"time"

	"clawbench/internal/ai"
	"clawbench/internal/cardsettle"
	"clawbench/internal/model"
	"clawbench/internal/store"
)

// ChatRequestOption refines BuildChatRequest without changing its long
// positional signature for every caller. Options are opt-in: internal turns
// (group member speech, /compact, auto-continue) deliberately do not pass any.
type ChatRequestOption func(*chatRequestOptions)

type chatRequestOptions struct {
	// currentMessageID is this turn's own user message, already persisted when
	// the request is built. It bounds the replayed history for self-hosted
	// backends so the prompt does not appear twice (see buildBuiltinHistory).
	currentMessageID int64
	// turnFiles are this turn's attachments. Only the built-in backend reads
	// them, and only to send an attached picture as a picture.
	turnFiles []model.FileEntry
	// unattended marks this turn as an unattended execution (a scheduled task
	// run): prepend UnattendedNoAskNote to the prompt. See WithUnattendedPrompt.
	unattended bool
}

// WithCurrentMessageID tells BuildChatRequest which persisted row is this
// turn's own user message.
//
// Only the built-in backend reads it (to bound the replayed history); every
// other backend resumes its own transcript and ignores history entirely. A
// caller that omits it still works — the history simply includes the current
// message, which the model sees twice.
//
// EVERY interactive turn that has already persisted its user row must pass it:
// the direct send, the queue drain, auto-continue and the single-chat cruise
// round. Leaving it out on one of them is invisible with an external CLI (which
// replays its own transcript) and shows up only on the built-in backend, as the
// same question reaching the model twice in one prompt. See
// TestBuildChatRequest_EveryTurnBoundsItsOwnMessage for the guard.
func WithCurrentMessageID(id int64) ChatRequestOption {
	return func(o *chatRequestOptions) { o.currentMessageID = id }
}

// WithTurnFiles attaches this turn's files to the request.
//
// The prompt already names them; the built-in backend needs the paths because a
// name is not a picture — an image-only message otherwise reaches the model as a
// sentence about a path. External backends ignore it: their CLI receives the
// same paths in the prompt and reads them itself.
func WithTurnFiles(files []model.FileEntry) ChatRequestOption {
	return func(o *chatRequestOptions) { o.turnFiles = files }
}

// WithUnattendedPrompt tells BuildChatRequest this turn is an unattended
// execution (scheduled task): prepend UnattendedNoAskNote to the prompt.
//
// The scheduled-task path is unattended by definition, so the model is told
// not to ask the user and to decide on its own. Same position and transient
// nature as the cruise addendum: it rides the prompt, never the persisted row.
func WithUnattendedPrompt() ChatRequestOption {
	return func(o *chatRequestOptions) { o.unattended = true }
}

// chat_request.go holds the ONE implementation of "turn a user message into an
// ai.ChatRequest", plus the fork-context builder it depends on.
//
// There used to be two: one in the HTTP handler (used by direct sends) and one
// here (used by the queue and push paths). They drifted in five ways, and every
// drift made a queued message behave differently from an identical direct send:
//
//  1. resume guard — the handler refused to resume a session whose only
//     assistant message was an empty interrupted placeholder; the queue path
//     resumed it anyway, handing the CLI an ID it had never seen (context
//     amnesia).
//  2. persisted model — the handler honored the session's saved model; the
//     queue path ignored it and fell back to the agent default.
//  3. persisted transport — the CLI/ACP split the old per-session override
//     carried (retired with CLI transport).
//  4. fork envelope — the handler wrapped injected history in an explanatory
//     envelope with "User:"/"Assistant:" roles; the queue path emitted bare
//     "user:"/"assistant:" lines with no envelope.
//  5. plain-text history — the handler recovered non-block content via
//     ExtractPlainText; the queue path skipped it, silently dropping history.
//
// Keeping one implementation is what makes those five fixes stick: there is no
// second copy left to forget.

// TurnPromptAddendum is installed at startup by the feature owning the prompt.
var TurnPromptAddendum func(sessionID string) string

func withTurnAddendum(prompt, sessionID string) string {
	if TurnPromptAddendum == nil || ai.IsACPSlashCommand(prompt) {
		return prompt
	}
	if addendum := TurnPromptAddendum(sessionID); addendum != "" {
		return addendum + "\n\n" + prompt
	}
	return prompt
}

// BuildChatRequest constructs an ai.ChatRequest for one user turn.
//
// The override arguments come from the request (a frontend model/mode pick);
// when empty, the session's persisted choice is used before falling back to the
// agent's default. That ordering is why a queued message now honors the model
// the user selected in the session, instead of silently reverting to the
// agent default.
//
//nolint:gocyclo // request assembly: every branch is a distinct compatibility rule
func BuildChatRequest(prompt, sessionID, projectPath, backendName, agentID, modelOverride, thinkingEffortOverride, modeOverride, fileDir string, hasAttachments bool, opts ...ChatRequestOption) ai.ChatRequest { //nolint:gocognit // 逐项装配请求字段，拆开只会多传一堆参数
	agentID = ResolveAgentID(sessionID, agentID)

	// An explicit per-request pick always describes the model being sent right
	// now, so it carries no model binding. Only an INHERITED pick (read from
	// context_state) remembers which model it was made under.
	explicitThinkingEffort := thinkingEffortOverride != ""

	modelOverride, thinkingEffortOverride, modeOverride = applySessionOverrides(sessionID, modelOverride, thinkingEffortOverride, modeOverride)

	thinkingEffortModel := ""
	if !explicitThinkingEffort && thinkingEffortOverride != "" {
		if _, m, ok := UserThinkingEffortPick(sessionID); ok {
			thinkingEffortModel = m
		}
	}

	effectiveThinkingEffort := thinkingEffortOverride // Explicit pick > session > agent default
	effectiveMode := modeOverride                     // Explicit pick > session > agent default

	// Resolved before resolveAgentConfig because the model fallback depends on
	// whether this turn goes over ACP (see resolveAgentConfig).
	isACP := resolveIsACP(agentID)

	systemPrompt, agentModel, effectiveThinkingEffort, effectiveMode := resolveAgentConfig(agentID, projectPath, modelOverride, effectiveThinkingEffort, thinkingEffortModel, effectiveMode, isACP)

	// The project's own AGENTS.md / CLAUDE.md. ONLY the built-in agent needs
	// this: every external backend discovers context files itself (pi even gets
	// --no-context-files because ClawBench injects its own rules instead), while
	// the built-in agent has no process and therefore no discovery of its own.
	//
	// Placed in BuildChatRequest rather than resolveAgentConfig because the
	// working directory decides WHICH files apply: a session started in a
	// subdirectory must also see the rules of the directories above it.
	//
	// The agent's own switch is read here, not at load time, so flipping it
	// takes effect on the next turn without a restart.
	if isBuiltinBackend(backendName) && !agentSkipsProjectContext(agentID) {
		systemPrompt = AppendProjectContextSection(systemPrompt, projectPath, fileDir)
	}

	// Resolve effective session ID for CLI.
	// All backends store their CLI-identifiable session ID in external_session_id:
	//   - codebuddy/claude/qoder: ClawBench UUID (same as session id)
	//   - opencode/codex/deepseek/pi: CLI-assigned ID (captured from stream events)
	// When resuming, we always use external_session_id so the CLI can find its session context.
	//
	// EXCEPTION: ACP-backed agents manage their own session mapping internally
	// via ACPConnectionPool (clawbench UUID → ACP session ID). For ACP agents,
	// always use the ClawBench UUID as the session ID — the pool handles the rest.
	resumeStart := time.Now()
	resume := SessionHasAssistant(sessionID)
	slog.Info("acp perf: buildChatRequest.SessionHasAssistant", "session_id", sessionID, "resume", resume, "elapsed", time.Since(resumeStart))

	// Resolve external_session_id for fork detection (used by both CLI resume and fork context injection).
	var resolvedExtID string
	if resume {
		extStart := time.Now()
		resolvedExtID = store.GetExternalSessionID(sessionID)
		slog.Info("acp perf: buildChatRequest.GetExternalSessionID", "session_id", sessionID, "ext_id", resolvedExtID, "elapsed", time.Since(extStart))
	}

	effectiveSessionID, resume := resolveResumeSessionID(sessionID, backendName, agentID, resume, isACP, resolvedExtID)

	// Detect fork session first message: resume=true (has copied assistant messages)
	// but no external_session_id (AI side has no context). This happens after
	// ForkSession which copies messages in DB but doesn't inherit the AI-side session.
	// Inject formatted history so the AI can continue with context.
	//
	// Note: This branch only fires when resume is still true after the above
	// checks. If the first message was interrupted (resume set to false above),
	// this fork detection is skipped — correct, because a phantom-cancel session
	// is not a fork.
	//
	// Guard against re-injection on subsequent messages:
	// After the first AI response, session_capture persists external_session_id,
	// so resolvedExtID != "" and the above resume branch uses it directly,
	// bypassing this fork detection.
	// A self-hosted backend replays its history from OUR OWN records (see
	// buildBuiltinHistory below), so the fork-context injection must be skipped
	// entirely. Without this guard the same history arrives twice: once rendered
	// as a "previous conversation" text block, once as real messages — and the
	// block is the larger of the two, which made every turn re-overflow the
	// window and compact again forever.
	//
	// A fork still works: buildBuiltinHistory reads the copied rows like any
	// other history.
	var forkContext string
	forkResume := resume
	forkFallbackOnly := false
	if !builtinHistoryEnabled(backendName) {
		forkContext, forkResume = resolveForkInjection(sessionID, backendName, agentID, resume, isACP, resolvedExtID)
		// A backend-native fork resumes the agent's own session, so the happy
		// path needs no text. Carry the rendered history as a FALLBACK anyway:
		// if the agent has lost the fork by this turn, the ACP layer starts a
		// fresh session and only then prepends it (see
		// ChatRequest.ForkContextOnFreshSession).
		if forkContext == "" && IsBackendForkPending(sessionID) {
			forkContext = BuildForkContext(sessionID)
			forkFallbackOnly = true
		}
	} else if pending, ok := storedForkBackground(sessionID); ok {
		// The built-in backend replays the copied rows itself, so the legacy
		// history-render path must stay off (it would arrive twice). But a
		// background-only fork (group / workflow node source) copied NO rows —
		// there is nothing to replay, and the stored background is the only
		// context the model gets. Deliver it as its own user message (see
		// buildHistoryReplay).
		forkContext = pending
	}
	if forkContext != "" {
		resume = forkResume
	}

	// Takeover rebuild: this session belonged to a deleted agent and was handed
	// to the one running now (see DeleteAgentWithTakeover). Its native session id
	// was cleared, and the history is injected as background by the fork path
	// above — but resume must ALSO be false, which that path only guarantees for
	// ACP. Several CLI backends (pi) fall back to
	// "--continue" when asked to resume without an id, which attaches the NEW
	// agent to whatever session that CLI last ran in the working directory: an
	// unrelated transcript, silently. A fresh session is the only safe answer.
	//
	// The condition is self-clearing: once the replacement replies, its own id is
	// captured into external_session_id and this branch stops firing. The `resume`
	// guard keeps the extra read off brand-new sessions, which are already fresh.
	if resume && resolvedExtID == "" && GetAgentTakeoverFrom(sessionID) != "" {
		resume = false
	}

	// Media handling rules ride the system prompt.
	//
	// The built-in agent gets them ALWAYS, not only on turns that carry
	// attachments. Its system prompt is resent in full on every turn, so a rule
	// that appeared only on attachment turns made the prompt differ from the
	// one the provider had cached — and on the Anthropic protocol the whole
	// system block (and everything anchored after it) is re-billed. The rules
	// are two lines; the cache is not.
	//
	// External agents keep the conditional form: they rarely re-send the system
	// prompt, so there the token saving is the real win.
	if hasAttachments || isBuiltinBackend(backendName) {
		systemPrompt = appendMediaPrompt(systemPrompt)
	}

	// Compaction re-injection: a session whose context was just compacted (by the
	// agent, or by the user sending /compact) must get the system prompt back on
	// its next turn — the summary may have dropped it, and the periodic interval
	// defaults to "never".
	//
	// The flag is CONSUMED (read-and-clear) so it affects exactly one turn, and
	// it is deliberately NOT consumed by the /compact command turn itself: that
	// turn is the command, not a model call, and the compaction it triggers
	// happens after it. Consuming it there would leave the following real turn
	// without the re-injection.
	compacted := false
	if !ai.IsCompactCommand(prompt) {
		compacted = ConsumeSessionCompacted(sessionID)
	}

	// HasConversationHistory: conservative on error (true = has history) so a
	// DB hiccup can never silently reset the session via amnesia prevention.
	hasConversationHistory := true
	if count, err := GetChatMessageCount(sessionID); err == nil {
		hasConversationHistory = count > 0
	} else {
		slog.Warn("BuildChatRequest: GetChatMessageCount failed, assuming conversation history", "session_id", sessionID, "err", err)
	}

	// Auto-cruise: when the session has the switch on, prepend the cruise
	// addendum to the PROMPT. It rides the prompt (not the system prompt)
	// because a CLI resume does not necessarily re-send the system prompt (see
	// ChatRequest.ShouldInjectSystemPrompt) — the prompt is what reaches the
	// model on every turn. Prompt is transient (the persisted user row is
	// req.Message), so this never leaks into the user bubble or history.
	//
	// Slash commands are EXEMPT: ACP agents detect their commands by the leading
	// "/" (see ai.IsACPSlashCommand / acp_conn_state.go), so prepending anything
	// would send non-slash text and the agent would route it to the LLM instead
	// of its CommandExecutor — the command silently does nothing. The addendum
	// reaches the NEXT ordinary turn anyway (cruise is session-scoped), so
	// skipping it for the command turn loses nothing.
	prompt = withTurnAddendum(prompt, sessionID)
	if GetSessionCruise(sessionID) && !ai.IsACPSlashCommand(prompt) {
		prompt = BuildCruiseSingleAddendum() + "\n\n" + prompt
	}

	var reqOpts chatRequestOptions
	for _, opt := range opts {
		opt(&reqOpts)
	}

	// Unattended execution (scheduled task): nobody can answer, so tell the
	// model not to ask. Same transient-prompt mechanism as the cruise addendum.
	if reqOpts.unattended && !ai.IsACPSlashCommand(prompt) && !strings.Contains(prompt, UnattendedNoAskNote) {
		prompt = UnattendedNoAskNote + "\n\n" + prompt
	}

	// A forked session may carry a one-off note for its first turn (e.g. a
	// workflow-node fork: "you are a plain conversation now, do not write
	// handoff cards"). It rides the prompt transiently — never the persisted row
	// — and is cleared after the first clean turn, like the fork background.
	if note := GetForkNote(sessionID); note != "" && !ai.IsACPSlashCommand(prompt) && !strings.Contains(prompt, note) {
		prompt = note + "\n\n" + prompt
	}

	prompt = prependCardNotices(prompt, sessionID)

	req := ai.ChatRequest{
		Prompt:                    prompt,
		SessionID:                 effectiveSessionID,
		ClawbenchSessionID:        sessionID,
		WorkDir:                   fileDir,
		ProjectPath:               projectPath,
		SystemPrompt:              systemPrompt,
		Model:                     agentModel,
		AgentID:                   agentID,
		ThinkingEffort:            effectiveThinkingEffort,
		Mode:                      effectiveMode,
		ConfigOptions:             resolveConfigOptionPicks(sessionID, agentID, agentModel),
		Resume:                    resume,
		HasAttachments:            hasAttachments,
		BuiltinBackend:            isBuiltinBackend(backendName),
		AssistantMessageCount:     GetAssistantMessageCount(sessionID),
		HasConversationHistory:    hasConversationHistory,
		ForkContext:               forkContext,
		ForkContextOnFreshSession: forkFallbackOnly,
		Compacted:                 compacted,
		Files:                     reqOpts.turnFiles,
	}

	// Self-hosted backends replay the conversation from our own history: they
	// have no external transcript to resume. Populated last so every branch
	// above (fork context, KB refs) is already reflected in what is stored.
	if builtinHistoryEnabled(backendName) {
		// A summary from an earlier compaction stands in for the turns it
		// replaced, so those turns are not replayed (and not re-summarized).
		prior := GetBuiltinSummary(sessionID)
		req.PriorSummary = prior.Text
		// The context size the previous turn was MEASURED at, so the engine's
		// turn-start compaction gate does not read the local estimate (which
		// under-counts a tool-heavy transcript by more than half and let a
		// 1,049,910-token prompt through at "45%").
		req.PriorContextTokens = GetBuiltinContextTokens(sessionID)
		// A user-issued "/compact": the in-process agent has no slash-command
		// channel, so the text would otherwise reach the model as prose and
		// nothing would be compacted. Flagging it here is what gives the
		// built-in agent the same manual compaction the ACP agents have.
		req.ForceCompact = ai.IsCompactCommand(prompt)
		// "/compact keep the API notes": the trailing words focus the summary
		// (pi's customInstructions). Without carrying them the user's words
		// vanished — the built-in /compact turn runs no model call.
		if req.ForceCompact {
			req.CompactInstructions = ai.CompactCommandInstructions(prompt)
		}
		// With a known window the engine compacts, so replay everything and let
		// the summary decide what leaves the context. Only an unknown window
		// needs the local token budget as a last-resort guard.
		budget := builtinHistoryFallbackTokens
		// The catalog is keyed by the model's own name, not by the provider-
		// scoped form the picker hands out (issue #753). Looking up the scoped
		// id would answer "unknown window" and silently fall back to the local
		// token budget instead of letting the engine compact.
		if model.ModelTokenWindow(agentModel) > 0 {
			budget = 0
		}
		req.History = buildBuiltinHistoryWithBudget(sessionID, reqOpts.currentMessageID, prior, budget)
		// A summary stands in for the turns it folded, but those turns are
		// still in the database — say so, and say which session to export
		// when the model needs a verbatim detail the summary lost. Skipped on
		// a /compact turn: no model round runs there, and leaving the prompt
		// untouched also keeps it a slash command for the helpers below
		// (EnsureUserIdentityInPrompt checks the leading "/").
		if !req.ForceCompact {
			if pointer := builtinRecoveryPointer(sessionID, prior, agentID); pointer != "" {
				req.Prompt = pointer + "\n\n" + req.Prompt
			}
		}
	}

	// The identity section rides the system prompt; on a resumed turn (which
	// does not re-send it) the helper moves it into the prompt instead. See
	// EnsureUserIdentityInPrompt for why the two paths are exclusive.
	EnsureUserIdentityInPrompt(&req)
	return req
}

// applySessionOverrides fills each empty override from the session's persisted
// choice, so every caller (direct send, queue drain, push, scheduler) behaves
// identically. The queue path historically passed empty overrides and lost the
// user's selection.
//
// Sources differ by field:
//   - model has its own chat_sessions column;
//   - mode / thinking effort have NO column — they live in
//     chat_sessions.context_state (written by PATCH /api/ai/session/update).
//     Without reading context_state a drained turn would silently revert to the
//     agent default, and for mode there is no agent-level session memory at all
//     (agent.EffectiveModeID() returns only PreferredMode, not the session's
//     current mode).
//
// Thinking effort is special (issue #552): context_state also receives the
// value the AGENT reports for itself, which must NOT be replayed as if the user
// chose it. Only an explicit pick (UserThinkingEffortPick) is inherited here;
// the agent-reported value stays display-only and the per-model/global default
// decides the next turn.
//
// Explicit overrides always win; this only fills the blanks.
func applySessionOverrides(sessionID, modelOverride, thinkingEffortOverride, modeOverride string) (string, string, string) {
	if modelOverride == "" {
		modelOverride = GetSessionModel(sessionID)
	}
	if thinkingEffortOverride == "" {
		// The pick carries the model it was made under; resolveAgentConfig
		// discards it when the turn runs a different model (the pick then
		// belongs to another model and its level may not even be offered).
		thinkingEffortOverride, _, _ = UserThinkingEffortPick(sessionID)
	}
	if modeOverride == "" {
		if cs := GetContextState(sessionID); cs != nil && cs.Mode != nil {
			modeOverride = cs.Mode.CurrentModeID
		}
	}
	return modelOverride, thinkingEffortOverride, modeOverride
}

// resolveConfigOptionPicks returns the generic config-option values to apply at
// the start of this turn (issue #746).
//
// Priority: the session's own stored pick > the agent-level DEFAULT configured
// in Settings. The session value wins so a pick made in THIS conversation is not
// overwritten by a default configured later. The agent default is what a brand
// new conversation starts with — a pick made in another conversation never
// becomes one, because session picks are not written to the agent.
func resolveConfigOptionPicks(sessionID, agentID, modelID string) map[string]string {
	picks := GetSessionConfigOptionPicks(sessionID)
	if len(picks) == 0 {
		a := model.GetAgent(agentID)
		if a == nil {
			return nil
		}
		picks = a.ConfigOptionsForModel(modelID)
	}
	// A pick can outlive the model it was made under: the session keeps its
	// stored value when the model changes. Drop ids the model now running does
	// not advertise, so a stale one is neither replayed nor kept as a phantom
	// "current" value. An unknown list (nil) means the model has never reported
	// and the value is sent as-is.
	if picks == nil {
		return nil
	}
	if offered := ai.GetAgentCapabilityRegistry().GetExtraConfigOptions(agentID, modelID); offered != nil {
		filtered := make(map[string]string, len(picks))
		live := make(map[string]bool, len(offered))
		for _, opt := range offered {
			live[opt.ConfigID] = true
		}
		for id, value := range picks {
			if live[id] {
				filtered[id] = value
			}
		}
		return filtered
	}
	return picks
}

// resolveAgentConfig looks up the agent and derives the prompt, model, command,
// thinking effort and mode from it. Overrides win over the agent's defaults;
// an unknown agent id yields empty fields rather than an error, so a stale
// agent reference degrades to a plain turn instead of failing the send.
//
// isACP suppresses ONLY the agent-default model fallback. ACP has no concept of
// a client-chosen default: the agent reports its own currentValue at session/new
// and the client should leave it alone until it knows which models the agent can
// run. Before that first handshake, agent.Models holds the last list the agent
// reported (or nothing), which is not a client-side default — sending one as
// session/set_config_option can select a model the agent cannot run. An EXPLICIT choice (modelOverride) is always honored:
// that is the user's intent, not a guess.
//
// thinkingEffortModel is the model the inherited effort pick was made under
// (empty for an explicit per-request override, which is always about the model
// being sent right now). When it names a DIFFERENT model, the pick is dropped:
// it belongs to the previous model and its level may not even be offered by the
// one now running (OpenCode rejects it with -32602).
func resolveAgentConfig(agentID, projectPath, modelOverride, thinkingEffort, thinkingEffortModel, mode string, isACP bool) (systemPrompt, agentModel, effectiveThinkingEffort, effectiveMode string) {
	agent := model.GetAgent(agentID)
	if agent == nil {
		return "", "", thinkingEffort, mode
	}

	systemPrompt = agent.RuntimeSystemPrompt
	// Append the cross-agent skill table. It is added here rather than baked
	// into RuntimeSystemPrompt (composed once at load time) so a skill installed
	// after startup — or a completed git sync — shows up on the next turn.
	systemPrompt = AppendSkillsSection(systemPrompt, agentID, projectPath)
	// Confirmed memories right after the skill table: the skill table says how
	// to do things, memories say what is true (including the user's standing
	// preferences), so they must reach every single-chat and group turn.
	systemPrompt = AppendMemorySection(systemPrompt, projectPath)
	// Replace {{PROJECT_PATH}} per-request with the actual project path from cookie
	if projectPath != "" {
		systemPrompt = strings.ReplaceAll(systemPrompt, "{{PROJECT_PATH}}", projectPath)
	}
	// The human user's identity (nickname + self-description). Appended last so
	// the user's own text is never subject to the placeholder replacement above.
	systemPrompt = AppendUserIdentitySection(systemPrompt)
	agentModel, effectiveThinkingEffort, effectiveMode = resolveTurnSelection(
		agent, isACP, modelOverride, thinkingEffort, thinkingEffortModel, mode)
	return systemPrompt, agentModel, effectiveThinkingEffort, effectiveMode
}

// resolveTurnSelection picks the model / thinking effort / mode a turn runs
// with, given the request's explicit overrides and the agent's defaults.
//
// It is the ONLY place that knows these rules, and it is shared by the two
// callers that must agree: BuildChatRequest (what a turn actually runs) and
// ResolveSessionTurnConfig (what the UI is told the session is on). The chip
// and the turn disagreeing is a real defect class — the model chip said
// "Default" while the turn ran the agent's default model, because only the
// write path had the fallback.
func resolveTurnSelection(agent *model.Agent, isACP bool, modelOverride, thinkingEffort, thinkingEffortModel, mode string) (agentModel, effectiveThinkingEffort, effectiveMode string) {
	effectiveThinkingEffort = thinkingEffort
	effectiveMode = mode
	if modelOverride != "" {
		agentModel = modelOverride
	} else if !isACP || ai.HasConfirmedACPModels(agent.ID) {
		// No explicit choice. Fall back to the agent default — unless this is an
		// ACP turn whose agent has not reported its models yet, in which case
		// the default would come from the CLI list and is a guess. Leaving the
		// model empty makes applyModelSelection skip its RPC entirely, so the
		// agent keeps its own default.
		if defaultID := agent.DefaultModelID(); defaultID != "" {
			agentModel = defaultID
		}
	}
	// A pick made under a different model does not apply to this turn.
	if effectiveThinkingEffort != "" && thinkingEffortModel != "" && thinkingEffortModel != agentModel {
		effectiveThinkingEffort = ""
	}
	// Fall back to the agent's configured default (Settings / the drawer's star),
	// which is model-INDEPENDENT. A pick made inside a session is NOT consulted
	// here: it belongs to that session and arrives as an explicit override.
	//
	// The default is checked against the levels this agent/model is known to
	// offer. It is not model-aware — a user whose Settings default is "low"
	// (valid for glm-5.3) who switches to a model that only offers
	// high/max/default would otherwise have "low" re-sent on EVERY turn,
	// rejected with -32602 each time while the chip kept showing it.
	if effectiveThinkingEffort == "" {
		effectiveThinkingEffort = EffectiveThinkingEffortForModel(agent, agentModel, isACP)
	}
	// Fall back to agent's preferred mode when nothing was specified
	if effectiveMode == "" && agent.EffectiveModeID() != "" {
		effectiveMode = agent.EffectiveModeID()
	}
	return agentModel, effectiveThinkingEffort, effectiveMode
}

// ResolveSessionTurnConfig returns the model / thinking effort / mode the
// session's NEXT turn will run with — the same resolution BuildChatRequest
// performs, without building a request.
//
// The read path needs it because the UI must name what is actually in use, not
// what happens to be stored on the row. A session created without a model
// (POST /api/ai/sessions, every group member row, every workflow node session)
// stores an empty column and runs the agent's default model; a session with no
// stored effort runs the agent's configured default level. Reporting the bare
// column made the info bar say "Default" and hid the thinking-effort chip
// entirely, while the turn was running a concrete model and level.
//
// The effort returned here is a DISPLAY value: it is deliberately NOT marked
// as a user pick (that distinction is what keeps an agent-reported default from
// sticking as the session's choice — issue #552).
func ResolveSessionTurnConfig(sessionID, agentID string) (modelID, thinkingEffort, modeID string) {
	agentID = ResolveAgentID(sessionID, agentID)
	return ResolveSessionTurnConfigFrom(agentID, GetSessionModel(sessionID), GetContextState(sessionID))
}

// ResolveSessionTurnConfigFrom is ResolveSessionTurnConfig against state the
// caller has ALREADY read off the session row (its model column and its parsed
// context_state).
//
// The read path (sessionStateSnapshot) holds both, so this is the entry point
// that keeps one resolution rule without re-reading the row several times per
// request. The sources mirror applySessionOverrides exactly: the model column,
// the session's explicit effort pick (with the model it was made under), and
// the stored mode.
func ResolveSessionTurnConfigFrom(agentID, storedModel string, ctxState *ContextState) (modelID, thinkingEffort, modeID string) {
	agent := model.GetAgent(agentID)
	if agent == nil {
		return "", "", ""
	}
	thinkingEffort, thinkingEffortModel := "", ""
	if ctxState != nil && ctxState.ThinkingEffort != nil && ctxState.ThinkingEffort.UserPicked {
		thinkingEffort = ctxState.ThinkingEffort.CurrentID
		thinkingEffortModel = ctxState.ThinkingEffort.ModelID
	}
	storedMode := ""
	if ctxState != nil && ctxState.Mode != nil {
		storedMode = ctxState.Mode.CurrentModeID
	}
	return resolveTurnSelection(agent, agent.SupportsACP(), storedModel, thinkingEffort, thinkingEffortModel, storedMode)
}

// EffectiveThinkingEffortForModel resolves the agent's DEFAULT effort for the
// model and transport a turn will use.
//
// Priority:
//  1. the model-independent default from Settings (PreferredThinkingEffort >
//     ThinkingEffort), but ONLY if the level is one this agent/model is known
//     to offer;
//  2. empty — let the agent keep its own default.
//
// A pick made inside a conversation is NOT part of this: it lives in that
// session's context_state and reaches the turn as an explicit override. It is
// deliberately not remembered on the agent, or every other conversation on the
// same model would inherit it.
//
// Step 1's filter is the point of this function. The default is not model-aware:
// a user whose Settings default is "low" (valid for glm-5.3) who switches to a
// model that only offers high/max/default would otherwise have "low" re-sent on
// EVERY turn, rejected with -32602 each time while the UI kept showing it.
//
// An UNKNOWN level list counts as "offered": not having been told must never
// discard the user's configured default. For ACP the list is looked up for the
// model this turn will run (session/new and the set_config_option response both
// record it per model, issue #637), so the check describes THIS model rather
// than whichever model reported last.
func EffectiveThinkingEffortForModel(agent *model.Agent, modelID string, isACP bool) string {
	if agent == nil {
		return ""
	}
	global := agent.EffectiveThinkingEffort()
	if global == "" {
		return ""
	}
	if !ThinkingEffortIsOffered(agent, isACP, global, modelID) {
		slog.Info("configured thinking effort not offered by this agent/model, letting the agent decide",
			"agent_id", agent.ID, "model", modelID, "level", global)
		return ""
	}
	return global
}

// ThinkingEffortIsOffered reports whether level is known to be runnable by this
// agent+model over the given transport. An unknown list returns true.
//
// The ACP list is looked up per MODEL (issue #637): the agent-level list only
// remembers whichever model reported last, so a default that is valid for one
// model would be kept (or dropped) based on another model's levels.
func ThinkingEffortIsOffered(agent *model.Agent, isACP bool, level, modelID string) bool {
	if level == "" {
		return false
	}
	if isACP {
		if es := ai.GetAgentCapabilityRegistry().GetThinkingEffortStateForModel(agent.ID, modelID, ""); es != nil && len(es.AvailableLevels) > 0 {
			for _, l := range es.AvailableLevels {
				if l.ID == level {
					return true
				}
			}
			return false
		}
		return true
	}
	if len(agent.ThinkingEffortLevels) == 0 {
		return true
	}
	for _, l := range agent.ThinkingEffortLevels {
		if l == level {
			return true
		}
	}
	return false
}

// resolveIsACP decides whether this turn goes over ACP: every agent with an ACP
// command does. There is no per-session override any more.
func resolveIsACP(agentID string) bool {
	agent := model.GetAgent(agentID)
	if agent == nil {
		return false
	}
	return agent.SupportsACP()
}

// resolveResumeSessionID picks the session id to hand the CLI and the final
// resume flag.
//
// A returned session id of "" means the CLI cannot be given one. The resume flag
// distinguishes the two reasons, and the difference is deliberate:
//
//   - The first assistant message was an empty cancel/warning placeholder, so no
//     CLI-side session was ever created: resume becomes false, because the turn
//     must start a completely fresh session (no --resume, proper system prompt
//     injection).
//   - The session does have real content but the CLI has no external session id:
//     the id is cleared so the CLI does not receive one it never saw, but resume
//     stays TRUE so the fork-context path below still injects the history
//     (context amnesia is mitigated, not accepted).
//
// ACP turns always use the ClawBench UUID — the ACP pool owns the mapping — and
// keep resume as-is.
func resolveResumeSessionID(sessionID, backendName, agentID string, resume, isACP bool, resolvedExtID string) (string, bool) {
	if !resume {
		slog.Info("session: new conversation (no resume)",
			slog.String("session", sessionID),
			slog.String("backend", backendName),
			slog.String("agent", agentID))
		return sessionID, false
	}

	if isACP {
		return sessionID, true
	}

	if resolvedExtID != "" {
		slog.Info("session resume: resolved external_session_id",
			slog.String("session", sessionID),
			slog.String("external_session_id", resolvedExtID),
			slog.String("backend", backendName),
			slog.String("agent", agentID),
			slog.Bool("ext_id_is_clawbench_uuid", resolvedExtID == sessionID))
		return resolvedExtID, true
	}

	if !SessionHasRealAssistantContent(sessionID) {
		slog.Info("session resume: external_session_id is empty and no real AI content (first message interrupted), starting fresh",
			slog.String("session", sessionID),
			slog.String("backend", backendName),
			slog.String("agent", agentID))
		return "", false
	}

	// No external session ID available — the CLI cannot resume a session it has
	// never seen. Clear the id so the backend does not pass an invalid one to
	// --resume; resume stays true so the fork-context injection still runs. Log a
	// warning for diagnosis.
	slog.Warn("session resume: external_session_id is empty, CLI will start a new session (context amnesia)",
		slog.String("session", sessionID),
		slog.String("backend", backendName),
		slog.String("agent", agentID))
	return "", true
}

// resolveForkInjection decides whether this turn must carry injected history, and
// what the resume flag becomes.
//
// Two independent sources:
//
//  1. The LEGACY copied-rows fork: resume is still true (the copied assistant
//     messages are in the DB) but there is no external_session_id, so the CLI has
//     no AI-side context. Its history is rendered on the fly from the copied rows.
//  2. A stored BACKGROUND: a fork that copied no rows (any fork touching a group)
//     left its source timeline in context_state.fork_context. That text is read
//     until the session produces its first successful turn.
//
// The returned resume replaces the caller's value when history was injected. For
// ACP it becomes false: external_session_id is empty, so the pool has no existing
// connection — NewSession (not ResumeSession with an invalid id) is correct, and
// the injected text supplies the context.
func resolveForkInjection(sessionID, backendName, agentID string, resume, isACP bool, resolvedExtID string) (text string, newResume bool) {
	if resume && resolvedExtID == "" {
		if ctx := BuildForkContext(sessionID); ctx != "" {
			slog.Info("fork session: injecting context history",
				slog.String("session", sessionID),
				slog.String("backend", backendName),
				slog.String("agent", agentID),
				slog.Bool("is_acp", isACP))
			if isACP {
				resume = false
			}
			return ctx, resume
		}
	}
	if pending, ok := storedForkBackground(sessionID); ok {
		if isACP {
			resume = false
		}
		return pending, resume
	}
	return "", resume
}

// storedForkBackground returns the pending fork background for a session.
//
// The gate is "this session has not yet produced a successful turn". It must NOT
// be an assistant-count check: a failed turn writes an assistant WARNING row
// (persistTurnWarning), so counting would expire the background after a single
// failure. The counterpart is ClearForkContext, called after a clean turn — that
// write is what actually marks the background as consumed.
//
// The (usually absent) json_extract runs FIRST so an ordinary session pays one
// cheap lookup instead of a chat_history scan on every turn.
func storedForkBackground(sessionID string) (string, bool) {
	pending := GetForkContext(sessionID)
	if pending == "" || SessionHasRealAssistantContent(sessionID) {
		return "", false
	}
	return pending, true
}

// BuildForkContext reads a session's history and formats it as a text block that
// can be prepended to the user's prompt, giving the AI context from the parent
// session when a forked session sends its first message.
//
// This is the queued-message / task-engine path, so it must render history the
// same way a direct send does: the explicit envelope tells the model what it is
// looking at, and the capitalised role names are what the model expects. The
// preset lives in fork_context.go so this path cannot drift from the others.
func BuildForkContext(sessionID string) string {
	return BuildForkContextWithOptions(sessionID, forkInjectionOptions(0))
}

// extractMessageParts renders a message's blocks for fork-context injection:
// text verbatim, tool_use as structured JSON, and thinking/warning/error skipped.
// Empty text blocks are dropped so a message with no renderable content does not
// emit a bare role label.
func extractMessageParts(blocks []model.ContentBlock, toolCallMap map[string]*ToolCallRecord) []string {
	var parts []string
	for _, b := range blocks {
		switch b.Type {
		case contentKeyText:
			if b.Text != "" {
				parts = append(parts, b.Text)
			}
		case eventTypeToolUse:
			tcJSON := FormatToolUseBlock(b, toolCallMap)
			if tcJSON != "" {
				parts = append(parts, tcJSON)
			}
			// thinking, warning, error: skipped
		}
	}
	return parts
}

// prependCardNotices puts the user's card actions in front of the next prompt.
// A slash command must stay the first token, so the notice is skipped there;
// the decision stays undelivered and rides the next real turn.
func prependCardNotices(prompt, sessionID string) string {
	if ai.IsACPSlashCommand(prompt) {
		return prompt
	}
	notice := cardsettle.TakeCardNotices(sessionID)
	if notice == "" {
		return prompt
	}
	return notice + "\n\n" + prompt
}

// appendMediaPrompt appends the media handling rules to a system prompt when
// there is one, or returns them alone when there is not.
func appendMediaPrompt(systemPrompt string) string {
	mediaPrompt := model.BuildMediaPrompt()
	if mediaPrompt == "" {
		return systemPrompt
	}
	if systemPrompt != "" {
		return systemPrompt + "\n\n" + mediaPrompt
	}
	return mediaPrompt
}
