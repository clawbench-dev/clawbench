package common

import (
	"fmt"
	"strings"
	"testing"

	"clawbench/internal/model"
)

func TestShortSessionID(t *testing.T) {
	tests := []struct {
		id   string
		want string
	}{
		{"a1b2c3d4e5f6", "a1b2c3d4"},
		{"short", "short"},
		{"", ""},
		{"12345678", "12345678"},
	}
	for _, tt := range tests {
		got := ShortSessionID(tt.id)
		if got != tt.want {
			t.Errorf("ShortSessionID(%q) = %q, want %q", tt.id, got, tt.want)
		}
	}
}

func TestFormatSessionLabel(t *testing.T) {
	tests := []struct {
		id    string
		title string
		want  string
	}{
		{"a1b2c3d4e5f6", "My Session", "My Session"},
		{"a1b2c3d4e5f6", "", "会话 a1b2c3d4"},
		{"short", "", "会话 short"},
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
		{"@a1b2c3d4e5f6 some msg", "a1b2c3d4e5f6", "some msg", true},
		{"hello", "", "", false},
		{"@short no", "", "", false},                     // less than 8 hex chars
		{"@A1B2C3D4 hello", "A1B2C3D4", "hello", true},   // uppercase
		{" @a1b2c3d4 hello ", "a1b2c3d4", "hello", true}, // leading/trailing space
		// Multi-line messages must be preserved in full, not truncated to the first line.
		{"@a1b2c3d4 line1\nline2", "a1b2c3d4", "line1\nline2", true},
		{"@a1b2c3d4 line1\nline2\nline3", "a1b2c3d4", "line1\nline2\nline3", true},
		{"@a1b2c3d4\nline1\nline2", "a1b2c3d4", "line1\nline2", true}, // newline right after ID
		{"@a1b2c3d4 line1\r\nline2", "a1b2c3d4", "line1\r\nline2", true},
	}
	for _, tt := range tests {
		gotID, gotMsg, gotMatch := ParseSessionCommand(tt.text)
		if gotID != tt.wantID || gotMsg != tt.wantMsg || gotMatch != tt.wantMatch {
			t.Errorf("ParseSessionCommand(%q) = (%q, %q, %v), want (%q, %q, %v)",
				tt.text, gotID, gotMsg, gotMatch, tt.wantID, tt.wantMsg, tt.wantMatch)
		}
	}
}

func TestResolveShortSessionID(t *testing.T) {
	mockSessions := []SessionInfo{
		{ID: "a1b2c3d4e5f60001", Title: "Running Session"},
		{ID: "a1b2c3d4e5f60002", Title: "Other Session"},
		{ID: "b1b2c3d4e5f60001", Title: "Different"},
	}

	t.Run("found running", func(t *testing.T) {
		m := &mockMessenger{sessions: mockSessions, running: map[string]bool{"a1b2c3d4e5f60001": true}}
		id, title, err := ResolveShortSessionID(m, "a1b2c3d4")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if id != "a1b2c3d4e5f60001" {
			t.Errorf("id = %q, want a1b2c3d4e5f60001", id)
		}
		if title != "Running Session" {
			t.Errorf("title = %q, want Running Session", title)
		}
	})

	t.Run("found not running", func(t *testing.T) {
		m := &mockMessenger{sessions: mockSessions, running: map[string]bool{}}
		id, _, err := ResolveShortSessionID(m, "b1b2c3d4")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if id != "b1b2c3d4e5f60001" {
			t.Errorf("id = %q, want b1b2c3d4e5f60001", id)
		}
	})

	t.Run("ambiguous", func(t *testing.T) {
		m := &mockMessenger{sessions: mockSessions, running: map[string]bool{}}
		_, _, err := ResolveShortSessionID(m, "a1b2c3d4")
		if err == nil {
			t.Fatal("expected error for ambiguous match")
		}
	})

	t.Run("not found", func(t *testing.T) {
		m := &mockMessenger{sessions: mockSessions, running: map[string]bool{}}
		_, _, err := ResolveShortSessionID(m, "zzzzzzzz")
		if err == nil {
			t.Fatal("expected error for not found")
		}
	})

	t.Run("nil messenger", func(t *testing.T) {
		_, _, err := ResolveShortSessionID(nil, "a1b2c3d4")
		if err == nil {
			t.Fatal("expected error for nil messenger")
		}
	})
}

