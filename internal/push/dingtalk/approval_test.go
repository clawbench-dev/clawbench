package dingtalk

import (
	"context"
	"strings"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/push/common"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/card"
)

// approvalMockDB restricts targeted subscribers to session "s1" so approval
// cards exercise the strict (no broadcast) target lookup.
type approvalMockDB struct {
	mockDB
}

func (m *approvalMockDB) GetSubscribersForSession(sessionID string) ([]common.SubscriberInfo, error) {
	if sessionID == "s1" {
		return []common.SubscriberInfo{{UserID: "u1"}}, nil
	}
	return nil, nil
}

type bridgeCall struct {
	sessionID, toolCallID, optionID string
	cancelled                       bool
}

// approvalBridge is a SessionMessenger that also implements the optional
// permission-responder surface used by approval cards.
type approvalBridge struct {
	*mockSessionMessenger
	calls []bridgeCall
	err   error
}

func (b *approvalBridge) RespondPermission(sessionID, toolCallID, optionID string, cancelled bool) error {
	b.calls = append(b.calls, bridgeCall{sessionID, toolCallID, optionID, cancelled})
	return b.err
}

func setupApproval(t *testing.T, cfgExtra func(*model.DingTalkConfig)) (*cardStub, *Manager, *approvalBridge) {
	t.Helper()
	stub := withCardStub(t)
	mgr := startTestManager(t, &model.DingTalkConfig{
		AppKey: "k", AppSecret: "s", ApprovalCardTemplateID: "appr-tpl",
	})
	if cfgExtra != nil {
		cfgExtra(mgr.cfg)
	}
	origDB := db
	db = &approvalMockDB{}
	origMsg := sessionMessenger
	bridge := &approvalBridge{mockSessionMessenger: &mockSessionMessenger{}}
	sessionMessenger = bridge
	t.Cleanup(func() {
		db = origDB
		sessionMessenger = origMsg
	})
	return stub, mgr, bridge
}

func samplePermReq() common.PermissionRequest {
	return common.PermissionRequest{
		PermissionID: "perm_tc-1",
		ToolName:     "Bash",
		ToolInput:    `{"command":"rm -rf build","file_path":"/tmp/x"}`,
		Options: []common.PermissionOption{
			{OptionID: "allow-1", Name: "Allow once", Kind: "allow_once"},
			{OptionID: "reject-1", Name: "Reject", Kind: "reject_once"},
		},
	}
}

func TestPushPermissionRequest_Gates(t *testing.T) {
	stub := withCardStub(t)

	// Client online (desktop UI showing its own approval card).
	mgr := startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s"})
	RegisterClientChecker(&mockClientChecker{hasConnected: true, viewingSession: "s1"})
	if PushPermissionRequest("s1", "T", samplePermReq()) {
		t.Error("expected false while a client is connected")
	}
	RegisterClientChecker(&mockClientChecker{hasConnected: false})
	_ = mgr

	// No targeted subscriber for the session.
	origDB := db
	db = &approvalMockDB{}
	mgr2 := NewManager(&model.DingTalkConfig{AppKey: "k", AppSecret: "s"})
	mgr2.started = true
	SetManager(mgr2)
	if PushPermissionRequest("unknown-session", "T", samplePermReq()) {
		t.Error("expected false with no approval target")
	}
	db = origDB
	if len(stub.snapshotCreates()) != 0 {
		t.Error("no card should be created when gated")
	}
}

func TestPushPermissionRequest_CardAndRegistry(t *testing.T) {
	stub, _, _ := setupApproval(t, nil)
	if !PushPermissionRequest("s1", "T", samplePermReq()) {
		t.Fatal("expected approval card delivered")
	}
	creates := stub.snapshotCreates()
	if len(creates) != 1 {
		t.Fatalf("creates = %d, want 1", len(creates))
	}
	payload, _ := creates[0]["cardData"].(map[string]any)
	params, _ := payload["cardParamMap"].(map[string]any)
	if params["status"] != "pending" {
		t.Errorf("status = %v", params["status"])
	}
	if params["command"] != "rm -rf build" {
		t.Errorf("command param = %v", params["command"])
	}
	if params["b1"] != "Allow once" || params["b2"] != "Reject" || params["b3"] != "" {
		t.Errorf("button labels wrong: %v %v %v", params["b1"], params["b2"], params["b3"])
	}
	track, _ := creates[0]["outTrackId"].(string)
	if p := approvals.lookupTrack(track); p == nil {
		t.Fatal("approval not registered")
	} else if p.PermissionID != "perm_tc-1" {
		t.Errorf("permission id = %q", p.PermissionID)
	}
}

