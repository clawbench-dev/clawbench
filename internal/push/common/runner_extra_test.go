package common

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// failingMessenger overrides the mock's always-success methods so the runner's
// error branches can be reached.
type failingMessenger struct {
	*mockMessenger
	listErr    error
	createErr  error
	replyErr   error
	stopErr    error
	projectErr error
	modelsErr  error
	setErr     error
}

func (m *failingMessenger) ListRecentSessions(int) ([]SessionInfo, error) {
	if m.listErr != nil {
		return nil, m.listErr
	}
	return m.mockMessenger.ListRecentSessions(0)
}

func (m *failingMessenger) LastAssistantReply(id string) (string, bool, error) {
	if m.replyErr != nil {
		return "", false, m.replyErr
	}
	return m.mockMessenger.LastAssistantReply(id)
}

func (m *failingMessenger) StopAndClearSession(id string) (bool, int, error) {
	if m.stopErr != nil {
		return false, 0, m.stopErr
	}
	return m.mockMessenger.StopAndClearSession(id)
}

func (m *failingMessenger) ListProjects() ([]ProjectRef, error) {
	if m.projectErr != nil {
		return nil, m.projectErr
	}
	return m.mockMessenger.ListProjects()
}

func (m *failingMessenger) CreateSessionInProject(p string) (string, string, error) {
	if m.createErr != nil {
		return "", "", m.createErr
	}
	return m.mockMessenger.CreateSessionInProject(p)
}

func (m *failingMessenger) ListSessionModels(id string) ([]ModelOption, string, error) {
	if m.modelsErr != nil {
		return nil, "", m.modelsErr
	}
	return m.mockMessenger.ListSessionModels(id)
}

func (m *failingMessenger) SetSessionModel(id, modelID string) error {
	if m.setErr != nil {
		return m.setErr
	}
	return m.mockMessenger.SetSessionModel(id, modelID)
}

// plainMessenger embeds the interface only, so it does NOT implement
// ModelSwitcher — which is what a channel without model support looks like.
type plainMessenger struct{ SessionMessenger }

func newMessenger(t *testing.T) *mockMessenger {
	t.Helper()
	resetPickCacheForTest()
	return &mockMessenger{
		sessions: []SessionInfo{
			{ID: "s1", Title: "First", ProjectPath: "/proj/a"},
			{ID: "s2", Title: "", ProjectPath: "/proj/a"},
			{ID: "s3", Title: "Third", ProjectPath: ""},
		},
		running: map[string]bool{"s2": true},
		projects: []ProjectRef{
			{Index: 1, Path: "/proj/a", Exists: true},
			{Index: 2, Path: "/proj/missing", Exists: false},
		},
		newSessionID:    "s9",
		newSessionTitle: "New",
		models: []ModelOption{
			{ID: "m1", Label: "Model One"},
			{ID: "m2", Label: "Model Two"},
		},
		currentModel: "m1",
	}
}

func markdownStyle() CommandStyle {
	return CommandStyle{
		TitleInBody:         true,
		HelpTitleInBody:     true,
		ListTitleInBody:     true,
		HeadingPrefix:       "### ",
		RunningMark:         " 🟢",
		IntroKey:            "PushSessionListIntroDingTalk",
		NoAvailableKey:      "PushSubscribedNoAvailableDingTalk",
		ListFailedKey:       "PushSubscribedListFailedDingTalk",
		NoSessionsKey:       "PushSubscribedNoSessionsDingTalk",
		ListErrorTitleKey:   "PushSessionListTitle",
		ErrorTitleKey:       "PushCommandFailedTitle",
		NoTargetTitleKey:    "PushNoSessionTitle",
		MaxProjectListRunes: 20,
	}
}

func plainStyle() CommandStyle {
	return CommandStyle{
		IntroKey:       "PushSessionListIntro",
		NoAvailableKey: "PushSubscribedNoAvailableWechat",
		ListFailedKey:  "PushSubscribedListFailedWechat",
		NoSessionsKey:  "PushSubscribedNoSessionsWechat",
		RunningMark:    " *",
	}
}

// --- List -------------------------------------------------------------------

