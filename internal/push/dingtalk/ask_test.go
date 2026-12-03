package dingtalk

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/push/common"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/card"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"
)

func clearAskStore() {
	askStore.Lock()
	askStore.byTrack = map[string]*pendingAsk{}
	askStore.byUser = map[string]*pendingAsk{}
	askStore.submitted = map[string]askSubmission{}
	askStore.Unlock()
}

func resetAskStore(t *testing.T) {
	t.Helper()
	clearAskStore()
	// The turn origin is process-global too; an earlier test's answering chat
	// would otherwise become an extra push target here.
	clearTurnOrigins()
	t.Cleanup(clearAskStore)
	t.Cleanup(clearTurnOrigins)
}

func clearTurnOrigins() {
	turnOrigins.Range(func(key, _ any) bool {
		turnOrigins.Delete(key)
		return true
	})
}

func sampleAskQuestions() []model.AskQuestionCard {
	return []model.AskQuestionCard{
		{
			Header:   "方案",
			Question: "用哪个方案？",
			Options: []model.AskQuestionOption{
				{Label: "A", Description: "快"},
				{Label: "B", Description: "稳"},
			},
		},
		{
			Header:      "范围",
			Question:    "包含哪些？",
			MultiSelect: true,
			Options: []model.AskQuestionOption{
				{Label: "前端"},
				{Label: "后端"},
				{Label: "文档"},
			},
		},
	}
}

func TestFormatCardAnswer_FormJSON(t *testing.T) {
	resetAskStore(t)
	got := formatCardAnswer(sampleAskQuestions(), map[string]any{
		"form_data": `{"q0":"1","q1":["0","2"]}`,
	})
	want := "- B\n\n- 前端\n- 文档"
	if got != want {
		t.Fatalf("formatCardAnswer = %q, want %q", got, want)
	}
}

func TestFormatCardAnswer_MapValue(t *testing.T) {
	resetAskStore(t)
	got := formatCardAnswer(sampleAskQuestions()[:1], map[string]any{
		"form_data": map[string]any{
			"q0": map[string]any{"value": "0"},
		},
	})
	if got != "- A" {
		t.Fatalf("formatCardAnswer = %q, want - A", got)
	}
}

func TestFormatCardAnswer_RequiresSelection(t *testing.T) {
	resetAskStore(t)
	if got := formatCardAnswer(sampleAskQuestions(), map[string]any{}); got != "" {
		t.Fatalf("empty form must produce no answer, got %q", got)
	}
}

