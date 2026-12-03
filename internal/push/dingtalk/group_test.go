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

// mockGroupDB adds the conversation-scoped store on top of the ordinary push
// mock so the group path can be exercised without a database.
type mockGroupDB struct {
	*mockDBWithCallback

	mu      sync.Mutex
	groups  map[string]string            // conversationID -> group name
	last    map[string]string            // conversationID -> sessionID
	bound   map[string]string            // conversationID -> sessionID
	synced  map[string]string            // conversationID -> explicit @ sessionID
	members map[string]map[string]string // conversationID -> userID -> name
}

func newMockGroupDB() *mockGroupDB {
	return &mockGroupDB{
		mockDBWithCallback: &mockDBWithCallback{
			upsertFn: func(_, _, _, _ string) error { return nil },
		},
		groups:  map[string]string{},
		last:    map[string]string{},
		bound:   map[string]string{},
		synced:  map[string]string{},
		members: map[string]map[string]string{},
	}
}

func (g *mockGroupDB) UpsertGroupTarget(conversationID, groupName string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.groups[conversationID] = groupName
	return nil
}

func (g *mockGroupDB) RecordGroupMember(conversationID, userID, userName string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.members[conversationID] == nil {
		g.members[conversationID] = map[string]string{}
	}
	g.members[conversationID][userID] = userName
	return nil
}

func (g *mockGroupDB) GetGroupBoundSessionID(conversationID string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.bound[conversationID], nil
}

func (g *mockGroupDB) SetGroupBoundSessionID(conversationID, sessionID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.bound[conversationID] = sessionID
	return nil
}

func (g *mockGroupDB) ClearGroupBoundSessionID(conversationID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.bound, conversationID)
	return nil
}

func (g *mockGroupDB) GetGroupLastSessionID(conversationID string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.last[conversationID], nil
}

func (g *mockGroupDB) SetGroupLastSessionID(conversationID, sessionID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.last[conversationID] = sessionID
	return nil
}

func (g *mockGroupDB) SetGroupSyncSessionID(conversationID, sessionID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.synced[conversationID] = sessionID
	return nil
}

func (g *mockGroupDB) GroupsForSession(sessionID string) ([]common.GroupTargetInfo, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []common.GroupTargetInfo
	for cid, name := range g.groups {
		// Only an explicit @ session enables group↔UI sync.
		if g.synced[cid] == sessionID {
			out = append(out, common.GroupTargetInfo{ConversationID: cid, GroupName: name})
		}
	}
	return out, nil
}

func (g *mockGroupDB) GroupMembers(conversationID string) ([]common.SubscriberInfo, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []common.SubscriberInfo
	for uid, name := range g.members[conversationID] {
		out = append(out, common.SubscriberInfo{UserID: uid, UserName: name})
	}
	return out, nil
}

// groupMessage builds a group callback. DingTalk strips the "@机器人" token out
// of text.content itself, so the text arrives as typed after the mention.
func groupMessage(convID, staffID, nick, text string, mentioned bool) *chatbot.BotCallbackDataModel {
	return &chatbot.BotCallbackDataModel{
		ConversationType:  convTypeGroup,
		ConversationId:    convID,
		ConversationTitle: "研发大群",
		SenderStaffId:     staffID,
		SenderNick:        nick,
		IsInAtList:        mentioned,
		SessionWebhook:    "https://example.invalid/webhook",
		MsgId:             "msg-" + staffID,
		Text:              chatbot.BotCallbackDataTextModel{Content: text},
	}
}

// A group is scoped by its conversation, never by whoever happens to speak.
// The speaker's nick is display text; it cannot become a pairing identity.
func TestGroupScopeUsesConversationNotSpeaker(t *testing.T) {
	a := chatScope{staffID: "staff-a", conversationID: "cid-shared", nick: "甲"}
	b := chatScope{staffID: "staff-b", conversationID: "cid-shared", nick: "乙"}
	for _, sc := range []chatScope{a, b} {
		key, kind := pairKeyForScope(sc)
		if key != "group:cid-shared" || kind != pairingKindGroup {
			t.Errorf("a group must key on its conversation, got %q/%q", key, kind)
		}
		if sc.cacheKey() != "group:cid-shared" {
			t.Errorf("a group cache key must be conversation-scoped, got %q", sc.cacheKey())
		}
	}
	key, kind := pairKeyForScope(dmScope("staff-a"))
	if key != "person:staff-a" || kind != pairingKindPerson {
		t.Errorf("a person must key on their staff id, got %q/%q", key, kind)
	}
	if key == "group:cid-shared" {
		t.Error("a group and a person must never share a pairing key")
	}
}

