package ai

import (
	"io"
	"strings"
	"sync"
	"time"
)

// stderrTailBuffer captures the newest bytes a child writes to stderr while
// remaining safe to read from another goroutine at any time.
//
// A *strings.Builder (or any plain io.Writer) handed to cmd.Stderr is fed by
// os/exec's copy goroutine; reading it right after cmd.Process.Kill() races
// with that goroutine (go test -race reports it, and a production build can
// read a torn length/content). This writer keeps one mutex around its own
// bounded ring, so readers see a consistent snapshot whenever they ask.
type stderrTailBuffer struct {
	// pipeDone is closed after the pipe is closed so callers that need
	// everything the child wrote before exiting (failed Initialize) can wait
	// briefly for the drain goroutine to finish copying without blocking on a
	// descendant that still holds the write end.
	done chan struct{}

	mu   sync.Mutex
	buf  []byte // ring of the newest bytes, at most len(buf)
	pos  int    // index of the next write once the ring has wrapped
	size int    // bytes currently stored (<= len(buf))
	// pipe is the read end of the child's stderr pipe (set by spawnLocked).
	// Close unblocks the drain goroutine, which may otherwise stay parked
	// while a descendant holds the write end open.
	pipe io.Closer
}

// newStderrTailBuffer returns a buffer that keeps the newest keep bytes.
func newStderrTailBuffer(keep int) *stderrTailBuffer {
	if keep <= 0 {
		keep = stderrBufferLimit
	}
	return &stderrTailBuffer{buf: make([]byte, keep), done: make(chan struct{})}
}

// SetPipe attaches the stderr pipe read end so Close can unblock Drain.
func (b *stderrTailBuffer) SetPipe(c io.Closer) {
	b.mu.Lock()
	b.pipe = c
	b.mu.Unlock()
}

// Close closes the pipe read end attached by SetPipe, if any.
func (b *stderrTailBuffer) Close() error {
	b.mu.Lock()
	c := b.pipe
	b.pipe = nil
	b.mu.Unlock()
	if c != nil {
		return c.Close()
	}
	return nil
}

// WaitDrained waits up to timeout for the drain goroutine to reach EOF (after
// Close unblocked it) so bytes the child wrote just before exiting are in the
// ring. Returns whether the drain finished.
func (b *stderrTailBuffer) WaitDrained(timeout time.Duration) bool {
	if b == nil || b.done == nil {
		return false
	}
	select {
	case <-b.done:
		return true
	case <-time.After(timeout):
		return false
	}
}

// Write implements io.Writer, keeping only the newest len(b.buf) bytes.
func (b *stderrTailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	capN := len(b.buf)
	if capN == 0 {
		return n, nil
	}
	if n >= capN {
		copy(b.buf, p[n-capN:])
		b.pos = 0
		b.size = capN
		return n, nil
	}
	first := capN - b.pos
	if first > n {
		first = n
	}
	copy(b.buf[b.pos:], p[:first])
	if n > first {
		copy(b.buf, p[first:])
	}
	b.pos = (b.pos + n) % capN
	if b.size+n > capN {
		b.size = capN
	} else {
		b.size += n
	}
	return n, nil
}

// Drain reads r into b until EOF or error. Started by spawnLocked in a
// background goroutine on the read end of the child's stderr pipe, so stderr
// is consumed continuously (a chatty child cannot block on a full pipe) and the
// newest bytes can be read at any time without waiting for the child.
func (b *stderrTailBuffer) Drain(r io.Reader) {
	buf := make([]byte, 4096)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			_, _ = b.Write(buf[:n])
		}
		if err != nil {
			close(b.done)
			return
		}
	}
}

// tailLimitBytes is one more than stderrTailLimit: a ring that stopped at
// exactly the quote limit cannot tell whether it dropped older bytes, while one
// byte more makes that distinction exact.
const stderrBufferLimit = stderrTailLimit + 1

// How long a failed spawn waits for the stderr drain to reach EOF before it
// gives up and closes the read end.
//
// The wait has to come first: the child's last line is still in the pipe right
// after Process.Kill, and closing the read end throws those bytes away (the
// drain then sees EOF with an empty ring and the quoted tail is empty).
//
// The budget is generous on purpose. This runs only on the initialize-failure
// path, and the wait ends as soon as the child's write end closes — so the
// deadline is not a cost, it is the worst case for a machine so loaded that the
// drain goroutine has not been scheduled yet (measured: 200ms was not enough on
// a loaded macOS runner, and the test that pins the quoted stderr failed there
// while passing locally).
const (
	stderrDrainGrace      = 2 * time.Second
	stderrDrainAfterClose = 500 * time.Millisecond
)

// tail returns the trimmed newest stderrTailLimit bytes, prefixed with "..."
// when content older than that was dropped.
func (b *stderrTailBuffer) tail() string {
	if b == nil {
		return ""
	}
	b.mu.Lock()
	if b.size == 0 {
		b.mu.Unlock()
		return ""
	}
	start := (b.pos - b.size + len(b.buf)) % len(b.buf)
	raw := make([]byte, b.size)
	if start+b.size <= len(b.buf) {
		copy(raw, b.buf[start:start+b.size])
	} else {
		first := copy(raw, b.buf[start:])
		copy(raw[first:], b.buf[:b.size-first])
	}
	dropped := b.size == len(b.buf)
	b.mu.Unlock()

	stderr := strings.TrimSpace(string(raw))
	if len(stderr) > stderrTailLimit {
		dropped = true
		stderr = stderr[len(stderr)-stderrTailLimit:]
	} else if len(raw) > stderrTailLimit {
		dropped = true
	}
	if dropped {
		stderr = "..." + stderr
	}
	return stderr
}