func approvalCallbackReq(track, userID, idx string) *card.CardRequest {
	return &card.CardRequest{
		OutTrackId: track,
		UserId:     userID,
		CardActionData: card.PrivateCardActionData{
			CardPrivateData: card.CardPrivateData{
				Params: map[string]any{"option_index": idx},
			},
		},
	}
}

func firstApprovalTrack(t *testing.T, stub *cardStub) string {
	t.Helper()
	waitFor(t, func() bool { return len(stub.snapshotCreates()) == 1 }, "approval card")
	creates := stub.snapshotCreates()
	track, _ := creates[0]["outTrackId"].(string)
	return track
}

func TestApprovalCallback_ApproveOnce(t *testing.T) {
	stub, mgr, bridge := setupApproval(t, nil)
	PushPermissionRequest("s1", "T", samplePermReq())
	track := firstApprovalTrack(t, stub)

	resp := mgr.onApprovalCallback(context.Background(), approvalCallbackReq(track, "u1", "0"))
	if resp == nil || resp.CardData == nil {
		t.Fatal("no card response")
	}
	if resp.CardData.CardParamMap["status"] != "approved" {
		t.Errorf("status = %q", resp.CardData.CardParamMap["status"])
	}
	if len(bridge.calls) != 1 {
		t.Fatalf("bridge calls = %d", len(bridge.calls))
	}
	c := bridge.calls[0]
	if c.sessionID != "s1" || c.toolCallID != "perm_tc-1" || c.optionID != "allow-1" || c.cancelled {
		t.Errorf("bridge call = %+v", c)
	}

	// Retry/double-click replays the handled state without re-submitting.
	resp2 := mgr.onApprovalCallback(context.Background(), approvalCallbackReq(track, "u1", "0"))
	if resp2.CardData.CardParamMap["status"] != "approved" {
		t.Errorf("retry status = %q", resp2.CardData.CardParamMap["status"])
	}
	if len(bridge.calls) != 1 {
		t.Errorf("retry must not re-submit, calls = %d", len(bridge.calls))
	}
}

func TestApprovalCallback_Reject(t *testing.T) {
	stub, mgr, bridge := setupApproval(t, nil)
	PushPermissionRequest("s1", "T", samplePermReq())
	track := firstApprovalTrack(t, stub)

	resp := mgr.onApprovalCallback(context.Background(), approvalCallbackReq(track, "u1", "1"))
	if resp.CardData.CardParamMap["status"] != "rejected" {
		t.Errorf("status = %q", resp.CardData.CardParamMap["status"])
	}
	if bridge.calls[0].optionID != "reject-1" {
		t.Errorf("option = %q", bridge.calls[0].optionID)
	}
}

func TestApprovalCallback_OperatorMismatch(t *testing.T) {
	stub, mgr, bridge := setupApproval(t, nil)
	PushPermissionRequest("s1", "T", samplePermReq())
	track := firstApprovalTrack(t, stub)

	resp := mgr.onApprovalCallback(context.Background(), approvalCallbackReq(track, "evil-u", "0"))
	if len(bridge.calls) != 0 {
		t.Error("a different user must not be able to approve")
	}
	if resp.CardData.CardParamMap["status"] == "approved" {
		t.Error("card must not flip to approved")
	}
	// The legitimate user can still act.
	resp2 := mgr.onApprovalCallback(context.Background(), approvalCallbackReq(track, "u1", "0"))
	if resp2.CardData.CardParamMap["status"] != "approved" {
		t.Errorf("owner callback status = %q", resp2.CardData.CardParamMap["status"])
	}
}

