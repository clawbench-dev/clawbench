package service

import (
	"context"
	"errors"
	"sync"
	"time"

	"clawbench/internal/store"
)

// session_runner.go owns the single source of truth for "is this session
// running, and how do I stop it".
//
// That state used to live in two independent containers — a map[string]bool
// guarded by one mutex, and a sync.Map of cancel funcs — mutated in separate
// critical sections. The split made a "running with nothing to cancel" state
// representable, which CancelSession had to work around with a force-clear
// branch, and it left the scheduler unable to register a cancel at all (its
// executions lived only in the scheduler's own map, so a user cancel fell
// through to the force-clear path).
//
// Here a session's running state and its cancel func are ONE entry, created
// atomically. "Running" is therefore derived, not separately maintained, and
// the inconsistent state cannot be constructed.

// sessionRunner is the registry entry for one running session.
type sessionRunner struct {
	sessionID string
	ctx       context.Context
	cancel    context.CancelFunc
	pause     context.CancelCauseFunc

	// A paused execution is no longer running, but until its owner unwinds
	// it still owns the ACP stream, turn registration and cancel reason.
	// A fast resume leaves wake set for that owner's deferred release.
	executing bool
	resume    func(string) bool

	// turn is the CURRENT turn's registration, or nil between turns.
	//
	// The runner's own context spans every turn it runs (that is what makes a
	// user cancel stop the whole execution), so stopping just one turn needs a
	// narrower handle. "Interrupt and send" uses this: it must stop the reply in
	// flight while leaving the runner alive to deliver the next queued message.
	turn *sessionTurn

	// wake records that work arrived while the runner was between turns. It is
	// written by submitRunner and re-read by retireRunner, both under
	// registryMu. That is what closes the exit race: without it, a submit that
	// lands between the runner's empty-queue check and its removal would be
	// stranded with nobody left to consume it — exactly the "message never gets
	// an answer until I cancel and re-send" symptom.
	wake bool

	// released is allocated only while a turn the agent started waits for this
	// runner, and closed once the run has settled (see retiring).
	released chan struct{}
	// cancelled is set before released closes when a cancel ended the run.
	cancelled bool
}

var (
	registryMu sync.Mutex
	registry   = map[string]*sessionRunner{}
)

// submitRunner registers the intent to run work for a session.
//
// If a runner already exists it is woken and reused (created=false). Otherwise a
// new runner — owning a fresh context — is created (created=true) and the caller
// is responsible for starting exactly one execution goroutine. Creation and the
// existence check happen under one lock, so two concurrent submitters can never
// both be told they created it.
func submitRunner(sessionID string) (ctx context.Context, created bool) {
	if QueuePaused != nil {
		// Same lock order as pauseGroup's running snapshot. Either the pause
		// sees our claim or we see the pause, without a speculative running event.
		store.WriteLock()
		defer store.WriteUnlock()
		if QueuePaused(sessionID) {
			return context.Background(), false
		}
	}
	registryMu.Lock()
	defer registryMu.Unlock()

	if r, ok := registry[sessionID]; ok {
		r.wake = true
		return r.ctx, false
	}
	c, cancel := context.WithCancelCause(context.Background())
	registry[sessionID] = &sessionRunner{sessionID: sessionID, ctx: c, cancel: func() { cancel(nil) }, pause: cancel}
	terminalPushDone.Delete(sessionID)
	return c, true

}

func registerRunnerLocked(sessionID string) context.Context {
	ctx, cancel := context.WithCancelCause(context.Background())
	registry[sessionID] = &sessionRunner{sessionID: sessionID, ctx: ctx, cancel: func() { cancel(nil) }, pause: cancel}
	terminalPushDone.Delete(sessionID)
	return ctx
}

