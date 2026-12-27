package ai

import (
	"context"
	"fmt"

	"clawbench/internal/model"
)

// ChatRequest represents a request to the AI backend
type ChatRequest struct {
	Prompt    string
	SessionID string
	WorkDir   string
	// ProjectPath is the session's project root. WorkDir is the same directory
	// for a normal turn but can be a subdirectory (a session started in
	// "src/"), and project-scoped skills hang off the ROOT — so the skill tools
	// need the root, not the working directory.
	//
	// Empty means no project is known; the skill tools then see global skills
	// only, which is the same table the system prompt got.
	ProjectPath    string
	SystemPrompt   string
	Model          string // per-request model override (empty = use global default)
	AgentID        string // agent ID for logging and persistence
	ThinkingEffort string // thinking effort level, e.g., "high"; empty = auto (don't pass flag)
	Mode           string // ACP session mode, e.g., "code", "ask", "architect"; empty = use current
	// ConfigOptions are the user's picks among the agent's own generic config
	// options (wire id → value, e.g. {"fast-mode": "on"}; issue #746). Applied
	// before the prompt like mode/effort, so a pick made while the agent was
	// busy takes effect on the next turn instead of being lost. Ids the agent
	// does not advertise for the model now running are skipped.
	ConfigOptions      map[string]string
	Resume             bool // If true, resume an existing session instead of creating new
	ScheduledExecution bool // If true, this is a task execution — skill-level anti-recursion block
	// AwaitBackground keeps the turn open until the background work it started
	// has reported back. A task posted into a chat is settled by this turn, so
	// the turn must not end before the work it launched. (ScheduledExecution is
	// not set for those: it also changes what the agent is told.)
	AwaitBackground bool
	HasAttachments  bool // If true, the user message carries file attachments (triggers media rules injection)
	// BuiltinBackend records that this turn runs on the in-process built-in
	// agent, decided ONCE when the request is built.
	//
	// It exists so the per-turn rules that depend on it (always inject the
	// system prompt, always carry the media rules) read the same answer instead
	// of each re-deriving it — from the session's backend name in one place and
	// from the agent row in another, which can disagree after a takeover or on a
	// hand-built request. False for a hand-built request that did not set it:
	// ShouldInjectSystemPrompt falls back to the agent lookup then.
	BuiltinBackend         bool
	AssistantMessageCount  int    // Number of finalized assistant messages in the session (0 for new sessions). Used for logging and periodic summary logic.
	HasConversationHistory bool   // True if the session has any messages in DB (user + assistant, finalized + streaming). Drives shouldNewSessionFallback: true blocks silent fallback to NewSession on recovery failure (amnesia prevention). Differs from AssistantMessageCount: a session with only an in-flight user prompt has AssistantMessageCount=0 but HasConversationHistory=true.
	ForkContext            string // Formatted history from parent session, injected on fork's first message so the AI has context
	// ForkContextOnFreshSession marks ForkContext as a FALLBACK rather than
	// normal context: it is injected only when this turn had to start a
	// brand-new agent session because the one it tried to resume was gone.
	// Backend-native forks set it — their happy path resumes the agent's own
	// fork, and injecting the text as well would duplicate the history.
	ForkContextOnFreshSession bool
	// Compacted marks the turn that follows a context compaction (auto or a
	// user-issued /compact). Compaction rewrites the conversation into a summary,
	// so the injected system prompt may no longer be in context; this forces a
	// re-injection regardless of the periodic interval setting. The flag is
	// consumed by the turn that reads it (see service.BuildChatRequest), so it
	// triggers exactly one extra injection.
	Compacted bool

	// Files are THIS turn's attachments (the ones the prompt already names).
	//
	// Only the built-in backend reads them, and only to send an attached picture
	// as a picture: the prompt carries a path, and a path is not an image. They
	// are deliberately NOT replayed with History — that would re-send every
	// earlier screenshot on every turn.
	Files []model.FileEntry

	// History is the prior conversation, oldest first, for backends that run
	// the model themselves instead of delegating to an external CLI.
	//
	// It is populated only for the built-in backend (see
	// ai/backends/builtin). Every external backend keeps its own transcript on
	// its side and resumes it by id, so replaying ours would duplicate the
	// conversation. A backend that ignores this field loses nothing.
	History []HistoryMessage

	// PriorSummary is the compaction summary an earlier turn produced for this
	// session, or "" when the session has never been compacted.
	//
	// It replaces the turns it stood for, so a long session compacts once
	// instead of re-summarizing the same history every turn. Only the built-in
	// backend reads it: an external CLI manages its own compaction.
	PriorSummary string

	// PriorContextTokens is the context size the previous turn ended with, as
	// the provider measured it (0 = no measurement on record).
	//
	// The built-in backend has no external transcript to resume, so at the start
	// of a turn it rebuilds the conversation from our own history and has no
	// number of its own until a round returns. The local estimate is the only
	// alternative, and it under-counts a tool-heavy transcript by more than half
	// (452,035 estimated for a prompt the provider measured at 1,049,910) — so
	// the compaction gate read 45% and let the first request overflow. Passing
	// the last measurement forward gives that gate a floor that matches what the
	// endpoint will enforce.
	//
	// Only the built-in backend reads it; an external CLI measures its own.
	PriorContextTokens int

	// ForceCompact asks the built-in engine to compact this session's
	// conversation before its first model call, bypassing the size gate.
	//
	// Set when the user sent the "/compact" slash command. ACP agents handle
	// that command themselves; the in-process agent has no command channel, so
	// without this flag the text reached the model as prose and nothing was
	// compacted — leaving no way to compact a session that sits under the
	// threshold while the endpoint is already refusing its prompt.
	ForceCompact bool

	// CompactInstructions is the text after "/compact" (e.g. "/compact keep
	// the API notes"). pi lets the user focus the summary; the built-in agent
	// has no slash-command channel, so the words ride this field into the
	// summary prompt as "Additional focus: …". Empty when none were given.
	CompactInstructions string

	// ClawbenchSessionID is this conversation's id in OUR database. Unlike
	// SessionID it is always set, including on a resumed turn of a self-hosted
	// backend (which replays our history instead of resuming an external one).
	//
	// SessionID is the id the BACKEND should work with: our own id for an ACP
	// backend, the id handed to --resume for a CLI one — and that one is
	// deliberately blanked when the external id is unknown (see
	// resolveResumeSessionID), so a CLI is never told to resume an id it has
	// never seen. Anything keyed by the conversation the USER sees must use this
	// field instead. Mid-turn injection is addressed by it: registering the
	// mailbox under SessionID left the registry empty from the second turn on,
	// and every insertion declined as "idle".
	ClawbenchSessionID string
}

