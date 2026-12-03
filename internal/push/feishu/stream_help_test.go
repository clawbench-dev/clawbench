package feishu

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/push/common"
)

// newHelpServers starts a fake Feishu token endpoint and message endpoint and
// points the package-level URLs at them. The recorded message bodies are
// returned so a test can assert what the user actually receives.
func newHelpServers(t *testing.T) func() []string {
	t.Helper()

	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintln(w, `{"code":0,"msg":"ok","tenant_access_token":"t-help","expire":7200}`)
	}))
	t.Cleanup(tokenSrv.Close)

	var mu sync.Mutex
	var bodies []string
	msgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		raw, _ := json.Marshal(body)
		mu.Lock()
		bodies = append(bodies, string(raw))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintln(w, `{"code":0,"msg":"ok"}`)
	}))
	t.Cleanup(msgSrv.Close)

	origTokenURL := feishuTokenURL
	feishuTokenURL = tokenSrv.URL
	t.Cleanup(func() { feishuTokenURL = origTokenURL })

	origMsgURL := feishuMessageURL
	feishuMessageURL = msgSrv.URL
	t.Cleanup(func() { feishuMessageURL = origMsgURL })

	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), bodies...)
	}
}

// TestHandleIncomingText_HelpRepliesWithCommandReference pins the "/help"
// route: the card body must be the shared command reference, so all three IM
// channels list the same commands.
func TestHandleIncomingText_HelpRepliesWithCommandReference(t *testing.T) {
	origDB := db
	db = nil
	t.Cleanup(func() { db = origDB })

	bodies := newHelpServers(t)
	mgr := NewManager(&model.FeishuConfig{AppID: "test", AppSecret: "test"})

	mgr.handleIncomingText(context.Background(), "ou_user", "/help", "/help")

	got := bodies()
	if len(got) != 1 {
		t.Fatalf("expected exactly 1 message, got %d", len(got))
	}
	for _, want := range []string{"/ls", "/help"} {
		if !strings.Contains(got[0], want) {
			t.Errorf("help message does not mention %q: %s", want, got[0])
		}
	}
}

// Commands the router learned after this channel was written (/status,
// /pending, /model) must not vanish here: the default branch answers with the
// command's name so the user learns where the limit is instead of wondering
// whether the bot saw their message.
func TestHandleIncomingText_UnsupportedCommandAnswers(t *testing.T) {
	origDB := db
	db = nil
	t.Cleanup(func() { db = origDB })

	bodies := newHelpServers(t)
	mgr := NewManager(&model.FeishuConfig{AppID: "test", AppSecret: "test"})

	mgr.handleIncomingText(context.Background(), "ou_user", "/model", "/model")

	got := bodies()
	if len(got) != 1 {
		t.Fatalf("an unimplemented command must still reply, got %d messages", len(got))
	}
	if !strings.Contains(got[0], "/model") {
		t.Errorf("the reply must name the command: %s", got[0])
	}
}

// A slash word that is no command anywhere must be answered here too: the
// router refuses to forward it to an agent, so silence would read as the bot
// ignoring the user rather than as a bad command.
func TestHandleIncomingText_UnknownCommandAnswers(t *testing.T) {
	origDB := db
	db = nil
	t.Cleanup(func() { db = origDB })

	bodies := newHelpServers(t)
	mgr := NewManager(&model.FeishuConfig{AppID: "test", AppSecret: "test"})

	mgr.handleIncomingText(context.Background(), "ou_user", "/frobnicate", "/frobnicate")

	got := bodies()
	if len(got) != 1 {
		t.Fatalf("an unknown command must still reply, got %d messages", len(got))
	}
	if !strings.Contains(got[0], "/frobnicate") {
		t.Errorf("the reply must name the word the user typed: %s", got[0])
	}
}

// RouteCommandUsage is the platform's own "this command takes no argument"
// answer. Without a case here it falls to the unsupported-command refusal,
// which tells the user this channel lacks /ls rather than how to call it.
func TestHandleIncomingText_CommandUsageAnswers(t *testing.T) {
	origDB := db
	db = nil
	t.Cleanup(func() { db = origDB })

	bodies := newHelpServers(t)
	mgr := NewManager(&model.FeishuConfig{AppID: "test", AppSecret: "test"})

	mgr.handleIncomingText(context.Background(), "ou_user", "/ls 2", "/ls 2")

	got := bodies()
	if len(got) != 1 {
		t.Fatalf("a misuse must answer once, got %d messages", len(got))
	}
	if !strings.Contains(got[0], common.T("PushCommandUsage", map[string]any{common.TemplateCommand: "/ls"})) {
		t.Errorf("reply must be the usage line, got %s", got[0])
	}
}
