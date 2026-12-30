package ai

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"testing"
	"testing/synctest"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/require"

	"clawbench/internal/ai/acptest"
	"clawbench/internal/model"
)

type backgroundPromptRequest struct {
	ID     json.RawMessage
	Method string
	Params struct {
		SessionID string `json:"sessionId"`
	}
}

func backgroundPromptPeer(t *testing.T, detach bool) (*ACPConn, <-chan backgroundPromptRequest, func(string)) {
	toPeer, writer := io.Pipe()
	reader, fromPeer := io.Pipe()
	t.Cleanup(func() {
		_ = writer.Close()
		_ = fromPeer.Close()
	})
	conn := newACPConn(&model.Agent{ID: "fixture"}, "chat")
	conn.acpSID = "s"
	conn.alive = true
	conn.client = newConnClient(conn)
	conn.client.detachBackground = detach
	conn.client.expectTaskFollowup = true
	conn.conn = acp.NewClientSideConnection(conn.client, writer, newACPStdoutFilter(reader))
	requests := make(chan backgroundPromptRequest, 4)
	go func() {
		scanner := bufio.NewScanner(toPeer)
		for scanner.Scan() {
			var req backgroundPromptRequest
			if json.Unmarshal(scanner.Bytes(), &req) == nil {
				requests <- req
			}
		}
	}()
	return conn, requests, func(line string) {
		t.Helper()
		_, err := io.WriteString(fromPeer, line+"\n")
		require.NoError(t, err)
	}
}

func startBackgroundPrompt(ctx context.Context, conn *ACPConn, events chan StreamEvent) <-chan error {
	done := make(chan error, 1)
	go func() { done <- conn.Prompt(ctx, []acp.ContentBlock{acp.TextBlock("prompt")}, events, ChatRequest{}) }()
	return done
}

func sendBackgroundEdge(conn *ACPConn, id, kind, state string) {
	conn.client.onBackgroundEvent("s", map[string]any{"id": id, "kind": kind, "state": state})
}

func sendBackgroundSubagent(send func(string)) {
	send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call","toolCallId":"agent","status":"in_progress","title":"Agent","_meta":{"claudeCode":{"toolName":"Agent"}}}}}`)
	send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call_update","toolCallId":"agent","status":"completed","_meta":{"claudeCode":{"toolResponse":{"isAsync":true}}}}}}`)
}

func TestBackgroundDetachPromptAndCancelNext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn, requests, send := backgroundPromptPeer(t, true)
		events := make(chan StreamEvent, 8)
		done := startBackgroundPrompt(t.Context(), conn, events)
		id := (<-requests).ID
		send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"async_task_spawned","asyncTaskId":"shell","taskType":"shell"}}}`)
		sendBackgroundSubagent(send)
		send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call","toolCallId":"early-child","status":"in_progress","title":"Early child","_meta":{"claudeCode":{"parentToolUseId":"agent"}}}}}`)
		send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}`, id))
		require.NoError(t, <-done)
		require.Equal(t, "tool_use", (<-events).Type)
		var card, metadata StreamEvent
		for len(events) > 0 {
			ev := <-events
			if ev.Tool != nil && ev.Tool.ID == "async-task:shell" {
				card = ev
			}
			if ev.Type == "metadata" {
				metadata = ev
			}
		}
		require.Equal(t, "tool_result", card.Type)
		require.Equal(t, "success", card.Tool.Status)
		require.Equal(t, "still running in background", card.Tool.Output)
		require.NotNil(t, metadata.Meta)
		require.Equal(t, "end_turn", metadata.Meta.StopReason)
		require.True(t, conn.HasBackgroundWork())
		require.Equal(t, unsolicitedTurnIdleGrace, conn.idleReapTimeout())

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		nextEvents := make(chan StreamEvent, 8)
		next := startBackgroundPrompt(ctx, conn, nextEvents)
		<-requests
		// Advance the watchdog's input clock while keeping the RPC parked.
		conn.lastModelProgress.Store(time.Now().Add(-2 * defaultACPStallTimeout).UnixNano())
		send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call","toolCallId":"child-tool","status":"in_progress","title":"Child work","_meta":{"claudeCode":{"parentToolUseId":"agent"}}}}}`)
		send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call","toolCallId":"nested-tool","status":"in_progress","title":"Nested work","_meta":{"claudeCode":{"parentToolUseId":"child-tool"}}}}}`)
		for _, id := range []string{"early-child", "child-tool", "nested-tool"} {
			send(fmt.Sprintf(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call_update","toolCallId":%q,"status":"in_progress","title":"Child progress"}}}`, id))
		}
		synctest.Wait()
		require.True(t, conn.isStalled(defaultACPStallTimeout))
		cancel()
		require.ErrorIs(t, <-next, context.Canceled)
		require.True(t, conn.IsAlive())
		require.True(t, conn.HasBackgroundWork())
		sendBackgroundEdge(conn, "shell", "", "completed")
		require.False(t, conn.HasBackgroundWork())
		require.Empty(t, nextEvents, "the previous task must not write into the second reply")
	})
}

