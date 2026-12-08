package common

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"clawbench/internal/model"
)

func TestFormatSessionLabel(t *testing.T) {
	tests := []struct {
		id    string
		title string
		want  string
	}{
		{"a1b2c3d4e5f6", "My Session", "My Session"},
		{"a1b2c3d4e5f6", "", T("PushNoTitle")},
		{"short", "  ", T("PushNoTitle")},
	}
	for _, tt := range tests {
		got := FormatSessionLabel(tt.id, tt.title)
		if got != tt.want {
			t.Errorf("FormatSessionLabel(%q, %q) = %q, want %q", tt.id, tt.title, got, tt.want)
		}
	}
}

func TestParseSessionCommand(t *testing.T) {
	tests := []struct {
		text      string
		wantID    string
		wantMsg   string
		wantMatch bool
	}{
		{"@a1b2c3d4 hello world", "a1b2c3d4", "hello world", true},
		{"@a1b2c3d4", "a1b2c3d4", "", true},
		{"hello", "", "", false},
		{"@short no", "", "", false},
		{"@A1B2C3D4 hello", "A1B2C3D4", "hello", true},
		{" @a1b2c3d4 hello ", "a1b2c3d4", "hello", true},
		{"@a1b2c3d4 line1\nline2", "a1b2c3d4", "line1\nline2", true},
	}
	for _, tt := range tests {
		gotID, gotMsg, gotMatch := ParseSessionCommand(tt.text)
		if gotID != tt.wantID || gotMsg != tt.wantMsg || gotMatch != tt.wantMatch {
			t.Errorf("ParseSessionCommand(%q) = (%q, %q, %v), want (%q, %q, %v)",
				tt.text, gotID, gotMsg, gotMatch, tt.wantID, tt.wantMsg, tt.wantMatch)
		}
	}
}

// TestResolveTarget covers the branch that picks between an explicit target
// and the user's sticky session.
func TestResolveTarget(t *testing.T) {
	sessions := []SessionInfo{
		{ID: "a1b2c3d4e5f60001", Title: "Running Session"},
		{ID: "b1b2c3d4e5f60002", Title: "Sticky Session"},
	}

	t.Run("explicit target wins over sticky", func(t *testing.T) {
		m := &mockMessenger{sessions: sessions, running: map[string]bool{"a1b2c3d4e5f60001": true}}
		id, title, err := ResolveTarget(m, Route{Kind: RouteToSession, SessionID: "a1b2c3d4e5f60001"}, "b1b2c3d4e5f60002")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if id != "a1b2c3d4e5f60001" || title != "Running Session" {
			t.Errorf("got (%q, %q), want the explicitly named session", id, title)
		}
	})

	t.Run("sticky session is used when no explicit target", func(t *testing.T) {
		m := &mockMessenger{sessions: sessions, running: map[string]bool{}}
		id, title, err := ResolveTarget(m, Route{Kind: RouteToSession}, "b1b2c3d4e5f60002")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if id != "b1b2c3d4e5f60002" || title != "Sticky Session" {
			t.Errorf("got (%q, %q), want the sticky session", id, title)
		}
	})

	t.Run("no sticky target is an error", func(t *testing.T) {
		m := &mockMessenger{sessions: sessions, running: map[string]bool{}}
		_, _, err := ResolveTarget(m, Route{Kind: RouteToSession}, "")
		if err == nil {
			t.Fatal("expected an error when there is no target at all")
		}
	})

	t.Run("nil messenger with a sticky target is an error", func(t *testing.T) {
		_, _, err := ResolveTarget(nil, Route{Kind: RouteToSession}, "b1b2c3d4e5f60002")
		if err == nil {
			t.Fatal("expected an error when the session messenger is unavailable")
		}
	})

	t.Run("sticky session no longer exists", func(t *testing.T) {
		m := &mockMessenger{sessions: sessions, running: map[string]bool{}}
		_, _, err := ResolveTarget(m, Route{Kind: RouteToSession}, "deadbeef00000000")
		if err == nil {
			t.Fatal("expected an error for an unavailable sticky session")
		}
		// The channels match the sentinel, not the wording: the message carries
		// the provider's raw error for the log, and users never see it (they get
		// the refreshed list instead).
		if !errors.Is(err, ErrSessionGone) {
			t.Errorf("error must carry ErrSessionGone so channels refresh the list, got %v", err)
		}
	})
}

