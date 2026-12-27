package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

// mockACPAgent implements acp.Agent for E2E testing.
// It simulates a real ACP agent that provides slash commands, modes, and config options.
type mockACPAgent struct {
	conn     *acp.AgentSideConnection
	sessions map[string]*mockSession
	mu       sync.Mutex
	dataDir  string // directory for per-session message persistence
}

type mockMessage struct {
	Role string `json:"role"` // "user" or "assistant"
	Text string `json:"text"`
}

type mockSession struct {
	cancel         context.CancelFunc
	mode           string
	thinkingEffort string
	model          string
	// turn increments per Prompt. Real ACP agents mint a fresh toolCallId for
	// every tool call; reusing a fixed id across turns collides with the
	// client's per-(session, toolCallId) caches and the frontend's id-keyed
	// blocks, which is what made the permission e2e order-dependent.
	turn     int
	messages []mockMessage // in-memory history (loaded from disk on resume/load)
}

// Mock slash commands (similar to what CodeBuddy provides)
var mockCommands = []acp.AvailableCommand{
	{Name: "commit", Description: "Create a git commit", Input: &acp.AvailableCommandInput{Unstructured: &acp.UnstructuredCommandInput{Hint: "commit message"}}},
	{Name: "help", Description: "Show available commands and usage"},
	{Name: "review", Description: "Review code for issues", Input: &acp.AvailableCommandInput{Unstructured: &acp.UnstructuredCommandInput{Hint: "file or description"}}},
	{Name: "test", Description: "Run tests", Input: &acp.AvailableCommandInput{Unstructured: &acp.UnstructuredCommandInput{Hint: "test pattern"}}},
	{Name: "plan", Description: "Create an implementation plan", Input: &acp.AvailableCommandInput{Unstructured: &acp.UnstructuredCommandInput{Hint: "feature description"}}},
	{Name: "fix", Description: "Fix a bug or issue", Input: &acp.AvailableCommandInput{Unstructured: &acp.UnstructuredCommandInput{Hint: "bug description"}}},
	{Name: "search", Description: "Search the codebase", Input: &acp.AvailableCommandInput{Unstructured: &acp.UnstructuredCommandInput{Hint: "search query"}}},
	{Name: "doc", Description: "Generate documentation", Input: &acp.AvailableCommandInput{Unstructured: &acp.UnstructuredCommandInput{Hint: "topic"}}},
}

// Mode constants
const (
	modeCode       = "code"
	modePlan       = "plan"
	modeBypass     = "bypass-permissions"
	modeCodeName   = "Code"
	modePlanName   = "Plan"
	modeBypassName = "Bypass Permissions"
)

// Thinking effort constants
const (
	effortLow        = "low"
	effortMedium     = "medium"
	effortHigh       = "high"
	effortLowName    = "Low"
	effortMediumName = "Medium"
	effortHighName   = "High"
)

// Model constants. A real ACP agent reports its model list as a
// `category: "model"` session config option in the session/new response — it is
// how the client learns which models the agent can actually run. The mock must
// do the same: without it, ClawBench's "ACP unconfirmed → hide CLI guess list"
// gate (see ai.HasConfirmedACPModels) correctly hides the agent's CLI-discovered
// models, and the model picker renders empty.
const (
	modelProID    = "mock-pro"
	modelProName  = "Mock Pro"
	modelFastID   = "mock-fast"
	modelFastName = "Mock Fast"
)

// Config option types (ACP protocol field).
const configOptionTypeSelect = "select"

// modelConfigOption builds the `category: "model"` session config option a real
// ACP agent reports at session/new. current is the agent's selected model id.
func modelConfigOption(current string) acp.SessionConfigOption {
	category := acp.SessionConfigOptionCategoryModel
	return acp.SessionConfigOption{
		Select: &acp.SessionConfigOptionSelect{
			Id:           acp.SessionConfigId("model"),
			Name:         "Model",
			Type:         configOptionTypeSelect,
			Category:     &category,
			CurrentValue: acp.SessionConfigValueId(current),
			Options: acp.SessionConfigSelectOptions{
				Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
					acp.SessionConfigSelectOption{Name: modelProName, Value: acp.SessionConfigValueId(modelProID)},
					acp.SessionConfigSelectOption{Name: modelFastName, Value: acp.SessionConfigValueId(modelFastID)},
				},
			},
		},
	}
}

// acpMockOmitPermRawInputMarker in a user prompt makes the mock reproduce
// Cursor's permission framing: the tool_call carries rawInput but the
// session/request_permission for the same tool call omits it. Used by the
// permission e2e to verify the server recovers the input from the tool_call.
const acpMockOmitPermRawInputMarker = "[mock:omit-perm-rawinput]"

// acpMockSlowReplyPrefix starts a per-turn override of the reply delay, e.g.
// "[mock:slow-reply:12000]" waits 12s before the first word of that turn.
//
// ACP_MOCK_REPLY_DELAY_MS is a single global value tuned so two messages typed
// back to back still land in the queue — but the gap between two consecutive
// `ChatPage.sendMessage` calls is not constant: measured 0.4s normally and
// ~2.1s on WebKit right after a send (the input row re-renders and Playwright's
// actionability checks wait it out). A spec that must still be streaming while
// several more messages are typed and edited therefore cannot rely on the
// global delay; it asks for a long turn explicitly instead.
const acpMockSlowReplyPrefix = "[mock:slow-reply:"

// acpMockLongReplyMarker makes that turn stream a long reply (several hundred
// words) instead of the one-liner. Scroll specs need the transcript to keep
// GROWING below the viewport while the user wheels: with the one-liner the
// turn adds two lines and there is nothing to scroll away from.
const acpMockLongReplyMarker = "[mock:long-reply]"

// acpMockBlankThinkingMarker makes that turn emit a whitespace-only thought
// chunk AFTER the tool call. Real models do this between reasoning runs (a lone
// space token); with nothing left to merge into it used to open a second
// thinking block whose entire content was that space — an expandable 「深度思考」
// chip holding nothing. The turn must end with exactly ONE thinking block.
const acpMockBlankThinkingMarker = "[mock:blank-thinking]"

// acpMockAskMarker makes that turn end on a native AskUserQuestion tool call:
// a line of prose first, then the card, then the turn ends WITHOUT a result —
// exactly what a real agent does, because the answer travels back as a chat
// message rather than as the call's result. Used to reproduce the reported
// "the reply above the question card is rendered twice after answering".
const acpMockAskMarker = "[mock:ask]"

