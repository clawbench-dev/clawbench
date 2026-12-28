package service

import (
	"context"
	"strings"
	"sync"
	"testing"

	"clawbench/internal/ai"
	"clawbench/internal/grouprouting"
	"clawbench/internal/i18n"
	"clawbench/internal/model"
	"clawbench/internal/store"
	"clawbench/internal/summarize"
	"clawbench/internal/testfixtures"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── Single-chat auto-cruise ──────────────────────────────────────────────
//
// Single chat has ONE "hand the floor back" point: the reply finishing. Cruise
// turns that into a confirmation round, looping until the AI declares
// (a goal-satisfied block) or the round cap is hit. See cruise.go.
//
// The STRICT rule is the feature's hardest requirement: a tag in the user's own
// turn must NOT end the run — only a CONFIRMATION round's tag does. Every test
// below pins that distinction.

// cruiseTestSession creates a single-chat session in the full-schema test DB.
func cruiseTestSession(t *testing.T, project string) string {
	t.Helper()
	sid, err := CreateSession(project, "codebuddy", "Cruise", "", "", "default", "chat")
	require.NoError(t, err)
	t.Cleanup(func() { SetSessionRunning(sid, false, true) })
	return sid
}

// runCruiseLoop drives RunDrainLoop with a real CruiseContinue hook backed by a
// scripted sequence of confirmation-round outcomes, and returns how many rounds
// ran plus the terminal result. It proves the drain loop actually invokes
// CruiseContinue repeatedly (and resets its budget on a real dequeue) rather
// than only the runner being correct in isolation.
func runCruiseLoop(t *testing.T, sessionID string, first DrainResult, rounds []DrainResult) int {
	t.Helper()
	var mu sync.Mutex
	idx := 0
	ran := 0
	cfg := DrainConfig{
		SessionID: sessionID,
		CruiseContinue: func(attempt int, prev DrainResult) (DrainResult, bool) {
			mu.Lock()
			defer mu.Unlock()
			if attempt > 1 && prev.GoalSatisfied {
				// A satisfied confirmation round: stop, but this invocation
				// runs no turn, so it does not count.
				return prev, false
			}
			if idx >= len(rounds) {
				return prev, false
			}
			next := rounds[idx]
			idx++
			ran++
			return next, true
		},
		MarkDoneAndSendFinal: func(ai.StreamEvent) {},
	}
	RunDrainLoop(cfg, first)
	return ran
}

// TestCruiseRunner_DisabledStops verifies that with the switch OFF the runner
// refuses to continue immediately.
func TestCruiseRunner_DisabledStops(t *testing.T) {
	testfixtures.GroupDB(t)
	project := "/tmp/cruise-single-off"
	sid := cruiseTestSession(t, project)

	calls := 0
	hook := NewCruiseRunner(CruiseRunnerConfig{
		Ctx:       context.Background(),
		SessionID: sid,
		RunTurn: func(string) DrainResult {
			calls++
			return DrainResult{}
		},
	})
	_, ok := hook(1, DrainResult{MsgID: 1})
	assert.False(t, ok, "cruise off must refuse to continue")
	assert.Equal(t, 0, calls, "no turn must run when cruise is off")
}

// TestCruiseRunner_PreviousConfirmSatisfiedStops verifies that once a
// CONFIRMATION round (attempt>1) declared the goal met, the runner stops and
// writes the cruise-complete system line.
func TestCruiseRunner_PreviousConfirmSatisfiedStops(t *testing.T) {
	testfixtures.GroupDB(t)
	project := "/tmp/cruise-single-satisfied"
	sid := cruiseTestSession(t, project)
	require.NoError(t, SetSessionCruise(sid, true))

	calls := 0
	hook := NewCruiseRunner(CruiseRunnerConfig{
		Ctx:         context.Background(),
		SessionID:   sid,
		ProjectPath: project,
		RunTurn:     func(string) DrainResult { calls++; return DrainResult{} },
	})
	// attempt=2 means round 1 already ran; its result declared satisfied.
	_, ok := hook(2, DrainResult{MsgID: 5, GoalSatisfied: true})
	assert.False(t, ok, "a satisfied confirmation round must stop the loop")
	assert.Equal(t, 0, calls, "no further turn after a satisfied confirmation")

	// The "task confirmed complete" line must be written.
	msgs, err := store.GetMessagesBySessionIDRaw(sid)
	require.NoError(t, err)
	want := i18n.T(i18n.LocalizerForLocale(model.Language), "CruiseSatisfied", map[string]any{"Rounds": 1})
	found := false
	for _, m := range msgs {
		if m.Role == "system" && strings.Contains(ExtractPlainText(m.Content), want) {
			found = true
		}
	}
	assert.True(t, found, "cruise-complete system line must be written (got %q)", want)
}

// TestCruiseRunner_UserTurnTagIgnoredEvenWhenSatisfied verifies the strict rule
// at the boundary: attempt==1 with prev.GoalSatisfied=true must NOT stop — the
// runner runs a confirmation round instead.
func TestCruiseRunner_UserTurnTagIgnoredEvenWhenSatisfied(t *testing.T) {
	testfixtures.GroupDB(t)
	project := "/tmp/cruise-single-usertag"
	sid := cruiseTestSession(t, project)
	require.NoError(t, SetSessionCruise(sid, true))

	// The loop must be running for the runner to proceed.
	_, created := TryClaimSessionRun(sid)
	require.True(t, created)
	defer FinishSessionRun(sid)

	calls := 0
	hook := NewCruiseRunner(CruiseRunnerConfig{
		Ctx:         context.Background(),
		SessionID:   sid,
		ProjectPath: project,
		RunTurn: func(prompt string) DrainResult {
			calls++
			// The confirmation prompt must carry the shared marker.
			assert.Contains(t, prompt, "[无人值守·完成确认]")
			return DrainResult{MsgID: 6}
		},
	})
	next, ok := hook(1, DrainResult{MsgID: 5, GoalSatisfied: true})
	assert.True(t, ok, "attempt==1 must never stop, even with a goal-satisfied tag")
	assert.Equal(t, 1, calls, "exactly one confirmation round must run")
	assert.Equal(t, int64(6), next.MsgID)
}

// TestCruiseRunner_CapStops verifies the round budget: once GetGroupMaxSpeeches()
// confirmation rounds have run, the runner stops and writes the cap line.
func TestCruiseRunner_CapStops(t *testing.T) {
	testfixtures.GroupDB(t)
	project := "/tmp/cruise-single-cap"
	sid := cruiseTestSession(t, project)
	require.NoError(t, SetSessionCruise(sid, true))

	prevCap := model.ChatGroupMaxSpeeches
	model.ChatGroupMaxSpeeches = 3
	t.Cleanup(func() { model.ChatGroupMaxSpeeches = prevCap })

	calls := 0
	hook := NewCruiseRunner(CruiseRunnerConfig{
		Ctx:         context.Background(),
		SessionID:   sid,
		ProjectPath: project,
		RunTurn:     func(string) DrainResult { calls++; return DrainResult{} },
	})
	// attempt=4 means 3 rounds already ran (== the cap) → stop.
	_, ok := hook(4, DrainResult{MsgID: 9})
	assert.False(t, ok, "the round cap must stop the loop")
	assert.Equal(t, 0, calls)

	msgs, err := store.GetMessagesBySessionIDRaw(sid)
	require.NoError(t, err)
	want := i18n.T(i18n.LocalizerForLocale(model.Language), "CruiseMaxRounds")
	found := false
	for _, m := range msgs {
		if m.Role == "system" && strings.Contains(ExtractPlainText(m.Content), want) {
			found = true
		}
	}
	assert.True(t, found, "cap system line must be written")
}

// TestCruiseRunner_WritesConfirmingLineAndRunsTurn verifies the happy path of a
// confirmation round: the "checking" line is written, the previous bubble is
// finalized, and the confirmation turn runs.
func TestCruiseRunner_WritesConfirmingLineAndRunsTurn(t *testing.T) {
	testfixtures.GroupDB(t)
	project := "/tmp/cruise-single-confirm"
	sid := cruiseTestSession(t, project)
	require.NoError(t, SetSessionCruise(sid, true))

	_, created := TryClaimSessionRun(sid)
	require.True(t, created)
	defer FinishSessionRun(sid)

	finalized := int64(0)
	origFinalize := emitTurnFinalize
	emitTurnFinalize = func(_ string, msgID int64) { finalized = msgID }
	t.Cleanup(func() { emitTurnFinalize = origFinalize })

	calls := 0
	hook := NewCruiseRunner(CruiseRunnerConfig{
		Ctx:         context.Background(),
		SessionID:   sid,
		ProjectPath: project,
		RunTurn:     func(string) DrainResult { calls++; return DrainResult{MsgID: 7} },
	})
	_, ok := hook(1, DrainResult{MsgID: 42})
	assert.True(t, ok)
	assert.Equal(t, 1, calls)
	assert.Equal(t, int64(42), finalized, "the previous turn's bubble must be finalized")

	msgs, err := store.GetMessagesBySessionIDRaw(sid)
	require.NoError(t, err)
	want := i18n.T(i18n.LocalizerForLocale(model.Language), "CruiseConfirming")
	n := 0
	for _, m := range msgs {
		if m.Role == "system" && strings.Contains(ExtractPlainText(m.Content), want) {
			n++
		}
	}
	assert.Equal(t, 1, n, "the confirming system line must be written once")
}

// TestShouldCruiseContinue_Gates verifies the loop-level guards: a nil hook, a
// non-clean turn, or a stopped session must all refuse to cruise.
func TestShouldCruiseContinue_Gates(t *testing.T) {
	setupDrainTest(t)
	sid := "cruise-gate-session"
	setupDrainSession(t, sid)
	SubmitRunForTest(t, sid)

	hook := func(int, DrainResult) (DrainResult, bool) { return DrainResult{}, true }

	// Nil hook → never cruise.
	assert.False(t, shouldCruiseContinue(DrainConfig{SessionID: sid}, DrainResult{}))

	cfg := DrainConfig{SessionID: sid, CruiseContinue: hook}
	// A clean turn → cruise.
	assert.True(t, shouldCruiseContinue(cfg, DrainResult{}))
	// A cancelled turn → no cruise.
	assert.False(t, shouldCruiseContinue(cfg, DrainResult{CancelReason: cancelReasonUser}))
	// An errored turn → no cruise.
	assert.False(t, shouldCruiseContinue(cfg, DrainResult{Err: "boom"}))
	// An empty turn → no cruise.
	assert.False(t, shouldCruiseContinue(cfg, DrainResult{Empty: true}))
	// An abnormal turn → no cruise (auto-continue's job).
	assert.False(t, shouldCruiseContinue(cfg, DrainResult{AbnormalReason: abnormalNoTerminal}))
	// A PERMANENT failure → no cruise. Regression: classifyTurnAbnormality used
	// to return "" for these, so an exhausted quota (or a signed-out agent) was
	// indistinguishable from a clean finish and cruise started confirmation
	// rounds against an account that cannot answer — up to the 100-speech cap,
	// at ~85s per round on a rate-limited upstream.
	for _, reason := range []string{abnormalTerminalFailure, abnormalEmpty} {
		assert.False(t, shouldCruiseContinue(cfg, DrainResult{AbnormalReason: reason}),
			"a turn that ended with %q must not cruise", reason)
	}

	// A stopped session → no cruise.
	FinishSessionRun(sid)
	assert.False(t, shouldCruiseContinue(cfg, DrainResult{}), "a stopped session must not cruise")
}

func TestShouldCruiseContinue_WaitsForDelegateGroupWork(t *testing.T) {
	testfixtures.GroupDB(t)
	sid := cruiseTestSession(t, "/tmp/cruise-delegate-wait")
	require.NoError(t, SetSessionCruise(sid, true))
	SubmitRunForTest(t, sid)

	_, err := store.WriteExec(`INSERT INTO delegate_sessions(session_id,group_id,group_name,snapshot_json)
		VALUES(?,?,?,?)`, sid, "group", "Group", "{}")
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO delegate_batches(id,lead_session_id,queue_id)
		VALUES(?,?,?)`, "batch", sid, "delegate-batch")
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO delegate_tasks(id,batch_id,lead_session_id,member_id,member_name,kind,task,status)
		VALUES(?,?,?,?,?,?,?,?)`, "task", "batch", sid, "member", "Member", "execute", "work", "running")
	require.NoError(t, err)

	cfg := DrainConfig{
		SessionID: sid,
		CruiseContinue: func(int, DrainResult) (DrainResult, bool) {
			return DrainResult{}, true
		},
	}
	assert.False(t, shouldCruiseContinue(cfg, DrainResult{}),
		"the lead must not start confirmation while a child task is running")

	_, err = store.WriteExec(`UPDATE delegate_tasks SET status='done' WHERE id=?`, "task")
	require.NoError(t, err)
	_, err = store.WriteExec(`UPDATE delegate_batches SET state='delivered' WHERE id=?`, "batch")
	require.NoError(t, err)
	assert.True(t, shouldCruiseContinue(cfg, DrainResult{}),
		"cruise may resume once the delegation batch is complete")
}