// The turn origin drives approval-card delivery: only a group turn records a
// requester, and that requester is the single card recipient.
func TestGroupTurnOriginCarriesRequesterOnlyForGroups(t *testing.T) {
	const sid = "s-origin-test"
	t.Cleanup(func() { turnOrigins.Delete(sid) })

	setTurnOrigin(sid, chatScope{staffID: "staff-a", conversationID: "cid-origin", nick: "甲"})
	cid, requester := groupTurnOf(sid)
	if cid != "cid-origin" || requester != "staff-a" {
		t.Errorf("group turn origin = %q/%q, want cid-origin/staff-a", cid, requester)
	}

	setTurnOrigin(sid, dmScope("staff-b"))
	cid, requester = groupTurnOf(sid)
	if cid != "" || requester != "" {
		t.Errorf("a single-chat turn must not look like a group turn, got %q/%q", cid, requester)
	}
}

func TestGroupMessageWithoutMentionIsIgnored(t *testing.T) {
	origDB, origMessenger := db, sessionMessenger
	defer func() { db, sessionMessenger = origDB, origMessenger }()

	gdb := newMockGroupDB()
	db = gdb
	var sent []string
	sessionMessenger = &mockSessionMessenger{
		SendMessageFn: func(sid, _ string, _ []model.FileEntry) error {
			sent = append(sent, sid)
			return nil
		},
	}

	mgr := &Manager{}
	// Chatter between members that never mentions the bot must not reach any
	// session, and must not even register the group.
	if _, err := mgr.onChatBotMessage(context.Background(), groupMessage("cid-1", "staff-a", "甲", "午饭吃什么", false)); err != nil {
		t.Fatalf("callback: %v", err)
	}
	if len(sent) != 0 {
		t.Errorf("unmentioned group chatter must not be delivered, got %v", sent)
	}
	gdb.mu.Lock()
	registered := len(gdb.groups)
	gdb.mu.Unlock()
	if registered != 0 {
		t.Error("an ignored group message must not create a group target row")
	}
}

// The whole group shares one session: two different members' messages must
// land in the same ClawBench conversation, not one session per person.
func TestGroupMembersShareOneSession(t *testing.T) {
	origDB, origMessenger := db, sessionMessenger
	defer func() { db, sessionMessenger = origDB, origMessenger }()

	db = newMockGroupDB()
	sessionID := "aaaa1111-2222-3333-4444-555566667777"
	// The group already has a session (its first turn picked one); every later
	// member speaks into that same conversation.
	if err := db.(*mockGroupDB).SetGroupLastSessionID("cid-2", sessionID); err != nil {
		t.Fatal(err)
	}
	var targets []string
	var texts []string
	sessionMessenger = &mockSessionMessenger{
		allSessions: []common.SessionInfo{{ID: sessionID, Title: "群会话"}},
		SendMessageFn: func(sid, msg string, _ []model.FileEntry) error {
			targets = append(targets, sid)
			texts = append(texts, msg)
			return nil
		},
	}

	mgr := &Manager{}
	for _, m := range []*chatbot.BotCallbackDataModel{
		groupMessage("cid-2", "staff-a", "甲", "帮我看看构建为什么挂了", true),
		groupMessage("cid-2", "staff-b", "乙", "顺便也看下测试", true),
	} {
		if _, err := mgr.onChatBotMessage(context.Background(), m); err != nil {
			t.Fatalf("callback: %v", err)
		}
	}

	if len(targets) != 2 {
		t.Fatalf("expected two deliveries, got %v", targets)
	}
	if targets[0] != targets[1] || targets[0] != sessionID {
		t.Errorf("group members must share one session, got %v", targets)
	}
	// The model still needs to tell the speakers apart.
	if !strings.Contains(texts[0], "甲") || !strings.Contains(texts[1], "乙") {
		t.Errorf("group turns must name the speaker, got %q / %q", texts[0], texts[1])
	}
}

// A group's /bind pin is conversation-scoped: pinning in the group must not
// move any individual member's private default target.
func TestGroupBindIsConversationScoped(t *testing.T) {
	origDB, origMessenger := db, sessionMessenger
	defer func() { db, sessionMessenger = origDB, origMessenger }()

	gdb := newMockGroupDB()
	db = gdb
	pinned := "bbbb1111-2222-3333-4444-555566667777"
	sessionMessenger = &mockSessionMessenger{
		allSessions: []common.SessionInfo{
			{ID: pinned, Title: "要绑定的会话"},
			{ID: "cccc1111-2222-3333-4444-555566667777", Title: "另一个"},
		},
	}

	mgr := &Manager{}
	data := groupMessage("cid-3", "staff-a", "甲", "/bind 1", true)
	if _, err := mgr.onChatBotMessage(context.Background(), data); err != nil {
		t.Fatalf("callback: %v", err)
	}

	gdb.mu.Lock()
	groupBound := gdb.bound["cid-3"]
	gdb.mu.Unlock()
	if groupBound != pinned {
		t.Errorf("group /bind must pin the conversation's target, got %q", groupBound)
	}
}