// releaseRunnerLocked drops the session's runner, and any earlier one still
// winding down, for callers that identify a run by session only.
func releaseRunnerLocked(sessionID string) {
	if r := registry[sessionID]; r != nil {
		delete(registry, sessionID)
		r.signalReleased()
	}
	for r := range retiring {
		if r.sessionID == sessionID {
			delete(retiring, r)
			r.signalReleased()
		}
	}
}

func (r *sessionRunner) signalReleased() {
	if r.released != nil {
		close(r.released)
		r.released = nil
	}
}

// retiring holds the runners that no longer make their session "running" but
// whose goroutine still has to settle the run: read its cancel reason, drop its
// queue, send its terminal event. A user's next message does not wait for that.
// A turn the agent started does, or the old run's "completed" would land on top
// of the new turn's "running" and use up its once-per-run terminal push.
var retiring = map[*sessionRunner]struct{}{}

// retireGrace bounds that wait when the old run never reports that it settled.
const retireGrace = 30 * time.Second

func beginRetireLocked(r *sessionRunner, cancelled bool) {
	delete(registry, r.sessionID)
	r.cancelled = cancelled
	retiring[r] = struct{}{}
	time.AfterFunc(retireGrace, func() {
		registryMu.Lock()
		defer registryMu.Unlock()
		finishRetireLocked(r)
	})
}

func finishRetireLocked(r *sessionRunner) {
	if _, ok := retiring[r]; ok {
		delete(retiring, r)
		r.signalReleased()
	}
}

func finishRetireByOwnerLocked(owner context.Context) {
	for r := range retiring {
		if r.ctx == owner {
			finishRetireLocked(r)
		}
	}
}

// ConcludeSessionRun ends the run that owns owner: its session stops being
// "running", so a client that reloads on the terminal event reads the final
// state. The caller calls settled once it has sent that event. A run that
// replaced this one is left alone, and the context is not cancelled.
func ConcludeSessionRun(owner context.Context, sessionID string) (settled func()) {
	registryMu.Lock()
	defer registryMu.Unlock()
	if r := registry[sessionID]; r != nil && r.ctx == owner {
		beginRetireLocked(r, false)
	}
	return func() {
		registryMu.Lock()
		defer registryMu.Unlock()
		finishRetireByOwnerLocked(owner)
	}
}

// awaitPendingStop waits for a stop that took the concluded run before it could
// end by itself. The stop has recorded its reason but not cancelled the run yet;
// settling in between would leave the reason for the session's next reply.
func awaitPendingStop(owner context.Context) {
	registryMu.Lock()
	stopping := false
	for r := range retiring {
		if r.ctx == owner {
			stopping = r.cancelled || r.turn == nil
		}
	}
	registryMu.Unlock()
	if !stopping {
		return
	}
	select {
	case <-owner.Done():
	case <-time.After(retireGrace):
	}
}

// isStopSettling reports whether a stopped run has yet to clear its queue. The
// messages in it must not be picked up as stranded ones.
func isStopSettling(sessionID string) bool {
	registryMu.Lock()
	defer registryMu.Unlock()
	for r := range retiring {
		if r.sessionID == sessionID && r.cancelled {
			return true
		}
	}
	return false
}

// ReleaseUnusedClaim gives back a claim that ran nothing. Claiming announced
// the session as running, so clients have to be told that it is not.
func ReleaseUnusedClaim(owner context.Context, sessionID string) {
	defer ConcludeSessionRun(owner, sessionID)()
	EmitSessionEventWSOnly(sessionID, statusCompleted, false)
}

// unsettledRunnerLocked returns the session's runner, or an earlier one that is
// still winding down.
func unsettledRunnerLocked(sessionID string) *sessionRunner {
	if r := registry[sessionID]; r != nil {
		return r
	}
	for r := range retiring {
		if r.sessionID == sessionID {
			return r
		}
	}
	return nil
}

