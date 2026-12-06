package common

import (
	"context"
	"strings"
	"testing"
)

type recordingHost struct {
	sent       []recordedReply
	texts      []string
	scope      string
	target     string
	remembered []string
}

type recordedReply struct {
	title string
	body  string
}

func (h *recordingHost) Send(_ context.Context, title, body string) error {
	h.sent = append(h.sent, recordedReply{title: title, body: body})
	return nil
}

func (h *recordingHost) SendText(_ context.Context, body string) error {
	h.texts = append(h.texts, body)
	return nil
}

func (h *recordingHost) ScopeKey() string { return h.scope }
func (h *recordingHost) Target() string   { return h.target }

func (h *recordingHost) Remember(sessionID string) { h.remembered = append(h.remembered, sessionID) }

func (h *recordingHost) FormatReply(text string) string { return text }

func (h *recordingHost) FormatText(text string, _ ...string) string { return text }

func newRunnerForTest(host CommandHost, messenger SessionMessenger) *Runner {
	return &Runner{Host: host, Messenger: messenger, Channel: "test"}
}

func TestRunnerStatus(t *testing.T) {
	resetPickCacheForTest()
	m := &mockMessenger{
		sessions: []SessionInfo{{ID: "s1", Title: "My Session", ProjectPath: "/proj/a"}},
		running:  map[string]bool{"s1": true},
	}
	h := &recordingHost{scope: "chat", target: "s1"}

	newRunnerForTest(h, m).Status(context.Background(), "")

	if len(h.sent) != 1 {
		t.Fatalf("replies = %d, want 1", len(h.sent))
	}
	body := h.sent[0].body
	for _, want := range []string{"My Session", "/proj/a", T("PushStatusRunning")} {
		if !strings.Contains(body, want) {
			t.Errorf("status body %q must contain %q", body, want)
		}
	}
}

func TestRunnerStatusByRow(t *testing.T) {
	resetPickCacheForTest()
	m := &mockMessenger{
		sessions: []SessionInfo{
			{ID: "s1", Title: "First", ProjectPath: "/p1"},
			{ID: "s2", Title: "Second", ProjectPath: "/p2"},
		},
		running: map[string]bool{},
	}
	rememberList("chat", m.sessions)
	h := &recordingHost{scope: "chat", target: "s1"}

	newRunnerForTest(h, m).Status(context.Background(), "2")

	if len(h.sent) != 1 || !strings.Contains(h.sent[0].body, "Second") {
		t.Fatalf("status by row = %+v, want the second session", h.sent)
	}
}

func TestRunnerModelList(t *testing.T) {
	resetPickCacheForTest()
	m := &mockMessenger{
		sessions:     []SessionInfo{{ID: "s1", Title: "My Session"}},
		models:       []ModelOption{{ID: "m1", Label: "Model 1"}, {ID: "m2", Label: "Model 2"}},
		currentModel: "m1",
	}
	h := &recordingHost{scope: "chat", target: "s1"}

	newRunnerForTest(h, m).Model(context.Background(), "")

	if len(h.sent) != 1 {
		t.Fatalf("replies = %d, want 1", len(h.sent))
	}
	body := h.sent[0].body
	for _, want := range []string{"1. Model 1" + T("PushModelCurrentMark"), "2. Model 2", T("PushModelSelectHint")} {
		if !strings.Contains(body, want) {
			t.Errorf("model list %q must contain %q", body, want)
		}
	}
}

func TestRunnerModelSwitch(t *testing.T) {
	resetPickCacheForTest()
	m := &mockMessenger{
		sessions: []SessionInfo{{ID: "s1", Title: "My Session"}},
		models:   []ModelOption{{ID: "m1", Label: "Model 1"}, {ID: "m2", Label: "Model 2"}},
	}
	h := &recordingHost{scope: "chat", target: "s1"}

	newRunnerForTest(h, m).Model(context.Background(), "2")

	if len(m.setModelCalls) != 1 || m.setModelCalls[0] != "m2" {
		t.Fatalf("switch calls = %v, want [m2]", m.setModelCalls)
	}
	if len(h.sent) != 1 || !strings.Contains(h.sent[0].body, "Model 2") {
		t.Fatalf("switch reply = %+v, want the new model named", h.sent)
	}
}

func TestRunnerModelNoTarget(t *testing.T) {
	resetPickCacheForTest()
	h := &recordingHost{scope: "chat"}
	m := &mockMessenger{}

	newRunnerForTest(h, m).Model(context.Background(), "")

	if len(h.texts) != 1 || !strings.Contains(h.texts[0], T("PushNoSessionSelected")) {
		t.Fatalf("no-target reply = %v, want the session hint", h.texts)
	}
}
