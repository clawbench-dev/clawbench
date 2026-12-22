package ai

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	acp "github.com/coder/acp-go-sdk"

	"clawbench/internal/ai/acptest"
	"clawbench/internal/model"
)

// --- PermissionKey tests ---

func TestPermissionKey(t *testing.T) {
	assert.Equal(t, "sess1:tc1", PermissionKey("sess1", "tc1"))
	assert.Equal(t, ":tc1", PermissionKey("", "tc1"))
	assert.Equal(t, "sess1:", PermissionKey("sess1", ""))
	assert.Equal(t, ":", PermissionKey("", ""))
}

// --- NewClawBenchACPClient tests ---

func TestNewClawBenchACPClient(t *testing.T) {
	c := NewClawBenchACPClient()
	require.NotNil(t, c)
	assert.NotNil(t, c.sessionRoutes)
	assert.Nil(t, c.commands)
	assert.Nil(t, c.poolEntry)
}

// --- RegisterSession / UnregisterSession tests ---

func TestClawBenchACPClient_RegisterUnregisterSession(t *testing.T) {
	c := NewClawBenchACPClient()
	ch := make(chan<- StreamEvent, 10)

	c.RegisterSession("sess-1", ch)

	c.mu.Lock()
	_, ok := c.sessionRoutes["sess-1"]
	c.mu.Unlock()
	assert.True(t, ok, "session should be registered")

	c.UnregisterSession("sess-1")

	c.mu.Lock()
	_, ok = c.sessionRoutes["sess-1"]
	c.mu.Unlock()
	assert.False(t, ok, "session should be unregistered")
}

func TestClawBenchACPClient_UnregisterSession_NoPanicOnMissing(t *testing.T) {
	c := NewClawBenchACPClient()
	// Unregistering a session that was never registered should not panic
	assert.NotPanics(t, func() {
		c.UnregisterSession("nonexistent")
	})
}

func TestClawBenchACPClient_RegisterSession_Overwrite(t *testing.T) {
	c := NewClawBenchACPClient()
	ch1 := make(chan<- StreamEvent, 10)
	ch2 := make(chan<- StreamEvent, 10)

	c.RegisterSession("sess-1", ch1)
	c.RegisterSession("sess-1", ch2) // overwrite

	c.mu.Lock()
	route := c.sessionRoutes["sess-1"]
	c.mu.Unlock()
	assert.Equal(t, ch2, route)
}

// --- SessionUpdate routing tests ---

func TestClawBenchACPClient_SessionUpdate_RoutesToCorrectSession(t *testing.T) {
	conn := &ACPConn{clawbenchSID: "sess-1"}
	c := NewClawBenchACPClient()
	c.connRef = conn
	ch1 := make(chan StreamEvent, 10)
	ch2 := make(chan StreamEvent, 10)

	c.RegisterSession("sess-1", ch1)
	c.RegisterSession("sess-2", ch2)

	ctx := context.Background()
	notif := acp.SessionNotification{
		SessionId: acp.SessionId("sess-1"),
		Update: acp.SessionUpdate{
			AgentMessageChunk: &acp.SessionUpdateAgentMessageChunk{
				Content: acp.ContentBlock{
					Text: &acp.ContentBlockText{Text: "hello sess-1"},
				},
			},
		},
	}

	err := c.SessionUpdate(ctx, notif)
	assert.NoError(t, err)

	// sess-1 should receive the event (thinking_done + content = 2 events)
	events := drainACPEvents(ch1, 2)
	assert.Equal(t, "thinking_done", events[0].Type)
	assert.Equal(t, "content", events[1].Type)
	assert.Equal(t, "hello sess-1", events[1].Content)

	// sess-2 should not receive anything
	assertNoMoreACPEvents(ch2, t)
}

func TestClawBenchACPClient_SessionUpdate_UnregisteredSession_DropsSilently(t *testing.T) {
	c := NewClawBenchACPClient()

	ctx := context.Background()
	notif := acp.SessionNotification{
		SessionId: acp.SessionId("unknown-sess"),
		Update: acp.SessionUpdate{
			AgentMessageChunk: &acp.SessionUpdateAgentMessageChunk{
				Content: acp.ContentBlock{
					Text: &acp.ContentBlockText{Text: "dropped"},
				},
			},
		},
	}

	err := c.SessionUpdate(ctx, notif)
	assert.NoError(t, err) // no error, just silently dropped
}