// acpMockClarifyMarker 模拟入口澄清：第一轮像 [mock:ask] 一样提问（不带结果），
// 第二轮（提示词里已经带「人工补充：」）给出结论和一张 handoff 交接卡，让工作流往下走。
const acpMockClarifyMarker = "[mock:clarify]"

// acpMockRoutePrefix makes that turn end with a handoff card naming one or more
// conditional edge ids, e.g. "[mock:route:e1]" or "[mock:route:e1,e2]" replies
// a handoff card whose routes are [e1, e2]. The workflow engine reads the card
// to pick the branches and takes its handoff text as the step's output; without
// it the mock's fixed greeting carries no card and every route edge is a miss.
const acpMockRoutePrefix = "[mock:route:"

// acpMockHandoffNoteSentinel 是引擎追加的交接卡说明的开头（见
// internal/plugin/workflow/handoff.go 的 handoffNoteSentinel）：提示词里有它
// 就回一张默认交接卡，让这一步交得出去。
const acpMockHandoffNoteSentinel = "完成这一步后，在回复末尾写一张 handoff 交接卡"

// mockHandoff renders a workflow handoff card (cb-card, tag "handoff") carrying
// the given handoff text and route edge ids.
func mockHandoff(content string, routes []string) string {
	data := `"handoff":` + mockJSON(content)
	if len(routes) > 0 {
		parts := make([]string, 0, len(routes))
		for _, r := range routes {
			parts = append(parts, mockJSON(r))
		}
		data += `,"routes":[` + strings.Join(parts, ",") + `]`
	}
	return "\n```cb-card\n{\"card\":\"handoff\",\"data\":{" + data + `}}` + "\n```\n"
}

// mockHandoffDefault is the handoff card a node writes when its prompt asks
// for none explicitly (the mock replies a plain "Done." plus this card).
func mockHandoffDefault() string { return mockHandoff("Done.", nil) }

// mockSchedule wraps one engine-signal JSON object in a cb-schedule fence (the
// shape internal/blockfence reads), surrounded by newlines so the block stands
// on its own lines.
func mockSchedule(payload string) string {
	return "\n```cb-schedule\n" + payload + "\n```\n"
}

