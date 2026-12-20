package service

import (
	"testing"
	"time"

	"clawbench/internal/cardreq"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// openTurnCard registers a card the way a turn's producer does (an ACP
// permission request, an elicitation, an MCP tool confirmation) and hands back
// its waiter channel.
func openTurnCard(t *testing.T, sessionID string) <-chan cardreq.Outcome {
	t.Helper()
	_, ch, err := cardreq.Default().Open(cardreq.OpenRequest{
		SessionID: sessionID,
		Tag:       "confirm",
		Title:     "rm -rf /tmp/x",
		Detail:    "rm -rf /tmp/x",
		Channel:   "waiter",
	})
	require.NoError(t, err)
	return ch
}

// 回合收尾：本回合登记的卡被取消，等待者收到 StateCancelled，待处理列表清空。
func TestCancelTurnCardsClosesTheTurnsCard(t *testing.T) {
	cardreq.Default().ResetForTest()
	t.Cleanup(cardreq.Default().ResetForTest)

	floor := cardreq.Default().Seq()
	waiter := openTurnCard(t, "turn-card-1")

	require.Equal(t, 1, cancelTurnCards("turn-card-1", floor))

	select {
	case out := <-waiter:
		assert.Equal(t, cardreq.StateCancelled, out.State, "the waiter must be told its card is dead")
	case <-time.After(time.Second):
		t.Fatal("cancelling the turn's cards must wake the waiter")
	}
	assert.Empty(t, cardreq.Default().PendingBySession("turn-card-1"))
	assert.False(t, cardreq.Default().HasPending("turn-card-1"))
	assert.Empty(t, cardreq.Default().PendingSessionIDs(), "the session list's shield must go out")
}

// 单独一个会话没有并发回合：连上一回合漏下的卡也一起收掉 —— ACP 权限请求可能在
// 它所属的 prompt 已经返回之后才被派发，那张卡错过了本回合的收尾，不留下来就永远
// 没人收了。
func TestCancelTurnCardsSweepsStaleCardsOfAnExclusiveSession(t *testing.T) {
	cardreq.Default().ResetForTest()
	t.Cleanup(cardreq.Default().ResetForTest)

	stale := openTurnCard(t, "turn-card-2")
	floor := cardreq.Default().Seq() // 本回合开始
	openTurnCard(t, "turn-card-2")

	require.Equal(t, 2, cancelTurnCards("turn-card-2", floor))
	select {
	case out := <-stale:
		assert.Equal(t, cardreq.StateCancelled, out.State)
	case <-time.After(time.Second):
		t.Fatal("a stale card of an exclusive session must be swept too")
	}
}

// 群聊：成员行的卡登记在群时间线上，收尾必须用同一个口径解析会话 id（否则一张也
// 匹配不到）；同时，本回合开始前就已挂着的同群成员卡（并行回合）不能被误杀。
func TestCancelTurnCardsResolvesGroupTimelineAndSparesSiblingsCard(t *testing.T) {
	cardreq.Default().ResetForTest()
	t.Cleanup(cardreq.Default().ResetForTest)
	cleanup := notificationWriteTestDB(t)
	defer cleanup()

	pid := store.ProjectIDForTest(t, "/proj")
	_, err := store.WriteExec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, session_type) VALUES ('grp-cards', ?, 'claude', 'Standup', 'group')`, pid,
	)
	require.NoError(t, err)
	_, err = store.WriteExec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, session_type, group_id) VALUES ('mem-cards', ?, 'claude', '', 'group_member', 'grp-cards')`, pid,
	)
	require.NoError(t, err)
	require.Equal(t, "grp-cards", ResolveGroupTimelineID("mem-cards"),
		"the fixture must map the member row onto the group timeline")

	// 另一个成员先挂上的卡（登记在群时间线上）。
	sibling := openTurnCard(t, "grp-cards")
	floor := cardreq.Default().Seq() // 本回合（成员 mem-cards）开始
	own := openTurnCard(t, "grp-cards")

	require.Equal(t, 1, cancelTurnCards("mem-cards", floor),
		"the cleanup must find the card through the group timeline")

	select {
	case out := <-own:
		assert.Equal(t, cardreq.StateCancelled, out.State)
	case <-time.After(time.Second):
		t.Fatal("this turn's card must be cancelled")
	}
	select {
	case out := <-sibling:
		t.Fatalf("a card opened before this turn began must survive, got %+v", out)
	default:
	}
	assert.Len(t, cardreq.Default().PendingBySession("grp-cards"), 1)
}