func TestClawBenchACPClient_SessionUpdate_TouchesConnRefForUnregisteredSession(t *testing.T) {
	// Even for an unregistered session (async workflow after Prompt returns),
	// SessionUpdate must record connection activity so the idle sweep does not
	// close the connection while the workflow is still streaming events.
	agent := &model.Agent{ID: "test-async-agent", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-async")

	c := NewClawBenchACPClient()
	c.connRef = conn

	// Set lastUsed to an old time to verify TouchSessionUpdate advances it
	old := time.Now().Add(-10 * time.Minute)
	conn.mu.Lock()
	conn.lastUsed = old
	conn.mu.Unlock()

	ctx := context.Background()
	notif := acp.SessionNotification{
		SessionId: acp.SessionId("unknown-sess"),
		Update: acp.SessionUpdate{
			AgentMessageChunk: &acp.SessionUpdateAgentMessageChunk{
				Content: acp.ContentBlock{
					Text: &acp.ContentBlockText{Text: "async progress"},
				},
			},
		},
	}

	err := c.SessionUpdate(ctx, notif)
	assert.NoError(t, err)

	// The connection's lastActivityNano must be newer than the old lastUsed,
	// proving TouchSessionUpdate was invoked for the unregistered session.
	activity := conn.lastActivityNano()
	assert.True(t, activity > old.UnixNano(),
		"SessionUpdate should record activity on connRef for unregistered sessions")
}

func TestClawBenchACPClient_SessionUpdate_CachesCommands(t *testing.T) {
	c := NewClawBenchACPClient()
	ch := make(chan StreamEvent, 10)
	c.RegisterSession("sess-1", ch)

	ctx := context.Background()
	notif := acp.SessionNotification{
		SessionId: acp.SessionId("sess-1"),
		Update: acp.SessionUpdate{
			AvailableCommandsUpdate: &acp.SessionAvailableCommandsUpdate{
				AvailableCommands: []acp.AvailableCommand{
					{Name: "/compact", Description: "Compact history"},
					{Name: "/ask", Description: "Ask question"},
				},
			},
		},
	}

	err := c.SessionUpdate(ctx, notif)
	assert.NoError(t, err)

	// Commands should be cached
	cmds := c.GetCommands()
	require.Len(t, cmds, 2)
	assert.Equal(t, "/compact", cmds[0].Name)
	assert.Equal(t, "/ask", cmds[1].Name)
}

func TestClawBenchACPClient_SessionUpdate_UnregisteredSession_StillCachesCommands(t *testing.T) {
	c := NewClawBenchACPClient()

	ctx := context.Background()
	notif := acp.SessionNotification{
		SessionId: acp.SessionId("unknown-sess"),
		Update: acp.SessionUpdate{
			AvailableCommandsUpdate: &acp.SessionAvailableCommandsUpdate{
				AvailableCommands: []acp.AvailableCommand{
					{Name: "/compact", Description: "Compact history"},
				},
			},
		},
	}

	err := c.SessionUpdate(ctx, notif)
	assert.NoError(t, err)

	// Commands cached even for unregistered sessions
	cmds := c.GetCommands()
	require.Len(t, cmds, 1)
	assert.Equal(t, "/compact", cmds[0].Name)
}

// --- Command caching tests ---

func TestClawBenchACPClient_SetGetCommands(t *testing.T) {
	c := NewClawBenchACPClient()

	// Initially nil/empty
	assert.Nil(t, c.GetCommands())

	cmds := []acp.AvailableCommand{
		{Name: "/compact", Description: "Compact"},
		{Name: "/ask", Description: "Ask"},
	}
	c.SetCommands(cmds)

	result := c.GetCommands()
	require.Len(t, result, 2)
	assert.Equal(t, "/compact", result[0].Name)
	assert.Equal(t, "/ask", result[1].Name)
}

func TestClawBenchACPClient_SetCommands_OverwritesPrevious(t *testing.T) {
	c := NewClawBenchACPClient()

	c.SetCommands([]acp.AvailableCommand{{Name: "/old"}})
	c.SetCommands([]acp.AvailableCommand{{Name: "/new"}})

	cmds := c.GetCommands()
	require.Len(t, cmds, 1)
	assert.Equal(t, "/new", cmds[0].Name)
}

func TestClawBenchACPClient_SetCommands_NilPoolEntry_NoPanic(t *testing.T) {
	c := NewClawBenchACPClient()
	assert.Nil(t, c.poolEntry)

	// SetCommands with nil poolEntry should not panic (debouncePersistACPState not called)
	assert.NotPanics(t, func() {
		c.SetCommands([]acp.AvailableCommand{{Name: "/test"}})
	})
}

func TestClawBenchACPClient_GetCommandsAsInfo(t *testing.T) {
	c := NewClawBenchACPClient()

	c.SetCommands([]acp.AvailableCommand{
		{Name: "/compact", Description: "Compact history"},
		{Name: "/ask", Description: "Ask question", Input: &acp.AvailableCommandInput{
			Unstructured: &acp.UnstructuredCommandInput{Hint: "your question"},
		}},
	})

	info := c.GetCommandsAsInfo()
	require.Len(t, info, 2)
	assert.Equal(t, "/compact", info[0].Name)
	assert.Equal(t, "Compact history", info[0].Description)
	assert.Equal(t, "", info[0].InputHint)

	assert.Equal(t, "/ask", info[1].Name)
	assert.Equal(t, "Ask question", info[1].Description)
	assert.Equal(t, "your question", info[1].InputHint)
}

func TestClawBenchACPClient_GetCommandsAsInfo_Empty(t *testing.T) {
	c := NewClawBenchACPClient()
	info := c.GetCommandsAsInfo()
	assert.Empty(t, info)
}

// --- MergeCommandsFromScan + SessionUpdate merge tests (issue #383) ---

func TestClawBenchACPClient_MergeCommandsFromScan_EmptyClient(t *testing.T) {
	c := NewClawBenchACPClient()

	pluginCmds := []AvailableCommandInfo{
		{Name: "brainstorm", Description: "Brainstorm ideas"},
		{Name: "execute-plan", Description: "Execute plan"},
	}
	c.MergeCommandsFromScan(pluginCmds)

	cmds := c.GetCommands()
	require.Len(t, cmds, 2)
	assert.Equal(t, "brainstorm", cmds[0].Name)
	assert.Equal(t, "execute-plan", cmds[1].Name)
}

func TestClawBenchACPClient_MergeCommandsFromScan_ACPWins(t *testing.T) {
	c := NewClawBenchACPClient()

	// Set existing ACP commands
	c.SetCommands([]acp.AvailableCommand{
		{Name: "compact", Description: "ACP compact"},
		{Name: "brainstorm", Description: "ACP brainstorm", Input: &acp.AvailableCommandInput{
			Unstructured: &acp.UnstructuredCommandInput{Hint: "topic"},
		}},
	})

	// Merge plugin commands — "brainstorm" already exists in ACP, so ACP version wins
	pluginCmds := []AvailableCommandInfo{
		{Name: "brainstorm", Description: "Plugin brainstorm"},
		{Name: "execute-plan", Description: "Execute plan"},
	}
	c.MergeCommandsFromScan(pluginCmds)

	cmds := c.GetCommands()
	require.Len(t, cmds, 3)
	assert.Equal(t, "compact", cmds[0].Name)
	assert.Equal(t, "ACP brainstorm", cmds[1].Description) // ACP version preserved
	assert.Equal(t, "topic", cmds[1].Input.Unstructured.Hint)
	assert.Equal(t, "execute-plan", cmds[2].Name)
}

func TestClawBenchACPClient_MergeCommandsFromScan_EmptyInput(t *testing.T) {
	c := NewClawBenchACPClient()
	c.MergeCommandsFromScan(nil) // should not panic
	assert.Nil(t, c.GetCommands())
}

func TestClawBenchACPClient_MergeCommandsFromScan_SlashInconsistencyDedupes(t *testing.T) {
	c := NewClawBenchACPClient()

	// ACP cache: slashless "mmx-cli" (CodeBuddy strips the slash on skills) and
	// a slash-prefixed "/compact" (some agents report built-ins with the slash).
	c.SetCommands([]acp.AvailableCommand{
		{Name: "mmx-cli", Description: "ACP mmx-cli"},
		{Name: "/compact", Description: "ACP compact"},
	})

	// Pre-scanned plugin/skill names may carry a leading slash that only differs
	// cosmetically from the ACP entry — they must be treated as the same command.
	pluginCmds := []AvailableCommandInfo{
		{Name: "/mmx-cli", Description: "Pre-scanned mmx-cli"},
		{Name: "buddy-sings", Description: "Pre-scanned buddy-sings"},
	}
	c.MergeCommandsFromScan(pluginCmds)

	cmds := c.GetCommands()
	require.Len(t, cmds, 3)
	assert.Equal(t, "mmx-cli", cmds[0].Name)
	assert.Equal(t, "/compact", cmds[1].Name)    // preserved as reported
	assert.Equal(t, "buddy-sings", cmds[2].Name) // new command added, original Name kept
}

func TestClawBenchACPClient_SessionUpdate_MergesWithPreScanned(t *testing.T) {
	c := NewClawBenchACPClient()
	ch := make(chan StreamEvent, 10)
	c.RegisterSession("sess-1", ch)

	// Pre-scan adds plugin commands
	pluginCmds := []AvailableCommandInfo{
		{Name: "brainstorm", Description: "Brainstorm ideas"},
		{Name: "execute-plan", Description: "Execute plan"},
	}
	c.MergeCommandsFromScan(pluginCmds)

	// First ACP update (built-in only, no plugin commands yet)
	ctx := context.Background()
	notif := acp.SessionNotification{
		SessionId: acp.SessionId("sess-1"),
		Update: acp.SessionUpdate{
			AvailableCommandsUpdate: &acp.SessionAvailableCommandsUpdate{
				AvailableCommands: []acp.AvailableCommand{
					{Name: "compact", Description: "Compact history"},
				},
			},
		},
	}
	err := c.SessionUpdate(ctx, notif)
	assert.NoError(t, err)

	// Pre-scanned commands should NOT be lost — merge preserves them
	cmds := c.GetCommands()
	require.Len(t, cmds, 3)
	assert.Equal(t, "compact", cmds[0].Name)
	assert.Equal(t, "brainstorm", cmds[1].Name)
	assert.Equal(t, "execute-plan", cmds[2].Name)

	// Drain the event from channel
	<-ch
}

// --- Permission request/respond flow tests ---

func TestClawBenchACPClient_RequestPermission_NoOptions_AutoCancel(t *testing.T) {
	c := NewClawBenchACPClient()
	ch := make(chan StreamEvent, 10)
	c.RegisterSession("sess-1", ch)

	ctx := context.Background()
	req := acp.RequestPermissionRequest{
		SessionId: acp.SessionId("sess-1"),
		Options:   []acp.PermissionOption{}, // empty options
	}

	resp, err := c.RequestPermission(ctx, req)
	assert.NoError(t, err)
	assert.NotNil(t, resp.Outcome.Cancelled)
}

func TestClawBenchACPClient_RequestPermission_NoRoute_AutoCancel(t *testing.T) {
	c := NewClawBenchACPClient()
	// No session registered for "sess-1"

	ctx := context.Background()
	title := "Read"
	req := acp.RequestPermissionRequest{
		SessionId: acp.SessionId("sess-1"),
		ToolCall: acp.ToolCallUpdate{
			ToolCallId: acp.ToolCallId("tc-1"),
			Title:      acptest.Patch(title),
			Kind:       acptest.Patch([]acp.ToolKind{acp.ToolKindRead}[0]),
		},
		Options: []acp.PermissionOption{
			{Name: "Allow once", Kind: acp.PermissionOptionKindAllowOnce, OptionId: "allow-once"},
		},
	}

	resp, err := c.RequestPermission(ctx, req)
	assert.NoError(t, err)
	assert.NotNil(t, resp.Outcome.Cancelled)
}

func TestFirstAllowOptionID(t *testing.T) {
	cases := []struct {
		name    string
		options []acp.PermissionOption
		want    acp.PermissionOptionId
	}{
		{
			name:    "no options",
			options: nil,
			want:    "",
		},
		{
			name: "only reject",
			options: []acp.PermissionOption{
				{Name: "Reject", Kind: acp.PermissionOptionKindRejectOnce, OptionId: "reject"},
				{Name: "Reject always", Kind: acp.PermissionOptionKindRejectAlways, OptionId: "reject-always"},
			},
			want: "",
		},
		{
			name: "allow once after reject",
			options: []acp.PermissionOption{
				{Name: "Reject", Kind: acp.PermissionOptionKindRejectOnce, OptionId: "reject"},
				{Name: "Allow once", Kind: acp.PermissionOptionKindAllowOnce, OptionId: "allow-once"},
			},
			want: "allow-once",
		},
		{
			name: "allow always is eligible",
			options: []acp.PermissionOption{
				{Name: "Allow always", Kind: acp.PermissionOptionKindAllowAlways, OptionId: "allow-always"},
			},
			want: "allow-always",
		},
		{
			// The agent's option order wins; there is no preference for
			// allow_once over allow_always. Pinned so a future change to that
			// rule is deliberate.
			name: "first allow wins",
			options: []acp.PermissionOption{
				{Name: "Allow always", Kind: acp.PermissionOptionKindAllowAlways, OptionId: "allow-always"},
				{Name: "Allow once", Kind: acp.PermissionOptionKindAllowOnce, OptionId: "allow-once"},
			},
			want: "allow-always",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, firstAllowOptionID(tc.options))
		})
	}
}

