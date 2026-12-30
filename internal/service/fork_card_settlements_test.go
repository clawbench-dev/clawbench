package service_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/cardsettle"
	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"
)

// An ask card block as the platform stores it: no outcome, the answer lives in
// card_settlements.
const openAskCardBlock = `{"blocks":[{"type":"card","id":"card-ask-1","name":"ask","done":true,"state":"open","channel":"message","input":{"questions":[{"id":"q1","question":"选哪个？","multiSelect":false,"options":[{"label":"A"},{"label":"B"}]}]}}]}`

// settleAskCard records the user's answer to card-ask-1 in the source session
// and (optionally) marks it delivered, as if the source session's model had
// already received the receipt.
func settleAskCard(t *testing.T, sessionID, cardID string, delivered bool) {
	t.Helper()
	_, err := cardsettle.SettleCardAnswer(sessionID, cardID, "ask", "选哪个？",
		[]model.CardAnswer{{ID: "q1", Selected: []string{"A"}}}, "settled")
	require.NoError(t, err)
	if delivered {
		_, err = store.UnsafeDBForTest().Exec(
			`UPDATE card_settlements SET notified_at = CURRENT_TIMESTAMP WHERE session_id = ? AND card_id = ?`,
			sessionID, cardID)
		require.NoError(t, err)
	}
}

// cardBlocks decodes a message content into its card blocks. Content that is
// not a block document (a plain-text message) has none.
func cardBlocks(t *testing.T, content string) []model.ContentBlock {
	t.Helper()
	if !strings.Contains(content, `"type":"card"`) {
		return nil
	}
	var doc struct {
		Blocks []model.ContentBlock `json:"blocks"`
	}
	require.NoError(t, json.Unmarshal([]byte(content), &doc))
	var out []model.ContentBlock
	for _, b := range doc.Blocks {
		if b.Type == "card" {
			out = append(out, b)
		}
	}
	return out
}

// ---------- rewind: a card cut back becomes answerable again ----------

// A rewind that keeps the card's message but deletes the answer message after
// it must drop the settlement row: otherwise the card stays "already answered"
// (first write wins) and clicking it again returns 409 forever.
func TestRewindSession_ClearsSettlementOfCardsAtOrAfterAnchor(t *testing.T) {
	setupCardSettlements(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")
	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "帮我选一个", nil, false, "")
	require.NoError(t, err)
	// The anchor IS the assistant message that carries the card; rewinding to it
	// keeps the card block but deletes the answer message after it.
	anchorID, err := service.AddChatMessage("/project", "claude", sessID, "assistant", openAskCardBlock, nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "user", "答：A", nil, false, "")
	require.NoError(t, err)

	settleAskCard(t, sessID, "card-ask-1", true)

	_, err = service.TruncateSessionAfterMessage(sessID, anchorID)
	require.NoError(t, err)

	got, err := cardsettle.GetCardSettlements(sessID)
	require.NoError(t, err)
	assert.NotContains(t, got, "card-ask-1",
		"a settlement of a card at/after the rewind anchor must be dropped")

	// The card block is still in the surviving message and is open again: the
	// answer path must see it as answerable (no settlement, no block state).
	msgs, err := service.GetChatHistory("/project", "claude", sessID)
	require.NoError(t, err)
	var found bool
	for _, m := range msgs {
		for _, b := range cardBlocks(t, m.Content) {
			if b.ID == "card-ask-1" {
				found = true
				assert.NotEqual(t, "settled", b.CardState, "the card must be open again")
				assert.Empty(t, b.CardAnswers)
			}
		}
	}
	require.True(t, found)
}