// The card space of a group turn is the group itself (IM_GROUP.<cid>), which is
// what makes the streamed answer readable by everyone instead of private.
func TestGroupCardUsesGroupSpace(t *testing.T) {
	stub := withCardStub(t)
	setupPushMode("dingtalk")
	mgr := startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s", AiCardTemplateID: "ai-tpl"})
	t.Cleanup(func() { streamCards.drop("s-grp", streamCards.get("s-grp")) })

	WatchStreamCard("s-grp", chatTarget{conversationID: "cid-9", userID: "staff-a"}, "ClawBench | 群")
	StreamDelta("s-grp", "答案")
	waitFor(t, func() bool { return len(stub.snapshotCreates()) == 1 }, "group card create")

	body, err := json.Marshal(stub.snapshotCreates()[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "IM_GROUP.cid-9") {
		t.Errorf("group card must be delivered into the group space, got %s", body)
	}
	if strings.Contains(string(body), "IM_ROBOT.staff-a") {
		t.Error("a group turn must not deliver its shared card into a private space")
	}
	_ = mgr
}

// The group gets ONE copy of the result; members are not each DM'd the same
// answer.
func TestGroupTerminalPushSendsOnceToGroup(t *testing.T) {
	origDB, origChecker := db, clientChecker
	defer func() { db, clientChecker = origDB, origChecker }()
	restoreMode := setupPushMode("dingtalk")
	defer restoreMode()
	RegisterClientChecker(&mockClientChecker{hasConnected: false})

	gdb := newMockGroupDB()
	gdb.groups["cid-10"] = "研发大群"
	gdb.synced["cid-10"] = "s-grp-term"
	gdb.members["cid-10"] = map[string]string{"staff-a": "甲", "staff-b": "乙"}
	db = gdb

	var groupSends, privateSends int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		switch {
		case strings.Contains(r.URL.Path, "groupMessages"):
			groupSends++
		case strings.Contains(r.URL.Path, "oToMessages"):
			privateSends++
			t.Logf("private send: %s", body)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	origSend, origGroupSend, origToken := dingtalkRobotSendURL, dingtalkGroupSendURL, dingtalkTokenURL
	dingtalkRobotSendURL = srv.URL + "/v1.0/robot/oToMessages/batchSend"
	dingtalkGroupSendURL = srv.URL + "/v1.0/robot/groupMessages/send"
	dingtalkTokenURL = srv.URL
	defer func() {
		dingtalkRobotSendURL, dingtalkGroupSendURL, dingtalkTokenURL = origSend, origGroupSend, origToken
	}()

	mgr := NewManager(&model.DingTalkConfig{AppKey: "app"})
	mgr.started = true
	mgr.cachedToken = "tok"
	mgr.cachedExp = time.Now().Add(time.Hour)
	origMgr := GetManager()
	SetManager(mgr)
	defer SetManager(origMgr)

	setTurnOrigin("s-grp-term", chatScope{staffID: "staff-a", conversationID: "cid-10", nick: "甲"})

	if !PushSessionEvent("s-grp-term", "completed", "群会话", "答案全文", "/p", "", "") {
		t.Fatal("group terminal push must report delivered")
	}
	if groupSends != 1 {
		t.Errorf("the group must receive exactly one copy, got %d", groupSends)
	}
	if privateSends != 0 {
		t.Errorf("members must not each get a private copy, got %d", privateSends)
	}
}

// A group that never picked a session gets the same hint a first-time DM gets;
// the conversation scope must not invent a target or drop the message.
func TestGroupWithoutTargetAsksToPickSession(t *testing.T) {
	origDB, origMessenger := db, sessionMessenger
	defer func() { db, sessionMessenger = origDB, origMessenger }()

	db = newMockGroupDB()
	var sent []string
	sessionMessenger = &mockSessionMessenger{
		allSessions: []common.SessionInfo{{ID: "dddd1111-2222-3333-4444-555566667777", Title: "T"}},
		SendMessageFn: func(sid, _ string, _ []model.FileEntry) error {
			sent = append(sent, sid)
			return nil
		},
	}

	var reply string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		reply = string(body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	data := groupMessage("cid-11", "staff-a", "甲", "第一次在群里提问", true)
	data.SessionWebhook = srv.URL
	if _, err := (&Manager{}).onChatBotMessage(context.Background(), data); err != nil {
		t.Fatalf("callback: %v", err)
	}
	if len(sent) != 0 {
		t.Errorf("no session was chosen yet, nothing must be delivered: %v", sent)
	}
	if !strings.Contains(replyText(t, reply), common.T("PushNoSessionSelected")) {
		t.Errorf("the group must be told to pick a session, got %q", reply)
	}
}
