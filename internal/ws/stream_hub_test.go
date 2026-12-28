package ws

import (
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"testing"

	"clawbench/internal/ai"
	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestStreamHub() (*Manager, *StreamHub) {
	mgr := NewManagerForTest()
	hub := mgr.StreamHub()
	return mgr, hub
}

func TestStreamHub_Subscribe(t *testing.T) {
	_, hub := newTestStreamHub()

	hub.Subscribe("client1", "session1")
	assert.True(t, hub.HasSubscribers("session1"))

	hub.Subscribe("client2", "session1")
	assert.True(t, hub.HasSubscribers("session1"))

	// Multiple subscribers for same session
	hub.mu.RLock()
	count := len(hub.subscribers["session1"])
	hub.mu.RUnlock()
	assert.Equal(t, 2, count)
}

func TestStreamHub_Unsubscribe(t *testing.T) {
	_, hub := newTestStreamHub()

	hub.Subscribe("client1", "session1")
	hub.Subscribe("client2", "session1")
	hub.Unsubscribe("client1", "session1")

	assert.True(t, hub.HasSubscribers("session1"))

	hub.Unsubscribe("client2", "session1")
	assert.False(t, hub.HasSubscribers("session1"))
}

func TestStreamHub_UnsubscribeAll(t *testing.T) {
	_, hub := newTestStreamHub()

	hub.Subscribe("client1", "session1")
	hub.Subscribe("client1", "session2")
	hub.Subscribe("client2", "session1")

	hub.UnsubscribeAll("client1")

	assert.True(t, hub.HasSubscribers("session1"))  // client2 still subscribed
	assert.False(t, hub.HasSubscribers("session2")) // client1 was only subscriber

	hub.UnsubscribeAll("client2")
	assert.False(t, hub.HasSubscribers("session1"))
}

func TestStreamHub_HasSubscribers(t *testing.T) {
	_, hub := newTestStreamHub()

	assert.False(t, hub.HasSubscribers("nonexistent"))

	hub.Subscribe("client1", "session1")
	assert.True(t, hub.HasSubscribers("session1"))
	assert.False(t, hub.HasSubscribers("session2"))
}

func TestStreamHub_EmitNoSubscribers(t *testing.T) {
	mgr, hub := newTestStreamHub()
	_ = mgr // hub.Emit uses mgr.SendToClient but with no subscribers, it returns early

	// Should not panic with no subscribers
	hub.Emit("session1", ai.StreamEvent{Type: "content", Content: "hello"})
}

// --- Emit write-ahead for user_message ---

func TestStreamHub_Emit_UserMessage_WriteAhead(t *testing.T) {
	mgr, hub := newTestStreamHub()
	var storeMu sync.Mutex
	var stored []ServerMessage
	hub.SetEventStoreFunc(func(msg ServerMessage) {
		storeMu.Lock()
		stored = append(stored, msg)
		storeMu.Unlock()
	})

	// Need a subscriber so the fan-out path is exercised too
	var writeMu sync.Mutex
	mgr.Subscribe(nil, &writeMu, "client1", "")
	hub.Subscribe("client1", "session1")

	hub.Emit("session1", ai.StreamEvent{
		Type: "user_message",
		UserMessage: &ai.UserMessageData{
			MessageID: 42,
			Content:   "hello",
			QueueID:   "q-1",
		},
	})

	storeMu.Lock()
	require.Len(t, stored, 1, "storeEventFn should be called once for user_message")
	msg := stored[0]
	storeMu.Unlock()

	assert.NotEmpty(t, msg.ID, "stored message must carry a generated event ID")
	assert.Equal(t, MessageTypeEvent, msg.Type)
	assert.Equal(t, "chat_stream", msg.Event)
	data, ok := msg.Data.(ChatStreamData)
	require.True(t, ok, "expected ChatStreamData")
	assert.Equal(t, "session1", data.SessionID)
	assert.Equal(t, "user_message", data.EventType)
}

func TestStreamHub_Emit_NonUserMessage_NoWriteAhead(t *testing.T) {
	mgr, hub := newTestStreamHub()
	var storeMu sync.Mutex
	var stored []ServerMessage
	hub.SetEventStoreFunc(func(msg ServerMessage) {
		storeMu.Lock()
		stored = append(stored, msg)
		storeMu.Unlock()
	})

	var writeMu sync.Mutex
	mgr.Subscribe(nil, &writeMu, "client1", "")
	hub.Subscribe("client1", "session1")

	hub.Emit("session1", ai.StreamEvent{Type: "content", Content: "hello"})

	storeMu.Lock()
	assert.Empty(t, stored, "storeEventFn should NOT be called for non-user_message events")
	storeMu.Unlock()
}

func TestStreamHub_Emit_UserMessage_NoSubscribers_StillStored(t *testing.T) {
	_, hub := newTestStreamHub()
	var storeMu sync.Mutex
	var stored []ServerMessage
	hub.SetEventStoreFunc(func(msg ServerMessage) {
		storeMu.Lock()
		stored = append(stored, msg)
		storeMu.Unlock()
	})

	// No subscribers at all — write-ahead must still run (early-return happens after storage)
	hub.Emit("session1", ai.StreamEvent{
		Type: "user_message",
		UserMessage: &ai.UserMessageData{
			MessageID: 7,
			Content:   "offline",
		},
	})

	storeMu.Lock()
	require.Len(t, stored, 1, "storeEventFn should be called even with zero subscribers")
	msg := stored[0]
	storeMu.Unlock()

	data, ok := msg.Data.(ChatStreamData)
	require.True(t, ok)
	assert.Equal(t, "user_message", data.EventType)
	assert.Equal(t, "session1", data.SessionID)
}

func TestStreamHub_Emit_UserMessage_NilPayload_NoWriteAhead(t *testing.T) {
	mgr, hub := newTestStreamHub()
	var storeMu sync.Mutex
	var stored []ServerMessage
	hub.SetEventStoreFunc(func(msg ServerMessage) {
		storeMu.Lock()
		stored = append(stored, msg)
		storeMu.Unlock()
	})

	var writeMu sync.Mutex
	mgr.Subscribe(nil, &writeMu, "client1", "")
	hub.Subscribe("client1", "session1")

	// user_message with nil UserMessageData yields nil payload — must be skipped entirely
	hub.Emit("session1", ai.StreamEvent{Type: "user_message", UserMessage: nil})

	storeMu.Lock()
	assert.Empty(t, stored, "storeEventFn should NOT be called when payload is nil")
	storeMu.Unlock()
}

func TestStreamHub_EmitWithSubscribers(t *testing.T) {
	mgr, hub := newTestStreamHub()

	// Create a subscription for client1
	var writeMu sync.Mutex
	mgr.Subscribe(nil, &writeMu, "client1", "")
	hub.Subscribe("client1", "session1")

	// Emit should try to send to client1 (will fail since conn is nil, but shouldn't panic)
	hub.Emit("session1", ai.StreamEvent{Type: "content", Content: "hello"})

	// Verify no panic
	assert.True(t, hub.HasSubscribers("session1"))
}

func TestStreamHub_EmitDoesNotSendToUnsubscribed(t *testing.T) {
	mgr, hub := newTestStreamHub()

	// Create subscription for client1 only
	var writeMu sync.Mutex
	mgr.Subscribe(nil, &writeMu, "client1", "")
	mgr.Subscribe(nil, &writeMu, "client2", "")

	hub.Subscribe("client1", "session1")
	// client2 is NOT subscribed to session1

	// Emit should only try to send to client1
	hub.Emit("session1", ai.StreamEvent{Type: "content", Content: "hello"})

	// Verify subscriber list is correct
	hub.mu.RLock()
	subs := hub.subscribers["session1"]
	hub.mu.RUnlock()
	_, hasClient2 := subs["client2"]
	assert.False(t, hasClient2, "client2 should not be subscribed to session1")
}

func TestStreamHub_EmitSkipsNilPayload(t *testing.T) {
	mgr, hub := newTestStreamHub()

	var writeMu sync.Mutex
	mgr.Subscribe(nil, &writeMu, "client1", "")
	hub.Subscribe("client1", "session1")

	// Unknown event types return nil payload from StreamEventToPayload — Emit should skip it
	hub.Emit("session1", ai.StreamEvent{Type: "unknown_nil_payload"})
}

// --- EmitToSession ---

func TestEmitToSession_NilManager(t *testing.T) {
	orig := defaultManager
	defaultManager = nil
	defer func() { defaultManager = orig }()

	// Should not panic when global manager is nil
	EmitToSession("session1", ai.StreamEvent{Type: "content", Content: "hello"})
}

func TestEmitToSession_NilHub(t *testing.T) {
	orig := defaultManager
	defer func() { defaultManager = orig }()

	mgr := &Manager{subscriptions: make(map[string]*ClientSubscription)} // no StreamHub
	defaultManager = mgr

	// Should not panic when hub is nil
	EmitToSession("session1", ai.StreamEvent{Type: "content", Content: "hello"})
}

func TestEmitToSession_NoSubscribers(t *testing.T) {
	orig := defaultManager
	defer func() { defaultManager = orig }()

	mgr := NewManagerForTest()
	SetManagerForTest(mgr)

	// No subscribers for session1 — should return early without panic
	EmitToSession("session1", ai.StreamEvent{Type: "content", Content: "hello"})
}

func TestEmitToSession_WithSubscribers(t *testing.T) {
	orig := defaultManager
	defer func() { defaultManager = orig }()

	mgr := NewManagerForTest()
	SetManagerForTest(mgr)

	var writeMu sync.Mutex
	mgr.Subscribe(nil, &writeMu, "client1", "")
	mgr.StreamHub().Subscribe("client1", "session1")

	// Should not panic with subscribers
	EmitToSession("session1", ai.StreamEvent{Type: "content", Content: "hello"})

	assert.True(t, mgr.StreamHub().HasSubscribers("session1"))
}

// --- StreamEventToPayload: basic types ---

func TestStreamEventToPayload_Content(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{Type: "content", Content: "hello"})
	m, ok := payload.(map[string]string)
	assert.True(t, ok)
	assert.Equal(t, "hello", m["content"])
}