// The list is flat and project-sorted: there is no project heading and no
// Markdown bullet in front of a row, because a client that sees one takes the
// numbering over and prints the same number for the whole block.
func TestListIsProjectSortedAndMarksRunningSessions(t *testing.T) {
	m := newMessenger(t)
	h := &recordingHost{scope: "chat"}
	r := newRunnerForTest(h, m)
	r.Style = markdownStyle()

	r.List(context.Background())

	if len(h.sent) != 1 {
		t.Fatalf("replies = %d", len(h.sent))
	}
	body := h.sent[0].body
	for _, want := range []string{
		"### " + T("PushSessionListTitle"), // title folded into the body
		"1. a：First",
		"2. a：" + T("PushNoTitle") + " 🟢", // running mark on the live one
		"3. Third",                        // no project path: title only
	} {
		if !strings.Contains(body, want) {
			t.Errorf("list body is missing %q:\n%s", want, body)
		}
	}
	for _, unwanted := range []string{"**", "- 1.", "/proj/a"} {
		if strings.Contains(body, unwanted) {
			t.Errorf("list body must not contain %q:\n%s", unwanted, body)
		}
	}
	if len(h.remembered) != 0 {
		t.Fatalf("listing must not change the sticky target, remembered %v", h.remembered)
	}
}

func TestListUsesPlainTextForPlainChannels(t *testing.T) {
	m := newMessenger(t)
	h := &recordingHost{scope: "chat"}
	r := newRunnerForTest(h, m)
	r.Style = plainStyle()

	r.List(context.Background())
	body := h.sent[0].body
	if strings.Contains(body, "### ") || strings.Contains(body, "**") {
		t.Fatalf("plain channel got markdown:\n%s", body)
	}
}

func TestListReportsEveryFailure(t *testing.T) {
	// No messenger at all.
	h := &recordingHost{scope: "chat"}
	r := newRunnerForTest(h, nil)
	r.Style = markdownStyle()
	r.List(context.Background())
	if len(h.sent) != 1 || h.sent[0].body != T("PushSubscribedNoAvailableDingTalk") {
		t.Fatalf("no-messenger reply = %+v", h.sent)
	}

	// A failing list.
	m := newMessenger(t)
	h = &recordingHost{scope: "chat"}
	r = newRunnerForTest(h, &failingMessenger{mockMessenger: m, listErr: errors.New("boom")})
	r.Style = markdownStyle()
	r.List(context.Background())
	if len(h.sent) != 1 || h.sent[0].body != T("PushSubscribedListFailedDingTalk") {
		t.Fatalf("list-failed reply = %+v", h.sent)
	}

	// An empty list.
	empty := &mockMessenger{running: map[string]bool{}}
	h = &recordingHost{scope: "chat"}
	r = newRunnerForTest(h, empty)
	r.Style = plainStyle()
	r.List(context.Background())
	if len(h.texts) != 1 || h.texts[0] != T("PushSubscribedNoSessionsWechat") {
		t.Fatalf("empty-list reply = %+v", h.texts)
	}
}

// --- Show -------------------------------------------------------------------

func TestShowResendsTheLastReply(t *testing.T) {
	m := newMessenger(t)
	m.lastReply = "the answer"
	m.lastReplyOK = true
	h := &recordingHost{scope: "chat", target: "s1"}
	r := newRunnerForTest(h, m)
	r.Style = markdownStyle()

	r.Show(context.Background(), "")
	if len(h.sent) != 1 {
		t.Fatalf("replies = %d", len(h.sent))
	}
	body := h.sent[0].body
	if !strings.Contains(body, "the answer") || !strings.Contains(body, "First") {
		t.Fatalf("show body = %q", body)
	}
	if strings.Contains(body, T("PushShowRunning")) {
		t.Fatalf("an idle session must not carry the running note:\n%s", body)
	}
}

func TestShowNotesThatARunningSessionHasNoReplyYet(t *testing.T) {
	// No finished reply yet: the empty hint, and no running note (there is no
	// "previous turn" text the note could be describing).
	m := newMessenger(t)
	m.lastReplyOK = false
	m.running["s1"] = true
	h := &recordingHost{scope: "chat", target: "s1"}
	r := newRunnerForTest(h, m)
	r.Style = plainStyle()

	r.Show(context.Background(), "")
	body := h.sent[0].body
	if !strings.Contains(body, T("PushShowEmpty")) {
		t.Fatalf("show body = %q, want the empty hint", body)
	}

	// A reply from the previous turn plus a live turn: both the note and the
	// text, so the user does not read it as the answer to the question they
	// just asked.
	m = newMessenger(t)
	m.lastReply, m.lastReplyOK = "previous", true
	m.running["s1"] = true
	h = &recordingHost{scope: "chat", target: "s1"}
	r = newRunnerForTest(h, m)
	r.Style = plainStyle()
	r.Show(context.Background(), "")
	body = h.sent[0].body
	if !strings.Contains(body, T("PushShowRunning")) || !strings.Contains(body, "previous") {
		t.Fatalf("show body = %q, want the running note and the previous text", body)
	}
}