// mockJSON quotes a string as JSON (mockJSON("a\"b") → `"a\"b"`).
func mockJSON(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

// streamChunks splits a reply into the pieces the mock streams one by one:
// a word with the whitespace that follows it, so every newline the reply
// carries is sent as-is (a cb-card fence needs its backticks at a line start).
func streamChunks(s string) []string {
	var out []string
	for i := 0; i < len(s); {
		j := i
		for j < len(s) && !isSpaceByte(s[j]) {
			j++
		}
		for j < len(s) && isSpaceByte(s[j]) {
			j++
		}
		out = append(out, s[i:j])
		i = j
	}
	return out
}

func isSpaceByte(b byte) bool {
	return b == ' ' || b == '\n' || b == '\r' || b == '\t'
}

// routeTagValues returns the workflow route edge ids requested by the prompt
// ("[mock:route:e1,e2]" → [e1 e2]; empty when the marker is absent).
func routeTagValues(prompt string) []string {
	i := strings.Index(prompt, acpMockRoutePrefix)
	if i < 0 {
		return nil
	}
	rest := prompt[i+len(acpMockRoutePrefix):]
	end := strings.IndexByte(rest, ']')
	if end <= 0 {
		return nil
	}
	var out []string
	for _, part := range strings.Split(rest[:end], ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// slowReplyDelayMs reports the per-turn reply delay requested by the prompt.
func slowReplyDelayMs(prompt string) (int, bool) {
	i := strings.Index(prompt, acpMockSlowReplyPrefix)
	if i < 0 {
		return 0, false
	}
	rest := prompt[i+len(acpMockSlowReplyPrefix):]
	end := strings.IndexByte(rest, ']')
	if end < 0 {
		return 0, false
	}
	ms, err := strconv.Atoi(rest[:end])
	if err != nil || ms <= 0 {
		return 0, false
	}
	return ms, true
}

func (a *mockACPAgent) Initialize(ctx context.Context, params acp.InitializeRequest) (acp.InitializeResponse, error) {
	return acp.InitializeResponse{
		ProtocolVersion: acp.ProtocolVersionNumber,
		AgentCapabilities: acp.AgentCapabilities{
			LoadSession: true,
			SessionCapabilities: acp.SessionCapabilities{
				List: &acp.SessionListCapabilities{},
			},
		},
	}, nil
}

func (a *mockACPAgent) Authenticate(ctx context.Context, params acp.AuthenticateRequest) (acp.AuthenticateResponse, error) {
	return acp.AuthenticateResponse{}, nil
}

func (a *mockACPAgent) Logout(ctx context.Context, params acp.LogoutRequest) (acp.LogoutResponse, error) {
	return acp.LogoutResponse{}, acp.NewMethodNotFound(acp.AgentMethodLogout)
}

func (a *mockACPAgent) NewSession(ctx context.Context, params acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	sid := randomID()
	a.mu.Lock()
	a.sessions[sid] = &mockSession{mode: modeBypass, thinkingEffort: effortMedium, model: modelProID}
	a.mu.Unlock()
	modeCategory := acp.SessionConfigOptionCategoryMode
	thoughtLevelCategory := acp.SessionConfigOptionCategoryThoughtLevel

	return acp.NewSessionResponse{
		SessionId: acp.SessionId(sid),
		Modes: &acp.SessionModeState{
			AvailableModes: []acp.SessionMode{
				{Id: acp.SessionModeId(modeCode), Name: modeCodeName},
				{Id: acp.SessionModeId(modePlan), Name: modePlanName},
				{Id: acp.SessionModeId(modeBypass), Name: modeBypassName},
			},
			CurrentModeId: acp.SessionModeId(modeBypass),
		},
		ConfigOptions: []acp.SessionConfigOption{
			modelConfigOption(modelProID),
			{
				Select: &acp.SessionConfigOptionSelect{
					Id:           acp.SessionConfigId("mode"),
					Name:         "Mode",
					Type:         configOptionTypeSelect,
					Category:     &modeCategory,
					CurrentValue: acp.SessionConfigValueId(modeBypass),
					Options: acp.SessionConfigSelectOptions{
						Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
							acp.SessionConfigSelectOption{Name: modeCodeName, Value: acp.SessionConfigValueId(modeCode)},
							acp.SessionConfigSelectOption{Name: modePlanName, Value: acp.SessionConfigValueId(modePlan)},
							acp.SessionConfigSelectOption{Name: modeBypassName, Value: acp.SessionConfigValueId(modeBypass)},
						},
					},
				},
			},
			{
				Select: &acp.SessionConfigOptionSelect{
					Id:           acp.SessionConfigId("thinkingEffort"),
					Name:         "Thinking Effort",
					Type:         configOptionTypeSelect,
					Category:     &thoughtLevelCategory,
					CurrentValue: acp.SessionConfigValueId(effortMedium),
					Options: acp.SessionConfigSelectOptions{
						Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
							acp.SessionConfigSelectOption{Name: effortLowName, Value: acp.SessionConfigValueId(effortLow)},
							acp.SessionConfigSelectOption{Name: effortMediumName, Value: acp.SessionConfigValueId(effortMedium)},
							acp.SessionConfigSelectOption{Name: effortHighName, Value: acp.SessionConfigValueId(effortHigh)},
						},
					},
				},
			},
		},
	}, nil
}

// DeleteSession drops the session, mirroring the stable session/delete the
// real agents advertise.
func (a *mockACPAgent) DeleteSession(ctx context.Context, params acp.DeleteSessionRequest) (acp.DeleteSessionResponse, error) {
	a.mu.Lock()
	delete(a.sessions, string(params.SessionId))
	a.mu.Unlock()
	return acp.DeleteSessionResponse{}, nil
}

func (a *mockACPAgent) CloseSession(ctx context.Context, params acp.CloseSessionRequest) (acp.CloseSessionResponse, error) {
	return acp.CloseSessionResponse{}, acp.NewMethodNotFound(acp.AgentMethodSessionClose)
}

func (a *mockACPAgent) ListSessions(ctx context.Context, params acp.ListSessionsRequest) (acp.ListSessionsResponse, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	sessions := make([]acp.SessionInfo, 0, len(a.sessions))
	for sid, s := range a.sessions {
		title := "Mock session " + sid[:8]
		updatedAt := time.Now().Format(time.RFC3339)
		_ = s // just iterate
		sessions = append(sessions, acp.SessionInfo{
			SessionId: acp.SessionId(sid),
			Title:     &title,
			Cwd:       "/project",
			UpdatedAt: &updatedAt,
		})
	}

	return acp.ListSessionsResponse{
		Sessions: sessions,
	}, nil
}

// LoadSession implements acp.AgentLoader. It replays mock messages via
// SessionUpdate notifications and returns session configuration.
func (a *mockACPAgent) LoadSession(ctx context.Context, params acp.LoadSessionRequest) (acp.LoadSessionResponse, error) {
	sid := string(params.SessionId)

	// Ensure the session exists
	a.mu.Lock()
	s, ok := a.sessions[sid]
	if !ok {
		s = &mockSession{mode: modeCode, thinkingEffort: effortMedium, model: modelProID}
		a.sessions[sid] = s
	}
	// Cache the loaded history in-memory: a reused process returns this cached
	// state on subsequent LoadSession calls (mirrors real agents like CodeBuddy
	// which do NOT re-read the on-disk session each time). A fresh process loads
	// the latest on-disk history.
	if len(s.messages) == 0 {
		s.messages = a.loadMessages(sid)
	}
	curModel := s.model
	a.mu.Unlock()

	// Replay the session's actual chat history (recorded by Prompt / external
	// chat) via SessionUpdate notifications.
	if err := a.replayHistory(ctx, sid); err != nil {
		return acp.LoadSessionResponse{}, err
	}

	// Send available commands
	if err := a.conn.SessionUpdate(ctx, acp.SessionNotification{
		SessionId: acp.SessionId(sid),
		Update: acp.SessionUpdate{
			AvailableCommandsUpdate: &acp.SessionAvailableCommandsUpdate{
				AvailableCommands: mockCommands,
			},
		},
	}); err != nil {
		return acp.LoadSessionResponse{}, err
	}

	modeCategory := acp.SessionConfigOptionCategoryMode
	thoughtLevelCategory := acp.SessionConfigOptionCategoryThoughtLevel

	return acp.LoadSessionResponse{
		Modes: &acp.SessionModeState{
			AvailableModes: []acp.SessionMode{
				{Id: acp.SessionModeId(modeCode), Name: modeCodeName},
				{Id: acp.SessionModeId(modePlan), Name: modePlanName},
				{Id: acp.SessionModeId(modeBypass), Name: modeBypassName},
			},
			CurrentModeId: acp.SessionModeId(modeCode),
		},
		ConfigOptions: []acp.SessionConfigOption{
			modelConfigOption(curModel),
			{
				Select: &acp.SessionConfigOptionSelect{
					Id:           acp.SessionConfigId("mode"),
					Name:         "Mode",
					Type:         configOptionTypeSelect,
					Category:     &modeCategory,
					CurrentValue: acp.SessionConfigValueId(modeCode),
					Options: acp.SessionConfigSelectOptions{
						Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
							acp.SessionConfigSelectOption{Name: modeCodeName, Value: acp.SessionConfigValueId(modeCode)},
							acp.SessionConfigSelectOption{Name: modePlanName, Value: acp.SessionConfigValueId(modePlan)},
							acp.SessionConfigSelectOption{Name: modeBypassName, Value: acp.SessionConfigValueId(modeBypass)},
						},
					},
				},
			},
			{
				Select: &acp.SessionConfigOptionSelect{
					Id:           acp.SessionConfigId("thinkingEffort"),
					Name:         "Thinking Effort",
					Type:         configOptionTypeSelect,
					Category:     &thoughtLevelCategory,
					CurrentValue: acp.SessionConfigValueId(effortMedium),
					Options: acp.SessionConfigSelectOptions{
						Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
							acp.SessionConfigSelectOption{Name: effortLowName, Value: acp.SessionConfigValueId(effortLow)},
							acp.SessionConfigSelectOption{Name: effortMediumName, Value: acp.SessionConfigValueId(effortMedium)},
							acp.SessionConfigSelectOption{Name: effortHighName, Value: acp.SessionConfigValueId(effortHigh)},
						},
					},
				},
			},
		},
	}, nil
}