func TestApprovalCallback_RespondFailsMeansHandledElsewhere(t *testing.T) {
	stub, mgr, bridge := setupApproval(t, nil)
	bridge.err = context.DeadlineExceeded
	PushPermissionRequest("s1", "T", samplePermReq())
	track := firstApprovalTrack(t, stub)

	resp := mgr.onApprovalCallback(context.Background(), approvalCallbackReq(track, "u1", "0"))
	if resp.CardData.CardParamMap["status"] != "handled" {
		t.Errorf("status = %q, want handled", resp.CardData.CardParamMap["status"])
	}
}

func TestApprovalCallback_UnknownTrack(t *testing.T) {
	_, mgr, bridge := setupApproval(t, nil)
	resp := mgr.onApprovalCallback(context.Background(), approvalCallbackReq("clawbench-appr-nope", "u1", "0"))
	if resp.CardData.CardParamMap["status"] != "handled" {
		t.Errorf("unknown track status = %q", resp.CardData.CardParamMap["status"])
	}
	if len(bridge.calls) != 0 {
		t.Error("unknown track must not respond")
	}
}

func TestPushPermissionResolved_UpdatesCard(t *testing.T) {
	stub, mgr, _ := setupApproval(t, nil)
	PushPermissionRequest("s1", "T", samplePermReq())
	track := firstApprovalTrack(t, stub)

	PushPermissionResolved("s1", "perm_tc-1")
	updates := stub.snapshotUpdates()
	if len(updates) != 1 {
		t.Fatalf("card updates = %d, want 1", len(updates))
	}
	payload, _ := updates[0]["cardData"].(map[string]any)
	params, _ := payload["cardParamMap"].(map[string]any)
	if params["status"] != "handled" {
		t.Errorf("update status = %v", params["status"])
	}
	// Later clicks replay the handled state; nothing reaches the bridge.
	resp := mgr.onApprovalCallback(context.Background(), approvalCallbackReq(track, "u1", "0"))
	if resp.CardData.CardParamMap["status"] != "handled" {
		t.Errorf("post-resolve click status = %q", resp.CardData.CardParamMap["status"])
	}
}

func TestPushPermissionResolved_UnknownIsNoop(t *testing.T) {
	setupApproval(t, nil)
	PushPermissionResolved("s9", "perm_missing") // must not panic or hit the API
}

func TestApprovalOptionApproved(t *testing.T) {
	cases := []struct {
		opt  common.PermissionOption
		want bool
	}{
		{common.PermissionOption{Kind: "allow_once"}, true},
		{common.PermissionOption{Kind: "allow_always"}, true},
		{common.PermissionOption{Kind: "reject_once"}, false},
		{common.PermissionOption{OptionID: "deny", Name: "Deny"}, false},
		{common.PermissionOption{OptionID: "allow", Name: "Yes"}, true},
		{common.PermissionOption{Kind: "other", OptionID: "x", Name: "Y"}, false},
	}
	for _, c := range cases {
		if got := approvalOptionApproved(c.opt); got != c.want {
			t.Errorf("approvalOptionApproved(%+v) = %v, want %v", c.opt, got, c.want)
		}
	}
}

func TestNormalizeApprovalOptions(t *testing.T) {
	in := []common.PermissionOption{
		{OptionID: "", Name: "blank"},
		{OptionID: "a", Name: ""},
		{OptionID: "b", Name: "B"},
		{OptionID: "c", Name: "C"},
		{OptionID: "d", Name: "D"},
		{OptionID: "e", Name: "E"},
	}
	out := normalizeApprovalOptions(in)
	if len(out) != approvalCardMaxOptions {
		t.Fatalf("options = %d, want cap %d", len(out), approvalCardMaxOptions)
	}
	if out[0].OptionID != "a" || out[0].Name != "a" {
		t.Errorf("nameless option should default its label to the id: %+v", out[0])
	}
}

func TestApprovalRegistryHandledExpiry(t *testing.T) {
	r := &approvalRegistry{byTrack: map[string]*pendingApproval{}, byPerm: map[string]string{}, handled: map[string]map[string]string{}}
	r.handled["t"] = map[string]string{"status": "approved", "__at__": time.Now().Add(-approvalHandledTTL - time.Second).Format(time.RFC3339Nano)}
	r.cleanupLocked(time.Now())
	if _, ok := r.handled["t"]; ok {
		t.Error("expired handled entry not cleaned")
	}
}