func registerBackgroundTurnLocked(sessionID string, userStop func() bool) (context.Context, uint64) {
	ctx := registerRunnerLocked(sessionID)
	r := registry[sessionID]
	turnID := turnSeq.Add(1)
	r.turn = &sessionTurn{id: turnID, cancel: r.cancel, userStop: func() {
		// Here, not when the run settles: a message sent after the stop must
		// stay. An interrupt goes on with the queue instead.
		if GetCancelReason(sessionID) == cancelReasonUser {
			queued, _ := GetQueuedQueueIDs(sessionID)
			dropQueuedMessages(sessionID, queued)
		}
		if userStop != nil {
			userStop()
		}
	}}
	return ctx, turnID
}

// claimBackgroundRunner takes the session for a turn the agent started, once
// whatever runs there has settled. With a handoff context it waits for as long
// as the turn has not been abandoned: the reply may already be complete, and
// giving up would lose it. Without one it only waits out a run that is ending.
//
// userStop stops the turn in the agent and reports whether it was still
// running there. A stop aimed at the run being waited for covers such a turn
// too; a finished reply is still delivered.
func claimBackgroundRunner(handoff context.Context, sessionID string, userStop func() bool) (context.Context, uint64, bool) {
	var abandoned <-chan struct{}
	if handoff != nil {
		abandoned = handoff.Done()
	}
	for {
		registryMu.Lock()
		if IsShuttingDown() || (handoff != nil && handoff.Err() != nil) {
			registryMu.Unlock()
			return nil, 0, false
		}
		if registry[sessionID] != nil && handoff == nil {
			registryMu.Unlock()
			return nil, 0, false
		}
		previous := unsettledRunnerLocked(sessionID)
		if previous == nil {
			ctx, turnID := registerBackgroundTurnLocked(sessionID, userStop)
			registryMu.Unlock()
			announceSessionRun(sessionID)
			return ctx, turnID, true
		}
		if previous.released == nil {
			previous.released = make(chan struct{})
		}
		released := previous.released
		registryMu.Unlock()
		select {
		case <-released:
		case <-abandoned:
			return nil, 0, false
		}
		if previous.cancelled && (userStop == nil || userStop()) {
			return nil, 0, false
		}
	}
}

// A paused owner's late drain must not clear a queue already resumed by a
// different owner. The cause travels with that specific run, not its ID.
var errRunPaused = errors.New("session paused")

// runOwner identifies a claim, not a deadline for DB operations. Its zero
// value lets callers operate by session ID without matching a specific claim.
type runOwner struct {
	ctx context.Context
}

// QueuePaused is a read-only lookup installed by the composition root.
// It may be called under the store write lock.
var QueuePaused func(string) bool

func queuePaused(sessionID string) bool {
	return QueuePaused != nil && QueuePaused(sessionID)
}

// BeginSessionTurn reserves the stream through the owner's deferred finish.
// This also covers the gap before runTurn registers its per-turn cancel.
func BeginSessionTurn(owner context.Context, sessionID string) bool {
	if errors.Is(context.Cause(owner), errRunPaused) || queuePaused(sessionID) {
		return false
	}
	registryMu.Lock()
	defer registryMu.Unlock()
	r := registry[sessionID]
	if r == nil || r.ctx == nil {
		// Standalone turns and normal stops keep their existing ctx handling.
		return !errors.Is(context.Cause(owner), errRunPaused)
	}
	if r.ctx != owner || r.resume != nil {
		return false
	}
	r.executing = true
	return true
}

// A normal stop removes the runner before its drain clears the queue. An
// absent runner alone therefore does not make a terminal callback stale.
func staleRun(owner context.Context, sessionID string) bool {
	if owner == nil {
		return false
	}
	if errors.Is(context.Cause(owner), errRunPaused) {
		return true
	}
	registryMu.Lock()
	defer registryMu.Unlock()
	r := registry[sessionID]
	return r != nil && (r.ctx != owner || r.resume != nil)
}