func TestFormatTextAnswer(t *testing.T) {
	qs := sampleAskQuestions()[:1]
	tests := []struct {
		in   string
		want string
	}{
		{"2", "- B"},
		{"1", "- A"},
		{"A", "- A"},
		{"用 C", "用 C"},
	}
	for _, tt := range tests {
		if got := formatTextAnswer(qs, tt.in); got != tt.want {
			t.Errorf("formatTextAnswer(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestMatchOptionNumericBases(t *testing.T) {
	q := sampleAskQuestions()[0]
	if label, ok := matchOption(q, "1", false); !ok || label != "B" {
		t.Fatalf("card value 1 must be the second option, got %q ok=%v", label, ok)
	}
	if label, ok := matchOption(q, "1", true); !ok || label != "A" {
		t.Fatalf("text answer 1 must be the first option, got %q ok=%v", label, ok)
	}
	if _, ok := matchOption(q, "0", true); ok {
		t.Fatal("text answers are 1-based; 0 must not match")
	}
}

func TestShouldConsumeAsTextAnswer(t *testing.T) {
	fallback := &pendingAsk{SessionID: "s1", UserID: "u1"}
	card := &pendingAsk{OutTrackID: "track-1", SessionID: "s1", UserID: "u1"}
	asked := &pendingAsk{OutTrackID: "track-2", SessionID: "s1", UserID: "u1",
		Questions: sampleAskQuestions()[:1]}
	tests := []struct {
		name    string
		pending *pendingAsk
		text    string
		want    bool
	}{
		{"text fallback", fallback, "1", true},
		{"card does not swallow chat", card, "帮我看下日志", false},
		// A card accepts only an exact option reply, the way Qoder invites
		// 「回复序号或选项文字」 without eating the next instruction.
		{"card accepts an option number", asked, "2", true},
		{"card accepts an option label", asked, "A", true},
		// A numbered reply outside the option range is consumed only so the
		// bot can answer interactionSyntax; it is never submitted as an answer.
		{"card consumes a malformed number for a syntax hint", asked, "7", true},
		{"card rejects free text", asked, "换个思路重来", false},
		{"command stays command", fallback, "/stop", false},
		{"explicit target stays target", fallback, "@abc12345 继续", false},
		{"empty", nil, "1", false},
	}
	for _, tt := range tests {
		if got := shouldConsumeAsTextAnswer(tt.pending, tt.text); got != tt.want {
			t.Errorf("%s: shouldConsumeAsTextAnswer = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestUnambiguousAskAnswer(t *testing.T) {
	single := sampleAskQuestions()[:1]
	multi := sampleAskQuestions()
	if got := unambiguousAskAnswer(single, "1"); got != "- A" {
		t.Errorf("number reply = %q", got)
	}
	// Multi-select accepts a comma list, and every part must be an option.
	if got := unambiguousAskAnswer(multi, "2\n前端，文档"); got != "- B\n- 前端\n- 文档" {
		t.Errorf("multi-question answer = %q", got)
	}
	if got := unambiguousAskAnswer(multi, "2"); got != "" {
		t.Errorf("one line per question is required, got %q", got)
	}
	if got := unambiguousAskAnswer(multi, "2\n前端，随便"); got != "" {
		t.Errorf("an unmatched choice must void the answer, got %q", got)
	}
	if got := unambiguousAskAnswer(nil, "1"); got != "" {
		t.Errorf("no questions = no answer, got %q", got)
	}
}

// A card answered by typing must reach the session, lock the card, and be
// recorded so a retried button callback cannot submit the answer twice.
func TestTextAnswerOnCardSubmitsAndLocksCard(t *testing.T) {
	resetAskStore(t)
	stub := withCardStub(t)
	startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s", AiCardTemplateID: "ai-tpl"})
	origMessenger := sessionMessenger
	defer func() { sessionMessenger = origMessenger }()

	var sent string
	sessionMessenger = &mockSessionMessenger{
		SendMessageFn: func(sid, msg string, _ []model.FileEntry) error {
			if sid != "s1" {
				t.Errorf("answer went to session %q", sid)
			}
			sent = msg
			return nil
		},
	}

	const track = "clawbench-ask-lock"
	p := &pendingAsk{OutTrackID: track, SessionID: "s1", UserID: "u1",
		Questions: sampleAskQuestions()[:1], Public: true}
	registerPendingAsk(p)

	mgr := GetManager()
	data := &chatbot.BotCallbackDataModel{
		SessionWebhook: "https://example.invalid/webhook",
		MsgId:          "m1",
	}
	mgr.handleTextAnswer(context.Background(), data, chatScope{staffID: "u1"}, p, "2")

	if sent != "- B" {
		t.Fatalf("session received %q, want the option bullet", sent)
	}
	if pendingAskForUser("u1") != nil {
		t.Error("the answered question must leave the registry")
	}
	if _, ok := submittedAnswer(track); !ok {
		t.Error("the submission must be recorded for the callback replay path")
	}

	var locked map[string]any
	for _, upd := range stub.snapshotUpdates() {
		if upd["outTrackId"] == track {
			cd, _ := upd["cardData"].(map[string]any)
			locked, _ = cd["cardParamMap"].(map[string]any)
		}
	}
	if locked == nil {
		t.Fatal("the typed answer must also update the card the button path would have updated")
	}
	if locked["card_status"] != "submitted" {
		t.Errorf("card should show the submitted state, got %v", locked["card_status"])
	}
}

func TestConsumeAskPushSuppression_Once(t *testing.T) {
	resetAskStore(t)
	registerPendingAsk(&pendingAsk{SessionID: "s1", UserID: "u1", Questions: sampleAskQuestions()[:1]})
	if !consumeAskPushSuppression("s1") {
		t.Fatal("first completion push must be suppressed")
	}
	if consumeAskPushSuppression("s1") {
		t.Fatal("only the immediate completion push is suppressed")
	}
}

func TestConsumeAskPushSuppression_OtherSession(t *testing.T) {
	resetAskStore(t)
	registerPendingAsk(&pendingAsk{SessionID: "s1", UserID: "u1"})
	if consumeAskPushSuppression("s2") {
		t.Fatal("a different session must not be suppressed")
	}
}

func TestPendingAskExpiry(t *testing.T) {
	resetAskStore(t)
	registerPendingAsk(&pendingAsk{SessionID: "s1", UserID: "u1", Created: time.Now().Add(-askPendingTTL - time.Minute)})
	if p := pendingAskForUser("u1"); p != nil {
		t.Fatal("an expired question must not consume the next message")
	}
}

func TestRemovePendingAskKeepsNewerCard(t *testing.T) {
	resetAskStore(t)
	old := &pendingAsk{OutTrackID: "track-old", SessionID: "s1", UserID: "u1"}
	newer := &pendingAsk{OutTrackID: "track-new", SessionID: "s1", UserID: "u1"}
	registerPendingAsk(old)
	registerPendingAsk(newer)

	removePendingAsk(old)
	if p := pendingAskForUser("u1"); p == nil || p.OutTrackID != "track-new" {
		t.Fatalf("newer card must survive, got %+v", p)
	}
}

func TestCardFormJSON(t *testing.T) {
	var form struct {
		Fields []struct {
			Name     string `json:"name"`
			Type     string `json:"type"`
			Required bool   `json:"required"`
			Options  []struct {
				Value string `json:"value"`
				Text  string `json:"text"`
			} `json:"options"`
		} `json:"fields"`
	}
	if err := json.Unmarshal([]byte(cardFormJSON(sampleAskQuestions())), &form); err != nil {
		t.Fatalf("form JSON must decode: %v", err)
	}
	if len(form.Fields) != 2 {
		t.Fatalf("fields = %d, want 2", len(form.Fields))
	}
	if form.Fields[0].Name != "q0" || form.Fields[0].Type != "SELECT" || !form.Fields[0].Required {
		t.Fatalf("unexpected first field: %+v", form.Fields[0])
	}
	if form.Fields[1].Type != "MULTI_SELECT" {
		t.Fatalf("multi-select field type = %q", form.Fields[1].Type)
	}
	if len(form.Fields[0].Options) != 2 || form.Fields[0].Options[1].Value != "1" {
		t.Fatalf("unexpected options: %+v", form.Fields[0].Options)
	}
}

func TestAskFallbackMarkdown(t *testing.T) {
	got := askFallbackMarkdown("ClawBench | demo", sampleAskQuestions()[:1])
	for _, want := range []string{"ClawBench | demo", "用哪个方案？", "1. A — 快", "2. B — 稳"} {
		if !strings.Contains(got, want) {
			t.Errorf("fallback markdown missing %q:\n%s", want, got)
		}
	}
}

func TestAskCardParams_Submitted(t *testing.T) {
	params := askCardParams("ClawBench | demo", `{"fields":[]}`, sampleAskQuestions()[:1], "submitted", "- A")
	if params["submitted"] != "true" || params["answer"] != "- A" || params["form_status"] != "submitted" {
		t.Fatalf("unexpected submitted params: %+v", params)
	}
}

func TestPushAskQuestion_CardUsesStreamCallback(t *testing.T) {
	resetAskStore(t)
	defer setupPushMode("dingtalk")()

	origDB, origChecker, origURL := db, clientChecker, dingtalkCardCreateURL
	defer func() {
		db, clientChecker, dingtalkCardCreateURL = origDB, origChecker, origURL
		SetManager(nil)
	}()
	db = &mockDBWithCallback{
		getFn: func() ([]common.SubscriberInfo, error) {
			return []common.SubscriberInfo{{UserID: "user1"}}, nil
		},
		getForSessionFn: func(string) ([]common.SubscriberInfo, error) {
			return []common.SubscriberInfo{{UserID: "user1"}}, nil
		},
	}
	clientChecker = nil

	var got map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
		_, _ = w.Write(createReceipt(got))
	}))
	defer server.Close()
	dingtalkCardCreateURL = server.URL

	mgr := NewManager(&model.DingTalkConfig{
		AppKey: "key", AppSecret: "secret",
		DisplayName: "Qoder", CardTemplateID: "tmpl-1",
	})
	mgr.started = true
	mgr.cachedToken = "test-token"
	mgr.cachedExp = time.Now().Add(time.Hour)
	mgr.httpClient = server.Client()
	SetManager(mgr)

	if !PushAskQuestion("s1", "clusterEnv", sampleAskQuestions()[:1]) {
		t.Fatal("expected the card to be delivered")
	}
	if got["callbackType"] != "STREAM" {
		t.Errorf("callbackType = %v, want STREAM", got["callbackType"])
	}
	if got["openSpaceId"] != "dtv1.card//IM_ROBOT.user1" {
		t.Errorf("openSpaceId = %v", got["openSpaceId"])
	}
	params, _ := got["cardData"].(map[string]any)["cardParamMap"].(map[string]any)
	if params["title"] != "Qoder | clusterEnv" {
		t.Errorf("title = %v", params["title"])
	}
	if _, ok := params["form"].(string); !ok {
		t.Error("form variable must be a JSON string")
	}
	pending := pendingAskForUser("user1")
	if pending == nil || pending.OutTrackID == "" {
		t.Fatalf("expected a pending card, got %+v", pending)
	}
}

func TestPushAskQuestion_TextFallbackWhenCardFails(t *testing.T) {
	resetAskStore(t)
	defer setupPushMode("dingtalk")()

	origDB, origChecker, origURL := db, clientChecker, dingtalkRobotSendURL
	defer func() {
		db, clientChecker, dingtalkRobotSendURL = origDB, origChecker, origURL
		SetManager(nil)
	}()
	db = &mockDBWithCallback{
		getFn: func() ([]common.SubscriberInfo, error) {
			return []common.SubscriberInfo{{UserID: "user1"}}, nil
		},
		getForSessionFn: func(string) ([]common.SubscriberInfo, error) {
			return []common.SubscriberInfo{{UserID: "user1"}}, nil
		},
	}
	clientChecker = nil

	var msgParam string
	var msgKey string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &req)
		msgKey, _ = req["msgKey"].(string)
		msgParam, _ = req["msgParam"].(string)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()
	dingtalkRobotSendURL = server.URL

	mgr := NewManager(&model.DingTalkConfig{AppKey: "key", AppSecret: "secret"})
	mgr.started = true
	mgr.cachedToken = "test-token"
	mgr.cachedExp = time.Now().Add(time.Hour)
	mgr.httpClient = server.Client()
	SetManager(mgr)

	if !PushAskQuestion("s1", "clusterEnv", sampleAskQuestions()[:1]) {
		t.Fatal("expected the text fallback to be delivered")
	}
	if msgKey != msgKeyMarkdown {
		t.Errorf("msgKey = %q, want %q", msgKey, msgKeyMarkdown)
	}
	if !strings.Contains(msgParam, "用哪个方案") || !strings.Contains(msgParam, "1. A") {
		t.Errorf("fallback msgParam missing question/options: %s", msgParam)
	}
	pending := pendingAskForUser("user1")
	if pending == nil || pending.OutTrackID != "" {
		t.Fatalf("expected a pending text question, got %+v", pending)
	}
}

// setupAskPublic starts a manager with the public interaction template as the
// default (no card_template_id) and a recording session messenger.
func setupAskPublic(t *testing.T) (*cardStub, *Manager, *mockSessionMessenger, *[]string) {
	t.Helper()
	resetAskStore(t)
	stub := withCardStub(t)
	mgr := startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s"})
	origMsg := sessionMessenger
	msg := &mockSessionMessenger{}
	var sends []string
	msg.SendMessageFn = func(_, m string, _ []model.FileEntry) error {
		sends = append(sends, m)
		return nil
	}
	sessionMessenger = msg
	t.Cleanup(func() { sessionMessenger = origMsg })
	return stub, mgr, msg, &sends
}

func askCallbackReq(track, userID string, actionIDs []string, params map[string]any) *card.CardRequest {
	return &card.CardRequest{
		OutTrackId: track,
		UserId:     userID,
		CardActionData: card.PrivateCardActionData{
			CardPrivateData: card.CardPrivateData{ActionIdList: actionIDs, Params: params},
		},
	}
}

func firstAskTrack(t *testing.T, stub *cardStub) string {
	t.Helper()
	waitFor(t, func() bool { return len(stub.snapshotCreates()) >= 1 }, "ask card")
	track, _ := stub.snapshotCreates()[0]["outTrackId"].(string)
	return track
}

func decodePublicForm(t *testing.T, formJSON string) []struct {
	Name         string           `json:"name"`
	Type         string           `json:"type"`
	Label        string           `json:"label"`
	Required     bool             `json:"required"`
	Hidden       bool             `json:"hidden"`
	Placeholder  string           `json:"placeholder"`
	DefaultValue any              `json:"defaultValue"`
	Options      []map[string]any `json:"options"`
} {
	t.Helper()
	var form struct {
		Fields []struct {
			Name         string           `json:"name"`
			Type         string           `json:"type"`
			Label        string           `json:"label"`
			Required     bool             `json:"required"`
			Hidden       bool             `json:"hidden"`
			Placeholder  string           `json:"placeholder"`
			DefaultValue any              `json:"defaultValue"`
			Options      []map[string]any `json:"options"`
		} `json:"fields"`
	}
	if err := json.Unmarshal([]byte(formJSON), &form); err != nil {
		t.Fatalf("public form JSON must decode: %v", err)
	}
	return form.Fields
}

func TestPushAskQuestion_PublicTemplateByDefault(t *testing.T) {
	stub, _, _, _ := setupAskPublic(t)
	if !PushAskQuestion("s1", "clusterEnv", sampleAskQuestions()) {
		t.Fatal("expected the public ask card to be delivered")
	}
	creates := stub.snapshotCreates()
	if len(creates) != 1 {
		t.Fatalf("creates = %d, want 1", len(creates))
	}
	if creates[0]["cardTemplateId"] != publicInteractionTemplateID {
		t.Errorf("cardTemplateId = %v, want public template", creates[0]["cardTemplateId"])
	}
	payload, _ := creates[0]["cardData"].(map[string]any)
	params, _ := payload["cardParamMap"].(map[string]any)
	if params["question_id"] != "question:0:submitAll" || params["card_status"] != "pending" {
		t.Errorf("pending public params wrong: %+v", params)
	}
	if params["question_title"] != "需要你补充信息" || params["form_btn_text"] != "提交答案" {
		t.Errorf("public wording wrong: %+v", params)
	}
	desc, _ := params["question_desc"].(string)
	for _, want := range []string{"1. 用哪个方案？", "A — 快", "点击「取消」将结束本次执行。"} {
		if !strings.Contains(desc, want) {
			t.Errorf("question_desc missing %q:\n%s", want, desc)
		}
	}
	fields := decodePublicForm(t, params["form"].(string))
	if len(fields) != 4 {
		t.Fatalf("fields = %d, want 4 (choice+custom per question)", len(fields))
	}
	q0 := fields[0]
	if q0.Name != "q0_choice" || q0.Type != "SELECT" || q0.Required {
		t.Errorf("q0_choice wrong: %+v", q0)
	}
	// A leading empty option lets the user clear a single-select mis-tap;
	// the agent's options follow it. No synthetic "其他": the free-text
	// field is always visible, and an empty "其他" submit looked like a dead
	// button.
	if len(q0.Options) != 3 || q0.Options[0]["value"] != "" ||
		q0.Options[1]["value"] != "option_0" || q0.Options[2]["value"] != "option_1" {
		t.Errorf("q0 options wrong: %+v", q0.Options)
	}
	if q0.Options[0]["text"] != common.T("PushAskCardNoSelection") {
		t.Errorf("clear option text wrong: %+v", q0.Options[0])
	}
	for _, o := range q0.Options {
		if o["value"] == "other" {
			t.Errorf("the dropdown must not carry a synthetic Other option: %+v", q0.Options)
		}
	}
	if q0.Options[1]["text"] != "A — 快" {
		t.Errorf("option text should keep the description: %+v", q0.Options[1])
	}
	if q0.Label != "1. 用哪个方案？" {
		t.Errorf("choice label = %q", q0.Label)
	}
	q0c := fields[1]
	if q0c.Name != "q0_custom" || q0c.Type != "TEXT" || q0c.Hidden {
		t.Errorf("q0_custom must be a visible TEXT so a custom answer can be typed: %+v", q0c)
	}
	if q0c.Label != "输入答案" {
		t.Errorf("custom label = %q, want 输入答案 (no duplicated question number)", q0c.Label)
	}
	q1 := fields[2]
	if q1.Name != "q1_choice" || q1.Type != "MULTI_SELECT" || len(q1.Options) != 3 {
		t.Errorf("q1_choice wrong: %+v", q1)
	}
	if _, ok := q1.DefaultValue.(map[string]any); !ok {
		t.Errorf("multi default should be the {index,value} shape: %v", q1.DefaultValue)
	}
	if fields[3].Hidden {
		t.Errorf("multi custom stays visible: %+v", fields[3])
	}
	pending := pendingAskForUser("u1")
	if pending == nil || !pending.Public || pending.OutTrackID == "" {
		t.Fatalf("public pending card must be registered: %+v", pending)
	}
}

func TestAskCallback_PublicSubmitAll(t *testing.T) {
	stub, mgr, _, sends := setupAskPublic(t)
	PushAskQuestion("s1", "clusterEnv", sampleAskQuestions())
	track := firstAskTrack(t, stub)

	form := map[string]any{
		"q0_choice": map[string]any{"index": float64(2), "value": "other"},
		"q0_custom": "用 C 方案",
		"q1_choice": map[string]any{
			"index": []any{float64(0), float64(2)},
			"value": []any{"option_0", "option_2"},
		},
	}
	resp, _ := mgr.onCardCallback(context.Background(),
		askCallbackReq(track, "u1", []string{"question:0:submitAll"}, map[string]any{"form": form}))
	if resp == nil || resp.CardData == nil {
		t.Fatal("no card response")
	}
	want := "- 用 C 方案\n\n- 前端\n- 文档"
	if len(*sends) != 1 || (*sends)[0] != want {
		t.Fatalf("sends = %q, want %q", *sends, want)
	}
	params := resp.CardData.CardParamMap
	if params["card_status"] != "submitted" || params["question_id"] != "readonly" || params["form"] != `{"fields":[]}` {
		t.Errorf("terminal params wrong: %+v", params)
	}
	// The receipt is a compact inline line: answers only, one numbered row per
	// question. The question texts stay on the card's pending state; repeating
	// them here is what pushed the answers off the phone's render.
	for _, want := range []string{"你的回答：", "1. 用 C 方案", "2. 前端、文档"} {
		if !strings.Contains(params["question_desc"], want) {
			t.Errorf("terminal desc missing %q:\n%s", want, params["question_desc"])
		}
	}

	// Callback retry replays without resubmitting.
	resp2, _ := mgr.onCardCallback(context.Background(),
		askCallbackReq(track, "u1", []string{"question:0:submitAll"}, map[string]any{"form": form}))
	if len(*sends) != 1 {
		t.Errorf("retry must not resubmit, sends = %q", *sends)
	}
	if resp2.CardData.CardParamMap["card_status"] != "submitted" {
		t.Errorf("retry status = %q", resp2.CardData.CardParamMap["card_status"])
	}
}

// The free-text field is always visible. A user who finds none of the dropdown
// options suitable must be able to type an answer without first selecting
// 「其他」, otherwise their answer has nowhere to go.
func TestAskCallback_PublicCustomTextWithoutChoice(t *testing.T) {
	// DingTalk sends qN_choice as "" (not an absent key) when the dropdown is
	// left at 请选择 — all three shapes below must accept the typed text.
	for _, tc := range []struct {
		name string
		form map[string]any
	}{
		{"absent choice", map[string]any{"q0_custom": "用我自己的方案"}},
		{"empty choice string", map[string]any{"q0_choice": "", "q0_custom": "用我自己的方案"}},
		{"empty choice value", map[string]any{
			"q0_choice": map[string]any{"index": float64(-1), "value": ""},
			"q0_custom": "用我自己的方案",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub, mgr, _, sends := setupAskPublic(t)
			PushAskQuestion("s1", "clusterEnv", sampleAskQuestions()[:1])
			track := firstAskTrack(t, stub)

			resp, _ := mgr.onCardCallback(context.Background(),
				askCallbackReq(track, "u1", []string{"question:0:submitAll"}, map[string]any{"form": tc.form}))
			if resp == nil || resp.CardData == nil {
				t.Fatal("no card response")
			}
			if len(*sends) != 1 || (*sends)[0] != "- 用我自己的方案" {
				t.Fatalf("sends = %q, want the typed custom answer", *sends)
			}
			if params := resp.CardData.CardParamMap; params["card_status"] != "submitted" {
				t.Errorf("status = %q, want submitted", params["card_status"])
			}
		})
	}
}

// The web card submits the picked option AND the supplementary note; a picked
// option must not silently discard the text the user also typed.
func TestAskCallback_PublicKeepsChoiceAndCustom(t *testing.T) {
	t.Run("single select", func(t *testing.T) {
		stub, mgr, _, sends := setupAskPublic(t)
		PushAskQuestion("s1", "clusterEnv", sampleAskQuestions()[:1])
		track := firstAskTrack(t, stub)

		form := map[string]any{
			"q0_choice": map[string]any{"index": float64(1), "value": "option_1"},
			"q0_custom": "只在测试环境用",
		}
		resp, _ := mgr.onCardCallback(context.Background(),
			askCallbackReq(track, "u1", []string{"question:0:submitAll"}, map[string]any{"form": form}))
		if resp == nil || resp.CardData == nil {
			t.Fatal("no card response")
		}
		want := "- B\n只在测试环境用"
		if len(*sends) != 1 || (*sends)[0] != want {
			t.Fatalf("sends = %q, want %q", *sends, want)
		}
		if params := resp.CardData.CardParamMap; params["card_status"] != "submitted" {
			t.Errorf("status = %q, want submitted", params["card_status"])
		}
		// The terminal receipt must keep the note too, not just the option.
		desc := resp.CardData.CardParamMap["question_desc"]
		if !strings.Contains(desc, "B") || !strings.Contains(desc, "只在测试环境用") {
			t.Errorf("terminal receipt lost part of the answer: %q", desc)
		}
	})

	t.Run("multi select", func(t *testing.T) {
		stub, mgr, _, sends := setupAskPublic(t)
		PushAskQuestion("s1", "clusterEnv", sampleAskQuestions()[1:])
		track := firstAskTrack(t, stub)

		form := map[string]any{
			"q0_choice": map[string]any{
				"index": []any{float64(0), float64(2)},
				"value": []any{"option_0", "option_2"},
			},
			"q0_custom": "先做前端和文档",
		}
		resp, _ := mgr.onCardCallback(context.Background(),
			askCallbackReq(track, "u1", []string{"question:0:submitAll"}, map[string]any{"form": form}))
		if resp == nil || resp.CardData == nil {
			t.Fatal("no card response")
		}
		want := "- 前端\n- 文档\n先做前端和文档"
		if len(*sends) != 1 || (*sends)[0] != want {
			t.Fatalf("sends = %q, want %q", *sends, want)
		}
	})
}

// Multiple single-select questions keep the typed note on its own line, and
// the questions stay separated by a blank line in the message returned to the
// AI session.
func TestAskCallback_PublicMultipleSingleSelectLineBreaks(t *testing.T) {
	stub, mgr, _, sends := setupAskPublic(t)
	questions := []model.AskQuestionCard{
		{Header: "方案", Question: "用哪个？", Options: []model.AskQuestionOption{{Label: "A"}, {Label: "B"}}},
		{Header: "范围", Question: "做哪些？", Options: []model.AskQuestionOption{{Label: "前端"}, {Label: "后端"}}},
	}
	PushAskQuestion("s1", "clusterEnv", questions)
	track := firstAskTrack(t, stub)

	form := map[string]any{
		"q0_choice": map[string]any{"index": float64(0), "value": "option_0"},
		"q0_custom": "补充A",
		"q1_choice": map[string]any{"index": float64(1), "value": "option_1"},
		"q1_custom": "补充B",
	}
	resp, _ := mgr.onCardCallback(context.Background(),
		askCallbackReq(track, "u1", []string{"question:0:submitAll"}, map[string]any{"form": form}))
	if resp == nil || resp.CardData == nil {
		t.Fatal("no card response")
	}
	want := "- A\n补充A\n\n- 后端\n补充B"
	if len(*sends) != 1 || (*sends)[0] != want {
		t.Fatalf("sends = %q, want %q", *sends, want)
	}
}

func TestAskCallback_PublicFormJSONString(t *testing.T) {
	stub, mgr, _, sends := setupAskPublic(t)
	PushAskQuestion("s1", "clusterEnv", sampleAskQuestions()[:1])
	track := firstAskTrack(t, stub)

	resp, _ := mgr.onCardCallback(context.Background(), askCallbackReq(track, "u1",
		[]string{"question:0:submitAll"},
		map[string]any{"form": `{"q0_choice":{"index":1,"value":"option_1"}}`}))
	if len(*sends) != 1 || (*sends)[0] != "- B" {
		t.Fatalf("sends = %q, want - B", *sends)
	}
	if resp.CardData.CardParamMap["card_status"] != "submitted" {
		t.Errorf("status = %q", resp.CardData.CardParamMap["card_status"])
	}
}
func TestAskCallback_PublicInvalidKeepsPending(t *testing.T) {
	stub, mgr, _, sends := setupAskPublic(t)
	PushAskQuestion("s1", "clusterEnv", sampleAskQuestions()[:1])
	track := firstAskTrack(t, stub)

	// Out-of-range option value.
	resp, _ := mgr.onCardCallback(context.Background(), askCallbackReq(track, "u1",
		[]string{"question:0:submitAll"},
		map[string]any{"form": map[string]any{"q0_choice": map[string]any{"index": float64(9), "value": "option_9"}}}))
	if len(*sends) != 0 {
		t.Errorf("invalid form must not submit, sends = %q", *sends)
	}
	if resp.CardData.CardParamMap["card_status"] != "pending" {
		t.Errorf("card must stay pending: %+v", resp.CardData.CardParamMap)
	}
	if resp.CardData.CardParamMap["lastMessage"] != "请先选择一项再提交。" {
		t.Errorf("invalid prompt missing: %+v", resp.CardData.CardParamMap)
	}

	// Suspicious params key (the plugin's callbackAction rejects these).
	resp, _ = mgr.onCardCallback(context.Background(), askCallbackReq(track, "u1",
		[]string{"question:0:submitAll"},
		map[string]any{"form": map[string]any{"q0_choice": "option_0"}, "sessionId": "spoofed"}))
	if len(*sends) != 0 {
		t.Errorf("suspicious params must not submit, sends = %q", *sends)
	}

	// Empty selection keeps the card answerable too.
	resp, _ = mgr.onCardCallback(context.Background(), askCallbackReq(track, "u1",
		[]string{"question:0:submitAll"}, map[string]any{"form": map[string]any{}}))
	if len(*sends) != 0 || resp.CardData.CardParamMap["card_status"] != "pending" {
		t.Errorf("empty form must keep pending: sends=%q params=%+v", *sends, resp.CardData.CardParamMap)
	}
	if pendingAskByTrack(track, "u1") == nil {
		t.Error("the question must stay registered")
	}
}

func TestAskCallback_PublicCancel(t *testing.T) {
	stub, mgr, msg, sends := setupAskPublic(t)
	stops := 0
	msg.stopFn = func(string) (bool, int, error) {
		stops++
		return true, 1, nil
	}
	PushAskQuestion("s1", "clusterEnv", sampleAskQuestions()[:1])
	track := firstAskTrack(t, stub)

	resp, _ := mgr.onCardCallback(context.Background(), askCallbackReq(track, "u1",
		[]string{"question:0:submitAll"}, map[string]any{"user_cancel": "true"}))
	if stops != 1 {
		t.Errorf("StopAndClearSession calls = %d, want 1", stops)
	}
	if len(*sends) != 0 {
		t.Errorf("cancel must not submit an answer: %q", *sends)
	}
	params := resp.CardData.CardParamMap
	if params["card_status"] != "submitted" || params["form_btn_text"] != "正在结束本次执行。" {
		t.Errorf("cancel terminal params wrong: %+v", params)
	}
	if pendingAskByTrack(track, "u1") != nil {
		t.Error("cancelled question must be unregistered")
	}

	// Retry replays the terminal state without stopping twice.
	resp2, _ := mgr.onCardCallback(context.Background(), askCallbackReq(track, "u1",
		[]string{"question:0:submitAll"}, map[string]any{"user_cancel": true}))
	if stops != 1 {
		t.Errorf("retry must not re-stop, calls = %d", stops)
	}
	if resp2.CardData.CardParamMap["card_status"] != "expired" ||
		resp2.CardData.CardParamMap["form_btn_text"] != common.T("PushAskCardResolved") {
		t.Errorf("retry must replay the resolved terminal card, got %+v", resp2.CardData.CardParamMap)
	}
}

func TestAskCallback_LegacyTemplateKeepsOldContract(t *testing.T) {
	resetAskStore(t)
	stub := withCardStub(t)
	mgr := startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s", CardTemplateID: "tmpl-1"})
	origMsg := sessionMessenger
	msg := &mockSessionMessenger{}
	var sends []string
	msg.SendMessageFn = func(_, m string, _ []model.FileEntry) error {
		sends = append(sends, m)
		return nil
	}
	sessionMessenger = msg
	t.Cleanup(func() { sessionMessenger = origMsg })

	PushAskQuestion("s1", "clusterEnv", sampleAskQuestions()[:1])
	creates := stub.snapshotCreates()
	if creates[0]["cardTemplateId"] != "tmpl-1" {
		t.Errorf("legacy template id = %v", creates[0]["cardTemplateId"])
	}
	payload, _ := creates[0]["cardData"].(map[string]any)
	params, _ := payload["cardParamMap"].(map[string]any)
	if params["form_status"] != "pending" || params["title"] != "ClawBench | clusterEnv" {
		t.Errorf("legacy pending params wrong: %+v", params)
	}
	track, _ := creates[0]["outTrackId"].(string)

	resp, _ := mgr.onCardCallback(context.Background(), askCallbackReq(track, "u1", nil,
		map[string]any{"form_data": `{"q0":"1"}`}))
	if len(sends) != 1 || sends[0] != "- B" {
		t.Fatalf("legacy submit sends = %q", sends)
	}
	if resp.CardData.CardParamMap["submitted"] != "true" || resp.CardData.CardParamMap["answer"] != "- B" {
		t.Errorf("legacy submitted params wrong: %+v", resp.CardData.CardParamMap)
	}
}

// Submitting a card must leave exactly one trace: the card itself. The receipt
// bubble is suppressed whenever the interaction card exists (Qoder's rule,
// channel.mjs:75179) — otherwise one decision shows up as several boxes in the
// chat, which is exactly the noise the card was meant to replace.
func TestAskSubmit_CardCarriesReceiptWithoutExtraBubble(t *testing.T) {
	resetAskStore(t)
	withCardStub(t)
	startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s", AiCardTemplateID: "ai-tpl"})
	origMessenger := sessionMessenger
	defer func() { sessionMessenger = origMessenger }()
	sessionMessenger = &mockSessionMessenger{SendMessageFn: func(_, _ string, _ []model.FileEntry) error { return nil }}

	var sent sentCapture
	srv, restore := stubRobotServer(t, &sent)
	defer restore()
	_ = srv

	const track = "clawbench-ask-receipt"
	registerPendingAsk(&pendingAsk{OutTrackID: track, SessionID: "s1", UserID: "u1",
		Questions: sampleAskQuestions()[:1], Public: true})

	form := map[string]any{
		"q0_choice": map[string]any{"index": float64(1), "value": "option_1"},
	}
	resp, _ := GetManager().onCardCallback(context.Background(),
		askCallbackReq(track, "u1", []string{"question:0:submitAll"}, map[string]any{"form": form}))
	if resp == nil || resp.CardData == nil {
		t.Fatal("no card response")
	}

	waitStreamFrames(t)
	if got := len(sent.snapshot()); got != 0 {
		t.Errorf("no extra chat message may be sent when the card carries the receipt, got %d: %v",
			got, sent.snapshot())
	}
	if desc := resp.CardData.CardParamMap["question_desc"]; !strings.Contains(desc, "你的回答：") {
		t.Errorf("the card itself must show the receipt, desc = %q", desc)
	}
}

// The typed-answer path has the same rule: with a card (locked in place), no
// webhook receipt; the receipt exists only for the card-less text fallback.
func TestTextAnswer_ReceiptOnlyWithoutCard(t *testing.T) {
	cases := []struct {
		name        string
		outTrackID  string
		wantReplies int
	}{
		{name: "card locked, no receipt", outTrackID: "clawbench-ask-locked", wantReplies: 0},
		{name: "text fallback keeps receipt", outTrackID: "", wantReplies: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetAskStore(t)
			withCardStub(t)
			startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s", AiCardTemplateID: "ai-tpl"})
			origMessenger := sessionMessenger
			defer func() { sessionMessenger = origMessenger }()
			sessionMessenger = &mockSessionMessenger{SendMessageFn: func(_, _ string, _ []model.FileEntry) error { return nil }}

			hook, texts := webhookStub(t)
			p := &pendingAsk{OutTrackID: tc.outTrackID, SessionID: "s1", UserID: "u1",
				Questions: sampleAskQuestions()[:1], Public: true}
			registerPendingAsk(p)

			data := &chatbot.BotCallbackDataModel{SessionWebhook: hook.URL, MsgId: "m-receipt"}
			GetManager().handleTextAnswer(context.Background(), data, chatScope{staffID: "u1"}, p, "2")
			waitInboundWork(t)

			if got := len(texts()); got != tc.wantReplies {
				t.Errorf("webhook replies = %d, want %d (%v)", got, tc.wantReplies, texts())
			}
		})
	}
}

// Cancelling keeps the question readable: the status lives in the card chip, the
// body must not collapse into a second copy of the status line.
func TestAskCancel_KeepsQuestionInBody(t *testing.T) {
	resetAskStore(t)
	withCardStub(t)
	startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s", AiCardTemplateID: "ai-tpl"})
	origMessenger := sessionMessenger
	defer func() { sessionMessenger = origMessenger }()
	sessionMessenger = &mockSessionMessenger{}

	const track = "clawbench-ask-cancel-body"
	registerPendingAsk(&pendingAsk{OutTrackID: track, SessionID: "s1", UserID: "u1",
		Questions: sampleAskQuestions()[:1], Public: true})

	resp, _ := GetManager().onCardCallback(context.Background(),
		askCallbackReq(track, "u1", []string{"question:0:submitAll"}, map[string]any{"user_cancel": true}))
	if resp == nil || resp.CardData == nil {
		t.Fatal("no card response")
	}
	desc := resp.CardData.CardParamMap["question_desc"]
	if !strings.Contains(desc, common.T("PushAskCardCancelling")) {
		t.Errorf("body should carry the cancel status, got %q", desc)
	}
	if !strings.Contains(desc, sampleAskQuestions()[0].Question) {
		t.Errorf("body should keep the question, got %q", desc)
	}
}

// A stale question card must show Qoder's `interactionResolved` state instead
// of swallowing the click: the form stays visible but can no longer be answered.
func TestAskCard_StaleCardShowsResolvedHint(t *testing.T) {
	mgr := startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s"})
	resp, err := mgr.onCardCallback(context.Background(),
		askCallbackReq("clawbench-ask-stale", "u1", []string{"question:0:submitAll"}, nil))
	if err != nil {
		t.Fatalf("callback failed: %v", err)
	}
	if resp == nil || resp.CardData == nil {
		t.Fatal("no card response for a stale card")
	}
	p := resp.CardData.CardParamMap
	if p["card_status"] != "expired" || p["form_btn_text"] != common.T("PushAskCardResolved") {
		t.Errorf("stale card params wrong: %+v", p)
	}
	if !strings.Contains(p["question_desc"], common.T("PushAskCardResolved")) {
		t.Errorf("stale card must show the resolved hint in its body, got %q", p["question_desc"])
	}
}

// Only a numeric token that claims to be an option but resolves to nothing is
// "clearly malformed". Free text stays a normal message (our documented
// divergence from Qoder), and a reply that is not shaped like one answer per
// question is left alone too.
func TestMalformedAskAnswer(t *testing.T) {
	single := sampleAskQuestions()[:1] // options A, B
	multi := sampleAskQuestions()[1:]  // options 前端, 后端, 文档
	both := sampleAskQuestions()
	cases := []struct {
		name string
		qs   []model.AskQuestionCard
		text string
		want bool
	}{
		{"out-of-range number", single, "7", true},
		{"zero is not a 1-based option", single, "0", true},
		{"valid number", single, "2", false},
		{"option label", single, "A", false},
		{"free text stays free text", single, "用 C 方案", false},
		{"multi-select numeric out of range", multi, "1,9", true},
		{"multi-select valid list", multi, "前端，文档", false},
		{"multi-select unmatched text is free text", multi, "前端，随便", false},
		{"wrong line count is not a malformed option", both, "7", false},
		{"second question malformed", both, "2\n前端，9", true},
	}
	for _, tc := range cases {
		if got := malformedAskAnswer(tc.qs, tc.text); got != tc.want {
			t.Errorf("%s: malformedAskAnswer(%q) = %v, want %v", tc.name, tc.text, got, tc.want)
		}
	}
}

// A malformed typed answer must produce Qoder's interactionSyntax and leave
// the card pending: forwarding "7" into the session wastes a turn teaching the
// agent that the option range is 1..2.
func TestTextAnswerMalformedShowsSyntaxHint(t *testing.T) {
	resetAskStore(t)
	withCardStub(t)
	startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s"})
	origMessenger := sessionMessenger
	defer func() { sessionMessenger = origMessenger }()
	var sent []string
	sessionMessenger = &mockSessionMessenger{
		SendMessageFn: func(_, msg string, _ []model.FileEntry) error {
			sent = append(sent, msg)
			return nil
		},
	}
	hook, texts := webhookStub(t)

	const track = "clawbench-ask-syntax"
	p := &pendingAsk{OutTrackID: track, SessionID: "s1", UserID: "u1",
		Questions: sampleAskQuestions()[:1], Public: true}
	registerPendingAsk(p)

	data := &chatbot.BotCallbackDataModel{SessionWebhook: hook.URL, MsgId: "m-syntax"}
	GetManager().handleTextAnswer(context.Background(), data, chatScope{staffID: "u1"}, p, "7")
	waitInboundWork(t)

	if len(sent) != 0 {
		t.Errorf("malformed answer must not reach the session, sent = %q", sent)
	}
	got := texts()
	if len(got) != 1 || !strings.Contains(got[0], common.T("PushInteractionSyntax")) {
		t.Errorf("reply = %q, want the interactionSyntax hint", got)
	}
	if pendingAskByTrack(track, "u1") == nil {
		t.Error("the card must stay answerable after a syntax refusal")
	}
	if _, ok := submittedAnswer(track); ok {
		t.Error("a malformed reply must not lock the card")
	}
}

// A well-formed answer whose bridge is not ready is Qoder's interactionNotReady,
// not a transport error and not a failed submission.
func TestTextAnswerNotReadyWhenBridgeMissing(t *testing.T) {
	resetAskStore(t)
	withCardStub(t)
	startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s"})
	origMessenger := sessionMessenger
	defer func() { sessionMessenger = origMessenger }()
	sessionMessenger = nil
	hook, texts := webhookStub(t)

	const track = "clawbench-ask-notready"
	p := &pendingAsk{OutTrackID: track, SessionID: "s1", UserID: "u1",
		Questions: sampleAskQuestions()[:1], Public: true}
	registerPendingAsk(p)

	data := &chatbot.BotCallbackDataModel{SessionWebhook: hook.URL, MsgId: "m-notready"}
	GetManager().handleTextAnswer(context.Background(), data, chatScope{staffID: "u1"}, p, "2")
	waitInboundWork(t)

	got := texts()
	if len(got) != 1 || !strings.Contains(got[0], common.T("PushInteractionNotReady")) {
		t.Errorf("reply = %q, want the interactionNotReady hint", got)
	}
	if _, ok := submittedAnswer(track); ok {
		t.Error("an unaccepted answer must not be recorded as submitted")
	}
}

func TestAskCallback_WrongRespondentShowsOwner(t *testing.T) {
	stub, mgr, _, sends := setupAskPublic(t)
	PushAskQuestion("s1", "clusterEnv", sampleAskQuestions()[:1])
	track := firstAskTrack(t, stub)

	resp, _ := mgr.onCardCallback(context.Background(),
		askCallbackReq(track, "u2", []string{askSubmitActionID},
			map[string]any{"form": map[string]any{"q0_choice": "option_0"}}))
	params := resp.CardData.CardParamMap
	if params["card_status"] != "pending" || params["form"] == publicEmptyFormJSON() {
		t.Errorf("the card must stay actionable for its owner: %+v", params)
	}
	if params["lastMessage"] != common.T("PushInteractionOwner") {
		t.Errorf("lastMessage = %q, want interactionOwner", params["lastMessage"])
	}
	if len(*sends) != 0 {
		t.Errorf("a wrong respondent must not submit an answer: %q", *sends)
	}
	if pendingAskByTrack(track, "u1") == nil {
		t.Error("the owner's pending question must remain registered")
	}
}

func TestAskCallback_SupersededCardShowsChanged(t *testing.T) {
	stub, mgr, _, sends := setupAskPublic(t)
	PushAskQuestion("s1", "clusterEnv", sampleAskQuestions()[:1])
	oldTrack := firstAskTrack(t, stub)
	PushAskQuestion("s1", "clusterEnv", sampleAskQuestions())
	creates := stub.snapshotCreates()
	if len(creates) < 2 {
		t.Fatalf("expected a second card, creates = %d", len(creates))
	}
	newTrack, _ := creates[1]["outTrackId"].(string)

	resp, _ := mgr.onCardCallback(context.Background(),
		askCallbackReq(oldTrack, "u1", []string{askSubmitActionID},
			map[string]any{"form": map[string]any{"q0_choice": "option_0"}}))
	params := resp.CardData.CardParamMap
	if params["card_status"] != "expired" || params["question_id"] != "readonly" ||
		params["form"] != publicEmptyFormJSON() {
		t.Errorf("superseded card must be locked terminal: %+v", params)
	}
	if params["lastMessage"] != common.T("PushInteractionChanged") {
		t.Errorf("lastMessage = %q, want interactionChanged", params["lastMessage"])
	}
	if len(*sends) != 0 {
		t.Errorf("a stale card must not submit an answer: %q", *sends)
	}
	if pendingAskByTrack(newTrack, "u1") == nil {
		t.Error("the newest card must still be answerable")
	}
}

func TestAskCallback_SubmitFailureShowsUnconfirmed(t *testing.T) {
	stub, mgr, msg, _ := setupAskPublic(t)
	msg.SendMessageFn = func(_, _ string, _ []model.FileEntry) error { return errors.New("bridge down") }
	PushAskQuestion("s1", "clusterEnv", sampleAskQuestions()[:1])
	track := firstAskTrack(t, stub)

	resp, _ := mgr.onCardCallback(context.Background(),
		askCallbackReq(track, "u1", []string{askSubmitActionID},
			map[string]any{"form": map[string]any{"q0_choice": "option_0"}}))
	params := resp.CardData.CardParamMap
	if params["card_status"] != "pending" {
		t.Errorf("a failed submit must leave the card answerable: %+v", params)
	}
	if params["lastMessage"] != common.T("PushAnswerSubmitUnconfirmed") {
		t.Errorf("lastMessage = %q, want the unconfirmed-submission wording", params["lastMessage"])
	}
	if pendingAskByTrack(track, "u1") == nil {
		t.Error("the question must stay registered after a failed submit")
	}
}

func TestAskFallbackMarkdown_MultiSelectHint(t *testing.T) {
	multi := askFallbackMarkdown("h", sampleAskQuestions())
	if !strings.Contains(multi, common.T("PushAskMultiHint")) {
		t.Errorf("fallback for a multi-select card missing the hint:\n%s", multi)
	}
	single := askFallbackMarkdown("h", sampleAskQuestions()[:1])
	if strings.Contains(single, common.T("PushAskMultiHint")) {
		t.Errorf("single-select fallback must not advertise a multi-select hint:\n%s", single)
	}
}

// Cancelling one question card must retire every ask of that session and move
// the cards to a definite terminal state. Otherwise the chip stays at
// "正在结束本次执行。" and the session still looks answerable.
func TestAskCancel_RetiresSessionAndLocksCards(t *testing.T) {
	resetAskStore(t)
	stub := withCardStub(t)
	startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s", AiCardTemplateID: "ai-tpl"})
	origMessenger := sessionMessenger
	defer func() { sessionMessenger = origMessenger }()
	sessionMessenger = &mockSessionMessenger{}

	const clicked = "clawbench-ask-cancel-clicked"
	const sibling = "clawbench-ask-cancel-sibling"
	registerPendingAsk(&pendingAsk{OutTrackID: clicked, SessionID: "s-cancel", UserID: "u1",
		Questions: sampleAskQuestions()[:1], Public: true})
	registerPendingAsk(&pendingAsk{OutTrackID: sibling, SessionID: "s-cancel", UserID: "u2",
		Questions: sampleAskQuestions()[:1], Public: true})

	resp, _ := GetManager().onCardCallback(context.Background(),
		askCallbackReq(clicked, "u1", []string{"question:0:submitAll"}, map[string]any{"user_cancel": true}))
	if resp == nil || resp.CardData == nil {
		t.Fatal("no card response")
	}
	if desc := resp.CardData.CardParamMap["question_desc"]; !strings.Contains(desc, common.T("PushAskCardCancelling")) {
		t.Fatalf("immediate response must keep Qoder's cancelling text, got %q", desc)
	}
	if pendingAskForUser("u2") != nil {
		t.Error("all asks of the cancelled session must be retired")
	}
	if sub, ok := submittedAnswer(sibling); !ok || sub.Params["form_btn_text"] != common.T("PushAskCardResolved") {
		t.Errorf("sibling card must replay a terminal state, got %+v %v", sub.Params, ok)
	}

	waitFor(t, func() bool {
		updates := stub.snapshotUpdates()
		var clickedDone, siblingDone bool
		for _, u := range updates {
			body, _ := u["cardData"].(map[string]any)
			params, _ := body["cardParamMap"].(map[string]any)
			if params["form_btn_text"] != common.T("PushAskCardResolved") {
				continue
			}
			switch u["outTrackId"] {
			case clicked:
				clickedDone = true
			case sibling:
				siblingDone = true
			}
		}
		return clickedDone && siblingDone
	}, "cancelled cards locked in terminal state")

	// A late click on the clicked card must replay the locked card, not re-open
	// the question.
	replay, _ := GetManager().onCardCallback(context.Background(),
		askCallbackReq(clicked, "u1", []string{"question:0:submitAll"},
			map[string]any{"q0_choice": map[string]any{"index": float64(0), "value": "option_0"}}))
	if replay.CardData.CardParamMap["form_btn_text"] != common.T("PushAskCardResolved") {
		t.Errorf("replay must return the locked card, got %+v", replay.CardData.CardParamMap)
	}
}

// Choosing 其他 with an empty text field is a rejected submit, not a dead
// button. The public form template renders question_desc, so the validation
// hint must be visible there (lastMessage alone shows nothing).
func TestAskCallback_PublicOtherWithoutTextShowsVisibleHint(t *testing.T) {
	stub, mgr, _, sends := setupAskPublic(t)
	PushAskQuestion("s-other", "其他提示", sampleAskQuestions()[:1])
	track := firstAskTrack(t, stub)

	resp, _ := mgr.onCardCallback(context.Background(), askCallbackReq(track, "u1",
		[]string{"question:0:submitAll"}, map[string]any{
			"form": map[string]any{
				"q0_choice": map[string]any{"index": float64(2), "value": "other"},
				"q0_custom": "",
			},
		}))
	if resp == nil || resp.CardData == nil {
		t.Fatal("no card response")
	}
	desc := resp.CardData.CardParamMap["question_desc"]
	if !strings.Contains(desc, common.T("PushAskOtherRequired")) {
		t.Errorf("validation hint must be visible and name the empty field, got %q", desc)
	}
	if resp.CardData.CardParamMap["card_status"] != "pending" {
		t.Errorf("rejected submit must keep the card answerable, got %+v", resp.CardData.CardParamMap)
	}
	if len(*sends) != 0 {
		t.Errorf("rejected submit must not reach the session, got %v", *sends)
	}
	if pendingAskForUser("u1") == nil {
		t.Error("rejected submit must keep the pending question")
	}
}
