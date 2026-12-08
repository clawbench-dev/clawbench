package dingtalk

import "sync"

// inboundSeenCap is how many msgIds are remembered: wide enough to cover a
// redelivery burst, small enough to stay a rounding error in memory.
const inboundSeenCap = 2000

// inboundSeen remembers the msgIds already accepted, so a redelivered frame is
// a no-op instead of a second turn.
//
// It is process-local on purpose: DingTalk redelivers within seconds of a slow
// ack, far inside one run of the server, and a restart losing the window costs
// nothing that a shared store would buy.
var inboundSeen = struct {
	mu    sync.Mutex
	ids   map[string]struct{}
	order []string
}{ids: map[string]struct{}{}}

// markInboundSeen reports whether this msgId is new.
//
// An unnamed frame has no identity to dedupe on, so it is always accepted:
// dropping frames we cannot identify would lose real messages to solve a
// problem that only identified ones can cause.
func markInboundSeen(msgID string) bool {
	if msgID == "" {
		return true
	}
	inboundSeen.mu.Lock()
	defer inboundSeen.mu.Unlock()
	if _, dup := inboundSeen.ids[msgID]; dup {
		return false
	}
	inboundSeen.ids[msgID] = struct{}{}
	inboundSeen.order = append(inboundSeen.order, msgID)
	if len(inboundSeen.order) > inboundSeenCap {
		oldest := inboundSeen.order[0]
		inboundSeen.order = inboundSeen.order[1:]
		delete(inboundSeen.ids, oldest)
	}
	return true
}

// unmarkInboundSeen releases an id whose handling failed.
//
// The frame was already acked, so this does not ask for a redelivery; it only
// lets a duplicate that is already in flight be processed instead of being
// deduped away, so one failed attempt cannot swallow the message.
func unmarkInboundSeen(msgID string) {
	if msgID == "" {
		return
	}
	inboundSeen.mu.Lock()
	defer inboundSeen.mu.Unlock()
	if _, ok := inboundSeen.ids[msgID]; !ok {
		return
	}
	delete(inboundSeen.ids, msgID)
	for i, id := range inboundSeen.order {
		if id == msgID {
			inboundSeen.order = append(inboundSeen.order[:i], inboundSeen.order[i+1:]...)
			break
		}
	}
}

// resetInboundSeenForTest clears the window so cases start from a clean slate.
func resetInboundSeenForTest() {
	inboundSeen.mu.Lock()
	defer inboundSeen.mu.Unlock()
	inboundSeen.ids = map[string]struct{}{}
	inboundSeen.order = nil
}
