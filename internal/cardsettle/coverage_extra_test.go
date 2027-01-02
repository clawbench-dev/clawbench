package cardsettle

import (
	"strings"
	"testing"

	"clawbench/internal/cardreq"
	"clawbench/internal/model"
	"clawbench/internal/store"
	"clawbench/internal/ws"
)

func TestCardsettleErrorAndEdgeBranches(t *testing.T) {
	setupCardSettleDB(t)

	// 空 state 归为 settled。
	ok, err := SettleCardAnswer("s-empty-state", "c1", "ask", "标题", nil, "")
	if err != nil || !ok {
		t.Fatalf("empty state settle = (%v, %v)", ok, err)
	}

	// data 无法序列化 → RecordCardAction 返回错误。
	if err := RecordCardAction("s1", "c-bad", "tag", "t", "dismiss", map[string]any{"fn": func() {}}); err == nil {
		t.Fatal("unmarshalable data must fail")
	}

	// GetCardSettlement 的早退与未命中。
	if _, ok := GetCardSettlement("", "c"); ok {
		t.Fatal("empty session must not hit")
	}
	if _, ok := GetCardSettlement("s1", "missing"); ok {
		t.Fatal("missing card must not hit")
	}

	// sanitizeNoticeField 截断。
	got := sanitizeNoticeField("0123456789", 4)
	if got != "0123…" {
		t.Fatalf("truncate = %q", got)
	}

	// cardActionPhase 的所有分支。
	for verb, want := range map[string]string{
		"dismiss":  "dismissed",
		"complete": "completed",
		"reopen":   "reopened",
		"other":    "other",
	} {
		if phase := cardActionPhase(verb); phase != want {
			t.Fatalf("phase(%q) = %q, want %q", verb, phase, want)
		}
	}

	// tag 为空时通知里用 "card"；data 非法 JSON 仍能读取结算。
	if err := RecordCardAction("s2", "c-tagless", "", "", "dismiss", nil); err != nil {
		t.Fatal(err)
	}
	notice := TakeCardNotices("s2")
	if notice == "" || !strings.Contains(notice, "- card: dismissed") {
		t.Fatalf("tagless notice = %q", notice)
	}
	if _, err := store.WriteDB().Exec(`UPDATE card_settlements SET data = '{bad' WHERE session_id = 's2'`); err != nil {
		t.Fatal(err)
	}
	if _, err := GetCardSettlements("s2"); err != nil {
		t.Fatal(err)
	}

	// FindCardBlock 跳过无法解析的历史行。
	if _, err := store.WriteDB().Exec(`INSERT INTO chat_history (session_id, content) VALUES ('s3', '{bad "card-1"')`); err != nil {
		t.Fatal(err)
	}
	if _, ok := FindCardBlock("s3", "card-1"); ok {
		t.Fatal("malformed row must not match")
	}
	if _, ok := FindCardBlock("", "card-1"); ok {
		t.Fatal("empty args must not match")
	}

	// annotateCardContent 的各类早退。
	if out, changed := annotateCardContent("{bad", nil); changed || out != "{bad" {
		t.Fatalf("invalid json = %q, %v", out, changed)
	}
	if out, changed := annotateCardContent(`{"x":1}`, nil); changed || out != `{"x":1}` {
		t.Fatalf("no blocks = %q, %v", out, changed)
	}
	if out, changed := annotateCardContent(`{"blocks":123}`, nil); changed || out != `{"blocks":123}` {
		t.Fatalf("bad blocks = %q, %v", out, changed)
	}
	if out, changed := annotateCardContent(`{"blocks":[{"type":"text","id":"x"}]}`, nil); changed || out != `{"blocks":[{"type":"text","id":"x"}]}` {
		t.Fatalf("unchanged = %q, %v", out, changed)
	}

	// AnnotateCardStates 的早退与非卡片消息跳过。
	if msgs := AnnotateCardStates("", []model.ChatMessage{{Content: "x"}}); len(msgs) != 1 {
		t.Fatal("empty session should return messages untouched")
	}
	if msgs := AnnotateCardStates("s1", nil); msgs != nil {
		t.Fatal("empty messages should return nil")
	}
	msgs := []model.ChatMessage{{Content: "plain"}, {Content: `{"blocks":[{"type":"card","id":"` + "c1" + `"}]}`}}
	_ = AnnotateCardStates("s-empty-state", msgs)

	// OnCardEvent：空字段直接返回；持久化失败只记日志不 panic。
	OnCardEvent(cardreq.Event{})
	OnCardEvent(cardreq.Event{SessionID: "s", CardID: "c", State: "expired"})
	if _, err := store.WriteDB().Exec(`DROP TABLE card_settlements`); err != nil {
		t.Fatal(err)
	}
	OnCardEvent(cardreq.Event{SessionID: "s", CardID: "c2", State: "expired"})
	if _, err := GetCardSettlements("s"); err == nil {
		t.Fatal("query after dropping table must fail")
	}
	if _, err := SettleCardAnswer("s", "c3", "ask", "t", nil, "settled"); err == nil {
		t.Fatal("settle after dropping table must fail")
	}
	if notice := TakeCardNotices("s"); notice != "" {
		t.Fatalf("notice after dropping table = %q", notice)
	}
}

