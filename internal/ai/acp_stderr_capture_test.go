package ai

import (
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stderrTailBuffer is what keeps a chatty child from blocking on a full stderr
// pipe AND makes the newest bytes readable from another goroutine at any time.
// The ring arithmetic and the drain handshake are the parts a refactor can
// silently break, so they are pinned directly.

// A non-positive keep falls back to the default size: a caller that passes 0
// must still get a usable ring rather than one that drops everything.
func TestNewStderrTailBuffer_NonPositiveKeepUsesTheDefault(t *testing.T) {
	for _, keep := range []int{0, -1, -100} {
		b := newStderrTailBuffer(keep)
		require.NotNil(t, b)
		assert.Len(t, b.buf, stderrBufferLimit, "keep=%d must fall back to the default ring", keep)
	}
	b := newStderrTailBuffer(16)
	assert.Len(t, b.buf, 16)
}

// The ring keeps the NEWEST bytes: once more than capacity arrives, the oldest
// are dropped and tail() says so with a leading "...".
func TestStderrTailBuffer_KeepsTheNewestBytes(t *testing.T) {
	b := newStderrTailBuffer(8)
	_, err := b.Write([]byte("abcdef"))
	require.NoError(t, err)
	assert.Equal(t, "abcdef", b.tail())

	_, err = b.Write([]byte("ghij"))
	require.NoError(t, err)
	// The ring now holds "cdefghij" — the oldest two bytes are gone, and since
	// the buffer is full the tail says content was dropped.
	assert.Contains(t, b.tail(), "cdefghij")
	assert.True(t, strings.HasPrefix(b.tail(), "..."), "a full ring must announce the drop, got %q", b.tail())
}

// A single write larger than the whole ring is truncated to its newest bytes
// without corrupting the bookkeeping.
func TestStderrTailBuffer_OversizedWriteKeepsTheTail(t *testing.T) {
	b := newStderrTailBuffer(5)
	n, err := b.Write([]byte("0123456789"))
	require.NoError(t, err)
	assert.Equal(t, 10, n, "Write must report the full length it was given")
	assert.Contains(t, b.tail(), "56789")
	assert.Equal(t, 5, b.size)
}

// Write after the ring has wrapped must keep the ring order: the newest bytes
// follow the oldest-in-ring, not the other way around.
func TestStderrTailBuffer_WrapsWithoutReordering(t *testing.T) {
	b := newStderrTailBuffer(4)
	_, _ = b.Write([]byte("ab"))
	_, _ = b.Write([]byte("cd"))
	_, _ = b.Write([]byte("ef"))
	got := b.tail()
	assert.Contains(t, got, "cdef", "the ring must read oldest-in-ring first, got %q", got)
}

// A zero-capacity ring accepts writes and reports success, but keeps nothing:
// it is the "no capture" configuration.
func TestStderrTailBuffer_ZeroCapacityDropsEverything(t *testing.T) {
	b := &stderrTailBuffer{done: make(chan struct{})}
	n, err := b.Write([]byte("data"))
	require.NoError(t, err)
	assert.Equal(t, 4, n)
	assert.Equal(t, "", b.tail())
}

// tail() on a nil buffer and on an empty one both answer "" rather than panic:
// the reader runs on an error path that may not have a buffer yet.
func TestStderrTailBuffer_TailOnNilAndEmpty(t *testing.T) {
	var nilBuf *stderrTailBuffer
	assert.Equal(t, "", nilBuf.tail())
	assert.Equal(t, "", newStderrTailBuffer(8).tail())
}

// Drain copies everything the reader produces into the ring and closes done at
// EOF, which is what WaitDrained waits on.
func TestStderrTailBuffer_DrainCopiesAndCloses(t *testing.T) {
	b := newStderrTailBuffer(64)
	pr, pw := io.Pipe()

	finished := make(chan struct{})
	go func() {
		b.Drain(pr)
		close(finished)
	}()

	_, err := pw.Write([]byte("first line\nsecond line\n"))
	require.NoError(t, err)
	require.NoError(t, pw.Close())

	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("Drain did not finish after the writer closed")
	}
	assert.True(t, b.WaitDrained(time.Second), "done must be closed once Drain reached EOF")
	assert.Contains(t, b.tail(), "second line")
}

// WaitDrained answers false when the drain goroutine has not finished: the
// caller uses that to decide whether the tail it just read is complete.
func TestStderrTailBuffer_WaitDrainedTimesOut(t *testing.T) {
	b := newStderrTailBuffer(8)
	assert.False(t, b.WaitDrained(10*time.Millisecond), "an unfinished drain must answer false")

	// A nil buffer (or one with no done channel) also answers false rather than
	// blocking forever.
	var nilBuf *stderrTailBuffer
	assert.False(t, nilBuf.WaitDrained(time.Second))
	assert.False(t, (&stderrTailBuffer{}).WaitDrained(time.Second))
}

// Close closes the attached pipe so the drain goroutine is unblocked, and is
// safe to call when no pipe was attached.
func TestStderrTailBuffer_CloseClosesThePipe(t *testing.T) {
	b := newStderrTailBuffer(8)
	require.NoError(t, b.Close(), "closing with no pipe must be a no-op")

	pr, pw := io.Pipe()
	b.SetPipe(pr)
	// Closing the pipe read end makes the next Read on it fail, which is what
	// unblocks Drain.
	require.NoError(t, b.Close())
	_, err := pr.Read(make([]byte, 4))
	require.Error(t, err, "the attached pipe must be closed")

	// A second Close is a no-op (the pipe was cleared).
	require.NoError(t, b.Close())
	_ = pw.Close()
}

// The buffer is safe to write from one goroutine while another reads: this is
// the whole reason it exists instead of a strings.Builder. Run with -race to
// make it meaningful.
func TestStderrTailBuffer_ConcurrentWriteAndRead(t *testing.T) {
	b := newStderrTailBuffer(32)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 200 {
			_, _ = b.Write([]byte("line-"))
			_, _ = b.Write([]byte(strings.Repeat("x", 200)))
			_, _ = b.Write([]byte("\n"))
		}
	}()
	for range 200 {
		_ = b.tail()
	}
	<-done
	assert.NotEmpty(t, b.tail(), "the newest bytes must be readable after the writes")
}

// A ring that is exactly full is indistinguishable from one that dropped
// content, which is why the ring is one byte larger than the quote limit. This
// pins the boundary: exactly stderrTailLimit bytes must NOT be prefixed.
func TestStderrTailBuffer_ExactlyTheLimitIsNotMarkedDropped(t *testing.T) {
	b := newStderrTailBuffer(stderrTailLimit + 1)
	_, _ = b.Write([]byte(strings.Repeat("a", stderrTailLimit)))
	got := b.tail()
	assert.False(t, strings.HasPrefix(got, "..."), "exactly the limit was not dropped, got %q", got[:min(10, len(got))])
	assert.Len(t, got, stderrTailLimit)

	// One more byte means content was dropped, and the marker appears.
	_, _ = b.Write([]byte("b"))
	got = b.tail()
	assert.True(t, strings.HasPrefix(got, "..."), "content past the limit must be announced, got %q", got[:min(10, len(got))])
}