// mockMessenger implements SessionMessenger for testing.
type mockMessenger struct {
	sessions []SessionInfo
	running  map[string]bool

	lastReply       string
	lastReplyOK     bool
	wasRunning      bool
	cleared         int
	projects        []ProjectRef
	newSessionID    string
	newSessionTitle string

	models        []ModelOption
	currentModel  string
	modelErr      error
	setModelCalls []string
}

func (m *mockMessenger) FindSessionsByPrefix(prefix string, runningOnly bool) ([]SessionInfo, error) {
	var result []SessionInfo
	for _, s := range m.sessions {
		if len(s.ID) >= len(prefix) && s.ID[:len(prefix)] == prefix {
			if runningOnly && !m.running[s.ID] {
				continue
			}
			result = append(result, s)
		}
	}
	return result, nil
}

func (m *mockMessenger) ListRecentSessions(limit int) ([]SessionInfo, error) {
	if limit > len(m.sessions) {
		limit = len(m.sessions)
	}
	return m.sessions[:limit], nil
}

func (m *mockMessenger) IsSessionRunning(sessionID string) bool { return m.running[sessionID] }

func (m *mockMessenger) GetSessionInfo(sessionID string) (SessionInfo, error) {
	for _, s := range m.sessions {
		if s.ID == sessionID {
			return s, nil
		}
	}
	return SessionInfo{}, fmt.Errorf("session %s not found", sessionID)
}

func (m *mockMessenger) SendMessageToSession(string, string, []model.FileEntry) error { return nil }

func (m *mockMessenger) LastAssistantReply(string) (string, bool, error) {
	return m.lastReply, m.lastReplyOK, nil
}

func (m *mockMessenger) StopAndClearSession(string) (bool, int, error) {
	return m.wasRunning, m.cleared, nil
}

func (m *mockMessenger) ListProjects() ([]ProjectRef, error) {
	return m.projects, nil
}

func (m *mockMessenger) CreateSessionInProject(string) (string, string, error) {
	return m.newSessionID, m.newSessionTitle, nil
}

func (m *mockMessenger) ListSessionModels(string) ([]ModelOption, string, error) {
	return m.models, m.currentModel, m.modelErr
}

func (m *mockMessenger) SetSessionModel(_ string, modelID string) error {
	m.setModelCalls = append(m.setModelCalls, modelID)
	return nil
}

