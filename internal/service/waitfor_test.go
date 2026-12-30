package service

import (
	"testing"
	"time"
)

// waitFor polls cond until it returns true, failing the test when the timeout
// elapses. Replaces fixed sleeps that guessed how long an asynchronous helper
// would take.
func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("timed out after %s waiting for condition", timeout)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
