package ai

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

// A backend that can start a turn on its own after the prompt returned
// (CodeBuddy's background_drain) reports nothing while its background task
// runs. The idle sweep must not reap that connection on the normal window —
// killing the process discards the in-memory follow-up and the result is lost.
func TestIdleSweepHonorsUnsolicitedTurnGrace(t *testing.T) {
	restore := model.SetBackendRegistryForTest([]model.BackendSpec{
		{ID: "cb", Backend: "cb", ACPUnsolicitedTurns: true},
		{ID: "plain", Backend: "plain"},
	})
	t.Cleanup(restore)

	newConn := func(backend string, idle time.Duration) *ACPConn {
		return &ACPConn{
			alive:    true,
			agent:    &model.Agent{Backend: backend},
			lastUsed: time.Now().Add(-idle),
		}
	}
	cb := newConn("cb", 10*time.Minute)
	plain := newConn("plain", 10*time.Minute)
	m := &ACPConnManager{conns: map[string]*ACPConn{"cb": cb, "plain": plain}}

	candidates, _ := m.collectIdleConns()
	require.Len(t, candidates, 1, "only the ordinary backend is idle at 10 minutes")
	require.Equal(t, "plain", candidates[0].sid)

	// Past the long grace the background-drain connection is reclaimable too:
	// the grace is a delay, not an exemption.
	cb.mu.Lock()
	cb.lastUsed = time.Now().Add(-unsolicitedTurnIdleGrace - time.Minute)
	cb.mu.Unlock()
	candidates, _ = m.collectIdleConns()
	require.Len(t, candidates, 2)
}

// killIdleConns re-checks every candidate against the same timeout, so a
// background-drain connection collected under a stale view is still spared.
func TestKillIdleConnsRechecksUnsolicitedTurnGrace(t *testing.T) {
	restore := model.SetBackendRegistryForTest([]model.BackendSpec{
		{ID: "cb", Backend: "cb", ACPUnsolicitedTurns: true},
	})
	t.Cleanup(restore)

	conn := &ACPConn{
		alive:    true,
		agent:    &model.Agent{Backend: "cb"},
		lastUsed: time.Now().Add(-10 * time.Minute),
	}
	m := &ACPConnManager{conns: map[string]*ACPConn{"cb": conn}}

	m.killIdleConns([]idleEntry{{sid: "cb", lastActivity: conn.lastUsed.UnixNano()}})
	require.True(t, conn.alive, "a background-drain connection inside the grace must survive the re-check")
}