func TestShowReportsFailures(t *testing.T) {
	// No messenger.
	h := &recordingHost{scope: "chat"}
	r := newRunnerForTest(h, nil)
	r.Style = plainStyle()
	r.Show(context.Background(), "")
	if len(h.texts) != 1 || h.texts[0] != T("PushSessionServiceUnavailableCommand") {
		t.Fatalf("no-messenger = %+v", h.texts)
	}

	// Unresolvable target.
	m := newMessenger(t)
	h = &recordingHost{scope: "chat", target: ""}
	r = newRunnerForTest(h, m)
	r.Style = plainStyle()
	r.Show(context.Background(), "9")
	if len(h.texts) != 1 {
		t.Fatalf("resolve failure = %+v", h.texts)
	}

	// A read error.
	h = &recordingHost{scope: "chat", target: "s1"}
	r = newRunnerForTest(h, &failingMessenger{mockMessenger: m, replyErr: errors.New("boom")})
	r.Style = plainStyle()
	r.Show(context.Background(), "")
	if len(h.texts) != 1 || h.texts[0] != T("PushSessionUnavailableCommand") {
		t.Fatalf("read failure = %+v", h.texts)
	}
}

// --- Stop -------------------------------------------------------------------

func TestStopReportsWhetherTheTurnWasRunning(t *testing.T) {
	m := newMessenger(t)
	m.wasRunning = true
	m.cleared = 3
	h := &recordingHost{scope: "chat", target: "s1"}
	r := newRunnerForTest(h, m)
	r.Style = markdownStyle()

	r.Stop(context.Background(), "")
	if len(h.sent) != 1 {
		t.Fatalf("replies = %d", len(h.sent))
	}
	runningBody := h.sent[0].body
	if !strings.Contains(runningBody, "3") {
		t.Fatalf("stop body = %q, want the cleared count", runningBody)
	}

	m.wasRunning = false
	h = &recordingHost{scope: "chat", target: "s1"}
	r = newRunnerForTest(h, m)
	r.Style = plainStyle()
	r.Stop(context.Background(), "")
	idleBody := h.sent[0].body
	if idleBody == runningBody {
		t.Fatalf("a stopped turn and an idle one must not read the same: %q", idleBody)
	}
	if !strings.Contains(idleBody, "First") {
		t.Fatalf("idle stop body = %q, want the session label", idleBody)
	}
}

func TestStopReportsFailures(t *testing.T) {
	m := newMessenger(t)

	h := &recordingHost{scope: "chat"}
	r := newRunnerForTest(h, nil)
	r.Style = plainStyle()
	r.Stop(context.Background(), "")
	if len(h.texts) != 1 {
		t.Fatalf("no-messenger = %+v", h.texts)
	}

	h = &recordingHost{scope: "chat", target: ""}
	r = newRunnerForTest(h, m)
	r.Style = plainStyle()
	r.Stop(context.Background(), "9")
	if len(h.texts) != 1 {
		t.Fatalf("resolve failure = %+v", h.texts)
	}

	h = &recordingHost{scope: "chat", target: "s1"}
	r = newRunnerForTest(h, &failingMessenger{mockMessenger: m, stopErr: errors.New("cannot stop")})
	r.Style = plainStyle()
	r.Stop(context.Background(), "")
	if len(h.texts) != 1 || !strings.Contains(h.texts[0], "cannot stop") {
		t.Fatalf("stop failure = %+v", h.texts)
	}
}

// --- New --------------------------------------------------------------------

func TestNewListsProjectsWithTheirPathsIntact(t *testing.T) {
	m := newMessenger(t)
	m.projects = []ProjectRef{{Index: 1, Path: "/srv/my_project", Exists: true}}
	h := &recordingHost{scope: "chat"}
	r := newRunnerForTest(h, m)
	r.Style = plainStyle()

	r.New(context.Background(), "")
	if len(h.sent) != 1 {
		t.Fatalf("replies = %d", len(h.sent))
	}
	if !strings.Contains(h.sent[0].body, "/srv/my_project") {
		t.Fatalf("project list = %q, want the path spelled out", h.sent[0].body)
	}
}

