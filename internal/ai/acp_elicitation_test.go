package ai

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/require"

	"clawbench/internal/cardreq"
	"clawbench/internal/model"
)

// elicitationFormSchema builds the shape OpenCode sends for its question tool:
// one property per question, a companion "<key>_custom" free-text field, and a
// multiselect expressed as an array whose items carry the enum.
func elicitationFormSchema() acp.ElicitationSchema {
	// Decoded from the wire shape rather than built from structs: the typed
	// union only keeps the members the schema names, so going through JSON is
	// what the client actually sees (including `anyOf` on array items).
	const raw = `{
		"type": "object",
		"properties": {
			"q0": {
				"type": "string",
				"title": "部署方式",
				"description": "你想怎么部署？",
				"oneOf": [
					{"const": "docker", "title": "Docker", "description": "容器部署"},
					{"const": "binary", "title": "二进制"}
				]
			},
			"q0_custom": {"type": "string", "title": "部署方式 (other)"},
			"q1": {
				"type": "array",
				"title": "要开哪些",
				"description": "可以多选",
				"items": {
					"anyOf": [
						{"const": "logs", "title": "日志"},
						{"const": "metrics", "title": "指标"}
					]
				}
			}
		}
	}`
	var schema acp.ElicitationSchema
	if err := json.Unmarshal([]byte(raw), &schema); err != nil {
		panic(err)
	}
	return schema
}

// newElicitationFormRequest builds the request OpenCode sends for its question
// tool: form mode with the question schema.
func newElicitationFormRequest(schema acp.ElicitationSchema) acp.CreateElicitationRequest {
	return acp.CreateElicitationRequest{Form: &acp.CreateElicitationForm{
		Message:         "Please answer",
		Mode:            "form",
		RequestedSchema: schema,
	}}
}

// mustElicitationSchema decodes a JSON-shaped schema into the typed form, the
// way the client receives it on the wire.
func mustElicitationSchema(t *testing.T, v any) acp.ElicitationSchema {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal schema: %v", err)
	}
	var schema acp.ElicitationSchema
	if err := json.Unmarshal(b, &schema); err != nil {
		t.Fatalf("decode schema: %v", err)
	}
	return schema
}

// newElicitationTestClient 造一个带会话路由与 clawbench 会话的连接，并清空进程
// 级卡片登记表（提问卡就登记在那里）。
func newElicitationTestClient(sid string) (*ClawBenchACPClient, chan StreamEvent) {
	cardreq.Default().ResetForTest()
	c := NewClawBenchACPClient()
	c.connRef = &ACPConn{clawbenchSID: sid}
	ch := make(chan StreamEvent, 16)
	c.RegisterSession("acp-sess-1", ch)
	return c, ch
}

// waitElicitationCard 等这张提问卡在登记表里出现（CreateElicitation 在另一个
// goroutine 里），返回它。
func waitElicitationCard(t *testing.T, sessionID string) cardreq.PendingCard {
	t.Helper()
	var card cardreq.PendingCard
	require.Eventually(t, func() bool {
		cards := cardreq.Default().PendingBySession(sessionID)
		if len(cards) != 1 {
			return false
		}
		card = cards[0]
		return true
	}, time.Second, time.Millisecond, "the elicitation must register an ask card")
	return card
}

