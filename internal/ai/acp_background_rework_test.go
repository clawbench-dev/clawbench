package ai

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/require"

	"clawbench/internal/ai/acptest"
	"clawbench/internal/cardreq"
	"clawbench/internal/model"
)

// recordAdoptedTurns consumes adopted turns the way the service does: one
// goroutine per turn that reads until the terminal event. hold delays the
// first turn's consumer.
func recordAdoptedTurns(t *testing.T, hold <-chan struct{}) <-chan string {
	t.Helper()
	replies := make(chan string, 4)
	SetBackgroundTurnCallback(func(ctx context.Context, _ string, events <-chan StreamEvent, end func()) {
		defer end()
		<-hold
		text := ""
		for {
			select {
			case ev := <-events:
				switch ev.Type {
				case "content":
					text += ev.Content
				case "done", "error":
					replies <- text + "|" + ev.Type + ev.Reason
					return
				}
			case <-ctx.Done():
				replies <- text + "|abandoned"
				return
			}
		}
	})
	t.Cleanup(func() { SetBackgroundTurnCallback(nil) })
	return replies
}

func sendBackgroundText(t *testing.T, conn *ACPConn, text string) {
	t.Helper()
	require.NoError(t, conn.client.SessionUpdate(t.Context(), acp.SessionNotification{
		SessionId: "s", Update: agentTextUpdate(text),
	}))
}

func sendToolFrame(send func(string), id, meta string) {
	send(fmt.Sprintf(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call","toolCallId":%q,"status":"in_progress","title":"Bash","rawInput":{"command":"run %s"},"_meta":{"claudeCode":{%s}}}}}`, id, id, meta))
}

func detachedPrompt(t *testing.T, conn *ACPConn, requests <-chan backgroundPromptRequest, send func(string), launch func()) {
	t.Helper()
	done := startBackgroundPrompt(t.Context(), conn, make(chan StreamEvent, 64))
	id := (<-requests).ID
	if launch != nil {
		launch()
	}
	send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":1,"outputTokens":1,"totalTokens":2}}}`, id))
	require.NoError(t, <-done)
}

// Two tasks that finish together make the agent run two turns back to back.
// The second starts while the first one's reply is still being written.
func TestAdoptedTurnsBackToBackKeepBothReplies(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn, requests, send := backgroundPromptPeer(t, true)
		detachedPrompt(t, conn, requests, send, nil)
		hold := make(chan struct{})
		replies := recordAdoptedTurns(t, hold)

		for _, turn := range []string{"first", "second", "third"} {
			sendBackgroundEdge(conn, turn, "turn", "started")
			for range streamChanSize {
				sendBackgroundText(t, conn, ".")
			}
			sendBackgroundText(t, conn, turn)
			sendBackgroundEdge(conn, turn, "", "completed")
		}
		synctest.Wait()
		require.True(t, conn.HasBackgroundWork(), "an unwritten reply still needs this session")
		_, ok := conn.ReserveHistorySync()
		require.False(t, ok)

		// The agent has sent everything, so losing it must not lose the replies.
		conn.mu.Lock()
		conn.clearBackgroundStateLocked()
		conn.mu.Unlock()
		close(hold)
		for _, turn := range []string{"first", "second", "third"} {
			reply := <-replies
			require.Contains(t, reply, turn+"|done")
			require.Len(t, reply, streamChanSize+len(turn+"|done"))
		}
		synctest.Wait()
		require.False(t, conn.HasBackgroundWork())
	})
}

// The user's next message can take the route while the report still waits for
// the previous run to be released. What it said by then must not vanish.
func TestAdoptedTurnTakenOverKeepsItsText(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn, requests, send := backgroundPromptPeer(t, true)
		detachedPrompt(t, conn, requests, send, nil)
		hold := make(chan struct{})
		replies := recordAdoptedTurns(t, hold)
		sendBackgroundEdge(conn, "report", "turn", "started")
		sendBackgroundText(t, conn, "head")
		detachedPrompt(t, conn, requests, send, func() { sendBackgroundText(t, conn, "tail") })
		close(hold)
		require.Equal(t, "head|done", <-replies)
		synctest.Wait()
	})
}

