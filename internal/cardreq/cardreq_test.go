package cardreq

import (
	"errors"
	"sync"
	"testing"
	"time"

	"clawbench/internal/model"
)

func collectEvents(r *Registry) *[]Event {
	var mu sync.Mutex
	var evs []Event
	r.AddEventHandler(func(ev Event) {
		mu.Lock()
		evs = append(evs, ev)
		mu.Unlock()
	})
	return &evs
}

func TestOpenSettleDeliversOutcomeAndFiresEvent(t *testing.T) {
	r := NewRegistry()
	events := collectEvents(r)

	cardID, ch, err := r.Open(OpenRequest{
		SessionID: "s1",
		Tag:       "confirm",
		Title:     "删除任务",
		Data:      map[string]any{"title": "删除任务"},
		Channel:   "waiter",
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if cardID == "" {
		t.Fatal("Open minted an empty card id")
	}

	pending, ok := r.Pending("s1", cardID)
	if !ok || pending.Tag != "confirm" || pending.Data["title"] != "删除任务" {
		t.Fatalf("Pending = %+v, %v", pending, ok)
	}
	if got := r.PendingBySession("s1"); len(got) != 1 || got[0].CardID != cardID {
		t.Fatalf("PendingBySession = %+v", got)
	}
	if ids := r.PendingSessionIDs(); len(ids) != 1 || !ids["s1"] {
		t.Fatalf("PendingSessionIDs = %+v", ids)
	}

	answers := []model.CardAnswer{{ID: "decision", Selected: []string{"allow"}}}
	if err := r.Settle("s1", cardID, answers); err != nil {
		t.Fatalf("Settle: %v", err)
	}

	select {
	case out := <-ch:
		if out.State != StateSettled || len(out.Answers) != 1 || out.Answers[0].Selected[0] != "allow" {
			t.Fatalf("outcome = %+v", out)
		}
	case <-time.After(time.Second):
		t.Fatal("settled waiter received no outcome")
	}

	if len(*events) != 1 {
		t.Fatalf("events = %+v, want one", *events)
	}
	ev := (*events)[0]
	if ev.SessionID != "s1" || ev.CardID != cardID || ev.State != StateSettled || ev.Tag != "confirm" {
		t.Fatalf("event = %+v", ev)
	}
	if r.Count() != 0 {
		t.Fatalf("Count = %d after settle", r.Count())
	}
	if err := r.Settle("s1", cardID, answers); !errors.Is(err, ErrUnknownCard) {
		t.Fatalf("second Settle = %v, want ErrUnknownCard", err)
	}
}

func TestOpenRejectsDuplicateIDAndEmptySession(t *testing.T) {
	r := NewRegistry()
	req := OpenRequest{SessionID: "s1", CardID: "card-1", Tag: "confirm"}
	if _, _, err := r.Open(req); err != nil {
		t.Fatalf("first Open: %v", err)
	}
	if _, _, err := r.Open(req); !errors.Is(err, ErrDuplicateCard) {
		t.Fatalf("duplicate Open = %v, want ErrDuplicateCard", err)
	}
	if _, _, err := r.Open(OpenRequest{Tag: "confirm"}); err == nil {
		t.Fatal("Open without a session id must fail")
	}
}

func TestExpiryClosesTheCard(t *testing.T) {
	r := NewRegistry()
	events := collectEvents(r)

	cardID, ch, err := r.Open(OpenRequest{
		SessionID: "s1",
		Tag:       "confirm",
		ExpiresAt: time.Now().Add(30 * time.Millisecond),
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case out := <-ch:
		if out.State != StateExpired {
			t.Fatalf("outcome = %+v, want expired", out)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expired card sent no outcome")
	}
	if len(*events) != 1 || (*events)[0].State != StateExpired {
		t.Fatalf("events = %+v", *events)
	}
	if _, ok := r.Pending("s1", cardID); ok {
		t.Fatal("expired card is still pending")
	}
	// Answering an expired card is refused.
	if err := r.Settle("s1", cardID, nil); !errors.Is(err, ErrUnknownCard) {
		t.Fatalf("Settle after expiry = %v", err)
	}
}

func TestCancelByOwnerOnlyTouchesThatOwner(t *testing.T) {
	r := NewRegistry()
	events := collectEvents(r)
	t.Cleanup(func() { SetOwnerLookup(nil) })

	// 同一会话、两个回合：A 的卡与 B 的卡都挂在 s1 上。
	SetOwnerLookup(func(string) string { return "turn-A" })
	_, chA, err := r.Open(OpenRequest{SessionID: "s1", CardID: "a1", Tag: "confirm"})
	if err != nil {
		t.Fatal(err)
	}
	_, chA2, err := r.Open(OpenRequest{SessionID: "s1", CardID: "a2", Tag: "confirm"})
	if err != nil {
		t.Fatal(err)
	}
	SetOwnerLookup(func(string) string { return "turn-B" })
	_, chB, err := r.Open(OpenRequest{SessionID: "s1", CardID: "b1", Tag: "confirm"})
	if err != nil {
		t.Fatal(err)
	}

	if n := r.CancelByOwner("turn-A"); n != 2 {
		t.Fatalf("CancelByOwner(turn-A) = %d, want 2", n)
	}
	for _, ch := range []<-chan Outcome{chA, chA2} {
		select {
		case out := <-ch:
			if out.State != StateCancelled {
				t.Fatalf("turn-A outcome = %+v, want cancelled", out)
			}
		case <-time.After(time.Second):
			t.Fatal("turn-A's card sent no outcome")
		}
	}
	select {
	case out := <-chB:
		t.Fatalf("another turn's card must survive, got %+v", out)
	default:
	}
	if _, ok := r.Pending("s1", "b1"); !ok {
		t.Fatal("turn-B's card is gone")
	}
	if len(*events) != 2 || (*events)[0].State != StateCancelled {
		t.Fatalf("events = %+v", *events)
	}
}

// 没有回合在跑的卡（owner 为空）不属于任何回合：后台任务晚到的权限请求就是这种，
// 它必须留下来让用户还能答。
func TestCancelByOwnerNeverTouchesUnownedCards(t *testing.T) {
	r := NewRegistry()
	SetOwnerLookup(nil) // 没有钩子 = 没有回合在跑

	_, chOwned, err := r.Open(OpenRequest{SessionID: "s1", CardID: "owned", Tag: "confirm"})
	if err != nil {
		t.Fatal(err)
	}
	// 换一个来回的钩子，制造一张无主的迟到卡。
	SetOwnerLookup(func(string) string { return "turn-X" })
	t.Cleanup(func() { SetOwnerLookup(nil) })
	_, chLate, err := r.Open(OpenRequest{SessionID: "s1", CardID: "late", Tag: "confirm"})
	if err != nil {
		t.Fatal(err)
	}
	SetOwnerLookup(nil)

	// 空 owner 的清理是空操作，绝不能当成「清所有无主的」。
	if n := r.CancelByOwner(""); n != 0 {
		t.Fatalf("CancelByOwner(\"\") = %d, want 0", n)
	}
	if r.Count() != 2 {
		t.Fatalf("Count = %d, want 2 (nothing cancelled)", r.Count())
	}

	// 只有拿着自己 token 的回合才能收走自己的卡。
	if n := r.CancelByOwner("turn-X"); n != 1 {
		t.Fatalf("CancelByOwner(turn-X) = %d, want 1", n)
	}
	select {
	case out := <-chLate:
		if out.State != StateCancelled {
			t.Fatalf("late outcome = %+v", out)
		}
	case <-time.After(time.Second):
		t.Fatal("the owned card sent no outcome")
	}
	select {
	case out := <-chOwned:
		t.Fatalf("an unowned card must not be cancelled by any owner, got %+v", out)
	default:
	}
	if _, ok := r.Pending("s1", "owned"); !ok {
		t.Fatal("the unowned card is gone")
	}
}

// 登记时用「卡片自己的会话 id」问一次当前回合，答案落在 entry 上；没有钩子时
// owner 为空且 Open 照常工作。
func TestOpenRecordsOwnerFromLookup(t *testing.T) {
	r := NewRegistry()
	// 没有钩子：owner 为空，Open 正常。
	SetOwnerLookup(nil)
	_, _, err := r.Open(OpenRequest{SessionID: "s0", CardID: "c0", Tag: "confirm"})
	if err != nil {
		t.Fatalf("Open without a hook: %v", err)
	}
	if got := r.entries[key("s0", "c0")].owner; got != "" {
		t.Fatalf("owner without a hook = %q, want empty", got)
	}

	var asked []string
	SetOwnerLookup(func(sessionID string) string {
		asked = append(asked, sessionID)
		if sessionID == "grp" {
			return "group-turn-7"
		}
		return ""
	})
	t.Cleanup(func() { SetOwnerLookup(nil) })

	if _, _, err := r.Open(OpenRequest{SessionID: "grp", CardID: "c1", Tag: "confirm"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.Open(OpenRequest{SessionID: "solo", CardID: "c2", Tag: "confirm"}); err != nil {
		t.Fatal(err)
	}
	if got := r.entries[key("grp", "c1")].owner; got != "group-turn-7" {
		t.Fatalf("owner = %q, want group-turn-7", got)
	}
	if got := r.entries[key("solo", "c2")].owner; got != "" {
		t.Fatalf("owner for a session with no running turn = %q, want empty", got)
	}
	if len(asked) != 2 || asked[0] != "grp" || asked[1] != "solo" {
		t.Fatalf("lookup was asked for %v, want [grp solo] (the card's own session id)", asked)
	}
}

func TestSettleIsFirstWriteWinsUnderConcurrency(t *testing.T) {
	r := NewRegistry()
	cardID, ch, err := r.Open(OpenRequest{SessionID: "s1", Tag: "confirm"})
	if err != nil {
		t.Fatal(err)
	}

	const n = 8
	var wg sync.WaitGroup
	wins := make(chan bool, n)
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			err := r.Settle("s1", cardID, []model.CardAnswer{{ID: "decision", Selected: []string{string(rune('a' + i))}}})
			wins <- err == nil
		}(i)
	}
	wg.Wait()
	close(wins)
	count := 0
	for ok := range wins {
		if ok {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("%d concurrent Settles succeeded, want exactly 1", count)
	}
	<-ch
}

func TestCloseCancelsEverythingAndRefusesOpens(t *testing.T) {
	r := NewRegistry()
	events := collectEvents(r)
	_, ch, _ := r.Open(OpenRequest{SessionID: "s1", Tag: "confirm"})
	r.Close()
	if out := <-ch; out.State != StateCancelled {
		t.Fatalf("outcome after Close = %+v", out)
	}
	if _, _, err := r.Open(OpenRequest{SessionID: "s1", Tag: "confirm"}); !errors.Is(err, ErrClosed) {
		t.Fatalf("Open after Close = %v, want ErrClosed", err)
	}
	if len(*events) != 1 {
		t.Fatalf("events = %+v", *events)
	}
}

func TestPendingSessionIDs(t *testing.T) {
	r := NewRegistry()
	_, _, _ = r.Open(OpenRequest{SessionID: "s1", Tag: "confirm"})
	_, _, _ = r.Open(OpenRequest{SessionID: "s1", Tag: "confirm"})
	_, _, _ = r.Open(OpenRequest{SessionID: "s2", Tag: "confirm"})
	ids := r.PendingSessionIDs()
	if len(ids) != 2 || !ids["s1"] || !ids["s2"] {
		t.Fatalf("PendingSessionIDs = %+v", ids)
	}
	if got := len(r.PendingBySession("s1")); got != 2 {
		t.Fatalf("PendingBySession(s1) = %d", got)
	}
}

// 「先弹最早的那张卡」必须真的按登记先后：卡片 id 是随机十六进制（card-req-…）
// 或工具调用 id（perm_…），按 id 排序等于随机排序，弹层会跳到另一张、把等得最久
// 的那张藏起来。
func TestPendingBySessionOrdersByRegistrationNotCardID(t *testing.T) {
	r := NewRegistry()
	// 登记顺序是 card-b, card-a, card-d —— 字典序最小的 card-a 在中间。
	order := []string{"card-b", "card-a", "card-d"}
	for _, id := range order {
		if _, _, err := r.Open(OpenRequest{SessionID: "s1", CardID: id, Tag: "confirm"}); err != nil {
			t.Fatalf("Open(%s): %v", id, err)
		}
	}

	got := cardIDs(r.PendingBySession("s1"))
	if len(got) != len(order) {
		t.Fatalf("PendingBySession = %v, want %v", got, order)
	}
	for i, want := range order {
		if got[i] != want {
			t.Fatalf("PendingBySession = %v, want registration order %v", got, order)
		}
	}

	// 最早的结清后，队头换成第二早的（顺序不随地图遍历变化）。
	if err := r.Settle("s1", "card-b", nil); err != nil {
		t.Fatalf("Settle: %v", err)
	}
	got = cardIDs(r.PendingBySession("s1"))
	if len(got) != 2 || got[0] != "card-a" || got[1] != "card-d" {
		t.Fatalf("PendingBySession after settle = %v, want [card-a card-d]", got)
	}
}

// 并行群聊：同一条群时间线上，成员 B 在成员 A 的回合开始之后才登记的卡带的是
// B 自己的 owner（群回合之外的另一回合），A 结束时的清理不能碰它 —— 这是旧的
// 「seq >= floor」窗口做不到的（B 的卡落在 A 的窗口里）。
func TestCancelByOwnerSparesSiblingTurnsCardOnSameSession(t *testing.T) {
	r := NewRegistry()
	t.Cleanup(func() { SetOwnerLookup(nil) })

	SetOwnerLookup(func(string) string { return "turn-A" })
	_, aCh, err := r.Open(OpenRequest{SessionID: "grp", CardID: "a-card", Tag: "confirm"})
	if err != nil {
		t.Fatal(err)
	}
	SetOwnerLookup(func(string) string { return "turn-B" })
	_, bCh, err := r.Open(OpenRequest{SessionID: "grp", CardID: "b-card", Tag: "confirm"})
	if err != nil {
		t.Fatal(err)
	}

	if n := r.CancelByOwner("turn-A"); n != 1 {
		t.Fatalf("CancelByOwner(turn-A) = %d, want 1", n)
	}
	if out := <-aCh; out.State != StateCancelled {
		t.Fatalf("A's card outcome = %+v", out)
	}
	select {
	case out := <-bCh:
		t.Fatalf("a sibling turn's card registered later must survive, got %+v", out)
	default:
	}
	if _, ok := r.Pending("grp", "b-card"); !ok {
		t.Fatal("the sibling's card is gone")
	}
}

func cardIDs(cards []PendingCard) []string {
	out := make([]string, 0, len(cards))
	for _, c := range cards {
		out = append(out, c.CardID)
	}
	return out
}

// 结算已经被认领、事件处理器还在落库的那一小段窗口里：这张卡已经不算 pending，
// 但 ClosedState 必须还能说出它是怎么结束的 —— 否则并发到达的作答会查不到待答、
// 也查不到结算行，被判成「没有这张卡」(404) 而不是「已结束」(409)。
func TestCardIsReportedClosedWhileSettlementHandlersRun(t *testing.T) {
	r := NewRegistry()
	entered := make(chan struct{})
	release := make(chan struct{})
	r.AddEventHandler(func(Event) {
		close(entered)
		<-release
	})
	cardID, ch, err := r.Open(OpenRequest{SessionID: "s1", CardID: "c1", Tag: "confirm"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Pending("s1", cardID); !ok {
		t.Fatal("the card must be pending before anyone answers")
	}

	done := make(chan error, 1)
	go func() {
		done <- r.Settle("s1", cardID, []model.CardAnswer{{ID: "decision", Selected: []string{"allow"}}})
	}()
	<-entered

	if _, ok := r.Pending("s1", cardID); ok {
		t.Fatal("a claimed card must not read as pending while its handlers run")
	}
	if got := r.PendingBySession("s1"); len(got) != 0 {
		t.Fatalf("PendingBySession = %+v, want none", got)
	}
	if ids := r.PendingSessionIDs(); len(ids) != 0 {
		t.Fatalf("PendingSessionIDs = %+v, want empty", ids)
	}
	if n := r.Count(); n != 0 {
		t.Fatalf("Count = %d, want 0", n)
	}
	if state, ok := r.ClosedState("s1", cardID); !ok || state != StateSettled {
		t.Fatalf("ClosedState = %q, %v; want %q, true", state, ok, StateSettled)
	}
	if err := r.Settle("s1", cardID, nil); err == nil {
		t.Fatal("a second settle must lose even while the first one is still being delivered")
	}

	close(release)
	if err := <-done; err != nil {
		t.Fatalf("Settle: %v", err)
	}
	if _, ok := r.ClosedState("s1", cardID); ok {
		t.Fatal("once the handlers finished, the settlement row is the record — not the registry")
	}
	if _, ok := r.Pending("s1", cardID); ok {
		t.Fatal("the entry must be gone after its handlers finished")
	}
	select {
	case out := <-ch:
		if out.State != StateSettled {
			t.Fatalf("outcome = %+v", out)
		}
	default:
		t.Fatal("the waiter received no outcome")
	}
}

// A card shown on a timeline can belong to a turn running on a different
// session (a workflow node turn runs on its hidden node row, the card shows on
// the run session). OwnerSessionID names that session so the owner lookup asks
// the right one; without it the card has no owner and outlives its turn.
func TestOpenOwnerSessionOverridesSessionForOwnerLookup(t *testing.T) {
	r := NewRegistry()
	t.Cleanup(func() { SetOwnerLookup(nil) })

	var asked []string
	SetOwnerLookup(func(sessionID string) string {
		asked = append(asked, sessionID)
		if sessionID == "node-row" {
			return "turn-node"
		}
		return ""
	})

	_, _, err := r.Open(OpenRequest{
		SessionID:      "run-session",
		CardID:         "c1",
		Tag:            "confirm",
		OwnerSessionID: "node-row",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0] != "node-row" {
		t.Fatalf("owner lookup asked %v, want [node-row]", asked)
	}
	if n := r.CancelByOwner("turn-node"); n != 1 {
		t.Fatalf("CancelByOwner(turn-node) = %d, want 1", n)
	}
	if got := r.PendingBySession("run-session"); len(got) != 0 {
		t.Fatalf("card should be closed, got %+v", got)
	}
}

// A card opened outside every turn is not closed by the turn that happens to be
// running, even though the owner lookup would name one.
func TestOpenNoOwnerIgnoresRunningTurn(t *testing.T) {
	r := NewRegistry()
	t.Cleanup(func() { SetOwnerLookup(nil) })
	SetOwnerLookup(func(string) string { return "turn-A" })

	if _, _, err := r.Open(OpenRequest{SessionID: "s", CardID: "c1", Tag: "confirm", OwnerSessionID: "s", NoOwner: true}); err != nil {
		t.Fatal(err)
	}
	if n := r.CancelByOwner("turn-A"); n != 0 {
		t.Fatalf("CancelByOwner(turn-A) = %d, want 0", n)
	}
	if got := r.PendingBySession("s"); len(got) != 1 {
		t.Fatalf("card should still be pending, got %+v", got)
	}
}

// A producer that passes a hidden connection-binding row (a workflow NODE row,
// a group member row) must not leave the card on that row: the dialog only pops
// in the session it was opened in, and the card_pending notification deep-links
// to it. Open resolves it through the installed timeline mapping, and every
// lookup accepts either id.
func TestOpenMapsHiddenRowToTimelineSession(t *testing.T) {
	r := NewRegistry()
	SetTimelineSessionResolver(func(sid string) string {
		if sid == "node-row" {
			return "run-session"
		}
		return sid
	})
	t.Cleanup(func() { SetTimelineSessionResolver(nil) })

	cardID, ch, err := r.Open(OpenRequest{
		SessionID: "node-row",
		CardID:    "c1",
		Tag:       "confirm",
		Title:     "删除任务",
		Channel:   "waiter",
	})
	if err != nil {
		t.Fatal(err)
	}
	// The card lives on the timeline session, and remembers the row that opened it.
	got := r.PendingBySession("run-session")
	if len(got) != 1 || got[0].CardID != cardID {
		t.Fatalf("card must be listed under the timeline session, got %+v", got)
	}
	if got[0].SessionID != "run-session" || got[0].SourceSessionID != "node-row" {
		t.Fatalf("card session = %q, source = %q", got[0].SessionID, got[0].SourceSessionID)
	}
	// Lookups accept the hidden row too (the answer endpoint may carry either):
	// it resolves to the same timeline session, so it lists the same card.
	if got := r.PendingBySession("node-row"); len(got) != 1 || got[0].CardID != cardID {
		t.Fatalf("PendingBySession(node-row) must resolve to the timeline session, got %+v", got)
	}
	if _, ok := r.Pending("node-row", cardID); !ok {
		t.Fatal("Pending(node-row) must find the card")
	}
	if err := r.Settle("node-row", cardID, []model.CardAnswer{{ID: "decision", Selected: []string{"allow"}}}); err != nil {
		t.Fatalf("Settle via the hidden row must settle the card: %v", err)
	}
	select {
	case out := <-ch:
		if out.State != StateSettled {
			t.Fatalf("outcome state = %q, want settled", out.State)
		}
	default:
		t.Fatal("settling must deliver an outcome")
	}
}