// HistoryMessage is one prior turn handed to a self-hosted backend.
//
// Text alone is not enough: an assistant turn that narrates "I ran the tests"
// with no tool call next to it is indistinguishable from one that really did,
// and the model then continues the fiction (it has no record of what it
// actually ran). So the completed tool calls ride along with the turn and the
// backend replays them as real tool_use / tool_result blocks.
type HistoryMessage struct {
	// Role is "user" or "assistant".
	Role string
	// Text is the message body.
	Text string
	// ID is the caller's identifier for this turn (a chat_history row id, or 0
	// when the turn is synthetic). It is opaque to the engine, which only
	// carries it back on a compaction boundary so the caller can tell exactly
	// which stored turn the summary stopped at — the engine's own index into the
	// list is not enough when the two lists are built by different code.
	ID int64 `json:"id,omitempty"`
	// Turn is the zero-based position of this turn in the caller's replayable
	// list. The engine does not read it; the caller uses it to map a compaction
	// boundary (an index into the EXPANDED message list, where one assistant
	// turn with tool calls becomes several messages) back to the stored turn it
	// stands for.
	Turn int `json:"turn,omitempty"`
	// Segments is an assistant turn in the order it happened: what the model
	// said, then the tool calls it made, then what it said after their results,
	// and so on. A call with no stored result is deliberately absent: both wire
	// protocols reject an unanswered tool_use.
	//
	// It replaced a flat Text + Tools pair. Flattening was not merely lossy, it
	// taught the wrong shape: every past turn reached the model as one long
	// narration followed by every call, so the model copied that — it wrote a
	// whole turn's story (final answer included) before making its first call.
	// Segments are replayed as the alternating assistant/tool messages they
	// really were.
	Segments []HistorySegment `json:"segments,omitempty"`
}

// HistorySegment is one step of an assistant turn: the text written at that
// point and the tool calls it introduced. Tools are empty for a final answer;
// Text is empty when the model went straight to a call.
type HistorySegment struct {
	// Text is what the model said in this step.
	Text string `json:"text,omitempty"`
	// Tools are the calls made at the end of this step, in request order.
	Tools []HistoryToolCall `json:"tools,omitempty"`
}

// HistoryToolCall is one completed tool call replayed with its turn.
type HistoryToolCall struct {
	// ID is the provider-assigned call id, used to pair the result.
	ID string `json:"id"`
	// Name is the tool name.
	Name string `json:"name"`
	// Input is the raw JSON arguments the model produced.
	Input string `json:"input,omitempty"`
	// Output is the result text the tool returned.
	Output string `json:"output,omitempty"`
	// IsError marks a failed tool call.
	IsError bool `json:"isError,omitempty"`
}

// ShouldInjectSystemPrompt determines whether the system prompt should be injected
// into the user prompt for CLI backends that lack a --system-prompt flag.
// On the first message (!Resume): always inject.
// On resume: inject every N assistant turns (configured via chat.system_prompt_interval),
// and always on the turn right after a context compaction — see ChatRequest.Compacted.
//
// The built-in (in-process) agent is always true: it has no agent-side session
// that could already hold the system prompt, so every one of its turns sends the
// whole thing. That also keeps the identity section where it belongs — in the
// system prompt — instead of being moved into the user message on every resumed
// turn, which duplicated it AND changed the prefix the provider had cached.
func (r ChatRequest) ShouldInjectSystemPrompt() bool {
	if r.SystemPrompt == "" {
		return false
	}
	if r.isBuiltin() {
		return true
	}
	if !r.Resume {
		return true
	}
	// A compaction rewrote the conversation, so whatever the system prompt
	// contributed may be gone from context. This overrides the interval (whose
	// default is "never") for exactly one turn.
	if r.Compacted {
		return true
	}
	interval := model.ChatSystemPromptInterval
	if interval <= 0 {
		return false
	}
	return r.AssistantMessageCount > 0 && r.AssistantMessageCount%interval == 0
}

// isBuiltin reports whether this turn runs on the in-process agent. The field
// BuildChatRequest set wins; a hand-built request (the scheduler builds its own,
// tests build bare ones) falls back to the agent row.
func (r ChatRequest) isBuiltin() bool {
	if r.BuiltinBackend {
		return true
	}
	a := model.GetAgent(r.AgentID)
	return a != nil && a.BuiltinBackend
}

// Metadata contains additional information about the AI response
type Metadata struct {
	Mode           string `json:"mode,omitempty"`           // ACP mode (e.g., "code", "ask", "architect")
	ThinkingEffort string `json:"thinkingEffort,omitempty"` // Thinking effort level (e.g., "low", "medium", "high")
	Transport      string `json:"transport,omitempty"`      // Backend transport: "acp-stdio" or "in-process" (derived from the agent)
	Model          string `json:"model,omitempty"`
	InputTokens    int    `json:"inputTokens,omitempty"`
	OutputTokens   int    `json:"outputTokens,omitempty"`
	DurationMs     int    `json:"durationMs,omitempty"` // CLI self-reported duration
	WallMs         int    `json:"wallMs,omitempty"`     // Backend wall-clock duration (time from ExecuteStream start to finalization)
	// GenMs is how long the backend actually spent STREAMING the model's output
	// (content/thinking deltas), with tool execution and other waiting removed.
	// WallMs answers "how long did the turn take"; this answers "how long was
	// the model talking", which is the only sound denominator for output speed.
	GenMs int `json:"genMs,omitempty"`
	// TokensPerSecond is OutputTokens/GenMs, filled in once the turn is final.
	// Empty (0) when the backend never streamed (a CLI that emits one text
	// blob) or the measured window is too short to be meaningful — a fabricated
	// speed would be worse than no row at all.
	TokensPerSecond float64 `json:"tokensPerSecond,omitempty"`
	CostUSD         float64 `json:"costUsd,omitempty"`
	// CostCumulative marks CostUSD as the session's CUMULATIVE cost rather than
	// this turn's cost. ACP's usage_update.cost is defined as "Total cumulative
	// cost for session", so every ACP-sourced cost sets this. The executor
	// converts it to a per-turn delta before persisting (see
	// service.normalizeLedgerCost), so SUM(cost_usd) over the ledger is a true
	// total instead of N× the running sum. CLI backends that report a per-turn
	// cost leave it false.
	CostCumulative bool `json:"-"`
	// CostSessionTotal is the raw cumulative cost the agent reported. It rides
	// alongside the per-turn CostUSD so the ledger can diff the NEXT turn
	// against it (including across a server restart, where the connection's
	// in-memory cache is gone). Never serialized into the message JSON — the
	// per-message view must show this turn's cost, not the session's running
	// total.
	CostSessionTotal float64 `json:"-"`
	SessionID        string  `json:"sessionId,omitempty"`
	StopReason       string  `json:"stopReason,omitempty"`
	IsError          bool    `json:"isError,omitempty"`
	ErrorMessage     string  `json:"errorMessage,omitempty"`

	// Extended token usage — populated from per-agent _meta extensions and the
	// (UNSTABLE) PromptResponse.Usage. Mirrors UsageState so the message-level
	// metadata JSON and chat_metadata table can persist the full picture.
	TotalTokens       int `json:"totalTokens,omitempty"`
	CachedReadTokens  int `json:"cachedReadTokens,omitempty"`
	CachedWriteTokens int `json:"cachedWriteTokens,omitempty"`
	ThoughtTokens     int `json:"thoughtTokens,omitempty"`

	// Cache split detail + credit — CodeBuddy OpenAI-style _meta.usage fields
	// (prompt_cache_hit_tokens / prompt_cache_miss_tokens /
	// cache_creation_input_tokens / credit). Message-level counterpart of the
	// UsageState fields; other agents leave them zero.
	CacheCreationTokens int     `json:"cacheCreationTokens,omitempty"`
	CacheHitTokens      int     `json:"cacheHitTokens,omitempty"`
	CacheMissTokens     int     `json:"cacheMissTokens,omitempty"`
	Credit              float64 `json:"credit,omitempty"`

	// UsageByCategory breaks the context window down by component. Currently
	// only CodeBuddy reports it (_meta.codebuddy.ai/usageByCategory); other
	// agents leave it empty.
	UsageByCategory map[string]int64 `json:"usageByCategory,omitempty"`

	// Trace/identity fields — populated from per-agent _meta extensions
	// (CodeBuddy codebuddy.ai/* namespace; Claude/Codex PromptResponse._meta).
	RequestID        string `json:"requestId,omitempty"`
	TraceID          string `json:"traceId,omitempty"`
	MessageID        string `json:"messageId,omitempty"`
	MessageRequestID string `json:"messageRequestId,omitempty"` // CodeBuddy request-scoped ID (differs from messageId which carries the session prefix)
	RequestModelName string `json:"requestModelName,omitempty"` // CodeBuddy human-readable request model (e.g. "GLM-5.1"), paired with Model
	ResponseModelID  string `json:"responseModelId,omitempty"`
	FinishReason     string `json:"finishReason,omitempty"`
	Outcome          string `json:"outcome,omitempty"`
	AgentPhase       string `json:"agentPhase,omitempty"`
}