func TestFinishDrainRun_KeepsCruiseArmedForActiveDelegateWork(t *testing.T) {
	testfixtures.GroupDB(t)
	project := "/tmp/cruise-delegate-finish"
	sid := cruiseTestSession(t, project)
	require.NoError(t, SetSessionCruise(sid, true))
	require.NoError(t, UpdateSessionAutoApprove(sid, true))

	_, err := store.WriteExec(`INSERT INTO delegate_sessions(session_id,group_id,group_name,snapshot_json)
		VALUES(?,?,?,?)`, sid, "group", "Group", "{}")
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO delegate_batches(id,lead_session_id,queue_id)
		VALUES(?,?,?)`, "batch", sid, "delegate-batch")
	require.NoError(t, err)
	_, err = store.WriteExec(`INSERT INTO delegate_tasks(id,batch_id,lead_session_id,member_id,member_name,kind,task,status)
		VALUES(?,?,?,?,?,?,?,?)`, "task", "batch", sid, "member", "Member", "execute", "work", "running")
	require.NoError(t, err)

	finished := false
	finishDrainRun(DrainConfig{
		SessionID:            sid,
		MarkDoneAndSendFinal: func(ai.StreamEvent) { finished = true },
	}, ai.StreamEvent{Type: eventTypeDone})

	assert.True(t, finished)
	assert.True(t, GetSessionCruise(sid),
		"the lead's cruise switch must survive until delegated work is delivered")
	assert.True(t, GetSessionAutoApprove(sid),
		"auto-approve must remain enabled while delegated work is active")
}

// TestCruiseLoop_RunsConfirmationRoundsUntilSatisfied verifies the drain loop
// integration: a clean first turn triggers confirmation rounds until one of
// them declares the goal met, then the loop terminates.
func TestCruiseLoop_RunsConfirmationRoundsUntilSatisfied(t *testing.T) {
	setupDrainTest(t)
	sid := "cruise-loop-satisfied"
	setupDrainSession(t, sid)
	SubmitRunForTest(t, sid)

	rounds := []DrainResult{
		{MsgID: 2},                      // round 1: not satisfied
		{MsgID: 3, GoalSatisfied: true}, // round 2: satisfied
		{MsgID: 4},                      // must NOT run
	}
	ran := runCruiseLoop(t, sid, DrainResult{MsgID: 1}, rounds)
	// Round 1 runs (returns round1). Loop re-enters: attempt=2, prev=round1
	// (not satisfied) → runs round 2. Loop re-enters: attempt=3, prev=round2
	// (satisfied) → stops. So exactly 2 confirmation rounds run.
	assert.Equal(t, 2, ran, "the loop must stop after the satisfied confirmation round")
}

// TestCruiseLoop_AbnormalTurnNotCruised verifies an abnormally-terminated first
// turn is NOT wrapped in a confirmation round (auto-continue's territory).
func TestCruiseLoop_AbnormalTurnNotCruised(t *testing.T) {
	setupDrainTest(t)
	sid := "cruise-loop-abnormal"
	setupDrainSession(t, sid)
	SubmitRunForTest(t, sid)

	rounds := []DrainResult{{MsgID: 2, GoalSatisfied: true}}
	ran := runCruiseLoop(t, sid, DrainResult{MsgID: 1, AbnormalReason: abnormalNoTerminal}, rounds)
	assert.Equal(t, 0, ran, "an abnormal turn must not enter cruise")
}

// TestCruiseLoop_UserTurnTagDoesNotEndOnFirstAttempt verifies the strict rule at
// the loop level: even when the FIRST (user) turn carries goal-satisfied, the
// loop still runs a confirmation round (attempt 1 never stops on prev).
func TestCruiseLoop_UserTurnTagDoesNotEndOnFirstAttempt(t *testing.T) {
	setupDrainTest(t)
	sid := "cruise-loop-strict"
	setupDrainSession(t, sid)
	SubmitRunForTest(t, sid)

	rounds := []DrainResult{{MsgID: 2}} // one confirmation round, not satisfied
	ran := runCruiseLoop(t, sid, DrainResult{MsgID: 1, GoalSatisfied: true}, rounds)
	assert.Equal(t, 1, ran, "the user turn's tag must not end the run — a confirmation round must still run")
}

// TestCruiseLoop_StaleWakeDoesNotRepeatSatisfiedLine is the regression for the
// "cruise ran two rounds, the second one had no output" report.
//
// The drain loop re-enters its top for reasons that produce NO new turn — the
// retire-late-work re-check after an empty queue, or a dequeue retry. Each pass
// used to re-offer the SAME result to the cruise hook. Because the hook writes
// its terminal "task confirmed complete" system line every time it is asked and
// then answers "stop", a single stale wake mark made it write the line twice and
// report "2 rounds" for one actual confirmation round.
//
// The wake mark is what a submit leaves behind when it claims the live runner;
// dequeue never clears it, so the loop reaching the retire re-check with the
// mark still set is the production shape.
func TestCruiseLoop_StaleWakeDoesNotRepeatSatisfiedLine(t *testing.T) {
	testfixtures.GroupDB(t)
	project := "/tmp/cruise-stale-wake"
	sid := cruiseTestSession(t, project)
	require.NoError(t, SetSessionCruise(sid, true))

	_, created := TryClaimSessionRun(sid)
	require.True(t, created)
	defer FinishSessionRun(sid)

	// A second submit reuses the runner and sets its wake mark, but leaves no
	// queued row — so the next empty-queue retire check will keep the loop
	// alive and re-enter the top.
	_, createdAgain := TryClaimSessionRun(sid)
	require.False(t, createdAgain)

	rounds := 0
	hook := NewCruiseRunner(CruiseRunnerConfig{
		Ctx:         context.Background(),
		SessionID:   sid,
		ProjectPath: project,
		RunTurn: func(string) DrainResult {
			rounds++
			// The very first confirmation round declares the goal met.
			return DrainResult{MsgID: int64(100 + rounds), GoalSatisfied: true}
		},
	})

	RunDrainLoop(DrainConfig{
		SessionID:            sid,
		ProjectPath:          project,
		CruiseContinue:       hook,
		MarkDoneAndSendFinal: func(ai.StreamEvent) {},
	}, DrainResult{MsgID: 1})

	assert.Equal(t, 1, rounds, "exactly one confirmation round must run")

	// Count EVERY satisfied line regardless of the reported round count: the
	// duplicate this regression is about carries a DIFFERENT number ("2 rounds"
	// after one real round), so pinning only the "1 round" wording would let the
	// bug through. The prefix is the locale-independent part of the message.
	prefix := i18n.T(i18n.LocalizerForLocale(model.Language), "CruiseSatisfied", map[string]any{"Rounds": 1})
	if i := strings.Index(prefix, "1"); i > 0 {
		prefix = prefix[:i]
	}
	assert.Equal(t, 1, countSystemLine(t, sid, prefix),
		"the cruise-complete line must be written exactly once, not once per loop re-entry")
}

// TestGoalSatisfied_ParsedFromFinalAnswer verifies the parse rule runTurnFinalize
// uses: the completion tag in the LAST answer counts, a tag buried before the
// last tool call does not.
func TestGoalSatisfied_ParsedFromFinalAnswer(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "text", Text: "working on it"},
		{Type: eventTypeToolUse, Name: "Bash", ID: "t1"},
		{Type: "text", Text: "all done " + gGoal},
	}
	assert.True(t, grouprouting.Parse(summarize.ExtractLastAnswerFromBlocks(blocks)).GoalSatisfied,
		"a tag in the final answer must be detected")

	buried := []model.ContentBlock{
		{Type: "text", Text: "done " + gGoal},
		{Type: eventTypeToolUse, Name: "Bash", ID: "t1"},
		{Type: "text", Text: "still working"},
	}
	assert.False(t, grouprouting.Parse(summarize.ExtractLastAnswerFromBlocks(buried)).GoalSatisfied,
		"a tag before the last tool call must not count")
}

// TestTerminalFailureIsNotACleanFinish is the direct regression test for the
// invariant that broke auto-cruise: a permanent failure (exhausted quota,
// signed-out agent) must be distinguishable from a clean finish, or every
// consumer that tests `AbnormalReason == ""` mistakes it for success.
//
// It pins the classification AND both downstream decisions, because fixing only
// the classifier would leave the consumers free to reintroduce the bug by
// testing the empty string again.
func TestTerminalFailureIsNotACleanFinish(t *testing.T) {
	blocks := []model.ContentBlock{{Type: blockTypeWarning, Text: "Insufficient Balance", Reason: ai.ReasonQuotaExhausted}}
	got := classifyTurnAbnormality("", true, false, blocks)

	assert.Equal(t, abnormalTerminalFailure, got)
	assert.NotEmpty(t, got, "a permanent failure must never look like a clean finish")
	assert.False(t, shouldRetryTurn(got), "auto-continue must not re-send a request that cannot succeed")

	// A genuinely clean turn stays "" and remains retryable-looking only because
	// there is nothing to retry.
	clean := classifyTurnAbnormality("", true, false, []model.ContentBlock{{Type: "text", Text: "done"}})
	assert.Empty(t, clean)
	assert.False(t, shouldRetryTurn(clean))

	// A resumable failure still reports its own reason and is retried.
	resumable := classifyTurnAbnormality("", true, false,
		[]model.ContentBlock{{Type: blockTypeWarning, Text: "crashed", Reason: ai.ReasonBackendExit}})
	assert.Equal(t, ai.ReasonBackendExit, resumable)
	assert.True(t, shouldRetryTurn(resumable))
}

// TestCruiseLoop_DisarmsCruiseWhenRunEnds pins the ONE-SHOT contract: a run that
// cruised turns the switch — and the auto-approve that enabling it forced on —
// back OFF the moment the run ends, so the next message in the session is an
// ordinary turn.
func TestCruiseLoop_DisarmsCruiseWhenRunEnds(t *testing.T) {
	testfixtures.GroupDB(t)
	project := "/tmp/cruise-disarm"
	sid := cruiseTestSession(t, project)
	require.NoError(t, SetSessionCruise(sid, true))
	require.NoError(t, UpdateSessionAutoApprove(sid, true))

	_, created := TryClaimSessionRun(sid)
	require.True(t, created)
	defer FinishSessionRun(sid)

	hook := NewCruiseRunner(CruiseRunnerConfig{
		Ctx:         context.Background(),
		SessionID:   sid,
		ProjectPath: project,
		RunTurn: func(string) DrainResult {
			return DrainResult{MsgID: 2, GoalSatisfied: true}
		},
	})
	RunDrainLoop(DrainConfig{
		SessionID:            sid,
		ProjectPath:          project,
		CruiseContinue:       hook,
		MarkDoneAndSendFinal: func(ai.StreamEvent) {},
	}, DrainResult{MsgID: 1})

	assert.False(t, GetSessionCruise(sid), "cruise must turn itself off when the run ends")
	assert.False(t, GetSessionAutoApprove(sid), "the auto-approve cruise forced on must go off with it")
}

// TestCruiseDisarm_KeptAcrossRestartShutdown pins the one exception: an
// interruption (graceful shutdown / crash) is NOT a finished run — restart-resume
// continues the turn, and that resumed turn must still cruise. The switch has to
// survive, or the "it kept working after a restart" promise breaks.
func TestCruiseDisarm_KeptAcrossRestartShutdown(t *testing.T) {
	testfixtures.GroupDB(t)
	project := "/tmp/cruise-restart-keep"
	sid := cruiseTestSession(t, project)
	require.NoError(t, SetSessionCruise(sid, true))
	require.NoError(t, UpdateSessionAutoApprove(sid, true))

	prev := ResetShuttingDownForTest()
	require.False(t, prev, "setup: the package must not already be marked as shutting down")
	t.Cleanup(func() { ResetShuttingDownForTest() })

	// A restart records the cancel reason on the session before cancelling.
	SetCancelReason(sid, cancelReasonRestart)
	t.Cleanup(func() { GetAndClearCancelReason(sid) })
	MarkShuttingDown()

	DisarmCruiseOnRunEnd(sid)

	assert.True(t, GetSessionCruise(sid), "a restart-interrupted run must keep cruise on for the resumed turn")
	assert.True(t, GetSessionAutoApprove(sid), "auto-approve must survive the restart too")
}

// TestCruiseDisarm_KeptForRestartCancelReason pins the reason check on its own:
// even before the shutdown flag is consulted, a turn whose cancel reason is
// "restart" is an interruption, not a finished run.
func TestCruiseDisarm_KeptForRestartCancelReason(t *testing.T) {
	testfixtures.GroupDB(t)
	project := "/tmp/cruise-restart-reason"
	sid := cruiseTestSession(t, project)
	require.NoError(t, SetSessionCruise(sid, true))

	SetCancelReason(sid, cancelReasonRestart)
	t.Cleanup(func() { GetAndClearCancelReason(sid) })

	DisarmCruiseOnRunEnd(sid)

	assert.True(t, GetSessionCruise(sid), "cancel reason restart must keep cruise on")
}

// TestCruiseDisarm_UserCancelStillDisarms: a user pressing stop ends the run for
// good, so cruise goes off there too (only restart/shutdown keeps it).
func TestCruiseDisarm_UserCancelStillDisarms(t *testing.T) {
	testfixtures.GroupDB(t)
	project := "/tmp/cruise-user-cancel"
	sid := cruiseTestSession(t, project)
	require.NoError(t, SetSessionCruise(sid, true))

	SetCancelReason(sid, cancelReasonUser)
	t.Cleanup(func() { GetAndClearCancelReason(sid) })

	DisarmCruiseOnRunEnd(sid)

	assert.False(t, GetSessionCruise(sid), "a user cancel ends the run; cruise must go off")
}

// TestCruiseDisarm_GroupSessionDisarms fans the disarm out to a group the same
// way the switch is set: the group row AND every member row lose auto-approve.
func TestCruiseDisarm_GroupSessionDisarms(t *testing.T) {
	testfixtures.GroupDB(t)
	project := "/tmp/cruise-disarm-group"
	groupID, hostID, err := CreateGroup(project, "G", "codebuddy", "agent-host", "Host")
	require.NoError(t, err)
	memberID, err := AddGroupMember(project, groupID, "claude", "agent-a", "A")
	require.NoError(t, err)
	require.NoError(t, SetSessionCruise(groupID, true))
	require.NoError(t, SetGroupAutoApprove(groupID, true))

	DisarmCruiseOnRunEnd(groupID)

	assert.False(t, GetSessionCruise(groupID), "group cruise must turn itself off when the run ends")
	for _, id := range []string{groupID, hostID, memberID} {
		assert.False(t, GetSessionAutoApprove(id), "auto-approve must be off on row %s", id)
	}
}

// SessionIsUnattended：单聊/群聊看 cruise 开关，工作流看 run 的 unattended，
// 定时任务看有没有正在跑的 AI 阶段执行。
func TestSessionIsUnattended(t *testing.T) {
	testfixtures.GroupDB(t)
	project := "/tmp/unattended-probe"
	sid := cruiseTestSession(t, project)

	require.False(t, SessionIsUnattended(sid), "默认交互式")

	require.NoError(t, SetSessionCruise(sid, true))
	require.True(t, SessionIsUnattended(sid), "cruise 开关开着 = 无人值守")
	require.NoError(t, SetSessionCruise(sid, false))
	require.False(t, SessionIsUnattended(sid))

	// 工作流运行：workflow_runs.unattended = 1 的运行会话算无人值守。
	runSess := cruiseTestSession(t, project)
	_, err := store.WriteExec(
		`INSERT INTO workflow_runs (id, workflow_id, project_id, session_id, status, snapshot_json, unattended) VALUES (?, ?, ?, ?, 'running', '{}', 1)`,
		"r_unatt", "wf", 1, runSess)
	require.NoError(t, err)
	require.True(t, SessionIsUnattended(runSess), "无人值守的工作流运行")
	_, err = store.WriteExec(`UPDATE workflow_runs SET unattended = 0 WHERE id = ?`, "r_unatt")
	require.NoError(t, err)
	require.False(t, SessionIsUnattended(runSess), "交互式的工作流运行不算")

	// 定时任务：有正在跑的 AI 阶段执行 = 无人值守。
	taskSess := cruiseTestSession(t, project)
	prevSched := GlobalScheduler
	GlobalScheduler = NewScheduler()
	t.Cleanup(func() { GlobalScheduler = prevSched })
	GlobalScheduler.runningExecutions.Store(taskSess, &RunningExecution{ID: taskSess, Phase: RunningPhaseAI})
	require.True(t, SessionIsUnattended(taskSess), "正在跑的定时任务")
	GlobalScheduler.runningExecutions.Delete(taskSess)
	require.False(t, SessionIsUnattended(taskSess))

	// 空 id 永远 false（没有会话就不猜）。
	require.False(t, SessionIsUnattended(""))
}
