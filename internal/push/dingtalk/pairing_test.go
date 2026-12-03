package dingtalk

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/push/common"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/card"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"
)

// fakePairingStore is the gate's persistence without a database. The recorded
// rows are guarded because the replay the gate schedules runs on its own
// goroutine.
type fakePairingStore struct {
	mu       sync.Mutex
	rows     map[string]PairingRecord
	failGet  error
	upserted []string
	statuses []string
}

func newFakePairingStore() *fakePairingStore {
	return &fakePairingStore{rows: map[string]PairingRecord{}}
}

func (f *fakePairingStore) GetPairing(pairKey string) (PairingRecord, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failGet != nil {
		return PairingRecord{}, false, f.failGet
	}
	row, ok := f.rows[pairKey]
	return row, ok, nil
}

func (f *fakePairingStore) UpsertPairing(rec PairingRecord) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.upserted = append(f.upserted, rec.PairKey)
	existing, ok := f.rows[rec.PairKey]
	switch {
	case !ok:
		rec.Status = "pending"
	case existing.Status == "approved":
		// The decision wins, mirroring the service rule: an approved scope that
		// keeps messaging must not be re-gated by its own refresh.
		rec.Status = existing.Status
	default:
		rec.Status = existing.Status
	}
	// SQLite fills updated_at on write; the gate's re-ask window reads it, so a
	// fake that leaves it zero makes every request look ancient.
	if rec.UpdatedAt.IsZero() {
		rec.UpdatedAt = time.Now()
	}
	f.rows[rec.PairKey] = rec
	return nil
}

func (f *fakePairingStore) RefreshPairingNames(rec PairingRecord) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	existing, ok := f.rows[rec.PairKey]
	if !ok || existing.Status != "pending" {
		return nil
	}
	if rec.RequesterName != "" {
		existing.RequesterName = rec.RequesterName
	}
	if rec.GroupName != "" {
		existing.GroupName = rec.GroupName
	}
	f.rows[rec.PairKey] = existing
	return nil
}

func (f *fakePairingStore) SetPairingStatus(pairKey, status string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statuses = append(f.statuses, pairKey+"="+status)
	row := f.rows[pairKey]
	row.Status = status
	f.rows[pairKey] = row
	return nil
}

func (f *fakePairingStore) status(pairKey string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	row, ok := f.rows[pairKey]
	return row.Status, ok
}

// pairingEnv wires a manager whose cards land on one stub server, with a fake
// store and a configured owner.
func pairingEnv(t *testing.T, owners ...string) (*Manager, *fakePairingStore, *bodyCapture) {
	t.Helper()

	store := newFakePairingStore()
	RegisterPairingStore(store)
	t.Cleanup(func() { RegisterPairingStore(nil) })
	// The registry is process-global; start each test with a clean one so a
	// handled card from an earlier test cannot satisfy a stale-card lookup.
	pairing.mu.Lock()
	pairing.holds = map[string]*pairingHold{}
	pairing.cards = map[string]*pendingPairing{}
	pairing.handled = map[string]map[string]string{}
	pairing.mu.Unlock()

	cards := &bodyCapture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		cards.set(body)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(cardReceipt(body))
	}))
	t.Cleanup(srv.Close)

	origCreate, origToken := dingtalkCardCreateURL, dingtalkTokenURL
	dingtalkCardCreateURL, dingtalkTokenURL = srv.URL, srv.URL
	t.Cleanup(func() {
		dingtalkCardCreateURL, dingtalkTokenURL = origCreate, origToken
	})

	mgr := NewManager(&model.DingTalkConfig{AppKey: "robot-k", AppSecret: "s", Users: owners})
	mgr.cachedToken = "test-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)
	mgr.httpClient = srv.Client()
	return mgr, store, cards
}

func pairingData(webhook, staffID, nick string) *chatbot.BotCallbackDataModel {
	return &chatbot.BotCallbackDataModel{
		ConversationType: "1",
		SenderStaffId:    staffID,
		SenderNick:       nick,
		ConversationId:   "conv-" + staffID,
		Msgtype:          "text",
		SessionWebhook:   webhook,
		Text:             chatbot.BotCallbackDataTextModel{Content: "帮我改个 bug"},
	}
}