func TestNewCreatesTheSessionAndMovesTheTarget(t *testing.T) {
	m := newMessenger(t)
	h := &recordingHost{scope: "chat"}
	r := newRunnerForTest(h, m)
	r.Style = markdownStyle()

	r.New(context.Background(), "1")
	if len(h.remembered) != 1 || h.remembered[0] != "s9" {
		t.Fatalf("remembered = %v, want the new session", h.remembered)
	}
	if !strings.Contains(h.sent[0].body, "/proj/a") {
		t.Fatalf("create body = %q", h.sent[0].body)
	}
	if strings.Contains(h.sent[0].body, T("PushNewProjectMissingDir")) {
		t.Fatalf("an existing directory must not warn:\n%s", h.sent[0].body)
	}

	// A project whose directory is gone is created but flagged.
	h = &recordingHost{scope: "chat"}
	r = newRunnerForTest(h, m)
	r.Style = plainStyle()
	r.New(context.Background(), "/proj/missing")
	if !strings.Contains(h.sent[0].body, T("PushNewProjectMissingDir")) {
		t.Fatalf("missing-directory warning absent:\n%s", h.sent[0].body)
	}
}

func TestNewReportsFailures(t *testing.T) {
	m := newMessenger(t)

	h := &recordingHost{scope: "chat"}
	r := newRunnerForTest(h, nil)
	r.Style = plainStyle()
	r.New(context.Background(), "")
	if len(h.texts) != 1 {
		t.Fatalf("no-messenger = %+v", h.texts)
	}

	h = &recordingHost{scope: "chat"}
	r = newRunnerForTest(h, &failingMessenger{mockMessenger: m, projectErr: errors.New("boom")})
	r.Style = plainStyle()
	r.New(context.Background(), "")
	if len(h.texts) != 1 || h.texts[0] != T("PushNewListFailed") {
		t.Fatalf("list failure = %+v", h.texts)
	}

	h = &recordingHost{scope: "chat"}
	r = newRunnerForTest(h, m)
	r.Style = plainStyle()
	r.New(context.Background(), "99") // out of range
	if len(h.texts) != 1 {
		t.Fatalf("selector failure = %+v", h.texts)
	}

	h = &recordingHost{scope: "chat"}
	r = newRunnerForTest(h, &failingMessenger{mockMessenger: m, createErr: errors.New("cannot create")})
	r.Style = plainStyle()
	r.New(context.Background(), "1")
	if len(h.texts) != 1 || !strings.Contains(h.texts[0], "cannot create") {
		t.Fatalf("create failure = %+v", h.texts)
	}
	if len(h.remembered) != 0 {
		t.Fatalf("a failed create must not move the target, remembered %v", h.remembered)
	}
}

// --- Help / NoTarget --------------------------------------------------------

func TestHelpFoldsTheTitleWhenTheChannelWantsIt(t *testing.T) {
	h := &recordingHost{scope: "chat"}
	r := newRunnerForTest(h, newMessenger(t))
	r.Style = markdownStyle()
	r.Help(context.Background())
	if !strings.HasPrefix(h.sent[0].body, "### "+T("PushHelpTitle")) {
		t.Fatalf("help body = %q", h.sent[0].body)
	}

	h = &recordingHost{scope: "chat"}
	r = newRunnerForTest(h, newMessenger(t))
	r.Style = plainStyle()
	r.Help(context.Background())
	if strings.HasPrefix(h.sent[0].body, "### ") {
		t.Fatalf("plain channel must not fold a Markdown title in:\n%s", h.sent[0].body)
	}
}

func TestNoTargetUsesTheChannelShape(t *testing.T) {
	h := &recordingHost{scope: "chat"}
	r := newRunnerForTest(h, newMessenger(t))
	r.Style = markdownStyle()
	r.NoTarget(context.Background())
	if len(h.sent) != 1 || h.sent[0].title != T("PushNoSessionTitle") {
		t.Fatalf("titled no-target = %+v", h.sent)
	}

	h = &recordingHost{scope: "chat"}
	r = newRunnerForTest(h, newMessenger(t))
	r.Style = plainStyle()
	r.NoTarget(context.Background())
	if len(h.texts) != 1 || h.texts[0] != T("PushNoSessionSelected") {
		t.Fatalf("plain no-target = %+v", h.texts)
	}
}