func TestPermissionPendingSuppressedAfterApprovalCard(t *testing.T) {
	stub, _, _ := setupApproval(t, nil)
	robot, robotCleanup := stubRobotServer(t, &sentCapture{})
	defer robotCleanup()
	_ = robot

	if !PushPermissionRequest("s1", "T", samplePermReq()) {
		t.Fatal("approval card not delivered")
	}
	// Same-session permission_pending now returns true (claiming the notify)
	// without emitting a second Markdown message.
	if !PushSessionEvent("s1", "permission_pending", "T", "", "/p", "Bash", "{}") {
		t.Error("expected permission_pending suppressed by the approval card")
	}
	captures := stub.snapshotCreates()
	if len(captures) != 1 {
		t.Errorf("unexpected extra cards: %d", len(captures))
	}

	// A different session is unaffected.
	if PushSessionEvent("other", "permission_pending", "T", "", "/p", "Bash", "{}") {
		t.Error("other session should not claim the suppression")
	}
}

// setupApprovalPublic exercises the shared public interaction template (the
// default when approval_card_template_id is empty).
func setupApprovalPublic(t *testing.T) (*cardStub, *Manager, *approvalBridge, *[]string) {
	t.Helper()
	stub, mgr, bridge := setupApproval(t, func(c *model.DingTalkConfig) { c.ApprovalCardTemplateID = "" })
	var sends []string
	bridge.mockSessionMessenger.SendMessageFn = func(_, m string, _ []model.FileEntry) error {
		sends = append(sends, m)
		return nil
	}
	return stub, mgr, bridge, &sends
}

func publicApprovalReq(track, userID string, params map[string]any) *card.CardRequest {
	return &card.CardRequest{
		OutTrackId: track,
		UserId:     userID,
		CardActionData: card.PrivateCardActionData{
			CardPrivateData: card.CardPrivateData{
				ActionIdList: []string{"permission:form"},
				Params:       params,
			},
		},
	}
}