func TestBroadcastCardUpdateWithManager(t *testing.T) {
	mgr := ws.NewManagerForTest()
	prev := ws.GetManager()
	ws.SetManagerForTest(mgr)
	t.Cleanup(func() { ws.SetManagerForTest(prev) })

	BroadcastCardUpdate("s1", "c1", "ask", "标题", "settled", []model.CardAnswer{{ID: "q", Selected: []string{"a"}}})
}

// AnnotateCardStatesBySession 的退化分支：空列表 / 没有 DB 时原样返回；
// 没有 SessionID 的消息用 fallback；不是 card 块的消息跳过；查询失败时
// 不报错、原样返回。
func TestAnnotateCardStatesBySessionEdgeBranches(t *testing.T) {
	// 空列表直接返回（不碰 DB）。
	if got := AnnotateCardStatesBySession("s", nil); len(got) != 0 {
		t.Fatalf("empty list must pass through: %v", got)
	}

	setupCardSettleDB(t)
	card := `{"blocks":[{"type":"card","id":"card-1","name":"ask","input":{"questions":[]},"text":"等"}]}`
	if _, err := SettleCardAnswer("fb", "card-1", "ask", "问", []model.CardAnswer{{ID: "q1", Selected: []string{"A"}}}, "settled"); err != nil {
		t.Fatal(err)
	}

	// 没有 SessionID 的消息按 fallback 会话结算；普通文本与没有会话可落的跳过。
	msgs := []model.ChatMessage{
		{ID: 1, Content: card},
		{ID: 2, Content: "plain text"},
	}
	out := AnnotateCardStatesBySession("fb", msgs)
	if !strings.Contains(out[0].Content, `"state":"settled"`) {
		t.Fatalf("fallback session's card must be settled: %s", out[0].Content)
	}
	if out[1].Content != "plain text" {
		t.Fatalf("non-card messages must stay untouched")
	}
	if got := AnnotateCardStatesBySession("", []model.ChatMessage{{ID: 1, Content: card}}); got[0].Content != card {
		t.Fatalf("no session and no fallback must skip: %s", got[0].Content)
	}

	// 结算表读失败（表被删）→ 不报错，内容原样返回。
	if _, err := store.WriteExec(`DROP TABLE card_settlements`); err != nil {
		t.Fatal(err)
	}
	got := AnnotateCardStatesBySession("fb", []model.ChatMessage{{ID: 1, SessionID: "fb", Content: card}})
	if got[0].Content != card {
		t.Fatalf("query failure must leave content untouched: %s", got[0].Content)
	}

	// 没有 DB 时原样返回。
	restore := store.SetDBForTest(nil, nil)
	defer restore()
	if got := AnnotateCardStatesBySession("fb", []model.ChatMessage{{ID: 1, SessionID: "fb", Content: card}}); got[0].Content != card {
		t.Fatalf("no DB must pass through: %s", got[0].Content)
	}
}
