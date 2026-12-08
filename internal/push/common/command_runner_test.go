package common

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type recordingHost struct {
	sent       []recordedReply
	texts      []string
	delivered  []Route
	noTarget   int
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

func (h *recordingHost) Style() CommandStyle { return CommandStyle{} }

func (h *recordingHost) Channel() string { return "test" }

func (h *recordingHost) ReplyText(_ context.Context, body string) error {
	h.texts = append(h.texts, body)
	return nil
}

func (h *recordingHost) Deliver(_ context.Context, route Route) {
	h.delivered = append(h.delivered, route)
}

func (h *recordingHost) NoTarget(context.Context) { h.noTarget++ }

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
	// The project is inside the session label now, not a separate line, and it
	// is the short name the list prints — not the full path.
	for _, want := range []string{"「a / My Session」", T("PushStatusRunning")} {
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

// The list is one flat, project-sorted block numbered 1..N, with no "-" in
// front of a row. A leading "-" makes the chat client treat the rows as a
// Markdown list and renumber them itself — DingTalk printed the same number for
// every row of a project, which no longer matched the number a pick resolves.
func TestRunnerList_FlatProjectSortedContinuousNumbers(t *testing.T) {
	resetPickCacheForTest()
	m := &mockMessenger{
		sessions: []SessionInfo{
			{ID: "s1", Title: "alpha one", ProjectPath: "/p/beta"},
			{ID: "s2", Title: "gamma one", ProjectPath: "/p/alpha"},
			{ID: "s3", Title: "beta one", ProjectPath: "/p/beta"},
			{ID: "s4", Title: "delta one", ProjectPath: "/p/alpha"},
		},
		running: map[string]bool{},
	}
	h := &recordingHost{scope: "chat", target: "s1"}

	newRunnerForTest(h, m).List(context.Background())

	if len(h.sent) != 1 {
		t.Fatalf("replies = %d, want 1", len(h.sent))
	}
	body := h.sent[0].body

	// Numbered exactly as printed: the list starts at 1 and counts up, and the
	// same order is what gets stored as the number table.
	want := []string{
		"1. alpha：gamma one",
		"2. alpha：delta one",
		"3. beta：alpha one",
		"4. beta：beta one",
	}
	last := -1
	for _, row := range want {
		pos := strings.Index(body, row)
		if pos < 0 {
			t.Fatalf("list body is missing row %q:\n%s", row, body)
		}
		if pos < last {
			t.Errorf("row %q is out of the project-sorted order:\n%s", row, body)
		}
		last = pos
	}
	for _, line := range strings.Split(strings.TrimSpace(body), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "- ") {
			t.Errorf("row %q starts with a Markdown bullet; the client would renumber it", line)
		}
	}

	// Row N on screen must be the row a bare N and "@N" resolve to, otherwise a
	// pick silently addresses a session the user never read.
	rows, ok := RecallList("chat")
	if !ok {
		t.Fatal("showcasing a list must store it as the number table")
	}
	wantIDs := []string{"s2", "s4", "s1", "s3"}
	for i, id := range wantIDs {
		if rows[i].ID != id {
			t.Errorf("row %d = %q, want %q (the row printed at %d)", i+1, rows[i].ID, id, i+1)
		}
	}
}

func TestRunnerList_ProjectNameOnlyUnlessDuplicate(t *testing.T) {
	resetPickCacheForTest()
	m := &mockMessenger{
		sessions: []SessionInfo{
			{ID: "s1", Title: "web task", ProjectPath: "/home/me/projects/clawbench"},
			{ID: "s2", Title: "tool task", ProjectPath: "/home/me/tools/clawbench"},
			{ID: "s3", Title: "other task", ProjectPath: "/home/me/projects/restbreak"},
		},
		running: map[string]bool{},
	}
	h := &recordingHost{scope: "chat", target: "s1"}

	newRunnerForTest(h, m).List(context.Background())

	if len(h.sent) != 1 {
		t.Fatalf("replies = %d, want 1", len(h.sent))
	}
	body := h.sent[0].body

	// Two DIFFERENT projects share the name "clawbench", so both widen by one
	// parent segment; the unique one keeps its bare name.
	for _, row := range []string{
		"1. projects/clawbench：web task",
		"2. restbreak：other task",
		"3. tools/clawbench：tool task",
	} {
		if !strings.Contains(body, row) {
			t.Errorf("list body is missing %q:\n%s", row, body)
		}
	}
	if strings.Contains(body, "/home/me") {
		t.Errorf("list must not print full paths:\n%s", body)
	}
}

func TestProjectShortNames_WidensUntilUnique(t *testing.T) {
	sessions := []SessionInfo{
		{ProjectPath: "/a/x/clawbench"},
		{ProjectPath: "/b/x/clawbench"},
		{ProjectPath: "/c/solo"},
		{ProjectPath: ""},
	}

	got := projectShortNames(sessions)

	// "x/clawbench" is still shared, so each grows one more segment.
	want := map[string]string{
		"/a/x/clawbench": "a/x/clawbench",
		"/b/x/clawbench": "b/x/clawbench",
		"/c/solo":        "solo",
	}
	for path, name := range want {
		if got[path] != name {
			t.Errorf("name for %q = %q, want %q", path, got[path], name)
		}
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

// Picking a row whose session was deleted must hand back a freshly numbered
// list, not just a notice: the numbers the user holds have shifted, and a
// notice alone leaves them picking against a table that no longer matches.
func TestPickDeadSession_RefreshesList(t *testing.T) {
	resetPickCacheForTest()

	// The list the user saw names "gone"; the messenger no longer knows it.
	stale := []SessionInfo{
		{ID: "gone", Title: "Deleted session", ProjectPath: "/p/a"},
		{ID: "live", Title: "Live session", ProjectPath: "/p/a"},
	}
	rememberList("chat", stale)

	m := &mockMessenger{
		sessions: []SessionInfo{
			{ID: "live", Title: "Live session", ProjectPath: "/p/a"},
		},
		running: map[string]bool{},
	}
	h := &recordingHost{scope: "chat"}

	HandleIncomingText(context.Background(), h, m, "1", "1")

	if len(h.remembered) != 0 {
		t.Fatalf("a dead row must not become the target, remembered %v", h.remembered)
	}
	if len(h.sent) != 1 {
		t.Fatalf("replies = %d, want the refreshed list", len(h.sent))
	}
	body := h.sent[0].body
	if !strings.Contains(body, T("PushPickSessionGone")) {
		t.Errorf("refreshed list must say why it appeared:\n%s", body)
	}
	if !strings.Contains(body, "1. a：Live session") {
		t.Errorf("refreshed list must be renumbered from 1:\n%s", body)
	}

	// The refreshed list replaces the stale one, so the next number is accurate.
	if rows, ok := RecallList("chat"); !ok || len(rows) != 1 || rows[0].ID != "live" {
		t.Fatalf("number table = %+v (ok=%v), want only the live session", rows, ok)
	}
}

// A live row still just becomes the target: refreshing on every pick would
// renumber under the user's feet.
func TestPickLiveSession_DoesNotRefresh(t *testing.T) {
	resetPickCacheForTest()
	m := &mockMessenger{
		sessions: []SessionInfo{
			{ID: "s1", Title: "First", ProjectPath: "/p/a"},
			{ID: "s2", Title: "Second", ProjectPath: "/p/a"},
		},
		running: map[string]bool{},
	}
	h := &recordingHost{scope: "chat"}
	newRunnerForTest(h, m).List(context.Background())
	h.sent = nil

	HandleIncomingText(context.Background(), h, m, "2", "2")

	if len(h.remembered) != 1 || h.remembered[0] != "s2" {
		t.Fatalf("remembered = %v, want the picked row", h.remembered)
	}
	if len(h.sent) != 0 {
		t.Fatalf("a live pick must not resend the list, got %+v", h.sent)
	}
}

// A resolve against a deleted session must carry ErrSessionGone: the channels
// match that marker with errors.Is to refresh the numbered list instead of only
// reporting the failure (the numbers the user holds shifted with the deletion).
func TestResolveTarget_DeadSessionMarksSessionGone(t *testing.T) {
	m := &mockMessenger{
		sessions: []SessionInfo{{ID: "live", Title: "Still here", ProjectPath: "/p/a"}},
	}

	// An explicit target that is gone.
	_, _, err := ResolveTarget(m, Route{Kind: RouteToSession, SessionID: "gone"}, "")
	if !errors.Is(err, ErrSessionGone) {
		t.Fatalf("explicit dead target err = %v, want ErrSessionGone", err)
	}

	// A sticky target that is gone (the ordinary-message path).
	_, _, err = ResolveTarget(m, Route{Kind: RouteToSession}, "gone")
	if !errors.Is(err, ErrSessionGone) {
		t.Fatalf("sticky dead target err = %v, want ErrSessionGone", err)
	}

	// A live sticky target must not carry the marker.
	if _, _, err := ResolveTarget(m, Route{Kind: RouteToSession}, "live"); err != nil {
		t.Fatalf("live target err = %v, want nil", err)
	}
}

// "@2" with nothing after it names the session to talk to, so it switches and
// says so. Delivering it would post an empty turn and make the AI answer
// nothing — the user has not asked anything yet.
func TestAtPick_BareNumberSwitchesWithoutSending(t *testing.T) {
	resetPickCacheForTest()
	m := &mockMessenger{
		sessions: []SessionInfo{
			{ID: "s1", Title: "First", ProjectPath: "/p/a"},
			{ID: "s2", Title: "Second", ProjectPath: "/p/a"},
		},
		running: map[string]bool{},
	}
	h := &recordingHost{scope: "chat", target: "s1"}
	newRunnerForTest(h, m).List(context.Background())
	h.sent, h.texts = nil, nil

	HandleIncomingText(context.Background(), h, m, "@2", "@2")

	if len(h.delivered) != 0 {
		t.Fatalf("a bare @N must not deliver a message, delivered %+v", h.delivered)
	}
	if len(h.remembered) != 1 || h.remembered[0] != "s2" {
		t.Fatalf("remembered = %v, want the named row to become the target", h.remembered)
	}
	if len(h.texts) != 1 || !strings.Contains(h.texts[0], "Second") {
		t.Fatalf("replies = %v, want a confirmation naming the session", h.texts)
	}
}

// The same address WITH content still delivers, so the switch rule cannot eat
// a real message.
func TestAtPick_NumberWithMessageStillDelivers(t *testing.T) {
	resetPickCacheForTest()
	m := &mockMessenger{
		sessions: []SessionInfo{
			{ID: "s1", Title: "First", ProjectPath: "/p/a"},
			{ID: "s2", Title: "Second", ProjectPath: "/p/a"},
		},
		running: map[string]bool{},
	}
	h := &recordingHost{scope: "chat", target: "s1"}
	newRunnerForTest(h, m).List(context.Background())
	h.sent, h.texts = nil, nil

	HandleIncomingText(context.Background(), h, m, "@2 你好", "@2 你好")

	if len(h.delivered) != 1 {
		t.Fatalf("delivered = %+v, want exactly one message", h.delivered)
	}
	got := h.delivered[0]
	if got.SessionID != "s2" || got.Message != "你好" {
		t.Fatalf("delivered = %+v, want the payload without the address", got)
	}
}

// Whitespace after the number is still a switch: a Chinese IME inserts a
// full-width space, and a stray one must not become an empty message.
func TestAtPick_WhitespaceOnlyIsStillASwitch(t *testing.T) {
	resetPickCacheForTest()
	m := &mockMessenger{
		sessions: []SessionInfo{
			{ID: "s1", Title: "First", ProjectPath: "/p/a"},
			{ID: "s2", Title: "Second", ProjectPath: "/p/a"},
		},
		running: map[string]bool{},
	}
	h := &recordingHost{scope: "chat", target: "s1"}
	newRunnerForTest(h, m).List(context.Background())
	h.sent, h.texts = nil, nil

	HandleIncomingText(context.Background(), h, m, "@2　", "@2　")

	if len(h.delivered) != 0 {
		t.Fatalf("whitespace is not a message, delivered %+v", h.delivered)
	}
	if len(h.remembered) != 1 || h.remembered[0] != "s2" {
		t.Fatalf("remembered = %v, want a switch to row 2", h.remembered)
	}
}

// A notification names the row THIS user holds, because the numbering is
// per scope: two users who ran /ls at different moments hold different numbers
// for the same session, and a shared "reply 3" would send one of them to the
// wrong session.
func TestRowForSession_IsPerScope(t *testing.T) {
	resetPickCacheForTest()
	userA := []SessionInfo{
		{ID: "s1", Title: "First", ProjectPath: "/p/a"},
		{ID: "s2", Title: "Second", ProjectPath: "/p/a"},
	}
	userB := []SessionInfo{
		{ID: "s2", Title: "Second", ProjectPath: "/p/a"},
		{ID: "s1", Title: "First", ProjectPath: "/p/a"},
	}
	rememberList("userA", userA)
	rememberList("userB", userB)

	if got := RowForSession("userA", "s2"); got != 2 {
		t.Errorf("userA sees s2 at row %d, want 2", got)
	}
	if got := RowForSession("userB", "s2"); got != 1 {
		t.Errorf("userB sees s2 at row %d, want 1", got)
	}
}

// A session the user never saw a number for yields 0, so the hint falls back to
// a sentence instead of naming a row that would resolve to someone else.
func TestRowForSession_UnknownCases(t *testing.T) {
	resetPickCacheForTest()
	rememberList("chat", []SessionInfo{{ID: "s1", Title: "First", ProjectPath: "/p/a"}})

	if got := RowForSession("chat", "never-listed"); got != 0 {
		t.Errorf("a session outside the list must yield 0, got %d", got)
	}
	if got := RowForSession("no-list-at-all", "s1"); got != 0 {
		t.Errorf("a user who never ran /ls must yield 0, got %d", got)
	}
	if got := RowForSession("chat", ""); got != 0 {
		t.Errorf("an empty session id must yield 0, got %d", got)
	}
}

// Every reply that names a session must name its project too, in the same
// shape: one label, one pair of quotes. Two identically titled sessions in
// different projects are otherwise indistinguishable to the user.
func TestSessionReplies_NameProjectAndSession(t *testing.T) {
	resetPickCacheForTest()
	m := &mockMessenger{
		sessions: []SessionInfo{
			{ID: "s1", Title: "修复登录 bug", ProjectPath: "/home/me/work/clawbench"},
		},
		running:     map[string]bool{},
		lastReply:   "done",
		lastReplyOK: true,
	}
	want := "「clawbench / 修复登录 bug」"

	cases := []struct {
		name string
		run  func(h *recordingHost, r *Runner)
	}{
		{"show", func(h *recordingHost, r *Runner) { r.Show(context.Background(), "") }},
		{"stop", func(h *recordingHost, r *Runner) { r.Stop(context.Background(), "") }},
		{"status", func(h *recordingHost, r *Runner) { r.Status(context.Background(), "") }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := &recordingHost{scope: "chat", target: "s1"}
			tc.run(h, newRunnerForTest(h, m))
			var body string
			for _, reply := range h.sent {
				body += reply.body
			}
			body += strings.Join(h.texts, "\n")
			if !strings.Contains(body, want) {
				t.Errorf("/%s reply must name the project and the session (%q), got:\n%s", tc.name, want, body)
			}
		})
	}

	// Picking a row says the same thing.
	h := &recordingHost{scope: "chat", target: "s1"}
	newRunnerForTest(h, m).List(context.Background())
	h.texts = nil
	HandleIncomingText(context.Background(), h, m, "1", "1")
	if len(h.texts) != 1 || !strings.Contains(h.texts[0], want) {
		t.Errorf("picking a row must name the project too, got %v", h.texts)
	}
}