// With owners configured, a stranger must not reach a session or even be
// subscribed: the gate runs before both.
func TestAdmitStrangerIsFiledAndRefused(t *testing.T) {
	mgr, store, cards := pairingEnv(t, "owner-1")
	hook, texts := webhookStub(t)
	mgr.httpClient = hook.Client()

	data := pairingData(hook.URL, "stranger", "小李")
	allow := mgr.admit(context.Background(), data, chatScope{staffID: "stranger", nick: "小李"}, nil)

	if allow {
		t.Fatal("a stranger must not be admitted before the owner answers")
	}
	if st, ok := store.status("person:stranger"); !ok || st != "pending" {
		t.Errorf("the request must be filed as pending, got %q/%v", st, ok)
	}
	got := texts()
	if len(got) != 1 || !strings.Contains(got[0], common.T("PushPairingRequested")) {
		t.Errorf("the applicant must be told why nothing happened, got %v", got)
	}
	if cards.Len() == 0 {
		t.Error("the owner must be asked")
	}
}

// A configured owner never sees the gate.
func TestAdmitOwnerAlwaysPasses(t *testing.T) {
	mgr, store, _ := pairingEnv(t, "owner-1")
	hook, texts := webhookStub(t)
	mgr.httpClient = hook.Client()

	if !mgr.admit(context.Background(), pairingData(hook.URL, "owner-1", "Owner"),
		chatScope{staffID: "owner-1", nick: "Owner"}, nil) {
		t.Error("an owner must always be admitted")
	}
	if len(store.upserted) != 0 {
		t.Errorf("an owner's message raises no request, got %v", store.upserted)
	}
	if len(texts()) != 0 {
		t.Errorf("an owner is not gated, so nothing is replied, got %v", texts())
	}
}

// Once approved, the scope is open — and the approval does not depend on the
// card still being alive.
func TestAdmitApprovedScopePasses(t *testing.T) {
	mgr, store, _ := pairingEnv(t, "owner-1")
	hook, texts := webhookStub(t)
	mgr.httpClient = hook.Client()
	store.rows["person:stranger"] = PairingRecord{PairKey: "person:stranger", Status: "approved"}

	if !mgr.admit(context.Background(), pairingData(hook.URL, "stranger", "小李"),
		chatScope{staffID: "stranger", nick: "小李"}, nil) {
		t.Error("an approved scope must be admitted")
	}
	if len(texts()) != 0 {
		t.Errorf("an admitted applicant gets no gate notice, got %v", texts())
	}
}

// A chatty applicant must raise one card, not one per message (Qoder's early
// return on a duplicate pending entry).
func TestAdmitDuplicatePendingStaysSilent(t *testing.T) {
	mgr, _, cards := pairingEnv(t, "owner-1")
	hook, _ := webhookStub(t)
	mgr.httpClient = hook.Client()

	first := pairingData(hook.URL, "stranger", "小李")
	mgr.admit(context.Background(), first, chatScope{staffID: "stranger", nick: "小李"}, nil)
	askCards := cards.String()

	second := pairingData(hook.URL, "stranger", "小李")
	if mgr.admit(context.Background(), second, chatScope{staffID: "stranger", nick: "小李"}, nil) {
		t.Error("a pending request still blocks")
	}
	if cards.String() != askCards {
		t.Error("a duplicate pending request must not raise a second card")
	}
}

