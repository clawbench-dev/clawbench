package handler

import (
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/cardkit"
	"clawbench/internal/cardreq"
	"clawbench/internal/cardsettle"
	"clawbench/internal/model"
	"clawbench/internal/service"
)

const askCardContent = `{"blocks":[{"type":"card","id":"card-ask-1","name":"ask","input":{"questions":[{"id":"q1","question":"选哪个","multiSelect":false,"options":[{"label":"A"},{"label":"B"}]}]},"text":"等待你的回答"}]}`

func postCardAnswer(t *testing.T, projectPath string, body map[string]any) *http.Response {
	t.Helper()
	req := projectCookie(newRequest(t, http.MethodPost, "/api/cards/answer", body), projectPath)
	w := callHandler(ServeCardAnswer, req)
	return w.Result()
}

func TestServeCardAnswerSettlesAnAskCard(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "T", "", "", "default", "chat")
	require.NoError(t, err)
	// Pin the server language so the assembled answer reads the zh wording.
	prevLang := model.Language
	model.Language = "zh"
	t.Cleanup(func() { model.Language = prevLang })
	// Mark the session busy so the answer message queues instead of starting a
	// real turn (a live model call has no place in a handler test).
	service.TrySetSessionRunning(sessionID)
	t.Cleanup(func() { service.SetSessionRunning(sessionID, false) })
	seedCardMessageWith(t, env.ProjectDir, sessionID, askCardContent)

	body := map[string]any{
		"sessionId": sessionID,
		"cardId":    "card-ask-1",
		"answers":   []map[string]any{{"id": "q1", "selected": []string{"A"}}},
	}
	resp := postCardAnswer(t, env.ProjectDir, body)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	settlements, err := cardsettle.GetCardSettlements(sessionID)
	require.NoError(t, err)
	s, ok := settlements["card-ask-1"]
	require.True(t, ok, "settlement missing: %+v", settlements)
	assert.Equal(t, "answer", s.Kind)
	assert.Equal(t, "settled", s.State)
	assert.Equal(t, "ask", s.Tag)
	require.Len(t, s.Answers, 1)
	assert.Equal(t, "q1", s.Answers[0].ID)
	assert.Equal(t, []string{"A"}, s.Answers[0].Selected)

	// A second submit is refused and leaves the first answer alone.
	body["answers"] = []map[string]any{{"id": "q1", "selected": []string{"B"}}}
	again := postCardAnswer(t, env.ProjectDir, body)
	assert.Equal(t, http.StatusConflict, again.StatusCode)

	got, ok := cardsettle.GetCardSettlement(sessionID, "card-ask-1")
	require.True(t, ok)
	assert.Equal(t, []string{"A"}, got.Answers[0].Selected)

	// The answer went out as a user message through the ordinary send entry:
	// with the session busy it is queued, and the text is the assembled wording.
	queued, err := service.GetQueuedMessages(sessionID)
	require.NoError(t, err)
	require.Len(t, queued, 1, "the answer must be sent as a user message")
	assert.Contains(t, queued[0].Text, "选哪个")
	assert.Contains(t, queued[0].Text, "答：A")
}

// A confirm card's channel is "waiter": answering it must not send a chat
// message (the waiting caller is the consumer).
func TestServeCardAnswerConfirmDoesNotSendMessage(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "T", "", "", "default", "chat")
	require.NoError(t, err)
	cardreq.Default().ResetForTest()
	t.Cleanup(cardreq.Default().ResetForTest)
	confirmData := map[string]any{
		"title": "删除任务",
		"options": []any{
			map[string]any{"id": "allow", "label": "允许"},
			map[string]any{"id": "deny", "label": "拒绝"},
		},
	}
	cardID, _, err := cardreq.Default().Open(cardreq.OpenRequest{
		SessionID: sessionID, CardID: "card-req-c1", Tag: "confirm",
		Title: "删除任务", Data: confirmData, Channel: cardreqStateWaiter,
	})
	require.NoError(t, err)

	resp := postCardAnswer(t, env.ProjectDir, map[string]any{
		"sessionId": sessionID,
		"cardId":    cardID,
		"answers":   []map[string]any{{"id": "decision", "selected": []string{"allow"}}},
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)

	queued, err := service.GetQueuedMessages(sessionID)
	require.NoError(t, err)
	assert.Empty(t, queued, "a waiter card must not send a chat message")
}