func TestPushPermissionRequest_PublicTemplateByDefault(t *testing.T) {
	stub, _, _, _ := setupApprovalPublic(t)
	if !PushPermissionRequest("s1", "T", samplePermReq()) {
		t.Fatal("expected the public approval card delivered")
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
	if params["question_id"] != "permission:form" || params["card_status"] != "pending" {
		t.Errorf("public approval pending params wrong: %+v", params)
	}
	if params["form_btn_text"] != "提交选择" || params["question_title"] != "ClawBench | T" {
		t.Errorf("public approval wording wrong: %+v", params)
	}
	desc, _ := params["question_desc"].(string)
	for _, want := range []string{"rm -rf build", "/tmp/x", "点击「取消」将结束本次执行。"} {
		if !strings.Contains(desc, want) {
			t.Errorf("question_desc missing %q:\n%s", want, desc)
		}
	}
	fields := decodePublicForm(t, params["form"].(string))
	if len(fields) != 2 {
		t.Fatalf("fields = %d, want approval+feedback", len(fields))
	}
	if fields[0].Name != "approval" || fields[0].Type != "SELECT" || !fields[0].Required ||
		fields[0].Label != "请选择操作" {
		t.Errorf("approval field wrong: %+v", fields[0])
	}
	if len(fields[0].Options) != 2 ||
		fields[0].Options[0]["value"] != "allow-1" || fields[0].Options[0]["text"] != "Allow once" ||
		fields[0].Options[1]["value"] != "reject-1" {
		t.Errorf("approval options must carry raw ACP option ids: %+v", fields[0].Options)
	}
	if fields[1].Name != "feedback" || fields[1].Type != "TEXT" || fields[1].Required {
		t.Errorf("feedback field wrong: %+v", fields[1])
	}
}

func TestApprovalCallback_PublicApproveWithFeedback(t *testing.T) {
	stub, mgr, bridge, sends := setupApprovalPublic(t)
	PushPermissionRequest("s1", "T", samplePermReq())
	track := firstApprovalTrack(t, stub)

	resp := mgr.onApprovalCallback(context.Background(), publicApprovalReq(track, "u1",
		map[string]any{"form": map[string]any{
			"approval": map[string]any{"index": float64(0), "value": "allow-1"},
			"feedback": "只跑这一次",
		}}))
	if len(bridge.calls) != 1 || bridge.calls[0].optionID != "allow-1" || bridge.calls[0].cancelled {
		t.Fatalf("bridge calls = %+v", bridge.calls)
	}
	if len(*sends) != 1 || !strings.Contains((*sends)[0], "补充说明：只跑这一次") {
		t.Errorf("feedback note not sent: %q", *sends)
	}
	params := resp.CardData.CardParamMap
	if params["card_status"] != "submitted" || params["question_id"] != "readonly" ||
		params["form_btn_text"] != "已允许" || params["form"] != `{"fields":[]}` {
		t.Errorf("terminal params wrong: %+v", params)
	}

	// Retry replays without re-resolving.
	resp2 := mgr.onApprovalCallback(context.Background(), publicApprovalReq(track, "u1",
		map[string]any{"form": map[string]any{"approval": map[string]any{"value": "allow-1"}}}))
	if len(bridge.calls) != 1 {
		t.Errorf("retry must not re-submit, calls = %d", len(bridge.calls))
	}
	if resp2.CardData.CardParamMap["card_status"] != "submitted" {
		t.Errorf("retry replay wrong: %+v", resp2.CardData.CardParamMap)
	}
}

func TestApprovalCallback_PublicRejectWithFormJSONString(t *testing.T) {
	stub, mgr, bridge, _ := setupApprovalPublic(t)
	PushPermissionRequest("s1", "T", samplePermReq())
	track := firstApprovalTrack(t, stub)

	resp := mgr.onApprovalCallback(context.Background(), publicApprovalReq(track, "u1",
		map[string]any{"form": `{"approval":"reject-1"}`}))
	if len(bridge.calls) != 1 || bridge.calls[0].optionID != "reject-1" {
		t.Fatalf("bridge calls = %+v", bridge.calls)
	}
	if resp.CardData.CardParamMap["form_btn_text"] != "已拒绝" {
		t.Errorf("status text = %q", resp.CardData.CardParamMap["form_btn_text"])
	}
}

func TestApprovalCallback_PublicInvalidKeepsPending(t *testing.T) {
	stub, mgr, bridge, _ := setupApprovalPublic(t)
	PushPermissionRequest("s1", "T", samplePermReq())
	track := firstApprovalTrack(t, stub)

	// Option value outside the known ids.
	resp := mgr.onApprovalCallback(context.Background(), publicApprovalReq(track, "u1",
		map[string]any{"form": map[string]any{"approval": map[string]any{"index": float64(0), "value": "bogus"}}}))
	if len(bridge.calls) != 0 {
		t.Error("invalid option must not respond")
	}
	if resp.CardData.CardParamMap["card_status"] != "pending" {
		t.Errorf("card must stay pending: %+v", resp.CardData.CardParamMap)
	}
	if resp.CardData.CardParamMap["lastMessage"] != "请先选择一项再提交。" {
		t.Errorf("invalid prompt missing: %+v", resp.CardData.CardParamMap)
	}
	// The public template renders question_desc, not lastMessage. A hint
	// written only to the latter leaves the button looking dead.
	if desc := resp.CardData.CardParamMap["question_desc"]; !strings.Contains(desc, "请先选择一项再提交。") {
		t.Errorf("invalid prompt must be visible in the card body: %q", desc)
	}

	// Suspicious params key alongside the form.
	resp = mgr.onApprovalCallback(context.Background(), publicApprovalReq(track, "u1",
		map[string]any{"form": map[string]any{"approval": "allow-1"}, "actionId": "x"}))
	if len(bridge.calls) != 0 || resp.CardData.CardParamMap["card_status"] != "pending" {
		t.Errorf("suspicious params must keep pending: calls=%+d params=%+v", len(bridge.calls), resp.CardData.CardParamMap)
	}

	// A different action id is not a form submit.
	other := publicApprovalReq(track, "u1", map[string]any{"form": map[string]any{"approval": "allow-1"}})
	other.CardActionData.CardPrivateData.ActionIdList = []string{"permission:whatever"}
	resp = mgr.onApprovalCallback(context.Background(), other)
	if len(bridge.calls) != 0 || resp.CardData.CardParamMap["card_status"] != "pending" {
		t.Errorf("foreign action must keep pending: calls=%d params=%+v", len(bridge.calls), resp.CardData.CardParamMap)
	}
}

func TestApprovalCallback_PublicCancel(t *testing.T) {
	stub, mgr, bridge, sends := setupApprovalPublic(t)
	stops := 0
	bridge.mockSessionMessenger.stopFn = func(string) (bool, int, error) {
		stops++
		return true, 0, nil
	}
	PushPermissionRequest("s1", "T", samplePermReq())
	track := firstApprovalTrack(t, stub)

	resp := mgr.onApprovalCallback(context.Background(), publicApprovalReq(track, "u1",
		map[string]any{"user_cancel": true}))
	if stops != 1 {
		t.Errorf("StopAndClearSession calls = %d, want 1", stops)
	}
	if len(bridge.calls) != 0 || len(*sends) != 0 {
		t.Errorf("cancel must not respond or send: calls=%+v sends=%q", bridge.calls, *sends)
	}
	params := resp.CardData.CardParamMap
	if params["card_status"] != "submitted" || params["form_btn_text"] != "正在结束本次执行。" ||
		!strings.Contains(params["question_desc"], "正在结束本次执行。") {
		t.Errorf("cancel terminal params wrong: %+v", params)
	}

	// Retry replays the handled state; the stop runs once.
	resp2 := mgr.onApprovalCallback(context.Background(), publicApprovalReq(track, "u1",
		map[string]any{"user_cancel": "true"}))
	if stops != 1 {
		t.Errorf("retry must not re-stop, calls = %d", stops)
	}
	if resp2.CardData.CardParamMap["card_status"] != "submitted" {
		t.Errorf("retry replay wrong: %+v", resp2.CardData.CardParamMap)
	}
}

func TestApprovalCallback_UnknownTrackResolvedHint(t *testing.T) {
	_, mgr, bridge := setupApproval(t, nil)
	resolved := common.T("PushAskCardResolved")

	resp := mgr.onApprovalCallback(context.Background(), approvalCallbackReq("clawbench-appr-stale", "u1", "0"))
	params := resp.CardData.CardParamMap
	if params["status"] != "handled" || params["card_status"] != "expired" {
		t.Errorf("stale card not locked to terminal state: %+v", params)
	}
	if params["lastMessage"] != resolved || params["result"] != resolved {
		t.Errorf("stale card must show interactionResolved hint: %+v", params)
	}
	if len(bridge.calls) != 0 {
		t.Error("stale card must not submit")
	}
	// Web-handled requests keep their distinct wording (checked elsewhere),
	// so a stale card's generic resolved text must differ from it.
	if resolved == common.T("PushApprovalHandledElsewhere") {
		t.Error("resolved hint must be distinct from the web-handled wording")
	}
	// Replay is identical: the stale card is locked, not re-evaluated.
	resp2 := mgr.onApprovalCallback(context.Background(), approvalCallbackReq("clawbench-appr-stale", "u1", "0"))
	if resp2.CardData.CardParamMap["lastMessage"] != resolved {
		t.Errorf("stale replay changed: %+v", resp2.CardData.CardParamMap)
	}
}

func TestApprovalCallback_OperatorMismatchOwnerHint(t *testing.T) {
	stub, mgr, bridge := setupApproval(t, nil)
	PushPermissionRequest("s1", "T", samplePermReq())
	track := firstApprovalTrack(t, stub)

	resp := mgr.onApprovalCallback(context.Background(), approvalCallbackReq(track, "evil-u", "0"))
	params := resp.CardData.CardParamMap
	if params["lastMessage"] != common.T("PushInteractionOwner") {
		t.Errorf("wrong-clicker hint = %q, want interactionOwner", params["lastMessage"])
	}
	if params["status"] != "pending" {
		t.Errorf("wrong clicker must keep card pending: %+v", params)
	}
	if len(bridge.calls) != 0 {
		t.Error("wrong clicker must not submit")
	}
	// The owner can still act on the same card.
	if resp2 := mgr.onApprovalCallback(context.Background(), approvalCallbackReq(track, "u1", "0")); resp2.CardData.CardParamMap["status"] != "approved" {
		t.Errorf("owner callback status = %q", resp2.CardData.CardParamMap["status"])
	}
}

func TestApprovalCallback_LegacyInvalidOptionKeepsPending(t *testing.T) {
	stub, mgr, bridge := setupApproval(t, nil)
	PushPermissionRequest("s1", "T", samplePermReq())
	track := firstApprovalTrack(t, stub)

	resp := mgr.onApprovalCallback(context.Background(), approvalCallbackReq(track, "u1", "7"))
	params := resp.CardData.CardParamMap
	if params["status"] != "pending" {
		t.Errorf("invalid option must keep card pending: %+v", params)
	}
	if params["lastMessage"] != common.T("PushAskAnswerRequired") {
		t.Errorf("validation hint = %q", params["lastMessage"])
	}
	if len(bridge.calls) != 0 {
		t.Error("invalid option must not submit")
	}
}

func TestApprovalCallback_NoBridgeNotReady(t *testing.T) {
	stub, mgr, _ := setupApproval(t, nil)
	PushPermissionRequest("s1", "T", samplePermReq())
	track := firstApprovalTrack(t, stub)

	orig := sessionMessenger
	sessionMessenger = nil
	defer func() { sessionMessenger = orig }()

	resp := mgr.onApprovalCallback(context.Background(), approvalCallbackReq(track, "u1", "0"))
	params := resp.CardData.CardParamMap
	if params["status"] != "pending" {
		t.Errorf("unavailable responder must keep card pending: %+v", params)
	}
	if params["lastMessage"] != common.T("PushInteractionNotReady") {
		t.Errorf("not-ready hint = %q", params["lastMessage"])
	}
}

func TestApprovalCallback_IndexValueMismatchKeepsPending(t *testing.T) {
	stub, mgr, bridge, _ := setupApprovalPublic(t)
	PushPermissionRequest("s1", "T", samplePermReq())
	track := firstApprovalTrack(t, stub)

	// index=1 names the reject option, but the callback claims allow-1.
	// Qoder's permissionAnswer rejects this; we must not flip the card to
	// approved on the strength of a tampered value.
	resp := mgr.onApprovalCallback(context.Background(), publicApprovalReq(track, "u1",
		map[string]any{"form": map[string]any{
			"approval": map[string]any{"index": float64(1), "value": "allow-1"},
		}}))
	if len(bridge.calls) != 0 {
		t.Errorf("mismatched index/value must not submit: %+v", bridge.calls)
	}
	params := resp.CardData.CardParamMap
	if params["card_status"] != "pending" || params["lastMessage"] != common.T("PushAskAnswerRequired") {
		t.Errorf("mismatched index/value must keep pending with hint: %+v", params)
	}
	// The same card still accepts a legitimate callback.
	resp2 := mgr.onApprovalCallback(context.Background(), publicApprovalReq(track, "u1",
		map[string]any{"form": map[string]any{
			"approval": map[string]any{"index": float64(1), "value": "reject-1"},
		}}))
	if resp2.CardData.CardParamMap["form_btn_text"] != "已拒绝" || len(bridge.calls) != 1 {
		t.Errorf("legitimate callback failed: params=%+v calls=%+v", resp2.CardData.CardParamMap, bridge.calls)
	}
}

func TestApprovalCallback_FeedbackSurfacedInSubmittedCard(t *testing.T) {
	stub, mgr, _, _ := setupApprovalPublic(t)
	PushPermissionRequest("s1", "T", samplePermReq())
	track := firstApprovalTrack(t, stub)

	feedback := "只跑这一次"
	resp := mgr.onApprovalCallback(context.Background(), publicApprovalReq(track, "u1",
		map[string]any{"form": map[string]any{
			"approval": map[string]any{"index": float64(0), "value": "allow-1"},
			"feedback": feedback,
		}}))
	note := common.T("PushApprovalFeedbackNote", map[string]any{"Text": feedback})
	params := resp.CardData.CardParamMap
	if !strings.Contains(params["question_desc"], note) {
		t.Errorf("feedback missing from submitted card desc: %q", params["question_desc"])
	}
	// Replay from handled state must retain the note.
	resp2 := mgr.onApprovalCallback(context.Background(), publicApprovalReq(track, "u1",
		map[string]any{"form": map[string]any{"approval": "allow-1"}}))
	if !strings.Contains(resp2.CardData.CardParamMap["question_desc"], note) {
		t.Errorf("feedback lost on replay: %q", resp2.CardData.CardParamMap["question_desc"])
	}
}

func TestApprovalCallback_RejectReplayAfterApprove(t *testing.T) {
	stub, mgr, bridge := setupApproval(t, nil)
	PushPermissionRequest("s1", "T", samplePermReq())
	track := firstApprovalTrack(t, stub)

	first := mgr.onApprovalCallback(context.Background(), approvalCallbackReq(track, "u1", "0"))
	if first.CardData.CardParamMap["status"] != "approved" {
		t.Fatalf("first status = %q", first.CardData.CardParamMap["status"])
	}
	// A replayed click choosing reject must not flip an approved card.
	second := mgr.onApprovalCallback(context.Background(), approvalCallbackReq(track, "u1", "1"))
	if second.CardData.CardParamMap["status"] != "approved" {
		t.Errorf("replay flipped status = %q", second.CardData.CardParamMap["status"])
	}
	if len(bridge.calls) != 1 {
		t.Errorf("replay must not re-submit, calls = %d", len(bridge.calls))
	}
}

func TestPendingApprovalsForUser_Multiple(t *testing.T) {
	// The approval registry is process-global and other tests leave live
	// entries; isolate it so this test counts only its own two cards.
	origReg := approvals
	approvals = &approvalRegistry{
		byTrack: map[string]*pendingApproval{},
		byPerm:  map[string]string{},
		handled: map[string]map[string]string{},
	}
	defer func() { approvals = origReg }()

	stub, _, _ := setupApproval(t, nil)
	if !PushPermissionRequest("s1", "T", samplePermReq()) {
		t.Fatal("first approval card not delivered")
	}
	second := samplePermReq()
	second.PermissionID = "perm_tc-2"
	if !PushPermissionRequest("s1", "T", second) {
		t.Fatal("second approval card not delivered")
	}
	waitFor(t, func() bool { return len(stub.snapshotCreates()) == 2 }, "two approval cards")

	got := pendingApprovalsForUser("u1")
	if len(got) != 2 {
		t.Fatalf("pending approvals = %d, want 2", len(got))
	}
	// Resolving one leaves the other countable.
	PushPermissionResolved("s1", "perm_tc-1")
	got = pendingApprovalsForUser("u1")
	if len(got) != 1 || got[0].PermissionID != "perm_tc-2" {
		t.Errorf("pending after resolve = %+v", got)
	}
}

func TestPushPermissionResolved_PublicExpired(t *testing.T) {
	stub, _, _, _ := setupApprovalPublic(t)
	PushPermissionRequest("s1", "T", samplePermReq())

	PushPermissionResolved("s1", "perm_tc-1")
	updates := stub.snapshotUpdates()
	if len(updates) != 1 {
		t.Fatalf("card updates = %d, want 1", len(updates))
	}
	payload, _ := updates[0]["cardData"].(map[string]any)
	params, _ := payload["cardParamMap"].(map[string]any)
	if params["card_status"] != "expired" || params["question_id"] != "readonly" {
		t.Errorf("resolved public params wrong: %+v", params)
	}
	if params["form_btn_text"] != "该请求已在其他端处理，卡片已失效。" {
		t.Errorf("handled status text wrong: %+v", params)
	}
	if _, ok := params["form"]; !ok {
		t.Error("terminal card must clear the form")
	}
}