// A platform-planted card block rides the wire as its own JSON: the client
// appends it to the owning message, and the same shape is what the history row
// stores.
func TestStreamEventToPayload_Card(t *testing.T) {
	block := &model.ContentBlock{
		Type: "card", ID: "elic_1", Name: "ask", Done: true,
		Input:            map[string]any{"questions": []any{}},
		CardPresentation: "dialog",
		CardChannel:      "waiter",
	}
	payload := StreamEventToPayload(ai.StreamEvent{Type: "card", Card: block})
	got, ok := payload.(*model.ContentBlock)
	assert.True(t, ok, "the card block itself is the payload")
	assert.Equal(t, "elic_1", got.ID)
	assert.Equal(t, "dialog", got.CardPresentation)
}

func TestStreamEventToPayload_Thinking(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{Type: "thinking", Content: "thought"})
	m, ok := payload.(map[string]string)
	assert.True(t, ok)
	assert.Equal(t, "thought", m["text"])
}

func TestStreamEventToPayload_ThinkingDone(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{Type: "thinking_done"})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	assert.Empty(t, m)
}

// A sub-agent's thinking_done must carry its parent link so the frontend closes
// the thinking block of the sub-agent that finished, rather than whichever
// block happens to be last (concurrent sub-agents interleave on the wire).
func TestStreamEventToPayload_ThinkingDoneCarriesParent(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{
		Type:             "thinking_done",
		ParentToolCallID: "call_parent_1",
	})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	assert.Equal(t, "call_parent_1", m["parent_tool_call_id"])
}

// Agent Team member content carries member_name so the frontend can attribute
// it even when the parent link is resolved separately.
func TestStreamEventToPayload_ContentCarriesMemberName(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{
		Type:             "content",
		Content:          "hi",
		ParentToolCallID: "call_agent",
		MemberName:       "probe-alpha",
	})
	m, ok := payload.(map[string]string)
	assert.True(t, ok)
	assert.Equal(t, "probe-alpha", m["member_name"])
	assert.Equal(t, "call_agent", m["parent_tool_call_id"])
}

// A system_message event (a group membership change) maps to a payload carrying
// the DB row id and text so the frontend can append it live.
func TestStreamEventToPayload_SystemMessage(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{
		Type:          "system_message",
		SystemMessage: &ai.SystemMessageData{MessageID: 42, Content: "A 加入了讨论"},
	})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	assert.Equal(t, int64(42), m["messageId"])
	assert.Equal(t, "A 加入了讨论", m["content"])
}

// A system_message without data is skipped downstream (nil payload).
func TestStreamEventToPayload_SystemMessageNoData(t *testing.T) {
	assert.Nil(t, StreamEventToPayload(ai.StreamEvent{Type: "system_message"}))
}

// team_update forwards the whole TeamState as the payload.
func TestStreamEventToPayload_TeamUpdate(t *testing.T) {
	hasLive := true
	team := &ai.TeamState{
		Type:     "member_status_change",
		TeamName: "clawbench-probe",
		HasLive:  &hasLive,
		Members: []ai.TeamMember{
			{Name: "probe-alpha", Status: "running", Activity: "working"},
		},
	}
	payload := StreamEventToPayload(ai.StreamEvent{Type: "team_update", Team: team})
	got, ok := payload.(*ai.TeamState)
	assert.True(t, ok)
	require.NotNil(t, got)
	assert.Equal(t, "clawbench-probe", got.TeamName)
	assert.Len(t, got.Members, 1)
}