// A settlement of a card before the anchor (its message survives) is untouched.
func TestRewindSession_KeepsSettlementOfCardsBeforeAnchor(t *testing.T) {
	setupCardSettlements(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")
	_, err := service.AddChatMessage("/project", "claude", sessID, "assistant", openAskCardBlock, nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "user", "答：A", nil, false, "")
	require.NoError(t, err)
	anchorID, err := service.AddChatMessage("/project", "claude", sessID, "assistant",
		`{"blocks":[{"type":"card","id":"card-ask-later","name":"ask","done":true,"channel":"message","input":{"questions":[{"id":"q1","question":"后来","options":[{"label":"是"}]}]}}]}`,
		nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "user", "答：是", nil, false, "")
	require.NoError(t, err)

	settleAskCard(t, sessID, "card-ask-1", true)
	settleAskCard(t, sessID, "card-ask-later", true)

	_, err = service.TruncateSessionAfterMessage(sessID, anchorID)
	require.NoError(t, err)

	got, err := cardsettle.GetCardSettlements(sessID)
	require.NoError(t, err)
	assert.Contains(t, got, "card-ask-1", "a settlement of a card before the anchor must survive")
	assert.NotContains(t, got, "card-ask-later")
}

// ---------- fork: the answer to a card follows the conversation ----------

// A fork copies chat_tool_calls / chat_thinking / card settlements. The
// settlement is what the copied card block's outcome is read from (the stored
// block never carries the answer), so without the copy the branch shows an
// already-answered card as still waiting — and looks answerable again.
func TestForkSession_CopiesCardSettlementAnswers(t *testing.T) {
	setupCardSettlements(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")
	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "帮我选一个", nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", openAskCardBlock, nil, false, "")
	require.NoError(t, err)

	// The source session already delivered the receipt to its own model.
	settleAskCard(t, sessID, "card-ask-1", true)

	newSessID, err := service.ForkSession(sessID, "/project", "🔀 帮我选一个", 0, "")
	require.NoError(t, err)

	// 1. The settlement row is copied under the same card id (the block id in
	//    the copied content is unchanged, so that is what lookups match on).
	got, err := cardsettle.GetCardSettlements(newSessID)
	require.NoError(t, err)
	require.Contains(t, got, "card-ask-1", "the fork must inherit the card's settlement")
	assert.Equal(t, "settled", got["card-ask-1"].State)
	require.Len(t, got["card-ask-1"].Answers, 1)
	assert.Equal(t, []string{"A"}, got["card-ask-1"].Answers[0].Selected)

	// 2. The card block of the fork is annotated as answered, not as waiting.
	msgs, err := service.GetChatHistory("/project", "claude", newSessID)
	require.NoError(t, err)
	annotated := cardsettle.AnnotateCardStates(newSessID, msgs)
	var found bool
	for _, m := range annotated {
		for _, b := range cardBlocks(t, m.Content) {
			if b.ID != "card-ask-1" {
				continue
			}
			found = true
			assert.Equal(t, "settled", b.CardState)
			require.Len(t, b.CardAnswers, 1)
			assert.Equal(t, "q1", b.CardAnswers[0].ID)
			assert.Equal(t, []string{"A"}, b.CardAnswers[0].Selected)
		}
	}
	require.True(t, found, "the fork must carry the card block")

	// 3. The receipt is re-armed for the fork: its model has never been told,
	//    and the notice is the only way it learns the answer.
	notice := cardsettle.TakeCardNotices(newSessID)
	assert.Contains(t, notice, "ask")
	assert.Contains(t, notice, "settled")
	// ...once: a second take has nothing left.
	assert.Empty(t, cardsettle.TakeCardNotices(newSessID))

	// 4. The source keeps its own delivered state — the fork does not re-arm it.
	assert.Empty(t, cardsettle.TakeCardNotices(sessID))
}

// ---------- fork: a card beyond the fork point follows nothing ----------

// The fork point truncated a card away, so its settlement must not be copied:
// TakeCardNotices reports every undelivered row of the session, so a copied row
// whose card is absent from the branch would hand the model a receipt for a
// question this branch never asked.
func TestForkSession_TruncatedCardSettlementIsNotCopied(t *testing.T) {
	setupCardSettlements(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")
	user1ID, err := service.AddChatMessage("/project", "claude", sessID, "user", "第一问", nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", openAskCardBlock, nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "user", "第二问", nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant",
		`{"blocks":[{"type":"card","id":"card-ask-cut","name":"ask","done":true,"state":"open","channel":"message","input":{"questions":[{"id":"q1","question":"后来的问题","options":[{"label":"是"},{"label":"否"}]}]}}]}`,
		nil, false, "")
	require.NoError(t, err)

	settleAskCard(t, sessID, "card-ask-1", false)
	settleAskCard(t, sessID, "card-ask-cut", false)

	// Fork at the first user message: it and its reply survive, everything
	// after is dropped.
	newSessID, err := service.ForkSession(sessID, "/project", "🔀 第一问", user1ID, "")
	require.NoError(t, err)

	got, err := cardsettle.GetCardSettlements(newSessID)
	require.NoError(t, err)
	assert.Contains(t, got, "card-ask-1")
	assert.NotContains(t, got, "card-ask-cut", "a settlement whose card was truncated away must not be copied")

	notice := cardsettle.TakeCardNotices(newSessID)
	assert.Contains(t, notice, "选哪个？")
	assert.NotContains(t, notice, "后来的问题")
}

// ---------- continue: the same copy runs for a continued session ----------

func TestContinueFromExecution_CopiesCardSettlementAnswers(t *testing.T) {
	setupCardSettlements(t)

	taskID := helperCreateScheduledTask(t, "Daily Review", "claude")
	sessID := helperCreateScheduledSession(t, "/project", "claude", "Daily Review")
	execID := helperCreateTaskExecution(t, taskID, sessID, "completed")

	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "梳理一下", nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", openAskCardBlock, nil, false, "")
	require.NoError(t, err)
	settleAskCard(t, sessID, "card-ask-1", true)

	newSessID, _, err := service.ContinueFromExecution(execID, "/project")
	require.NoError(t, err)

	got, err := cardsettle.GetCardSettlements(newSessID)
	require.NoError(t, err)
	require.Contains(t, got, "card-ask-1", "the continued session must inherit the card's settlement")
	assert.Equal(t, "settled", got["card-ask-1"].State)
	require.Len(t, got["card-ask-1"].Answers, 1)
	assert.Equal(t, []string{"A"}, got["card-ask-1"].Answers[0].Selected)
}

// ---------- fork: a handoff card copied into a plain chat is not clickable ----------

// 交接卡是工作流引擎的调度信号。分叉出来的会话不属于任何运行，卡还留在
// 「可提交」状态的话，点下去只会得到「这张交接卡已经不对应任何运行了」。
const openHandoffCardBlock = `{"blocks":[{"type":"card","id":"card-handoff-1","name":"handoff","done":true,"channel":"handoff","input":{"handoff":"交给下一步的内容","routes":["e1"]}}]}`

// 已提交的交接卡（settled）在分叉里保留 settled —— 它确实被提交过、下一步
// 也真的走了，改成 expired 反而让人以为这步没走通。卡片同样不可点。
func TestForkSession_SettledHandoffCardStaysSettled(t *testing.T) {
	setupCardSettlements(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")
	_, err := service.AddChatMessage("/project", "claude", sessID, "assistant", openHandoffCardBlock, nil, false, "")
	require.NoError(t, err)
	_, err = cardsettle.SettleCardAnswer(sessID, "card-handoff-1", "handoff", "交接",
		[]model.CardAnswer{{ID: "submit", Selected: []string{"submit"}}}, "settled")
	require.NoError(t, err)

	newSessID, err := service.ForkSession(sessID, "/project", "🔀 分叉", 0, "")
	require.NoError(t, err)

	got, err := cardsettle.GetCardSettlements(newSessID)
	require.NoError(t, err)
	require.Contains(t, got, "card-handoff-1")
	assert.Equal(t, "settled", got["card-handoff-1"].State,
		"a handoff card that was really submitted keeps its settled state")
	assert.Empty(t, cardsettle.TakeCardNotices(newSessID),
		"a copied handoff card must not re-arm a receipt for the fork's model")
}

// 未提交的交接卡（源里有非 settled 的结算行）：复制过去必须变成 expired，
// 否则在分叉会话里仍显示「提交到下一步」按钮。
func TestForkSession_HandoffCardExpiresWhenCopied(t *testing.T) {
	setupCardSettlements(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")
	_, err := service.AddChatMessage("/project", "claude", sessID, "assistant", openHandoffCardBlock, nil, false, "")
	require.NoError(t, err)
	// 源会话里这张卡被记成 cancelled（运行取消时留下的卡）。
	_, err = store.UnsafeDBForTest().Exec(
		`INSERT INTO card_settlements (session_id, card_id, tag, kind, state, verb, answers, title, data, notified_at)
		 VALUES (?, ?, 'handoff', 'answer', 'cancelled', 'answer', '', '交接', '', NULL)`,
		sessID, "card-handoff-1")
	require.NoError(t, err)

	newSessID, err := service.ForkSession(sessID, "/project", "🔀 分叉", 0, "")
	require.NoError(t, err)

	got, err := cardsettle.GetCardSettlements(newSessID)
	require.NoError(t, err)
	require.Contains(t, got, "card-handoff-1")
	assert.Equal(t, "expired", got["card-handoff-1"].State,
		"an unsubmitted handoff card copied into a plain chat must not stay clickable")
	assert.Empty(t, cardsettle.TakeCardNotices(newSessID),
		"a copied handoff card must not re-arm a receipt for the fork's model")
}

// 没有结算行的交接卡（停在等用户点、或运行取消/失败）：源会话里根本没有
// card_settlements 行，分叉也必须补一行 expired。
func TestForkSession_HandoffCardWithoutSettlementStillExpires(t *testing.T) {
	setupCardSettlements(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")
	_, err := service.AddChatMessage("/project", "claude", sessID, "assistant", openHandoffCardBlock, nil, false, "")
	require.NoError(t, err)

	newSessID, err := service.ForkSession(sessID, "/project", "🔀 分叉", 0, "")
	require.NoError(t, err)

	got, err := cardsettle.GetCardSettlements(newSessID)
	require.NoError(t, err)
	require.Contains(t, got, "card-handoff-1", "a handoff card without a source settlement must still be expired")
	assert.Equal(t, "expired", got["card-handoff-1"].State)
	assert.Equal(t, "handoff", got["card-handoff-1"].Tag)
}

// 交接卡复制过去时把 notified_at 直接标成已送达：普通单聊的模型不认识交接卡，
// 不该在下一轮提示词里收到一条「handoff: expired」回执。
func TestForkSession_HandoffCardDoesNotReArmNotice(t *testing.T) {
	setupCardSettlements(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")
	_, err := service.AddChatMessage("/project", "claude", sessID, "assistant", openHandoffCardBlock, nil, false, "")
	require.NoError(t, err)

	newSessID, err := service.ForkSession(sessID, "/project", "🔀 分叉", 0, "")
	require.NoError(t, err)

	assert.Empty(t, cardsettle.TakeCardNotices(newSessID), "the forked plain chat must not get a handoff receipt")
}