// Warning reason codes — used by frontend for i18n lookup and visual severity
const (
	ReasonDisconnect = "disconnect" // WS client disconnected
	ReasonTimeout    = "timeout"    // AI response timeout
	// ReasonStalled: the turn produced no model progress for the whole stall
	// window and was closed by the watchdog.
	//
	// Distinct from ReasonTimeout, which means the turn spent its full 30-minute
	// budget. That one is a permanent failure for classification purposes —
	// resuming would spend another full budget — whereas a stall ended early
	// with the budget untouched, so resuming is exactly the right response.
	ReasonStalled = "stalled"
	// ReasonBackgroundStopped: the agent itself stopped an agent-initiated
	// (background) reply, reporting its task state as "stopped".
	//
	// Distinct from ReasonStalled (the host watchdog closed a silent turn) and
	// ReasonContextCancel (the host cancelled the turn): the reply is short
	// because the agent chose to stop it, not because it hung or was killed.
	ReasonBackgroundStopped = "background_stopped"
	ReasonUserCancel        = "user_cancel"    // User explicitly cancelled
	ReasonContextCancel     = "context_cancel" // Context cancelled (generic interruption)
	ReasonEmpty             = "empty"          // AI returned no content
	ReasonParseError        = "parse_error"    // CLI output parsing error
	ReasonBackendExit       = "backend_exit"   // CLI process exited abnormally
	ReasonRequestFailed     = "request_failed" // Codex turn.failed
	ReasonRefused           = "refused"        // ACP stopReason=refusal (agent declined / model unavailable / upstream error)
	ReasonPanic             = "panic"          // AI goroutine panicked
	ReasonRestart           = "restart"        // Server restart/graceful shutdown interrupted the stream
	// ReasonAgentNoRun is a structurally successful ACP turn (stopReason=end_turn,
	// no transport error) that consumed no tokens and produced no content — i.e.
	// the agent accepted the prompt but never ran the model.
	//
	// Distinct from ReasonEmpty: "the model answered with nothing" and "the model
	// was never called" need different remedies. ReasonEmpty means retrying may
	// well fail again; ReasonAgentNoRun means the agent/connection is unhealthy,
	// so a reconnect+retry usually fixes it. The ACP protocol cannot express this
	// distinction (StopReason has no "skipped" value and PromptResponse carries no
	// content field), so it is inferred from the zero-usage + zero-content pair.
	ReasonAgentNoRun = "agent_no_run"
	// ReasonAgentInitTimeout means the agent process was spawned but never
	// answered the ACP Initialize handshake within its budget, so no session
	// (and no model call) was ever established.
	//
	// Distinct from ReasonAgentNoRun (which requires a completed turn) and from
	// ReasonBackendExit (a generic crash/exit): this failure happens strictly
	// before the protocol is up — npx still downloading, machine starved, or the
	// agent blocked on the network. It is deliberately not retried, since the
	// identical handshake would just time out again.
	ReasonAgentInitTimeout = "agent_init_timeout"
	// ReasonAuthRequired means the agent refused to start a session because
	// nobody is signed in (ACP JSON-RPC -32000 AuthenticationRequired, e.g.
	// Command Code's "Not authenticated. Run `cmd login`").
	//
	// Deliberately NOT retryable: no amount of retrying signs the user in. It is
	// a separate reason from ReasonRequestFailed for exactly the reason
	// ReasonAgentInitTimeout is separate — auto-continue treats request_failed as
	// a transient backend hiccup and would otherwise re-prompt three times,
	// writing a spurious user+assistant row pair each time for a failure that can
	// only be fixed in a terminal.
	ReasonAuthRequired = "auth_required"
	// ReasonSessionReset marks a turn that had to open a BRAND-NEW agent session
	// because the agent answered that it no longer has the previous one (ACP
	// business error "session not found" after a process restart — issue #669).
	//
	// It is deliberately neither retryable nor a terminal failure: the turn
	// itself is about to run normally on the fresh session, so auto-continue
	// must not re-send it (that would duplicate the answer) and a group member's
	// turn must still count as clean (otherwise its seen_cursor is not advanced
	// and the same context is injected again next round). The user-facing text
	// rides the block's Text — it is localized server-side — so no frontend i18n
	// key is needed for this reason.
	ReasonSessionReset = "session_reset"
	// ReasonQuotaExhausted means the upstream provider refused the call because
	// the account is out of credit or over its plan limit (HTTP 402, or a
	// provider-specific "quota"/"insufficient balance" error).
	//
	// It needs its own reason for two reasons. The user-facing remedy is
	// specific ("top up or switch model"), which a generic "AI request failed"
	// hides; and it must NOT be auto-continued — retrying an empty balance
	// spends the retry budget and writes a user+assistant row pair per attempt
	// for a failure only the user can fix.
	//
	// Only ACP reports it, in a JSON-RPC error whose data carries
	// `errorName: "provider.quota"` (see opencode_stream.go and
	// isACPQuotaError).
	ReasonQuotaExhausted = "quota_exhausted"
)