func TestClassifyIncoming_NewCommands(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		sticky   string
		wantKind RouteKind
		wantArg  string
		wantMsg  string
	}{
		{name: "show without arg", text: "/show", sticky: "s1", wantKind: RouteShowLastReply},
		{name: "show with row", text: "/show 2", sticky: "s1", wantKind: RouteShowLastReply, wantArg: "2"},
		{name: "show with padded row", text: "  /show   2  ", sticky: "", wantKind: RouteShowLastReply, wantArg: "2"},
		{name: "stop without arg", text: "/stop", sticky: "s1", wantKind: RouteStopSession},
		{name: "stop with row", text: "/stop 2", sticky: "", wantKind: RouteStopSession, wantArg: "2"},
		{name: "new without arg lists projects", text: "/new", sticky: "s1", wantKind: RouteNewSession},
		{name: "new with index", text: "/new 2", sticky: "s1", wantKind: RouteNewSession, wantArg: "2"},
		{
			name: "new with path containing spaces", text: "/new /home/u/my project", sticky: "",
			wantKind: RouteNewSession, wantArg: "/home/u/my project",
		},
		{
			// The retired "@hex" form is no longer an address: it is ordinary
			// text and reaches the sticky session like anything else. The
			// channel's ResolveAtPick refuses it before this point.
			name: "retired hex form is plain text", text: "@a1b2c3d4 /new", sticky: "s1",
			wantKind: RouteToSession, wantMsg: "@a1b2c3d4 /new",
		},
		{
			name: "command word embedded is plain text", text: "please /stop it", sticky: "s1",
			wantKind: RouteToSession, wantMsg: "please /stop it",
		},
		{name: "uppercase is not a command", text: "/SHOW", sticky: "s1", wantKind: RouteToSession, wantMsg: "/SHOW"},
		{name: "unknown slash command goes to session", text: "/frobnicate me", sticky: "s1", wantKind: RouteToSession, wantMsg: "/frobnicate me"},
		{name: "status bare", text: "/status", sticky: "s1", wantKind: RouteStatus},
		{name: "status with row", text: "/status 2", sticky: "", wantKind: RouteStatus, wantArg: "2"},
		{name: "model bare lists", text: "/model", sticky: "s1", wantKind: RouteListModels},
		{name: "model by row", text: "/model 2", sticky: "s1", wantKind: RouteSetModel, wantArg: "2"},
		{name: "model by name", text: "/model gpt-5", sticky: "s1", wantKind: RouteSetModel, wantArg: "gpt-5"},
		{name: "help bare", text: "/help", sticky: "s1", wantKind: RouteHelp},
		{name: "help without sticky session", text: "/help", sticky: "", wantKind: RouteHelp},
		{name: "help with padding", text: "  /help  ", sticky: "", wantKind: RouteHelp},
		{name: "help with argument is plain text", text: "/help me", sticky: "s1", wantKind: RouteToSession, wantMsg: "/help me"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ClassifyIncoming(tt.text, tt.sticky)
			if got.Kind != tt.wantKind {
				t.Fatalf("Kind = %v, want %v", got.Kind, tt.wantKind)
			}
			if got.Arg != tt.wantArg {
				t.Errorf("Arg = %q, want %q", got.Arg, tt.wantArg)
			}
			if got.SessionID != "" {
				t.Errorf("SessionID = %q, want empty (only @N sets it)", got.SessionID)
			}
			if got.Message != tt.wantMsg {
				t.Errorf("Message = %q, want %q", got.Message, tt.wantMsg)
			}
		})
	}
}

func TestResolveCommandTarget(t *testing.T) {
	resetPickCacheForTest()
	m := &mockMessenger{
		sessions: []SessionInfo{
			{ID: "a1b2c3d4-1111", Title: "T1"},
			{ID: "b2c3d4e5-2222", Title: "T2"},
		},
		running: map[string]bool{"b2c3d4e5-2222": true},
	}

	// No arg → the sticky session, read back for its title.
	id, title, err := ResolveCommandTarget(m, "scope", "", "a1b2c3d4-1111")
	if err != nil || id != "a1b2c3d4-1111" || title != "T1" {
		t.Fatalf("sticky resolve = %q %q %v", id, title, err)
	}

	// A row number resolves against the list the user last saw.
	rememberList("scope", m.sessions)
	id, title, err = ResolveCommandTarget(m, "scope", "2", "a1b2c3d4-1111")
	if err != nil || id != "b2c3d4e5-2222" || title != "T2" {
		t.Fatalf("row resolve = %q %q %v", id, title, err)
	}

	// No arg and no sticky target is an error, not a silent empty session.
	if _, _, err := ResolveCommandTarget(m, "scope", "", ""); err == nil {
		t.Fatal("expected error when neither arg nor sticky target is set")
	}

	// A non-number is refused with the value echoed back.
	if _, _, err := ResolveCommandTarget(m, "scope", "abc", "a1b2c3d4-1111"); err == nil || !strings.Contains(err.Error(), "abc") {
		t.Fatalf("non-number arg = %v, want an error naming it", err)
	}

	// A row past the end is refused.
	if _, _, err := ResolveCommandTarget(m, "scope", "9", "a1b2c3d4-1111"); err == nil {
		t.Fatal("expected error for an out-of-range row")
	}
}