func TestAdoptedTurnAfterStallAndOnDisconnect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn, requests, send := backgroundPromptPeer(t, true)
		detachedPrompt(t, conn, requests, send, nil)
		hold := make(chan struct{})
		replies := recordAdoptedTurns(t, hold)

		// A detached subagent's tool was left open: it must not disarm the watchdog.
		conn.SetToolInFlight(true)
		sendBackgroundEdge(conn, "stuck", "turn", "started")
		require.False(t, conn.toolInFlight.Load())
		conn.client.mu.Lock()
		stuck := conn.client.backgroundTurns["s"].Turn()
		conn.client.mu.Unlock()
		conn.client.terminateStalledBackgroundTurn("s", stuck)

		sendBackgroundEdge(conn, "stopped", "turn", "started")
		sendBackgroundText(t, conn, "partial")
		sendBackgroundEdge(conn, "stopped", "", "stopped")

		sendBackgroundEdge(conn, "live", "turn", "started")
		close(hold)
		require.Equal(t, "|done"+ReasonStalled, <-replies)
		require.Equal(t, "partial|done"+ReasonBackgroundStopped, <-replies, "an agent-stopped reply has its own reason")
		conn.mu.Lock()
		conn.clearBackgroundStateLocked()
		conn.mu.Unlock()
		require.Equal(t, "|abandoned", <-replies)
		synctest.Wait()
	})
}

func TestRepeatedStartDoesNotReviveFinishedTask(t *testing.T) {
	conn := &ACPConn{}
	conn.client = newConnClient(conn)
	conn.client.activeSessionID = "s"
	sendBackgroundEdge(conn, "shell", "shell", "started")
	require.True(t, conn.HasBackgroundWork())
	sendBackgroundEdge(conn, "shell", "", "completed")
	sendBackgroundEdge(conn, "shell", "shell", "started")
	require.False(t, conn.HasBackgroundWork())
	require.False(t, conn.backgroundTasksRunning.Load())
}

func TestRepeatedStartDoesNotReviveFinishedTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn, requests, send := backgroundPromptPeer(t, true)
		detachedPrompt(t, conn, requests, send, nil)
		hold := make(chan struct{})
		close(hold)
		replies := recordAdoptedTurns(t, hold)

		sendBackgroundEdge(conn, "report", "turn", "started")
		sendBackgroundText(t, conn, "once")
		sendBackgroundEdge(conn, "report", "", "completed")
		require.Equal(t, "once|done", <-replies)
		synctest.Wait()
		require.False(t, conn.HasBackgroundWork())

		sendBackgroundEdge(conn, "report", "turn", "started")
		synctest.Wait()
		require.False(t, conn.HasBackgroundWork(), "a repeated turn announcement must not open a second turn")
	})
}

// openPermission sends a request for id, as an agent does that leaves out the
// tool's input, and returns the card once it is open.
func openPermission(t *testing.T, conn *ACPConn, id string) (cardreq.PendingCard, <-chan acp.RequestPermissionResponse) {
	t.Helper()
	request := permissionRequest()
	request.SessionId = "s"
	request.ToolCall = acp.ToolCallUpdate{ToolCallId: acp.ToolCallId(id), Title: acptest.Patch("Bash")}
	answered := make(chan acp.RequestPermissionResponse, 1)
	go func() {
		response, err := conn.client.RequestPermission(t.Context(), request)
		if err == nil {
			answered <- response
		}
	}()
	synctest.Wait()
	for _, card := range cardreq.Default().PendingBySession("chat") {
		if card.CardID == permissionCardID("chat", id) {
			return card, answered
		}
	}
	t.Fatalf("no card for %s", id)
	return cardreq.PendingCard{}, nil
}

// A background subagent asks on its own schedule. Its card must survive the end
// of whichever turn happens to be on screen, and still say what will run.
func TestBackgroundSubagentPermissionOutlivesTurns(t *testing.T) {
	cardreq.Default().ResetForTest()
	owner := "turn-1"
	cardreq.SetOwnerLookup(func(string) string { return owner })
	t.Cleanup(func() {
		cardreq.SetOwnerLookup(nil)
		cardreq.Default().ResetForTest()
	})
	synctest.Test(t, func(t *testing.T) {
		conn, requests, send := backgroundPromptPeer(t, true)
		var early <-chan acp.RequestPermissionResponse
		detachedPrompt(t, conn, requests, send, func() {
			sendToolFrame(send, "foreground", "")
			sendBackgroundSubagent(send)
			sendToolFrame(send, "child", `"parentToolUseId":"agent"`)
			sendToolFrame(send, "waiting", `"parentToolUseId":"agent"`)
			synctest.Wait()
			openPermission(t, conn, "foreground")
			_, early = openPermission(t, conn, "child")
		})
		require.Equal(t, 1, cardreq.Default().CancelByOwner(owner), "only the turn's own request ends with it")
		require.Empty(t, early)
		require.Empty(t, conn.client.subagentToolParents, "parent links end with their turn")

		owner = "turn-2"
		next := startBackgroundPrompt(t.Context(), conn, make(chan StreamEvent, 64))
		id := (<-requests).ID
		card, _ := openPermission(t, conn, "waiting")
		require.Equal(t, "run waiting", card.Detail, "the new turn must not drop a waiting tool's input")
		sendToolFrame(send, "nested", `"parentToolUseId":"waiting"`)
		synctest.Wait()
		card, late := openPermission(t, conn, "nested")
		require.Equal(t, "run nested", card.Detail)
		require.Zero(t, cardreq.Default().CancelByOwner(owner))
		require.NoError(t, cardreq.Default().Settle("chat", card.CardID, []model.CardAnswer{{ID: "decision", Selected: []string{"allow-once"}}}))
		require.EqualValues(t, "allow-once", (<-late).Outcome.Selected.OptionId)

		send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":1,"outputTokens":1,"totalTokens":2}}}`, id))
		require.NoError(t, <-next)
		cardreq.Default().ResetForTest()
	})
}

