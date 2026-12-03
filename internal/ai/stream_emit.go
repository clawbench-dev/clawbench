package ai

import (
	"log/slog"
	"time"
)

// criticalStreamEvents are the event types whose loss is user-visible.
//
// Losing `done` leaves the UI streaming forever (the stop button spins and the
// input stays disabled until a `session_update` fallback or a manual refresh).
// Losing `stream_start` leaves content with no bubble to render into. Losing an
// error hides a failure. These must not be dropped just because the consumer is
// momentarily behind.
//
// High-frequency deltas (content/thinking/tool_use) are deliberately NOT here:
// dropping one delta is imperceptible, and blocking on them would let a slow
// consumer stall the agent's output entirely — trading a cosmetic loss for a
// real one.
//
// `compact_detected` is deliberately NOT here either, even though it is a
// one-shot signal whose loss matters. It is produced on the ACP notification
// goroutine, where blocking is forbidden (the shared SDK queue kills the
// connection on overflow — see criticalEventBlockingSafe), so it cannot use the
// blocking path anyway. The producers instead retry: they latch only after
// tryForwardACPEvent confirms delivery.
//
// `thinking` and `thinking_done` ARE here, added after a production report of
// reasoning blocks arriving blank or half-empty. They are not high-frequency
// per-se: a thinking delta is batched by the executor every 50ms before it
// reaches the channel, and thinking_done is one event per block. Losing the
// batch lost 50ms of reasoning with nothing to recover it; losing
// thinking_done left the client holding a mid-stream prefix forever (the client
// fetches the full text on that event). Content deltas stay non-critical on
// purpose — they are per-token, and the executor's DB copy is the complete
// text.
var criticalStreamEvents = map[string]struct{}{
	"stream_start":  {},
	"done":          {},
	"cancelled":     {},
	"error":         {},
	"content_reset": {},
	"user_message":  {},
	"queue_drain":   {},
	"queue_cancel":  {},
	"stream_split":  {},
	// final_blocks is the server's authoritative copy of a finished turn. Losing
	// it does not hang the UI, but it drops the client back onto the string
	// reconciliation this event exists to replace — the path that rendered a
	// reply twice. One frame per turn, so making it undroppable is cheap.
	"final_blocks": {},
	// Reasoning arrives in two shapes and both losses are visible: a batched
	// "thinking" delta is 50ms of reasoning with nothing to recover it, and
	// "thinking_done" is the client's only cue to fetch the finished text.
	"thinking":      {},
	"thinking_done": {},
	// content deltas are per-token and deliberately stay droppable: the
	// executor's DB copy holds the complete text, and blocking per token on the
	// SDK's shared notification goroutine is what the blocking ban exists for.
}

// IsCriticalStreamEvent reports whether losing this event type is user-visible.
func IsCriticalStreamEvent(eventType string) bool {
	_, ok := criticalStreamEvents[eventType]
	return ok
}

// CriticalStreamEventTypes returns the set of event types whose loss is
// user-visible. Exposed so the wire layer can assert that every one of them has
// a payload builder — a critical event with no payload is silently dropped by
// StreamHub.Emit, which defeats the whole point of marking it critical.
//
// Returns a copy: callers must not be able to mutate the registry.
func CriticalStreamEventTypes() []string {
	out := make([]string, 0, len(criticalStreamEvents))
	for t := range criticalStreamEvents {
		out = append(out, t)
	}
	return out
}

// criticalSendTimeout bounds how long a critical event waits for room in a full
// channel before giving up. It is a backstop, not a pacing mechanism: the normal
// case is that the consumer drains within microseconds.
//
// The bound is small on purpose. A blocking send on the WRONG goroutine is far
// worse than a lost event:
//
//   - ACP notifications are processed by a SINGLE goroutine shared by every
//     session on the connection (SDK processNotifications). Blocking it stalls
//     all of them.
//   - That goroutine's queue is bounded (1024) and its enqueue path is
//     non-blocking: overflow calls shutdownReceive and KILLS the connection.
//     At the ~450 events/s seen in the 09-11 incident, a 5s stall would enqueue
//     ~2250 events and take the agent down.
//
// So the wait must stay short enough that even a pathological stall cannot fill
// the SDK queue. notificationQueueSafetyBudget documents that constraint, and
// TestCriticalSendTimeout_FitsNotificationQueueBudget enforces it: at 10x the
// observed burst rate a 200ms wait queues 900 events, still under the 1024 cap.
var criticalSendTimeout = 200 * time.Millisecond

// notificationQueueSafetyBudget is the SDK's defaultMaxQueuedNotifications.
// criticalSendTimeout must be small enough that events produced during one wait
// cannot exceed it; see the comment above.
const notificationQueueSafetyBudget = 1024

