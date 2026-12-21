package handler

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"clawbench/internal/agentstore"
	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/ws"
)

// Auto-probe of an ACP agent's capabilities on its first session.
//
// An ACP agent's model list, thinking levels, modes and slash commands are not
// local knowledge: the agent reports them during its session handshake, and the
// AgentCapabilityRegistry persists them. A freshly installed agent therefore has
// NOTHING to show — the pickers are empty until the first message triggers a
// handshake, which is exactly the state a user reads as "this agent is broken".
//
// So when a session is created for an agent whose capability snapshot is still
// empty, we run the same probe the manual "refresh" button runs (see
// ai.ProbeACPState: one throwaway session, then delete it) in the background. The
// probe writes the registry, which persists on its own, and then we tell clients
// the agent list changed so every open picker fills in.
//
// Failures are silent by design: the probe spawns a real process and can fail
// for ordinary reasons (not signed in, no network, a slow cold start). The first
// real turn runs the same handshake and would populate everything anyway, so a
// failure here only means the lists stay empty a little longer. Logging it and
// moving on is better than an error toast for something the user did not ask for
// and cannot act on.

const (
	// autoProbeTimeout bounds one automatic probe. It reuses the automatic
	// budget (not the longer manual one): nobody asked for this probe, so a slow
	// answer is abandoned rather than kept alive at the user's expense.
	autoProbeTimeout = acpProbeTimeout
)

// autoProbeInFlight tracks agents with a probe already running, so creating
// three sessions in a row does not spawn three processes for the same agent.
var (
	autoProbeMu       sync.Mutex
	autoProbeInFlight = map[string]bool{}
	// autoProbeLastError holds the reason the most recent probe failed, per
	// agent, so the UI can say WHY instead of silently letting the mask vanish.
	//
	// Memory-only on purpose: it describes the LAST ATTEMPT, not the agent. A
	// restart starts a fresh attempt anyway, so an error from a previous run
	// would be stale rather than useful. Cleared as soon as a probe succeeds.
	autoProbeLastError = map[string]string{}
	// autoProbeAttempt counts started probes per agent. The client includes it
	// in the dismissal key for the failure notice: auth errors are often
	// byte-identical on retry, and without a per-attempt discriminator a
	// dismissed message would swallow the next identical failure.
	autoProbeAttempt = map[string]int{}
)

// autoProbeFailure returns the reason the last probe for this agent failed, or
// "" when the last attempt succeeded (or none has run).
func autoProbeFailure(agentID string) string {
	autoProbeMu.Lock()
	defer autoProbeMu.Unlock()
	return autoProbeLastError[agentID]
}

// autoProbeRunning reports whether a capability probe is running RIGHT NOW for
// this agent.
//
// This — not "has it ever been asked" — is what the chat surface's waiting mask
// is drawn from. The two used to be the same flag, which made the mask appear on
// every session of an agent that had never been probed: opening an EXISTING
// session does not start a probe, so the user watched "syncing…" while nothing
// was syncing and had to sit out the frontend's fallback budget for no reason.
func autoProbeRunning(agentID string) bool {
	autoProbeMu.Lock()
	defer autoProbeMu.Unlock()
	return autoProbeInFlight[agentID]
}

// autoProbeAttemptNo returns how many probes have STARTED for this agent in
// this process. Exposed so the client can key a dismissed failure notice to one
// attempt: the next attempt, even with an identical message, is a new key.
func autoProbeAttemptNo(agentID string) int {
	autoProbeMu.Lock()
	defer autoProbeMu.Unlock()
	return autoProbeAttempt[agentID]
}

// resetAutoProbeBookkeeping forgets everything remembered about this agent's probes.
//
// Called when the agent's identity changes under us — its backend was switched,
// its ACP command was edited, or it was deleted. What is remembered describes
// the agent that WAS: a failure message naming the previous backend's login
// command would otherwise stay on the new one until a probe succeeds, and a
// leftover "in flight" slot would keep the waiting mask up for an agent that
// will never report again.
//
// The in-flight slot is cleared too: a probe still running belongs to the old
// backend and its result is dropped by the capability registry (see
// AgentCapabilityRegistry.attributeWrite), so nothing would ever clear the slot.
func resetAutoProbeBookkeeping(agentID string) {
	if agentID == "" {
		return
	}
	autoProbeMu.Lock()
	delete(autoProbeLastError, agentID)
	delete(autoProbeInFlight, agentID)
	delete(autoProbeAttempt, agentID)
	autoProbeMu.Unlock()
}