// An `ask` card can be registered on the waiter channel too (a blocking ACP
// form elicitation): its declaration says channel "message", but the instance
// is a waiter card, so answering it must WAKE the caller — not also send the
// text as a user message. The channel is read from the instance, not the spec.
func TestServeCardAnswerWaiterAskCardAwakesCallerOnly(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "T", "", "", "default", "chat")
	require.NoError(t, err)
	service.TrySetSessionRunning(sessionID)
	t.Cleanup(func() { service.SetSessionRunning(sessionID, false) })
	cardreq.Default().ResetForTest()
	t.Cleanup(cardreq.Default().ResetForTest)

	askData := map[string]any{"questions": []any{map[string]any{
		"id": "q0", "question": "部署方式", "multiSelect": false,
		"options": []any{map[string]any{"label": "Docker"}, map[string]any{"label": "二进制"}},
	}}}
	cardID, outcome, err := cardreq.Default().Open(cardreq.OpenRequest{
		SessionID: sessionID, CardID: "elic_1", Tag: "ask",
		Title: "部署方式", Data: askData, Channel: "waiter",
	})
	require.NoError(t, err)

	resp := postCardAnswer(t, env.ProjectDir, map[string]any{
		"sessionId": sessionID,
		"cardId":    cardID,
		"answers":   []map[string]any{{"id": "q0", "selected": []string{"Docker"}}},
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)

	// The waiter receives the answer...
	select {
	case res := <-outcome:
		assert.Equal(t, cardreq.StateSettled, res.State)
		require.Len(t, res.Answers, 1)
		assert.Equal(t, []string{"Docker"}, res.Answers[0].Selected)
	default:
		t.Fatal("the waiter must be woken by the answer")
	}
	// ...and no user message is sent (it would queue behind the blocked turn).
	queued, err := service.GetQueuedMessages(sessionID)
	require.NoError(t, err)
	assert.Empty(t, queued, "a waiter ask card must not send a chat message")
}

func TestServeCardAnswerRejectsBadBatches(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "T", "", "", "default", "chat")
	require.NoError(t, err)
	seedCardMessageWith(t, env.ProjectDir, sessionID, askCardContent)

	cases := []struct {
		name    string
		answers []map[string]any
	}{
		{"missing question", []map[string]any{}},
		{"unknown option", []map[string]any{{"id": "q1", "selected": []string{"C"}}}},
		{"wrong id", []map[string]any{{"id": "q2", "selected": []string{"A"}}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			resp := postCardAnswer(t, env.ProjectDir, map[string]any{
				"sessionId": sessionID,
				"cardId":    "card-ask-1",
				"answers":   c.answers,
			})
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
		})
	}
	// None of the rejected batches wrote a settlement.
	if _, ok := cardsettle.GetCardSettlement(sessionID, "card-ask-1"); ok {
		t.Fatal("a rejected answer wrote a settlement")
	}
}

func TestServeCardAnswerRejectsUnknownAndNonAnswerableCards(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "T", "", "", "default", "chat")
	require.NoError(t, err)
	seedCardMessage(t, env.ProjectDir, sessionID, "card-todo-1") // a content card, not answerable

	resp := postCardAnswer(t, env.ProjectDir, map[string]any{
		"sessionId": sessionID,
		"cardId":    "nope",
		"answers":   []map[string]any{{"id": "q1", "selected": []string{"A"}}},
	})
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)

	resp = postCardAnswer(t, env.ProjectDir, map[string]any{
		"sessionId": sessionID,
		"cardId":    "card-todo-1",
		"answers":   []map[string]any{{"id": "q1", "selected": []string{"A"}}},
	})
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

	// Missing fields.
	req := projectCookie(newRequest(t, http.MethodPost, "/api/cards/answer", map[string]any{"sessionId": sessionID}), env.ProjectDir)
	assert.Equal(t, http.StatusBadRequest, callHandler(ServeCardAnswer, req).Code)
	// Wrong method.
	assert.Equal(t, http.StatusMethodNotAllowed,
		callHandler(ServeCardAnswer, newRequest(t, http.MethodGet, "/api/cards/answer", nil)).Code)
}