// criticalEventBlockingSafe reports whether emitStreamEvent may block while
// delivering this event.
//
// Events that travel through the ACP notification path must NEVER block: that
// goroutine is shared across sessions and its queue kills the connection on
// overflow. The ACP notification path only ever emits deltas
// (content/thinking/thinking_done and session-state updates), so in practice no
// critical event is affected — but this guard keeps that true if someone later
// adds a critical emit there, rather than relying on it staying that way.
//
// Producers on a dedicated per-run goroutine (CLI parsers, the ACP prompt
// goroutine) may block: nothing else shares their queue.
func criticalEventBlockingSafe(source string) bool {
	return source != acpNotificationSource
}

// acpNotificationSource is the source token used by forwardACPEvent, which runs
// on the SDK's shared notification-processing goroutine.
const acpNotificationSource = "acp"

// emitStreamEvent sends a StreamEvent to the stream channel.
//
// Critical events (see criticalStreamEvents) wait for room when the channel is
// full, up to criticalSendTimeout. Everything else keeps the original
// non-blocking behavior and is dropped on a full channel.
//
// The split matters because the two losses are not equivalent. Before it, a
// burst of thinking deltas could fill the 512-slot channel and cause the
// terminal `done` — the single event the UI needs to stop loading — to be
// dropped alongside them.
//
// source identifies the producer for log correlation (e.g. "claude", "codex").
// It must be a short, stable lowercase token.
//
// A send to a closed channel panics; the recover makes it safe for producer
// goroutines that may outlive the channel close on cancellation (mirrors
// forwardACPEvent).
func emitStreamEvent(ch chan<- StreamEvent, source string, event StreamEvent) {
	defer func() {
		if r := recover(); r != nil {
			slog.Debug(source+": send on closed stream channel, ignoring", "type", event.Type)
		}
	}()

	if IsCriticalStreamEvent(event.Type) && criticalEventBlockingSafe(source) {
		emitCriticalStreamEvent(ch, source, event)
		return
	}

	select {
	case ch <- event:
	default:
		slog.Warn(source+": stream channel full, dropping event",
			"type", event.Type,
			"source", source)
	}
}

// tryEmitStreamEvent is emitStreamEvent with a delivery report. Callers that
// latch a one-shot signal use this so a drop on a full channel can be retried by
// a later event instead of losing the signal permanently.
//
// Unlike forwardACPEvent, the CLI parsers run on a dedicated per-run goroutine,
// so a full channel here means the consumer is momentarily behind rather than
// the agent being at risk — the event is still dropped (never blocked on) and
// the caller simply leaves its latch open.
func tryEmitStreamEvent(ch chan<- StreamEvent, source string, event StreamEvent) (delivered bool) {
	defer func() {
		if r := recover(); r != nil {
			delivered = false
		}
	}()
	select {
	case ch <- event:
		return true
	default:
		slog.Warn(source+": stream channel full, dropping event (will retry)",
			"type", event.Type, "source", source)
		return false
	}
}

// emitCriticalStreamEvent delivers an event that must not be silently lost.
// It tries a non-blocking send first (the overwhelmingly common case, no
// latency added), then waits for room up to criticalSendTimeout.
func emitCriticalStreamEvent(ch chan<- StreamEvent, source string, event StreamEvent) {
	emitCriticalStreamEventReport(ch, source, event)
}

// emitCriticalStreamEventReport is emitCriticalStreamEvent with a delivery
// report.
//
// Callers that latch a one-shot signal need the report, and they cannot get it
// from a non-blocking tryEmitStreamEvent: that variant skips the critical
// send's grace period, DOWNGRADING an event whose whole purpose is not to be
// dropped. So the grace period stays and the outcome is returned instead.
//
// A false result means the consumer was stuck for the full criticalSendTimeout
// and the event was dropped. Callers must treat that as "not reported": their
// latch would otherwise suppress the fallback message and leave the user with
// nothing at all.
func emitCriticalStreamEventReport(ch chan<- StreamEvent, source string, event StreamEvent) (delivered bool) {
	select {
	case ch <- event:
		return true
	default:
	}

	timer := time.NewTimer(criticalSendTimeout)
	defer timer.Stop()

	select {
	case ch <- event:
		slog.Warn(source+": stream channel full, critical event delivered after waiting",
			"type", event.Type, "source", source)
		return true
	case <-timer.C:
		// The consumer is not just behind, it is stuck. Dropping is still a
		// failure, but blocking here would hang the agent's output goroutine, so
		// surface it loudly and move on.
		slog.Error(source+": stream channel full, DROPPED critical event after timeout",
			"type", event.Type, "source", source, "timeout", criticalSendTimeout.String())
		return false
	}
}
