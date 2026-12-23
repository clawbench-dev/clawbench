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