// A duplicate pending message may refresh the names, but it must NOT move the
// re-ask window: otherwise an applicant who keeps messaging would stay muted
// forever, which is exactly what the stale-request re-ask exists to prevent.
func TestAdmitDuplicatePendingDoesNotMoveReaskWindow(t *testing.T) {
	mgr, store, _ := pairingEnv(t, "owner-1")
	hook, _ := webhookStub(t)
	mgr.httpClient = hook.Client()

	sc := chatScope{staffID: "stranger", nick: "小李"}
	mgr.admit(context.Background(), pairingData(hook.URL, "stranger", "小李"), sc, nil)
	first := store.rows["person:stranger"].UpdatedAt

	time.Sleep(2 * time.Millisecond) // a refreshed stamp would differ visibly
	mgr.admit(context.Background(), pairingData(hook.URL, "stranger", "小李"), sc, nil)

	if !store.rows["person:stranger"].UpdatedAt.Equal(first) {
		t.Fatal("a duplicate pending message must not move the re-ask window")
	}
}

// The card is a DingTalk message: it can be missed. If the request is old, the
// next message must re-ask — otherwise an applicant whose card went unseen is
// muted forever, because the row still says pending.
func TestAdmitStalePendingReAsks(t *testing.T) {
	mgr, store, cards := pairingEnv(t, "owner-1")
	hook, _ := webhookStub(t)
	mgr.httpClient = hook.Client()
	store.rows["person:stranger"] = PairingRecord{
		PairKey:   "person:stranger",
		Status:    "pending",
		UpdatedAt: time.Now().Add(-2 * pairingReaskWindow),
	}

	mgr.admit(context.Background(), pairingData(hook.URL, "stranger", "小李"),
		chatScope{staffID: "stranger", nick: "小李"}, nil)

	if cards.Len() == 0 {
		t.Error("a stale request must raise a fresh card")
	}
}

// A group is admitted as one scope: the decision covers the conversation, not
// the member who happened to type first.
func TestAdmitGroupScope(t *testing.T) {
	mgr, store, _ := pairingEnv(t, "owner-1")
	hook, texts := webhookStub(t)
	mgr.httpClient = hook.Client()

	sc := chatScope{staffID: "member-1", conversationID: "cid-group", nick: "成员", groupName: "研发群"}
	if mgr.admit(context.Background(), pairingData(hook.URL, "member-1", "成员"), sc, nil) {
		t.Error("an unadmitted group must be gated")
	}
	if _, ok := store.status("group:cid-group"); !ok {
		t.Error("the group's own key must hold the request")
	}
	if len(texts()) != 0 {
		t.Errorf("a group gate notice would be visible to everyone in it, got %v", texts())
	}
}

// If the store cannot answer, the message is dropped. "Unknown" is not a licence
// to talk: the gate guards whole sessions, not a notification.
func TestAdmitStoreFailureFailsClosed(t *testing.T) {
	mgr, store, _ := pairingEnv(t, "owner-1")
	hook, _ := webhookStub(t)
	mgr.httpClient = hook.Client()
	store.failGet = errors.New("db is gone")

	if mgr.admit(context.Background(), pairingData(hook.URL, "stranger", "小李"),
		chatScope{staffID: "stranger", nick: "小李"}, nil) {
		t.Error("an unreadable pairing store must not admit")
	}
}

// With no owners configured there is nobody to ask, so the gate is off entirely:
// that is the behaviour every existing deployment has today.
func TestAdmitWithoutOwnersIsOpen(t *testing.T) {
	mgr, store, _ := pairingEnv(t)
	hook, _ := webhookStub(t)
	mgr.httpClient = hook.Client()

	if !mgr.admit(context.Background(), pairingData(hook.URL, "anyone", "任何人"),
		chatScope{staffID: "anyone", nick: "任何人"}, nil) {
		t.Error("no owners configured means no gate")
	}
	if len(store.upserted) != 0 {
		t.Errorf("nothing is filed when the gate is off, got %v", store.upserted)
	}
}

