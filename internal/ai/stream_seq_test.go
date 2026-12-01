package ai

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The stream sequence is what lets the delivery layer (and the client) tell that
// a stretch of a reply never arrived. These tests pin the two properties the
// rest of the system relies on: same session → strictly increasing by one, and
// different sessions → clearly separated lanes.

func TestNumberStreamEventForSession_SameSessionIsContiguous(t *testing.T) {
	sid := "sess-contiguous"
	prev := int64(0)
	for i := 0; i < 5; i++ {
		ev := StreamEvent{Type: "content"}
		NumberStreamEventForSession(&ev, sid)
		if prev != 0 {
			assert.Equal(t, prev+1, ev.StreamSeq, "same-session events must number consecutively")
		}
		assert.True(t, ev.StreamSeq > StreamSessionBase(sid), "numbers live above the session base")
		assert.True(t, ev.StreamSeq < StreamSessionBase(sid)+StreamSeqLaneSpan(), "numbers stay inside the lane")
		prev = ev.StreamSeq
	}
}

func TestNumberStreamEventForSession_DifferentSessionsAreSeparateLanes(t *testing.T) {
	a := StreamEvent{} // value copy: NumberStreamEventForSession takes a pointer
	b := StreamEvent{}
	NumberStreamEventForSession(&a, "session-a")
	NumberStreamEventForSession(&b, "session-b")
	require.NotEqual(t, StreamSessionBase("session-a"), StreamSessionBase("session-b"),
		"two different session ids must not share a lane")
	// The client decides "same lane" by distance; a foreign session's number must
	// never look like a small step from ours.
	dist := a.StreamSeq - b.StreamSeq
	if dist < 0 {
		dist = -dist
	}
	assert.Greater(t, dist, StreamSeqLaneSpan(), "different lanes are further apart than a whole lane")
}

func TestStreamSeqSessionLast_CoversAdoptedAndInternalEvents(t *testing.T) {
	sid := "sess-last"
	ev := StreamEvent{Type: "content"}
	NumberStreamEventForSession(&ev, sid)
	assert.Less(t, ev.StreamSeq, StreamSeqSessionLast(sid), "a turn event is inside the session's range")

	adopted := StreamEvent{Type: "content"}
	NumberAdoptedStreamEvent(&adopted)
	assert.Less(t, adopted.StreamSeq, StreamSeqSessionLast(sid), "agent-initiated turns are still inside it")
}

// completeThinking: one announcement per reasoning block, and none when the
// connection never saw reasoning open (the prose-only turn).
func TestCompleteThinking_AnnouncesOncePerReasoningBlock(t *testing.T) {
	conn := &ACPConn{}

	// No reasoning seen this turn: the historical one-per-turn announcement.
	assert.True(t, conn.completeThinking("top"), "a turn that never reasoned still announces once")
	assert.False(t, conn.completeThinking("top"), "but only once")

	// Reasoning opened: its completion is announced with the next prose.
	conn.noteReasoningOpened("top")
	assert.True(t, conn.completeThinking("top"))
	assert.False(t, conn.completeThinking("top"))

	// A tool call closed reasoning: the next prose announces again.
	conn.noteReasoningClosed("top")
	assert.False(t, conn.completeThinking("top"), "closed without a new block opened: nothing to announce")
	conn.noteReasoningOpened("top")
	assert.True(t, conn.completeThinking("top"))

	// A new turn forgets everything.
	conn.resetThinkingCloseState()
	assert.True(t, conn.completeThinking("top"), "each turn starts over")
}

func TestCompleteThinking_ParentsAreIndependent(t *testing.T) {
	conn := &ACPConn{}
	conn.noteReasoningOpened("agent-1")
	conn.noteReasoningOpened("agent-2")
	assert.True(t, conn.completeThinking("agent-1"))
	assert.True(t, conn.completeThinking("agent-2"), "a sub-agent's completion must not close another's")
}