// SelectOptionDef describes a single selectable option (e.g., mode, thinking effort level).
// It is structurally identical to ModeDef, ThinkingEffortDef, and ConfigOptionValue —
// all share {ID, Name} with the same JSON tags. SelectOptionDef serves as the unified
// internal type; the domain-specific aliases are kept for JSON serialization compatibility.
//
// The shared LEVEL (model.ModeLevel* / model.EffortLevel*) is deliberately NOT
// here: it is a property of a picker category, and the generic carrier must not
// pretend every selectable option has one. It is applied on the way OUT, at the
// points that build the JSON-facing states (see WithModeLevels / WithEffortLevels).
type SelectOptionDef struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// SelectState carries a unified select-one-from-many state, used internally
// to generalize mode and thinking effort handling. Domain-specific types
// (ModeState, ThinkingEffortState) are kept for JSON API compatibility.
type SelectState struct {
	CurrentID string
	Available []SelectOptionDef
	Category  string // "mode", "thought_level", etc.
}

// IsEmpty returns true if the SelectState has no data at all.
func (s SelectState) IsEmpty() bool {
	return s.CurrentID == "" && len(s.Available) == 0 && s.Category == ""
}

// IsValidOption returns true if the given ID exists in Available.
func (s SelectState) IsValidOption(id string) bool {
	for _, opt := range s.Available {
		if opt.ID == id {
			return true
		}
	}
	return false
}

// ToModeState converts SelectState to a ModeState for JSON serialization.
// Returns nil if the state is empty.
func (s SelectState) ToModeState() *ModeState {
	if s.IsEmpty() {
		return nil
	}
	ms := &ModeState{
		CurrentModeID:  s.CurrentID,
		AvailableModes: make([]ModeDef, len(s.Available)),
	}
	for i, opt := range s.Available {
		ms.AvailableModes[i] = ModeDef{ID: opt.ID, Name: opt.Name}
	}
	return ms
}

// ToModeStateWithLevels is ToModeState with the shared level applied.
// Config-option (ACP v2) mode lists travel through SelectState, which carries
// only {id, name}; without this pass the mode_update events built from it reach
// the client level-less, and the UI falls back to the agent's own names for
// every mode the fallback name table does not cover.
func (s SelectState) ToModeStateWithLevels(backendID string) *ModeState {
	ms := s.ToModeState()
	if ms == nil {
		return nil
	}
	ms.AvailableModes = WithModeLevels(backendID, ms.AvailableModes)
	return ms
}

// ToThinkingEffortState converts SelectState to a ThinkingEffortState for JSON serialization.
// Returns nil if the state is empty.
func (s SelectState) ToThinkingEffortState() *ThinkingEffortState {
	if s.IsEmpty() {
		return nil
	}
	tes := &ThinkingEffortState{
		CurrentID:       s.CurrentID,
		AvailableLevels: make([]ThinkingEffortDef, len(s.Available)),
	}
	for i, opt := range s.Available {
		tes.AvailableLevels[i] = ThinkingEffortDef{ID: opt.ID, Name: opt.Name}
	}
	return tes
}

// ToThinkingEffortStateWithLevels is ToThinkingEffortState with the shared
// level applied — the thinking-effort twin of ToModeStateWithLevels, for the
// same reason: the config-option path drops everything but {id, name}, so
// without this pass an agent's "xhigh" reaches the UI untranslated.
func (s SelectState) ToThinkingEffortStateWithLevels(backendID string) *ThinkingEffortState {
	tes := s.ToThinkingEffortState()
	if tes == nil {
		return nil
	}
	tes.AvailableLevels = WithEffortLevels(backendID, tes.AvailableLevels)
	return tes
}

// NewSelectStateFromMode creates a SelectState from a ModeState.
// Returns an empty SelectState if ms is nil.
func NewSelectStateFromMode(ms *ModeState) SelectState {
	if ms == nil {
		return SelectState{}
	}
	sel := SelectState{
		CurrentID: ms.CurrentModeID,
		Category:  "mode",
	}
	for _, m := range ms.AvailableModes {
		sel.Available = append(sel.Available, SelectOptionDef{ID: m.ID, Name: m.Name})
	}
	return sel
}

// NewSelectStateFromThinkingEffort creates a SelectState from a ThinkingEffortState.
// Returns an empty SelectState if tes is nil.
func NewSelectStateFromThinkingEffort(tes *ThinkingEffortState) SelectState {
	if tes == nil {
		return SelectState{}
	}
	sel := SelectState{
		CurrentID: tes.CurrentID,
		Category:  "thought_level",
	}
	for _, l := range tes.AvailableLevels {
		sel.Available = append(sel.Available, SelectOptionDef{ID: l.ID, Name: l.Name})
	}
	return sel
}

// ModeDef describes a single available session mode (e.g., "ask", "architect", "code").
type ModeDef struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
	// Level places this mode in the shared permission vocabulary
	// (model.ModeLevelReadOnly … model.ModeLevelFullAccess, or one of the
	// off-scale levels), and is empty (model.LevelUnknown) when the mode
	// expresses something other than a permission grant.
	//
	// The host states the LEVEL here and nothing else: the wording of each level
	// is the client's language file, so a Chinese and an English UI name the
	// same rung without duplicating the mapping. `Name` keeps the agent's own
	// label and is what the UI shows for an unknown level.
	Level string `json:"level,omitempty"`
}

// WithModeLevels returns a copy of modes with each entry's Level filled in from
// the shared vocabulary. Modes it does not know keep LevelUnknown.
//
// Applied where a list is READ rather than where it is stored: the table lives
// in code, so a newly classified mode appears without rewriting every persisted
// capability snapshot.
func WithModeLevels(backendID string, modes []ModeDef) []ModeDef {
	if len(modes) == 0 {
		return modes
	}
	out := make([]ModeDef, len(modes))
	for i, m := range modes {
		m.Level = model.ModeLevel(backendID, m.ID, m.Name)
		out[i] = m
	}
	return out
}

// ModeState carries the current and available session modes for an ACP session.
type ModeState struct {
	CurrentModeID  string    `json:"currentModeId"`
	AvailableModes []ModeDef `json:"availableModes"`
}

// ThinkingEffortDef describes a single available thinking effort level (e.g., "low", "medium", "high").
type ThinkingEffortDef struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
	// Level places this effort in the shared vocabulary (model.EffortLevelLow …
	// model.EffortLevelMax), and is empty (model.LevelUnknown) for an id neither
	// table knows. Same contract as ModeDef.Level: the host states the level, the
	// client's language file supplies the wording.
	Level string `json:"level,omitempty"`
}

// WithEffortLevels returns a copy of levels with each entry's Level filled in
// from the shared vocabulary. Levels it does not know keep LevelUnknown.
func WithEffortLevels(backendID string, levels []ThinkingEffortDef) []ThinkingEffortDef {
	if len(levels) == 0 {
		return levels
	}
	out := make([]ThinkingEffortDef, len(levels))
	for i, l := range levels {
		l.Level = model.EffortLevel(backendID, l.ID)
		out[i] = l
	}
	return out
}