func TestClassifyIncoming_ShowStopWithoutTargetOrSticky(t *testing.T) {
	for _, cmd := range []string{"/show", "/stop"} {
		got := ClassifyIncoming(cmd, "")
		if got.Kind != RouteNoTarget {
			t.Errorf("%s with no sticky = %v, want RouteNoTarget", cmd, got.Kind)
		}
	}

	if got := ClassifyIncoming("/show 2", ""); got.Kind != RouteShowLastReply {
		t.Errorf("/show 2 = %v, want RouteShowLastReply", got.Kind)
	}
	if got := ClassifyIncoming("/stop 2", ""); got.Kind != RouteStopSession {
		t.Errorf("/stop 2 = %v, want RouteStopSession", got.Kind)
	}
}

func TestRouteKind_IsCommandAndWord(t *testing.T) {
	commands := map[RouteKind]string{
		RouteListSessions:  SessionListCommand,
		RouteShowLastReply: SessionShowCommand,
		RouteStopSession:   SessionStopCommand,
		RouteNewSession:    SessionNewCommand,
		RouteHelp:          SessionHelpCommand,
	}
	for kind, word := range commands {
		if !kind.IsCommand() {
			t.Errorf("kind %d must report IsCommand", int(kind))
		}
		if got := kind.CommandWord(); got != word {
			t.Errorf("kind %d CommandWord = %q, want %q", int(kind), got, word)
		}
	}

	for _, kind := range []RouteKind{RouteToSession, RouteNoTarget} {
		if kind.IsCommand() {
			t.Errorf("kind %d must not report IsCommand", int(kind))
		}
		if got := kind.CommandWord(); got != "" {
			t.Errorf("kind %d CommandWord = %q, want empty", int(kind), got)
		}
	}

	for k := RouteToSession; k <= RouteNoTarget; k++ {
		word := k.CommandWord()
		if word == "" && k.IsCommand() {
			t.Errorf("kind %d reports IsCommand but has no word", int(k))
		}
		if word != "" && !k.IsCommand() {
			t.Errorf("kind %d has word %q but is not a command", int(k), word)
		}
	}
}

func TestResolveAtPick(t *testing.T) {
	resetPickCacheForTest()
	sessions := []SessionInfo{
		{ID: "a1b2c3d4-1111", Title: "T1"},
		{ID: "b2c3d4e5-2222", Title: "T2"},
	}
	m := &mockMessenger{sessions: sessions}
	rememberList("scope", sessions)

	hit := ResolveAtPick("@2 你好", "scope", m)
	if hit.Kind != AtHit || hit.Route.SessionID != "b2c3d4e5-2222" || hit.Route.Message != "你好" {
		t.Fatalf("@2 = %+v, want row 2 with its message", hit)
	}

	// Full-width digits and space, as a Chinese IME produces them.
	full := ResolveAtPick("＠２　你好", "scope", m)
	if full.Kind != AtHit || full.Route.SessionID != "b2c3d4e5-2222" || full.Route.Message != "你好" {
		t.Fatalf("full-width @2 = %+v", full)
	}

	// Out of range: refused, not delivered.
	if got := ResolveAtPick("@9 hi", "scope", m); got.Kind != AtMiss {
		t.Fatalf("@9 = %+v, want AtMiss", got)
	}

	// The retired hex form is refused out loud.
	if got := ResolveAtPick("@deadbeef hi", "scope", m); got.Kind != AtMiss {
		t.Fatalf("retired hex = %+v, want AtMiss", got)
	}

	// A message that is not an address is left alone.
	if got := ResolveAtPick("hello @2", "scope", m); got.Kind != AtNone {
		t.Fatalf("plain text = %+v, want AtNone", got)
	}
}