func TestServeCardAnswerSettlesAPendingWaiterCard(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "T", "", "", "default", "chat")
	require.NoError(t, err)

	// A blocking confirmation waiting in the registry (its block may not be
	// persisted yet).
	cardreq.Default().ResetForTest()
	t.Cleanup(cardreq.Default().ResetForTest)
	confirmData := map[string]any{
		"title": "删除任务",
		"options": []any{
			map[string]any{"id": "allow", "label": "允许"},
			map[string]any{"id": "deny", "label": "拒绝"},
		},
	}
	cardID, outcome, err := cardreq.Default().Open(cardreq.OpenRequest{
		SessionID: sessionID,
		CardID:    "card-req-w1",
		Tag:       "confirm",
		Title:     "删除任务",
		Data:      confirmData,
		Channel:   cardreqStateWaiter,
	})
	require.NoError(t, err)
	require.Equal(t, "card-req-w1", cardID)

	resp := postCardAnswer(t, env.ProjectDir, map[string]any{
		"sessionId": sessionID,
		"cardId":    cardID,
		"answers":   []map[string]any{{"id": "decision", "selected": []string{"allow"}}},
	})
	require.Equal(t, http.StatusOK, resp.StatusCode)

	select {
	case out := <-outcome:
		assert.Equal(t, "settled", out.State)
		require.Len(t, out.Answers, 1)
		assert.Equal(t, "allow", out.Answers[0].Selected[0])
	default:
		t.Fatal("the pending waiter received no outcome")
	}

	// The registry's event handler persisted the settlement.
	got, ok := cardsettle.GetCardSettlement(sessionID, cardID)
	require.True(t, ok)
	assert.Equal(t, "confirm", got.Tag)
	assert.Equal(t, "settled", got.State)

	// Answering again is a conflict (the card is no longer open).
	resp = postCardAnswer(t, env.ProjectDir, map[string]any{
		"sessionId": sessionID,
		"cardId":    cardID,
		"answers":   []map[string]any{{"id": "decision", "selected": []string{"deny"}}},
	})
	assert.Equal(t, http.StatusConflict, resp.StatusCode)
}

// A card block that already carries a terminal state cannot be answered. The
// startup migration rewrites the old AskUserQuestion tool blocks into ask cards
// with state "settled" and writes no card_settlements row; without this check
// such a card is found by its block, settled again, and sends a second user
// message.
func TestServeCardAnswerRefusesSettledBlockWithoutSettlement(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "T", "", "", "default", "chat")
	require.NoError(t, err)
	service.TrySetSessionRunning(sessionID)
	t.Cleanup(func() { service.SetSessionRunning(sessionID, false) })
	seedCardMessageWith(t, env.ProjectDir, sessionID,
		`{"blocks":[{"type":"card","id":"card-migrated-1","name":"ask","state":"settled","channel":"message",`+
			`"input":{"questions":[{"id":"q1","question":"选哪个","multiSelect":false,"options":[{"label":"A"},{"label":"B"}]}]},`+
			`"text":"等待你的回答"}]}`)

	// No settlement row on file: the block's own state is the only record.
	_, hasRow := cardsettle.GetCardSettlement(sessionID, "card-migrated-1")
	require.False(t, hasRow, "the fixture must not carry a settlement row")

	before, err := service.GetMessagesBySessionID(sessionID)
	require.NoError(t, err)
	userMessagesBefore := countUserMessages(before)

	resp := postCardAnswer(t, env.ProjectDir, map[string]any{
		"sessionId": sessionID,
		"cardId":    "card-migrated-1",
		"answers":   []map[string]any{{"id": "q1", "selected": []string{"A"}}},
	})
	require.Equal(t, http.StatusConflict, resp.StatusCode)

	if _, ok := cardsettle.GetCardSettlement(sessionID, "card-migrated-1"); ok {
		t.Fatal("a settled card block was settled a second time")
	}
	after, err := service.GetMessagesBySessionID(sessionID)
	require.NoError(t, err)
	assert.Equal(t, userMessagesBefore, countUserMessages(after), "no user message may be sent for a settled card")
	queued, err := service.GetQueuedMessages(sessionID)
	require.NoError(t, err)
	assert.Empty(t, queued)
}