func TestBackgroundDetachHandoffWhilePromptDrains(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn, requests, send := backgroundPromptPeer(t, true)
		type adoption struct {
			events <-chan StreamEvent
			end    func()
		}
		adopted := make(chan adoption, 1)
		wait := make(chan struct{})
		SetBackgroundTurnCallback(func(ctx context.Context, _ string, events <-chan StreamEvent, end func()) {
			adopted <- adoption{events, end}
			select {
			case <-wait:
			case <-ctx.Done():
			}
		})
		t.Cleanup(func() { SetBackgroundTurnCallback(nil) })
		defer close(wait)
		old := make(chan StreamEvent, 1)
		done := startBackgroundPrompt(t.Context(), conn, old)
		id := (<-requests).ID
		sendBackgroundEdge(conn, "shell", "shell", "started")
		send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}`, id))
		synctest.Wait()
		require.Empty(t, done)
		conn.client.mu.Lock()
		_, foregroundRouted := conn.client.sessionRoutes["s"]
		conn.client.mu.Unlock()
		require.False(t, foregroundRouted, "final metadata is queued but the old route is already detached")
		sendBackgroundEdge(conn, "shell", "", "completed")
		sendBackgroundEdge(conn, "review", "turn", "started")
		for i := range streamChanSize + 2 {
			require.NoError(t, conn.client.SessionUpdate(t.Context(), acp.SessionNotification{
				SessionId: "s", Update: agentTextUpdate(fmt.Sprint(i)),
			}))
		}
		sendBackgroundEdge(conn, "review", "", "completed")
		turn := <-adopted
		require.Equal(t, "tool_use", (<-old).Type)
		require.Equal(t, "tool_result", (<-old).Type)
		require.Equal(t, "metadata", (<-old).Type)
		require.NoError(t, <-done)
		require.Empty(t, old)
		i := 0
		for {
			ev := <-turn.events
			if ev.Type == "done" {
				break
			}
			if ev.Type == "thinking_done" {
				continue
			}
			require.Equal(t, "content", ev.Type)
			require.Equal(t, fmt.Sprint(i), ev.Content)
			i++
		}
		require.Equal(t, streamChanSize+2, i)
		require.Empty(t, turn.events)
		turn.end()
	})
}

func TestBackgroundDetachWaitingPolicies(t *testing.T) {
	for _, tc := range []struct {
		name                           string
		detach, cruise, subagent, live bool
	}{
		{name: "non-chat"},
		{name: "cruise command", detach: true, cruise: true},
		{name: "cruise subagent", detach: true, cruise: true, subagent: true},
		{name: "autonomous turn already active", detach: true, live: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			SetSessionCruiseGetter(func(string) bool { return tc.cruise })
			t.Cleanup(func() { SetSessionCruiseGetter(func(string) bool { return false }) })
			synctest.Test(t, func(t *testing.T) {
				conn, requests, send := backgroundPromptPeer(t, tc.detach)
				events := make(chan StreamEvent, 16)
				done := startBackgroundPrompt(t.Context(), conn, events)
				id := (<-requests).ID
				if tc.subagent {
					sendBackgroundSubagent(send)
				} else {
					sendBackgroundEdge(conn, "shell", "shell", "started")
				}
				if tc.live {
					sendBackgroundEdge(conn, "review", "turn", "started")
				}
				send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":1,"outputTokens":1,"totalTokens":2}}}`, id))
				synctest.Wait()
				require.Empty(t, done)
				if !tc.live {
					if !tc.subagent {
						sendBackgroundEdge(conn, "shell", "", "completed")
						synctest.Wait()
						require.Empty(t, done)
					} else {
						require.Equal(t, unsolicitedTurnIdleGrace, conn.idleReapTimeout())
					}
					sendBackgroundEdge(conn, "review", "turn", "started")
				}
				send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"review"}}}}`)
				synctest.Wait()
				require.Empty(t, done)
				sendBackgroundEdge(conn, "review", "", "completed")
				require.NoError(t, <-done)
				if tc.live {
					require.True(t, conn.HasBackgroundWork(), "only the autonomous turn needed to finish")
				}
			})
		})
	}
}

func TestBackgroundTaskFinishesBeforeNonChatEndTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn, requests, send := backgroundPromptPeer(t, false)
		done := startBackgroundPrompt(t.Context(), conn, make(chan StreamEvent, 8))
		id := (<-requests).ID
		sendBackgroundEdge(conn, "shell", "shell", "started")
		sendBackgroundEdge(conn, "shell", "", "completed")
		send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}`, id))
		synctest.Wait()
		require.Len(t, done, 1, "a task completed inside the prompt does not need another turn")
		require.NoError(t, <-done)
	})
}

