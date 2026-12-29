package terminal

import (
	"testing"
	"time"
)

// waitFor polls cond until it returns true or the timeout elapses. Lives in its
// own untagged file so every test file in the package can use it (foreground_test.go
// is linux/android-only).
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

// waitNoClient waits until no tracked session has a client attached, i.e. the
// server's read loop has processed the disconnect.
func waitNoClient(t *testing.T, mgr *Manager) {
	t.Helper()
	if !waitFor(t, 5*time.Second, func() bool {
		mgr.mu.Lock()
		sessions := make([]*Session, 0, len(mgr.sessions))
		for _, s := range mgr.sessions {
			sessions = append(sessions, s)
		}
		mgr.mu.Unlock()
		for _, s := range sessions {
			if s.HasClient() {
				return false
			}
		}
		return true
	}) {
		t.Fatal("client never detached from its session")
	}
}