// --- Tool-input fallback for permission requests ---

func TestClawBenchACPClient_ToolInputCache_NotClobberedByEmptyUpdate(t *testing.T) {
	c := NewClawBenchACPClient()
	ch := make(chan StreamEvent, 10)
	c.RegisterSession("sess-1", ch)

	err := c.SessionUpdate(context.Background(), acp.SessionNotification{
		SessionId: acp.SessionId("sess-1"),
		Update: acp.SessionUpdate{
			ToolCall: &acp.SessionUpdateToolCall{
				ToolCallId: acp.ToolCallId("tc-3"),
				Title:      "Run ls",
				Kind:       acp.ToolKindExecute,
				RawInput:   acptest.Raw(map[string]any{"command": "ls"}),
			},
		},
	})
	require.NoError(t, err)
	drainAllACPEvents(ch)

	// Status-only update with no rawInput.
	err = c.SessionUpdate(context.Background(), acp.SessionNotification{
		SessionId: acp.SessionId("sess-1"),
		Update: acp.SessionUpdate{
			ToolCallUpdate: &acp.SessionToolCallUpdate{
				ToolCallId: acp.ToolCallId("tc-3"),
				Status:     acptest.Patch(acp.ToolCallStatusInProgress),
			},
		},
	})
	require.NoError(t, err)

	assert.Equal(t, `{"command":"ls"}`, c.cachedToolInput("sess-1", "tc-3"))
}