func TestBackgroundTurnUserStopPrecedesNextPrompt(t *testing.T) {
	for _, mode := range []string{"adopted", "foreground", "cruise", "takeover"} {
		t.Run(mode, func(t *testing.T) {
			SetSessionCruiseGetter(func(string) bool { return mode == "cruise" })
			t.Cleanup(func() { SetSessionCruiseGetter(func(string) bool { return false }) })
			synctest.Test(t, func(t *testing.T) {
				conn, requests, send := backgroundPromptPeer(t, true)
				ctx, stop := context.WithCancelCause(t.Context())
				defer stop(nil)
				first := startBackgroundPrompt(ctx, conn, make(chan StreamEvent, 8))
				id := (<-requests).ID
				sendBackgroundEdge(conn, "shell", "shell", "started")
				var adoptedEvents <-chan StreamEvent
				if mode == "adopted" || mode == "takeover" {
					adopted := make(chan (<-chan StreamEvent), 1)
					release := make(chan struct{})
					defer close(release)
					SetBackgroundTurnCallback(func(_ context.Context, _ string, events <-chan StreamEvent, end func()) {
						adopted <- events
						<-release
						end()
					})
					t.Cleanup(func() { SetBackgroundTurnCallback(nil) })
					send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}`, id))
					require.NoError(t, <-first)
					sendBackgroundEdge(conn, "review", "turn", "started")
					adoptedEvents = <-adopted
					if mode == "adopted" {
						conn.cancelAdoptedBackgroundTurn(adoptedEvents)
						conn.cancelAdoptedBackgroundTurn(adoptedEvents)
					}
				} else {
					sendBackgroundEdge(conn, "review", "turn", "started")
					send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}`, id))
					synctest.Wait()
					require.Empty(t, first)
					stop(ErrUserStoppedTurn)
				}
				next := startBackgroundPrompt(t.Context(), conn, make(chan StreamEvent, 8))
				if mode != "takeover" {
					cancel := <-requests
					require.Equal(t, "session/cancel", cancel.Method)
					require.Equal(t, "s", cancel.Params.SessionID)
					if adoptedEvents == nil {
						require.ErrorIs(t, <-first, context.Canceled)
					}
				}
				prompt := <-requests
				require.Equal(t, "session/prompt", prompt.Method)
				if adoptedEvents != nil {
					conn.cancelAdoptedBackgroundTurn(adoptedEvents)
				}
				send(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"next reply"}}}}`)
				send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}`, prompt.ID))
				require.NoError(t, <-next)
				synctest.Wait()
				require.Empty(t, requests, "a stale stop or a duplicate must not reach the peer")
				require.True(t, conn.IsAlive())
				require.True(t, conn.HasBackgroundWork())
			})
		})
	}
}

