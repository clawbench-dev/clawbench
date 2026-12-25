package service

import (
	"context"
	"log/slog"

	"clawbench/internal/ai"
	"clawbench/internal/i18n"
	"clawbench/internal/model"
	"clawbench/internal/store"
)

// cruise.go owns the SINGLE-CHAT "auto-cruise" policy: keep the AI working
// until it explicitly confirms the task is complete, instead of handing the
// floor back to the user the moment a reply finishes.
//
// It is the single-chat counterpart of the group orchestrator's cruise mode
// (design §15). Group cruise intercepts four "hand back" points (host end tag,
// relay drain, @User, a question); single chat has exactly ONE — the reply
// finishing — so its cruise is a loop of CONFIRMATION rounds:
//
//   - turn 1 is the user's own message (with the cruise addendum riding its
//     prompt, see BuildChatRequest);
//   - every turn after that is a hidden confirmation round (the confirmation
//     prompt is prepended to the prompt, never persisted);
//   - a CONFIRMATION round that emits the goal-satisfied block ends the run
//     (the STRICT rule: an ordinary reply's tag does NOT end it — see below);
//   - the confirmation-round count is bounded by the existing global
//     chat.group_max_speeches cap, so a model that never confirms cannot spin
//     forever.
//
// The policy lives here (not in the drain loop) for the same reason
// auto_continue.go does: the interactive drain loop and the shared launch path
// both need it, and two copies would drift.

// CruiseRunnerConfig describes how to run one session's confirmation rounds.
type CruiseRunnerConfig struct {
	// Ctx is the session's execution context — the same one CancelSession
	// cancels. The runner checks it before starting a confirmation round so a
	// cancel landing during the previous turn's teardown does not launch one.
	Ctx context.Context

	SessionID   string
	ProjectPath string
	BackendName string

	// RunTurn executes exactly one confirmation round and returns its outcome.
	// The caller supplies it because the interactive handler and the shared
	// launch path build their requests differently; everything else (gating,
	// system lines, the per-turn boundary, the confirmation prompt) is shared.
	RunTurn func(prompt string) DrainResult
}

// NewCruiseRunner builds the DrainConfig.CruiseContinue hook for a session.
//
// It is called by the drain loop after a turn finished CLEANLY, with `attempt`
// being the 1-based index of the confirmation round about to run (1 = the first
// confirmation round, right after the user's own message). It returns the
// confirmation round's result and ok=true to continue the loop, or ok=false to
// stop (the caller then runs its normal terminal handling on prev).
//
// The strict rule: only a CONFIRMATION round's the goal-satisfied block
// counts. A tag in the user's own turn (attempt == 1) is ignored — letting the
// model end the run by its own say-so is exactly the premature wrap-up cruise
// exists to prevent. So the runner NEVER stops on attempt == 1; it always runs
// at least one confirmation round.
func NewCruiseRunner(cfg CruiseRunnerConfig) func(attempt int, prev DrainResult) (DrainResult, bool) {
	return func(attempt int, prev DrainResult) (DrainResult, bool) {
		if !GetSessionCruise(cfg.SessionID) {
			return prev, false
		}

		// A PREVIOUS confirmation round declared the goal met → stop. attempt>1
		// because attempt==1's `prev` is the user's own turn, whose tag must NOT
		// end the run (the strict rule above).
		if attempt > 1 && prev.GoalSatisfied {
			writeGroupSystemMessage(cfg.ProjectPath, cfg.SessionID, i18n.T(
				i18n.LocalizerForLocale(model.Language), "CruiseSatisfied",
				map[string]any{"Rounds": attempt - 1},
			))
			return prev, false
		}

		// Budget: at most GetGroupMaxSpeeches() confirmation rounds. attempt is
		// the round we are about to run, so `attempt-1` rounds have already run;
		// stop once they reach the cap. The cap is the same global setting group
		// chat uses (chat.group_max_speeches, default 100) — no new knob.
		if attempt-1 >= GetGroupMaxSpeeches() {
			writeGroupSystemMessage(cfg.ProjectPath, cfg.SessionID, i18n.T(
				i18n.LocalizerForLocale(model.Language), "CruiseMaxRounds",
			))
			slog.Info("cruise: confirmation-round cap reached",
				slog.String("session", cfg.SessionID),
				slog.Int("rounds", attempt-1),
				slog.Int("cap", GetGroupMaxSpeeches()))
			return prev, false
		}

		if cfg.Ctx.Err() != nil || !IsSessionRunning(cfg.SessionID) {
			slog.Info("cruise: skipped, session no longer running",
				slog.String("session", cfg.SessionID),
				slog.Int("attempt", attempt))
			return prev, false
		}

		// Visible trace: the ONLY user-facing signal that the AI is confirming
		// rather than answering a new message (the confirmation prompt itself is
		// never persisted). Written before the round so the timeline reads
		// naturally: line, then the AI's confirmation reply.
		writeGroupSystemMessage(cfg.ProjectPath, cfg.SessionID, i18n.T(
			i18n.LocalizerForLocale(model.Language), "CruiseConfirming",
		))

		// Close the previous turn's bubble BEFORE the confirmation round starts,
		// so the frontend finalizes it without ending the run (the loading state
		// and stop button stay armed). Without this per-turn boundary the prior
		// bubble keeps its spinner until the whole run's terminal `done`.
		emitTurnFinalize(cfg.SessionID, prev.MsgID)

		return cfg.RunTurn(BuildCruiseSingleConfirmPrompt()), true
	}
}