// maybeAutoProbeAgentState starts a background capability probe when the agent
// has never reported anything, and returns immediately.
//
// Deliberately called on session CREATION, not on every turn: the point is to
// fill the empty pickers before the user picks anything, and a turn already
// performs a handshake on its own.
func maybeAutoProbeAgentState(agent *model.Agent, projectPath string) {
	if agent == nil || projectPath == "" {
		return
	}
	// Only ACP agents have capabilities to report. A CLI agent's model list
	// comes from discovery, which already ran.
	if !agentUsesACP(agent) {
		return
	}
	// Skip agents that already answered. ACPInitialized is the persisted record of
	// "the runtime has been asked" — set on success only, including a success
	// with zero models — so an agent that publishes no list is asked once, not on
	// every new session.
	//
	// Deliberately NOT caps.HasData(): that also counts modes / thinking efforts /
	// slash commands, so a backend that reports those but never a model list
	// would stop being probed while still counting as "no models confirmed" —
	// exactly the gap that left the chat surface waiting with nothing to lift it.
	if agent.ACPInitialized || ai.HasConfirmedACPModels(agent.ID) {
		return
	}

	autoProbeMu.Lock()
	if autoProbeInFlight[agent.ID] {
		autoProbeMu.Unlock()
		return
	}
	autoProbeInFlight[agent.ID] = true
	// Bumped here, not on completion: the client must be able to tell a new
	// attempt apart from the previous one even when this probe fails before any
	// client observes modelsSyncing=true.
	autoProbeAttempt[agent.ID]++
	autoProbeMu.Unlock()

	// Tell clients the probe STARTED. Without this the mask has no way to learn
	// that a sync is in flight: the handle returned by POST /api/ai/sessions is
	// fire-and-forget (the response does not wait for a process to spawn), so the
	// client's next /api/agents may land before this map was set. The completion
	// broadcast further down covers the other end.
	broadcastAgentsUpdated()

	// Snapshot: the probe runs a real process, and the shared pointer may be
	// replaced by a concurrent reload meanwhile (same reason the manual refresh
	// snapshots).
	snapshot := *agent

	go func() {
		defer func() {
			autoProbeMu.Lock()
			delete(autoProbeInFlight, snapshot.ID)
			autoProbeMu.Unlock()
		}()

		ctx, cancel := context.WithTimeout(context.Background(), autoProbeTimeout)
		defer cancel()

		start := time.Now()
		res, err := ai.RunACPStateProbe(ctx, &snapshot, projectPath)
		if err != nil {
			slog.Info("auto probe of agent state failed; the first turn will populate it",
				"agent", snapshot.ID,
				"elapsed", time.Since(start),
				"error", err)
		} else {
			slog.Info("auto probe of agent state done",
				"agent", snapshot.ID,
				"models", len(res.Models),
				"modes", len(res.Modes),
				"efforts", len(res.Efforts),
				"commands", len(res.Commands),
				"elapsed", time.Since(start))
		}

		// Broadcast on SUCCESS AND FAILURE.
		//
		// The chat surface locks its input while a probe is running (modelsSyncing
		// in /api/agents) and lifts that lock when the re-fetch stops saying so.
		// A failed probe changes nothing in the registry, so it looks redundant —
		// but clients have no other signal that the attempt is OVER. The re-fetch
		// this triggers is what lets the UI stop saying "initializing" and let the
		// user type.
		//
		// Mark the agent initialized ONLY on success. "Success" includes a probe
		// that came back with zero models: we asked, it answered, so there is
		// nothing left to wait for.
		//
		// A failure must not mark it. That failure is evidence about the attempt
		// (no login, no network, cold-start timeout), not about the agent's
		// shape — and marking it would silently stop the automatic sync right
		// where the user is about to fix the cause.
		//
		// Persisted (not in-memory) because this is a long-lived fact: an agent
		// that answered once must not be re-locked by a restart.
		// Record WHY it failed, so the waiting mask can turn into an explanation
		// instead of disappearing without a word. The message is the agent's own
		// (many of them name the exact login command to run), which is far more
		// actionable than anything we could phrase generically.
		autoProbeMu.Lock()
		if err != nil {
			autoProbeLastError[snapshot.ID] = err.Error()
		} else {
			delete(autoProbeLastError, snapshot.ID)
		}
		autoProbeMu.Unlock()

		if err == nil {
			markACPInitialized(snapshot.ID)
		}
		// Clear the in-flight slot BEFORE the broadcast. The defer at the top is
		// only panic safety: a client that re-fetches on this event must not observe
		// modelsSyncing=true for a probe that already returned, or the mask waits
		// out its fallback timer and the failure notice (which only appears once
		// the client sees pending=false) never shows.
		autoProbeMu.Lock()
		delete(autoProbeInFlight, snapshot.ID)
		autoProbeMu.Unlock()
		broadcastAgentsUpdated()
	}()
}