func TestBackgroundDetachIdleProtection(t *testing.T) {
	conn := &ACPConn{alive: true, lastUsed: time.Now().Add(-2 * idleConnTimeout)}
	conn.client = newConnClient(conn)
	m := &ACPConnManager{conns: map[string]*ACPConn{"s": conn}}
	candidates, _ := m.collectIdleConns()
	require.Len(t, candidates, 1)
	conn.client.RegisterSession("s", make(chan StreamEvent, 4))
	sendBackgroundEdge(conn, "shell", "shell", "started")
	conn.client.UnregisterSession("s")
	conn.lastSessionUpdate.Store(0)
	m.killIdleConns(candidates)
	require.True(t, conn.alive)
	candidates, _ = m.collectIdleConns()
	require.Empty(t, candidates)
	sendBackgroundEdge(conn, "shell", "", "completed")
	conn.lastSessionUpdate.Store(0)
	candidates, _ = m.collectIdleConns()
	require.Len(t, candidates, 1)
	conn.backgroundSubagentStarted.Store(true)
	m.killIdleConns(candidates)
	require.True(t, conn.alive)
	candidates, _ = m.collectIdleConns()
	require.Empty(t, candidates)
	conn.Close()
	require.Equal(t, idleConnTimeout, conn.idleReapTimeout())
}

func TestAsyncTasksAcrossPromptBoundary(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := NewClawBenchACPClient()
		conn := &ACPConn{}
		client.connRef = conn
		client.expectTaskFollowup = true
		events := make(chan StreamEvent, 16)
		w := client.RegisterSession("s", events)
		update := func(sid, id, variant, kind, state string) {
			frame := map[string]any{"method": "session/update", "params": map[string]any{"sessionId": sid, "update": map[string]any{"sessionUpdate": variant, "asyncTaskId": id, "taskType": kind, "state": state}}}
			line, err := json.Marshal(frame)
			require.NoError(t, err)
			var decoded struct{ Params acp.SessionNotification }
			require.NoError(t, json.Unmarshal(normalizeAsyncTaskUpdate(line, 0), &decoded))
			require.NoError(t, client.SessionUpdate(t.Context(), decoded.Params))
		}
		spawn := func(id, kind string) { update("s", id, "async_task_spawned", kind, "") }
		end := func(id string) { update("s", id, "async_task_state_update", "", "completed") }
		spawn("one", "shell")
		spawn("one", "shell")
		spawn("two", "shell")
		done := make(chan error, 1)
		go func() { done <- w.wait(t.Context(), nil) }()
		synctest.Wait()
		// Inside synctest.Test the clock is fake: this advances virtual time
		// deterministically (a poll loop would never let time move).
		time.Sleep(2 * defaultACPStallTimeout)
		require.False(t, conn.isStalled(defaultACPStallTimeout))
		end("one")
		spawn("first-review", "turn")
		end("first-review")
		synctest.Wait()
		require.Empty(t, done)
		end("two")
		synctest.Wait()
		require.Empty(t, done, "last task has ended, but the review hasn't started")
		spawn("review", "turn")
		update("foreign", "review", "async_task_state_update", "", "completed")
		synctest.Wait()
		require.Empty(t, done)
		require.NoError(t, client.SessionUpdate(t.Context(), acp.SessionNotification{SessionId: "s", Update: agentTextUpdate("final answer")}))
		end("review")
		require.NoError(t, <-done)
		var tools []string
		var content string
		for len(events) > 0 {
			e := <-events
			if e.Tool != nil {
				tools = append(tools, e.Type+" "+e.Tool.ID)
			}
			if e.Type == "content" {
				content += e.Content
			}
		}
		require.Equal(t, []string{"tool_use async-task:one", "tool_use async-task:two", "tool_result async-task:one", "tool_result async-task:two"}, tools)
		require.Equal(t, "final answer", content)
		client.UnregisterSession("s")
	})
}

