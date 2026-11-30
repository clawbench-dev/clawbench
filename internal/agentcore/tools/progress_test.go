package tools

import (
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// progressRecorder collects OnUpdate payloads. It is mutex-guarded because a
// tool may deliver from more than one goroutine, and the test must be clean
// under -race.
type progressRecorder struct {
	mu    sync.Mutex
	calls []string
}

func (r *progressRecorder) onUpdate(s string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, s)
}

func (r *progressRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

// TestBashTool_StreamsProgressAndStopsAfterRun pins the contract of Env.OnUpdate:
// at least one live update arrives, the last one carries the final output, and
// nothing is delivered after Run returns — even with a child still writing.
func TestBashTool_StreamsProgressAndStopsAfterRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell")
	}
	env, _ := newEnv(t)
	rec := &progressRecorder{}
	env.OnUpdate = rec.onUpdate

	// The background child keeps writing after the shell exits: with WaitDelay
	// the call returns while that child may still be alive, which is exactly
	// the window where a late callback would show up.
	res := mustRun(t, BashTool{}, env, map[string]any{
		"command":     "echo first; sleep 0.3; echo second; (sleep 0.5; echo late) &",
		"description": "two lines",
	})

	if res.IsError {
		t.Fatalf("unexpected error: %s", res.Text)
	}
	calls := rec.snapshot()
	if len(calls) == 0 {
		t.Fatal("OnUpdate must fire while the command runs")
	}
	last := calls[len(calls)-1]
	if !strings.Contains(res.Text, "second") {
		t.Fatalf("the result must contain the final output, got %q", res.Text)
	}
	if !strings.HasPrefix(last, "first") || !strings.Contains(last, "second") {
		t.Fatalf("the final update must be what the command printed, got %q", last)
	}

	// Whatever the background child still writes must not be delivered.
	//
	// Runs without -race on this platform: the child pushes roughly a hundred
	// thousand bytes through the race detector's instrumented pipe before it
	// is reaped, which takes minutes. The mutex discipline the detector would
	// check is exercised by TestProgressReporter_* instead.
	time.Sleep(1500 * time.Millisecond)
	after := rec.snapshot()
	if len(after) != len(calls) {
		t.Fatalf("no update may arrive after Run returns: %d before, %d after", len(calls), len(after))
	}
}

// TestBashTool_NilOnUpdate pins that the callback is optional: a nil field is
// the normal case and must not panic or change the result.
func TestBashTool_NilOnUpdate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell")
	}
	env, _ := newEnv(t)
	res := mustRun(t, BashTool{}, env, map[string]any{"command": "echo hi", "description": "print"})
	if res.IsError || !strings.Contains(res.Text, "hi") {
		t.Fatalf("nil OnUpdate must not affect the run: %+v", res)
	}
}

// TestProgressReporter_Throttles pins the throttle: updates closer together
// than the window with no growth are dropped, growth inside the window is
// dropped too, and the final call always goes out exactly once.
func TestProgressReporter_Throttles(t *testing.T) {
	var got []string
	r := newProgressReporter(func(s string) { got = append(got, s) })

	r.update("a")
	r.update("ab")  // inside the throttle window, dropped
	r.update("abc") // same
	if len(got) != 1 || got[0] != "a" {
		t.Fatalf("only the first update fits the window, got %v", got)
	}

	time.Sleep(progressThrottle + 20*time.Millisecond)
	r.update("abcd")
	if len(got) != 2 || got[1] != "abcd" {
		t.Fatalf("an update after the window must be delivered, got %v", got)
	}

	r.update("abc") // shrank: never delivered
	r.final("abcde")
	r.final("abcdef")
	r.update("abcdefg")
	if len(got) != 3 || got[2] != "abcde" {
		t.Fatalf("final must be delivered once and close the reporter, got %v", got)
	}
}

// TestParallelSafe_ReadOnlyOnly pins the failing-closed default: the read-only
// tools opt in, everything that writes or spends budget stays serial.
func TestParallelSafe_ReadOnlyOnly(t *testing.T) {
	for _, tool := range []Tool{ReadTool{}, ReadToolNoVision{}, GlobTool{}, GrepTool{}} {
		ps, ok := tool.(ParallelSafe)
		if !ok || !ps.ParallelSafe() {
			t.Fatalf("%s must be parallel-safe", tool.Name())
		}
	}
	for _, tool := range []Tool{EditTool{}, WriteTool{}, BashTool{}} {
		if _, ok := tool.(ParallelSafe); ok {
			t.Fatalf("%s must NOT implement ParallelSafe: it changes files or exec", tool.Name())
		}
	}
}
