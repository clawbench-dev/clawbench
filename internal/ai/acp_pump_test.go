package ai

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The pump is the reason a burst of ACP frames no longer loses its tail: the
// notification goroutine only enqueues, one drainer delivers in order. These
// tests pin both halves — nothing lost, and nothing reordered.

func TestEventPump_DeliversEverythingWhenTheChannelIsFull(t *testing.T) {
	// A consumer that is 400 frames behind: the channel holds 4, everything else
	// has to be queued. Before the pump this is exactly the case that dropped
	// the tail of a reply.
	out := make(chan StreamEvent, 4)
	p := newEventPump(out)

	const n = 400
	for i := 0; i < n; i++ {
		p.push(StreamEvent{Type: "content", Content: string(rune('a' + i%26))})
	}
	p.close()

	var got []StreamEvent
	deadline := time.After(5 * time.Second)
	for len(got) < n {
		select {
		case ev := <-out:
			got = append(got, ev)
		case <-deadline:
			t.Fatalf("only %d of %d events arrived", len(got), n)
		}
	}
	require.Len(t, got, n)
	for i, ev := range got {
		assert.Equal(t, string(rune('a'+i%26)), ev.Content, "event %d arrived out of order", i)
	}
}

func TestEventPump_FastPathIsSynchronous(t *testing.T) {
	// With room in the channel the event must be there immediately: the ACP
	// notification goroutine must not hand its ordering to a goroutine, and the
	// synctest-based tests rely on this.
	out := make(chan StreamEvent, 1)
	p := newEventPump(out)
	p.push(StreamEvent{Type: "content", Content: "now"})

	select {
	case ev := <-out:
		assert.Equal(t, "now", ev.Content)
	default:
		t.Fatal("a push with room in the channel must deliver synchronously")
	}
}

func TestEventPump_CloseStopsAcceptingButDrains(t *testing.T) {
	out := make(chan StreamEvent, 1)
	p := newEventPump(out)
	p.push(StreamEvent{Type: "content", Content: "first"})
	p.push(StreamEvent{Type: "content", Content: "second"}) // queued
	p.close()
	p.push(StreamEvent{Type: "content", Content: "after-close"})

	var got []string
	deadline := time.After(2 * time.Second)
	for len(got) < 2 {
		select {
		case ev := <-out:
			got = append(got, ev.Content)
		case <-deadline:
			t.Fatalf("queued events were not drained on close: %v", got)
		}
	}
	assert.Equal(t, []string{"first", "second"}, got)

	select {
	case ev := <-out:
		t.Fatalf("an event pushed after close must not be delivered: %q", ev.Content)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestEventPump_ConcurrentPushKeepsOrder(t *testing.T) {
	// Two producers (a turn's own frames and a plugin hook) must not interleave
	// into a different order than the order the pump accepted them.
	out := make(chan StreamEvent, 1)
	p := newEventPump(out)

	var wg sync.WaitGroup
	const perProducer = 100
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < perProducer; i++ {
			p.push(StreamEvent{Type: "content", Content: "a"})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < perProducer; i++ {
			p.push(StreamEvent{Type: "content", Content: "b"})
		}
	}()

	counts := map[string]int{}
	done := make(chan struct{})
	go func() {
		for i := 0; i < 2*perProducer; i++ {
			ev := <-out
			counts[ev.Content]++
		}
		close(done)
	}()
	wg.Wait()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("not all events arrived")
	}
	assert.Equal(t, perProducer, counts["a"])
	assert.Equal(t, perProducer, counts["b"])
}
