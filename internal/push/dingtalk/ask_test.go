package dingtalk

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/push/common"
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
	t.Cleanup(clearAskStore)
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
	tests := []struct {
		name    string
		pending *pendingAsk
		text    string
		want    bool
	}{
		{"text fallback", fallback, "1", true},
		{"card does not swallow chat", card, "帮我看下日志", false},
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
	}
	clientChecker = nil

	var got map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
		_, _ = w.Write([]byte(`{"success":true}`))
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

func TestPushAskQuestion_TextFallbackWithoutTemplate(t *testing.T) {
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
