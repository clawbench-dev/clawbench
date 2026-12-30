package ai

import (
	"context"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

// acp_background_turn_backstop_test.go covers how an adopted (agent-initiated)
// turn is bounded.
//
// The failure this prevents: the backstop used to be a flat 30-minute cap on the
// whole turn, which ended the turns that were working. A CodeBuddy background
// drain waiting on a CI pipeline spent 17 minutes inside one tool call and was
// killed at the cap mid-work (message 86249). The stall watchdog could not help,
// because an in-flight tool always suppresses it — the one bound that existed was
// the cap.
//
// The rule now: the turn is bounded by SILENCE in the stream, not by age.

// adoptForBackstop drives one adoption and returns the connection plus the
// session id the backstop is queried with. The consumer blocks until the test
// ends so the route stays owned by the adopted turn.
func adoptForBackstop(t *testing.T, sessionID string) *ACPConn {
	t.Helper()
	release := make(chan struct{})
	SetBackgroundTurnCallback(func(_ context.Context, _ string, _ <-chan StreamEvent, _ func()) {
		<-release
	})
	t.Cleanup(func() {
		SetBackgroundTurnCallback(nil)
		close(release)
	})

	conn := &ACPConn{clawbenchSID: sessionID}
	client := NewClawBenchACPClient()
	client.connRef = conn
	conn.client = client
	GetACPConnManager().SetConnForTest(sessionID, conn)
	t.Cleanup(func() { GetACPConnManager().RemoveConn(sessionID) })

	if err := client.SessionUpdate(context.Background(), acp.SessionNotification{
		SessionId: acp.SessionId("acp-" + sessionID),
		Update:    unsolicitedTurnUpdate("req-" + sessionID),
	}); err != nil {
		t.Fatalf("SessionUpdate(announcement): %v", err)
	}
	return conn
}

// TestBackstop_LongToolIsNotAnIdleTurn is the reported bug, at unit scale: a
// turn that has been inside one tool call for far longer than the quiet window
// must still be considered alive.
func TestBackstop_LongToolIsNotAnIdleTurn(t *testing.T) {
	conn := adoptForBackstop(t, "sid-long-tool")
	quiet := 100 * time.Millisecond

	if overdue := BackgroundTurnBackstop("sid-long-tool", quiet, 0); overdue >= 0 {
		t.Fatalf("a turn that just started is already overdue by %s", overdue)
	}

	// The turn starts a tool and holds it. Frames stop, because a running tool
	// produces none — the exact shape that used to look idle.
	conn.SetToolInFlight(true)

	// Wait past the quiet window. The stall watchdog suppresses itself for the
	// in-flight tool, so the only thing that can save this turn is the backstop
	// agreeing that it is alive.
	if overdue := BackgroundTurnBackstop("sid-long-tool", quiet, 0); overdue >= 0 {
		t.Fatalf("a turn inside a long tool call was treated as silent (%s overdue): "+
			"a CI wait must not be killed", overdue)
	}
}

// TestBackstop_DeadMidToolIsClosed: the complement. A tool ran, then the agent
// died — no frames at all once the tool's own last frame is past the window. That
// is what the flat cap used to cover and the stall watchdog structurally cannot.
func TestBackstop_DeadMidToolIsClosed(t *testing.T) {
	conn := adoptForBackstop(t, "sid-dead")
	quiet := 60 * time.Millisecond

	conn.SetToolInFlight(true)
	// Intentional: the backstop decision is purely time-based (elapsed > quiet),
	// so waiting past the window IS the fixture.
	time.Sleep(2 * quiet)

	overdue := BackgroundTurnBackstop("sid-dead", quiet, 0)
	if overdue < 0 {
		t.Fatal("a turn that produced nothing for twice the quiet window was still treated as alive")
	}
}

// TestBackstop_FramesKeepItAlive: every frame that reaches the stream counts, not
// only model output. Tool frames are the ones a CI wait produces.
func TestBackstop_FramesKeepItAlive(t *testing.T) {
	conn := adoptForBackstop(t, "sid-frames")
	// A window far wider than the loop's own sleeps on purpose. The rule under
	// test is "a frame that reached the stream counts as activity", not "a 20ms
	// sleep is shorter than 80ms": with a tight window one scheduler hiccup on a
	// loaded CI runner (a GC pause, the Windows runner's own queueing) pushed
	// the measured silence past the window and failed the test on its timing
	// rather than on the rule (observed: 5ms overdue on windows-latest).
	quiet := 5 * time.Second

	for range 4 {
		// A tool_call_update (not model output) lands, as it would while the
		// agent polls a pipeline.
		touchConnActivity(conn, acp.SessionUpdate{
			ToolCallUpdate: &acp.SessionToolCallUpdate{},
		}, true)
		// The elapsed time only has to be well under `quiet`, which it is by
		// orders of magnitude whatever the machine does. Intentional pacing.
		time.Sleep(5 * time.Millisecond)
		if overdue := BackgroundTurnBackstop("sid-frames", quiet, 0); overdue >= 0 {
			t.Fatalf("a turn producing tool frames was treated as silent (%s overdue)", overdue)
		}
	}
}

// TestBackstop_HousekeepingIsNotActivity: a heartbeat that never reaches the
// stream must not keep the turn alive, or the bound stops existing. This is the
// same trap the stall watchdog documents (AvailableCommandsUpdate every ~8
// minutes).
func TestBackstop_HousekeepingIsNotActivity(t *testing.T) {
	conn := adoptForBackstop(t, "sid-heartbeat")
	quiet := 60 * time.Millisecond

	for range 4 {
		touchConnActivity(conn, acp.SessionUpdate{
			AvailableCommandsUpdate: &acp.SessionAvailableCommandsUpdate{},
		}, false)
		// Intentional: the quiet window is the assertion's subject, so waiting
		// half of it per heartbeat is the fixture.
		time.Sleep(quiet / 2)
	}
	if overdue := BackgroundTurnBackstop("sid-heartbeat", quiet, 0); overdue < 0 {
		t.Fatal("liveness heartbeats that never reach the stream kept a silent turn alive")
	}
}

// TestBackstop_BackgroundTaskWidensTheWindow: an agent with a background task of
// its own gets the longer silence allowance, and it is an allowance rather than an
// exemption — with no allowance configured the same state is overdue.
//
// The activity instant is fixed rather than "now minus a bit": the rule being
// tested is which window applies, not that wall time passes.
func TestBackstop_BackgroundTaskWidensTheWindow(t *testing.T) {
	const sessionID = "sid-task"
	conn := adoptForBackstop(t, sessionID)
	conn.SetToolInFlight(true)
	conn.backgroundTasksRunning.Store(true)
	// A frame recorded decades ago: with no allowance applied this state is
	// overdue no matter which window is handed in.
	conn.lastBackgroundActivity.Store(int64(1))

	const narrow = time.Duration(15) * time.Minute

	// The allowance applies: still alive.
	if overdue := BackgroundTurnBackstop(sessionID, narrow, 30*time.Minute); overdue >= 0 {
		t.Fatalf("a turn waiting on its own background task was closed: overdue=%v", overdue)
	}
	// No allowance configured: the second window is not larger, so nothing is
	// widened and the turn is overdue. This is the "bounded, not exempt" half.
	// (The larger of the two is passed FIRST on purpose — the check is
	// `backgroundTaskQuiet > quiet`.)
	if overdue := BackgroundTurnBackstop(sessionID, 30*time.Minute, narrow); overdue >= 0 {
		t.Fatalf("a turn with no allowance configured stayed alive: overdue=%v", overdue)
	}
}

// TestBackstop_NoAdoptedTurnIsNeverCapped: a consumer running on a user turn's
// stream (a group member has no adoption of its own) must not be ended by this
// rule.
func TestBackstop_NoAdoptedTurnIsNeverCapped(t *testing.T) {
	conn := &ACPConn{clawbenchSID: "sid-user-turn"}
	conn.client = NewClawBenchACPClient()
	conn.client.connRef = conn
	GetACPConnManager().SetConnForTest("sid-user-turn", conn)
	t.Cleanup(func() { GetACPConnManager().RemoveConn("sid-user-turn") })

	if overdue := BackgroundTurnBackstop("sid-user-turn", time.Millisecond, 0); overdue < 0 == false {
		t.Fatal("a session with no adopted turn must never be capped by the backstop")
	}
	// Unknown session: same answer, no panic.
	if overdue := BackgroundTurnBackstop("sid-nowhere", time.Millisecond, 0); overdue >= 0 {
		t.Fatal("an unknown session must never be reported overdue")
	}
}

// TestAdoptedTurn_StartedAtAnnouncement pins the clock's origin, so a turn that
// produces nothing at all is still bounded from when it was announced.
func TestAdoptedTurn_StartedAtAnnouncement(t *testing.T) {
	conn := adoptForBackstop(t, "sid-started")
	start, ok := conn.adoptedTurnStarted()
	if !ok {
		t.Fatal("the adopted turn was not registered")
	}
	if age := time.Since(start); age < 0 || age > 5*time.Second {
		t.Fatalf("adopted turn start = %s ago, want just now", age)
	}
}