func TestBuildElicitationQuestions_OrderAndCustomFolding(t *testing.T) {
	// q10 must sort after q9, not between q1 and q2 — the agent keys answers by
	// property name, so a shuffled card would hand the wrong answer to a
	// question.
	props := map[string]any{}
	for _, k := range []string{"q2", "q10", "q1"} {
		props[k] = map[string]any{
			"type":  "string",
			"title": k,
			"oneOf": []any{map[string]any{"const": "a", "title": "A"}},
		}
	}
	got := buildElicitationQuestions(mustElicitationSchema(t, map[string]any{
		"type":       "object",
		"properties": props,
	}))
	order := make([]string, 0, len(got))
	for _, q := range got {
		order = append(order, q.Key)
	}
	want := []string{"q1", "q2", "q10"}
	if len(order) != len(want) {
		t.Fatalf("questions = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("questions = %v, want %v", order, want)
		}
	}

	// The companion field is folded into its question instead of becoming a
	// second, answerless card.
	qs := buildElicitationQuestions(elicitationFormSchema())
	if len(qs) != 2 {
		t.Fatalf("questions = %d, want 2 (q0_custom must be folded)", len(qs))
	}
	if qs[0].CustomKey != "q0_custom" {
		t.Fatalf("q0 custom key = %q, want q0_custom", qs[0].CustomKey)
	}
	if !qs[1].MultiSelect {
		t.Fatal("q1 must be multi-select")
	}
	if len(qs[1].Options) != 2 || qs[1].Options[1].Value != "metrics" {
		t.Fatalf("q1 options = %+v", qs[1].Options)
	}
	if qs[0].Options[0].Label != "Docker" || qs[0].Options[0].Value != "docker" {
		t.Fatalf("q0 option = %+v, want label Docker / value docker", qs[0].Options[0])
	}
}

func TestBuildElicitationQuestions_SkipsUnrepresentableFields(t *testing.T) {
	// A number field has no control on the card. Dropping it leaves the answer
	// "unanswered" for that property; inventing a value would be worse.
	got := buildElicitationQuestions(mustElicitationSchema(t, map[string]any{
		"type": "object",
		"properties": map[string]any{
			"count": map[string]any{"type": "integer", "title": "多少个"},
		},
	}))
	if len(got) != 0 {
		t.Fatalf("questions = %+v, want none", got)
	}
}

// 提问卡按 ask 卡的形状给出：题 id 就是 schema 属性名、选项 label 是给人看的文字
// 并附一份 label→value 对照表（值才是 agent 认的 const）。
func TestElicitationAskPayload_NamesQuestionsByProperty(t *testing.T) {
	qs := buildElicitationQuestions(elicitationFormSchema())
	payload, labels := elicitationAskPayload(qs)

	questions, _ := payload["questions"].([]any)
	if len(questions) != 2 {
		t.Fatalf("payload questions = %+v, want 2", questions)
	}
	q0 := questions[0].(map[string]any)
	if q0["id"] != "q0" {
		t.Fatalf("question id = %v, want the property name q0", q0["id"])
	}
	if q0["question"] != "你想怎么部署？" || q0["header"] != "部署方式" {
		t.Fatalf("question text/header lost: %+v", q0)
	}
	opts := q0["options"].([]any)
	if len(opts) != 2 || opts[0].(map[string]any)["label"] != "Docker" {
		t.Fatalf("options = %+v", opts)
	}
	if opts[0].(map[string]any)["description"] != "容器部署" {
		t.Fatalf("option description lost: %+v", opts[0])
	}
	if labels["q0"]["Docker"] != "docker" || labels["q0"]["二进制"] != "binary" {
		t.Fatalf("label→value table = %+v", labels["q0"])
	}
	q1 := questions[1].(map[string]any)
	if q1["multiSelect"] != true {
		t.Fatalf("q1 must stay multi-select: %+v", q1)
	}

	// 选项 label 撞名时要用 value（或序号）区分开：ask 卡要求一题内 label 唯一。
	dupLabel := buildElicitationQuestions(mustElicitationSchema(t, map[string]any{
		"type": "object",
		"properties": map[string]any{
			"q": map[string]any{
				"type":  "string",
				"title": "Q",
				"oneOf": []any{
					map[string]any{"const": "a", "title": "Same"},
					map[string]any{"const": "b", "title": "Same"},
				},
			},
		},
	}))
	p2, l2 := elicitationAskPayload(dupLabel)
	o := p2["questions"].([]any)[0].(map[string]any)["options"].([]any)
	seen := map[string]bool{}
	for _, item := range o {
		label := item.(map[string]any)["label"].(string)
		if seen[label] {
			t.Fatalf("duplicate label %q in %+v", label, o)
		}
		seen[label] = true
	}
	if l2["q"]["Same"] != "a" || l2["q"]["b"] != "b" {
		t.Fatalf("labels = %+v", l2["q"])
	}
}