func TestBackgroundWorkStopsWithoutRetry(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cancel bool
	}{{"cancel", true}, {"disconnect", false}} {
		t.Run(tc.name, func(t *testing.T) {
			w := newPromptBackgroundWork()
			w.observe("shell", "shell", "started", "", "", make(chan StreamEvent, 1), nil)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			disconnected := make(chan struct{})
			if tc.cancel {
				cancel()
			} else {
				close(disconnected)
			}
			err := w.wait(ctx, disconnected)
			require.Error(t, err)
			require.False(t, isACPPeerDisconnected(err))
		})
	}
}

func TestBackgroundTaskReplayDoesNotStartWork(t *testing.T) {
	c := NewClawBenchACPClient()
	c.connRef = &ACPConn{}
	w := c.RegisterSession("s", make(chan StreamEvent, 1))
	c.connRef.loadSessionActive.Store(true)
	u := acp.SessionUpdate{SessionInfoUpdate: &acp.SessionSessionInfoUpdate{
		Meta: acptest.PatchMeta(map[string]any{backgroundEventKey: map[string]any{"id": "old", "state": "started", "kind": "shell"}}),
	}}
	require.NoError(t, c.SessionUpdate(t.Context(), acp.SessionNotification{SessionId: "s", Update: u}))
	require.NoError(t, w.wait(t.Context(), nil))
	require.False(t, c.connRef.backgroundTasksRunning.Load())
}

func TestIdleSweepRechecksRetainedRoute(t *testing.T) {
	const sid = "retained"
	conn := &ACPConn{alive: true, lastUsed: time.Now().Add(-2 * idleConnTimeout)}
	conn.client = newConnClient(conn)
	m := &ACPConnManager{conns: map[string]*ACPConn{sid: conn}}
	candidates, _ := m.collectIdleConns()
	require.Len(t, candidates, 1)
	conn.client.RegisterSession(sid, make(chan StreamEvent, 1))
	m.killIdleConns(candidates)
	require.True(t, conn.alive)
	candidates, _ = m.collectIdleConns()
	require.Empty(t, candidates)
	conn.client.UnregisterSession(sid)
	candidates, _ = m.collectIdleConns()
	require.Len(t, candidates, 1)
}

func TestBackgroundTaskOnlyAgentAndDuplicateEdges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newPromptBackgroundWork()
		events := make(chan StreamEvent, 8)
		w.observe("a", "shell", "started", "work", "", events, nil)
		done := make(chan error, 1)
		go func() { done <- w.wait(t.Context(), nil) }()
		synctest.Wait()
		require.Empty(t, done)
		w.observe("a", "", "completed", "", "ok", events, nil)
		w.observe("a", "shell", "started", "work", "", events, nil)
		require.NoError(t, <-done)
		require.Len(t, events, 2)
	})
}

func TestBackgroundFailureMessageCannotRetryAcceptedPrompt(t *testing.T) {
	err := fmt.Errorf("%w: %s", errBackgroundFollowup, "peer disconnected")
	require.False(t, isACPPeerDisconnected(err))
}