// Approving runs the message the applicant already sent, once. A retried
// callback must not start a second turn.
func TestPairingApprovalReplaysHeldMessageOnce(t *testing.T) {
	mgr, store, _ := pairingEnv(t, "owner-1")
	hook, _ := webhookStub(t)
	mgr.httpClient = hook.Client()

	var mu sync.Mutex
	replays := 0
	replay := func() {
		mu.Lock()
		replays++
		mu.Unlock()
	}
	data := pairingData(hook.URL, "stranger", "小李")
	mgr.admit(context.Background(), data, chatScope{staffID: "stranger", nick: "小李"}, replay)
	waitInboundWork(t)

	tracks := pendingPairingTracks("person:stranger")
	if len(tracks) == 0 {
		t.Fatal("the owner ask must be registered")
	}
	mgr.onPairingCallback(context.Background(), pairingCallback(tracks[0], "owner-1", pairingDecisionAllow))

	waitFor(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return replays >= 1
	}, "the held message runs after approval")
	waitInboundWork(t)
	mu.Lock()
	first := replays
	mu.Unlock()
	if first != 1 {
		t.Errorf("approval must replay the held message once, got %d", first)
	}
	if st, _ := store.status("person:stranger"); st != "approved" {
		t.Errorf("pairing status = %q, want approved", st)
	}

	// DingTalk retries callbacks it gets no answer for. The sibling cards are
	// gone from the registry and the hold is consumed, so a retry is inert.
	for _, track := range tracks {
		mgr.onPairingCallback(context.Background(), pairingCallback(track, "owner-1", pairingDecisionAllow))
	}
	waitInboundWork(t)
	mu.Lock()
	after := replays
	mu.Unlock()
	if after != 1 {
		t.Errorf("a retried approval must not replay again, got %d", after)
	}
}

func TestPairingIgnoreKeepsApplicantOut(t *testing.T) {
	mgr, store, _ := pairingEnv(t, "owner-1")
	hook, _ := webhookStub(t)
	mgr.httpClient = hook.Client()

	replayed := false
	data := pairingData(hook.URL, "stranger", "小李")
	mgr.admit(context.Background(), data, chatScope{staffID: "stranger", nick: "小李"}, func() { replayed = true })
	waitInboundWork(t)

	tracks := pendingPairingTracks("person:stranger")
	if len(tracks) == 0 {
		t.Fatal("the owner ask must be registered")
	}
	mgr.onPairingCallback(context.Background(), pairingCallback(tracks[0], "owner-1", pairingDecisionIgnore))

	if st, _ := store.status("person:stranger"); st != "rejected" {
		t.Errorf("pairing status = %q, want rejected", st)
	}
	if replayed {
		t.Error("an ignored request must not run the applicant's message")
	}
}

// Ignoring is a decision, so a retried callback may not flip it to allowed.
func TestPairingNonOwnerCannotDecide(t *testing.T) {
	mgr, store, _ := pairingEnv(t, "owner-1")
	hook, _ := webhookStub(t)
	mgr.httpClient = hook.Client()

	data := pairingData(hook.URL, "stranger", "小李")
	mgr.admit(context.Background(), data, chatScope{staffID: "stranger", nick: "小李"}, nil)
	waitInboundWork(t)

	tracks := pendingPairingTracks("person:stranger")
	if len(tracks) == 0 {
		t.Fatal("the owner ask must be registered")
	}
	resp := mgr.onPairingCallback(context.Background(), pairingCallback(tracks[0], "not-the-owner", pairingDecisionAllow))

	if st, _ := store.status("person:stranger"); st != "pending" {
		t.Errorf("a stranger clicking must leave the request pending, got %q", st)
	}
	if resp == nil || resp.CardData == nil {
		t.Fatal("the callback must still answer with a card state")
	}
	if got := resp.CardData.CardParamMap["lastMessage"]; !strings.Contains(got, common.T("PushPairingDenied")) {
		t.Errorf("card should say the click was refused, got %q", got)
	}
}

func pendingPairingTracks(pairKey string) []string {
	pairing.mu.Lock()
	defer pairing.mu.Unlock()
	var out []string
	for track, p := range pairing.cards {
		if p.pairKey == pairKey {
			out = append(out, track)
		}
	}
	return out
}