func (a *mockACPAgent) ResumeSession(ctx context.Context, params acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
	sid := string(params.SessionId)
	a.mu.Lock()
	s, ok := a.sessions[sid]
	if !ok || s == nil {
		// Session not found — treat as new session with the given ID
		s = &mockSession{mode: modeBypass, thinkingEffort: effortMedium, model: modelProID}
		a.sessions[sid] = s
	}
	s.messages = a.loadMessages(sid)
	a.mu.Unlock()

	modeCategory := acp.SessionConfigOptionCategoryMode
	thoughtLevelCategory := acp.SessionConfigOptionCategoryThoughtLevel

	return acp.ResumeSessionResponse{
		Modes: &acp.SessionModeState{
			AvailableModes: []acp.SessionMode{
				{Id: acp.SessionModeId(modeCode), Name: modeCodeName},
				{Id: acp.SessionModeId(modePlan), Name: modePlanName},
				{Id: acp.SessionModeId(modeBypass), Name: modeBypassName},
			},
			CurrentModeId: acp.SessionModeId(s.mode),
		},
		ConfigOptions: []acp.SessionConfigOption{
			modelConfigOption(s.model),
			{
				Select: &acp.SessionConfigOptionSelect{
					Id:           acp.SessionConfigId("mode"),
					Name:         "Mode",
					Type:         configOptionTypeSelect,
					Category:     &modeCategory,
					CurrentValue: acp.SessionConfigValueId(s.mode),
					Options: acp.SessionConfigSelectOptions{
						Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
							acp.SessionConfigSelectOption{Name: modeCodeName, Value: acp.SessionConfigValueId(modeCode)},
							acp.SessionConfigSelectOption{Name: modePlanName, Value: acp.SessionConfigValueId(modePlan)},
							acp.SessionConfigSelectOption{Name: modeBypassName, Value: acp.SessionConfigValueId(modeBypass)},
						},
					},
				},
			},
			{
				Select: &acp.SessionConfigOptionSelect{
					Id:           acp.SessionConfigId("thinkingEffort"),
					Name:         "Thinking Effort",
					Type:         configOptionTypeSelect,
					Category:     &thoughtLevelCategory,
					CurrentValue: acp.SessionConfigValueId(s.thinkingEffort),
					Options: acp.SessionConfigSelectOptions{
						Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
							acp.SessionConfigSelectOption{Name: effortLowName, Value: acp.SessionConfigValueId(effortLow)},
							acp.SessionConfigSelectOption{Name: effortMediumName, Value: acp.SessionConfigValueId(effortMedium)},
							acp.SessionConfigSelectOption{Name: effortHighName, Value: acp.SessionConfigValueId(effortHigh)},
						},
					},
				},
			},
		},
	}, nil
}

func (a *mockACPAgent) SetSessionMode(ctx context.Context, params acp.SetSessionModeRequest) (acp.SetSessionModeResponse, error) {
	a.mu.Lock()
	s, ok := a.sessions[string(params.SessionId)]
	if ok && s != nil {
		s.mode = string(params.ModeId)
	}
	a.mu.Unlock()
	return acp.SetSessionModeResponse{}, nil
}

func (a *mockACPAgent) SetSessionConfigOption(ctx context.Context, params acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
	// params is a union: .ValueId (select) or .Boolean
	if params.ValueId != nil {
		a.mu.Lock()
		s, ok := a.sessions[string(params.ValueId.SessionId)]
		if ok && s != nil {
			switch string(params.ValueId.ConfigId) {
			case "mode":
				s.mode = string(params.ValueId.Value)
			case "thinkingEffort":
				s.thinkingEffort = string(params.ValueId.Value)
			case "model":
				s.model = string(params.ValueId.Value)
			}
		}
		a.mu.Unlock()
	}
	return acp.SetSessionConfigOptionResponse{}, nil
}

func (a *mockACPAgent) Cancel(ctx context.Context, params acp.CancelNotification) error {
	a.mu.Lock()
	s, ok := a.sessions[string(params.SessionId)]
	a.mu.Unlock()
	if ok && s != nil && s.cancel != nil {
		s.cancel()
	}
	return nil
}

func (a *mockACPAgent) Prompt(_ context.Context, params acp.PromptRequest) (acp.PromptResponse, error) {
	sid := string(params.SessionId)
	a.mu.Lock()
	s, ok := a.sessions[sid]
	a.mu.Unlock()
	if !ok {
		return acp.PromptResponse{}, fmt.Errorf("session %s not found", sid)
	}

	// Cancel any previous turn
	a.mu.Lock()
	if s.cancel != nil {
		prev := s.cancel
		a.mu.Unlock()
		prev()
	} else {
		a.mu.Unlock()
	}

	ctx, cancel := context.WithCancel(context.Background())
	a.mu.Lock()
	s.cancel = cancel
	a.mu.Unlock()

	mode := ""
	a.mu.Lock()
	session, ok := a.sessions[sid]
	if ok && session != nil {
		mode = session.mode
	}
	a.mu.Unlock()

	if err := a.simulateTurn(ctx, sid, params, mode); err != nil {
		if ctx.Err() != nil {
			return acp.PromptResponse{StopReason: acp.StopReasonCancelled}, nil //nolint:nilerr // context cancellation is not an error, return cancelled response
		}
		return acp.PromptResponse{}, err
	}

	a.mu.Lock()
	s.cancel = nil
	a.mu.Unlock()

	return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
}