// --- Model ------------------------------------------------------------------

func TestModelListsSelectsAndReports(t *testing.T) {
	m := newMessenger(t)
	h := &recordingHost{scope: "chat", target: "s1"}
	r := newRunnerForTest(h, m)
	r.Style = markdownStyle()

	// Bare: a numbered list with the current model marked.
	r.Model(context.Background(), "")
	body := h.sent[0].body
	if !strings.Contains(body, "1. Model One"+T("PushModelCurrentMark")) || !strings.Contains(body, "2. Model Two") {
		t.Fatalf("model list = %q", body)
	}

	// By row.
	h = &recordingHost{scope: "chat", target: "s1"}
	r = newRunnerForTest(h, m)
	r.Style = plainStyle()
	r.Model(context.Background(), "2")
	if len(m.setModelCalls) != 1 || m.setModelCalls[0] != "m2" {
		t.Fatalf("set calls = %v", m.setModelCalls)
	}

	// By label, case-insensitively.
	h = &recordingHost{scope: "chat", target: "s1"}
	r = newRunnerForTest(h, m)
	r.Style = plainStyle()
	r.Model(context.Background(), "model one")
	if m.setModelCalls[len(m.setModelCalls)-1] != "m1" {
		t.Fatalf("set calls = %v", m.setModelCalls)
	}

	// Unknown selector.
	h = &recordingHost{scope: "chat", target: "s1"}
	r = newRunnerForTest(h, m)
	r.Style = plainStyle()
	r.Model(context.Background(), "99")
	if len(h.texts) != 1 {
		t.Fatalf("unknown model = %+v", h.texts)
	}
}

func TestModelReportsEveryFailure(t *testing.T) {
	m := newMessenger(t)

	// A channel whose messenger cannot switch models.
	h := &recordingHost{scope: "chat", target: "s1"}
	r := newRunnerForTest(h, plainMessenger{SessionMessenger: m})
	r.Style = plainStyle()
	r.Model(context.Background(), "")
	if len(h.texts) != 1 {
		t.Fatalf("unsupported = %+v", h.texts)
	}

	// No target.
	h = &recordingHost{scope: "chat", target: ""}
	r = newRunnerForTest(h, m)
	r.Style = plainStyle()
	r.Model(context.Background(), "")
	if len(h.texts) != 1 || h.texts[0] != T("PushNoSessionSelected") {
		t.Fatalf("no target = %+v", h.texts)
	}

	// Unknown session.
	h = &recordingHost{scope: "chat", target: "nope"}
	r = newRunnerForTest(h, m)
	r.Style = plainStyle()
	r.Model(context.Background(), "")
	if len(h.texts) != 1 || h.texts[0] != T("PushNoSessionSelected") {
		t.Fatalf("unknown session = %+v", h.texts)
	}

	// List error.
	h = &recordingHost{scope: "chat", target: "s1"}
	r = newRunnerForTest(h, &failingMessenger{mockMessenger: m, modelsErr: errors.New("boom")})
	r.Style = plainStyle()
	r.Model(context.Background(), "")
	if len(h.texts) != 1 || h.texts[0] != T("PushModelListFailed") {
		t.Fatalf("list error = %+v", h.texts)
	}

	// No models.
	empty := &mockMessenger{sessions: []SessionInfo{{ID: "s1", Title: "T"}}, running: map[string]bool{}}
	h = &recordingHost{scope: "chat", target: "s1"}
	r = newRunnerForTest(h, empty)
	r.Style = plainStyle()
	r.Model(context.Background(), "")
	if len(h.texts) != 1 {
		t.Fatalf("no models = %+v", h.texts)
	}

	// Switch error.
	h = &recordingHost{scope: "chat", target: "s1"}
	r = newRunnerForTest(h, &failingMessenger{mockMessenger: m, setErr: errors.New("nope")})
	r.Style = plainStyle()
	r.Model(context.Background(), "1")
	if len(h.texts) != 1 || !strings.Contains(h.texts[0], "nope") {
		t.Fatalf("switch error = %+v", h.texts)
	}
}