func pairingCallback(track, userID, decision string) *card.CardRequest {
	return &card.CardRequest{
		OutTrackId: track,
		UserId:     userID,
		CardActionData: card.PrivateCardActionData{CardPrivateData: card.CardPrivateData{
			ActionIdList: []string{pairingFormActionID},
			Params:       map[string]any{"decision": decision},
		}},
	}
}

func TestPairingDecisionShape(t *testing.T) {
	if _, ok := pairingDecision([]string{pairingFormActionID}, map[string]any{"decision": "allow"}); !ok {
		t.Error("a plain value must be read")
	}
	if _, ok := pairingDecision([]string{pairingFormActionID},
		map[string]any{"decision": map[string]any{"index": 0, "value": "ignore"}}); !ok {
		t.Error("the SELECT's {index,value} shape must be read")
	}
	if _, ok := pairingDecision([]string{"other:action"}, map[string]any{"decision": "allow"}); ok {
		t.Error("another card's action must not decide a pairing")
	}
	if _, ok := pairingDecision([]string{pairingFormActionID}, map[string]any{"decision": "delete-everything"}); ok {
		t.Error("only the two known decisions are valid")
	}
	if _, ok := pairingDecision([]string{pairingFormActionID}, nil); ok {
		t.Error("a callback without params is not a decision")
	}
}

// The gate has to sit in front of the whole inbound path, not just in front of
// delivery: a stranger who is auto-subscribed shows up in the push fan-out and
// can be notified about turns they never took part in.
func TestInbound_StrangerSubscribesNothing(t *testing.T) {
	mgr, _, _ := pairingEnv(t, "owner-1")
	hook, texts := webhookStub(t)
	mgr.httpClient = hook.Client()

	var mu sync.Mutex
	var subscribed []string
	origDB := db
	db = &mockDBWithCallback{
		upsertFn: func(userID, _, _, _ string) error {
			mu.Lock()
			subscribed = append(subscribed, userID)
			mu.Unlock()
			return nil
		},
		getLastFn: func(string) (string, error) { return "", nil },
	}
	t.Cleanup(func() { db = origDB })

	sent := &bodyCapture{}
	origMessenger := sessionMessenger
	sessionMessenger = &mockSessionMessenger{SendMessageFn: func(sid, msg string, _ []model.FileEntry) error {
		sent.set([]byte(sid + " " + msg))
		return nil
	}}
	t.Cleanup(func() { sessionMessenger = origMessenger })

	data := pairingData(hook.URL, "stranger", "小李")
	if _, err := mgr.inbound(context.Background(), data, &inboundTextModel{Content: "帮我改个 bug"}); err != nil {
		t.Fatalf("inbound: %v", err)
	}
	waitInboundWork(t)

	mu.Lock()
	gotSubs := append([]string(nil), subscribed...)
	mu.Unlock()
	if len(gotSubs) != 0 {
		t.Errorf("a gated sender must not be subscribed, got %v", gotSubs)
	}
	if sent.Len() != 0 {
		t.Errorf("a gated sender must not reach a session, got %q", sent.String())
	}
	if got := texts(); len(got) != 1 || !strings.Contains(got[0], common.T("PushPairingRequested")) {
		t.Errorf("the applicant must be told, got %v", got)
	}
}