// However the turn that launched a subagent ends, the subagent's later frames
// belong to no reply.
func TestSubagentStaysDetachedHoweverItsTurnEnds(t *testing.T) {
	for _, mode := range []string{"adopted", "taken over", "cancelled", "cruise"} {
		t.Run(mode, func(t *testing.T) {
			SetSessionCruiseGetter(func(string) bool { return mode == "cruise" })
			t.Cleanup(func() { SetSessionCruiseGetter(func(string) bool { return false }) })
			synctest.Test(t, func(t *testing.T) {
				conn, requests, send := backgroundPromptPeer(t, true)
				switch mode {
				case "adopted", "taken over":
					detachedPrompt(t, conn, requests, send, nil)
					hold := make(chan struct{})
					close(hold)
					replies := recordAdoptedTurns(t, hold)
					sendBackgroundEdge(conn, "review", "turn", "started")
					sendBackgroundSubagent(send)
					synctest.Wait()
					require.True(t, conn.backgroundSubagentStarted.Load())
					if mode == "adopted" {
						sendBackgroundEdge(conn, "review", "", "completed")
						<-replies
					}
				case "cancelled":
					ctx, cancel := context.WithCancel(t.Context())
					done := startBackgroundPrompt(ctx, conn, make(chan StreamEvent, 16))
					<-requests
					sendBackgroundSubagent(send)
					synctest.Wait()
					cancel()
					require.ErrorIs(t, <-done, context.Canceled)
				case "cruise":
					done := startBackgroundPrompt(t.Context(), conn, make(chan StreamEvent, 16))
					id := (<-requests).ID
					sendBackgroundSubagent(send)
					send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}`, id))
					synctest.Wait()
					sendBackgroundEdge(conn, "review", "turn", "started")
					sendBackgroundText(t, conn, "report")
					sendBackgroundEdge(conn, "review", "", "completed")
					require.NoError(t, <-done)
				}
				events := make(chan StreamEvent, 16)
				next := startBackgroundPrompt(t.Context(), conn, events)
				request := <-requests
				for request.Method != "session/prompt" { // the cancel of the previous one
					request = <-requests
				}
				id := request.ID
				sendToolFrame(send, "child", `"parentToolUseId":"agent"`)
				synctest.Wait()
				require.Empty(t, events, "a detached subagent wrote into another reply")
				require.False(t, conn.toolInFlight.Load())
				send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":1,"outputTokens":1,"totalTokens":2}}}`, id))
				require.NoError(t, <-next)
			})
		})
	}
}

// A task posted into a chat is settled by its own turn, so that turn waits like
// a cruise does, and the session's other turns still do not.
func TestAwaitBackgroundKeepsTaskTurnOpen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn, requests, send := backgroundPromptPeer(t, true)
		done := make(chan error, 1)
		go func() {
			done <- conn.Prompt(t.Context(), []acp.ContentBlock{acp.TextBlock("task")}, make(chan StreamEvent, 16), ChatRequest{AwaitBackground: true})
		}()
		id := (<-requests).ID
		sendBackgroundEdge(conn, "shell", "shell", "started")
		send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":1,"outputTokens":1,"totalTokens":2}}}`, id))
		synctest.Wait()
		require.Empty(t, done)
		sendBackgroundEdge(conn, "shell", "", "completed")
		sendBackgroundEdge(conn, "review", "turn", "started")
		sendBackgroundEdge(conn, "review", "", "completed")
		require.NoError(t, <-done)
	})
}