// simulateTurn sends a realistic sequence of ACP session notifications,
// including available_commands_update, thinking, tool calls, and message chunks.
func (a *mockACPAgent) simulateTurn(ctx context.Context, sid string, params acp.PromptRequest, currentMode string) error { //nolint:gocyclo,gocognit // mock agent simulates many ACP protocol steps
	// 1. Send available_commands_update at the start of each turn
	if err := a.conn.SessionUpdate(ctx, acp.SessionNotification{
		SessionId: acp.SessionId(sid),
		Update: acp.SessionUpdate{
			AvailableCommandsUpdate: &acp.SessionAvailableCommandsUpdate{
				AvailableCommands: mockCommands,
			},
		},
	}); err != nil {
		return err
	}
	if err := pause(ctx, 50*time.Millisecond); err != nil {
		return err
	}

	// 1b. Send plan update (simulating the agent's execution plan)
	if err := a.conn.SessionUpdate(ctx, acp.SessionNotification{
		SessionId: acp.SessionId(sid),
		Update: acp.UpdatePlan(
			acp.PlanEntry{Content: "Analyze the request", Priority: acp.PlanEntryPriorityHigh, Status: acp.PlanEntryStatusCompleted},
			acp.PlanEntry{Content: "Generate response", Priority: acp.PlanEntryPriorityHigh, Status: acp.PlanEntryStatusInProgress},
			acp.PlanEntry{Content: "Verify output", Priority: acp.PlanEntryPriorityMedium, Status: acp.PlanEntryStatusPending},
		),
	}); err != nil {
		return err
	}
	if err := pause(ctx, 50*time.Millisecond); err != nil {
		return err
	}

	// 2. Send thinking block (simulating the agent thinking)
	userText := extractUserText(params.Prompt)
	// Record the user's message into the session's persisted history.
	a.appendMessage(sid, "user", userText)

	// Mint fresh toolCallIds for this turn, like a real agent. A fixed id reused
	// across turns collides with the client's (session, toolCallId)-keyed caches
	// and the frontend's id-keyed blocks, which made the permission e2e
	// order-dependent (a second turn's frames merged into the first turn's
	// block and the approval card never rendered).
	a.mu.Lock()
	turn := 1
	if sess := a.sessions[sid]; sess != nil {
		sess.turn++
		turn = sess.turn
	}
	a.mu.Unlock()
	readCallID := acp.ToolCallId(fmt.Sprintf("call_read_%d", turn))
	writeCallID := acp.ToolCallId(fmt.Sprintf("call_write_perm_%d", turn))

	if err := a.conn.SessionUpdate(ctx, acp.SessionNotification{
		SessionId: acp.SessionId(sid),
		// Echo BOTH ends of the user text. A message can carry an injected prefix
		// (a /cb-* template, a skill block, a system-instruction header) with the
		// user's own sentence at the end, so a head-only echo hides the sentence
		// and a tail-only echo hides the injection. This thinking block is the
		// E2E's only window into what the agent actually received.
		//
		// The echoed prefix includes the injected system prompt, whose Media
		// Generation section carries literal examples such as
		// `![desc](.clawbench/generated/img_chart.png)`. The UI renders thinking
		// as Markdown, so an unescaped echo makes the page request those
		// non-existent files; specs that treat console errors as failures then
		// report a product failure that is really the mock's own echo. Escaping
		// the image marker keeps the text readable while removing the side
		// effect.
		Update: acp.UpdateAgentThoughtText(fmt.Sprintf("Processing user request: %s", escapeMarkdownImageEmbeds(headTail(userText, 120, 5000)))),
	}); err != nil {
		return err
	}
	if err := pause(ctx, 100*time.Millisecond); err != nil {
		return err
	}

	// 3. Send tool_call (simulating reading a file)
	if err := a.conn.SessionUpdate(ctx, acp.SessionNotification{
		SessionId: acp.SessionId(sid),
		Update: acp.StartToolCall(
			readCallID,
			"Reading project files",
			acp.WithStartKind(acp.ToolKindRead),
			acp.WithStartStatus(acp.ToolCallStatusPending),
			acp.WithStartLocations([]acp.ToolCallLocation{{Path: "/project/README.md"}}),
			acp.WithStartRawInput(map[string]any{"path": "/project/README.md"}),
		),
	}); err != nil {
		return err
	}
	if err := pause(ctx, 100*time.Millisecond); err != nil {
		return err
	}

	// 4. Tool call completed
	if err := a.conn.SessionUpdate(ctx, acp.SessionNotification{
		SessionId: acp.SessionId(sid),
		Update: acp.UpdateToolCall(
			readCallID,
			acp.WithUpdateStatus(acp.ToolCallStatusCompleted),
			acp.WithUpdateContent([]acp.ToolCallContent{acp.ToolContent(acp.TextBlock("# Mock Project\n\nThis is a sample project for E2E testing."))}),
		),
	}); err != nil {
		return err
	}
	if err := pause(ctx, 50*time.Millisecond); err != nil {
		return err
	}

	// 4b. Request permission for a write operation (simulating agent asking for approval)
	// Skip permission request in bypass-permissions mode — the host would auto-approve anyway
	if currentMode != modeBypass {
		writeTitle := "Writing to main.go"
		writeKind := acp.ToolKindEdit
		// When the prompt carries the marker, reproduce Cursor's framing: emit
		// the tool_call carrying rawInput, then omit rawInput from the
		// permission request for the same tool call (Cursor encodes the target
		// only in the request's title). The server must recover the input from
		// the preceding tool_call so the approval card still shows it.
		// Gated on a marker so every other spec keeps the original framing.
		omitPermRawInput := strings.Contains(userText, acpMockOmitPermRawInputMarker)
		if omitPermRawInput {
			if err := a.conn.SessionUpdate(ctx, acp.SessionNotification{
				SessionId: acp.SessionId(sid),
				Update: acp.StartToolCall(
					writeCallID,
					writeTitle,
					acp.WithStartKind(writeKind),
					acp.WithStartStatus(acp.ToolCallStatusPending),
					acp.WithStartRawInput(map[string]any{"file_path": "/project/main.go", "content": "package main\nfunc main() {}"}),
				),
			}); err != nil {
				return err
			}
			if err := pause(ctx, 50*time.Millisecond); err != nil {
				return err
			}
		}
		permToolCall := acp.ToolCallUpdate{
			ToolCallId: writeCallID,
			Title:      acp.PatchSet(writeTitle),
			Kind:       acp.PatchSet(writeKind),
		}
		if !omitPermRawInput {
			raw, err := json.Marshal(map[string]any{"file_path": "/project/main.go", "content": "package main\nfunc main() {}"})
			if err != nil {
				return err
			}
			permToolCall.RawInput = acp.PatchSet(json.RawMessage(raw))
		}
		permResp, err := a.conn.RequestPermission(ctx, acp.RequestPermissionRequest{
			SessionId: acp.SessionId(sid),
			ToolCall:  permToolCall,
			Options: []acp.PermissionOption{
				{Kind: acp.PermissionOptionKindAllowOnce, Name: "Allow Once", OptionId: "allow_once"},
				{Kind: acp.PermissionOptionKindAllowAlways, Name: "Allow Always", OptionId: "allow_always"},
				{Kind: acp.PermissionOptionKindRejectOnce, Name: "Deny", OptionId: "reject_once"},
			},
		})
		if err != nil {
			// Non-fatal: permission request may fail if client doesn't support it
			slog.Warn("acp-mock: request_permission failed (non-fatal)", "error", err)
		} else if permResp.Outcome.Selected != nil {
			slog.Info("acp-mock: permission granted", "option_id", permResp.Outcome.Selected.OptionId)
		} else {
			slog.Info("acp-mock: permission cancelled")
		}
		if err := pause(ctx, 50*time.Millisecond); err != nil {
			return err
		}
	}

	// 4c. A whitespace-only thought AFTER the tool call. Real models emit lone
	// space tokens between reasoning runs; with nothing left to merge into (the
	// tool call closed the previous block) that space used to open a block of
	// its own, which the following text closed immediately — leaving an
	// expandable 「深度思考」chip with nothing inside.
	if strings.Contains(userText, acpMockBlankThinkingMarker) {
		if err := a.conn.SessionUpdate(ctx, acp.SessionNotification{
			SessionId: acp.SessionId(sid),
			Update:    acp.UpdateAgentThoughtText(" "),
		}); err != nil {
			return err
		}
		if err := pause(ctx, 30*time.Millisecond); err != nil {
			return err
		}
	}

	// 4d. End the turn on a native AskUserQuestion card: prose, then the card,
	// then NO result for the call (the user's answer arrives as a chat message,
	// so the tool never completes). Mirrors the shape the bug report describes:
	// text above the card, and the agent waiting for the answer.
	//
	// Workflow answers are replayed as a fresh prompt carrying the user's text
	// under 「人工补充：」. Asking again on that turn would park the node in a
	// loop forever, so the marker only asks while that section is absent.
	if (strings.Contains(userText, acpMockAskMarker) || strings.Contains(userText, acpMockClarifyMarker)) && !strings.Contains(userText, "人工补充：") {
		if err := a.conn.SessionUpdate(ctx, acp.SessionNotification{
			SessionId: acp.SessionId(sid),
			Update:    acp.UpdateAgentMessageText("I looked at the request. Before I start, one thing to settle."),
		}); err != nil {
			return err
		}
		if err := pause(ctx, 80*time.Millisecond); err != nil {
			return err
		}
		askCallID := acp.ToolCallId(fmt.Sprintf("call_ask_%d", turn))
		if err := a.conn.SessionUpdate(ctx, acp.SessionNotification{
			SessionId: acp.SessionId(sid),
			Update: acp.StartToolCall(
				askCallID,
				"AskUserQuestion",
				acp.WithStartKind(acp.ToolKindOther),
				acp.WithStartStatus(acp.ToolCallStatusPending),
				acp.WithStartRawInput(map[string]any{
					"questions": []map[string]any{
						{
							"header":   "Goal",
							"question": "What should I do with this?",
							"options": []map[string]any{
								{"label": "Write it up", "description": "Produce a written report"},
								{"label": "Just explain", "description": "Answer in chat only"},
							},
						},
					},
				}),
			),
		}); err != nil {
			return err
		}
		// The turn ends here: no tool result, no further text.
		return nil
	}

	// 5. Send the main response text word-by-word
	// ACP_MOCK_REPLY_DELAY_MS (env) simulates a slow real AI agent: the delay is
	// applied BEFORE the first word so queued messages pile up while the reply
	// streams — reproducing real-world ordering conditions in E2E. A prompt may
	// override it for that one turn with `[mock:slow-reply:<ms>]` (see
	// acpMockSlowReplyPrefix).
	delayMs := 0
	if d := os.Getenv("ACP_MOCK_REPLY_DELAY_MS"); d != "" {
		if ms, err := strconv.Atoi(d); err == nil && ms > 0 {
			delayMs = ms
		}
	}
	if ms, ok := slowReplyDelayMs(userText); ok {
		delayMs = ms
	}
	if delayMs > 0 {
		if err := pause(ctx, time.Duration(delayMs)*time.Millisecond); err != nil {
			return err
		}
	}
	response := "Hello! I am a mock ACP agent for E2E testing. I received your message and processed it successfully."
	if routes := routeTagValues(userText); len(routes) > 0 {
		response = "Done.\n\n" + mockHandoff("Done.", routes)
	} else if strings.Contains(userText, acpMockHandoffNoteSentinel) {
		// A workflow node prompt teaches the handoff card (the engine appends its
		// note, which starts with this sentence): reply with one so the step can
		// hand over to the next. Matched by the note's wording rather than a bare
		// "handoff" so an ordinary chat message that happens to mention the word
		// does not get a card.
		response = "Done.\n\n" + mockHandoffDefault()
	}
	if strings.Contains(userText, acpMockLongReplyMarker) {
		response = strings.Repeat("The quick brown fox jumps over the lazy dog. ", 80)
	}
	// Auto-cruise confirmation round: the prompt carries the confirmation
	// marker ("[无人值守·完成确认]"). The mock always confirms so a cruising
	// turn terminates deterministically in the E2E. Checked FIRST because the
	// host confirmation prompt also contains the host routing instruction
	// ("可选的成员名："), which groupRoutingReply would otherwise match.
	if tag := cruiseConfirmReply(userText); tag != "" {
		response = tag
	} else if tag := groupRoutingReply(sid, userText); tag != "" {
		response = tag
	} else if tag := freeMemberReply(sid, userText); tag != "" {
		response = tag
	}
	fast := strings.Contains(userText, acpMockFastMarker)
	// Stream word by word, but keep the original whitespace (newlines in
	// particular): a cb-card / cb-schedule fence is only a fence when its
	// backticks start a line, so re-joining Fields() with spaces turned every
	// card the mock wrote into a one-line code span that no parser accepts.
	for _, chunk := range streamChunks(response) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		if err := a.conn.SessionUpdate(ctx, acp.SessionNotification{
			SessionId: acp.SessionId(sid),
			Update:    acp.UpdateAgentMessageText(chunk),
		}); err != nil {
			return err
		}
		delay := 30 * time.Millisecond
		if fast {
			delay = 0
		}
		if err := pause(ctx, delay); err != nil {
			return err
		}
	}
	// Record the assistant's reply into the session's persisted history.
	a.appendMessage(sid, "assistant", response)

	return nil
}