// countUserMessages is how many user turns a session carries (the card answer
// message would show up here, or in the queue while the session is busy).
func countUserMessages(msgs []model.ChatMessage) int {
	n := 0
	for _, m := range msgs {
		if m.Role == "user" {
			n++
		}
	}
	return n
}

// A credential card sits in the pending registry like any other waiter card,
// but it must NOT be answerable here: its value only lands through
// POST /api/secrets/request/respond, so settling it through the generic
// endpoint would report "saved" with nothing in the vault.
func TestServeCardAnswerRefusesSecretCard(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "T", "", "", "default", "chat")
	require.NoError(t, err)
	service.TrySetSessionRunning(sessionID)
	t.Cleanup(func() { service.SetSessionRunning(sessionID, false) })
	cardreq.Default().ResetForTest()
	t.Cleanup(cardreq.Default().ResetForTest)

	cardID, outcome, err := cardreq.Default().Open(cardreq.OpenRequest{
		SessionID: sessionID, CardID: "card-secret-1", Tag: cardkit.TagSecret,
		Title: "需要填写凭证",
		Data: map[string]any{
			"name":        "OPENAI_API_KEY",
			"description": "调用模型用的 OpenAI 凭证",
			"reason":      "下一步要调用 OpenAI 接口",
		},
		Channel: cardreqStateWaiter,
	})
	require.NoError(t, err)

	resp := postCardAnswer(t, env.ProjectDir, map[string]any{
		"sessionId": sessionID,
		"cardId":    cardID,
		"answers":   []map[string]any{{"id": "decision", "selected": []string{"saved"}}},
	})
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	payload, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Contains(t, string(payload), "/api/secrets/request/respond",
		"the 400 must say where a credential card is answered")

	// The card is still waiting, and nothing was recorded or sent.
	if _, still := cardreq.Default().Pending(sessionID, cardID); !still {
		t.Fatal("a secret card must stay pending: only /api/secrets/request/respond may settle it")
	}
	select {
	case out := <-outcome:
		t.Fatalf("the waiting credential request was woken by the generic answer endpoint: %+v", out)
	default:
	}
	if _, ok := cardsettle.GetCardSettlement(sessionID, cardID); ok {
		t.Fatal("the generic answer endpoint wrote a settlement for a secret card")
	}
	queued, err := service.GetQueuedMessages(sessionID)
	require.NoError(t, err)
	assert.Empty(t, queued)
}

// cardreqStateWaiter is the channel value the registry stores for a blocking
// card; spelled out so the fixture does not depend on an unrelated constant.
const cardreqStateWaiter = "waiter"

func awaitCardAnswerStatus(t *testing.T, ch <-chan int) int {
	t.Helper()
	select {
	case status := <-ch:
		return status
	case <-time.After(10 * time.Second):
		t.Fatal("the in-flight answer never returned")
		return 0
	}
}

