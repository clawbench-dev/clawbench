package ai

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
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

// A connection busy mid-establish holds conn.mu; reading its pending-approval
// state must neither block nor report "none" when an approval is actually
// waiting (the atomic counter is the lock-free source of truth).
func TestACPConnManager_GetPendingApprovalSessionIDs_DoesNotBlockOrHideBusyConn(t *testing.T) {
	m := &ACPConnManager{conns: map[string]*ACPConn{}}
	busy := newACPConn(nil, "busy-approval")
	busy.client = NewClawBenchACPClient()
	busy.client.connRef = busy
	busy.client.RegisterPendingPermissionForTest("k1", &PendingPermissionForTest{SessionID: "acp-1", ToolCallID: "t1"})
	busy.acpSID = "acp-1"
	m.SetConnForTest("busy-approval", busy)

	busy.mu.Lock() // a long establish holds conn.mu
	defer busy.mu.Unlock()

	done := make(chan map[string]bool, 1)
	go func() { done <- m.GetPendingApprovalSessionIDs() }()
	select {
	case got := <-done:
		assert.True(t, got["busy-approval"],
			"a busy connection with a waiting approval must still be reported")
	case <-time.After(2 * time.Second):
		t.Fatal("GetPendingApprovalSessionIDs blocked on a busy connection's conn.mu")
	}
}

// Two goroutines racing to create the same pool entry must converge on one
// connection (the pool holds exactly one ACPConn per session key).
func TestACPConnManager_GetOrCreateConn_SingleEntryPerSession(t *testing.T) {
	m := &ACPConnManager{conns: map[string]*ACPConn{}}
	m.mu.Lock()
	first := newACPConn(nil, "race-sid")
	m.conns["race-sid"] = first
	m.mu.Unlock()

	const n = 8
	results := make(chan *ACPConn, n)
	for i := 0; i < n; i++ {
		go func() {
			m.mu.Lock()
			c, ok := m.conns["race-sid"]
			if !ok {
				c = newACPConn(nil, "race-sid")
				m.conns["race-sid"] = c
			}
			m.mu.Unlock()
			results <- c
		}()
	}
	for i := 0; i < n; i++ {
		assert.Same(t, first, <-results, "every caller must see the one pool entry")
	}

	// Once dead (alive=false) GetConnByAgentID skips it without waiting.
	first.agent = &model.Agent{ID: "agent-race"}
	first.aliveNow.Store(false)
	busy := newACPConn(nil, "other-busy")
	m.SetConnForTest("other-busy", busy)
	busy.mu.Lock()
	defer busy.mu.Unlock()
	if got := m.GetConnByAgentID("agent-race"); got != nil {
		t.Fatalf("expected nil for dead conn, got %v", got)
	}
}

// GetConnByAgentID must not wait for a connection whose conn.mu is held by a
// long establish: when the atomic alive flag says alive it returns the conn
// without taking conn.mu.
func TestACPConnManager_GetConnByAgentID_ReturnsAliveBusyConnWithoutLock(t *testing.T) {
	m := &ACPConnManager{conns: map[string]*ACPConn{}}
	busy := newACPConn(&model.Agent{ID: "agent-busy"}, "busy-alive")
	busy.aliveNow.Store(true)
	m.SetConnForTest("busy-alive", busy)
	busy.mu.Lock()
	defer busy.mu.Unlock()

	done := make(chan *ACPConn, 1)
	go func() { done <- m.GetConnByAgentID("agent-busy") }()
	select {
	case got := <-done:
		assert.Same(t, busy, got)
	case <-time.After(2 * time.Second):
		t.Fatal("GetConnByAgentID blocked on a busy alive connection")
	}
}

// Answering a permission request must clear the lock-free pending counter as
// well: otherwise the overview keeps showing "approval pending" on a busy
// connection after the user already replied.
func TestACPClient_RespondPermissionClearsPendingCounter(t *testing.T) {
	busy := newACPConn(nil, "busy-approval-answered")
	client := NewClawBenchACPClient()
	client.connRef = busy
	busy.client = client
	busy.acpSID = "acp-1"
	client.RegisterPendingPermissionForTest("k1", &PendingPermissionForTest{SessionID: "acp-1", ToolCallID: "t1"})

	require.Equal(t, int64(1), busy.pendingApproval.Load())
	require.True(t, client.RespondPermission("k1", "allow-once", false))
	require.Equal(t, int64(0), busy.pendingApproval.Load(),
		"responding to the permission must publish the new count for lock-free readers")
}
