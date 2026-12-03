package dingtalk

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/push/common"
)

// mirrorMockDB adds the session->person lookup on top of the group-capable
// mock. Without GetSubscribersForSession the mirror would fall back to every
// subscriber, which is exactly what an unbound session must never do.
type mirrorMockDB struct {
	*mockGroupDB
	subsForSession map[string][]common.SubscriberInfo
	lookupErr      error
}

func newMirrorMockDB() *mirrorMockDB {
	return &mirrorMockDB{
		mockGroupDB:    newMockGroupDB(),
		subsForSession: map[string][]common.SubscriberInfo{},
	}
}

func (m *mirrorMockDB) GetSubscribersForSession(sessionID string) ([]common.SubscriberInfo, error) {
	if m.lookupErr != nil {
		return nil, m.lookupErr
	}
	return m.subsForSession[sessionID], nil
}

// mirrorHarness points the DingTalk send endpoints at a local stub and counts
// how many messages went to a group vs a private chat. sendOK=false makes the
// stub answer with an API-level error so the failure path can be asserted.
func mirrorHarness(t *testing.T, mdb common.PushDB, sendOK bool) (groupSends, privateSends *int, bodies *[]string) {
	t.Helper()

	restoreMode := setupPushMode("dingtalk")
	origDB, origMgr := db, GetManager()
	origSend, origGroupSend, origToken := dingtalkRobotSendURL, dingtalkGroupSendURL, dingtalkTokenURL
	t.Cleanup(func() {
		restoreMode()
		db = origDB
		SetManager(origMgr)
		dingtalkRobotSendURL, dingtalkGroupSendURL, dingtalkTokenURL = origSend, origGroupSend, origToken
	})
	db = mdb

	var groups, privates int
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		sent = append(sent, string(body))
		switch {
		case strings.Contains(r.URL.Path, "groupMessages"):
			groups++
		case strings.Contains(r.URL.Path, "oToMessages"):
			privates++
		}
		if sendOK {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"code":"ServerError","message":"boom"}`))
	}))
	t.Cleanup(srv.Close)
	dingtalkRobotSendURL = srv.URL + "/v1.0/robot/oToMessages/batchSend"
	dingtalkGroupSendURL = srv.URL + "/v1.0/robot/groupMessages/send"
	dingtalkTokenURL = srv.URL

	mgr := NewManager(&model.DingTalkConfig{AppKey: "appkey"})
	mgr.started = true
	mgr.cachedToken = "tok"
	mgr.cachedExp = time.Now().Add(time.Hour)
	SetManager(mgr)
	return &groups, &privates, &sent
}

// A desktop message in a session bound to one person lands in that person's
// chat once, with the typed text as the body.
func TestMirrorUserInput_BoundPersonMirrorsOnce(t *testing.T) {
	mdb := newMirrorMockDB()
	mdb.subsForSession["s-bind"] = []common.SubscriberInfo{{UserID: "u1", UserName: "甲"}}
	groups, privates, bodies := mirrorHarness(t, mdb, true)

	if !MirrorUserInput("s-bind", "在桌面继续这个话题", MirrorDesktop) {
		t.Fatal("bound desktop input must be mirrored")
	}
	if *privates != 1 || *groups != 0 {
		t.Fatalf("want exactly one private send and no group send, got private=%d group=%d", *privates, *groups)
	}
	body := (*bodies)[0]
	if !strings.Contains(body, "在桌面继续这个话题") {
		t.Errorf("mirrored body must carry the typed text, got %q", body)
	}
	// Qoder's desktop mirror is one compact `📝[Qoder] <text>` line. A `###`
	// heading makes the echoed prompt louder than the answer it belongs to.
	if !strings.Contains(body, "📝[ClawBench] 在桌面继续这个话题") {
		t.Errorf("mirrored body must use the compact Qoder-style prefix, got %q", body)
	}
	if strings.Contains(body, "### ") {
		t.Errorf("mirrored body must not carry a Markdown heading, got %q", body)
	}
}

// With the session known, the mirror label matches the reply card title:
// `display_name | 会话名`. That tells the reader which session the desktop
// input belongs to without turning the echo into a Markdown heading.
func TestMirrorUserInput_PrefixIncludesSessionTitle(t *testing.T) {
	mdb := newMirrorMockDB()
	mdb.subsForSession["s-title"] = []common.SubscriberInfo{{UserID: "u1"}}
	groups, _, bodies := mirrorHarness(t, mdb, true)
	_ = groups

	origMessenger := sessionMessenger
	defer func() { sessionMessenger = origMessenger }()
	sessionMessenger = &mockSessionMessenger{
		allSessions: []common.SessionInfo{{ID: "s-title", Title: "修复登录"}},
	}

	if !MirrorUserInput("s-title", "git commit push", MirrorDesktop) {
		t.Fatal("bound desktop input must be mirrored")
	}
	if !strings.Contains((*bodies)[0], "📝[ClawBench | 修复登录] git commit push") {
		t.Errorf("prefix must carry the session title, got %q", (*bodies)[0])
	}
}