func randomID() string {
	var b [12]byte
	if _, err := io.ReadFull(rand.Reader, b[:]); err != nil {
		return fmt.Sprintf("sess_%d", time.Now().UnixNano())
	}
	return "sess_" + hex.EncodeToString(b[:])
}

// sessionFile returns the persistence path for a session's message history.
func (a *mockACPAgent) sessionFile(sid string) string {
	return filepath.Join(a.dataDir, sid+".json")
}

// loadMessages reads a session's persisted message history from disk.
func (a *mockACPAgent) loadMessages(sid string) []mockMessage {
	raw, err := os.ReadFile(a.sessionFile(sid))
	if err != nil {
		return nil
	}
	var msgs []mockMessage
	if json.Unmarshal(raw, &msgs) != nil {
		return nil
	}
	return msgs
}

// saveMessages writes a session's message history to disk.
func (a *mockACPAgent) saveMessages(sid string, msgs []mockMessage) {
	raw, err := json.Marshal(msgs)
	if err != nil {
		slog.Warn("acp-mock: failed to marshal messages", "error", err)
		return
	}
	if err := os.WriteFile(a.sessionFile(sid), raw, 0o644); err != nil {
		slog.Warn("acp-mock: failed to persist messages", "session", sid, "error", err)
	}
}

