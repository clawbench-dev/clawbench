package service

import (
	"testing"
	"time"
)

// waitFor polls cond until it returns true or the timeout elapses. Replaces
// fixed sleeps that guessed how long an asynchronous helper would take.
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
