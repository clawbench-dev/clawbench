package service

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"clawbench/internal/ai"
	"clawbench/internal/store"
	"clawbench/internal/testfixtures"
	"clawbench/internal/ws"
)

// noHandoff is what the agent layer passes for a turn it does not hold open.
var noHandoff context.Context

func TestRunBackgroundTurnWaitsForForegroundRelease(t *testing.T) {
	testfixtures.GroupDB(t)
	t.Cleanup(cleanupAllSessionState)
	const sid = "bg-handoff"
	insertBackgroundTurnSession(t, sid)
	ai.GetACPConnManager()
	if !SessionDetachesBackgroundWork(sid) || SessionDetachesBackgroundWork("absent") {
		t.Fatal("detach policy must require an ordinary persisted chat")
	}
	synctest.Test(t, func(t *testing.T) {
		run, ok := TryClaimSessionRun(sid)
		if !ok {
			t.Fatal("failed to claim foreground runner")
		}
		events := make(chan ai.StreamEvent, 3)
		events <- ai.StreamEvent{Type: "content", Content: "first "}
		events <- ai.StreamEvent{Type: "content", Content: "second"}
		events <- ai.StreamEvent{Type: "done"}
		done := make(chan struct{})
		go RunBackgroundTurn(t.Context(), sid, events, func() { close(done) })
		synctest.Wait()
		if len(events) != 3 {
			t.Fatal("adoption consumed frames before the foreground released its runner")
		}
		FinishClaimedSessionRun(run, sid)
		<-done
	})
	var content string
	if err := store.ReadDB().QueryRow(
		`SELECT content FROM chat_history WHERE session_id = ? AND role = 'assistant'`, sid,
	).Scan(&content); err != nil || !strings.Contains(content, "first second") {
		t.Fatalf("follow-up content = %q, err = %v", content, err)
	}
}

func TestBackgroundHandoffExitsWithoutTakingNewRunner(t *testing.T) {
	for _, reason := range []string{"disconnect", "cancel"} {
		t.Run(reason, func(t *testing.T) {
			t.Cleanup(cleanupAllSessionState)
			synctest.Test(t, func(t *testing.T) {
				const sid = "bg-handoff-busy"
				run, _ := submitRunner(sid)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				claimed := make(chan bool, 1)
				go func() {
					// The agent is still running the turn, so a stop covers it.
					_, _, ok := claimBackgroundRunner(ctx, sid, func() bool { return true })
					claimed <- ok
				}()
				synctest.Wait()
				if reason == "disconnect" {
					cancel()
				} else {
					takeRunner(sid, true)
					FinishClaimedSessionRun(run, sid)
				}
				if <-claimed {
					t.Fatal("background work claimed the session")
				}
			})
		})
	}
}

// A report that is already complete waits for as long as it takes: behind a
// long user turn, behind the next one, and past a stop that was aimed at them.
func TestFinishedBackgroundReplyWaitsForItsTurn(t *testing.T) {
	t.Cleanup(cleanupAllSessionState)
	synctest.Test(t, func(t *testing.T) {
		const sid = "bg-handoff-late"
		first, _ := submitRunner(sid)
		claimed := make(chan context.Context, 1)
		go func() {
			owner, _, _ := claimBackgroundRunner(t.Context(), sid, func() bool { return false })
			claimed <- owner
		}()
		// Inside synctest.Test the clock is fake: this sleep advances virtual
		// time and blocks until every goroutine is idle, so it is deterministic
		// (not a timing guess). A polling loop would never let time advance.
		time.Sleep(time.Hour)
		registryMu.Lock()
		beginRetireLocked(registry[sid], false)
		second := registerRunnerLocked(sid)
		registryMu.Unlock()
		FinishClaimedSessionRun(first, sid)
		time.Sleep(time.Hour) // fake-clock advance, see above
		if len(claimed) != 0 {
			t.Fatal("claimed a session that the next user turn owns")
		}

		takeRunner(sid, true)
		synctest.Wait()
		if len(claimed) != 0 {
			t.Fatal("claimed before the stopped run settled its queue and terminal event")
		}
		FinishClaimedSessionRun(second, sid)
		owner := <-claimed
		if owner == nil {
			t.Fatal("a finished reply was dropped")
		}

		// The runs that are over cannot end this one.
		ConcludeSessionRun(first, sid)()
		FinishClaimedSessionRun(second, sid)
		if !IsSessionRunning(sid) || owner.Err() != nil {
			t.Fatal("an earlier run ended the background turn")
		}
		FinishClaimedSessionRun(owner, sid)
	})
}