// adoptRunner registers an externally-managed execution (the scheduler) so it is
// cancellable through CancelSession like any other session. The caller keeps
// ownership of ctx/cancel and must still call SetSessionRunning(false) when done.
func adoptRunner(ctx context.Context, cancel context.CancelFunc, sessionID string) {
	registryMu.Lock()
	defer registryMu.Unlock()
	registry[sessionID] = &sessionRunner{sessionID: sessionID, ctx: ctx, cancel: cancel}
}

// WakeSessionRunner guarantees that work already persisted for a session will be
// consumed.
//
// It exists because the wake mark is consumed, not sticky: a runner that finds
// the queue empty clears the mark and may exit on its next pass. So a caller
// that claimed the session first and persisted the row second can still lose the
// race — the runner can consume the mark, find nothing, and exit before the row
// lands.
//
// Calling this AFTER the row is visible closes that window: either a runner is
// still alive (mark set, so it will not exit before dequeuing), or none is left
// (start one). Both outcomes leave exactly one consumer for the row.
func WakeSessionRunner(sessionID string) {
	if sessionID == "" || queuePaused(sessionID) {
		return
	}
	if wakeRunnerIfPresent(sessionID) {
		return
	}
	// No runner survived: it consumed the earlier mark and exited. Start a
	// consumer for the row that is now visible.
	EnsureConsumer(sessionID)
}

// wakeRunnerIfPresent sets the wake mark on a live runner and reports whether one
// was found.
func wakeRunnerIfPresent(sessionID string) bool {
	registryMu.Lock()
	defer registryMu.Unlock()
	r, ok := registry[sessionID]
	if !ok {
		return false
	}
	r.wake = true
	return true
}

// retireRunner removes a session's runner when its work queue looks empty.
//
// Returns true when the runner was removed and the caller must exit. Returns
// false when work arrived after the caller last looked, in which case the caller
// must keep going rather than exit and strand that work.
//
// This replaces the old "self-heal after 100ms" workaround: the decision to exit
// and the check for late work are now one atomic step.
func retireRunner(sessionID string) bool {
	return runOwner{}.retire(sessionID)
}

func retireClaimedRunner(owner context.Context, sessionID string) bool {
	return runOwner{ctx: owner}.retire(sessionID)
}

func (owner runOwner) retire(sessionID string) bool {
	registryMu.Lock()
	defer registryMu.Unlock()

	r, ok := registry[sessionID]
	if !ok || r.resume != nil || (owner.ctx != nil && r.ctx != owner.ctx) {
		return true // already gone (cancelled) — nothing to retire
	}
	if r.wake {
		r.wake = false
		return false
	}
	beginRetireLocked(r, false)
	return true
}

// removeRunner drops the registry entry without cancelling its context.
//
// Used by the run's own winding-down path (SetSessionRunning(false) and the
// terminal-event helper): the owner is exiting anyway, and cancelling there
// would abort work that still has to run (emitting the terminal event,
// persisting the final message).
func removeRunner(sessionID string) {
	registryMu.Lock()
	releaseRunnerLocked(sessionID)
	registryMu.Unlock()
}

// takeRunner removes and returns the runner so the caller can cancel it.
//
// The cancel func is invoked by the caller OUTSIDE registryMu: cancelling runs
// arbitrary executor cleanup, and holding the lock across it would risk
// lock-order inversion with the ACP connection manager, whose idle sweep calls
// back into IsSessionRunning while holding its own mutex.
func stopRunner(sessionID string, resume func(string) bool) (*sessionRunner, bool) {
	registryMu.Lock()
	defer registryMu.Unlock()
	r := registry[sessionID]
	if r == nil {
		return nil, false
	}
	if r.resume != nil {
		if resume != nil {
			// A second pause supersedes a resume still waiting for this owner.
			r.wake = false
		}
		return nil, false
	}
	if resume != nil && r.pause != nil && (r.executing || r.turn != nil) {
		r.resume, r.wake = resume, false
		if r.turn != nil {
			sessionCancelReasons.Store(sessionID, cancelReasonUser)
			r.turn = nil
		}
	} else {
		delete(registry, sessionID)
	}
	return r, true

}