func TestPickState(t *testing.T) {
	resetPickCacheForTest()
	sessions := []SessionInfo{{ID: "a1", Title: "A"}}

	if got := PickStateFor("never-shown"); got != PickUnavailable {
		t.Fatalf("never shown = %v, want PickUnavailable", got)
	}

	rememberList("shown", sessions)
	if got := PickStateFor("shown"); got != PickFresh {
		t.Fatalf("shown = %v, want PickFresh", got)
	}

	// A list does not go stale: it stays the numbering the user read until the
	// next "/ls" replaces it, so a pick hours later still resolves the same row.
	if got, ok := RecallList("shown"); !ok || len(got) != 1 || got[0].ID != "a1" {
		t.Fatalf("recall = %v (ok=%v), want the stored row", got, ok)
	}

	// The next list replaces the previous one outright.
	rememberList("shown", []SessionInfo{{ID: "b2", Title: "B"}})
	if got, _ := RecallList("shown"); got[0].ID != "b2" {
		t.Fatalf("recall = %+v, want the newer list", got)
	}
}

// WeChat appends a quoted message after a blank line, so a command sent as a
// reply to a push arrives as "/show\n\n[引用: …]". The argument must stay empty.
func TestClassifyIncoming_CommandIgnoresTrailingQuotedBlock(t *testing.T) {
	cases := []struct {
		text string
		kind RouteKind
		arg  string
	}{
		{"/show\n\n[引用: 会话完成 | done]", RouteShowLastReply, ""},
		{"/show 2\n\n[引用: 会话完成]", RouteShowLastReply, "2"},
		{"/stop\n\n[引用: x]", RouteStopSession, ""},
		{"/new\n\n[引用: x]", RouteNewSession, ""},
		{"/new /srv/my project\n\n[引用: x]", RouteNewSession, "/srv/my project"},
	}
	for _, tc := range cases {
		route := ClassifyIncoming(tc.text, "abcdef1234567890")
		if route.Kind != tc.kind {
			t.Errorf("%q: kind = %v, want %v", tc.text, route.Kind, tc.kind)
			continue
		}
		if route.Arg != tc.arg {
			t.Errorf("%q: arg = %q, want %q", tc.text, route.Arg, tc.arg)
		}
	}
}

func TestClassifyIncoming_MessageKeepsTrailingBlock(t *testing.T) {
	const text = "继续\n\n[引用: 上一条]"
	route := ClassifyIncoming(text, "abcdef12")
	if route.Kind != RouteToSession {
		t.Fatalf("kind = %v, want RouteToSession", route.Kind)
	}
	if route.Message != text {
		t.Errorf("message = %q, want the whole text %q", route.Message, text)
	}
}

// An explicit target that no longer exists carries both the sentinel and the
// cause: channels match ErrSessionGone to refresh the list, while the log keeps
// the provider's own error.
func TestResolveTarget_ExplicitDeadSessionMarksSessionGone(t *testing.T) {
	m := &mockMessenger{running: map[string]bool{}}

	_, _, err := ResolveTarget(m, Route{Kind: RouteToSession, SessionID: "deadbeef00000000"}, "")
	if !errors.Is(err, ErrSessionGone) {
		t.Fatalf("error = %v, want ErrSessionGone", err)
	}
	// %w on both verbs keeps the underlying cause reachable; %v would drop it.
	if !strings.Contains(err.Error(), "not found") {
		t.Errorf("error = %v, want the provider's cause preserved", err)
	}
}

// A nil messenger with an explicit target is a wiring failure, not a missing
// session, so it must not be reported as one.
func TestResolveTarget_NilMessengerWithExplicitTarget(t *testing.T) {
	_, _, err := ResolveTarget(nil, Route{Kind: RouteToSession, SessionID: "a1b2c3d4e5f60001"}, "")
	if err == nil {
		t.Fatal("expected an error without a messenger")
	}
	if errors.Is(err, ErrSessionGone) {
		t.Errorf("error = %v, must not claim the session is gone", err)
	}
}