// Approving replays through the same inbound path, so the message the applicant
// sent while waiting is what actually runs — no resend required.
func TestInbound_ApprovalReplaysOriginalMessage(t *testing.T) {
	mgr, _, _ := pairingEnv(t, "owner-1")
	hook, _ := webhookStub(t)
	mgr.httpClient = hook.Client()

	origDB := db
	// The replay must land somewhere, and a first-time stranger has no sticky
	// session by definition — this is the shape where pairing actually bites: an
	// established user caught by a config change.
	db = &mockDBWithCallback{
		upsertFn: func(_, _, _, _ string) error { return nil },
		getLastFn: func(string) (string, error) {
			return "a1b2c3d4-0000-0000-0000-000000000000", nil
		},
	}
	t.Cleanup(func() { db = origDB })

	var mu sync.Mutex
	var delivered []string
	origMessenger := sessionMessenger
	sessionMessenger = &mockSessionMessenger{
		allSessions: []common.SessionInfo{{ID: "a1b2c3d4-0000-0000-0000-000000000000", Title: "S"}},
		SendMessageFn: func(sid, msg string, _ []model.FileEntry) error {
			mu.Lock()
			delivered = append(delivered, sid+"|"+msg)
			mu.Unlock()
			return nil
		},
	}
	t.Cleanup(func() { sessionMessenger = origMessenger })

	data := pairingData(hook.URL, "stranger", "小李")
	if _, err := mgr.inbound(context.Background(), data, &inboundTextModel{Content: "帮我改个 bug"}); err != nil {
		t.Fatalf("inbound: %v", err)
	}
	waitInboundWork(t)
	mu.Lock()
	before := len(delivered)
	mu.Unlock()
	if before != 0 {
		t.Fatalf("nothing may be delivered before approval, got %d", before)
	}

	tracks := pendingPairingTracks("person:stranger")
	if len(tracks) == 0 {
		t.Fatal("the owner ask must be registered")
	}
	mgr.onPairingCallback(context.Background(), pairingCallback(tracks[0], "owner-1", pairingDecisionAllow))

	waitFor(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(delivered) > 0
	}, "the held message runs after approval")
	waitInboundWork(t)

	mu.Lock()
	got := append([]string(nil), delivered...)
	mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("the held message runs exactly once, got %v", got)
	}
	if !strings.Contains(got[0], "帮我改个 bug") {
		t.Errorf("replay must carry the original text, got %q", got[0])
	}
}

// pairingSendStub captures the robot single-chat and group messages a decision
// notice uses, tagged by endpoint so a scope leak is visible.
func pairingSendStub(t *testing.T) func() []string {
	t.Helper()
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, r.URL.Path+"|"+string(body))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	origRobot, origGroup := dingtalkRobotSendURL, dingtalkGroupSendURL
	dingtalkRobotSendURL = srv.URL + "/robot"
	dingtalkGroupSendURL = srv.URL + "/group"
	t.Cleanup(func() { dingtalkRobotSendURL, dingtalkGroupSendURL = origRobot, origGroup })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), bodies...)
	}
}

// A non-owner click is refused, but it is not a decision: the owner must still
// be able to answer the very same card afterwards.
func TestPairingNonOwnerClickKeepsCardForOwner(t *testing.T) {
	mgr, store, _ := pairingEnv(t, "owner-1")
	hook, _ := webhookStub(t)
	mgr.httpClient = hook.Client()

	var mu sync.Mutex
	replays := 0
	mgr.admit(context.Background(), pairingData(hook.URL, "stranger", "小李"),
		chatScope{staffID: "stranger", nick: "小李"}, func() {
			mu.Lock()
			replays++
			mu.Unlock()
		})
	waitInboundWork(t)
	tracks := pendingPairingTracks("person:stranger")
	if len(tracks) == 0 {
		t.Fatal("the owner ask must be registered")
	}

	refused := mgr.onPairingCallback(context.Background(),
		pairingCallback(tracks[0], "stranger", pairingDecisionAllow))
	if got := refused.CardData.CardParamMap["lastMessage"]; !strings.Contains(got, common.T("PushPairingDenied")) {
		t.Errorf("a non-owner must be told why the click was ignored, got %q", got)
	}
	if st, _ := store.status("person:stranger"); st != "pending" {
		t.Errorf("a non-owner click must not decide the request, got %q", st)
	}
	if len(pendingPairingTracks("person:stranger")) == 0 {
		t.Fatal("a non-owner click must not bury the card for the owner")
	}

	mgr.onPairingCallback(context.Background(),
		pairingCallback(tracks[0], "owner-1", pairingDecisionAllow))
	if st, _ := store.status("person:stranger"); st != "approved" {
		t.Errorf("the owner must still be able to approve, got %q", st)
	}
	waitFor(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return replays == 1
	}, "the held message runs after the owner approves")
	waitInboundWork(t)
}