func TestModelIndexAcceptsRowsIDsAndLabels(t *testing.T) {
	models := []ModelOption{{ID: "m1", Label: "One"}, {ID: "m2", Label: "Two"}}
	cases := map[string]int{
		"1":    0,
		"2":    1,
		"3":    -1,
		"0":    -1,
		"m2":   1,
		"TWO":  1,
		"nope": -1,
	}
	for selector, want := range cases {
		if got := modelIndex(models, selector); got != want {
			t.Errorf("modelIndex(%q) = %d, want %d", selector, got, want)
		}
	}
}

// --- dispatch ---------------------------------------------------------------

// TestHandleDispatchesEveryRoute pins the dispatch table itself: each route
// kind must reach its own handler and produce that handler's reply. The
// handlers' detailed behaviour lives in the per-command tests above; here a
// wrong or missing case in Handle shows up as a missing distinct title/body.
// RouteSetModel shares Model with RouteListModels and is the only route that
// mutates state (SetModel instead of replying).
func TestHandleDispatchesEveryRoute(t *testing.T) {
	makeMessenger := func() *mockMessenger {
		m := newMessenger(t)
		m.lastReply, m.lastReplyOK = "the-last-reply", true
		return m
	}
	routes := []struct {
		name  string
		route Route
		check func(t *testing.T, h *recordingHost, m *mockMessenger)
	}{
		{"list", Route{Kind: RouteListSessions}, func(t *testing.T, h *recordingHost, _ *mockMessenger) {
			require.Len(t, h.sent, 1)
			assert.Equal(t, T("PushSessionListTitle"), h.sent[0].title)
			assert.Contains(t, h.sent[0].body, "1. a：First")
		}},
		{"show", Route{Kind: RouteShowLastReply}, func(t *testing.T, h *recordingHost, _ *mockMessenger) {
			require.Len(t, h.sent, 1)
			assert.Equal(t, T("PushShowTitle"), h.sent[0].title)
			assert.Contains(t, h.sent[0].body, "the-last-reply")
		}},
		{"stop", Route{Kind: RouteStopSession}, func(t *testing.T, h *recordingHost, _ *mockMessenger) {
			require.Len(t, h.sent, 1)
			assert.Equal(t, T("PushStoppedTitle"), h.sent[0].title)
		}},
		{"new", Route{Kind: RouteNewSession}, func(t *testing.T, h *recordingHost, _ *mockMessenger) {
			require.Len(t, h.sent, 1)
			assert.Equal(t, T("PushNewTitle"), h.sent[0].title)
		}},
		{"help", Route{Kind: RouteHelp}, func(t *testing.T, h *recordingHost, _ *mockMessenger) {
			require.Len(t, h.sent, 1)
			assert.Equal(t, T("PushHelpTitle"), h.sent[0].title)
			assert.Contains(t, h.sent[0].body, HelpText())
		}},
		{"status", Route{Kind: RouteStatus}, func(t *testing.T, h *recordingHost, _ *mockMessenger) {
			require.Len(t, h.sent, 1)
			assert.Equal(t, T("PushStatusTitle"), h.sent[0].title)
			assert.Contains(t, h.sent[0].body, "First")
		}},
		{"list models", Route{Kind: RouteListModels}, func(t *testing.T, h *recordingHost, m *mockMessenger) {
			require.Len(t, h.sent, 1)
			assert.Contains(t, h.sent[0].title, "First")
			assert.Contains(t, h.sent[0].body, "1. Model One")
			assert.Empty(t, m.setModelCalls, "listing models must not select one")
		}},
		{"set model", Route{Kind: RouteSetModel, Arg: "m2"}, func(t *testing.T, h *recordingHost, m *mockMessenger) {
			assert.Equal(t, []string{"m2"}, m.setModelCalls)
			assert.NotEmpty(t, h.sent, "setting a model must still confirm")
		}},
		{"no target", Route{Kind: RouteNoTarget}, func(t *testing.T, h *recordingHost, _ *mockMessenger) {
			// markdownStyle has NoTargetTitleKey set, so the hint is a titled Send.
			require.Len(t, h.sent, 1)
			assert.Equal(t, T("PushNoSessionTitle"), h.sent[0].title)
			assert.Equal(t, T("PushNoSessionSelected"), h.sent[0].body)
		}},
	}
	for _, c := range routes {
		t.Run(c.name, func(t *testing.T) {
			m := makeMessenger()
			h := &recordingHost{scope: "chat", target: "s1"}
			r := newRunnerForTest(h, m)
			r.Style = markdownStyle()
			r.Handle(context.Background(), c.route)
			c.check(t, h, m)
		})
	}
}