func TestClawBenchACPClient_ToolInputCache_SkipsOversizedInput(t *testing.T) {
	c := NewClawBenchACPClient()
	ch := make(chan StreamEvent, 10)
	c.RegisterSession("sess-1", ch)

	err := c.SessionUpdate(context.Background(), acp.SessionNotification{
		SessionId: acp.SessionId("sess-1"),
		Update: acp.SessionUpdate{
			ToolCall: &acp.SessionUpdateToolCall{
				ToolCallId: acp.ToolCallId("tc-big"),
				Title:      "Write",
				Kind:       acp.ToolKindEdit,
				RawInput: acptest.Raw(map[string]any{
					"file_path": "/project/big.go",
					"content":   strings.Repeat("x", maxCachedToolInputBytes+1),
				}),
			},
		},
	})
	require.NoError(t, err)

	assert.Empty(t, c.cachedToolInput("sess-1", "tc-big"),
		"input larger than the cap must not be cached")
}

// The cache is reset per turn: a new RegisterSession drops entries from the
// previous turn so a long-lived connection does not accumulate them.
// Two sessions on one pooled connection share a backend merger but must keep
// per-session merge state: a delta arriving under session B with the same
// toolCallId must not be merged into session A's result.
func TestClawBenchACPClient_ToolOutputMergerIsPerSession(t *testing.T) {
	restore := LookupACPBehaviorFn
	t.Cleanup(func() { LookupACPBehaviorFn = restore })
	LookupACPBehaviorFn = func(backend string) *ACPBehavior {
		if backend != "fake-merge" {
			return nil
		}
		// Mimic codex: accumulate _meta.terminal_output_delta per toolCallId,
		// but (to expose the cross-session window) keyed by the session id the
		// frame was routed under.
		return &ACPBehavior{NewSessionToolOutputMerger: func() SessionToolOutputMerger {
			states := map[string]map[string]string{}
			return SessionToolOutputMerger{
				Apply: func(sessionID string, update acp.SessionUpdate) acp.SessionUpdate {
					if update.ToolCallUpdate == nil {
						return update
					}
					st := states[sessionID]
					if st == nil {
						st = map[string]string{}
						states[sessionID] = st
					}
					id := string(update.ToolCallUpdate.ToolCallId)
					if meta, ok := update.ToolCallUpdate.Meta.Value(); ok {
						var chunk struct {
							Data string `json:"data"`
						}
						if raw, ok := meta["terminal_output_delta"]; ok && rawJSONValue(raw) != nil {
							_ = json.Unmarshal(raw, &chunk)
							st[id] += chunk.Data
						}
					}
					status, _ := update.ToolCallUpdate.Status.Value()
					if status == acp.ToolCallStatusCompleted && st[id] != "" {
						tc := *update.ToolCallUpdate
						tc.RawOutput = acptest.PatchRaw(st[id])
						update.ToolCallUpdate = &tc
						delete(st, id)
					}
					return update
				},
				StartTurn: func(sessionID string) { delete(states, sessionID) },
			}
		}}
	}

	c := NewClawBenchACPClient()
	c.connRef = NewACPConnForTest(&model.Agent{ID: "merge-agent", Backend: "fake-merge"}, "cb-merge")
	sessA := make(chan StreamEvent, 16)
	sessB := make(chan StreamEvent, 16)
	c.mu.Lock()
	c.sessionRoutes["sess-a"] = sessA
	c.sessionRoutes["sess-b"] = sessB
	c.debouncers["sess-a"] = newToolCallDebouncerForSession("sess-a", sessA, c.connRef)
	c.debouncers["sess-b"] = newToolCallDebouncerForSession("sess-b", sessB, c.connRef)
	c.mu.Unlock()

	send := func(sid string, u acp.SessionUpdate) {
		require.NoError(t, c.SessionUpdate(context.Background(), acp.SessionNotification{
			SessionId: acp.SessionId(sid), Update: u,
		}))
	}
	delta := func(data string) acp.SessionUpdate {
		return acp.SessionUpdate{ToolCallUpdate: &acp.SessionToolCallUpdate{
			ToolCallId: "same-id",
			Meta:       acptest.PatchMeta(map[string]any{"terminal_output_delta": map[string]any{"data": data}}),
		}}
	}
	end := func() acp.SessionUpdate {
		return acp.SessionUpdate{ToolCallUpdate: &acp.SessionToolCallUpdate{
			ToolCallId: "same-id",
			Status:     acptest.Patch(acp.ToolCallStatusCompleted),
		}}
	}
	// Interleave identical toolCallIds across two sessions.
	send("sess-a", delta("alpha-"))
	send("sess-b", delta("beta-"))
	send("sess-a", delta("end"))
	send("sess-b", delta("end"))
	send("sess-a", end())
	send("sess-b", end())

	outputOf := func(ch chan StreamEvent) string {
		deadline := time.After(2 * time.Second)
		for {
			select {
			case ev := <-ch:
				if ev.Tool != nil && ev.Tool.Done {
					return ev.Tool.Output
				}
			case <-deadline:
				t.Fatal("no terminal tool event")
				return ""
			}
		}
	}
	assert.Equal(t, "alpha-end", outputOf(sessA))
	assert.Equal(t, "beta-end", outputOf(sessB))
}

