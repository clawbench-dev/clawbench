package dingtalk

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/push/common"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"
)

// commandHarness drives one inbound slash command through the real router and
// captures the webhook reply body.
func commandHarness(t *testing.T, mgr *Manager, text string) *string {
	return commandHarnessWith(t, mgr, text, nil)
}

// commandHarnessGroup drives a command from a group member. Qoder's queued
// state depends on WHO owns the current card, so the test needs the real group
// scope rather than the single-chat default.
func commandHarnessGroup(t *testing.T, mgr *Manager, text, staffID, convID string) *string {
	return commandHarnessWith(t, mgr, text, func(data *chatbot.BotCallbackDataModel) {
		data.ConversationType = "2"
		data.IsInAtList = true
		data.SenderStaffId = staffID
		data.ConversationId = convID
	})
}

func commandHarnessWith(t *testing.T, mgr *Manager, text string, mutate func(*chatbot.BotCallbackDataModel)) *string {
	t.Helper()
	var mu sync.Mutex
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		body = string(raw)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	data := &chatbot.BotCallbackDataModel{
		ConversationType: "1",
		SenderStaffId:    "staff1",
		SenderNick:       "Nick",
		ConversationId:   "conv1",
		SessionWebhook:   srv.URL,
		Text:             chatbot.BotCallbackDataTextModel{Content: text},
	}
	if mutate != nil {
		mutate(data)
	}
	if _, err := mgr.onChatBotMessage(context.Background(), data); err != nil {
		t.Fatalf("onChatBotMessage: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	return &body
}

// replyText flattens a webhook reply into one searchable string. The SDK's
// plain-text reply nests the body under text.content and its markdown reply
// under markdown.text, so both shapes are unwrapped.
func replyText(t *testing.T, body string) string {
	t.Helper()
	if body == "" {
		t.Fatal("no webhook reply captured")
	}
	var payload struct {
		Text struct {
			Content string `json:"content"`
		} `json:"text"`
		Markdown struct {
			Title string `json:"title"`
			Text  string `json:"text"`
		} `json:"markdown"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatalf("decode reply: %v (%s)", err, body)
	}
	if payload.Text.Content != "" {
		return payload.Text.Content
	}
	return payload.Markdown.Title + "\n" + payload.Markdown.Text
}

func TestStatusCommand_ReportsStickySessionState(t *testing.T) {
	origDB, origMessenger := db, sessionMessenger
	defer func() { db, sessionMessenger = origDB, origMessenger }()

	sticky := "aaaa1111-2222-3333-4444-555566667777"
	db = &mockDBWithCallback{
		upsertFn:  func(_, _, _, _ string) error { return nil },
		getLastFn: func(string) (string, error) { return sticky, nil },
	}
	sessionMessenger = &mockSessionMessenger{
		allSessions:     []common.SessionInfo{{ID: sticky, Title: "跑测试"}},
		runningSessions: []common.SessionInfo{{ID: sticky}},
	}

	body := commandHarness(t, &Manager{}, "/status")
	got := replyText(t, *body)
	if !strings.Contains(got, common.T("PushStatusRunning")) {
		t.Errorf("running session must report 正在处理, got %q", got)
	}
	if !strings.Contains(got, common.ShortSessionID(sticky)) {
		t.Errorf("reply must name the session short id, got %q", got)
	}
}

func TestStatusCommand_WithoutTargetGivesHint(t *testing.T) {
	origDB, origMessenger := db, sessionMessenger
	defer func() { db, sessionMessenger = origDB, origMessenger }()

	db = &mockDBWithCallback{
		upsertFn:  func(_, _, _, _ string) error { return nil },
		getLastFn: func(string) (string, error) { return "", nil },
	}
	sessionMessenger = &mockSessionMessenger{}

	body := commandHarness(t, &Manager{}, "/status")
	if got := replyText(t, *body); !strings.Contains(got, common.T("PushNoSessionSelected")) {
		t.Errorf("bare /status with no target must give the /ls hint, got %q", got)
	}
}

// Qoder's /pending re-renders the current card instead of listing requests
// (channel.mjs:72183). A single-question card must therefore show the question
// itself and must NOT carry the count line or the list heading.
func TestPendingCommand_ReRendersCurrentQuestion(t *testing.T) {
	origDB, origMessenger := db, sessionMessenger
	defer func() { db, sessionMessenger = origDB, origMessenger }()

	db = &mockDBWithCallback{upsertFn: func(_, _, _, _ string) error { return nil }}
	sessionMessenger = &mockSessionMessenger{}

	registerPendingAsk(&pendingAsk{
		SessionID:    "bbbb1111-2222-3333-4444-555566667777",
		SessionTitle: "问题会话",
		UserID:       "staff1",
		Questions:    []model.AskQuestionCard{{Question: "选哪个", Options: []model.AskQuestionOption{{Label: "A"}}}},
	})
	t.Cleanup(func() { removePendingAsk(&pendingAsk{UserID: "staff1"}) })

	body := commandHarness(t, &Manager{}, "/pending")
	got := replyText(t, *body)
	for _, want := range []string{"问题会话", "选哪个", "A"} {
		if !strings.Contains(got, want) {
			t.Errorf("pending must re-render the current question (want %q), got %q", want, got)
		}
	}
	if strings.Contains(got, common.T("PushPendingAskLine", map[string]any{
		"Label": "问题会话", "Count": 1,
	})) || strings.Contains(got, common.T("PushPendingTitle")) {
		t.Errorf("a single question must not get the list heading or the count line, got %q", got)
	}
}

// Only a multi-question card gets the count line: Qoder's interactionText adds
// interactionProgress (current/total) only then (channel.mjs:48318).
func TestPendingCommand_MultiQuestionKeepsCountLine(t *testing.T) {
	origDB, origMessenger := db, sessionMessenger
	defer func() { db, sessionMessenger = origDB, origMessenger }()

	db = &mockDBWithCallback{upsertFn: func(_, _, _, _ string) error { return nil }}
	sessionMessenger = &mockSessionMessenger{}

	registerPendingAsk(&pendingAsk{
		SessionID:    "bbbb1111-2222-3333-4444-555566667777",
		SessionTitle: "问题会话",
		UserID:       "staff1",
		Questions: []model.AskQuestionCard{
			{Question: "第一题", Options: []model.AskQuestionOption{{Label: "A"}}},
			{Question: "第二题", Options: []model.AskQuestionOption{{Label: "B"}}},
		},
	})
	t.Cleanup(func() { removePendingAsk(&pendingAsk{UserID: "staff1"}) })

	body := commandHarness(t, &Manager{}, "/pending")
	got := replyText(t, *body)
	want := common.T("PushPendingAskLine", map[string]any{"Label": "问题会话", "Count": 2})
	if !strings.Contains(got, want) {
		t.Errorf("a multi-question card must carry the count/progress line %q, got %q", want, got)
	}
}

// /pending must bypass the text-answer claim (Qoder's capture() excludes the
// command): routing it must leave the live question pending for a real answer.
func TestPendingCommand_BypassesTextAnswerClaim(t *testing.T) {
	origDB, origMessenger := db, sessionMessenger
	defer func() { db, sessionMessenger = origDB, origMessenger }()

	db = &mockDBWithCallback{upsertFn: func(_, _, _, _ string) error { return nil }}
	sessionMessenger = &mockSessionMessenger{}

	ask := &pendingAsk{
		SessionID:    "bbbb1111-2222-3333-4444-555566667777",
		SessionTitle: "问题会话",
		UserID:       "staff1",
		Questions:    []model.AskQuestionCard{{Question: "选哪个", Options: []model.AskQuestionOption{{Label: "A"}}}},
	}
	registerPendingAsk(ask)
	t.Cleanup(func() { removePendingAsk(&pendingAsk{UserID: "staff1"}) })

	body := commandHarness(t, &Manager{}, "/pending")
	if pendingAskForUser("staff1") == nil {
		t.Error("/pending must not consume the pending question as a text answer")
	}
	got := replyText(t, *body)
	if !strings.Contains(got, "选哪个") {
		t.Errorf("the command must still report the live question, got %q", got)
	}
}

// interactionQueued (channel.mjs:72181): a group card registered under the
// member whose turn is running must not be offered to a different member.
func TestPendingCommand_OwnedByOtherInGroupReportsQueued(t *testing.T) {
	origDB, origMessenger := db, sessionMessenger
	defer func() { db, sessionMessenger = origDB, origMessenger }()

	db = &mockDBWithCallback{upsertFn: func(_, _, _, _ string) error { return nil }}
	sessionMessenger = &mockSessionMessenger{}

	registerPendingAsk(&pendingAsk{
		OutTrackID:   "ask-queued-1",
		SessionID:    "bbbb1111-2222-3333-4444-555566667777",
		SessionTitle: "问题会话",
		UserID:       "staff1",
		Target:       chatScope{staffID: "staff1", conversationID: "conv1"},
		Questions:    []model.AskQuestionCard{{Question: "选哪个", Options: []model.AskQuestionOption{{Label: "A"}}}},
	})
	t.Cleanup(func() { removePendingAsk(&pendingAsk{OutTrackID: "ask-queued-1", UserID: "staff1"}) })

	body := commandHarnessGroup(t, &Manager{}, "/pending", "staff2", "conv1")
	got := replyText(t, *body)
	want := common.T("PushInteractionQueued")
	if !strings.Contains(got, want) {
		t.Errorf("another member's card must report queued %q, got %q", want, got)
	}
	if strings.Contains(got, "选哪个") {
		t.Errorf("another member must not see the answerable question, got %q", got)
	}
}

// A card with no owner belongs to the whole group, so any member may re-render
// it with /pending rather than being told someone else owns it.
func TestPendingCommand_UnownedGroupCardIsReRendered(t *testing.T) {
	origDB, origMessenger := db, sessionMessenger
	defer func() { db, sessionMessenger = origDB, origMessenger }()

	db = &mockDBWithCallback{upsertFn: func(_, _, _, _ string) error { return nil }}
	sessionMessenger = &mockSessionMessenger{}

	registerPendingAsk(&pendingAsk{
		OutTrackID:   "ask-shared-1",
		SessionID:    "bbbb1111-2222-3333-4444-555566667777",
		SessionTitle: "问题会话",
		Target:       chatScope{conversationID: "conv1"},
		Questions:    []model.AskQuestionCard{{Question: "选哪个", Options: []model.AskQuestionOption{{Label: "A"}}}},
	})
	t.Cleanup(func() { removePendingAsk(&pendingAsk{OutTrackID: "ask-shared-1"}) })

	body := commandHarnessGroup(t, &Manager{}, "/pending", "staff2", "conv1")
	got := replyText(t, *body)
	if !strings.Contains(got, "选哪个") {
		t.Errorf("a shared group card must be re-rendered to any member, got %q", got)
	}
}

// An approval card is owned by approval.go, not by the ask re-render path.
// A still-live one is named in /pending so the user knows where to click.
func TestPendingCommand_ListsLiveApproval(t *testing.T) {
	origDB, origMessenger := db, sessionMessenger
	defer func() { db, sessionMessenger = origDB, origMessenger }()

	db = &mockDBWithCallback{upsertFn: func(_, _, _, _ string) error { return nil }}
	sessionMessenger = &mockSessionMessenger{}

	approvals.register(&pendingApproval{
		OutTrackID:   "approval-pending-1",
		SessionID:    "cccc1111-2222-3333-4444-555566667777",
		SessionTitle: "审批会话",
		UserID:       "staff1",
		ToolName:     "Bash",
		Created:      time.Now(),
	})
	t.Cleanup(func() { approvals.resolve("approval-pending-1", nil) })

	body := commandHarness(t, &Manager{}, "/pending")
	got := replyText(t, *body)
	want := common.T("PushPendingApprovalLine", map[string]any{"Label": "审批会话", "Tool": "Bash"})
	if !strings.Contains(got, want) {
		t.Errorf("a live approval must be named in /pending (%q), got %q", want, got)
	}
}

func TestPendingCommand_Empty(t *testing.T) {
	origDB, origMessenger := db, sessionMessenger
	defer func() { db, sessionMessenger = origDB, origMessenger }()

	db = &mockDBWithCallback{upsertFn: func(_, _, _, _ string) error { return nil }}
	sessionMessenger = &mockSessionMessenger{}

	body := commandHarness(t, &Manager{}, "/pending")
	if got := replyText(t, *body); !strings.Contains(got, common.T("PushPendingEmpty")) {
		t.Errorf("no pending requests must say so, got %q", got)
	}
}

func TestBindCommand_LimitAndCachedIndex(t *testing.T) {
	origDB, origMessenger := db, sessionMessenger
	defer func() { db, sessionMessenger = origDB, origMessenger }()

	var bound string
	db = &mockDBWithCallback{
		upsertFn:   func(_, _, _, _ string) error { return nil },
		setBoundFn: func(_, sessionID string) error { bound = sessionID; return nil },
	}
	recent := []common.SessionInfo{
		{ID: "11111111-a", Title: "一"},
		{ID: "22222222-b", Title: "二"},
		{ID: "33333333-c", Title: "三"},
	}
	sessionMessenger = &mockSessionMessenger{allSessions: recent}
	mgr := &Manager{}

	// "/bind --limit 2" shows exactly two entries.
	body := commandHarness(t, mgr, "/bind --limit 2")
	got := replyText(t, *body)
	if !strings.Contains(got, "一") || !strings.Contains(got, "二") || strings.Contains(got, "三") {
		t.Errorf("/bind --limit 2 must show two entries, got %q", got)
	}

	// A later "/bind 3" must be refused: the cached list only showed two, and
	// an index the user never saw must not silently pin a session.
	body = commandHarness(t, mgr, "/bind 3")
	want := common.T("PushBindOutOfRange", map[string]any{common.TemplateCount: 2})
	if got := replyText(t, *body); !strings.Contains(got, want) {
		t.Errorf("index beyond the shown list must be refused, got %q want %q", got, want)
	}

	body = commandHarness(t, mgr, "/bind 2")
	if bound != "22222222-b" {
		t.Errorf("bind 2 pinned %q, want 22222222-b (reply %q)", bound, replyText(t, *body))
	}
}

func modelTestSetup(t *testing.T, sticky string) *mockSessionMessenger {
	t.Helper()
	origDB, origMessenger := db, sessionMessenger
	t.Cleanup(func() { db, sessionMessenger = origDB, origMessenger })
	db = &mockDBWithCallback{
		upsertFn:  func(_, _, _, _ string) error { return nil },
		getLastFn: func(string) (string, error) { return sticky, nil },
	}
	msg := &mockSessionMessenger{
		allSessions:  []common.SessionInfo{{ID: sticky, Title: "跑测试"}},
		currentModel: "gpt-x",
		models: []common.ModelOption{
			{ID: "gpt-x", Label: "GPT X"},
			{ID: "gpt-y", Label: "GPT Y"},
		},
	}
	sessionMessenger = msg
	return msg
}

func TestModelCommand_ListsModelsWithCurrentMarked(t *testing.T) {
	const sticky = "aaaa1111-2222-3333-4444-555566667777"
	modelTestSetup(t, sticky)

	body := commandHarness(t, &Manager{}, "/model")
	got := replyText(t, *body)
	for _, want := range []string{"GPT X", "GPT Y", common.T("PushModelCurrentMark")} {
		if !strings.Contains(got, want) {
			t.Errorf("model list missing %q, got %q", want, got)
		}
	}
	if !strings.Contains(got, common.T("PushModelSelectHint")) {
		t.Errorf("the list must say how to switch, got %q", got)
	}
}

// Both spellings Qoder accepts: the number from the list the user just read, or
// the model name itself.
func TestModelCommand_SelectsByIndexAndName(t *testing.T) {
	const sticky = "aaaa1111-2222-3333-4444-555566667777"
	for _, tc := range []struct{ command, want string }{
		{"/model 2", "gpt-y"},
		{"/model GPT Y", "gpt-y"},
		{"/model gpt-y", "gpt-y"},
	} {
		msg := modelTestSetup(t, sticky)
		body := commandHarness(t, &Manager{}, tc.command)
		if msg.modelSet != tc.want {
			t.Errorf("%s switched to %q, want %q (reply %q)", tc.command, msg.modelSet, tc.want, replyText(t, *body))
		}
		if got := replyText(t, *body); !strings.Contains(got, "GPT Y") {
			t.Errorf("%s reply must name the chosen model, got %q", tc.command, got)
		}
	}
}

func TestModelCommand_RejectsUnknownSelector(t *testing.T) {
	const sticky = "aaaa1111-2222-3333-4444-555566667777"
	msg := modelTestSetup(t, sticky)

	body := commandHarness(t, &Manager{}, "/model 9")
	got := replyText(t, *body)
	if !strings.Contains(got, common.T("PushModelUnknown", map[string]any{
		common.TemplateCount: 2, common.TemplateValue: "9"})) {
		t.Errorf("an out-of-range pick must name the valid range, got %q", got)
	}
	if msg.modelSet != "" {
		t.Errorf("a rejected selector must not switch anything, got %q", msg.modelSet)
	}
}

// A messenger without the optional model capability (another channel's adapter,
// or an agent that cannot switch) gets an explicit refusal instead of silence.
func TestModelCommand_WithoutCapabilityRefuses(t *testing.T) {
	const sticky = "aaaa1111-2222-3333-4444-555566667777"
	origDB, origMessenger := db, sessionMessenger
	defer func() { db, sessionMessenger = origDB, origMessenger }()
	db = &mockDBWithCallback{
		upsertFn:  func(_, _, _, _ string) error { return nil },
		getLastFn: func(string) (string, error) { return sticky, nil },
	}
	sessionMessenger = &mockSessionMessengerWithErr{}

	body := commandHarness(t, &Manager{}, "/model")
	if got := replyText(t, *body); !strings.Contains(got, common.SessionModelCommand) {
		t.Errorf("the refusal must name the command, got %q", got)
	}
}

// "/workspace" is Qoder's word for where the next conversation runs. ClawBench
// has no workspace entity — a project is the same thing — so it opens the
// project list like "/new", and names itself in the reply.
func TestWorkspaceCommand_IsTheProjectList(t *testing.T) {
	origDB, origMessenger := db, sessionMessenger
	defer func() { db, sessionMessenger = origDB, origMessenger }()
	db = &mockDBWithCallback{upsertFn: func(_, _, _, _ string) error { return nil }}
	sessionMessenger = &mockSessionMessenger{
		projects: []common.ProjectRef{{Index: 1, Path: "/srv/app", Exists: true}},
	}

	body := commandHarness(t, &Manager{}, "/workspace")
	if got := replyText(t, *body); !strings.Contains(got, "/srv/app") {
		t.Errorf("/workspace must list projects like /new, got %q", got)
	}
}

// Qoder's help closes with an answer hint and a group-mention note
// (channel.mjs:48230-48232). ClawBench has no /answer command — answering is
// done by typing the option into the chat — so the help must say that, not
// advertise a command the router would refuse.
func TestHelpCommand_AppendsQoderHintsWithoutFakeAnswer(t *testing.T) {
	origDB := db
	db = nil
	defer func() { db = origDB }()

	body := commandHarness(t, &Manager{}, "/help")
	got := replyText(t, *body)
	for _, want := range []string{
		"/ls", "/help", common.T("PushHelpAnswer"), common.T("PushHelpGroupMention"),
	} {
		if !strings.Contains(got, want) {
			t.Errorf("help reply must contain %q, got %q", want, got)
		}
	}
	if strings.Contains(got, "/answer") {
		t.Errorf("help must not advertise a /answer command, got %q", got)
	}
}

func TestStatusCommand_IdleReportsIdleState(t *testing.T) {
	origDB, origMessenger := db, sessionMessenger
	defer func() { db, sessionMessenger = origDB, origMessenger }()

	sticky := "aaaa1111-2222-3333-4444-555566667777"
	db = &mockDBWithCallback{
		upsertFn:  func(_, _, _, _ string) error { return nil },
		getLastFn: func(string) (string, error) { return sticky, nil },
	}
	sessionMessenger = &mockSessionMessenger{allSessions: []common.SessionInfo{{ID: sticky, Title: "空闲会话"}}}

	body := commandHarness(t, &Manager{}, "/status")
	got := replyText(t, *body)
	if !strings.Contains(got, common.T("PushStatusIdle")) {
		t.Errorf("idle session must report idle, got %q", got)
	}
	if !strings.Contains(got, "空闲会话") {
		t.Errorf("status must name the current session title, got %q", got)
	}
}