// A malformed submission is not a decision either; the card stays live.
func TestPairingMalformedCallbackKeepsCardForOwner(t *testing.T) {
	mgr, store, _ := pairingEnv(t, "owner-1")
	hook, _ := webhookStub(t)
	mgr.httpClient = hook.Client()

	mgr.admit(context.Background(), pairingData(hook.URL, "stranger", "小李"),
		chatScope{staffID: "stranger", nick: "小李"}, nil)
	waitInboundWork(t)
	tracks := pendingPairingTracks("person:stranger")
	if len(tracks) == 0 {
		t.Fatal("the owner ask must be registered")
	}
	bad := pairingCallback(tracks[0], "owner-1", pairingDecisionAllow)
	bad.CardActionData.CardPrivateData.ActionIdList = []string{"another:card"}
	resp := mgr.onPairingCallback(context.Background(), bad)
	if got := resp.CardData.CardParamMap["lastMessage"]; !strings.Contains(got, common.T("PushAskAnswerRequired")) {
		t.Errorf("an invalid form must say what is needed, got %q", got)
	}
	if st, _ := store.status("person:stranger"); st != "pending" {
		t.Errorf("an invalid form must not decide the request, got %q", st)
	}
	if len(pendingPairingTracks("person:stranger")) == 0 {
		t.Fatal("an invalid form must not consume the card")
	}
}

// Ignoring is a decision with a visible outcome: the applicant is told with
// Qoder's pairingRejected wording, and their held message is discarded.
func TestPairingIgnoreNotifiesApplicantAndDropsHold(t *testing.T) {
	mgr, store, _ := pairingEnv(t, "owner-1")
	sends := pairingSendStub(t)
	hook, _ := webhookStub(t)
	mgr.httpClient = hook.Client()

	replayed := false
	mgr.admit(context.Background(), pairingData(hook.URL, "stranger", "小李"),
		chatScope{staffID: "stranger", nick: "小李"}, func() { replayed = true })
	waitInboundWork(t)
	tracks := pendingPairingTracks("person:stranger")
	if len(tracks) == 0 {
		t.Fatal("the owner ask must be registered")
	}
	mgr.onPairingCallback(context.Background(),
		pairingCallback(tracks[0], "owner-1", pairingDecisionIgnore))

	if st, _ := store.status("person:stranger"); st != "rejected" {
		t.Errorf("status = %q, want rejected", st)
	}
	if replayed {
		t.Error("ignoring must not run the applicant's message")
	}
	bodies := sends()
	if len(bodies) == 0 || !strings.Contains(bodies[0], common.T("PushPairingRejected")) {
		t.Fatalf("the applicant must be told the result, got %v", bodies)
	}
	if !strings.Contains(bodies[0], "/robot") {
		t.Errorf("a person's notice must go to their single chat, got %q", bodies[0])
	}
}

// A group ask is decided for the conversation, and its outcome goes back to
// the conversation — never to an individual member's private chat.
func TestPairingGroupIgnoreNotifiesGroupOnly(t *testing.T) {
	mgr, store, _ := pairingEnv(t, "owner-1")
	sends := pairingSendStub(t)
	hook, _ := webhookStub(t)
	mgr.httpClient = hook.Client()

	sc := chatScope{staffID: "member-1", conversationID: "cid-pair-group", nick: "甲", groupName: "研发群"}
	mgr.admit(context.Background(), pairingData(hook.URL, "member-1", "甲"), sc, nil)
	waitInboundWork(t)
	tracks := pendingPairingTracks("group:cid-pair-group")
	if len(tracks) == 0 {
		t.Fatal("the group ask must be registered")
	}
	mgr.onPairingCallback(context.Background(),
		pairingCallback(tracks[0], "owner-1", pairingDecisionIgnore))

	if st, _ := store.status("group:cid-pair-group"); st != "rejected" {
		t.Errorf("status = %q, want rejected", st)
	}
	if _, found := store.status("person:member-1"); found {
		t.Error("a group decision must not file anything under a member's person key")
	}
	bodies := sends()
	if len(bodies) != 1 || !strings.Contains(bodies[0], "/group") {
		t.Fatalf("the group must get one notice in its own chat, got %v", bodies)
	}
	if !strings.Contains(bodies[0], common.T("PushPairingRejected")) {
		t.Errorf("the group notice must carry the rejection result, got %q", bodies[0])
	}
}