// 一题只有标题没有题干时，标题就是题面（ask 卡要求 question 非空）。
func TestElicitationAskPayload_TitleOnlyQuestion(t *testing.T) {
	qs := buildElicitationQuestions(mustElicitationSchema(t, map[string]any{
		"type": "object",
		"properties": map[string]any{
			"mode": map[string]any{
				"type":  "string",
				"title": "方式",
				"enum":  []any{"a", "b"},
			},
		},
	}))
	payload, _ := elicitationAskPayload(qs)
	q := payload["questions"].([]any)[0].(map[string]any)
	if q["question"] != "方式" {
		t.Fatalf("question = %v, want the title as the question text", q["question"])
	}
	if _, ok := q["header"]; ok {
		t.Fatalf("header must not repeat the question text: %+v", q)
	}
}

// 答题 -> agent 的 {属性: 值}：选中项映射回 schema 的 const，补充文字落进
// 伴生字段，自由文本题（没有选项）由补充文字直接作答。
func TestElicitationContentFromAnswers(t *testing.T) {
	qs := buildElicitationQuestions(elicitationFormSchema())
	_, labels := elicitationAskPayload(qs)
	pp := &pendingElicitation{Questions: qs, Labels: labels}

	content := elicitationContentFromAnswers(pp, []model.CardAnswer{
		{ID: "q0", Selected: []string{"Docker"}, Custom: "用 compose"},
		{ID: "q1", Selected: []string{"日志", "指标"}},
	})
	if content["q0"] != "docker" {
		t.Fatalf("q0 = %v, want docker (the chosen option's value)", content["q0"])
	}
	if content["q0_custom"] != "用 compose" {
		t.Fatalf("q0_custom = %v, want the note", content["q0_custom"])
	}
	values, ok := content["q1"].([]string)
	if !ok || len(values) != 2 || values[0] != "logs" || values[1] != "metrics" {
		t.Fatalf("q1 = %v, want [logs metrics]", content["q1"])
	}

	// 自由文本题：没有选项，补充文字就是答案本身。
	free := buildElicitationQuestions(mustElicitationSchema(t, map[string]any{
		"type":       "object",
		"properties": map[string]any{"name": map[string]any{"type": "string", "title": "你的名字"}},
	}))
	freePayload, freeLabels := elicitationAskPayload(free)
	_ = freePayload
	freeContent := elicitationContentFromAnswers(
		&pendingElicitation{Questions: free, Labels: freeLabels},
		[]model.CardAnswer{{ID: "name", Custom: "小明"}},
	)
	if freeContent["name"] != "小明" {
		t.Fatalf("free text answer = %v", freeContent)
	}

	// 一道多选配置题补充文字但没有伴生字段：agent 会拒收这段文字，丢弃而不是
	// 让整个答案变成错误；没选的题也不出现在 content 里（agent 报「未作答」）。
	noCompanion := buildElicitationQuestions(mustElicitationSchema(t, map[string]any{
		"type": "object",
		"properties": map[string]any{
			"mode": map[string]any{
				"type":  "string",
				"title": "方式",
				"oneOf": []any{map[string]any{"const": "a", "title": "A"}},
			},
		},
	}))
	_, nl := elicitationAskPayload(noCompanion)
	got := elicitationContentFromAnswers(
		&pendingElicitation{Questions: noCompanion, Labels: nl},
		[]model.CardAnswer{{ID: "mode", Custom: "随便写点"}},
	)
	if len(got) != 0 {
		t.Fatalf("content = %v, want nothing sent for a multiple-choice field with free text", got)
	}
}