// ModelListState carries the current and available models from an ACP agent.
// Populated from ACP config options with Category "model".
type ModelListState struct {
	// ConfigID is the config-option id the agent advertised for this option
	// (e.g. "model"); empty when the agent did not report one. Kept so senders
	// can address the option by the agent's own id instead of a hardcoded guess.
	ConfigID       string             `json:"configId,omitempty"`
	CurrentModelID string             `json:"currentModelId"`
	Models         []model.AgentModel `json:"models"`
	// ResolvedModels is the model list after merging with the CLI-discovered
	// list: ACP membership wins, the CLI list supplies order and names. Clients
	// render this directly instead of merging the two sources themselves.
	//
	// Empty when the CLI list was unavailable at emit time; clients then fall
	// back to Models.
	ResolvedModels []model.AgentModel `json:"resolvedModels,omitempty"`
	// AgentID names the agent this state was resolved for. Only in-process
	// backends set it: their list is derived per agent rather than collected
	// over a handshake, and the derivation needs the agent to know which
	// provider it is bound to. Consumers narrow with it so one agent's list can
	// never be served for another. Empty for ACP state (the registry keys it).
	AgentID string `json:"-"`
}

// ThinkingEffortState carries the current and available thinking effort levels for an ACP session.
// Populated from ACP config options with Category "thought_level".
type ThinkingEffortState struct {
	// ConfigID is the config-option id the agent advertised for this option
	// (e.g. claude-agent-acp uses "effort"); empty when unreported.
	ConfigID        string              `json:"configId,omitempty"`
	CurrentID       string              `json:"currentId"`
	AvailableLevels []ThinkingEffortDef `json:"availableLevels"`
	// UserPicked marks CurrentID as an EXPLICIT user choice (issue #552).
	//
	// False means CurrentID is the value the AGENT reports for itself — its
	// per-model default. The two must stay distinguishable: only a user pick
	// may be replayed on later turns and persisted as the session's setting,
	// otherwise the agent's "low" default becomes sticky and silently replaces
	// whatever the user configured.
	UserPicked bool `json:"userPicked,omitempty"`
}

// ConfigOptionValue represents a selectable value within a config option.
type ConfigOptionValue struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// ConfigOptionDef describes a session config option (v2 style).
// Only options with Category "mode" are relevant for mode switching.
type ConfigOptionDef struct {
	ID       string              `json:"id"`
	Name     string              `json:"name,omitempty"`
	Category string              `json:"category,omitempty"` // "mode", etc.
	Values   []ConfigOptionValue `json:"values,omitempty"`
}

// ConfigOptionState carries the current value and available options for a config option.
type ConfigOptionState struct {
	ConfigID  string            `json:"configId"`
	CurrentID string            `json:"currentValueId"`
	Options   []ConfigOptionDef `json:"options,omitempty"`
}

// ExtraConfigOption is an agent-advertised select option that ClawBench has no
// dedicated plumbing for (mode / model / thought_level each have their own).
//
// The first user is codex-acp's "Fast mode": a select with id "fast-mode",
// category "model_config" and values on/off, advertised only for models that
// support the faster service tier. Rather than hardcoding each such option, the
// UI renders whatever the agent advertises from this generic shape — the name,
// description and value labels all come from the agent, so no per-option
// translation is needed.
//
// Both the option LIST and its current value are session-scoped: codex only
// advertises Fast mode for models that support it, so an agent-level cache
// would leak the toggle into sessions running a different model.
type ExtraConfigOption struct {
	ConfigID    string `json:"configId"` // wire id, e.g. "fast-mode"
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Category    string `json:"category"` // e.g. "model_config"
	// Type is "select" (the default) or "boolean". A boolean option has no
	// Values; CurrentID is "true" or "false".
	Type      string              `json:"type,omitempty"`
	CurrentID string              `json:"currentValueId,omitempty"` // empty when the agent reported none
	Values    []ConfigOptionValue `json:"values,omitempty"`
}

// AvailableCommandInfo represents a slash command discovered from an ACP agent
// via the available_commands_update session notification.
type AvailableCommandInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	InputHint   string `json:"inputHint,omitempty"`
}

// PlanEntry represents a single entry in an agent's execution plan.
type PlanEntry struct {
	Content  string `json:"content"`
	Priority string `json:"priority"`
	Status   string `json:"status"`
}

// PlanState carries the full plan with entries from an ACP plan update.
type PlanState struct {
	Entries []PlanEntry `json:"entries"`
}

// TeamMember is one member of a CodeBuddy Agent Team, as reported in the
// teamUpdate extension (see docs/dev/codebuddy_acp_team_integration.md §1.1).
//
// Status, Activity and Lifecycle evolve independently on the wire: a member
// typically reaches status=completed, then activity=idle, and only later
// lifecycle=terminated. Consumers must not infer one from another.
type TeamMember struct {
	Name          string          `json:"name"`
	AgentType     string          `json:"agentType,omitempty"`
	Color         string          `json:"color,omitempty"`
	Description   string          `json:"description,omitempty"`
	Status        string          `json:"status,omitempty"`   // pending|running|completed|failed|killed
	Activity      string          `json:"activity,omitempty"` // starting|working|idle
	Lifecycle     string          `json:"lifecycle,omitempty"`
	TaskID        string          `json:"taskId,omitempty"`
	SessionID     string          `json:"sessionId,omitempty"`
	TokenUsage    *TeamTokenUsage `json:"tokenUsage,omitempty"`
	ToolCallCount int             `json:"toolCallCount"`
}

// TeamTokenUsage is the per-member token accounting carried in teamUpdate.
type TeamTokenUsage struct {
	InputTokens       int `json:"inputTokens"`
	OutputTokens      int `json:"outputTokens"`
	LastContextWindow int `json:"lastContextWindow,omitempty"`
}

// TeamState is a full snapshot of a CodeBuddy Agent Team, parsed from
// session_info_update._meta["codebuddy.ai/teamUpdate"]. It is a session-level
// live state (like PlanState/UsageState): the latest snapshot wins, and it is
// cached on the connection rather than persisted per message.
type TeamState struct {
	Type       string `json:"type"` // team_created|team_deleted|member_status_change|team_idle|team_busy
	TeamName   string `json:"teamName"`
	IsAutoTeam bool   `json:"isAutoTeam,omitempty"`
	// HasLive is a pointer so the "absent" state survives serialization: some
	// snapshots (notably the first member_status_change) omit hasLiveMembers
	// entirely, and the frontend only treats an *explicit* false as "team
	// ended". A plain bool would marshal the zero value as `false`, making an
	// absent flag indistinguishable from an explicit false and prematurely
	// ending the panel. Same rationale as IsAutoTeam, opposite direction.
	HasLive *bool        `json:"hasLiveMembers,omitempty"`
	Members []TeamMember `json:"members"`
}