// TestResolveTarget covers the branch that picks between an explicit
// "@{shortID}" and the user's sticky session. The sticky path is what makes a
// plain message (or a bare file) land in the right place, so each of its
// failure modes must produce a distinct, user-actionable error rather than a
// silent send into nowhere.
func TestResolveTarget(t *testing.T) {
	sessions := []SessionInfo{
		{ID: "a1b2c3d4e5f60001", Title: "Running Session"},
		{ID: "b1b2c3d4e5f60002", Title: "Sticky Session"},
	}

	t.Run("explicit short id wins over sticky", func(t *testing.T) {
		m := &mockMessenger{sessions: sessions, running: map[string]bool{"a1b2c3d4e5f60001": true}}
		id, title, err := ResolveTarget(m, Route{Kind: RouteToSession, ShortID: "a1b2c3d4"}, "b1b2c3d4e5f60002")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if id != "a1b2c3d4e5f60001" || title != "Running Session" {
			t.Errorf("got (%q, %q), want the explicitly named session", id, title)
		}
	})

	t.Run("sticky session is used when no short id", func(t *testing.T) {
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

	// A sticky ID pointing at a deleted/archived session must fail loudly: the
	// user has to be told to pick again, not have the message vanish.
	t.Run("sticky session no longer exists", func(t *testing.T) {
		m := &mockMessenger{sessions: sessions, running: map[string]bool{}}
		_, _, err := ResolveTarget(m, Route{Kind: RouteToSession}, "deadbeef00000000")
		if err == nil {
			t.Fatal("expected an error for an unavailable sticky session")
		}
		if !strings.Contains(err.Error(), "/ls") {
			t.Errorf("error should point the user at /ls, got %v", err)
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

func TestClassifyIncoming_NewCommands(t *testing.T) {
	tests := []struct {
		name      string
		text      string
		sticky    string
		wantKind  RouteKind
		wantArg   string
		wantShort string
		wantMsg   string
	}{
		{
			name: "show without arg", text: "/show", sticky: "s1",
			wantKind: RouteShowLastReply,
		},
		{
			name: "show with id", text: "/show a1b2c3d4", sticky: "s1",
			wantKind: RouteShowLastReply, wantArg: "a1b2c3d4",
		},
		{
			name: "show with padded id", text: "  /show   a1b2c3d4  ", sticky: "",
			wantKind: RouteShowLastReply, wantArg: "a1b2c3d4",
		},
		{
			name: "stop without arg", text: "/stop", sticky: "s1",
			wantKind: RouteStopSession,
		},
		{
			name: "stop with id", text: "/stop a1b2c3d4", sticky: "",
			wantKind: RouteStopSession, wantArg: "a1b2c3d4",
		},
		{
			name: "new without arg lists projects", text: "/new", sticky: "s1",
			wantKind: RouteNewSession, wantArg: "",
		},
		{
			name: "new with index", text: "/new 2", sticky: "s1",
			wantKind: RouteNewSession, wantArg: "2",
		},
		{
			// A path may contain spaces; the arg must be the whole remainder,
			// not the first whitespace-delimited token.
			name: "new with path containing spaces", text: "/new /home/u/my project", sticky: "",
			wantKind: RouteNewSession, wantArg: "/home/u/my project",
		},
		{
			// "@id" wins over any command word: this is the escape hatch that
			// sends the literal text "/new" to a session.
			name: "explicit target beats command", text: "@a1b2c3d4 /new", sticky: "",
			wantKind: RouteToSession, wantShort: "a1b2c3d4", wantMsg: "/new",
		},
		{
			// A command word embedded mid-sentence is ordinary text.
			name: "command word embedded is plain text", text: "please /stop it", sticky: "s1",
			wantKind: RouteToSession, wantMsg: "please /stop it",
		},
		{
			// Commands are lowercase only.
			name: "uppercase is not a command", text: "/SHOW", sticky: "s1",
			wantKind: RouteToSession, wantMsg: "/SHOW",
		},
		{
			// Unknown slash commands fall through to the session, so a user can
			// still type them to the AI.
			name: "unknown slash command goes to session", text: "/frobnicate me", sticky: "s1",
			wantKind: RouteToSession, wantMsg: "/frobnicate me",
		},
		{
			name: "help bare", text: "/help", sticky: "s1",
			wantKind: RouteHelp,
		},
		{
			// /help must work before any target is picked, so no sticky session
			// is required (and none may turn it into RouteNoTarget).
			name: "help without sticky session", text: "/help", sticky: "",
			wantKind: RouteHelp,
		},
		{
			name: "help with padding", text: "  /help  ", sticky: "",
			wantKind: RouteHelp,
		},
		{
			// Same rule as /ls: a trailing argument means the user meant
			// something else, so it stays ordinary text for the AI.
			name: "help with argument is plain text", text: "/help me", sticky: "s1",
			wantKind: RouteToSession, wantMsg: "/help me",
		},
		{
			// "@id" beats /help exactly as it beats the other commands.
			name: "explicit target beats help", text: "@a1b2c3d4 /help", sticky: "",
			wantKind: RouteToSession, wantShort: "a1b2c3d4", wantMsg: "/help",
		},
		{
			name: "bind bare lists sessions", text: "/bind", sticky: "s1",
			wantKind: RouteBindSession, wantArg: "",
		},
		{
			name: "bind with index", text: "/bind 2", sticky: "",
			wantKind: RouteBindSession, wantArg: "2",
		},
		{
			name: "bind with short id", text: "/bind a1b2c3d4", sticky: "",
			wantKind: RouteBindSession, wantArg: "a1b2c3d4",
		},
		{
			name: "unbind bare", text: "/unbind", sticky: "s1",
			wantKind: RouteUnbindSession,
		},
		{
			// Same rule as /ls: an argument means the user meant text.
			name: "unbind with argument is plain text", text: "/unbind now", sticky: "s1",
			wantKind: RouteToSession, wantMsg: "/unbind now",
		},
		{
			name: "explicit target beats bind", text: "@a1b2c3d4 /bind 1", sticky: "",
			wantKind: RouteToSession, wantShort: "a1b2c3d4", wantMsg: "/bind 1",
		},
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
			if got.ShortID != tt.wantShort {
				t.Errorf("ShortID = %q, want %q", got.ShortID, tt.wantShort)
			}
			if got.Message != tt.wantMsg {
				t.Errorf("Message = %q, want %q", got.Message, tt.wantMsg)
			}
		})
	}
}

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

func TestResolveCommandTarget(t *testing.T) {
	m := &mockMessenger{
		sessions: []SessionInfo{
			{ID: "a1b2c3d4-1111", Title: "T1"},
			{ID: "b2c3d4e5-2222", Title: "T2"},
		},
		running: map[string]bool{"b2c3d4e5-2222": true},
	}

	// No arg → the sticky session, read back for its title.
	id, title, err := ResolveCommandTarget(m, "", "a1b2c3d4-1111")
	if err != nil || id != "a1b2c3d4-1111" || title != "T1" {
		t.Fatalf("sticky resolve = %q %q %v", id, title, err)
	}

	// Explicit prefix wins over the sticky target.
	id, title, err = ResolveCommandTarget(m, "b2c3d4e5", "a1b2c3d4-1111")
	if err != nil || id != "b2c3d4e5-2222" || title != "T2" {
		t.Fatalf("prefix resolve = %q %q %v", id, title, err)
	}

	// No arg and no sticky target is an error, not a silent empty session.
	if _, _, err := ResolveCommandTarget(m, "", ""); err == nil {
		t.Fatal("expected error when neither arg nor sticky target is set")
	}

	// Unknown prefix propagates the not-found error.
	if _, _, err := ResolveCommandTarget(m, "ffffffff", "a1b2c3d4-1111"); err == nil {
		t.Fatal("expected error for unknown prefix")
	}
}

func TestClassifyIncoming_ShowStopWithoutTargetOrSticky(t *testing.T) {
	// No argument and no sticky target: the user has nothing to act on, so the
	// command must degrade to the standard no-target hint instead of surfacing
	// an internal "no target session" error.
	for _, cmd := range []string{"/show", "/stop"} {
		got := ClassifyIncoming(cmd, "")
		if got.Kind != RouteNoTarget {
			t.Errorf("%s with no sticky = %v, want RouteNoTarget", cmd, got.Kind)
		}
	}

	// An explicit argument still routes even without a sticky target.
	if got := ClassifyIncoming("/show a1b2c3d4", ""); got.Kind != RouteShowLastReply {
		t.Errorf("/show with id = %v, want RouteShowLastReply", got.Kind)
	}
	if got := ClassifyIncoming("/stop a1b2c3d4", ""); got.Kind != RouteStopSession {
		t.Errorf("/stop with id = %v, want RouteStopSession", got.Kind)
	}
}

func TestRouteKind_IsCommandAndWord(t *testing.T) {
	// The attachment paths rely on IsCommand to keep a command out of the
	// "deliver Route.Message" flow; a kind that reports false here would be sent
	// to a session as an empty (or literal) message and never run.
	commands := map[RouteKind]string{
		RouteListSessions:  SessionListCommand,
		RouteShowLastReply: SessionShowCommand,
		RouteStopSession:   SessionStopCommand,
		RouteNewSession:    SessionNewCommand,
		RouteHelp:          SessionHelpCommand,
		RouteBindSession:   SessionBindCommand,
		RouteUnbindSession: SessionUnbindCommand,
	}
	for kind, word := range commands {
		if !kind.IsCommand() {
			t.Errorf("kind %d must report IsCommand", int(kind))
		}
		if got := kind.CommandWord(); got != word {
			t.Errorf("kind %d CommandWord = %q, want %q", int(kind), got, word)
		}
	}

	// Text delivery and the no-target hint are NOT commands: the media path must
	// keep delivering them.
	for _, kind := range []RouteKind{RouteToSession, RouteNoTarget} {
		if kind.IsCommand() {
			t.Errorf("kind %d must not report IsCommand", int(kind))
		}
		if got := kind.CommandWord(); got != "" {
			t.Errorf("kind %d CommandWord = %q, want empty", int(kind), got)
		}
	}

	// The mapping must cover every kind, so adding a new command cannot silently
	// leave IsCommand false. Enumerate the constants: RouteNoTarget is the last.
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

// A /show or /stop argument must obey the same 8+ hex prefix shape the "@"
// form requires. These commands can reveal a session's text and stop a running
// turn, so a one-character argument must not silently match whichever session
// happens to start with it — and a "%"/"_" must never reach the LIKE query as a
// wildcard.
func TestResolveCommandTarget_RejectsMalformedPrefix(t *testing.T) {
	m := &mockMessenger{
		// Every prefix matches, which is what a real LIKE 'a%' would do for "a".
		sessions: []SessionInfo{{ID: "a1b2c3d4-1111", Title: "T1"}},
	}

	for _, arg := range []string{"a", "%", "_", "%%", "abc", "a1b2c3", "../../x", "'; DROP TABLE--"} {
		id, _, err := ResolveCommandTarget(m, arg, "a1b2c3d4-1111")
		if err == nil {
			t.Errorf("arg %q must be refused, got session %q", arg, id)
			continue
		}
		if !strings.Contains(err.Error(), arg) {
			t.Errorf("arg %q: error should name the bad argument, got %v", arg, err)
		}
	}

	// A well-formed prefix (8+ hex) still resolves.
	id, title, err := ResolveCommandTarget(m, "a1b2c3d4", "other")
	if err != nil || id != "a1b2c3d4-1111" || title != "T1" {
		t.Fatalf("valid prefix = %q %q %v", id, title, err)
	}
}

// A full session id must still work: the resolver matches by prefix, so the
// longest possible prefix is a valid argument. Rejecting it would remove a
// capability the "@{shortID}" form has.
func TestResolveCommandTarget_AcceptsFullSessionID(t *testing.T) {
	const full = "a1b2c3d4-1111-2222-3333-444455556666"
	m := &mockMessenger{sessions: []SessionInfo{{ID: full, Title: "T"}}}

	id, _, err := ResolveCommandTarget(m, full, "")
	if err != nil || id != full {
		t.Fatalf("full id = %q %v", id, err)
	}

	// Partial ids with the canonical dash layout also work.
	for _, arg := range []string{"a1b2c3d4", "a1b2c3d4-1111"} {
		if _, _, err := ResolveCommandTarget(m, arg, ""); err != nil {
			t.Errorf("prefix %q should resolve: %v", arg, err)
		}
	}
}

// WeChat appends a quoted message after a blank line (see wechat.parseInbound),
// so a command sent as a reply to a push arrives as "/show\n\n[引用: …]". The
// argument must stay empty: taking the whole remainder would hand the quote to
// the session-id validator, which rejects it and answers "invalid id" to a user
// who only pressed reply.
func TestClassifyIncoming_CommandIgnoresTrailingQuotedBlock(t *testing.T) {
	cases := []struct {
		text string
		kind RouteKind
		arg  string
	}{
		{"/show\n\n[引用: 会话完成 | done]", RouteShowLastReply, ""},
		{"/show abcdef12\n\n[引用: 会话完成]", RouteShowLastReply, "abcdef12"},
		{"/stop\n\n[引用: x]", RouteStopSession, ""},
		{"/new\n\n[引用: x]", RouteNewSession, ""},
		// A path may contain spaces but never a newline, so the first line is
		// the whole argument.
		{"/new /srv/my project\n\n[引用: x]", RouteNewSession, "/srv/my project"},
	}
	for _, tc := range cases {
		// A sticky target is the normal state when replying to a push; without
		// one, /show and /stop correctly answer "pick a session" instead.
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

// A plain message keeps its full text, newlines and quoted block included: only
// the command argument is line-scoped.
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