// UnattendedNoAskNote is the shared "nobody can answer — do not ask" instruction
// appended/prepended to a turn's prompt whenever the run is unattended (a
// scheduled task execution, or a workflow run in unattended mode). It rides the
// prompt (transient) rather than the system prompt for the same reason the
// cruise addendum does: a resumed CLI may not re-send the system prompt.
const UnattendedNoAskNote = "当前是无人值守模式，没有人能回答你的问题。" +
	"请不要向用户提问（不要写 ask 卡片块），信息不足就按最合理的假设继续，" +
	"并在产出里说明你选了什么、为什么。"

// UnattendedNudge is the follow-up sent when the model wrote an ask card anyway
// in a context where nobody can answer (unattended run, or a workflow node whose
// 「允许提问」 switch is off). It tells the model to decide on its own and carry on.
const UnattendedNudge = "当前是无人值守模式，没有人能回答你的问题。" +
	"请不要向用户提问、不要等待确认，按最合理的假设直接继续完成任务，并在产出里说明你的假设。"

// SessionIsUnattended reports whether the session is running unattended right
// now: the "needs confirm" MCP gate asks this before popping a confirmation
// card, because nobody is watching an unattended run.
//
// Three ways a session is unattended:
//   - single chat / group chat: the session's cruise switch (context_state);
//   - a scheduled task execution: any running AI-phase task execution on the
//     session (the scheduler owns that state);
//   - a workflow node session: its run is in unattended mode.
//
// Hidden connection-binding rows (group members, workflow node rows) are mapped
// to the timeline the user is looking at first, so the caller can pass whatever
// session id the MCP request was attributed to.
func SessionIsUnattended(sessionID string) bool {
	if sessionID == "" || !store.ReadDBReady() {
		return false
	}
	// A member row / node row is an internal binding: the switch (or run) lives
	// on the timeline row it belongs to.
	sessionID = ResolveTimelineSessionID(sessionID)
	if GetSessionCruise(sessionID) {
		return true
	}
	if workflowRunIsUnattended(sessionID) {
		return true
	}
	return scheduledExecutionRunning(sessionID)
}

// workflowRunIsUnattended reports whether sessionID is the run session of a
// workflow run that is in unattended mode.
func workflowRunIsUnattended(runSessionID string) bool {
	var unattended int
	err := store.ReadDB().QueryRow(
		`SELECT unattended FROM workflow_runs WHERE session_id = ? LIMIT 1`, runSessionID,
	).Scan(&unattended)
	return err == nil && unattended == 1
}

// scheduledExecutionRunning reports whether a scheduled task is currently
// running an AI turn on this session. A task run is unattended by definition:
// nobody is waiting to approve anything.
func scheduledExecutionRunning(sessionID string) bool {
	if GlobalScheduler == nil {
		return false
	}
	found := false
	GlobalScheduler.runningExecutions.Range(func(_, value any) bool {
		exec, ok := value.(*RunningExecution)
		if !ok || exec == nil || exec.Phase != RunningPhaseAI {
			return true
		}
		if exec.ID == sessionID {
			found = true
			return false
		}
		return true
	})
	return found
}

// DisarmCruiseOnRunEnd turns a session's auto-cruise switch back OFF when the
// run that was cruising has ENDED — cruise is a one-shot: enable it, send one
// message, and when that run finishes the switch is off again. Without this
// the switch stayed on for every later message in the session until the user
// remembered to click it off.
//
// It also turns off the auto-approve that enabling cruise FORCED on (the
// one-directional hard default): leaving it on after a one-shot cruise would
// quietly keep the session running unattended for every future turn.
//
// NOT a restart/shutdown interruption: that is not a finished run — the turn
// was cut off mid-flight and restart-resume continues it. The switch must
// survive so the resumed turn keeps cruising (a hard kill runs no code at all,
// so the switch is still on at the next startup for the same reason).
func DisarmCruiseOnRunEnd(sessionID string) {
	if sessionID == "" || !store.ReadDBReady() {
		return
	}
	if IsShuttingDown() || GetCancelReason(sessionID) == cancelReasonRestart {
		slog.Info("cruise: kept on across a restart/shutdown interruption",
			slog.String("session", sessionID))
		return
	}
	if !GetSessionCruise(sessionID) {
		return
	}
	_ = SetSessionCruise(sessionID, false)
	ApplySessionAutoApprove(sessionID, false)
}

// ApplySessionAutoApprove persists the auto-approve switch for a session (fanning
// it out to every member row of a group) and pushes it onto the live ACP
// connections, which is where the permission handler reads it.
//
// Shared by the settings PATCH handlers and DisarmCruiseOnRunEnd so the two
// cannot drift on the group fan-out.
func ApplySessionAutoApprove(sessionID string, enabled bool) {
	if IsGroupSession(sessionID) {
		//nolint:errcheck,gosec // best-effort persistence; failure is non-fatal for an idempotent update
		SetGroupAutoApprove(sessionID, enabled)
		members, err := ListGroupMembers(sessionID)
		if err != nil {
			return
		}
		for _, m := range members {
			if conn := ai.GetACPConnManager().GetConn(m.ID); conn != nil {
				conn.SetAutoApprove(enabled)
			}
		}
		return
	}
	//nolint:errcheck,gosec // best-effort persistence; failure is non-fatal for an idempotent update
	UpdateSessionAutoApprove(sessionID, enabled)
	if conn := ai.GetACPConnManager().GetConn(sessionID); conn != nil {
		conn.SetAutoApprove(enabled)
	}
}