// A callback for a card that is unknown or already expired is locked with a
// clear result instead of an empty response that leaves a live-looking form.
func TestPairingStaleCallbackLocksCard(t *testing.T) {
	mgr, _, _ := pairingEnv(t, "owner-1")
	stale := pairingCallback("pair-stale-test", "owner-1", pairingDecisionAllow)

	first := mgr.onPairingCallback(context.Background(), stale)
	if first == nil || first.CardData == nil {
		t.Fatal("a stale callback must still answer with a card state")
	}
	params := first.CardData.CardParamMap
	if params["card_status"] != "expired" || params["form"] != publicEmptyFormJSON() {
		t.Errorf("a stale card must be locked, got %v", params)
	}
	if !strings.Contains(params["lastMessage"], common.T("PushPairingStale")) {
		t.Errorf("a stale card must say it was handled, got %q", params["lastMessage"])
	}

	second := mgr.onPairingCallback(context.Background(), stale)
	if second.CardData.CardParamMap["lastMessage"] != params["lastMessage"] {
		t.Error("a replayed stale callback must return the identical locked card")
	}
}

// Callback redelivery after a decision replays the same terminal card; it
// never re-applies the decision or runs the applicant's message again.
func TestPairingCallbackRedeliveryReplaysTerminalCard(t *testing.T) {
	mgr, _, _ := pairingEnv(t, "owner-1")
	hook, _ := webhookStub(t)
	mgr.httpClient = hook.Client()

	var replays atomic.Int32
	mgr.admit(context.Background(), pairingData(hook.URL, "stranger", "小李"),
		chatScope{staffID: "stranger", nick: "小李"}, func() { replays.Add(1) })
	waitInboundWork(t)
	tracks := pendingPairingTracks("person:stranger")
	if len(tracks) == 0 {
		t.Fatal("the owner ask must be registered")
	}
	final := mgr.onPairingCallback(context.Background(),
		pairingCallback(tracks[0], "owner-1", pairingDecisionAllow))
	waitFor(t, func() bool { return replays.Load() == 1 }, "the held message runs once")

	for _, track := range tracks {
		again := mgr.onPairingCallback(context.Background(),
			pairingCallback(track, "owner-1", pairingDecisionAllow))
		if again.CardData.CardParamMap["lastMessage"] != final.CardData.CardParamMap["lastMessage"] {
			t.Errorf("a redelivered callback must replay the terminal card, got %v", again.CardData.CardParamMap)
		}
	}
	waitInboundWork(t)
	if replays.Load() != 1 {
		t.Errorf("a redelivered callback must not replay the message twice, got %d", replays.Load())
	}
}

// The owner exemption is personal. Letting an owner's message inside a group
// admit the whole group would turn "I am an owner" into "everyone here is in",
// which is the opposite of a per-scope decision.
func TestAdmitOwnerInGroupStillNeedsGroupRow(t *testing.T) {
	mgr, store, cards := pairingEnv(t, "owner-1")
	hook, _ := webhookStub(t)
	mgr.httpClient = hook.Client()

	sc := chatScope{staffID: "owner-1", conversationID: "cid-strangers", nick: "Owner"}
	if mgr.admit(context.Background(), pairingData(hook.URL, "owner-1", "Owner"), sc, nil) {
		t.Error("an owner typing in an unadmitted group must not open it")
	}
	if st, ok := store.status("group:cid-strangers"); !ok || st != "pending" {
		t.Errorf("the group must file its own request, got %q/%v", st, ok)
	}
	if cards.Len() == 0 {
		t.Error("the owners must still be asked about the group")
	}
}