// clearACPInitialized forgets that the runtime was ever asked, in both the
// persistent row and the in-memory record — the mirror image of
// markACPInitialized, for when the agent's ACP surface changes (a different
// command, a different backend).
//
// Without it the automatic probe skips the new runtime as "already asked", and
// the pickers stay empty until a real turn happens.
func clearACPInitialized(agentID string) {
	if agentID == "" {
		return
	}
	if err := agentstore.ClearAgentACPInitialized(agentID); err != nil {
		slog.Warn("failed to clear acp_initialized", "agent", agentID, "error", err)
	}
	// Mirror the flag onto the in-memory harness (the agent's copy is derived
	// from it, so clearing only the agent would be reverted by the publish).
	//
	// Only while this agent is the harness's LAST user: the flag lives on the
	// harness row now, and a sibling that is still running there has been asked
	// already — flipping the flag under it would send it through the automatic
	// probe again. (Deleting an agent is the common case: the row is gone, so
	// the store write above was a no-op and this mirror is the only thing that
	// would have changed.)
	if a := model.GetAgent(agentID); a != nil && a.HarnessID != "" && harnessHasNoOtherAgent(a.HarnessID, agentID) {
		model.UpdateHarness(a.HarnessID, func(h *model.Harness) {
			h.ACPInitialized = false
		})
	}
	model.UpdateAgent(agentID, func(a *model.Agent) {
		a.ACPInitialized = false
	})
}

// harnessHasNoOtherAgent reports whether no agent other than exceptID runs on
// this harness. True when the harness is unknown (a fixture keyed by agent id).
func harnessHasNoOtherAgent(harnessID, exceptID string) bool {
	if model.GetHarness(harnessID) == nil {
		return true
	}
	for _, a := range model.GetAgentList() {
		if a != nil && a.ID != exceptID && a.HarnessID == harnessID {
			return false
		}
	}
	return true
}

// resetAgentRuntimeState drops everything the OLD runtime of this agent left
// behind: its reported capability (models, modes, thinking levels, commands),
// the probe bookkeeping (failure message, in-flight slot, attempt counter) and
// the "already asked" flag.
//
// One helper because the three belong together: every path that changes which
// AI the agent runs on needs all of them, and a caller that remembers two out of
// three leaves a different stale answer behind. `switch-backend` does its own
// version of this (its row update clears the columns in the same transaction),
// so this covers the paths that swap the agent program in place.
func resetAgentRuntimeState(agentID string) {
	if agentID == "" {
		return
	}
	ai.GetAgentCapabilityRegistry().Forget(agentID)
	resetAutoProbeBookkeeping(agentID)
	clearACPInitialized(agentID)
}

// markACPInitialized records that the runtime ANSWERED a capability probe —
// whether or not it returned any models — in both the persistent row and the
// in-memory record.
//
// One helper because both probe paths (automatic on session creation, manual
// "refresh models") reach the same conclusion and must not drift: the memory
// half is easy to forget, and forgetting it leaves /api/agents reporting
// "unconfirmed" until a restart reloads the row.
func markACPInitialized(agentID string) {
	// Clear any reason left by an earlier failure. Success means there is
	// nothing to explain, and the manual "refresh models" path reaches here
	// without passing the automatic probe's own error bookkeeping — leaving the
	// old reason behind made a successful manual refresh pop a stale failure
	// banner for agents that answer with no models (kimi, openclaw, qodercn).
	autoProbeMu.Lock()
	delete(autoProbeLastError, agentID)
	autoProbeMu.Unlock()

	if err := agentstore.MarkAgentACPInitialized(agentID); err != nil {
		slog.Warn("failed to record acp_initialized", "agent", agentID, "error", err)
	}
	// The flag belongs to the HARNESS row now, so the in-memory harness must be
	// updated too: agent.ACPInitialized is DERIVED from it on every publish
	// (applyBackendDerived), so flipping only the agent would be overwritten.
	if a := model.GetAgent(agentID); a != nil && a.HarnessID != "" {
		model.UpdateHarness(a.HarnessID, func(h *model.Harness) {
			h.ACPInitialized = true
		})
	}
	// The API answers from memory, not from a per-request DB read.
	model.UpdateAgent(agentID, func(a *model.Agent) {
		a.ACPInitialized = true
	})
}

// broadcastAgentsUpdated tells every client the agent list changed, so they
// re-read /api/agents. Used at both ends of a capability probe: the start so the
// waiting mask can appear, and the finish so it can lift.
func broadcastAgentsUpdated() {
	if mgr := ws.GetManager(); mgr != nil {
		mgr.BroadcastEvent(ws.ServerMessage{
			Type:  ws.MessageTypeEvent,
			ID:    ws.GenerateEventID(),
			Event: "agents_updated",
		})
	}
}