// A session-scoped debouncer keys its pending map by (session, toolCallId),
// so a same-id update routed to another session's debouncer does not merge
// into this one's pending event.
func TestToolCallDebouncerSessionScopedPendingKeys(t *testing.T) {
	conn := NewACPConnForTest(&model.Agent{ID: "deb-sess", Backend: "acp-stdio"}, "cb-deb")
	da := newToolCallDebouncerForSession("sess-a", make(chan StreamEvent, 8), conn)
	db := newToolCallDebouncerForSession("sess-b", make(chan StreamEvent, 8), conn)
	da.handleToolCallUpdate(makeToolCallUpdate("same-id", false))
	db.handleToolCallUpdate(makeToolCallUpdate("same-id", false))
	da.mu.Lock()
	_, okA := da.pending["sess-a\x00same-id"]
	_, bare := da.pending["same-id"]
	da.mu.Unlock()
	require.True(t, okA)
	require.False(t, bare)
	db.mu.Lock()
	_, okB := db.pending["sess-b\x00same-id"]
	db.mu.Unlock()
	require.True(t, okB)
	da.flushAll()
	db.flushAll()
}

func TestClawBenchACPClient_ToolInputCache_ResetOnNewTurn(t *testing.T) {
	c := NewClawBenchACPClient()
	ch := make(chan StreamEvent, 10)
	c.RegisterSession("sess-1", ch)

	err := c.SessionUpdate(context.Background(), acp.SessionNotification{
		SessionId: acp.SessionId("sess-1"),
		Update: acp.SessionUpdate{
			ToolCall: &acp.SessionUpdateToolCall{
				ToolCallId: acp.ToolCallId("tc-old"),
				Title:      "old",
				Kind:       acp.ToolKindExecute,
				RawInput:   acptest.Raw(map[string]any{"command": "old-cmd"}),
			},
		},
	})
	require.NoError(t, err)
	require.NotEmpty(t, c.cachedToolInput("sess-1", "tc-old"))

	c.RegisterSession("sess-1", ch) // next turn
	assert.Empty(t, c.cachedToolInput("sess-1", "tc-old"),
		"a new turn must not see the previous turn's cached tool input")
}

// drainAllACPEvents removes every event currently buffered on ch. Used to clear
// the events a tool_call frame emits before asserting on the later permission
// event (the tool_call emits more than one event, and the exact count is an
// implementation detail of the mapper).
func drainAllACPEvents(ch chan StreamEvent) {
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}