// normalizeAsyncTaskUpdate is the wire shim: Claude Code's adapter reports
// background work as `async_task_spawned` / `async_task_state_update`, which the
// SDK drops. Anything it does not recognize must be passed through untouched —
// a rewritten frame the SDK cannot decode is worse than the original.
func TestNormalizeAsyncTaskUpdate(t *testing.T) {
	frame := func(kind, id, state string) string {
		return `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s1","update":{` +
			`"sessionUpdate":"` + kind + `","asyncTaskId":"` + id + `","taskType":"shell",` +
			`"state":"` + state + `","description":"npm test","summary":"ok"}}}`
	}

	t.Run("spawn becomes a started background event", func(t *testing.T) {
		out := normalizeAsyncTaskUpdate([]byte(frame("async_task_spawned", "a1", "")), 0)
		require.NotEqual(t, frame("async_task_spawned", "a1", ""), string(out))
		var got struct {
			Method string `json:"method"`
			Params struct {
				SID    string `json:"sessionId"`
				Update struct {
					Kind string         `json:"sessionUpdate"`
					Meta map[string]any `json:"_meta"`
				} `json:"update"`
			} `json:"params"`
		}
		require.NoError(t, json.Unmarshal(out, &got))
		require.Equal(t, "session/update", got.Method)
		require.Equal(t, "s1", got.Params.SID)
		require.Equal(t, "session_info_update", got.Params.Update.Kind)
		event, ok := got.Params.Update.Meta[backgroundEventKey].(map[string]any)
		require.True(t, ok)
		require.Equal(t, "a1", event["id"])
		require.Equal(t, "shell", event["kind"])
		require.Equal(t, "started", event["state"])
	})

	t.Run("terminal state passes through", func(t *testing.T) {
		for _, state := range []string{"completed", "failed", "stopped"} {
			out := normalizeAsyncTaskUpdate([]byte(frame("async_task_state_update", "a1", state)), 0)
			require.Contains(t, string(out), backgroundEventKey, state)
		}
	})

	t.Run("non-terminal state is left alone", func(t *testing.T) {
		in := frame("async_task_state_update", "a1", "running")
		require.Equal(t, in, string(normalizeAsyncTaskUpdate([]byte(in), 0)))
	})

	t.Run("frames it does not own are left alone", func(t *testing.T) {
		for _, in := range []string{
			`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s1","update":{"sessionUpdate":"agent_message_chunk"}}}`,
			`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"","update":{"sessionUpdate":"async_task_spawned","asyncTaskId":"a1"}}}`,
			`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s1","update":{"sessionUpdate":"async_task_spawned","asyncTaskId":""}}}`,
			`{"jsonrpc":"2.0","method":"other","params":{"sessionId":"s1","update":{"sessionUpdate":"async_task_spawned","asyncTaskId":"a1"}}}`,
			`not json at all`,
		} {
			require.Equal(t, in, string(normalizeAsyncTaskUpdate([]byte(in), 0)), in)
		}
	})
}

// The background task renders as a tool card: a call while it runs, a result
// once it settles. A failed/stopped task must read as an error, and the summary
// is what the user actually needs to see.
func TestBackgroundTaskCard(t *testing.T) {
	started := backgroundTaskCard("a1", "started", "npm test", "")
	require.Equal(t, "tool_use", started.Type)
	require.Equal(t, "BackgroundTask", started.Tool.Name)
	require.False(t, started.Tool.Done)
	require.Contains(t, started.Tool.Input, "npm test")

	done := backgroundTaskCard("a1", "completed", "npm test", "all green")
	require.Equal(t, "tool_result", done.Type)
	require.True(t, done.Tool.Done)
	require.Equal(t, "success", done.Tool.Status)
	require.Equal(t, "completed: all green", done.Tool.Output)

	failed := backgroundTaskCard("a1", "failed", "npm test", "")
	require.Equal(t, "error", failed.Tool.Status)
	require.Equal(t, "failed", failed.Tool.Output)
}

func TestHasDetachedTask(t *testing.T) {
	w := newPromptBackgroundWork()
	require.False(t, w.hasDetachedTask())

	w.active["turn"] = "turn"
	require.False(t, w.hasDetachedTask(), "the autonomous turn itself is not detached work")

	w.active["shell"] = "shell"
	require.True(t, w.hasDetachedTask())
}
