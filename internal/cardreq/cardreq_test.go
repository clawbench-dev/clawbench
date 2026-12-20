package cardreq

import (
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
	if !r.HasPending("s1") || r.HasPending("s2") {
		t.Fatalf("HasPending wrong: s1=%v s2=%v", r.HasPending("s1"), r.HasPending("s2"))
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
	if err := r.Settle("s1", cardID, answers); err != ErrUnknownCard {
		t.Fatalf("second Settle = %v, want ErrUnknownCard", err)
	}
}

func TestOpenRejectsDuplicateIDAndEmptySession(t *testing.T) {
	r := NewRegistry()
	req := OpenRequest{SessionID: "s1", CardID: "card-1", Tag: "confirm"}
	if _, _, err := r.Open(req); err != nil {
		t.Fatalf("first Open: %v", err)
	}
	if _, _, err := r.Open(req); err != ErrDuplicateCard {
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
	if err := r.Settle("s1", cardID, nil); err != ErrUnknownCard {
		t.Fatalf("Settle after expiry = %v", err)
	}
}

func TestCancelBySessionOnlyTouchesThatSession(t *testing.T) {
	r := NewRegistry()
	events := collectEvents(r)

	c1, ch1, _ := r.Open(OpenRequest{SessionID: "s1", Tag: "confirm"})
	c2, ch2, _ := r.Open(OpenRequest{SessionID: "s2", Tag: "confirm"})
	_ = c1
	_ = c2

	if n := r.CancelBySession("s1"); n != 1 {
		t.Fatalf("CancelBySession = %d, want 1", n)
	}
	if out := <-ch1; out.State != StateCancelled {
		t.Fatalf("s1 outcome = %+v", out)
	}
	select {
	case out := <-ch2:
		t.Fatalf("s2 waiter should still be open, got %+v", out)
	default:
	}
	if len(*events) != 1 || (*events)[0].State != StateCancelled {
		t.Fatalf("events = %+v", *events)
	}
	if r.HasPending("s1") || !r.HasPending("s2") {
		t.Fatalf("HasPending wrong after cancel")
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
	for i := 0; i < n; i++ {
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
	if _, _, err := r.Open(OpenRequest{SessionID: "s1", Tag: "confirm"}); err != ErrClosed {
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

// CancelBySessionSince 只收掉窗口内登记的卡：turns 并行跑在同一条时间线上时，
// 别人在我开始之前登记的卡不是我的。
func TestCancelBySessionSinceLeavesEarlierCards(t *testing.T) {
	r := NewRegistry()
	_, earlierCh, err := r.Open(OpenRequest{SessionID: "s1", CardID: "earlier", Tag: "confirm"})
	if err != nil {
		t.Fatal(err)
	}
	floor := r.Seq()
	_, ownCh, err := r.Open(OpenRequest{SessionID: "s1", CardID: "own", Tag: "confirm"})
	if err != nil {
		t.Fatal(err)
	}

	if n := r.CancelBySessionSince("s1", floor); n != 1 {
		t.Fatalf("CancelBySessionSince = %d, want 1", n)
	}
	select {
	case out := <-ownCh:
		if out.State != StateCancelled {
			t.Fatalf("own outcome = %+v, want cancelled", out)
		}
	case <-time.After(time.Second):
		t.Fatal("this window's card sent no outcome")
	}
	select {
	case out := <-earlierCh:
		t.Fatalf("a card registered before the window must survive, got %+v", out)
	default:
	}
	if _, ok := r.Pending("s1", "earlier"); !ok {
		t.Fatal("the earlier card is gone")
	}
	if _, ok := r.Pending("s1", "own"); ok {
		t.Fatal("the card in the window is still pending")
	}

	// seq 0 = 该会话的全部卡（CancelBySession 的老语义）。
	_, _, _ = r.Open(OpenRequest{SessionID: "s1", CardID: "later", Tag: "confirm"})
	if n := r.CancelBySessionSince("s1", 0); n != 2 {
		t.Fatalf("CancelBySessionSince(s1, 0) = %d, want 2", n)
	}
	if r.HasPending("s1") {
		t.Fatal("seq 0 must close every card of the session")
	}
}

func cardIDs(cards []PendingCard) []string {
	out := make([]string, 0, len(cards))
	for _, c := range cards {
		out = append(out, c.CardID)
	}
	return out
}