// --- isPathAllowed tests ---

func TestIsPathAllowed_AbsolutePathUnderRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix-style absolute paths not valid on Windows")
	}
	// Save and restore RootPaths
	origRoots := model.RootPaths
	model.RootPaths = []string{"/"}
	defer func() { model.RootPaths = origRoots }()

	err := isPathAllowed("/home/user/project/file.go")
	assert.NoError(t, err)
}

func TestIsPathAllowed_RelativePath(t *testing.T) {
	err := isPathAllowed("relative/path/file.go")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "must be absolute")
}

func TestIsPathAllowed_NotUnderRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix-style absolute paths not valid on Windows")
	}
	// Save and restore RootPaths — use a specific root
	origRoots := model.RootPaths
	model.RootPaths = []string{"/home/user/project"}
	defer func() { model.RootPaths = origRoots }()

	err := isPathAllowed("/etc/passwd")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not under allowed roots")
}

func TestIsPathAllowed_UnderSpecificRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix-style absolute paths not valid on Windows")
	}
	origRoots := model.RootPaths
	model.RootPaths = []string{"/home/user/project"}
	defer func() { model.RootPaths = origRoots }()

	err := isPathAllowed("/home/user/project/src/main.go")
	assert.NoError(t, err)
}

func TestIsPathAllowed_EmptyPath(t *testing.T) {
	err := isPathAllowed("")
	assert.Error(t, err) // empty path is not absolute
}

func TestIsPathAllowed_RootPathItself(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix-style absolute paths not valid on Windows")
	}
	origRoots := model.RootPaths
	model.RootPaths = []string{"/home/user/project"}
	defer func() { model.RootPaths = origRoots }()

	err := isPathAllowed("/home/user/project")
	assert.NoError(t, err)
}

func TestIsPathAllowed_SymlinkEscapeAttempt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix-style path traversal not applicable on Windows")
	}
	origRoots := model.RootPaths
	model.RootPaths = []string{"/home/user/project"}
	defer func() { model.RootPaths = origRoots }()

	// Even with .. in path, filepath.IsAbs returns true for leading /
	// IsPathUnderAnyRoot should resolve and reject
	abs := filepath.Clean("/home/user/project/../../../etc/passwd")
	err := isPathAllowed(abs)
	assert.Error(t, err)
}

// --- ReadTextFile / WriteTextFile tests ---

func TestClawBenchACPClient_ReadTextFile_PathValidation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix-style path validation not applicable on Windows")
	}
	origRoots := model.RootPaths
	model.RootPaths = []string{"/tmp/acp-test-readonly"}
	defer func() { model.RootPaths = origRoots }()

	c := NewClawBenchACPClient()
	ctx := context.Background()

	// Relative path should be rejected
	_, err := c.ReadTextFile(ctx, acp.ReadTextFileRequest{Path: "relative/path"})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "must be absolute")

	// Path outside roots should be rejected
	_, err = c.ReadTextFile(ctx, acp.ReadTextFileRequest{Path: "/etc/passwd"})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not under allowed roots")
}

func TestClawBenchACPClient_WriteTextFile_PathValidation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix-style path validation not applicable on Windows")
	}
	origRoots := model.RootPaths
	model.RootPaths = []string{"/tmp/acp-test-writeonly"}
	defer func() { model.RootPaths = origRoots }()

	c := NewClawBenchACPClient()
	ctx := context.Background()

	// Relative path should be rejected
	_, err := c.WriteTextFile(ctx, acp.WriteTextFileRequest{Path: "relative/path", Content: "data"})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "must be absolute")

	// Path outside roots should be rejected
	_, err = c.WriteTextFile(ctx, acp.WriteTextFileRequest{Path: "/etc/evil", Content: "data"})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not under allowed roots")
}

// --- Relative path resolution (issue #617) ---
//
// Antigravity and Copilot write their own bookkeeping files with project-relative
// paths (".gemini/.../crash_*.log", ".copilot/session-state/...lock"). The ACP
// spec says paths are absolute, but rejecting them aborted the turn with a
// generic "Internal error" instead of end_turn — the reply was already on screen
// while the UI kept waiting. The agent process runs with cmd.Dir = the project
// directory, so a relative path resolves against that directory.

func TestClawBenchACPClient_WriteTextFile_RelativePathResolvedAgainstCwd(t *testing.T) {
	dir := t.TempDir()
	origRoots := model.RootPaths
	model.RootPaths = []string{dir}
	defer func() { model.RootPaths = origRoots }()

	c := NewClawBenchACPClient()
	c.cwd = dir

	_, err := c.WriteTextFile(context.Background(), acp.WriteTextFileRequest{
		Path:    ".gemini/antigravity/crash_1.log",
		Content: "boom",
	})
	require.NoError(t, err)

	got, err := os.ReadFile(filepath.Join(dir, ".gemini", "antigravity", "crash_1.log"))
	require.NoError(t, err)
	assert.Equal(t, "boom", string(got))
}

func TestClawBenchACPClient_ReadTextFile_RelativePathResolvedAgainstCwd(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "notes.md"), []byte("a\nb\nc"), 0o644))

	origRoots := model.RootPaths
	model.RootPaths = []string{dir}
	defer func() { model.RootPaths = origRoots }()

	c := NewClawBenchACPClient()
	c.cwd = dir

	line, limit := int64(2), int64(1)
	resp, err := c.ReadTextFile(context.Background(), acp.ReadTextFileRequest{
		Path:  "notes.md",
		Line:  &line,
		Limit: &limit,
	})
	require.NoError(t, err)
	// Line/limit must be applied to the resolved file, not silently dropped.
	assert.Equal(t, "b", resp.Content)
}

