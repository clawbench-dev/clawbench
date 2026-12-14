package ai

import (
	"testing"
	"time"
)

// issue #826: the pool-wide manager lock (m.mu) must never be held while a
// per-connection lock (conn.mu) is taken. One connection mid-establish holds
// conn.mu for seconds to minutes (spawn + session/new + config reapply), and
// while the scan held m.mu every GetConn / GetOrCreateConn /
// GetPendingApprovalSessionIDs call queued behind it — which is what made
// /api/ai/sessions/overview hang and vanish.
func TestACPConnManager_GetConnByAgentIDNeverWaitsOnConnLock(t *testing.T) {
	m := &ACPConnManager{conns: map[string]*ACPConn{}}
	busy := newACPConn(nil, "busy-session")
	m.SetConnForTest("busy-session", busy)

	busy.mu.Lock() // a long establish/setup holds the connection lock
	defer busy.mu.Unlock()

	done := make(chan struct{})
	go func() {
		_ = m.GetConnByAgentID("any-agent")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("GetConnByAgentID blocked while a connection's c.mu was held")
	}
}

// The idle-sweep scanner used to hold m.mu while blocking on each conn.mu, so
// one busy connection froze the whole pool.
func TestACPConnManager_IdleScanNeverBlocksPoolOnOneConnLock(t *testing.T) {
	m := &ACPConnManager{conns: map[string]*ACPConn{}}
	busy := newACPConn(nil, "busy-session")
	m.SetConnForTest("busy-session", busy)

	busy.mu.Lock()

	scanDone := make(chan struct{})
	go func() {
		_, _ = m.collectIdleConns()
		close(scanDone)
	}()

	// While the scan is stuck on busy.mu, an unrelated GetConn must still work.
	got := make(chan struct{})
	go func() {
		_ = m.GetConn("some-other-session")
		close(got)
	}()
	select {
	case <-got:
	case <-time.After(2 * time.Second):
		busy.mu.Unlock()
		t.Fatal("pool-wide m.mu was held by the idle scan waiting on one connection's c.mu")
	}

	// Release the busy connection; the scan then finishes promptly.
	busy.mu.Unlock()
	select {
	case <-scanDone:
	case <-time.After(2 * time.Second):
		t.Fatal("idle scan did not finish after the connection lock was released")
	}
}