// The mirror is keyed by the origin the entry point reports. An IM-origin
// message is already in DingTalk; echoing it would make the bot talk to itself.
// A live turn origin from a previous IM turn must not change that.
func TestMirrorUserInput_IMOriginDoesNotEcho(t *testing.T) {
	mdb := newMirrorMockDB()
	mdb.subsForSession["s-bind"] = []common.SubscriberInfo{{UserID: "u1"}}
	groups, privates, bodies := mirrorHarness(t, mdb, true)

	turnOrigins.Store("s-bind", &turnOrigin{sc: chatScope{staffID: "u1"}, at: time.Now()})
	t.Cleanup(func() { turnOrigins.Delete("s-bind") })

	if MirrorUserInput("s-bind", "这条来自钉钉", MirrorIM) {
		t.Fatal("IM-origin input must never be mirrored back to DingTalk")
	}
	if *privates != 0 || *groups != 0 || len(*bodies) != 0 {
		t.Fatalf("IM-origin input must produce no send, got private=%d group=%d bodies=%v", *privates, *groups, *bodies)
	}
}

// An unbound session mirrors nowhere, even though other users subscribe to
// push notifications (the sessionPushTargets broadcast fallback must not leak
// into the mirror).
func TestMirrorUserInput_UnboundSessionDoesNothing(t *testing.T) {
	mdb := newMirrorMockDB()
	mdb.getFn = func() ([]common.SubscriberInfo, error) {
		return []common.SubscriberInfo{{UserID: "someone-else"}}, nil
	}
	groups, privates, bodies := mirrorHarness(t, mdb, true)

	if MirrorUserInput("s-unbound", "桌面消息", MirrorDesktop) {
		t.Fatal("unbound session must not mirror")
	}
	if *privates != 0 || *groups != 0 || len(*bodies) != 0 {
		t.Fatalf("unbound session produced sends: private=%d group=%d bodies=%v", *privates, *groups, *bodies)
	}
}

// A group binding addresses the group conversation itself. Its members must
// not each receive a private copy just because they once spoke in the group.
func TestMirrorUserInput_GroupBindingTargetsGroupNotMembers(t *testing.T) {
	mdb := newMirrorMockDB()
	mdb.groups["cid-g"] = "研发大群"
	mdb.synced["cid-g"] = "s-group"
	mdb.members["cid-g"] = map[string]string{"u1": "甲", "u2": "乙"}
	groups, privates, bodies := mirrorHarness(t, mdb, true)

	if !MirrorUserInput("s-group", "群里继续", MirrorDesktop) {
		t.Fatal("group-bound desktop input must be mirrored")
	}
	if *groups != 1 || *privates != 0 {
		t.Fatalf("want one group send and zero private sends, got group=%d private=%d", *groups, *privates)
	}
	if !strings.Contains((*bodies)[0], "cid-g") {
		t.Errorf("group send must address the group conversation, got %q", (*bodies)[0])
	}
}

// The assistant reply is not sent by the mirror: the existing session-event
// push delivers it once to the same bound chat.
func TestMirrorUserInput_ReplyMirrorsOnce(t *testing.T) {
	mdb := newMirrorMockDB()
	mdb.subsForSession["s-reply"] = []common.SubscriberInfo{{UserID: "u1"}}
	groups, privates, bodies := mirrorHarness(t, mdb, true)
	turnOrigins.Delete("s-reply")

	if !PushSessionEvent("s-reply", "completed", "会话标题", "答案全文", "/p", "", "") {
		t.Fatal("bound session reply must be delivered")
	}
	if *privates != 1 || *groups != 0 {
		t.Fatalf("want exactly one reply send, got private=%d group=%d", *privates, *groups)
	}
	if !strings.Contains((*bodies)[0], "答案全文") {
		t.Errorf("reply body must carry the answer, got %q", (*bodies)[0])
	}
}

// Missing targets and failed sends are safe no-ops: nothing panics, nothing is
// reported as delivered.
func TestMirrorUserInput_NoTargetAndFailedSendAreSafe(t *testing.T) {
	t.Run("nil manager", func(t *testing.T) {
		mdb := newMirrorMockDB()
		mdb.subsForSession["s-x"] = []common.SubscriberInfo{{UserID: "u1"}}
		mirrorHarness(t, mdb, true)
		SetManager(nil)
		if MirrorUserInput("s-x", "hi", MirrorDesktop) {
			t.Error("no manager must not report delivered")
		}
	})

	t.Run("nil db", func(t *testing.T) {
		mirrorHarness(t, nil, true)
		if MirrorUserInput("s-x", "hi", MirrorDesktop) {
			t.Error("no db must not report delivered")
		}
	})

	t.Run("lookup error", func(t *testing.T) {
		mdb := newMirrorMockDB()
		mdb.lookupErr = errTestFailure
		_, privates, _ := mirrorHarness(t, mdb, true)
		if MirrorUserInput("s-x", "hi", MirrorDesktop) {
			t.Error("a failed binding lookup must not report delivered")
		}
		if *privates != 0 {
			t.Error("a failed binding lookup must not send anything")
		}
	})

	t.Run("send rejected", func(t *testing.T) {
		mdb := newMirrorMockDB()
		mdb.subsForSession["s-x"] = []common.SubscriberInfo{{UserID: "u1"}}
		_, privates, _ := mirrorHarness(t, mdb, false)
		if MirrorUserInput("s-x", "hi", MirrorDesktop) {
			t.Error("a rejected send must not report delivered")
		}
		if *privates != 1 {
			t.Errorf("the send should still have been attempted once, got %d", *privates)
		}
	})

	t.Run("empty text", func(t *testing.T) {
		mdb := newMirrorMockDB()
		mdb.subsForSession["s-x"] = []common.SubscriberInfo{{UserID: "u1"}}
		_, privates, _ := mirrorHarness(t, mdb, true)
		if MirrorUserInput("s-x", "  ", MirrorDesktop) {
			t.Error("blank input must not be mirrored")
		}
		if *privates != 0 {
			t.Error("blank input must not send anything")
		}
	})
}