// UsageState carries context window usage information from an ACP UsageUpdate.
type UsageState struct {
	Used              int     `json:"used"`                        // Tokens currently in context
	Size              int     `json:"size"`                        // Total context window size in tokens
	InputTokens       int     `json:"inputTokens,omitempty"`       // Total input tokens across all turns (from PromptResponse.Usage)
	OutputTokens      int     `json:"outputTokens,omitempty"`      // Total output tokens across all turns (from PromptResponse.Usage)
	TotalTokens       int     `json:"totalTokens,omitempty"`       // Sum of all token types (from PromptResponse.Usage)
	CachedReadTokens  int     `json:"cachedReadTokens,omitempty"`  // Cache read tokens (from PromptResponse.Usage)
	CachedWriteTokens int     `json:"cachedWriteTokens,omitempty"` // Cache write tokens (from PromptResponse.Usage)
	ThoughtTokens     int     `json:"thoughtTokens,omitempty"`     // Reasoning/thinking tokens (from PromptResponse.Usage)
	Cost              float64 `json:"cost,omitempty"`              // Cumulative session cost (0 = not set)
	Currency          string  `json:"currency,omitempty"`          // ISO 4217 currency code (e.g., "USD")

	// Extended cache/credit details — populated from per-agent _meta extensions.
	// CodeBuddy reports these inside session/update._meta.usage (OpenAI-style);
	// other agents leave them zero.
	CacheCreationTokens int     `json:"cacheCreationTokens,omitempty"` // cache_creation_input_tokens
	CacheHitTokens      int     `json:"cacheHitTokens,omitempty"`      // prompt_cache_hit_tokens
	CacheMissTokens     int     `json:"cacheMissTokens,omitempty"`     // prompt_cache_miss_tokens
	Credit              float64 `json:"credit,omitempty"`              // CodeBuddy credit consumed for the turn

	// UsageByCategory breaks the context window down by component. Currently
	// only CodeBuddy reports it (_meta.codebuddy.ai/usageByCategory).
	UsageByCategory map[string]int64 `json:"usageByCategory,omitempty"`
}

// StreamEvent represents a single event in the streaming output
type StreamEvent struct {
	Type    string // "content", "thinking", "metadata", "done", "error", "tool_use", "tool_result", "card", "queue_drain", "queue_inject", "queue_cancel", "queue_added", "session_capture", "mode_update", "config_update", "config_options_update", "commands_update", "thinking_effort_update", "plan_update", "model_list_update", "usage_update", "user_message", "system_message", "stream_start", "replay_done", "content_reset"
	Content string // Incremental text (Type=content, Type=thinking) or captured session ID (Type=session_capture)
	// ThinkID is the stable identity of a thinking block, set on Type=thinking
	// from the moment the block opens (see AccumulateBlock, which mints it and
	// reports it back to the caller). It rides the WS event so a client knows
	// the block's identity at creation time instead of having to infer it later
	// from a DB snapshot — inference that mispaired blocks whenever the live
	// placeholder and the DB disagreed on ordering.
	ThinkID     string // thinking: stable block identity, assigned when the block opens
	Reason      string // Structured reason code for i18n (e.g. "disconnect", "timeout", "parse_error")
	ErrorCode   int    // Structured error code (e.g. ACP JSON-RPC code -32603)
	HTTPStatus  int    // Upstream HTTP status when available (e.g. 500)
	ErrorSource string // "agent" | "clawbench" | "network"
	ErrorDetail string // Agent's own failure reason when the code alone is uninformative (e.g. CodeBuddy reports -32603 for every internal error); may be empty
	// LoginCmd is the one-off sign-in command the user must run in a terminal
	// (e.g. "cmdc login"). Set only on ReasonAuthRequired, so the client can
	// offer a "copy the command" action instead of making the user retype it
	// out of the prose message. Empty when the backend declares no LoginCmd.
	LoginCmd string
	// LoginHint is the backend-declared, human-readable sign-in instruction
	// (e.g. "运行 claude 登录"). Set on the same auth_required event as
	// LoginCmd so every backend can explain its own login method; the client
	// renders it verbatim and keeps no backend-id table.
	LoginHint string
	// Backend is the agent's backend id (e.g. "doubao"). Carried on the
	// auth_required event so the client can act on the backend's own sign-in
	// flow without knowing which agent produced the error.
	Backend string
	// LoginQR is true when that backend also declares an in-app QR sign-in
	// (BackendSpec.QRLoginCmd). Only set together with LoginCmd.
	LoginQR bool
	Meta    *Metadata // Metadata (Type=metadata)
	Error   string    // Error message (Type=error)
	Tool    *ToolCall // Tool call info (Type=tool_use, Type=tool_result)
	// Card is set on a "card" event: a card block the platform planted mid-turn
	// (the dialog ask card a blocking ACP form elicitation becomes). The
	// executor appends it to the message's blocks (AccumulateBlock) so it is
	// persisted with the turn and replayed from history, and rides the wire as
	// its own JSON so a live client renders it without a reload.
	Card           *model.ContentBlock
	QueueEvent     *QueueEventData        // Queue data (Type=queue_drain, queue_inject, queue_cancel)
	Mode           *ModeState             // Mode state (Type=mode_update)
	Config         *ConfigOptionState     // Config option state (Type=config_update)
	ConfigOptions  []ExtraConfigOption    // Agent-specific select options (Type=config_options_update)
	Commands       []AvailableCommandInfo // Slash commands (Type=commands_update)
	ThinkingEffort *ThinkingEffortState   // Thinking effort state (Type=thinking_effort_update)
	Plan           *PlanState             // Plan state (Type=plan_update)
	ModelList      *ModelListState        // Model list state (Type=model_list_update)
	Usage          *UsageState            // Usage state (Type=usage_update)
	ToolMeta       *ToolCallMeta          // Extracted tool metadata for WS forwarding (Type=tool_use, Type=tool_result)
	UserMessage    *UserMessageData       // User message for cross-device sync (Type=user_message)
	SystemMessage  *SystemMessageData     // System timeline event (Type=system_message)
	// Summary carries a compaction summary (Type=compacted). The executor
	// persists it so the next turn starts from the compacted state instead of
	// re-summarizing the same history.
	Summary string
	// CompactedThroughHistory is the index (in ChatRequest.History, the list of
	// turns replayed to the backend) of the last turn the summary folded, or -1
	// when no replayed turn was folded (Type=compacted). The executor turns it
	// into a stored boundary so the next turn does not skip the recent turns the
	// engine deliberately kept verbatim.
	CompactedThroughHistory int
	// CompactedThroughMessageID is the stored id (HistoryMessage.ID) of that
	// same turn, 0 when unknown. It is the boundary the executor records; the
	// index is the fallback.
	CompactedThroughMessageID int64
	QueueAdded                *QueueAddedData     // A message was enqueued (Type=queue_added)
	QueueReordered            *QueueReorderedData // The queue's manual order changed (Type=queue_reordered)
	StreamStart               *StreamStartData    // Stream start (Type=stream_start) — carries streaming message DB id
	// Blocks is set on a "final_blocks" event: the turn's FINAL content, exactly
	// what Finalize wrote to the row — thinking text in full, tool_use blocks in
	// the SLIM shape (model.SlimBlocks: name/status/done/summary, no
	// input/output; those live in chat_tool_calls and reach the browser through
	// the tool-detail loader). The frame builder in internal/ws applies
	// SlimBlocks, so the row and the frame stay one shape. It is emitted after
	// Finalize and before the terminal event, so a client can ADOPT the server's
	// copy instead of reconciling its live text against the DB snapshot by
	// string comparison — the reconciliation is what rendered a reply twice when
	// the two shapes disagreed (ask-question spans live vs converted blocks in
	// the DB). See runTurnFinalize.
	Blocks []model.ContentBlock
	// StreamFinish is set on a "stream_finalize" event: ONE producer turn has
	// ended and its streaming bubble should be finalized, WITHOUT ending the
	// whole run. Used by group chats, where each member turn must close its own
	// bubble before the next member's stream_start so the next bubble opens.
	// Distinct from the terminal "done" (which also clears loading / ends the
	// run). See StreamFinishData.
	StreamFinish *StreamFinishData
	// SteerBoundary is set on a "steer_boundary" event: the exact point where a
	// mid-turn injected user message entered the running turn. It lets the
	// service layer split the assistant reply into two messages at that point
	// (before/after the injection) instead of rendering the injected question
	// below a reply that is still streaming. See SteerBoundaryData.
	SteerBoundary *SteerBoundaryData
	// StreamSplit is set on a "stream_split" event: the service layer finalized
	// the "before" half of a split assistant reply and opened a new "after"
	// message. It carries the new streaming row's id so clients can create a
	// placeholder anchored to the injected question. See StreamSplitData.
	StreamSplit *StreamSplitData
	// ParentToolCallID is the parent Agent tool-call id for sub-agent content
	// (Type=content, Type=thinking). Empty for top-level content. Extracted from
	// the backend's _meta parent-link key; lets the frontend group a sub-agent's
	// thinking/text under the Agent card that spawned it.
	ParentToolCallID string `json:"parent_tool_call_id,omitempty"`
	// Team is the full team snapshot (Type=team_update). Session-level state:
	// the latest snapshot replaces the previous one.
	Team *TeamState `json:"team,omitempty"`
	// RetryNotice is set on a "retry_notice" event: the agent is retrying an
	// upstream failure on its own, so the turn is neither over nor progressing.
	// See RetryNoticeData.
	RetryNotice *RetryNoticeData `json:"retryNotice,omitempty"`
	// MemberName is the Agent Team member that produced this event (Type=content,
	// thinking, tool_use, tool_result). Empty for top-level content and for
	// ordinary sub-agents. Extracted from _meta["codebuddy.ai/memberEvent"];
	// team members carry no parentToolCallId, so this is the only attribution
	// the wire provides (see docs/dev/codebuddy_acp_team_integration.md §1.3).
	MemberName string `json:"member_name,omitempty"`
	// MemberColor is the member's display color (wire name, e.g. "blue"),
	// resolved from the latest team snapshot. Lets the member's timeline accent
	// match the roster. Empty when unknown.
	MemberColor string `json:"member_color,omitempty"`
	// StreamingMessageID is the chat_history row id of the assistant message
	// this event belongs to. The service layer stamps it on every outgoing
	// event of a turn. It lets the frontend route a content/thinking/tool event
	// to the CORRECT bubble when several streams run concurrently on one
	// timeline (parallel group speaking): without it the frontend can only pick
	// "the single streaming bubble", which is wrong once there are several.
	// 0 means "not stamped" (e.g. session-level events with no owning row), and
	// the frontend then falls back to single-stream resolution.
	StreamingMessageID int64 `json:"streaming_message_id,omitempty"`
	// StreamSeq is this event's place in its session's stream, stamped once when
	// the event is CREATED (see stream_seq.go). The delivery layer uses it to
	// notice a missing stretch of a reply and resend it, and ships it to the
	// client so a gap is visible instead of silently rendered as "that text
	// never existed". Zero when the producer does not number its events.
	StreamSeq int64 `json:"stream_seq,omitempty"`
}