func TestNewConnClient_SnapshotsCwd(t *testing.T) {
	// The fs handlers get their cwd from this snapshot, never from
	// connRef.Cwd() (that takes ACPConn.mu — see resolveAgentPath). Losing the
	// wiring here silently restores issue #617, so pin it.
	conn := &ACPConn{cwd: "/project/dir"}
	c := newConnClient(conn)
	assert.Equal(t, "/project/dir", c.cwd)
	assert.Same(t, conn, c.connRef)

	// A connection that never spawned has no cwd to snapshot; relative paths
	// must then stay rejected rather than resolving against "".
	assert.Empty(t, newConnClient(&ACPConn{}).cwd)
}

func TestClawBenchACPClient_WriteTextFile_ResolvedPathStillGoesThroughAllowedRoots(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "proj")
	require.NoError(t, os.MkdirAll(dir, 0o755))

	origRoots := model.RootPaths
	model.RootPaths = []string{dir}
	defer func() { model.RootPaths = origRoots }()

	c := NewClawBenchACPClient()
	c.cwd = dir

	// Resolving a relative path must not skip the allowed-roots check: with a
	// narrowed root, ".." out of the project is rejected and nothing is written.
	//
	// Production Unix/macOS roots are ["/"], so this is not a sandbox — an
	// agent could already have sent the same path as an absolute one. What the
	// narrowing proves is that the resolved path really is re-checked.
	_, err := c.WriteTextFile(context.Background(), acp.WriteTextFileRequest{
		Path:    "../escape.txt",
		Content: "x",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not under allowed roots")

	_, statErr := os.Stat(filepath.Join(parent, "escape.txt"))
	assert.True(t, os.IsNotExist(statErr), "rejected write must not create the file")
}

func TestClawBenchACPClient_WriteTextFile_RelativePathWithoutCwdStillRejected(t *testing.T) {
	origRoots := model.RootPaths
	model.RootPaths = []string{t.TempDir()}
	defer func() { model.RootPaths = origRoots }()

	// No connection (or one that never spawned): there is nothing to resolve
	// against, so the absolute-path requirement stands. The message names the
	// path the agent sent, which is what the agent needs to correct it.
	c := NewClawBenchACPClient()
	_, err := c.WriteTextFile(context.Background(), acp.WriteTextFileRequest{
		Path:    ".gemini/crash.log",
		Content: "x",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must be absolute")
	assert.Contains(t, err.Error(), ".gemini/crash.log")
}

// --- Terminal tests ---

func TestClawBenchACPClient_CreateTerminal_EchoCommand(t *testing.T) {
	c := NewClawBenchACPClient()
	resp, err := c.CreateTerminal(context.Background(), acp.CreateTerminalRequest{
		Command: "echo hello",
	})
	assert.NoError(t, err)
	assert.NotEmpty(t, resp.TerminalId)

	// Wait for command to complete
	exitResp, err := c.WaitForTerminalExit(context.Background(), acp.WaitForTerminalExitRequest{
		TerminalId: resp.TerminalId,
	})
	assert.NoError(t, err)
	assert.NotNil(t, exitResp.ExitCode)
	assert.Equal(t, int64(0), *exitResp.ExitCode)

	// Get output
	outResp, err := c.TerminalOutput(context.Background(), acp.TerminalOutputRequest{
		TerminalId: resp.TerminalId,
	})
	assert.NoError(t, err)
	assert.Contains(t, outResp.Output, "hello")
	assert.NotNil(t, outResp.ExitStatus)
	assert.NotNil(t, outResp.ExitStatus.ExitCode)
	assert.Equal(t, int64(0), *outResp.ExitStatus.ExitCode)
}

func TestClawBenchACPClient_CreateTerminal_FailingCommand(t *testing.T) {
	c := NewClawBenchACPClient()
	resp, err := c.CreateTerminal(context.Background(), acp.CreateTerminalRequest{
		Command: "exit 42",
	})
	assert.NoError(t, err)

	exitResp, err := c.WaitForTerminalExit(context.Background(), acp.WaitForTerminalExitRequest{
		TerminalId: resp.TerminalId,
	})
	assert.NoError(t, err)
	assert.NotNil(t, exitResp.ExitCode)
	assert.Equal(t, int64(42), *exitResp.ExitCode)
}

func TestClawBenchACPClient_CreateTerminal_OutputByteLimit(t *testing.T) {
	c := NewClawBenchACPClient()
	limit := int64(10)
	resp, err := c.CreateTerminal(context.Background(), acp.CreateTerminalRequest{
		Command:         "echo abcdefghijklmnopqrstuvwxyz",
		OutputByteLimit: &limit,
	})
	assert.NoError(t, err)

	_, _ = c.WaitForTerminalExit(context.Background(), acp.WaitForTerminalExitRequest{
		TerminalId: resp.TerminalId,
	})

	outResp, err := c.TerminalOutput(context.Background(), acp.TerminalOutputRequest{
		TerminalId: resp.TerminalId,
	})
	assert.NoError(t, err)
	assert.LessOrEqual(t, int64(len(outResp.Output)), limit)
	assert.True(t, outResp.Truncated)
}

func TestClawBenchACPClient_TerminalOutput_NotFound(t *testing.T) {
	c := NewClawBenchACPClient()
	_, err := c.TerminalOutput(context.Background(), acp.TerminalOutputRequest{
		TerminalId: "nonexistent",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}

func TestClawBenchACPClient_WaitForTerminalExit_NotFound(t *testing.T) {
	c := NewClawBenchACPClient()
	_, err := c.WaitForTerminalExit(context.Background(), acp.WaitForTerminalExitRequest{
		TerminalId: "nonexistent",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}

func TestClawBenchACPClient_KillTerminal_NoError(t *testing.T) {
	c := NewClawBenchACPClient()
	_, err := c.KillTerminal(context.Background(), acp.KillTerminalRequest{
		TerminalId: "nonexistent",
	})
	assert.NoError(t, err)
}

func TestClawBenchACPClient_ReleaseTerminal_NoError(t *testing.T) {
	c := NewClawBenchACPClient()
	_, err := c.ReleaseTerminal(context.Background(), acp.ReleaseTerminalRequest{
		TerminalId: "nonexistent",
	})
	assert.NoError(t, err)
}

// --- Auto-approve RequestPermission tests ---

// --- mergeAndSyncCommands registry sync tests ---

func TestMergeAndSyncCommands_WithConnRef_UpdatesRegistry(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)

	c := NewClawBenchACPClient()
	agent := &model.Agent{ID: "test-merge-agent", Backend: "codebuddy"}
	c.connRef = newACPConn(agent, "session-1")

	acpCmds := []acp.AvailableCommand{
		{Name: "compact", Description: "Compact context"},
		{Name: "ask", Description: "Ask question", Input: &acp.AvailableCommandInput{
			Unstructured: &acp.UnstructuredCommandInput{Hint: "your question"},
		}},
	}

	c.mergeAndSyncCommands(acpCmds)

	// Client cache should have the commands
	cmds := c.GetCommands()
	require.Len(t, cmds, 2)
	assert.Equal(t, "compact", cmds[0].Name)
	assert.Equal(t, "ask", cmds[1].Name)
	assert.Equal(t, "your question", cmds[1].Input.Unstructured.Hint)

	// Registry should also have the commands
	regCmds := reg.GetCommands("test-merge-agent")
	require.Len(t, regCmds, 2)
	assert.Equal(t, "compact", regCmds[0].Name)
	assert.Equal(t, "Compact context", regCmds[0].Description)
	assert.Equal(t, "ask", regCmds[1].Name)
	assert.Equal(t, "Ask question", regCmds[1].Description)
	assert.Equal(t, "your question", regCmds[1].InputHint)
}

func TestMergeAndSyncCommands_WithConnRef_MergesPreScanned(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)

	c := NewClawBenchACPClient()
	agent := &model.Agent{ID: "test-merge-pre-agent", Backend: "codebuddy"}
	c.connRef = newACPConn(agent, "session-2")

	// Pre-scan adds plugin commands
	pluginCmds := []AvailableCommandInfo{
		{Name: "brainstorm", Description: "Brainstorm ideas"},
		{Name: "execute-plan", Description: "Execute plan"},
	}
	c.MergeCommandsFromScan(pluginCmds)

	// ACP update arrives with built-in commands only
	acpCmds := []acp.AvailableCommand{
		{Name: "compact", Description: "Compact context"},
	}
	c.mergeAndSyncCommands(acpCmds)

	// Client cache should have merged result
	cmds := c.GetCommands()
	require.Len(t, cmds, 3)
	assert.Equal(t, "compact", cmds[0].Name)
	assert.Equal(t, "brainstorm", cmds[1].Name)
	assert.Equal(t, "execute-plan", cmds[2].Name)

	// Registry should have the same merged result
	regCmds := reg.GetCommands("test-merge-pre-agent")
	require.Len(t, regCmds, 3)
	assert.Equal(t, "compact", regCmds[0].Name)
	assert.Equal(t, "brainstorm", regCmds[1].Name)
	assert.Equal(t, "execute-plan", regCmds[2].Name)
}

func TestMergeAndSyncCommands_WithConnRef_EmptyAgentID_SkipsRegistry(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)

	c := NewClawBenchACPClient()
	// Agent with empty ID — registry sync should be skipped
	agent := &model.Agent{ID: "", Backend: "codebuddy"}
	c.connRef = newACPConn(agent, "session-3")

	c.mergeAndSyncCommands([]acp.AvailableCommand{
		{Name: "compact", Description: "Compact context"},
	})

	// Client cache should still be updated
	cmds := c.GetCommands()
	require.Len(t, cmds, 1)
	assert.Equal(t, "compact", cmds[0].Name)

	// Registry should NOT have any entry for the empty agent ID
	regCmds := reg.GetCommands("")
	assert.Nil(t, regCmds)
}

func TestMergeAndSyncCommands_NilConnRef_SkipsRegistry(t *testing.T) {
	reg := resetGlobalRegistryForTest(t)

	c := NewClawBenchACPClient()
	// connRef is nil by default — registry sync should be skipped

	c.mergeAndSyncCommands([]acp.AvailableCommand{
		{Name: "compact", Description: "Compact context"},
	})

	// Client cache should still be updated
	cmds := c.GetCommands()
	require.Len(t, cmds, 1)
	assert.Equal(t, "compact", cmds[0].Name)

	// Registry should be empty
	reg.mu.Lock()
	empty := len(reg.caps) == 0
	reg.mu.Unlock()
	assert.True(t, empty, "registry should have no entries when connRef is nil")
}