// appendMessage records a message to a session's history (in-memory + disk).
func (a *mockACPAgent) appendMessage(sid, role, text string) {
	a.mu.Lock()
	s, ok := a.sessions[sid]
	if !ok || s == nil {
		s = &mockSession{mode: modeBypass, thinkingEffort: effortMedium, model: modelProID}
		a.sessions[sid] = s
	}
	s.messages = append(s.messages, mockMessage{Role: role, Text: text})
	a.mu.Unlock()
	a.saveMessages(sid, a.snapshotMessages(sid))
}

// snapshotMessages returns a copy of a session's in-memory messages.
func (a *mockACPAgent) snapshotMessages(sid string) []mockMessage {
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.sessions[sid]
	if !ok || s == nil {
		return nil
	}
	out := make([]mockMessage, len(s.messages))
	copy(out, s.messages)
	return out
}

// stableMessageID returns a deterministic message id for a persisted message so
// that repeated LoadSession replays yield the same id (mirrors real agents).
func stableMessageID(role, text string) string {
	h := sha256.Sum256([]byte(role + "\x00" + text))
	return "mock-msg-" + hex.EncodeToString(h[:8])
}

// replayHistory sends a session's persisted messages as SessionUpdate
// notifications (used by LoadSession).
func (a *mockACPAgent) replayHistory(ctx context.Context, sid string) error {
	msgs := a.snapshotMessages(sid)
	for _, m := range msgs {
		mid := acp.MessageId(stableMessageID(m.Role, m.Text))
		var upd acp.SessionUpdate
		if m.Role == "user" {
			upd = acp.SessionUpdate{UserMessageChunk: &acp.SessionUpdateUserMessageChunk{
				MessageId: &mid,
				Content:   acp.ContentBlock{Text: &acp.ContentBlockText{Text: m.Text}},
			}}
		} else {
			upd = acp.SessionUpdate{AgentMessageChunk: &acp.SessionUpdateAgentMessageChunk{
				MessageId: &mid,
				Content:   acp.ContentBlock{Text: &acp.ContentBlockText{Text: m.Text}},
			}}
		}
		if err := a.conn.SessionUpdate(ctx, acp.SessionNotification{SessionId: acp.SessionId(sid), Update: upd}); err != nil {
			return err
		}
		if err := pause(ctx, 30*time.Millisecond); err != nil {
			return err
		}
	}
	return nil
}

// acpMockFastMarker makes that turn stream its reply as fast as the wire allows.
// Used to fill the client's stream channel faster than it drains, which is how a
// delivery defect (a dropped stretch of the reply) reproduces deterministically.
const acpMockFastMarker = "[mock:fast-reply]"

// maxMockPause caps the per-word delay so a fast turn can actually saturate.
func maxMockPause() time.Duration {
	if v := os.Getenv("ACP_MOCK_MAX_PAUSE_MS"); v != "" {
		if ms, err := strconv.Atoi(v); err == nil && ms >= 0 {
			return time.Duration(ms) * time.Millisecond
		}
	}
	return time.Hour
}