// The end of a user run is announced before a waiting background turn announces
// its start. The other way round, clients would show the session as idle and
// the background turn would find its terminal push already used up.
func TestBackgroundTurnStartsAfterTerminalEvent(t *testing.T) {
	t.Cleanup(cleanupAllSessionState)
	for _, retired := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			const sid = "bg-terminal-order"
			run, _ := submitRunner(sid)
			claimed := make(chan context.Context, 1)
			claim := func() {
				owner, _, _ := claimBackgroundRunner(t.Context(), sid, nil)
				claimed <- owner
			}
			if retired {
				// The drain loop found its queue empty; the turn arrives now.
				if !retireRunner(sid) {
					t.Fatal("runner did not retire")
				}
				go claim()
			} else {
				go claim()
				synctest.Wait()
			}
			settled := ConcludeSessionRun(run, sid)
			if IsSessionRunning(sid) {
				t.Fatal("session still running when its terminal event goes out")
			}
			synctest.Wait()
			if len(claimed) != 0 {
				t.Fatal("the background turn overtook the terminal event")
			}
			settled()
			if owner := <-claimed; owner == nil || !IsSessionRunning(sid) {
				t.Fatal("background turn did not start")
			} else {
				FinishClaimedSessionRun(owner, sid)
			}
		})
	}
}

// A stopped report drops the queue of that moment, exactly like a stopped user
// turn, and leaves no cancel reason behind for the next reply.
func TestStoppedBackgroundTurnSettlesQueueAndReason(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		started, interrupted bool
	}{
		{name: "before the first frame"},
		{name: "while replying", started: true},
		{name: "interrupted", started: true, interrupted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testfixtures.GroupDB(t)
			cleanupAllSessionState()
			t.Cleanup(cleanupAllSessionState)
			ai.GetACPConnManager()
			calls := stubConsumer(t)
			const sid = "bg-turn-stop-queue"
			insertBackgroundTurnSession(t, sid)

			events := make(chan ai.StreamEvent, 1)
			if tc.started {
				events <- ai.StreamEvent{Type: "content", Content: "partial"}
			}
			finished := make(chan struct{})
			go func() {
				RunBackgroundTurn(t.Context(), sid, events, nil)
				close(finished)
			}()
			waitFor := func(what string, ok func() bool) {
				t.Helper()
				for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatalf("timed out waiting for %s", what)
					}
				}
			}
			waitFor("the turn to start", func() bool {
				var rows int
				_ = store.ReadDB().QueryRow(`SELECT COUNT(*) FROM chat_history WHERE session_id = ?`, sid).Scan(&rows)
				return IsSessionRunning(sid) && (!tc.started || rows > 0)
			})
			if _, err := AddQueuedMessage(GetSessionProjectPathAnyPath(sid), "codebuddy", sid, "queued", nil, "q-old", ""); err != nil {
				t.Fatal(err)
			}
			if tc.interrupted {
				turnID, _ := CurrentTurnID(sid)
				if !InterruptSessionTurnIfCurrent(sid, turnID) {
					t.Fatal("turn was not interrupted")
				}
			} else {
				CancelSession(sid)
			}
			<-finished

			if reason := GetCancelReason(sid); reason != "" {
				t.Fatalf("cancel reason %q left for the next reply", reason)
			}
			if tc.interrupted {
				if len(*calls) != 1 || (*calls)[0].Message != "queued" {
					t.Fatalf("interrupt must go on with the queued message, launched %+v", *calls)
				}
				return
			}
			if n := GetQueuedCount(sid); n != 0 || len(*calls) != 0 {
				t.Fatalf("stop left %d queued and launched %d", n, len(*calls))
			}
		})
	}
}