// 并发答一张待答的确认卡：第二个请求到达时，第一个的结算处理器还在跑（登记项已
// 认领、card_settlements 还没有行）。它必须被说成「已结束」(409)，不能是
// 「没有这张卡」(404) —— 那是把「刚好输掉竞争」误判成「卡不存在」。
//
// 为了停在这个「认领了、还没落库」的窗口里，本用例临时换掉登记表的事件处理器
// （结算落库的那个在包初始化时就挂上了，若它先跑，行已经写进去了）。
func TestServeCardAnswerConcurrentLoserGetsConflictNotNotFound(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "T", "", "", "default", "chat")
	require.NoError(t, err)

	cardreq.Default().ResetForTest()
	t.Cleanup(cardreq.Default().ResetForTest)
	cardID, _, err := cardreq.Default().Open(cardreq.OpenRequest{
		SessionID: sessionID,
		CardID:    "card-req-race",
		Tag:       "confirm",
		Title:     "删除任务",
		Data: map[string]any{
			"title": "删除任务",
			"options": []any{
				map[string]any{"id": "allow", "label": "允许"},
				map[string]any{"id": "deny", "label": "拒绝"},
			},
		},
		Channel: cardreqStateWaiter,
	})
	require.NoError(t, err)

	entered := make(chan struct{}, 1)
	releaseCh := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseCh) }) }
	restoreHandlers := cardreq.Default().SetEventHandlersForTest([]func(cardreq.Event){
		func(cardreq.Event) {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-releaseCh
		},
	})
	t.Cleanup(func() {
		release()
		restoreHandlers()
	})

	firstStatus := make(chan int, 1)
	go func() {
		resp := postCardAnswer(t, env.ProjectDir, map[string]any{
			"sessionId": sessionID,
			"cardId":    cardID,
			"answers":   []map[string]any{{"id": "decision", "selected": []string{"allow"}}},
		})
		firstStatus <- resp.StatusCode
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		release()
		t.Fatal("the first answer never reached the settlement handler")
	}

	// The card is claimed: Pending is already false while the row is not yet
	// committed — exactly the window the losing answer lands in.
	_, stillPending := cardreq.Default().Pending(sessionID, cardID)
	require.False(t, stillPending, "the card must be claimed while its settlement handlers run")
	_, hasRow := cardsettle.GetCardSettlement(sessionID, cardID)
	require.False(t, hasRow, "this fixture holds the card before its settlement row is committed")

	resp := postCardAnswer(t, env.ProjectDir, map[string]any{
		"sessionId": sessionID,
		"cardId":    cardID,
		"answers":   []map[string]any{{"id": "decision", "selected": []string{"deny"}}},
	})
	assert.Equal(t, http.StatusConflict, resp.StatusCode,
		"a losing concurrent answer must get 409 (already settled), not 404 (card not found)")
	payload, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Contains(t, string(payload), "card is already settled")

	release()
	assert.Equal(t, http.StatusOK, awaitCardAnswerStatus(t, firstStatus))
}

// 已结算的提问卡再被作答时，先给「已结束」(409)，不要去校验这批答案 —— 否则对
// 一张早已答过的卡只传了部分题目，会被说成「答案不合法」(400)。
func TestServeCardAnswerAlreadySettledAskCardIsConflictBeforeValidation(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "T", "", "", "default", "chat")
	require.NoError(t, err)
	prevLang := model.Language
	model.Language = "zh"
	t.Cleanup(func() { model.Language = prevLang })
	service.TrySetSessionRunning(sessionID)
	t.Cleanup(func() { service.SetSessionRunning(sessionID, false) })

	const twoQuestionCard = `{"blocks":[{"type":"card","id":"card-ask-2","name":"ask","input":{"questions":[` +
		`{"id":"q1","question":"选哪个","multiSelect":false,"options":[{"label":"A"},{"label":"B"}]},` +
		`{"id":"q2","question":"再选一个","multiSelect":false,"options":[{"label":"C"},{"label":"D"}]}]},"text":"等待你的回答"}]}`
	seedCardMessageWith(t, env.ProjectDir, sessionID, twoQuestionCard)

	full := postCardAnswer(t, env.ProjectDir, map[string]any{
		"sessionId": sessionID,
		"cardId":    "card-ask-2",
		"answers": []map[string]any{
			{"id": "q1", "selected": []string{"A"}},
			{"id": "q2", "selected": []string{"C"}},
		},
	})
	require.Equal(t, http.StatusOK, full.StatusCode)

	// A partial batch against the answered card: the conflict wins over the
	// batch-shape error.
	partial := postCardAnswer(t, env.ProjectDir, map[string]any{
		"sessionId": sessionID,
		"cardId":    "card-ask-2",
		"answers":   []map[string]any{{"id": "q1", "selected": []string{"B"}}},
	})
	assert.Equal(t, http.StatusConflict, partial.StatusCode)

	got, ok := cardsettle.GetCardSettlement(sessionID, "card-ask-2")
	require.True(t, ok)
	require.Len(t, got.Answers, 2)
	assert.Equal(t, []string{"A"}, got.Answers[0].Selected, "the first answer must stand")
	queued, err := service.GetQueuedMessages(sessionID)
	require.NoError(t, err)
	assert.Len(t, queued, 1, "the refused submit must not send another user message")
}