// StreamStartData carries the streaming message DB id for the stream_start event.
// Emitted by the service layer once per prompt so any client (including ones
// that opened the session mid-stream) can create a streaming placeholder
// anchored to the authoritative DB row id.
type StreamStartData struct {
	MessageID int64 `json:"message_id"`
	// SessionID is the session the streaming row was written to (see
	// UserMessageData.SessionID for why the envelope's id can differ).
	SessionID string `json:"session_id,omitempty"`
	// SpeakerID is the group-member session row id that produced this stream
	// (empty for ordinary single-agent turns). It is NOT a real agent id: it
	// identifies the speaker for attribution/rendering in a group chat.
	SpeakerID string `json:"speaker_id,omitempty"`
}

// StreamFinishData carries the streaming row id of the producer turn that just
// ended (0 when the turn never opened a row). Lets the frontend finalize that
// bubble without touching the run's loading state.
type StreamFinishData struct {
	MessageID int64 `json:"message_id"`
}

// SteerBoundaryData identifies the point where a mid-turn injected message
// entered the running turn. Emitted by the ACP layer when the agent echoes back
// the clientUserMessageId of an injection this host issued (CodeBuddy's
// user_message_chunk receipt — see docs/dev/codebuddy_acp_extensions.md §9.6).
//
// The service layer splits the assistant reply here: everything accumulated so
// far is finalized as the "before" message, and subsequent content becomes a
// new "after" message. ClientUserMessageID is the injected question's queueId —
// it is the correlation token that lets the host recognize its OWN injection
// echo, not a sort anchor (the injected row is materialized into chat_history
// before the "after" row, so id order is already correct).
type SteerBoundaryData struct {
	ClientUserMessageID string `json:"client_user_message_id"`
}

// StreamSplitData announces that an assistant reply was split in two at a
// mid-turn injection point. The service layer emits it right after finalizing
// the "before" message and creating the "after" streaming row, so any client
// (including one that opened the session mid-turn) can render the second bubble
// without waiting for a reload.
type StreamSplitData struct {
	// MessageID is the DB id of the new "after" streaming assistant row.
	MessageID int64 `json:"message_id"`
}

// RetryNoticeData describes an in-flight upstream retry.
//
// It exists because a retrying CLI emits NOTHING for the duration: measured
// against opencode 2.2.6 with a persistent 429, the agent retried eleven times
// over ~85 seconds and then reported the terminal error. The user saw a spinner
// with no explanation for well over a minute, which is indistinguishable from a
// hang.
//
// Deliberately NOT a warning block: a retry that SUCCEEDS must leave no trace in
// the transcript (a permanent "rate limited" card on a turn that actually
// worked is misleading, and — because classification reads reasons off blocks —
// it also made the turn look failed). The frontend shows this as a transient
// notice and drops it on the next content event or the terminal one.
type RetryNoticeData struct {
	// Attempt is the retry number the agent is starting, when it reports one.
	// 0 means "unknown".
	Attempt int `json:"attempt,omitempty"`
	// Message is the upstream error text (e.g. "Rate limit exceeded"). Shown as
	// a detail so the user can tell a transient limit from an outage.
	Message string `json:"message,omitempty"`
	// HTTPStatus is the upstream status when known (429, 503, …).
	HTTPStatus int `json:"http_status,omitempty"`
}