// A report can end by itself while the user is stopping it. The stop's reason
// must not wait there for the next reply, and only the messages queued before
// the stop go.
func TestReportEndingDuringStopSettlesAfterIt(t *testing.T) {
	testfixtures.GroupDB(t)
	cleanupAllSessionState()
	t.Cleanup(cleanupAllSessionState)
	const sid = "bg-turn-stop-race"
	insertBackgroundTurnSession(t, sid)
	queue := func(id string) {
		t.Helper()
		if _, err := AddQueuedMessage(GetSessionProjectPathAnyPath(sid), "codebuddy", sid, id, nil, id, ""); err != nil {
			t.Fatal(err)
		}
	}
	queue("q-old")
	stopping, proceed := make(chan struct{}), make(chan struct{})
	owner, _, _ := claimBackgroundRunner(t.Context(), sid, func() bool {
		close(stopping)
		<-proceed
		return true
	})
	go CancelSession(sid)
	<-stopping
	queue("q-new")

	reaped := false
	reaper := &QueueReaper{grace: -time.Hour, reapFn: func(string) bool { reaped = true; return true }}
	reaper.reap()
	if reaped {
		t.Fatal("queue picked up while the stop was settling")
	}

	settled := make(chan struct{})
	go func() {
		settleBackgroundRun(owner, sid, RunResult{}, true)
		close(settled)
	}()
	select {
	case <-settled:
		t.Fatal("settled before the stop was through")
	case <-time.After(50 * time.Millisecond):
	}
	close(proceed)
	<-settled
	if reason := GetCancelReason(sid); reason != "" {
		t.Fatalf("cancel reason %q left for the next reply", reason)
	}
	if ids, err := GetQueuedQueueIDs(sid); err != nil || len(ids) != 1 || ids[0] != "q-new" {
		t.Fatalf("queue = %v, err = %v", ids, err)
	}
	reaper.reap()
	if !reaped {
		t.Fatal("a settled stop still blocks the queue")
	}
}

// A repeated stop finds no runner. It must not release a run that has yet to
// send its terminal event.
func TestLateStopLeavesSettlingRunAlone(t *testing.T) {
	cleanupAllSessionState()
	t.Cleanup(cleanupAllSessionState)
	const sid = "bg-turn-late-stop"
	owner, _ := TryClaimSessionRun(sid)
	settled := ConcludeSessionRun(owner, sid)
	CancelSession(sid)
	claimed := make(chan struct{})
	go func() {
		claimBackgroundRunner(t.Context(), sid, nil)
		close(claimed)
	}()
	select {
	case <-claimed:
		t.Fatal("the next turn started before the previous one had settled")
	case <-time.After(50 * time.Millisecond):
	}
	settled()
	<-claimed
}

func TestDropQueuedMessagesSparesLaterOnes(t *testing.T) {
	testfixtures.GroupDB(t)
	const sid = "bg-turn-drop"
	insertBackgroundTurnSession(t, sid)
	for _, id := range []string{"q-old", "q-new"} {
		if _, err := AddQueuedMessage(GetSessionProjectPathAnyPath(sid), "codebuddy", sid, id, nil, id, ""); err != nil {
			t.Fatal(err)
		}
	}
	dropQueuedMessages(sid, []string{"q-old", "q-already-gone"})
	if ids, err := GetQueuedQueueIDs(sid); err != nil || len(ids) != 1 || ids[0] != "q-new" {
		t.Fatalf("queue = %v, err = %v", ids, err)
	}
}

// With nothing queued, a finished report leaves the session idle for clients:
// "completed" is the last thing they hear.
func TestFinishedBackgroundTurnIsTheLastWord(t *testing.T) {
	for _, reply := range []bool{true, false} {
		testfixtures.GroupDB(t)
		cleanupAllSessionState()
		t.Cleanup(cleanupAllSessionState)
		origMgr := ws.GetManager()
		mgr := ws.NewManagerForTest()
		ws.SetManagerForTest(mgr)
		t.Cleanup(func() { ws.SetManagerForTest(origMgr) })
		var writeMu sync.Mutex
		sub := mgr.Subscribe(nil, &writeMu, "bg-last-word", "")
		const sid = "bg-turn-last-word"
		insertBackgroundTurnSession(t, sid)

		events := make(chan ai.StreamEvent, 2)
		if reply {
			events <- ai.StreamEvent{Type: "content", Content: "report"}
		}
		events <- ai.StreamEvent{Type: "done"}
		RunBackgroundTurn(t.Context(), sid, events, nil)

		var statuses []string
		for _, ev := range sub.GetBufferedEvents() {
			if data, ok := ev.Data.(*ws.SessionUpdateData); ok && ev.Event == "session_update" {
				statuses = append(statuses, data.Status)
			}
		}
		if len(statuses) < 2 || statuses[0] != "running" || statuses[len(statuses)-1] != "completed" || slices.Contains(statuses[1:], "running") {
			t.Fatalf("reply=%v: session statuses = %v", reply, statuses)
		}
	}
}