const handoffCardContent = `{"blocks":[{"type":"card","id":"card-handoff-1","name":"handoff","input":{"handoff":"给下一步的交接内容","routes":["e1"]},"channel":"handoff","text":"已交接给下一步"}]}`

// A handoff card's answer goes to the workflow engine (the handoff hook), not to
// the model as a user message. The hook's verdict decides the response: accepted
// → 200 and the engine records the settlement itself; refused → 409 and no
// settlement row (so the card can still be submitted after the run is resumed).
func TestServeCardAnswerHandoffGoesToWorkflowHook(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	sessionID, err := service.CreateSession(env.ProjectDir, "claude", "T", "", "", "default", "chat")
	require.NoError(t, err)
	seedCardMessageWith(t, env.ProjectDir, sessionID, handoffCardContent)

	oldHook := service.WorkflowHandoffHook
	t.Cleanup(func() { service.WorkflowHandoffHook = oldHook })

	var gotSession, gotCard string
	service.WorkflowHandoffHook = func(s, c string) bool {
		gotSession, gotCard = s, c
		return false // 运行不在等交接：拒绝
	}
	body := map[string]any{
		"sessionId": sessionID,
		"cardId":    "card-handoff-1",
		"answers":   []map[string]any{{"id": "submit", "selected": []string{"submit"}}},
	}
	refused := postCardAnswer(t, env.ProjectDir, body)
	require.Equal(t, http.StatusConflict, refused.StatusCode)
	assert.Equal(t, sessionID, gotSession)
	assert.Equal(t, "card-handoff-1", gotCard)
	_, hasSettlement := cardsettle.GetCardSettlement(sessionID, "card-handoff-1")
	assert.False(t, hasSettlement, "被拒绝的提交不能落结算行（否则这张卡永久报废）")

	// 引擎接受：200，且结算由引擎写（这里用假 hook 模拟它写）。
	service.WorkflowHandoffHook = func(s, c string) bool {
		_, err := cardsettle.SettleCardAnswer(s, c, "handoff", "交接", []model.CardAnswer{{ID: "submit", Selected: []string{"submit"}}}, "settled")
		require.NoError(t, err)
		return true
	}
	ok := postCardAnswer(t, env.ProjectDir, body)
	require.Equal(t, http.StatusOK, ok.StatusCode)
	s, hasSettlement := cardsettle.GetCardSettlement(sessionID, "card-handoff-1")
	require.True(t, hasSettlement)
	assert.Equal(t, "settled", s.State)
	assert.Equal(t, "handoff", s.Tag)

	// 第二次提交：已结算 → 409。
	again := postCardAnswer(t, env.ProjectDir, body)
	assert.Equal(t, http.StatusConflict, again.StatusCode)

	// 批次不对（不是 submit）→ 400，且不调 hook。用一张未结算的新卡来验，
	// 已结算的卡会在校验批次之前就报 409。
	seedCardMessageWith(t, env.ProjectDir, sessionID, strings.Replace(handoffCardContent, "card-handoff-1", "card-handoff-2", 1))
	service.WorkflowHandoffHook = func(string, string) bool {
		t.Fatal("hook must not be called for an invalid batch")
		return false
	}
	bad := postCardAnswer(t, env.ProjectDir, map[string]any{
		"sessionId": sessionID,
		"cardId":    "card-handoff-2",
		"answers":   []map[string]any{{"id": "submit", "selected": []string{"yes"}}},
	})
	assert.Equal(t, http.StatusBadRequest, bad.StatusCode)
}
