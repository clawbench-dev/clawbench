package ws

import (
	"testing"
	"time"
)

// waitFor polls cond until it returns true or the timeout elapses. It replaces
// fixed sleeps that guessed how long an asynchronous handler would take.
func waitFor(t *testing.T, timeout time.Duration, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitClientConnected waits until clientID has a live subscription.
func waitClientConnected(t *testing.T, m *Manager, clientID string) {
	t.Helper()
	if !waitFor(t, 3*time.Second, func() bool { return m.IsClientConnected(clientID) }) {
		t.Fatalf("client %q never became connected", clientID)
	}
}

// waitWriterStarted waits until the async writer for clientID is running. Tests
// that broadcast over the wire need the writer, not just the subscription.
func waitWriterStarted(t *testing.T, m *Manager, clientID string) {
	t.Helper()
	if !waitFor(t, 3*time.Second, func() bool { return writerStarted(m, clientID) }) {
		t.Fatalf("writer for %q never started", clientID)
	}
}

func writerStarted(m *Manager, clientID string) bool {
	m.mu.Lock()
	sub := m.subscriptions[clientID]
	m.mu.Unlock()
	if sub == nil {
		return false
	}
	sub.mu.Lock()
	defer sub.mu.Unlock()
	return sub.conn != nil && sub.writerStarted
}
