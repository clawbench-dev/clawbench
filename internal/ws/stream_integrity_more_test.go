package ws

import (
	"testing"

	"clawbench/internal/ai"
)

func TestActivateStreamIntegrityWiresEveryHook(t *testing.T) {
	hub := NewStreamHub(newTestManager())
	ActivateStreamIntegrity(hub)
	t.Cleanup(ai.ResetStreamIntegrity)

	// Emit reaches the hub's subscribers (none here, so it must not panic).
	if !ai.DeliverSessionEvent("s1", ai.StreamEvent{Type: "content"}) {
		t.Fatal("DeliverSessionEvent must report a wired emitter")
	}
	if ai.SessionHasSubscriber("s1") {
		t.Fatal("a hub with no subscribers must report none")
	}
	if !ai.MustDeliverStreamEvent(ai.StreamEvent{Type: "done"}) {
		t.Fatal("done is a critical event")
	}
	if ai.MustDeliverStreamEvent(ai.StreamEvent{Type: "telemetry"}) {
		t.Fatal("telemetry is not critical")
	}
}

func TestErrorAndWarningPayloadsCarryTheLoginHints(t *testing.T) {
	event := ai.StreamEvent{
		Content:     "需要登录",
		Reason:      "auth",
		ErrorCode:   42,
		HTTPStatus:  401,
		ErrorSource: "backend",
		ErrorDetail: "token expired",
		LoginCmd:    "claude login",
		LoginHint:   "run the command",
		Backend:     "claude",
		LoginQR:     true,
	}
	for name, payload := range map[string]any{
		"error":   errorPayload(event),
		"warning": warningPayload(event),
	} {
		m, ok := payload.(map[string]any)
		if !ok {
			t.Fatalf("%s payload is %T", name, payload)
		}
		for _, key := range []string{"reason", "error_code", "http_status", "error_source", "error_detail", "login_cmd", "login_hint", "backend", "login_qr"} {
			if _, ok := m[key]; !ok {
				t.Errorf("%s payload is missing %q: %v", name, key, m)
			}
		}
	}
}
