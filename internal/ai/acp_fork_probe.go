package ai

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// ---------------------------------------------------------------------------
// session/fork probe — "does the agent actually fork?" vs "does it advertise?"
// ---------------------------------------------------------------------------
//
// Why this exists: a forked session reuses the parent's prompt prefix, so the
// provider-side cache still applies. A backend that only REPLAYS history as text
// (what ClawBench does today for its own fork/rewind — see service/fork_context.go)
// pays full price for everything it re-injects. Knowing which agents can fork
// for real therefore decides whether a background review is cheap or expensive.
//
// Like session/delete (issue #707), the Initialize advertisement is NOT the
// answer on its own: sessionCapabilities.fork is an UNSTABLE field that several
// agents omit while implementing the method, and others advertise it while
// answering -32601. So the probe exercises the METHOD.
//
// The probe runs on a REAL session, not a made-up id. The first version used a
// bogus id and treated every JSON-RPC answer except -32601 as "supported"; an
// agent that registers the method but implements it as `raise
// NotImplementedError` answers -32603 Internal error, which that rule read as
// support. Measured on kimi 1.46.0: the ACP handler is a stub, yet the probe
// said yes. Forking a real session separates the two — a real implementation
// either forks or refuses for a business reason (empty session, unknown id,
// invalid params), while a stub only ever returns -32603.

// acpForkProbeTimeout bounds the probe. It runs on a process that just created
// a session; some agents fork by copying a transcript, so give it a little more
// room than session/delete.
const acpForkProbeTimeout = 5 * time.Second

// probeForkSession asks the agent whether it can serve session/fork, by forking
// a session the agent itself just created.
//
// Callers pass the session id returned by session/new, so the probe always runs
// against a brand-new EMPTY session: the fork is cheap, and a successful one is
// deleted immediately when the agent supports session/delete (see
// deleteProbeFork).
//
//   - success → confirmed (and the throwaway fork is deleted when the agent
//     supports session/delete)
//   - -32601 method not found → not confirmed
//   - -32603 internal error → not confirmed: the method may be registered, but
//     an implementation that answers "internal error" to a real session cannot
//     be used (this is exactly the kimi stub). Callers must not pay the cost of
//     a failed fork on every session.
//   - any other JSON-RPC answer (invalid params, unknown session, auth, busy) →
//     confirmed: the agent answered about the METHOD.
//   - no JSON-RPC answer at all (spawn failed, timeout, transport error) →
//     answered=false, so the registry keeps whatever it knew before
//
// Returns (confirmed, answered). Callers store it with
// AgentCapabilityRegistry.RecordForkSessionProbe.
func probeForkSession(ctx context.Context, conn *ACPConn, sessionID string) (confirmed, answered bool) {
	if conn == nil || sessionID == "" {
		return false, false
	}
	pctx, cancel := context.WithTimeout(ctx, acpForkProbeTimeout)
	defer cancel()

	forkedID, err := conn.probeForkSessionCall(pctx, sessionID)
	if err == nil {
		// A real fork. Delete it when the agent supports session/delete, so the
		// probe does not leave a throwaway session behind.
		if forkedID != "" && forkedID != sessionID {
			conn.deleteProbeFork(forkedID)
		}
		return true, true
	}
	if code, ok := rpcErrorCode(err); ok {
		if code == -32601 || code == -32603 {
			return false, true
		}
		// Any other JSON-RPC answer is the agent speaking about the METHOD
		// (unknown session, invalid params, busy, ...), i.e. the method exists.
		return true, true
	}
	slog.Debug("acp: session/fork probe got no answer", "error", err)
	return false, false
}

// deleteProbeFork removes the throwaway session a successful probe created.
// Best effort, and only when the agent is known to support session/delete:
// sending the method to an agent that does not implement it can crash the
// process (measured on mimo, which answers -32601 and then dies).
func (c *ACPConn) deleteProbeFork(sessionID string) {
	if c.agent != nil && !GetAgentCapabilityRegistry().GetDeleteSession(c.agent.ID) {
		slog.Debug("acp: agent has no session/delete, probe fork left in place",
			"session_id", sessionID)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), acpForkProbeTimeout)
	defer cancel()
	err := c.probeDeleteSessionCall(ctx, sessionID)
	if err == nil {
		return
	}
	if code, ok := rpcErrorCode(err); ok && code == -32601 {
		// Expected on agents that never implemented session/delete. The orphan
		// is an empty session, and the probe runs once per agent per process
		// (see below), so it cannot accumulate per session.
		slog.Debug("acp: agent has no session/delete, probe fork left in place",
			"session_id", sessionID)
		return
	}
	slog.Warn("acp: could not delete the probe's forked session",
		"session_id", sessionID, "error", err)
}

// forkProbeSettled marks agents whose fork capability has been settled by THIS
// process. The result is persisted, but the probe LOGIC can change (the first
// version produced false positives on stubs), so a restart re-settles it once
// instead of trusting a value written by an older build.
//
// The guard also keeps concurrent sessions from probing the same agent twice.
// It is in-memory on purpose: a persisted "already probed" flag would keep a
// wrong answer from an older probe forever.
var forkProbeSettled sync.Map // agentID -> struct{}

// ResetForkProbe forgets the in-process "already probed" guard for an agent.
// Called when the agent's backend changes: the persisted capability is cleared
// there too, so the next session must probe the NEW backend instead of being
// skipped by a guard that belongs to the old one.
func ResetForkProbe(agentID string) {
	if agentID != "" {
		forkProbeSettled.Delete(agentID)
	}
}

// ForkProbeSettled reports whether THIS process has settled the agent's fork
// capability. The backend-fork gate reads it so a value written by an older
// build (the first probe version had false positives) is never trusted.
func ForkProbeSettled(agentID string) bool {
	_, ok := forkProbeSettled.Load(agentID)
	return ok
}

// SetForkProbeSettledForTest marks an agent as settled in this process and
// returns a restore function. The probe is the production writer; tests that
// exercise the backend-fork gate need to fake this half of the answer.
func SetForkProbeSettledForTest(agentID string) func() {
	forkProbeSettled.Store(agentID, struct{}{})
	return func() { forkProbeSettled.Delete(agentID) }
}

// refreshForkSessionCapability probes and records the result for the agent.
// Runs on a goroutine because the caller holds c.mu on the session-creation
// path, and a slow agent must not add its timeout to every first turn.
//
// sessionID is the session session/new just returned. An empty id is a no-op:
// without a real session there is nothing to fork, and a made-up id cannot tell
// a stub from an implementation.
//
// The probe runs at most ONCE PER AGENT PER PROCESS: a successful fork creates a
// throwaway session, and agents that implement fork but not session/delete
// cannot clean it up. Re-probing on every session would leave one orphan per
// session.
func refreshForkSessionCapability(ctx context.Context, conn *ACPConn, agentID, sessionID string) {
	if agentID == "" || conn == nil || sessionID == "" {
		return
	}
	if _, loaded := forkProbeSettled.LoadOrStore(agentID, struct{}{}); loaded {
		return
	}
	go func() {
		confirmed, answered := probeForkSession(ctx, conn, sessionID)
		if !answered {
			// Our request never reached the agent: this says nothing about the
			// method, so let the next new session try again.
			forkProbeSettled.Delete(agentID)
			return
		}
		GetAgentCapabilityRegistry().RecordForkSessionProbe(agentID, confirmed, true, conn.CapabilityOrigin())
		slog.Info("acp: session/fork probe",
			"agent_id", agentID, "session_id", sessionID, "confirmed", confirmed)
	}()
}