func TestCreateElicitation_OpensAskCardAndReturnsAnswer(t *testing.T) {
	client, ch := newElicitationTestClient("sid-ask")
	defer cardreq.Default().ResetForTest()

	type result struct {
		resp acp.CreateElicitationResponse
		err  error
	}
	done := make(chan result, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	go func() {
		resp, err := client.CreateElicitation(ctx, newElicitationFormRequest(elicitationFormSchema()))
		done <- result{resp: resp, err: err}
	}()

	var ev StreamEvent
	select {
	case ev = <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("no card event emitted for the elicitation")
	}
	if ev.Type != "card" || ev.Card == nil {
		t.Fatalf("event = %+v, want a card block", ev)
	}
	card := ev.Card
	if card.Name != "ask" || card.Type != "card" {
		t.Fatalf("block = %+v, want an ask card", card)
	}
	if card.CardPresentation != "dialog" || card.CardChannel != "waiter" {
		t.Fatalf("card presentation/channel = %q/%q, want dialog/waiter", card.CardPresentation, card.CardChannel)
	}
	if card.ID == "" {
		t.Fatal("card block must carry its id (the answer addresses it)")
	}
	if !card.Done {
		t.Fatal("a dialog record block is done from the start")
	}

	// The wait itself lives in cardreq: the card is registered on the session
	// that asked, as an answerable ask card with a 30-minute backstop.
	pending := waitElicitationCard(t, "sid-ask")
	if pending.CardID != card.ID || pending.Tag != "ask" || pending.Channel != "waiter" {
		t.Fatalf("pending card = %+v, want the ask card on the waiter channel", pending)
	}
	if pending.Title != "部署方式" {
		t.Fatalf("pending title = %q, want the first question's heading", pending.Title)
	}
	if pending.Detail != "Please answer" {
		t.Fatalf("pending detail = %q, want the agent's message", pending.Detail)
	}
	if pending.ExpiresAt.IsZero() {
		t.Fatal("the card must expire (30-minute backstop)")
	}

	if err := cardreq.Default().Settle("sid-ask", card.ID, []model.CardAnswer{
		{ID: "q0", Selected: []string{"二进制"}},
		{ID: "q1", Selected: []string{"日志"}},
	}); err != nil {
		t.Fatalf("Settle: %v", err)
	}

	select {
	case r := <-done:
		if r.err != nil {
			t.Fatalf("CreateElicitation: %v", r.err)
		}
		if r.resp.Accept == nil || r.resp.Accept.Action != "accept" {
			t.Fatalf("response = %+v, want accept", r.resp)
		}
		if got := r.resp.Accept.Content["q0"].String; got == nil || string(*got) != "binary" {
			t.Fatalf("q0 answer = %v, want binary", got)
		}
		if got := r.resp.Accept.Content["q1"].StringArray; got == nil || len(*got) != 1 || (*got)[0] != "logs" {
			t.Fatalf("q1 answer = %v, want [logs]", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("elicitation did not unblock after the answer")
	}
}

func TestCreateElicitation_AnswersUnansweredWhenNothingRenderable(t *testing.T) {
	client, ch := newElicitationTestClient("sid-none")
	defer cardreq.Default().ResetForTest()

	resp, err := client.CreateElicitation(context.Background(), newElicitationFormRequest(
		mustElicitationSchema(t, map[string]any{
			"type": "object",
			"properties": map[string]any{
				"count": map[string]any{"type": "integer", "title": "多少个"},
			},
		}),
	))
	if err != nil {
		t.Fatalf("CreateElicitation: %v", err)
	}
	// Accepting with empty content makes the agent report "unanswered" and keep
	// going. Declining/cancelling would end the whole turn instead.
	if resp.Accept == nil {
		t.Fatalf("response = %+v, want accept", resp)
	}
	if len(resp.Accept.Content) != 0 {
		t.Fatalf("content = %v, want empty", resp.Accept.Content)
	}
	select {
	case ev := <-ch:
		t.Fatalf("no card should be emitted, got %+v", ev)
	default:
	}
	if cardreq.Default().Count() != 0 {
		t.Fatal("no card may be registered for an unrenderable form")
	}
}

// 连接说不出属于哪个会话（没有 ClawBench 会话）：没有地方弹这张卡，按「没问成」放行。
func TestCreateElicitation_NoSessionAnswersUnanswered(t *testing.T) {
	cardreq.Default().ResetForTest()
	defer cardreq.Default().ResetForTest()
	client := NewClawBenchACPClient()
	ch := make(chan StreamEvent, 4)
	client.RegisterSession("acp-sess-1", ch)

	resp, err := client.CreateElicitation(context.Background(), newElicitationFormRequest(elicitationFormSchema()))
	if err != nil {
		t.Fatalf("CreateElicitation: %v", err)
	}
	if resp.Accept == nil || len(resp.Accept.Content) != 0 {
		t.Fatalf("response = %+v, want accept with empty content", resp)
	}
	select {
	case ev := <-ch:
		t.Fatalf("no card should be emitted without a session, got %+v", ev)
	default:
	}
}

func TestCreateElicitation_CancelsWithTurn(t *testing.T) {
	client, ch := newElicitationTestClient("sid-ctx")
	defer cardreq.Default().ResetForTest()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan acp.CreateElicitationResponse, 1)
	go func() {
		resp, _ := client.CreateElicitation(ctx, newElicitationFormRequest(elicitationFormSchema()))
		done <- resp
	}()

	select {
	case <-ch: // the card block
	case <-time.After(2 * time.Second):
		t.Fatal("no card emitted")
	}
	waitElicitationCard(t, "sid-ctx")
	cancel()

	select {
	case resp := <-done:
		if resp.Cancel == nil {
			t.Fatalf("response = %+v, want cancel", resp)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("elicitation stayed blocked after the turn was cancelled")
	}
	require.Eventually(t, func() bool { return cardreq.Default().Count() == 0 },
		time.Second, time.Millisecond, "the card must be closed when the turn is cancelled")
}

// A question waiting on the user produces no model progress, so without this
// the stall watchdog would kill the connection while the user is reading it.
func TestIsStalled_TreatsPendingElicitationAsActivity(t *testing.T) {
	conn := &ACPConn{}
	conn.lastModelProgress.Store(time.Now().Add(-time.Hour).UnixNano())

	conn.pendingElicitations.Add(1)
	if conn.isStalled(time.Minute) {
		t.Fatal("a connection waiting on a user answer must not be considered stalled")
	}
	conn.pendingElicitations.Add(-1)
	if !conn.isStalled(time.Minute) {
		t.Fatal("without the pending request the hour of silence must count as stalled")
	}
}

// TestSDKDispatchesElicitationCreateToClient drives the REAL SDK connection
// with a fake agent. The unit test above calls the method directly, so it would
// stay green even if the method name/signature stopped matching the interface
// the SDK type-asserts on (which silently degrades to JSON-RPC -32601
// "method not found" and puts the agent back on its fallback text).
func TestSDKDispatchesElicitationCreateToClient(t *testing.T) {
	agentToClientR, agentToClientW := io.Pipe()
	clientToAgentR, clientToAgentW := io.Pipe()

	client, ch := newElicitationTestClient("sid-sdk")
	defer cardreq.Default().ResetForTest()

	conn := acp.NewClientSideConnection(client, clientToAgentW, agentToClientR)
	conn.SetLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))

	request := `{"jsonrpc":"2.0","id":7,"method":"elicitation/create","params":{` +
		`"sessionId":"acp-sess-1","mode":"form","message":"Questions","requestedSchema":{` +
		`"type":"object","properties":{"q0":{"type":"string","title":"部署方式",` +
		`"description":"你想怎么部署？","oneOf":[{"const":"docker","title":"Docker"},` +
		`{"const":"binary","title":"二进制"}]}}}}}`
	go func() {
		_, _ = io.WriteString(agentToClientW, request+"\n")
	}()

	var ev StreamEvent
	select {
	case ev = <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("SDK never delivered the elicitation to the client (method not dispatched)")
	}
	if ev.Type != "card" || ev.Card == nil || ev.Card.Name != "ask" {
		t.Fatalf("event = %+v, want the ask card", ev)
	}
	cardID := ev.Card.ID
	waitElicitationCard(t, "sid-sdk")
	if err := cardreq.Default().Settle("sid-sdk", cardID, []model.CardAnswer{
		{ID: "q0", Selected: []string{"二进制"}},
	}); err != nil {
		t.Fatalf("Settle: %v", err)
	}

	respCh := make(chan string, 1)
	go func() {
		line, err := bufio.NewReader(clientToAgentR).ReadString('\n')
		if err == nil {
			respCh <- line
		}
	}()

	select {
	case line := <-respCh:
		var resp struct {
			ID     int `json:"id"`
			Result struct {
				Action  string         `json:"action"`
				Content map[string]any `json:"content"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("response is not JSON: %v (%s)", err, line)
		}
		if resp.ID != 7 {
			t.Fatalf("response id = %d, want 7 (%s)", resp.ID, line)
		}
		if resp.Result.Action != "accept" || resp.Result.Content["q0"] != "binary" {
			t.Fatalf("response = %s, want accept with q0=binary", line)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the client never answered the elicitation request")
	}
}

func TestBuildElicitationQuestions_FreeTextOnlyWhenAlone(t *testing.T) {
	freeText := map[string]any{"type": "string", "title": "你的名字", "description": "请输入"}
	// Alone: the question is kept (the card's note box is the answer).
	got := buildElicitationQuestions(mustElicitationSchema(t, map[string]any{
		"type":       "object",
		"properties": map[string]any{"name": freeText},
	}))
	if len(got) != 1 || got[0].Key != "name" {
		t.Fatalf("questions = %+v, want the sole free-text question kept", got)
	}
	// Alongside a question with options: the free-text question must not
	// render an unanswerable box.
	got = buildElicitationQuestions(mustElicitationSchema(t, map[string]any{
		"type": "object",
		"properties": map[string]any{
			"name": freeText,
			"mode": map[string]any{
				"type":  "string",
				"title": "方式",
				"oneOf": []any{map[string]any{"const": "a", "title": "A"}},
			},
		},
	}))
	if len(got) != 1 || got[0].Key != "mode" {
		t.Fatalf("questions = %+v, want only the option-backed question", got)
	}
}

// A turn that ends (or a session that is unregistered) while a question is up
// must not leave the handler blocked: that would keep pendingElicitations > 0
// and silently disable the stall watchdog for the connection's whole life. The
// ask card closes with the turn so no panel keeps showing a dead question.
func TestUnregisterSession_CancelsPendingElicitation(t *testing.T) {
	client, ch := newElicitationTestClient("sid-unreg")
	defer cardreq.Default().ResetForTest()

	done := make(chan acp.CreateElicitationResponse, 1)
	go func() {
		resp, _ := client.CreateElicitation(context.Background(), newElicitationFormRequest(elicitationFormSchema()))
		done <- resp
	}()

	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("no card emitted")
	}
	waitElicitationCard(t, "sid-unreg")
	client.UnregisterSession("acp-sess-1")

	select {
	case resp := <-done:
		if resp.Cancel == nil {
			t.Fatalf("response = %+v, want cancel", resp)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("UnregisterSession left the elicitation blocked")
	}
	if len(client.pendingElicitations) != 0 {
		t.Fatalf("pendingElicitations = %d, want 0", len(client.pendingElicitations))
	}
	require.Eventually(t, func() bool { return cardreq.Default().Count() == 0 },
		time.Second, time.Millisecond, "the ask card must be closed with the session")
}

// 过期（30 分钟兜底）：按「未作答」放行，agent 会把这一题报成未回答。
func TestCreateElicitation_ExpiredAnswersUnanswered(t *testing.T) {
	client, ch := newElicitationTestClient("sid-exp")
	defer cardreq.Default().ResetForTest()

	done := make(chan acp.CreateElicitationResponse, 1)
	go func() {
		resp, _ := client.CreateElicitation(context.Background(), newElicitationFormRequest(elicitationFormSchema()))
		done <- resp
	}()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("no card emitted")
	}
	card := waitElicitationCard(t, "sid-exp")
	// Expire it the way the registry's timer does.
	require.True(t, cardreq.Default().ExpireForTest("sid-exp", card.CardID), "the card must expire")

	select {
	case resp := <-done:
		if resp.Accept == nil || len(resp.Accept.Content) != 0 {
			t.Fatalf("response = %+v, want accept with empty content", resp)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("an expired elicitation must not keep blocking")
	}
}
