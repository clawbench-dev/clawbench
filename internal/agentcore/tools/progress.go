package tools

import (
	"sync"
	"time"
)

// progressThrottle is the minimum gap between two OnUpdate deliveries.
//
// It is a display concern, not a correctness one: every chunk of output would
// mean a message per write (a build prints thousands), so we send at most a
// few per second and always the final state.
const progressThrottle = 250 * time.Millisecond

// progressReporter throttles Env.OnUpdate calls and stops them once the tool
// has returned.
//
// stdout and stderr are copied by separate exec goroutines, so writes arrive
// concurrently by design: one mutex guards the throttle state. The same mutex
// makes "nothing is delivered after Run returns" true — close() sets the flag
// under it, so a late writer either gets through before the final delivery or
// is dropped, never after.
type progressReporter struct {
	mu      sync.Mutex
	fn      func(string)
	last    time.Time // zero means "no delivery yet"
	lastLen int
	closed  bool
}

// newProgressReporter returns nil when fn is nil, so the hot path stays a
// single nil check instead of an object per command.
func newProgressReporter(fn func(string)) *progressReporter {
	if fn == nil {
		return nil
	}
	return &progressReporter{fn: fn}
}

// update is called with the complete output so far after every write.
func (r *progressReporter) update(cur string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || len(cur) <= r.lastLen {
		return
	}
	now := time.Now()
	if !r.last.IsZero() && now.Sub(r.last) < progressThrottle {
		return
	}
	r.last = now
	r.lastLen = len(cur)
	r.fn(cur)
}

// final delivers the output once and refuses every later update. It is called
// before the tool returns on every path.
func (r *progressReporter) final(cur string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.closed = true
	// Sent even if the throttle just fired: what the user last sees must be
	// what the model gets, or a command failing at the end shows a stale prefix.
	r.fn(cur)
}