// ToolCall represents a tool invocation by the AI.
// Each backend parser must normalize tool names and input field names
// to the canonical conventions before emitting ToolCall events:
//
//	Canonical tool names: Read, Write, Edit, Bash, Glob, Grep, LS, ...
//	Canonical input fields: file_path (not filePath), command, old_string, new_string, ...
type ToolCall struct {
	Name   string // Canonical tool name (e.g., "Read", "Bash", "Edit")
	ID     string // Tool call ID
	Input  string // Tool input (JSON string with canonical field names, accumulated incrementally)
	Output string // Tool execution output text (populated when available)
	Status string // Tool execution status: "success", "error", "" (unknown)
	Done   bool   // Whether the tool call input is complete
	// Queued marks a call that has been announced with its final arguments but
	// has NOT started: it is waiting for an earlier call of the same batch to
	// finish (a sequential batch), or — in a concurrent batch of sub-agents —
	// for a sub-agent concurrency slot to free up. Only the built-in agent runs
	// its own batches and can know this; ACP backends report a call when it is
	// already running, so they leave it false. The UI paints such a card as
	// waiting rather than running.
	Queued bool
	// DurationMs is the wall-clock execution time in milliseconds.
	// Injected by SessionExecutor when the tool completes; backend parsers
	// leave it 0 (unknown).
	DurationMs int `json:"duration_ms,omitempty"`
	// NotFoundThisRun reports that the call named a tool this run does not
	// have. Set by the builtin backend from the agentcore event flag, so the
	// rejected-call cleanup can drop the block by FACT rather than by matching
	// backend-specific error prose. Backends that cannot know stay false.
	NotFoundThisRun bool `json:"not_found_this_run,omitempty"`
	// ParentToolCallID is the id of the parent Agent tool call that spawned the
	// sub-agent which produced this tool call, or "" for top-level calls. Set
	// by the ACP parse layer from the backend's _meta parent-link key (see
	// acp_parent_link.go). Used to group sub-agent content in the UI.
	ParentToolCallID string `json:"parent_tool_call_id,omitempty"`
}

// maxToolOutputBytes limits tool output stored per tool call to prevent
// unbounded DB growth from tools like Bash or Read with large output.
const maxToolOutputBytes = 51200 // 50KB

// truncateToolOutput truncates tool output exceeding maxToolOutputBytes
// and appends a truncation marker.
func truncateToolOutput(output string) string {
	if len(output) <= maxToolOutputBytes {
		return output
	}
	return output[:maxToolOutputBytes] + fmt.Sprintf("\n[truncated: original %d bytes]", len(output))
}

// QueueEventData carries data for the queue_* WS events.
//
//   - queue_drain:  the message starts its OWN turn — finalize the current
//     streaming reply and open a new assistant placeholder.
//   - queue_inject: the message joined the RUNNING turn — clear its pending
//     state but do NOT open a new placeholder (the reply in flight continues).
//   - queue_cancel: emitted when the user cancels while messages are queued.
type QueueEventData struct {
	SessionID string   `json:"sessionId,omitempty"` // Session this event belongs to (for frontend routing)
	QueueID   string   `json:"queueId,omitempty"`   // Client-generated ID for matching the queue entry (queue_drain, queue_inject)
	QueueIDs  []string `json:"queueIds"`            // IDs of cancelled queued messages (queue_cancel) — may be empty
	MessageID int64    `json:"messageId,omitempty"` // DB ID of the materialized user message (queue_drain, queue_inject)
}

// UserMessageData carries a user message for cross-device synchronization.
// Emitted via StreamHub.EmitToSession after AddChatMessage succeeds,
// so other devices subscribed to the same session see the message in real-time.
type UserMessageData struct {
	MessageID      int64             `json:"messageId"`                // chat_history row ID (the message is always persisted before this event)
	Content        string            `json:"content"`                  // Raw user message text
	Files          []model.FileEntry `json:"files,omitempty"`          // File attachments
	SenderClientID string            `json:"senderClientId,omitempty"` // WS client ID of the sender (to skip self-echo)
	QueueID        string            `json:"queueId,omitempty"`        // Client queue ID the sender used, so it can adopt this row's id
	// Injected marks a message that joined the RUNNING assistant reply
	// (mid-turn steering) rather than starting its own turn. Set only for a
	// merge-only injection (claude/codex), which the frontend annotates with a
	// "回复已并入上一轮" hint. Mirrors chat_history.injected.
	Injected bool `json:"injected,omitempty"`
	// Source names a non-user producer: "scheduled" for a task run posted into
	// this conversation ("in-chat" mode). Empty when the user typed it here.
	// Mirrors chat_history.source so the bubble can say where it came from.
	Source string `json:"source,omitempty"`
	// SpeakerID attributes a user message to a workflow node session (node chat
	// / answer cards), so live node views can filter it without a reload.
	SpeakerID string `json:"speakerId,omitempty"`
	// SessionID is the session the row was WRITTEN TO. A workflow node turn
	// persists to its own node session while broadcasting on the run session
	// (see TurnSpec.PersistSessionID), so the envelope's session_id is not where
	// the message lives. Carrying it lets a live view filter exactly like it
	// does after a reload, where the aggregate query stamps the same field.
	SessionID string `json:"sessionId,omitempty"`
}

// QueueReorderedData announces the new manual order of a session's queue.
//
// The whole order is carried, not a from/to pair: every device applies it
// wholesale, so a dropped or out-of-order frame can never leave two clients
// disagreeing about which message runs next.
type QueueReorderedData struct {
	SessionID string   `json:"sessionId"`
	QueueIDs  []string `json:"queueIds"`
}

// SystemMessageData carries a role='system' timeline event (a membership change)
// for real-time broadcast, so it appears in the group timeline the moment it is
// written instead of only after a full history reload.
//
// Distinct from UserMessageData on purpose: a user message renders as a user
// bubble, but a system event renders as a centered thin row (ChatMessageItem
// role==='system'). MessageID is the authoritative chat_history row id and is
// the frontend's dedup key — the same event delivered twice must render once.
type SystemMessageData struct {
	MessageID int64  `json:"messageId"`
	Content   string `json:"content"`
}

// QueueAddedData announces a message that was just ENQUEUED (waiting for the
// drain loop) so every subscribed device can render it in the queue panel.
//
// Distinct from UserMessageData: a queued message has no chat_history row yet
// (it is materialized only at dequeue), so there is no MessageID. This event
// replaces the old misuse of user_message{queued:true} for that purpose.
type QueueAddedData struct {
	QueueID        string            `json:"queueId"`
	Text           string            `json:"text"`
	Files          []model.FileEntry `json:"files,omitempty"`
	SenderClientID string            `json:"senderClientId,omitempty"`
	// Source mirrors chat_history.source: "scheduled" when a task queued this
	// message into the conversation. The pending bubble can then say where it
	// came from before it is materialized.
	Source string `json:"source,omitempty"`
}

// AIBackend defines the interface for AI backend implementations
type AIBackend interface {
	// Name returns the backend identifier (e.g., "claude", "codebuddy")
	Name() string

	// ExecuteStream runs the AI backend and returns a channel of streaming events.
	//
	// Producer contract: the returned channel MUST always be closed, even on
	// error, cancellation, or abnormal process exit. Consumers drain the channel
	// until it closes (see SessionExecutor.Finalize) to unblock producer sends,
	// so a producer that never closes its channel can hang the consumer.
	ExecuteStream(ctx context.Context, req ChatRequest) (<-chan StreamEvent, error)
}