// Stopping a turn that waits for its own work used to kill the process. That is
// only acceptable while nothing else depends on it.
func TestStopWhileAwaitingSparesEarlierTasks(t *testing.T) {
	for _, earlier := range []bool{false, true} {
		t.Run(fmt.Sprint(earlier), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				conn, requests, send := backgroundPromptPeer(t, true)
				detachedPrompt(t, conn, requests, send, func() {
					if earlier {
						sendBackgroundEdge(conn, "earlier", "shell", "started")
					}
				})
				ctx, stop := context.WithCancelCause(t.Context())
				defer stop(nil)
				done := make(chan error, 1)
				go func() {
					done <- conn.Prompt(ctx, []acp.ContentBlock{acp.TextBlock("task")}, make(chan StreamEvent, 16), ChatRequest{AwaitBackground: true})
				}()
				id := (<-requests).ID
				sendBackgroundEdge(conn, "own", "shell", "started")
				send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn","usage":{"inputTokens":1,"outputTokens":1,"totalTokens":2}}}`, id))
				synctest.Wait()
				stop(ErrUserStoppedTurn)
				require.Error(t, <-done)
				require.Equal(t, earlier, conn.IsAlive())
				require.Equal(t, earlier, conn.HasBackgroundWork())
				// Inside synctest.Test the clock is fake: this advances virtual
				// time deterministically (a poll loop would never let it move).
				time.Sleep(time.Second)
			})
		})
	}
}

// A task can finish right after the agent answers the prompt, before the
// goroutine waiting for that answer runs. The report is still to come.
func TestTaskFinishedRightAfterReplyStillAwaitsReport(t *testing.T) {
	lines := []string{
		`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"async_task_spawned","asyncTaskId":"early","taskType":"shell"}}}`,
		`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"async_task_spawned","asyncTaskId":"late","taskType":"shell"}}}`,
		`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"async_task_state_update","asyncTaskId":"early","state":"completed"}}}`,
		`{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn"}}`,
		`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"async_task_state_update","asyncTaskId":"late","state":"completed"}}}`,
	}
	filter := newACPStdoutFilter(strings.NewReader(strings.Join(lines, "\n") + "\n"))
	defer filter.Close()
	work := newPromptBackgroundWork()
	work.expectFollowup = true
	scanner := bufio.NewScanner(filter)
	for _, wantFollowup := range []bool{false, false, false, false, true} {
		require.True(t, scanner.Scan())
		var frame struct {
			Params struct {
				Update struct {
					Meta map[string]map[string]any `json:"_meta"`
				} `json:"update"`
			} `json:"params"`
		}
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &frame))
		if e := frame.Params.Update.Meta[backgroundEventKey]; e != nil {
			work.observeTo(e["id"].(string), e["kind"].(string), e["state"].(string), "", "", int(e["replies"].(float64)), func(StreamEvent) {}, nil)
		}
		require.Equal(t, wantFollowup, work.followup)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, work.waitFor(ctx, nil, false, true), context.Canceled)
}

// The next report can ask for permission while the previous one is still being
// written. The previous one's end must not refuse it.
func TestAdoptedTurnPermissionIsNotOwnedByThePreviousRun(t *testing.T) {
	cardreq.Default().ResetForTest()
	cardreq.SetOwnerLookup(func(string) string { return "previous" })
	t.Cleanup(func() {
		cardreq.SetOwnerLookup(nil)
		cardreq.Default().ResetForTest()
	})
	synctest.Test(t, func(t *testing.T) {
		conn, requests, send := backgroundPromptPeer(t, true)
		detachedPrompt(t, conn, requests, send, nil)
		hold := make(chan struct{})
		replies := recordAdoptedTurns(t, hold)
		sendBackgroundEdge(conn, "report", "turn", "started")
		sendToolFrame(send, "plain", "")
		synctest.Wait()
		openPermission(t, conn, "plain")
		require.Zero(t, cardreq.Default().CancelByOwner("previous"))
		cardreq.Default().ResetForTest()
		sendBackgroundEdge(conn, "report", "", "completed")
		close(hold)
		<-replies
		synctest.Wait()
	})
}

// A frame that found its route before the turn ended still reaches the reply.
func TestTerminalEventWaitsForFramesOnTheirWay(t *testing.T) {
	out := make(chan StreamEvent, 4)
	pump := newEventPump(out)
	pump.beginFrame()
	pump.beginFrame()
	pump.finish(StreamEvent{Type: "done"})
	pump.push(StreamEvent{Type: "content"})
	pump.endFrame(nil)
	require.Len(t, out, 1)
	pump.push(StreamEvent{Type: "content"})
	pump.endFrame(nil)
	require.Equal(t, "content", (<-out).Type)
	require.Equal(t, "content", (<-out).Type)
	require.Equal(t, "done", (<-out).Type)
}

func TestEventPumpKeepsTerminalEventAtHardCap(t *testing.T) {
	pump := newEventPump(make(chan StreamEvent))
	pump.draining = true
	pump.queue = make([]StreamEvent, eventPumpHardCap)
	pump.push(StreamEvent{Type: "content"})
	require.Len(t, pump.queue, eventPumpHardCap)
	pump.finish(StreamEvent{Type: "done"})
	require.Equal(t, "done", pump.queue[eventPumpHardCap].Type)
}