func takeRunner(sessionID string, cancelled bool) (*sessionRunner, bool) {
	registryMu.Lock()
	defer registryMu.Unlock()
	r, ok := registry[sessionID]
	if cancelled {
		// A late or repeated stop finds no runner. The previous run may still be
		// settling then, and only that run can say when it is done.
		if ok {
			beginRetireLocked(r, true)
		}
		return r, ok
	}
	releaseRunnerLocked(sessionID)
	return r, ok
}

// runnerContext returns the execution context for a running session, or nil.
func runnerContext(sessionID string) context.Context {
	registryMu.Lock()
	defer registryMu.Unlock()
	if r, ok := registry[sessionID]; ok && r.resume == nil {
		return r.ctx
	}
	return nil
}

// isRunnerRegistered reports whether a runner exists for the session.
func isRunnerRegistered(sessionID string) bool {
	registryMu.Lock()
	defer registryMu.Unlock()
	r := registry[sessionID]
	return r != nil && r.resume == nil
}

// runningRunnerIDs snapshots the registered session ids.
func runningRunnerIDs() []string {
	registryMu.Lock()
	defer registryMu.Unlock()
	ids := make([]string, 0, len(registry))
	for id, r := range registry {
		if r.resume == nil {
			ids = append(ids, id)
		}
	}
	return ids
}

// allRunners snapshots the registry so shutdown can cancel every execution
// without holding the lock while cancelling.
func allRunners() []*sessionRunner {
	registryMu.Lock()
	defer registryMu.Unlock()
	out := make([]*sessionRunner, 0, len(registry))
	for _, r := range registry {
		out = append(out, r)
	}
	return out
}

// FinishSessionRun removes a session's runner and cancels its execution
// context. Callers use it as the single deferred cleanup for an execution
// goroutine, replacing the previous sequence of separate unregister/cancel/
// clear-flag defers whose order was load-bearing.
func FinishSessionRun(sessionID string) {
	if r, ok := takeRunner(sessionID, false); ok {
		if r.cancel != nil {
			r.cancel()
		}
	}
}

// FinishClaimedSessionRun releases only the caller's claim. A turn can retire
// before broadcasting done, then unwind after a new prompt or history sync
// already owns the session.
func FinishClaimedSessionRun(owner context.Context, sessionID string) bool {
	if owner == nil {
		return false
	}
	return runOwner{ctx: owner}.release(sessionID, true)
}

func (owner runOwner) release(sessionID string, cancel bool) bool {
	registryMu.Lock()
	finishRetireByOwnerLocked(owner.ctx)
	r, ok := registry[sessionID]
	if !ok || (owner.ctx != nil && r.ctx != owner.ctx) {
		registryMu.Unlock()
		return false
	}
	delete(registry, sessionID)
	if r.resume != nil {
		// The executor may already have read its reason when pause arrived.
		sessionCancelReasons.CompareAndDelete(sessionID, cancelReasonUser)
	}
	r.signalReleased()
	registryMu.Unlock()
	if r.resume != nil {
		// PauseSession owns cancellation. Never race its cause with cancel(nil).
		if r.wake && store.ReadDBReady() && GetQueuedCount(sessionID) > 0 {
			r.resume(sessionID)
		}
		return false
	}
	if cancel && r.cancel != nil {
		r.cancel()
	}
	return true
}

// RegisterExternalExecution registers an execution whose lifecycle is managed
// outside the interactive runner (the scheduler). It becomes cancellable through
// CancelSession, and the caller remains responsible for clearing the running
// state when the execution ends.
func RegisterExternalExecution(ctx context.Context, cancel context.CancelFunc, sessionID string) {
	adoptRunner(ctx, cancel, sessionID)
}