// background_turn_test.go covers the service half of issue #644: a turn the
// AGENT started on its own (CodeBuddy background_drain) must land in the
// timeline as an ordinary assistant reply.
//
// The AI layer's half (detecting the announcement and routing the frames) is
// covered in internal/ai/acp_background_turn_test.go.

// insertBackgroundTurnSession creates an ordinary chat session row for the
// project so the adopted turn has a timeline to write to.
func insertBackgroundTurnSession(t *testing.T, sessionID string) {
	t.Helper()
	project := t.TempDir()
	projectID, err := store.ProjectIDForPath(project)
	if err != nil {
		t.Fatalf("ProjectIDForPath: %v", err)
	}
	if _, err := store.WriteExec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, agent_id) VALUES (?, ?, 'codebuddy', 'bg', '')`,
		sessionID, projectID,
	); err != nil {
		t.Fatalf("insert session: %v", err)
	}
}

func TestRunBackgroundTurn_PersistsAgentInitiatedTurn(t *testing.T) {
	testfixtures.GroupDB(t)
	cleanupAllSessionState()
	t.Cleanup(cleanupAllSessionState)

	const sid = "bg-turn-session"
	insertBackgroundTurnSession(t, sid)

	events := make(chan ai.StreamEvent, 8)
	events <- ai.StreamEvent{Type: "content", Content: "后台任务完成了"}
	events <- ai.StreamEvent{Type: "done"}
	close(events)

	ended := 0
	RunBackgroundTurn(noHandoff, sid, events, func() { ended++ })

	if ended != 1 {
		t.Fatalf("route release called %d times, want exactly once", ended)
	}
	if IsSessionRunning(sid) {
		t.Fatal("session left running after the adopted turn finished")
	}

	var content string
	var streaming int
	if err := store.ReadDB().QueryRow(
		`SELECT content, streaming FROM chat_history WHERE session_id = ? AND role = 'assistant' ORDER BY id DESC LIMIT 1`,
		sid,
	).Scan(&content, &streaming); err != nil {
		t.Fatalf("assistant row not written: %v", err)
	}
	if streaming != 0 {
		t.Fatal("assistant row left streaming after the turn finished")
	}
	if !strings.Contains(content, "后台任务完成了") {
		t.Fatalf("assistant row does not carry the turn's content: %s", content)
	}
}

// TestRunBackgroundTurn_SkipsWhenSessionBusy: the agent's premise is that the
// session is idle. If a user turn claimed it first, the adopted turn must not
// open a second placeholder on the same timeline.
func TestRunBackgroundTurn_SkipsWhenSessionBusy(t *testing.T) {
	testfixtures.GroupDB(t)
	cleanupAllSessionState()
	t.Cleanup(cleanupAllSessionState)

	const sid = "bg-turn-busy"
	insertBackgroundTurnSession(t, sid)

	if !TrySetSessionRunning(sid) {
		t.Fatal("could not claim the session for the test")
	}
	t.Cleanup(func() { SetSessionRunning(sid, false, true) })

	events := make(chan ai.StreamEvent, 8)
	events <- ai.StreamEvent{Type: "content", Content: "should be dropped"}
	events <- ai.StreamEvent{Type: "done"}
	close(events)

	RunBackgroundTurn(noHandoff, sid, events, nil)

	var count int
	if err := store.ReadDB().QueryRow(
		`SELECT COUNT(*) FROM chat_history WHERE session_id = ? AND role = 'assistant'`, sid,
	).Scan(&count); err != nil {
		t.Fatalf("count assistant rows: %v", err)
	}
	if count != 0 {
		t.Fatalf("wrote %d assistant rows for a session owned by a live turn", count)
	}
}

// TestRunBackgroundTurn_GroupMemberWritesToGroupTimeline: a member row is a
// hidden connection binding, so its background turn must land on the GROUP
// timeline and carry the speaker, or the user would never see it.
func TestRunBackgroundTurn_GroupMemberWritesToGroupTimeline(t *testing.T) {
	testfixtures.GroupDB(t)
	cleanupAllSessionState()
	t.Cleanup(cleanupAllSessionState)

	project := t.TempDir()
	if _, err := store.ProjectIDForPath(project); err != nil {
		t.Fatalf("ProjectIDForPath: %v", err)
	}
	groupID, memberID, err := CreateGroup(project, "讨论组", "codebuddy", "agent-host", "Host")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}

	events := make(chan ai.StreamEvent, 8)
	events <- ai.StreamEvent{Type: "content", Content: "成员的产出"}
	events <- ai.StreamEvent{Type: "done"}
	close(events)

	RunBackgroundTurn(noHandoff, memberID, events, nil)

	var content, agentID string
	if err := store.ReadDB().QueryRow(
		`SELECT content, agent_id FROM chat_history WHERE session_id = ? AND role = 'assistant' ORDER BY id DESC LIMIT 1`,
		groupID,
	).Scan(&content, &agentID); err != nil {
		t.Fatalf("assistant row not written to the group timeline: %v", err)
	}
	if !strings.Contains(content, "成员的产出") {
		t.Fatalf("group timeline row does not carry the turn's content: %s", content)
	}
	if agentID != memberID {
		t.Fatalf("speaker attribution = %q, want the member row %q", agentID, memberID)
	}
}

// TestRunBackgroundTurn_SkipsWhileGroupDiscussionRuns: a group run registers its
// runner under the GROUP id, so the member-row claim would succeed and inject
// this turn into the middle of a discussion.
func TestRunBackgroundTurn_SkipsWhileGroupDiscussionRuns(t *testing.T) {
	testfixtures.GroupDB(t)
	cleanupAllSessionState()
	t.Cleanup(cleanupAllSessionState)

	project := t.TempDir()
	if _, err := store.ProjectIDForPath(project); err != nil {
		t.Fatalf("ProjectIDForPath: %v", err)
	}
	groupID, memberID, err := CreateGroup(project, "讨论组", "codebuddy", "agent-host", "Host")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if !TrySetSessionRunning(groupID) {
		t.Fatal("could not claim the group for the test")
	}
	t.Cleanup(func() { SetSessionRunning(groupID, false, true) })

	events := make(chan ai.StreamEvent, 8)
	events <- ai.StreamEvent{Type: "content", Content: "should be dropped"}
	events <- ai.StreamEvent{Type: "done"}
	close(events)

	RunBackgroundTurn(noHandoff, memberID, events, nil)

	var count int
	if err := store.ReadDB().QueryRow(
		`SELECT COUNT(*) FROM chat_history WHERE session_id = ? AND role = 'assistant'`, groupID,
	).Scan(&count); err != nil {
		t.Fatalf("count assistant rows: %v", err)
	}
	if count != 0 {
		t.Fatalf("wrote %d rows into a group whose discussion is running", count)
	}
}

// TestRunBackgroundTurn_CancelledTurnClosesBubble: the user can stop a turn the
// agent started. The turn must end (not wait for its backstop timeout) and the
// partial content must be finalized rather than left streaming.
func TestRunBackgroundTurn_CancelledTurnClosesBubble(t *testing.T) {
	testfixtures.GroupDB(t)
	cleanupAllSessionState()
	t.Cleanup(cleanupAllSessionState)

	const sid = "bg-turn-cancel"
	insertBackgroundTurnSession(t, sid)

	events := make(chan ai.StreamEvent, 8)
	events <- ai.StreamEvent{Type: "content", Content: "partial answer"}
	// No terminal event: the turn is cancelled instead.

	finished := make(chan struct{})
	go func() {
		RunBackgroundTurn(noHandoff, sid, events, nil)
		close(finished)
	}()

	// Wait until the streaming placeholder exists, then cancel as the user would.
	deadline := time.Now().Add(3 * time.Second)
	for {
		var n int
		if err := store.ReadDB().QueryRow(
			`SELECT COUNT(*) FROM chat_history WHERE session_id = ? AND streaming = 1`, sid,
		).Scan(&n); err == nil && n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("streaming placeholder never appeared")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !CancelSession(sid) {
		t.Fatal("CancelSession reported no runner")
	}

	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled background turn did not end")
	}

	var streaming int
	if err := store.ReadDB().QueryRow(
		`SELECT streaming FROM chat_history WHERE session_id = ? AND role = 'assistant' ORDER BY id DESC LIMIT 1`,
		sid,
	).Scan(&streaming); err != nil {
		t.Fatalf("assistant row missing: %v", err)
	}
	if streaming != 0 {
		t.Fatal("cancelled turn left its row streaming")
	}

	// The cancel path must NOT report a completion: the user just stopped it,
	// and a "completed" notification would contradict what they saw.
	var completed int
	if err := store.ReadDB().QueryRow(
		`SELECT COUNT(*) FROM notifications WHERE subject_id = ? AND event_type = 'completed'`, sid,
	).Scan(&completed); err != nil {
		t.Fatalf("count notifications: %v", err)
	}
	if completed != 0 {
		t.Fatalf("cancelled turn logged %d completion notification(s)", completed)
	}
}

// TestRunBackgroundTurn_EmptyTurnLeavesNoBubble: an announcement that closes
// without producing anything must not leave a blank assistant bubble behind.
func TestRunBackgroundTurn_EmptyTurnLeavesNoBubble(t *testing.T) {
	testfixtures.GroupDB(t)
	cleanupAllSessionState()
	t.Cleanup(cleanupAllSessionState)

	const sid = "bg-turn-empty"
	insertBackgroundTurnSession(t, sid)

	events := make(chan ai.StreamEvent, 2)
	events <- ai.StreamEvent{Type: "done"}
	close(events)

	ended := 0
	RunBackgroundTurn(noHandoff, sid, events, func() { ended++ })
	if ended != 1 {
		t.Fatalf("route release called %d times, want exactly once", ended)
	}

	var count int
	if err := store.ReadDB().QueryRow(
		`SELECT COUNT(*) FROM chat_history WHERE session_id = ? AND role = 'assistant'`, sid,
	).Scan(&count); err != nil {
		t.Fatalf("count assistant rows: %v", err)
	}
	if count != 0 {
		t.Fatalf("empty turn created %d assistant row(s)", count)
	}
	if IsSessionRunning(sid) {
		t.Fatal("session left running after an empty turn")
	}
}

// TestRunBackgroundTurn_ReleasesRouteWhenSessionGone: an archived/deleted
// session must not leak the stream route the AI layer opened.
func TestRunBackgroundTurn_ReleasesRouteWhenSessionGone(t *testing.T) {
	testfixtures.GroupDB(t)
	cleanupAllSessionState()
	t.Cleanup(cleanupAllSessionState)

	events := make(chan ai.StreamEvent, 8)
	events <- ai.StreamEvent{Type: "done"}
	close(events)

	ended := 0
	RunBackgroundTurn(noHandoff, "no-such-session", events, func() { ended++ })
	if ended != 1 {
		t.Fatalf("route release called %d times, want exactly once", ended)
	}
}

// TestRunBackgroundTurn_DropsWhileShuttingDown: CancelAllSessions removes every
// runner, so without this guard the claim SUCCEEDS for a session that was just
// interrupted. CodeBuddy announces a background drain immediately after its
// prompt is cancelled, the host would open a fresh placeholder row, and the
// process exits before it produces anything — the next startup then labels that
// orphan as a second restart interruption. One restart, two warning bubbles.
func TestRunBackgroundTurn_DropsWhileShuttingDown(t *testing.T) {
	testfixtures.GroupDB(t)
	cleanupAllSessionState()
	t.Cleanup(cleanupAllSessionState)

	const sid = "bg-turn-shutdown"
	insertBackgroundTurnSession(t, sid)

	MarkShuttingDown()
	t.Cleanup(func() { ResetShuttingDownForTest() })

	events := make(chan ai.StreamEvent, 8)
	events <- ai.StreamEvent{Type: "content", Content: "should be dropped"}
	events <- ai.StreamEvent{Type: "done"}
	close(events)

	ended := 0
	RunBackgroundTurn(noHandoff, sid, events, func() { ended++ })

	if ended != 1 {
		t.Fatalf("route release called %d times, want exactly once", ended)
	}
	if IsSessionRunning(sid) {
		t.Fatal("session left running after a dropped turn")
	}
	var count int
	if err := store.ReadDB().QueryRow(
		`SELECT COUNT(*) FROM chat_history WHERE session_id = ? AND role = 'assistant'`, sid,
	).Scan(&count); err != nil {
		t.Fatalf("count assistant rows: %v", err)
	}
	if count != 0 {
		t.Fatalf("wrote %d assistant row(s) while the server was shutting down", count)
	}
}

// TestRunBackgroundTurn_DropsWhenShutdownStartsWhileWaiting: the entry check is
// not enough — the first frame can take arbitrarily long, and shutdown may begin
// during that wait. The row must not be persisted after it.
func TestRunBackgroundTurn_DropsWhenShutdownStartsWhileWaiting(t *testing.T) {
	testfixtures.GroupDB(t)
	cleanupAllSessionState()
	t.Cleanup(cleanupAllSessionState)

	const sid = "bg-turn-shutdown-midwait"
	insertBackgroundTurnSession(t, sid)

	events := make(chan ai.StreamEvent, 8)
	done := make(chan struct{})
	go func() {
		RunBackgroundTurn(noHandoff, sid, events, nil)
		close(done)
	}()

	// The claim happens before the wait, so once the session is running the
	// consumer is parked on the channel.
	deadline := time.Now().Add(3 * time.Second)
	for !IsSessionRunning(sid) {
		if time.Now().After(deadline) {
			t.Fatal("background turn never claimed the session")
		}
		time.Sleep(5 * time.Millisecond)
	}

	MarkShuttingDown()
	t.Cleanup(func() { ResetShuttingDownForTest() })

	// Deliver the first frame AFTER shutdown started: the consumer must drop it
	// instead of opening a placeholder.
	events <- ai.StreamEvent{Type: "content", Content: "late frame"}
	events <- ai.StreamEvent{Type: "done"}
	close(events)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("background turn did not return after shutdown")
	}

	var count int
	if err := store.ReadDB().QueryRow(
		`SELECT COUNT(*) FROM chat_history WHERE session_id = ? AND role = 'assistant'`, sid,
	).Scan(&count); err != nil {
		t.Fatalf("count assistant rows: %v", err)
	}
	if count != 0 {
		t.Fatalf("wrote %d assistant row(s) after shutdown started", count)
	}
	if IsSessionRunning(sid) {
		t.Fatal("session left running after a dropped turn")
	}
}

// TestBackgroundTurnFirstFrameUsable pins the rule that decides whether the
// first frame of a background turn opens a bubble. Getting it backwards either
// leaves a blank bubble for a turn that produced nothing, or silently swallows
// the terminal frame the client needs to close the run.
func TestBackgroundTurnFirstFrameUsable(t *testing.T) {
	tests := []struct {
		name     string
		first    ai.StreamEvent
		wantOpen bool
	}{
		{"content frame opens a bubble", ai.StreamEvent{Type: "text"}, true},
		{"tool call opens a bubble", ai.StreamEvent{Type: "tool_call"}, true},
		{"done as first frame produces nothing", ai.StreamEvent{Type: eventTypeDone}, false},
		{"error as first frame produces nothing", ai.StreamEvent{Type: eventTypeError}, false},
		{"cancelled as first frame produces nothing", ai.StreamEvent{Type: statusCancelled}, false},
		{
			"terminal with a reason still produces nothing",
			ai.StreamEvent{Type: eventTypeDone, Reason: "stall watchdog"},
			false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := backgroundTurnFirstFrameUsable("bg-first-frame", "timeline", tc.first)
			if got != tc.wantOpen {
				t.Fatalf("backgroundTurnFirstFrameUsable(%q) = %v, want %v",
					tc.first.Type, got, tc.wantOpen)
			}
		})
	}
}

// TestBackgroundTurnBackstop_NoAdoptionIsNeverCapped: the backstop answers for
// ONE shape of turn — the agent-initiated (adopted) one. A consumer running on a
// user turn's stream must never be ended by it.
//
// The check has to exist at this layer because the import direction forbids the
// AI package from knowing about chat sessions.
func TestBackgroundTurnBackstop_NoAdoptionIsNeverCapped(t *testing.T) {
	cleanupAllSessionState()
	t.Cleanup(cleanupAllSessionState)

	if overdue := backgroundTurnBackstop("no-such-session"); overdue >= 0 {
		t.Fatalf("a session with no adopted turn reported overdue=%v, want a negative (never due) answer", overdue)
	}
}