// An absent HasLive must serialize without the key entirely: the frontend only
// treats an explicit false as "team ended", so marshaling the absent state as
// `hasLiveMembers:false` would prematurely end the panel.
func TestTeamState_HasLiveAbsentOmitsKey(t *testing.T) {
	team := &ai.TeamState{Type: "member_status_change", TeamName: "t"}
	b, err := json.Marshal(team)
	require.NoError(t, err)
	assert.NotContains(t, string(b), "hasLiveMembers")

	// An explicit false, by contrast, must be present.
	hasLive := false
	team.HasLive = &hasLive
	b, err = json.Marshal(team)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"hasLiveMembers":false`)
}

func TestStreamEventToPayload_Done(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{Type: "done"})
	_, ok := payload.(map[string]any)
	assert.True(t, ok)
}

// The final_blocks frame hands the client the finished turn in the SLIM block
// shape: a tool_use block carries identity/status only (its input/output live in
// chat_tool_calls and are fetched by the tool-detail loader), so a turn with
// dozens of large tool results cannot balloon the frame. Interactive blocks keep
// their input inline, and thinking text is sent in full.
func TestStreamEventToPayload_FinalBlocksIsSlim(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{
		Type: "final_blocks",
		Blocks: []model.ContentBlock{
			{
				Type: "tool_use", Name: "Read", ID: "t1", Done: true, Status: "success",
				Input: map[string]any{"file_path": "/a.go"}, Output: "very long output",
			},
			{
				Type: "card", ID: "elic-1", Name: "ask", Done: true,
				Input:            map[string]any{"questions": []any{}},
				CardPresentation: "dialog", CardChannel: "waiter",
			},
			{Type: "thinking", Text: "reasoning", ThinkID: "th_x", Done: true},
		},
	})
	raw, err := json.Marshal(payload)
	require.NoError(t, err)

	var body struct {
		Blocks []map[string]any `json:"blocks"`
	}
	require.NoError(t, json.Unmarshal(raw, &body))
	require.Len(t, body.Blocks, 3)

	if _, ok := body.Blocks[0]["input"]; ok {
		t.Error("final_blocks must not carry a tool call's input — it lives in chat_tool_calls")
	}
	if _, ok := body.Blocks[0]["output"]; ok {
		t.Error("final_blocks must not carry a tool call's output — it lives in chat_tool_calls")
	}
	assert.Equal(t, "t1", body.Blocks[0]["id"], "the block must stay identifiable")
	assert.Equal(t, true, body.Blocks[0]["done"])

	if _, ok := body.Blocks[1]["input"]; !ok {
		t.Error("a card block keeps its payload inline")
	}
	assert.Equal(t, "dialog", body.Blocks[1]["presentation"], "a card block rides in full")
	assert.Equal(t, "reasoning", body.Blocks[2]["text"], "thinking text rides along in full")
}

func TestStreamEventToPayload_ReplayDone(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{Type: "replay_done"})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	assert.Empty(t, m)
}

func TestStreamEventToPayload_Cancelled(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{Type: "cancelled"})
	m, ok := payload.(map[string]string)
	assert.True(t, ok)
	assert.Equal(t, "cancelled", m["reason"])
}

func TestStreamEventToPayload_Metadata(t *testing.T) {
	meta := &ai.Metadata{Model: "gpt-4", InputTokens: 100}
	payload := StreamEventToPayload(ai.StreamEvent{Type: "metadata", Meta: meta})
	result, ok := payload.(*ai.Metadata)
	assert.True(t, ok)
	assert.Equal(t, "gpt-4", result.Model)
}

// --- StreamEventToPayload: error and warning ---

func TestStreamEventToPayload_Error(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{Type: "error", Error: "oops", Reason: "timeout"})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	assert.Equal(t, "oops", m["error"])
	assert.Equal(t, "timeout", m["reason"])
}

func TestStreamEventToPayload_ErrorNoReason(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{Type: "error", Error: "oops"})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	assert.Equal(t, "oops", m["error"])
	_, hasReason := m["reason"]
	assert.False(t, hasReason, "reason should be omitted when empty")
}

func TestStreamEventToPayload_Warning(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{Type: "warning", Content: "slow response", Reason: "timeout"})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	assert.Equal(t, "slow response", m["text"])
	assert.Equal(t, "timeout", m["reason"])
}

func TestStreamEventToPayload_WarningNoReason(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{Type: "warning", Content: "slow"})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	assert.Equal(t, "slow", m["text"])
	_, hasReason := m["reason"]
	assert.False(t, hasReason, "reason should be omitted when empty")
}

func TestStreamEventToPayload_ErrorCarriesStructuredFields(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{
		Type:        "error",
		Error:       "ACP error -32603: Internal error",
		Reason:      "backend_exit",
		ErrorCode:   -32603,
		HTTPStatus:  500,
		ErrorSource: "agent",
		ErrorDetail: "Bad substitution: o.gaps.join",
	})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	assert.Equal(t, "ACP error -32603: Internal error", m["error"])
	assert.Equal(t, -32603, m["error_code"])
	assert.Equal(t, 500, m["http_status"])
	assert.Equal(t, "agent", m["error_source"])
	assert.Equal(t, "Bad substitution: o.gaps.join", m["error_detail"])
}

// login_cmd rides the error frame so the banner can offer "copy the command".
// It must be OMITTED when empty: every other failure would otherwise carry a
// dead field the client has to special-case.
func TestStreamEventToPayload_ErrorCarriesLoginCmd(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{
		Type:     "error",
		Error:    "The agent is not signed in. Run `cmdc login`.",
		Reason:   "auth_required",
		LoginCmd: "cmdc login",
	})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	assert.Equal(t, "cmdc login", m["login_cmd"])

	plain := StreamEventToPayload(ai.StreamEvent{Type: "error", Error: "boom", Reason: "backend_exit"})
	pm, ok := plain.(map[string]any)
	assert.True(t, ok)
	_, has := pm["login_cmd"]
	assert.False(t, has, "login_cmd must be absent when the backend declares no command")
}

func TestStreamEventToPayload_WarningCarriesStructuredFields(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{
		Type:        "warning",
		Content:     "Internal error",
		Reason:      "request_failed",
		ErrorCode:   -32603,
		HTTPStatus:  500,
		ErrorSource: "agent",
		ErrorDetail: "Bad substitution: o.gaps.join",
	})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	assert.Equal(t, "Internal error", m["text"])
	assert.Equal(t, -32603, m["error_code"])
	assert.Equal(t, 500, m["http_status"])
	assert.Equal(t, "agent", m["error_source"])
	assert.Equal(t, "Bad substitution: o.gaps.join", m["error_detail"])
}

// The detail is optional: a warning without one must not gain an empty key,
// which would render as a dangling ": " in the banner.
func TestStreamEventToPayload_WarningOmitsEmptyDetail(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{
		Type:    "warning",
		Content: "no detail",
		Reason:  "request_failed",
	})
	m, ok := payload.(map[string]any)
	require.True(t, ok)
	_, hasDetail := m["error_detail"]
	assert.False(t, hasDetail, "error_detail should be omitted when empty")
}

// A warning that tells the user to log in must carry the command to run, or the
// banner has nothing actionable to show.
func TestStreamEventToPayload_WarningCarriesLoginCommand(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{
		Type:     "warning",
		Content:  "Not authenticated",
		Reason:   "auth_required",
		LoginCmd: "claude login",
	})
	m, ok := payload.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "claude login", m["login_cmd"])

	// Absent when the backend declares no command: an empty string would render
	// as a dangling "run: ".
	plain := StreamEventToPayload(ai.StreamEvent{Type: "warning", Content: "x"}).(map[string]any)
	_, has := plain["login_cmd"]
	assert.False(t, has)
}

// --- acpStatePayload ---

func TestStreamEventToPayload_ModeUpdate(t *testing.T) {
	mode := &ai.ModeState{CurrentModeID: "code"}
	payload := StreamEventToPayload(ai.StreamEvent{Type: "mode_update", Mode: mode})
	result, ok := payload.(*ai.ModeState)
	assert.True(t, ok)
	assert.Equal(t, "code", result.CurrentModeID)
}

func TestStreamEventToPayload_ConfigUpdate(t *testing.T) {
	config := &ai.ConfigOptionState{ConfigID: "permissions", CurrentID: "default"}
	payload := StreamEventToPayload(ai.StreamEvent{Type: "config_update", Config: config})
	result, ok := payload.(*ai.ConfigOptionState)
	assert.True(t, ok)
	assert.Equal(t, "permissions", result.ConfigID)
}

func TestStreamEventToPayload_CommandsUpdate(t *testing.T) {
	commands := []ai.AvailableCommandInfo{{Name: "/help", Description: "Show help"}}
	payload := StreamEventToPayload(ai.StreamEvent{Type: "commands_update", Commands: commands})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	cmds, _ := m["commands"].([]ai.AvailableCommandInfo)
	assert.Len(t, cmds, 1)
	assert.Equal(t, "/help", cmds[0].Name)
}

func TestStreamEventToPayload_CommandsUpdateNil(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{Type: "commands_update", Commands: nil})
	assert.Nil(t, payload, "nil commands should return nil")
}

// Agent-declared generic options (codex fast-mode) must reach the client with
// their full value list; the drawer renders straight from this payload.
func TestStreamEventToPayload_ConfigOptionsUpdate(t *testing.T) {
	opts := []ai.ExtraConfigOption{{
		ConfigID: "fast-mode", Name: "Fast mode", Category: "model_config",
		CurrentID: "on",
		Values:    []ai.ConfigOptionValue{{ID: "off", Name: "Off"}, {ID: "on", Name: "On"}},
	}}
	payload := StreamEventToPayload(ai.StreamEvent{Type: "config_options_update", ConfigOptions: opts})
	m, ok := payload.(map[string]any)
	require.True(t, ok)
	got, ok := m["options"].([]ai.ExtraConfigOption)
	require.True(t, ok)
	require.Len(t, got, 1)
	assert.Equal(t, "fast-mode", got[0].ConfigID)
	assert.Equal(t, "on", got[0].CurrentID)
	assert.Len(t, got[0].Values, 2)
}

// An EMPTY (non-nil) list is a real signal: the current model no longer
// supports the option, so the client must drop the toggle. It must survive as
// {"options": []} — a nil payload would make Emit skip the event entirely and
// leave a dead toggle on screen.
func TestStreamEventToPayload_ConfigOptionsUpdateEmptyList(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{
		Type:          "config_options_update",
		ConfigOptions: []ai.ExtraConfigOption{},
	})
	m, ok := payload.(map[string]any)
	require.True(t, ok)
	got, ok := m["options"].([]ai.ExtraConfigOption)
	require.True(t, ok)
	assert.Empty(t, got)
}

// nil means "this event carries nothing" (e.g. an agent that never advertised
// extras), which Emit skips — same contract as commands_update.
func TestStreamEventToPayload_ConfigOptionsUpdateNil(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{Type: "config_options_update"})
	assert.Nil(t, payload)
}

func TestStreamEventToPayload_ThinkingEffortUpdate(t *testing.T) {
	effort := &ai.ThinkingEffortState{CurrentID: "high"}
	payload := StreamEventToPayload(ai.StreamEvent{Type: "thinking_effort_update", ThinkingEffort: effort})
	result, ok := payload.(*ai.ThinkingEffortState)
	assert.True(t, ok)
	assert.Equal(t, "high", result.CurrentID)
}

func TestStreamEventToPayload_ModelListUpdate(t *testing.T) {
	ml := &ai.ModelListState{CurrentModelID: "gpt-4"}
	payload := StreamEventToPayload(ai.StreamEvent{Type: "model_list_update", ModelList: ml})
	result, ok := payload.(*ai.ModelListState)
	assert.True(t, ok)
	assert.Equal(t, "gpt-4", result.CurrentModelID)
}

func TestStreamEventToPayload_PlanUpdate(t *testing.T) {
	plan := &ai.PlanState{Entries: []ai.PlanEntry{{Content: "Step 1", Status: "pending"}}}
	payload := StreamEventToPayload(ai.StreamEvent{Type: "plan_update", Plan: plan})
	result, ok := payload.(*ai.PlanState)
	assert.True(t, ok)
	assert.Len(t, result.Entries, 1)
}

func TestStreamEventToPayload_UsageUpdate(t *testing.T) {
	usage := &ai.UsageState{Used: 50000, Size: 200000}
	payload := StreamEventToPayload(ai.StreamEvent{Type: "usage_update", Usage: usage})
	result, ok := payload.(*ai.UsageState)
	assert.True(t, ok)
	assert.Equal(t, 50000, result.Used)
}

func TestStreamEventToPayload_ACPUnknownType(t *testing.T) {
	// Unknown types that fall through both switches should return nil
	payload := StreamEventToPayload(ai.StreamEvent{Type: "something_unrecognized"})
	assert.Nil(t, payload)
}

// content_reset MUST carry a wire payload. It is declared a critical event
// (ai.criticalStreamEvents) and the frontend handles it (useChatStream's
// `case 'content_reset'` clears the accumulated blocks of the retried attempt),
// but a missing case here made StreamEventToPayload return nil — and Emit
// silently drops events with a nil payload. The event therefore never reached
// any client: after an ACP prompt failure + respawn retry, the first attempt's
// partial reply stayed on screen and the retry's content was appended on top of
// it, so one reply rendered as two concatenated segments until a session switch
// rebuilt the array from the DB.
func TestStreamEventToPayload_ContentReset(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{Type: "content_reset"})
	require.NotNil(t, payload, "content_reset must produce a payload or Emit drops it")
	_, ok := payload.(map[string]any)
	assert.True(t, ok)
}

// Every event type the backend declares CRITICAL must survive the wire mapping.
// A critical event is by definition one whose loss is user-visible, so a
// payload builder that returns nil (making Emit skip it) silently defeats the
// reliable-delivery guarantee those types exist to provide. This is the guard
// that would have caught content_reset: it was listed as critical, handled by
// the frontend, and emitted on the ACP retry path, yet had no case here.
func TestStreamEventToPayload_EveryCriticalEventHasPayload(t *testing.T) {
	for _, eventType := range ai.CriticalStreamEventTypes() {
		event := ai.StreamEvent{Type: eventType}
		// Give the data-carrying critical events their minimal struct so a
		// missing case is not masked by a "nil data" early return.
		switch eventType {
		case "stream_start":
			event.StreamStart = &ai.StreamStartData{MessageID: 1}
		case "stream_split":
			event.StreamSplit = &ai.StreamSplitData{MessageID: 1}
		case "stream_finalize":
			event.StreamFinish = &ai.StreamFinishData{MessageID: 1}
		case "user_message":
			event.UserMessage = &ai.UserMessageData{MessageID: 1}
		case "queue_drain", "queue_inject", "queue_cancel":
			event.QueueEvent = &ai.QueueEventData{SessionID: "s", QueueID: "q"}
		case "queue_added":
			event.QueueAdded = &ai.QueueAddedData{QueueID: "q"}
		}
		assert.NotNilf(t, StreamEventToPayload(event),
			"critical event %q has no wire payload — Emit will silently drop it", eventType)
	}
}

// --- toolUsePayload ---

func TestStreamEventToPayload_ToolUseNilTool(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{Type: "tool_use", Tool: nil})
	assert.Nil(t, payload)
}

func TestStreamEventToPayload_ToolUse(t *testing.T) {
	meta := ai.ToolCallMeta{Summary: "reading file", FilePath: "/tmp/test.go"}
	payload := StreamEventToPayload(ai.StreamEvent{
		Type:     "tool_use",
		ToolMeta: &meta,
		Tool:     &ai.ToolCall{Name: "Read", ID: "t1", Done: true},
	})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	assert.Equal(t, "Read", m["name"])
	assert.Equal(t, "t1", m["id"])
	assert.Equal(t, true, m["done"])
	assert.Equal(t, "reading file", m["summary"])
	assert.Equal(t, "/tmp/test.go", m["file_path"])
}

func TestStreamEventToPayload_ToolUseWithStatus(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{
		Type: "tool_use",
		Tool: &ai.ToolCall{Name: "Bash", ID: "t3", Done: false, Status: "running"},
	})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	assert.Equal(t, "running", m["status"])
}

func TestStreamEventToPayload_ToolUseEmptyStatus(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{
		Type: "tool_use",
		Tool: &ai.ToolCall{Name: "Read", ID: "t4", Done: true},
	})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	_, hasStatus := m["status"]
	assert.False(t, hasStatus, "status should be omitted when empty")
}

// TestStreamEventToPayload_ToolUseQueued pins that the waiting flag reaches the
// client, and that it is ALWAYS present: the frame that starts a queued call
// carries false, and the client merges frames in place — an omitted key would
// leave the card reading as "waiting" for the whole run.
func TestStreamEventToPayload_ToolUseQueued(t *testing.T) {
	queued := StreamEventToPayload(ai.StreamEvent{
		Type: "tool_use",
		Tool: &ai.ToolCall{Name: "Bash", ID: "t6", Done: false, Queued: true},
	}).(map[string]any)
	assert.Equal(t, true, queued["queued"])

	running := StreamEventToPayload(ai.StreamEvent{
		Type: "tool_use",
		Tool: &ai.ToolCall{Name: "Bash", ID: "t6", Done: false},
	}).(map[string]any)
	value, present := running["queued"]
	assert.True(t, present, "queued must always be present, even when false")
	assert.Equal(t, false, value)
}

func TestStreamEventToPayload_ToolUseInteractive(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{
		Type: "tool_use",
		Tool: &ai.ToolCall{Name: "AskUserQuestion", ID: "t2", Done: true, Input: `{"questions":[]}`},
	})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	input, _ := m["input"].(map[string]any)
	assert.NotNil(t, input, "interactive tools should include input")
}

func TestStreamEventToPayload_ToolUsePermissionApproval(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{
		Type: "tool_use",
		Tool: &ai.ToolCall{Name: "PermissionApproval", ID: "t5", Done: true, Input: `{"tool":"Bash","input":"rm -rf /"}`},
	})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	input, _ := m["input"].(map[string]any)
	assert.NotNil(t, input)
	assert.Equal(t, "Bash", input["tool"])
}

func TestStreamEventToPayload_ToolUseInteractiveEmptyInput(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{
		Type: "tool_use",
		Tool: &ai.ToolCall{Name: "AskUserQuestion", ID: "t6", Done: true, Input: ""},
	})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	input, _ := m["input"].(map[string]any)
	assert.NotNil(t, input, "empty input should default to empty map")
	assert.Empty(t, input)
}

func TestStreamEventToPayload_ToolUseInteractiveNonObjectInput(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{
		Type: "tool_use",
		Tool: &ai.ToolCall{Name: "AskUserQuestion", ID: "t7", Done: true, Input: `"just a string"`},
	})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	input, _ := m["input"].(map[string]any)
	assert.NotNil(t, input, "non-object JSON input should default to empty map")
}

// --- toolResultPayload ---

func TestStreamEventToPayload_ToolResultNilTool(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{Type: "tool_result", Tool: nil})
	assert.Nil(t, payload)
}

func TestStreamEventToPayload_ToolResult(t *testing.T) {
	meta := ai.ToolCallMeta{Summary: "file read done"}
	payload := StreamEventToPayload(ai.StreamEvent{
		Type:     "tool_result",
		ToolMeta: &meta,
		Tool:     &ai.ToolCall{ID: "t1", Name: "Read", Status: "success"},
	})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	assert.Equal(t, "t1", m["id"])
	assert.Equal(t, "Read", m["name"])
	assert.Equal(t, "success", m["status"])
	assert.Equal(t, "file read done", m["summary"])
}

func TestStreamEventToPayload_ToolResultMinimal(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{
		Type: "tool_result",
		Tool: &ai.ToolCall{ID: "t10"},
	})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	assert.Equal(t, "t10", m["id"])
	_, hasName := m["name"]
	assert.False(t, hasName, "name should be omitted when empty")
	_, hasStatus := m["status"]
	assert.False(t, hasStatus, "status should be omitted when empty")
}

// --- attachToolMeta ---

func TestAttachToolMeta_WithAllFields(t *testing.T) {
	meta := ai.ToolCallMeta{DisplayName: "Edit File", Summary: "editing", FilePath: "/tmp/a.go", DurationMs: 3500}
	payload := StreamEventToPayload(ai.StreamEvent{
		Type:     "tool_use",
		ToolMeta: &meta,
		Tool:     &ai.ToolCall{Name: "Edit", ID: "t8", Done: true},
	})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	assert.Equal(t, "Edit File", m["display_name"])
	assert.Equal(t, "editing", m["summary"])
	assert.Equal(t, "/tmp/a.go", m["file_path"])
	assert.Equal(t, 3500, m["duration_ms"])
}

func TestAttachToolMeta_ZeroDurationNotAttached(t *testing.T) {
	payload := map[string]any{}
	attachToolMeta(payload, &ai.ToolCallMeta{DurationMs: 0})
	_, hasDuration := payload["duration_ms"]
	assert.False(t, hasDuration, "zero duration should not be attached")
}

func TestAttachToolMeta_NilMeta(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{
		Type:     "tool_use",
		ToolMeta: nil,
		Tool:     &ai.ToolCall{Name: "Read", ID: "t9", Done: true},
	})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	_, hasSummary := m["summary"]
	assert.False(t, hasSummary, "summary should be absent when meta is nil")
	_, hasDisplayName := m["display_name"]
	assert.False(t, hasDisplayName)
	_, hasFilePath := m["file_path"]
	assert.False(t, hasFilePath)
}

func TestAttachToolMeta_EmptyMeta(t *testing.T) {
	payload := map[string]any{}
	meta := &ai.ToolCallMeta{} // all fields empty
	attachToolMeta(payload, meta)
	_, hasSummary := payload["summary"]
	assert.False(t, hasSummary, "empty summary should not be attached")
	_, hasDisplayName := payload["display_name"]
	assert.False(t, hasDisplayName)
	_, hasFilePath := payload["file_path"]
	assert.False(t, hasFilePath)
}

func TestAttachToolMeta_NilMetaDirect(t *testing.T) {
	payload := map[string]any{}
	attachToolMeta(payload, nil)
	assert.Empty(t, payload, "nil meta should not modify payload")
}

// --- userMessagePayload ---

// userMessageWire marshals the payload the way the WS writer does and decodes
// it back, so the assertions read the shape that actually leaves the server
// (JSON tags included) rather than Go field names.
func userMessageWire(t *testing.T, event ai.StreamEvent) map[string]any {
	t.Helper()
	return wirePayload(t, StreamEventToPayload(event))
}

// wirePayload JSON-round-trips any payload, which is what a WS client sees.
func wirePayload(t *testing.T, payload any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(raw, &m))
	return m
}

func TestStreamEventToPayload_UserMessage(t *testing.T) {
	m := userMessageWire(t, ai.StreamEvent{
		Type: "user_message",
		UserMessage: &ai.UserMessageData{
			MessageID: 42,
			Content:   "hello from phone",
			Files:     []model.FileEntry{{Path: "/tmp/a.go", IsDir: false}},
		},
	})
	assert.EqualValues(t, 42, m["messageId"])
	assert.Equal(t, "hello from phone", m["content"])
	files, _ := m["files"].([]any)
	require.Len(t, files, 1)
	assert.Equal(t, "/tmp/a.go", files[0].(map[string]any)["path"])
}

func TestStreamEventToPayload_UserMessage_NoFiles(t *testing.T) {
	m := userMessageWire(t, ai.StreamEvent{
		Type: "user_message",
		UserMessage: &ai.UserMessageData{
			MessageID:      10,
			Content:        "simple text",
			SenderClientID: "client-abc",
			QueueID:        "pending-123",
		},
	})
	assert.EqualValues(t, 10, m["messageId"])
	assert.Equal(t, "simple text", m["content"])
	assert.Equal(t, "client-abc", m["senderClientId"])
	assert.Equal(t, "pending-123", m["queueId"])
	_, hasFiles := m["files"]
	assert.False(t, hasFiles, "files should be omitted when empty")
	_, hasQueued := m["queued"]
	assert.False(t, hasQueued, "queued should be omitted when false")
}

// TestStreamEventToPayload_UserMessage_Injected pins the flag that drives the
// LIVE "回复已并入上一轮" hint. A normal message must NOT carry the key.
func TestStreamEventToPayload_UserMessage_Injected(t *testing.T) {
	m := userMessageWire(t, ai.StreamEvent{
		Type: "user_message",
		UserMessage: &ai.UserMessageData{
			MessageID: 7,
			Content:   "merged",
			Injected:  true,
		},
	})
	assert.Equal(t, true, m["injected"],
		"an injected user_message must carry injected=true on the wire")

	nm := userMessageWire(t, ai.StreamEvent{
		Type:        "user_message",
		UserMessage: &ai.UserMessageData{MessageID: 8, Content: "normal"},
	})
	_, hasInjected := nm["injected"]
	assert.False(t, hasInjected, "a normal user_message must omit injected")
}

// TestStreamEventToPayload_UserMessage_CarriesEveryField is the guard against
// the field-by-field drift that broke the live bubble twice: a field added to
// UserMessageData (or set by a producer like a workflow node prompt's Source)
// that the payload builder does not list is silently dropped from the LIVE
// frame while the DB row keeps it — the message then renders one way while
// streaming and another after a reload.
//
// The payload IS the struct (its JSON tags are the wire shape), so every
// exported field must appear under its tag name; this test fails the moment a
// new field is added without a JSON tag or a builder stops returning the struct.
func TestStreamEventToPayload_UserMessage_CarriesEveryField(t *testing.T) {
	q := &ai.UserMessageData{
		MessageID:      42,
		Content:        "prompt",
		Files:          []model.FileEntry{{Path: "/tmp/a.go"}},
		SenderClientID: "client-1",
		QueueID:        "q-1",
		Injected:       true,
		Source:         "workflow_prompt",
		SpeakerID:      "node-sess-1",
		SessionID:      "node-sess-1",
	}
	m := userMessageWire(t, ai.StreamEvent{Type: "user_message", UserMessage: q})

	typ := reflect.TypeOf(*q)
	for i := range typ.NumField() {
		f := typ.Field(i)
		tag := strings.Split(f.Tag.Get("json"), ",")[0]
		require.NotEmpty(t, tag, "field %s needs a json tag: it is the wire key", f.Name)
		require.NotEqual(t, "-", tag, "field %s is excluded from the wire", f.Name)
		_, present := m[tag]
		assert.Truef(t, present, "field %s (json %q) is missing from the user_message payload", f.Name, tag)
	}
	assert.Equal(t, "workflow_prompt", m["source"], "the source tag must reach the live bubble")
	assert.Equal(t, "node-sess-1", m["speakerId"], "the speaker must reach the live node view")
	assert.Equal(t, "node-sess-1", m["sessionId"])
}

// TestStreamEventToPayload_QueueAdded covers the event that replaced the old
// user_message{queued:true} misuse: an enqueued message has no chat_history row
// yet, so it carries no messageId — only the queueId/text/files the queue panel
// needs.
func TestStreamEventToPayload_QueueAdded(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{
		Type: "queue_added",
		QueueAdded: &ai.QueueAddedData{
			QueueID: "pending-456",
			Text:    "enqueued message",
			Files:   []model.FileEntry{{Path: "/tmp/a.go"}},
		},
	})
	m := wirePayload(t, payload)
	assert.Equal(t, "pending-456", m["queueId"])
	assert.Equal(t, "enqueued message", m["text"])
	files, _ := m["files"].([]any)
	require.Len(t, files, 1)
	_, hasMessageID := m["messageId"]
	assert.False(t, hasMessageID, "a queued message has no chat_history row yet")
}

func TestStreamEventToPayload_QueueAddedNil(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{Type: "queue_added", QueueAdded: nil})
	assert.Nil(t, payload)
}

func TestStreamEventToPayload_UserMessage_Nil(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{Type: "user_message", UserMessage: nil})
	assert.Nil(t, payload)
}

// --- stream_start payload ---

func TestStreamEventToPayload_StreamStart(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{
		Type:        "stream_start",
		StreamStart: &ai.StreamStartData{MessageID: 12345},
	})
	m, ok := payload.(map[string]any)
	require.True(t, ok, "expected map[string]any payload")
	assert.Equal(t, int64(12345), m["message_id"])
	_, hasQueue := m["queue_id"]
	assert.False(t, hasQueue, "queue_id was removed from stream_start")
}

func TestStreamEventToPayload_StreamStart_NoQueueID(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{
		Type:        "stream_start",
		StreamStart: &ai.StreamStartData{MessageID: 12345},
	})
	m, ok := payload.(map[string]any)
	require.True(t, ok, "expected map[string]any payload")
	assert.Equal(t, int64(12345), m["message_id"])
	_, hasQueue := m["queue_id"]
	assert.False(t, hasQueue, "queue_id should be omitted when empty")
}

func TestStreamEventToPayload_StreamStartNilData(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{Type: "stream_start", StreamStart: nil})
	assert.Nil(t, payload)
}

// --- queueDrainPayload ---

// TestStreamEventToPayload_QueueDrain covers the slim turn-boundary event: it
// carries only ids now (the content rides on the preceding user_message), so a
// client can never render two bubbles for the same message.
func TestStreamEventToPayload_QueueDrain(t *testing.T) {
	qe := &ai.QueueEventData{
		SessionID: "sess1",
		QueueID:   "q1",
		MessageID: 99,
	}
	payload := StreamEventToPayload(ai.StreamEvent{Type: "queue_drain", QueueEvent: qe})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	assert.Equal(t, map[string]any{
		"sessionId": "sess1",
		"queueId":   "q1",
		"messageId": int64(99),
	}, m)
}

func TestStreamEventToPayload_QueueDrainNil(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{Type: "queue_drain", QueueEvent: nil})
	assert.Nil(t, payload)
}

// --- queueCancelPayload ---

func TestStreamEventToPayload_QueueCancel(t *testing.T) {
	qe := &ai.QueueEventData{
		SessionID: "sess2",
		QueueIDs:  []string{"q1", "q2"},
	}
	payload := StreamEventToPayload(ai.StreamEvent{Type: "queue_cancel", QueueEvent: qe})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	assert.Equal(t, "sess2", m["sessionId"])
	ids, _ := m["queueIds"].([]string)
	assert.Equal(t, []string{"q1", "q2"}, ids)
}

func TestStreamEventToPayload_QueueCancelNoQueueIDs(t *testing.T) {
	qe := &ai.QueueEventData{SessionID: "sess3"}
	payload := StreamEventToPayload(ai.StreamEvent{Type: "queue_cancel", QueueEvent: qe})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	assert.Equal(t, "sess3", m["sessionId"])
	_, hasQueueIDs := m["queueIds"]
	assert.False(t, hasQueueIDs, "queueIds should be omitted when empty")
}

func TestStreamEventToPayload_QueueCancelNil(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{Type: "queue_cancel", QueueEvent: nil})
	assert.Nil(t, payload)
}

// --- EmitACPStateEvents ---

func TestStreamHub_EmitACPStateEvents_NoState(t *testing.T) {
	mgr, hub := newTestStreamHub()

	var writeMu sync.Mutex
	mgr.Subscribe(nil, &writeMu, "client1", "")

	// No ACP connection exists for this session — should not panic
	hub.EmitACPStateEvents("client1", "session-no-conn")
}

func TestStreamHub_EmitACPStateEvents_WithCachedState(t *testing.T) {
	acpMgr := ai.GetACPConnManager()
	agent := &model.Agent{ID: "test-acp-emit", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := ai.NewACPConnForTest(agent, "session-acp-emit")
	conn.SetCachedModeState(&ai.ModeState{CurrentModeID: "code", AvailableModes: []ai.ModeDef{{ID: "code", Name: "Code"}}})
	conn.SetCachedConfigState(&ai.ConfigOptionState{ConfigID: "permissions", CurrentID: "default"})
	conn.SetCachedThinkingEffortState(&ai.ThinkingEffortState{CurrentID: "high"})
	conn.SetCachedPlanState(&ai.PlanState{Entries: []ai.PlanEntry{{Content: "Step 1", Status: "pending"}}})
	conn.SetCachedModelListState(&ai.ModelListState{CurrentModelID: "gpt-4"})
	conn.SetCachedUsageState(&ai.UsageState{Used: 50000, Size: 200000})
	acpMgr.SetConnForTest("session-acp-emit", conn)
	defer acpMgr.CloseConn("session-acp-emit")

	wsMgr, hub := newTestStreamHub()
	var writeMu sync.Mutex
	sub := wsMgr.Subscribe(nil, &writeMu, "client1", "")

	hub.EmitACPStateEvents("client1", "session-acp-emit")

	// Should have emitted multiple state events
	buffered := sub.GetBufferedEvents()
	require.NotEmpty(t, buffered, "expected cached state events")
}

func TestStreamHub_EmitACPStateEvents_WithCommandsOnly(t *testing.T) {
	acpMgr := ai.GetACPConnManager()
	agentID := "test-acp-cmds"
	agent := &model.Agent{ID: agentID, Backend: "acp-stdio", AcpCommand: "echo"}
	conn := ai.NewACPConnForTest(agent, "session-acp-cmds")
	// Register commands via the capability registry
	ai.GetAgentCapabilityRegistry().UpdateCommands(agentID, []ai.AvailableCommandInfo{{Name: "/help", Description: "Show help"}})
	acpMgr.SetConnForTest("session-acp-cmds", conn)
	defer acpMgr.CloseConn("session-acp-cmds")

	wsMgr, hub := newTestStreamHub()
	var writeMu sync.Mutex
	sub := wsMgr.Subscribe(nil, &writeMu, "client1", "")

	hub.EmitACPStateEvents("client1", "session-acp-cmds")

	buffered := sub.GetBufferedEvents()
	require.NotEmpty(t, buffered, "expected commands_update event")
	// Find the commands_update event among buffered events
	found := false
	for _, evt := range buffered {
		data, ok := evt.Data.(ChatStreamData)
		if ok && data.EventType == "commands_update" {
			found = true
			break
		}
	}
	assert.True(t, found, "expected commands_update event in buffered events")
}

func TestStreamHub_EmitACPStateEvents_DBUsageFallback(t *testing.T) {
	wsMgr, hub := newTestStreamHub()
	// Inject a function that simulates DB fallback for usage state
	hub.SetGetContextStateUsageFunc(func(sessionID string) *ContextStateUsage {
		if sessionID == "session-db-fallback" {
			return &ContextStateUsage{Used: 999, Size: 200000}
		}
		return nil
	})

	var writeMu sync.Mutex
	sub := wsMgr.Subscribe(nil, &writeMu, "client1", "")

	hub.EmitACPStateEvents("client1", "session-db-fallback")

	buffered := sub.GetBufferedEvents()
	require.NotEmpty(t, buffered, "expected DB fallback usage_update event")
	data, ok := buffered[0].Data.(ChatStreamData)
	require.True(t, ok)
	assert.Equal(t, "usage_update", data.EventType)
	usage, _ := data.Payload.(*ContextStateUsage)
	require.NotNil(t, usage)
	assert.Equal(t, 999, usage.Used)
}

func TestStreamEventToPayload_ContentParentLink(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{Type: "content", Content: "child", ParentToolCallID: "call_p"})
	m, ok := payload.(map[string]string)
	assert.True(t, ok)
	assert.Equal(t, "child", m["content"])
	assert.Equal(t, "call_p", m["parent_tool_call_id"])
}

func TestStreamEventToPayload_ThinkingParentLink(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{Type: "thinking", Content: "child thought", ParentToolCallID: "call_p"})
	m, ok := payload.(map[string]string)
	assert.True(t, ok)
	assert.Equal(t, "child thought", m["text"])
	assert.Equal(t, "call_p", m["parent_tool_call_id"])
}

func TestStreamEventToPayload_TopLevelContentNoParentKey(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{Type: "content", Content: "parent"})
	m, ok := payload.(map[string]string)
	assert.True(t, ok)
	_, has := m["parent_tool_call_id"]
	assert.False(t, has, "top-level content must not carry a parent key")
}

func TestStreamEventToPayload_ToolUseParentLink(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{Type: "tool_use", Tool: &ai.ToolCall{
		Name: "Read", ID: "t1", ParentToolCallID: "call_p",
	}})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	assert.Equal(t, "call_p", m["parent_tool_call_id"])
}

func TestStreamEventToPayload_ToolResultParentLink(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{Type: "tool_result", Tool: &ai.ToolCall{
		Name: "Read", ID: "t1", ParentToolCallID: "call_p",
	}})
	m, ok := payload.(map[string]any)
	assert.True(t, ok)
	assert.Equal(t, "call_p", m["parent_tool_call_id"])
}

// TestStreamHub_Manager covers the accessor used by callers that need the hub's
// owning Manager (e.g. to broadcast outside the session fan-out).
func TestStreamHub_Manager(t *testing.T) {
	mgr, hub := newTestStreamHub()
	assert.Same(t, mgr, hub.Manager())
}

// TestStreamSplitPayload covers the "after" assistant row emitted when a
// mid-turn injection split the reply. The reply anchor was deleted with the
// queue_id column: the injected user row is materialized before the "after"
// row, so id order alone is correct and only the message id travels.
func TestStreamSplitPayload(t *testing.T) {
	assert.Nil(t, streamSplitPayload(ai.StreamEvent{}),
		"an event without split data has no payload")

	payload := streamSplitPayload(ai.StreamEvent{
		StreamSplit: &ai.StreamSplitData{MessageID: 42},
	})
	assert.Equal(t, map[string]any{"message_id": int64(42)}, payload)
	_, hasQueue := payload.(map[string]any)["queue_id"]
	assert.False(t, hasQueue, "queue_id was removed from stream_split")
}

// TestQueueInjectPayload covers the payload for a message that joined the
// RUNNING turn: clients clear the bubble's pending state but must not open a
// new assistant placeholder.
func TestQueueInjectPayload(t *testing.T) {
	assert.Nil(t, queueInjectPayload(ai.StreamEvent{}),
		"an event without queue data has no payload")

	payload := queueInjectPayload(ai.StreamEvent{
		QueueEvent: &ai.QueueEventData{
			SessionID: "s1",
			QueueID:   "q-1",
			MessageID: 99,
		},
	})
	assert.Equal(t, map[string]any{
		"sessionId": "s1",
		"queueId":   "q-1",
		"messageId": int64(99),
	}, payload)
}

// TestStreamStartPayload covers the stream_start builder. The queue id was
// deleted with the reply-anchor column — only the DB row id travels.
func TestStreamStartPayload(t *testing.T) {
	assert.Nil(t, streamStartPayload(ai.StreamEvent{}))

	payload := streamStartPayload(ai.StreamEvent{
		StreamStart: &ai.StreamStartData{MessageID: 5},
	})
	assert.Equal(t, map[string]any{"message_id": int64(5)}, payload)
}

// TestStreamStartPayloadCarriesSpeaker covers the group-chat speaker id: it is
// emitted as "agent_id" when set, and omitted entirely when empty (so the
// single-agent payload shape is unchanged).
func TestStreamStartPayloadCarriesSpeaker(t *testing.T) {
	payload := streamStartPayload(ai.StreamEvent{
		StreamStart: &ai.StreamStartData{MessageID: 7, SpeakerID: "member-1"},
	})
	assert.Equal(t, map[string]any{"message_id": int64(7), "agent_id": "member-1"}, payload)

	empty := streamStartPayload(ai.StreamEvent{
		StreamStart: &ai.StreamStartData{MessageID: 7},
	})
	_, hasKey := empty.(map[string]any)["agent_id"]
	assert.False(t, hasKey, "agent_id must be omitted when SpeakerID is empty")
}

// TestQueueAddedPayload covers the enqueue announcement: it carries the queue
// panel data and, when present, the sender id so the sending device skips its
// own echo. The payload IS the QueueAddedData struct (its JSON tags are the
// wire shape), so a field added to it travels without touching this builder.
func TestQueueAddedPayload(t *testing.T) {
	assert.Nil(t, queueAddedPayload(ai.StreamEvent{}))

	payload := queueAddedPayload(ai.StreamEvent{
		QueueAdded: &ai.QueueAddedData{
			QueueID:        "q-1",
			Text:           "hello",
			SenderClientID: "client-a",
			Source:         "scheduled",
		},
	})
	m := wirePayload(t, payload)
	assert.Equal(t, "q-1", m["queueId"])
	assert.Equal(t, "hello", m["text"])
	assert.Equal(t, "client-a", m["senderClientId"])
	assert.Equal(t, "scheduled", m["source"], "the source tag must reach the queue panel")
}

// --- subscribe-time live-run recovery ---
//
// These guard the "subscribed mid-flight" path. They are NOT redundant with the
// history reload: the frontend buffers content/thinking/tool events that arrive
// with no streaming placeholder and drains that buffer ONLY on stream_start,
// which is emitted once at turn start. A client that subscribes afterwards
// therefore needs this re-emit or its buffered events never land.

func TestStreamHub_EmitLiveRunState_QuestionBeforeStreamStart(t *testing.T) {
	mgr, hub := newTestStreamHub()

	var writeMu sync.Mutex
	sub := mgr.Subscribe(nil, &writeMu, "client-late", "")
	hub.Subscribe("client-late", "session-live")

	hub.SetStreamStateLookupFunc(func(sessionID string) []LiveStreamState {
		return []LiveStreamState{{MessageID: 51660, Question: &ai.UserMessageData{MessageID: 51659, Content: "hello from dingtalk"}}}
	})

	hub.EmitLiveRunStateToClient("client-late", "session-live")

	buffered := sub.GetBufferedEvents()
	require.Len(t, buffered, 2, "expected the question and the stream_start")

	first, ok := buffered[0].Data.(ChatStreamData)
	require.True(t, ok)
	assert.Equal(t, "user_message", first.EventType,
		"the question must be emitted BEFORE stream_start, or the reply has no bubble to sit under")
	firstPayload := wirePayload(t, first.Payload)
	assert.EqualValues(t, 51659, firstPayload["messageId"])
	assert.Equal(t, "hello from dingtalk", firstPayload["content"])

	second, ok := buffered[1].Data.(ChatStreamData)
	require.True(t, ok)
	assert.Equal(t, "stream_start", second.EventType)
	secondPayload := second.Payload.(map[string]any)
	assert.Equal(t, int64(51660), secondPayload["message_id"])
}

// Subscribe-time recovery events render an existing run/state for a client
// that just subscribed. They are NOT part of the producing turn's continuous
// stream, so they must carry no stream_seq: stamping them with a fabricated
// number makes the client compare that number with the live turn's last one,
// wrongly detect a huge hole, and silently refetch the whole history on every
// window switch / reconnect.
func TestStreamHub_RecoveryEventsCarryNoStreamSeq(t *testing.T) {
	mgr, hub := newTestStreamHub()

	var writeMu sync.Mutex
	sub := mgr.Subscribe(nil, &writeMu, "client-recovery", "")
	hub.Subscribe("client-recovery", "session-recovery")

	// A cached ACP state event (mode/usage/...) emitted on subscribe.
	hub.emitStateEvent("client-recovery", "session-recovery", "usage_update", map[string]any{"tokens": 1})

	// The live-run recovery: question bubble, then stream_start.
	hub.SetStreamStateLookupFunc(func(string) []LiveStreamState {
		return []LiveStreamState{{
			MessageID: 51660,
			Question:  &ai.UserMessageData{MessageID: 51659, Content: "hello"},
		}}
	})
	hub.EmitLiveRunStateToClient("client-recovery", "session-recovery")

	buffered := sub.GetBufferedEvents()
	require.Len(t, buffered, 3, "expected state event + question + stream_start")
	for i, ev := range buffered {
		data, ok := ev.Data.(ChatStreamData)
		require.True(t, ok)
		assert.Zero(t, data.StreamSeq,
			"recovery event %d (%s) must not carry a live-stream seq", i, data.EventType)
	}
}

// TestStreamHub_EmitLiveRunState_NoQuestion covers a run with no preceding user
// row (some scheduled runs): nothing to anchor to, so only stream_start is
// emitted (and no error).
func TestStreamHub_EmitLiveRunState_NoQuestion(t *testing.T) {
	mgr, hub := newTestStreamHub()

	var writeMu sync.Mutex
	sub := mgr.Subscribe(nil, &writeMu, "client-sched", "")
	hub.Subscribe("client-sched", "session-sched")

	hub.SetStreamStateLookupFunc(func(string) []LiveStreamState {
		return []LiveStreamState{{MessageID: 99}}
	})

	hub.EmitLiveRunStateToClient("client-sched", "session-sched")

	buffered := sub.GetBufferedEvents()
	require.Len(t, buffered, 1, "only stream_start when there is no question")
	data := buffered[0].Data.(ChatStreamData)
	assert.Equal(t, "stream_start", data.EventType)
}

// TestStreamHub_EmitLiveRunState_NothingStreaming verifies the idle case emits
// nothing at all (the caller also guards on IsSessionRunning).
func TestStreamHub_EmitLiveRunState_NothingStreaming(t *testing.T) {
	mgr, hub := newTestStreamHub()

	var writeMu sync.Mutex
	sub := mgr.Subscribe(nil, &writeMu, "client-idle", "")
	hub.Subscribe("client-idle", "session-idle")

	hub.SetStreamStateLookupFunc(func(string) []LiveStreamState { return nil })

	hub.EmitLiveRunStateToClient("client-idle", "session-idle")

	assert.Empty(t, sub.GetBufferedEvents(), "nothing streaming → nothing to re-emit")
}

// TestStreamHub_EmitLiveRunState_CarriesSpeaker guards the group-chat
// switch-away-and-back path: the subscribe-time recovery re-emits stream_start,
// and a group turn's speaker (member row id) must ride along. Without it the
// placeholder a returning client creates is speakerless and the speaker header
// stays missing for the rest of the turn (the reported defect).
func TestStreamHub_EmitLiveRunState_CarriesSpeaker(t *testing.T) {
	mgr, hub := newTestStreamHub()

	var writeMu sync.Mutex
	sub := mgr.Subscribe(nil, &writeMu, "client-group", "")
	hub.Subscribe("client-group", "session-group")

	hub.SetStreamStateLookupFunc(func(string) []LiveStreamState {
		return []LiveStreamState{{MessageID: 700, Question: &ai.UserMessageData{MessageID: 699, Content: "question"}, SpeakerID: "member-row-1"}}
	})

	hub.EmitLiveRunStateToClient("client-group", "session-group")

	buffered := sub.GetBufferedEvents()
	require.Len(t, buffered, 2)
	streamStart := buffered[1].Data.(ChatStreamData)
	assert.Equal(t, "stream_start", streamStart.EventType)
	payload := streamStart.Payload.(map[string]any)
	assert.Equal(t, int64(700), payload["message_id"])
	assert.Equal(t, "member-row-1", payload["agent_id"],
		"the re-emitted stream_start must carry the group speaker")
}

// TestStreamHub_EmitLiveRunState_NoSpeakerOmitsKey verifies the key is absent
// for ordinary single-agent turns, so the payload shape is unchanged for them.
func TestStreamHub_EmitLiveRunState_NoSpeakerOmitsKey(t *testing.T) {
	mgr, hub := newTestStreamHub()

	var writeMu sync.Mutex
	sub := mgr.Subscribe(nil, &writeMu, "client-solo", "")
	hub.Subscribe("client-solo", "session-solo")

	hub.SetStreamStateLookupFunc(func(string) []LiveStreamState {
		return []LiveStreamState{{MessageID: 701, Question: &ai.UserMessageData{MessageID: 700, Content: "question"}}}
	})

	hub.EmitLiveRunStateToClient("client-solo", "session-solo")

	buffered := sub.GetBufferedEvents()
	require.Len(t, buffered, 2)
	payload := buffered[1].Data.(ChatStreamData).Payload.(map[string]any)
	_, has := payload["agent_id"]
	assert.False(t, has, "an empty speaker must omit the key entirely")
}

// TestStreamHub_EmitLiveRunState_CarriesQuestionFiles pins the recovery
// user_message's ATTACHMENTS.
//
// The recovery payload is the only thing a late subscriber gets for the
// question bubble: a client that was on another session when a turn started
// never receives the live user_message (the hub drops it with
// reason=no_subscribers — see the 2026-11-02 log for a real occurrence). That
// payload used to be hand-built with messageId+content only, so a message
// QUEUED with an image rendered as text with no attachment card at all, and
// nothing repaired it afterwards: the frontend's rebuildFromDb keeps the
// _remote bubble instead of the DB row. Direct sends were immune because their
// optimistic bubble already carried the files and won the id dedupe.
func TestStreamHub_EmitLiveRunState_CarriesQuestionFiles(t *testing.T) {
	mgr, hub := newTestStreamHub()

	var writeMu sync.Mutex
	sub := mgr.Subscribe(nil, &writeMu, "client-files", "")
	hub.Subscribe("client-files", "session-files")

	files := []model.FileEntry{{Path: "/proj/.clawbench/uploads/image_25.png"}}
	hub.SetStreamStateLookupFunc(func(string) []LiveStreamState {
		return []LiveStreamState{{
			MessageID: 51660,
			Question: &ai.UserMessageData{
				MessageID: 51659,
				Content:   "这个显示异常",
				Files:     files,
			},
		}}
	})

	hub.EmitLiveRunStateToClient("client-files", "session-files")

	buffered := sub.GetBufferedEvents()
	require.Len(t, buffered, 2)

	question := buffered[0].Data.(ChatStreamData)
	require.Equal(t, "user_message", question.EventType)
	payload := wirePayload(t, question.Payload)
	assert.EqualValues(t, 51659, payload["messageId"])
	assert.Equal(t, "这个显示异常", payload["content"])
	gotFiles, _ := payload["files"].([]any)
	require.Len(t, gotFiles, 1,
		"the recovery user_message must carry the question's attachments, or a queued image message loses them for good")
	assert.Equal(t, "/proj/.clawbench/uploads/image_25.png", gotFiles[0].(map[string]any)["path"])
}

// TestStreamHub_EmitLiveRunState_CarriesQuestionFields is the recovery half of
// the drift guard: the subscribe-time copy must carry every field the live
// broadcast would have (source, speakerId, sessionId, injected), because the
// question bubble a late subscriber sees comes ONLY from this payload.
func TestStreamHub_EmitLiveRunState_CarriesQuestionFields(t *testing.T) {
	mgr, hub := newTestStreamHub()

	var writeMu sync.Mutex
	sub := mgr.Subscribe(nil, &writeMu, "client-fields", "")
	hub.Subscribe("client-fields", "session-fields")

	hub.SetStreamStateLookupFunc(func(string) []LiveStreamState {
		return []LiveStreamState{{
			MessageID: 900,
			Question: &ai.UserMessageData{
				MessageID: 899,
				Content:   "这一步的提示词",
				Source:    "workflow_prompt",
				SpeakerID: "node-sess-1",
				SessionID: "node-sess-1",
				Injected:  true,
			},
		}}
	})

	hub.EmitLiveRunStateToClient("client-fields", "session-fields")

	question := sub.GetBufferedEvents()[0].Data.(ChatStreamData)
	require.Equal(t, "user_message", question.EventType)
	payload := wirePayload(t, question.Payload)
	assert.Equal(t, "workflow_prompt", payload["source"],
		"the recovered question must keep its source tag, or it renders as a plain user bubble")
	assert.Equal(t, "node-sess-1", payload["speakerId"])
	assert.Equal(t, "node-sess-1", payload["sessionId"])
	assert.Equal(t, true, payload["injected"])
}

// TestStreamHub_EmitLiveRunState_NoQuestionFilesOmitsKey keeps the payload shape
// unchanged for the overwhelming majority of turns (no attachments): an empty
// `files` array would make the frontend render an empty attachment strip.
func TestStreamHub_EmitLiveRunState_NoQuestionFilesOmitsKey(t *testing.T) {
	mgr, hub := newTestStreamHub()

	var writeMu sync.Mutex
	sub := mgr.Subscribe(nil, &writeMu, "client-plain", "")
	hub.Subscribe("client-plain", "session-plain")

	hub.SetStreamStateLookupFunc(func(string) []LiveStreamState {
		return []LiveStreamState{{MessageID: 10, Question: &ai.UserMessageData{MessageID: 9, Content: "plain question"}}}
	})

	hub.EmitLiveRunStateToClient("client-plain", "session-plain")

	payload := wirePayload(t, sub.GetBufferedEvents()[0].Data.(ChatStreamData).Payload)
	_, has := payload["files"]
	assert.False(t, has, "an attachment-less question must omit the key entirely")
}

func TestSimpleTextPayload_CarriesThinkID(t *testing.T) {
	// A thinking event carries the block's identity so the client can key the
	// block from the moment it appears, instead of inferring it from a later DB
	// snapshot (which mispaired blocks when the two sides disagreed on order).
	payload, ok := simpleTextPayload(ai.StreamEvent{
		Type: "thinking", Content: "reasoning", ThinkID: "th_abc123",
	}).(map[string]string)
	require.True(t, ok)
	assert.Equal(t, "reasoning", payload["text"])
	assert.Equal(t, "th_abc123", payload["think_id"])
}

func TestSimpleTextPayload_OmitsEmptyThinkID(t *testing.T) {
	// A thinking event from a backend that does not assign ids must not emit an
	// empty think_id — the client treats "absent" as "infer it later", and an
	// empty string would look like a real (and shared) identity.
	payload, ok := simpleTextPayload(ai.StreamEvent{
		Type: "thinking", Content: "reasoning",
	}).(map[string]string)
	require.True(t, ok)
	assert.NotContains(t, payload, "think_id")

	// Non-thinking events never carry it, even if the field were set.
	payload, ok = simpleTextPayload(ai.StreamEvent{
		Type: "content", Content: "text", ThinkID: "th_abc123",
	}).(map[string]string)
	require.True(t, ok)
	assert.Equal(t, "text", payload["content"])
	assert.NotContains(t, payload, "think_id")
}

// Agent Team attribution rides on every payload builder, not just content:
// thinking, tool_use and tool_result each need member_name/member_color so the
// frontend can color the right member card even when the parent link is
// resolved separately. Missing one silently drops attribution for that stream.
func TestStreamEventToPayload_MemberAttributionOnEveryBuilder(t *testing.T) {
	member := func() ai.StreamEvent {
		return ai.StreamEvent{MemberName: "probe-alpha", MemberColor: "blue"}
	}

	t.Run("thinking_done", func(t *testing.T) {
		e := member()
		e.Type = "thinking_done"
		e.ParentToolCallID = "call_agent"
		m, ok := StreamEventToPayload(e).(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "probe-alpha", m["member_name"])
		assert.Equal(t, "blue", m["member_color"])
	})

	t.Run("thinking", func(t *testing.T) {
		e := member()
		e.Type = "thinking"
		e.Content = "reasoning"
		m, ok := StreamEventToPayload(e).(map[string]string)
		require.True(t, ok)
		assert.Equal(t, "probe-alpha", m["member_name"])
		assert.Equal(t, "blue", m["member_color"])
	})

	t.Run("tool_use", func(t *testing.T) {
		e := member()
		e.Type = "tool_use"
		e.Tool = &ai.ToolCall{Name: "Read", ID: "t1"}
		m, ok := StreamEventToPayload(e).(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "probe-alpha", m["member_name"])
		assert.Equal(t, "blue", m["member_color"])
	})

	t.Run("tool_result", func(t *testing.T) {
		e := member()
		e.Type = "tool_result"
		e.Tool = &ai.ToolCall{Name: "Read", ID: "t1"}
		m, ok := StreamEventToPayload(e).(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "probe-alpha", m["member_name"])
		assert.Equal(t, "blue", m["member_color"])
	})
}

// An empty member field must stay absent rather than serialize as "" — the
// frontend distinguishes "unattributed" (no key) from a real empty name, and an
// empty color would override the fallback palette.
func TestStreamEventToPayload_OmitsEmptyMemberAttribution(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{Type: "content", Content: "hi"})
	m, ok := payload.(map[string]string)
	require.True(t, ok)
	assert.NotContains(t, m, "member_name")
	assert.NotContains(t, m, "member_color")

	payload = StreamEventToPayload(ai.StreamEvent{Type: "tool_use", Tool: &ai.ToolCall{Name: "Read", ID: "t1"}})
	tm, ok := payload.(map[string]any)
	require.True(t, ok)
	assert.NotContains(t, tm, "member_name")
	assert.NotContains(t, tm, "member_color")
}

// A retry_notice must reach clients: StreamEventToPayload returning nil makes
// Emit drop the event silently, which is exactly the 85-second blank spinner
// this notice exists to remove.
func TestStreamEventToPayload_RetryNotice(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{
		Type: "retry_notice",
		RetryNotice: &ai.RetryNoticeData{
			Attempt:    3,
			Message:    "Rate limit exceeded",
			HTTPStatus: 429,
		},
	})
	m, ok := payload.(map[string]any)
	assert.True(t, ok, "payload must be a map, got %T", payload)
	assert.Equal(t, 3, m["attempt"])
	assert.Equal(t, "Rate limit exceeded", m["message"])
	assert.Equal(t, 429, m["http_status"])
}

// The payload must exist even when the backend reports no detail — a nil pointer
// boxed in `any` would make Emit send `null` instead of skipping.
func TestStreamEventToPayload_RetryNoticeWithoutDetail(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{Type: "retry_notice", RetryNotice: &ai.RetryNoticeData{}})
	m, ok := payload.(map[string]any)
	assert.True(t, ok, "payload must be a map, got %T", payload)
	assert.Empty(t, m)
}

// A manual queue reorder carries the WHOLE order. Clients replace their local
// order wholesale, so a dropped frame cannot leave two devices disagreeing
// about which message runs next.
func TestStreamEventToPayload_QueueReordered(t *testing.T) {
	payload := StreamEventToPayload(ai.StreamEvent{
		Type: "queue_reordered",
		QueueReordered: &ai.QueueReorderedData{
			SessionID: "s1",
			QueueIDs:  []string{"q3", "q1", "q2"},
		},
	})
	m, ok := payload.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "s1", m["sessionId"])
	assert.Equal(t, []string{"q3", "q1", "q2"}, m["queueIds"])
}

// A missing payload must yield nil (Emit skips the frame) rather than a
// `{"queueIds":null}` frame the client would apply as an empty order.
func TestStreamEventToPayload_QueueReorderedNilPayload(t *testing.T) {
	assert.Nil(t, StreamEventToPayload(ai.StreamEvent{Type: "queue_reordered"}))
}