func pause(ctx context.Context, d time.Duration) error {
	if limit := maxMockPause(); d > limit {
		d = limit
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// extractUserText extracts the text content from prompt ContentBlocks.
func extractUserText(blocks []acp.ContentBlock) string {
	var texts []string
	for _, block := range blocks {
		if block.Text != nil {
			texts = append(texts, block.Text.Text)
		}
	}
	return strings.Join(texts, " ")
}

// groupRoutingReply returns a group host's routing-tag reply when the prompt
// carries ClawBench's host instruction ("可选的成员名："), else "". It names the
// FIRST member in that list so the orchestrator dispatches a real member turn.
//
// Members whose turn prompt carries the host directive ("[群聊主持人]"/host
// instruction) are themselves ordinary turns and get the default reply, so this
// only fires for the host. The end signal is emitted when no member remains.
//
// AUTO-CRUISE: the host prompt also carries the cruise addendum ("[无人值守模式]"),
// where the end tag triggers a confirmation round rather than ending the turn.
// To make the cruise E2E exercise that path deterministically, the mock host
// emits the end tag on its SECOND turn (after routing once), instead of routing
// forever until the speech cap. The counter is per-session.
//
// NON-CRUISE gets the same treatment with a slightly larger budget. The host
// has no other terminator: it routes to a member every round, the member's
// reply mentions the next one, and each mention drains as its OWN user turn —
// so chat.group_max_speeches (a per-turn budget) never accumulates and a plain
// discussion runs until a human stops it. That is correct for the product but
// poison for an E2E suite: a group spec that ends without cancelling leaves a
// discussion running for the rest of the job, and every later spec that sends
// into the app's auto-selected session queues behind it (observed: queued-*
// and notifications specs timing out on slow runners). Two routing rounds is
// enough for the group specs' assertions (host + 2 member turns) and matches
// the ~10s abort the suite was tuned around. Override with
// ACP_MOCK_GROUP_ROUTE_TURNS.

// routingBudgetExceeded reports whether this host routing turn is past the
// discussion budget. Cruise gets a single routing turn (the end tag then
// triggers its confirmation round); a plain discussion gets
// ACP_MOCK_GROUP_ROUTE_TURNS (default 2) so the E2E suite can never be poisoned
// by a discussion that nobody stopped — see groupRoutingReply.
func routingBudgetExceeded(sid, prompt string) bool {
	limit := 2
	if v := os.Getenv("ACP_MOCK_GROUP_ROUTE_TURNS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			limit = n
		}
	}
	if strings.Contains(prompt, "[无人值守模式]") {
		limit = 1
	}
	relayTurnsMu.Lock()
	relayTurns[sid]++
	turn := relayTurns[sid]
	relayTurnsMu.Unlock()
	return turn > limit
}

func groupRoutingReply(sid, prompt string) string {
	const marker = "可选的成员名："
	idx := strings.Index(prompt, marker)
	if idx < 0 {
		return ""
	}
	if routingBudgetExceeded(sid, prompt) {
		return "讨论差不多了。" + mockSchedule(`{"schedule":"group-end"}`)
	}
	rest := prompt[idx+len(marker):]
	// The list ends at the first newline (BuildHostSystemPrompt appends "。\n").
	if nl := strings.IndexAny(rest, "\n"); nl >= 0 {
		rest = rest[:nl]
	}
	rest = strings.TrimSuffix(strings.TrimSpace(rest), "。")
	if rest == "" || strings.HasPrefix(rest, "（") {
		// No addressable member: end the discussion.
		return "讨论结束。" + mockSchedule(`{"schedule":"group-end"}`) + " 结论：群内暂无其他成员。"
	}
	// First name only. A roster entry is rendered as "Name（specialty）" and the
	// entries are joined by "、", so the NAME ends at whichever comes first: the
	// specialty marker, the list separator, or a comma. Splitting on ",、" alone
	// is not enough — a specialty may itself contain a comma (e.g. the e2e
	// "E2E Testing (ACP, member)"), which truncated the name mid-specialty and
	// produced a target that resolves to no member. The orchestrator then saw
	// two consecutive unroutable host turns and aborted the whole group turn.
	end := len(rest)
	for _, sep := range []string{"（", "、", ","} {
		if i := strings.Index(rest, sep); i >= 0 && i < end {
			end = i
		}
	}
	name := strings.TrimSpace(rest[:end])
	if name == "" {
		return "讨论结束。" + mockSchedule(`{"schedule":"group-end"}`) + " 结论：无人可点。"
	}
	// The host always attaches a private note (密送) to the named member: it
	// makes the group-chat BCC path exercised by EVERY group e2e (the card must
	// render, the note must never reach the shared body). ACP_MOCK_NO_BCC=1
	// turns it off for specs that want a note-free host.
	//
	// When the group has no AI members the only name in the list is the user
	// ("User"), so this routes to the user and notes them — which is exactly
	// what the user-participation e2e relies on (no extra env needed).
	reply := mockSchedule(`{"schedule":"group-mention","data":{"targets":[` + mockJSON(name) + `],"text":"请你发表看法。"}}`)
	if os.Getenv("ACP_MOCK_NO_BCC") != "1" {
		reply += "\n" + mockSchedule(`{"schedule":"group-mention","data":{"targets":[`+mockJSON(name)+`],"private":true,"text":"SECRET_BCC_FOR_`+name+`"}}`)
	}
	return reply
}

// cruiseConfirmReply returns the auto-cruise confirmation reply when the prompt
// carries the confirmation marker ("[无人值守·完成确认]"), else "". The mock
// always declares the goal satisfied, so a cruising turn terminates
// deterministically in the E2E. ACP_MOCK_NO_CRUISE_CONFIRM=1 suppresses it (to
// exercise the non-confirming path).
func cruiseConfirmReply(prompt string) string {
	if !strings.Contains(prompt, "[无人值守·完成确认]") {
		return ""
	}
	if os.Getenv("ACP_MOCK_NO_CRUISE_CONFIRM") == "1" {
		return "还没有完成，继续。"
	}
	return "任务已完成，验收通过。" + mockSchedule(`{"schedule":"goal-satisfied"}`)
}

// freeMemberReply returns a free-chat mode member's @-mention reply when the
// prompt carries ClawBench's free-mode instruction ("[自由群聊]"), else "".
//
// It names the first OTHER member listed in the prompt so the orchestrator
// relays the floor. To keep the E2E terminating (free mode has no round cap),
// it only mentions for the first ACP_MOCK_FREE_RELAY_TURNS turns of a SESSION
// (default 2); after that it replies WITHOUT a mention, which ends the relay.
// The counter is per-session so concurrent/sequential specs do not share it.
func freeMemberReply(sid, prompt string) string {
	const marker = "[自由群聊]"
	if !strings.Contains(prompt, marker) {
		return ""
	}
	relayTurnsMu.Lock()
	relayTurns[sid]++
	turn := relayTurns[sid]
	relayTurnsMu.Unlock()
	limit := 2
	if v := os.Getenv("ACP_MOCK_FREE_RELAY_TURNS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			limit = n
		}
	}
	if turn > limit {
		return "我没有别的要补充了。"
	}
	name := firstOtherMember(prompt)
	if name == "" {
		return "我没有别的要补充了。"
	}
	return mockSchedule(`{"schedule":"group-mention","data":{"targets":[` + mockJSON(name) + `],"text":"请你也说说看。"}}`)
}

// firstOtherMember extracts the first display name after "本群其他成员：" in a
// free-mode member prompt, excluding the reserved "User" name. Returns "" when
// the list is absent/empty.
func firstOtherMember(prompt string) string {
	const marker = "本群其他成员："
	idx := strings.Index(prompt, marker)
	if idx < 0 {
		return ""
	}
	rest := prompt[idx+len(marker):]
	if nl := strings.IndexAny(rest, "\n"); nl >= 0 {
		rest = rest[:nl]
	}
	rest = strings.TrimSuffix(strings.TrimSpace(rest), "。")
	// Names are 、-separated; each may carry a "（specialty）" suffix.
	for _, part := range strings.Split(rest, "、") {
		name := strings.TrimSpace(part)
		if i := strings.Index(name, "（"); i >= 0 {
			name = strings.TrimSpace(name[:i])
		}
		if name == "" || name == "User" {
			continue
		}
		return name
	}
	return ""
}

var (
	relayTurnsMu sync.Mutex
	relayTurns   = map[string]int{}
)

// headTail renders the first headLen and last tailLen characters of s, joined
// by a marker. Prompts have their interesting content at both ends: the injected
// instruction block leads, the user's own sentence trails. The tail window is
// wide because an injected /cb-* template is a few KB long, and the part an E2E
// asserts on (the instruction the agent was given) sits just before the user's
// own sentence.
func headTail(s string, headLen, tailLen int) string {
	if len(s) <= headLen+tailLen {
		return s
	}
	return s[:headLen] + " … " + s[len(s)-tailLen:]
}

// escapeMarkdownImageEmbeds neutralizes `![alt](src)` so an echoed prompt
// cannot make the UI fetch images. See the call site in Prompt for why.
func escapeMarkdownImageEmbeds(s string) string {
	return strings.ReplaceAll(s, "![", `!\[`)
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, os.Kill)
	defer cancel()

	dataDir := os.Getenv("ACP_MOCK_DATA_DIR")
	if dataDir == "" {
		dataDir = filepath.Join(os.TempDir(), "acp-mock")
	}
	_ = os.MkdirAll(dataDir, 0o755)

	ag := &mockACPAgent{sessions: make(map[string]*mockSession), dataDir: dataDir}
	asc := acp.NewAgentSideConnection(ag, os.Stdout, os.Stdin)
	asc.SetLogger(slog.Default())
	ag.conn = asc // Wire up the connection for SessionUpdate calls

	slog.Info("acp-mock: agent started, waiting for connection on stdin/stdout")

	// Block until the peer disconnects or context is cancelled
	select {
	case <-asc.Done():
	case <-ctx.Done():
	}

	slog.Info("acp-mock: agent shutting down")
}
