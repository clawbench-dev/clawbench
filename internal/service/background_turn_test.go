package service

import (
	"strings"
	"testing"
	"time"

	"clawbench/internal/ai"
	"clawbench/internal/store"
	"clawbench/internal/testfixtures"
)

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
	RunBackgroundTurn(sid, events, func() { ended++ })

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

	RunBackgroundTurn(sid, events, nil)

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

	RunBackgroundTurn(memberID, events, nil)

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

	RunBackgroundTurn(memberID, events, nil)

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
		RunBackgroundTurn(sid, events, nil)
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
	RunBackgroundTurn(sid, events, func() { ended++ })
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
	RunBackgroundTurn("no-such-session", events, func() { ended++ })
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
	RunBackgroundTurn(sid, events, func() { ended++ })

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
		RunBackgroundTurn(sid, events, nil)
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
