package service

import (
	"context"
	"testing"
	"time"

	"clawbench/internal/cardreq"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// resetCardCleanupState puts the process-wide card registry and the owner
// lookup in a known state for one test: no pending cards, no hook, no session
// runners/turns left over.
func resetCardCleanupState(t *testing.T) {
	t.Helper()
	cleanupAllSessionState()
	cardreq.Default().ResetForTest()
	cardreq.SetOwnerLookup(CurrentTurnOwner)
	t.Cleanup(func() {
		cardreq.SetOwnerLookup(nil)
		cardreq.Default().ResetForTest()
		cleanupAllSessionState()
	})
}

// openTurnCard registers a card the way a turn's producer does (an ACP
// permission request, an elicitation, an MCP tool confirmation) and hands back
// its card id and waiter channel.
func openTurnCard(t *testing.T, sessionID string) (string, <-chan cardreq.Outcome) {
	t.Helper()
	cardID, ch, err := cardreq.Default().Open(cardreq.OpenRequest{
		SessionID: sessionID,
		Tag:       "confirm",
		Title:     "rm -rf /tmp/x",
		Detail:    "rm -rf /tmp/x",
		Channel:   "waiter",
	})
	require.NoError(t, err)
	return cardID, ch
}

// beginRegisteredTurn starts a turn on sessionID the way runTurnStart and the
// group orchestrator do: claim the session's runner and register the turn, so
// CurrentTurnOwner (the injected lookup) answers with this turn's token.
func beginRegisteredTurn(t *testing.T, sessionID string) uint64 {
	t.Helper()
	// Claim the runner like runTurnStart does; a second turn on the same
	// session just re-registers the turn (the later one wins).
	TryClaimSessionRun(sessionID)
	_, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	turnID := RegisterSessionTurnCancel(sessionID, cancel)
	t.Cleanup(func() { UnregisterSessionTurnCancel(sessionID) })
	require.NotZero(t, turnID, "every registered turn gets an id")
	return turnID
}

// 回合收尾：只收本回合登记的卡，等待者收到 StateCancelled；不属于本回合的卡
// （无主的、上一回合漏下的）原样留着。
func TestCancelTurnCardsClosesOnlyTheTurnsOwnCards(t *testing.T) {
	resetCardCleanupState(t)
	sessionID := "turn-card-1"

	// 一张没有归属的卡（本会话此刻没有回合在跑）。
	unownedID, unownedCh := openTurnCard(t, sessionID)

	// 上一回合的卡：上一回合没来得及收（或漏了），它属于上一回合。
	prevTurnID := beginRegisteredTurn(t, sessionID)
	prevID, prevCh := openTurnCard(t, sessionID)

	// 本回合。
	turnID := beginRegisteredTurn(t, sessionID)
	ownID, ownCh := openTurnCard(t, sessionID)

	require.Equal(t, 1, cancelTurnCards(turnID), "only this turn's card may be closed")

	select {
	case out := <-ownCh:
		assert.Equal(t, cardreq.StateCancelled, out.State, "the waiter must be told its card is dead")
	case <-time.After(time.Second):
		t.Fatal("cancelling the turn's cards must wake the waiter")
	}
	for name, ch := range map[string]<-chan cardreq.Outcome{"unowned": unownedCh, "previous turn": prevCh} {
		select {
		case out := <-ch:
			t.Fatalf("%s card must survive this turn's cleanup, got %+v", name, out)
		default:
		}
	}
	pending := cardreq.Default().PendingBySession(sessionID)
	require.Len(t, pending, 2)
	assert.ElementsMatch(t, []string{unownedID, prevID}, cardIDsOf(pending))
	assert.NotContains(t, cardIDsOf(pending), ownID)
	assert.Empty(t, cardreq.Default().PendingBySession("other-session"))

	// 上一回合自己的收尾仍然只能收它自己的卡（本回合的已经没了）。
	require.Equal(t, 1, cancelTurnCards(prevTurnID))
	select {
	case out := <-prevCh:
		assert.Equal(t, cardreq.StateCancelled, out.State)
	case <-time.After(time.Second):
		t.Fatal("the previous turn's cleanup must still close its own card")
	}
	select {
	case out := <-unownedCh:
		t.Fatalf("an unowned card is never closed by a turn, got %+v", out)
	default:
	}
}

// 回合结束后才登记的卡（模拟后台任务那个迟到的 session/request_permission）：
// 登记时没有回合在跑 → 没有归属 → 任何回合的收尾都不碰它，用户还能作答。
func TestCancelTurnCardsLeavesLateUnownedCardAnswerable(t *testing.T) {
	resetCardCleanupState(t)
	sessionID := "turn-card-late"

	turnID := beginRegisteredTurn(t, sessionID)
	// 回合里的正常卡，被本回合收掉。
	_, ownCh := openTurnCard(t, sessionID)
	require.Equal(t, 1, cancelTurnCards(turnID))
	<-ownCh
	// 回合收尾（runTurnStart 在 finalize 前就清掉了 turn 注册）。
	UnregisterSessionTurnCancel(sessionID)

	// 迟到的权限请求：现在没有回合在跑。
	lateID, lateCh := openTurnCard(t, sessionID)

	// 同一回合再收一次、以及后面新起的回合，都不能把它收走。
	assert.Equal(t, 0, cancelTurnCards(turnID), "a finished turn's cleanup must not touch a card that arrived later")
	nextTurnID := beginRegisteredTurn(t, sessionID)
	assert.Equal(t, 0, cancelTurnCards(nextTurnID), "a later turn owns only its own cards")

	select {
	case out := <-lateCh:
		t.Fatalf("the late card must stay answerable, got %+v", out)
	default:
	}
	require.NoError(t, cardreq.Default().Settle(sessionID, lateID, nil),
		"the user must still be able to answer the late card")
	select {
	case out := <-lateCh:
		assert.Equal(t, cardreq.StateSettled, out.State)
	case <-time.After(time.Second):
		t.Fatal("settling the late card must wake its waiter")
	}
}

// 并行群聊：成员的卡登记在群时间线上，归属是「群回合」。成员 A 结束（它自己的
// 回合 id）收不到成员 B 的卡 —— 旧实现用「seq >= A 开始时的 floor」会把 B 在
// A 开始之后登记的卡一起收掉，B 的工具调用就被静默取消了。
func TestCancelTurnCardsSparesSiblingMembersCardInParallelGroup(t *testing.T) {
	resetCardCleanupState(t)
	cleanup := notificationWriteTestDB(t)
	defer cleanup()

	pid := store.ProjectIDForTest(t, "/proj")
	_, err := store.WriteExec(
		`INSERT INTO chat_sessions (id, project_id, backend, title, session_type) VALUES ('grp-cards', ?, 'claude', 'Standup', 'group')`, pid,
	)
	require.NoError(t, err)
	for _, memberID := range []string{"mem-a", "mem-b"} {
		_, err = store.WriteExec(
			`INSERT INTO chat_sessions (id, project_id, backend, title, session_type, group_id) VALUES (?, ?, 'claude', '', 'group_member', 'grp-cards')`,
			memberID, pid,
		)
		require.NoError(t, err)
	}
	require.Equal(t, "grp-cards", ResolveGroupTimelineID("mem-a"))
	require.Equal(t, "grp-cards", ResolveGroupTimelineID("mem-b"))

	// 群回合在跑（group_orchestrator.go 在群 id 上登记）。
	groupTurnID := beginRegisteredTurn(t, "grp-cards")

	// 成员 A 的回合开始：成员行没有 runner，这个注册在生产里是空操作，
	// 但它仍然拿到一个全新的 turn id —— 正是成员 A finalize 时用的那个。
	_, cancelA := context.WithCancel(context.Background())
	defer cancelA()
	memberATurnID := RegisterSessionTurnCancel("mem-a", cancelA)
	require.NotEqual(t, groupTurnID, memberATurnID)

	// 成员 B 在 A 开始之后登记权限卡（生产者登记在群时间线上）。
	cardB, chB := openTurnCard(t, ResolveGroupTimelineID("mem-b"))

	// 成员 A 先结束：按自己的 turn id 收尾，B 的卡必须活着。
	require.Equal(t, 0, cancelTurnCards(memberATurnID),
		"a member turn must not close a sibling member's card")
	select {
	case out := <-chB:
		t.Fatalf("the sibling member's card must survive, got %+v", out)
	default:
	}
	pending := cardreq.Default().PendingBySession("grp-cards")
	require.Len(t, pending, 1)
	assert.Equal(t, cardB, pending[0].CardID)

	// 群回合结束：按群回合的归属，成员的卡才被收走。
	require.Equal(t, 1, cancelTurnCards(groupTurnID),
		"the group turn's end is what closes the members' cards")
	select {
	case out := <-chB:
		assert.Equal(t, cardreq.StateCancelled, out.State)
	case <-time.After(time.Second):
		t.Fatal("ending the group turn must wake the member's card waiter")
	}
	assert.Empty(t, cardreq.Default().PendingBySession("grp-cards"))
	assert.Empty(t, cardreq.Default().PendingSessionIDs(), "the session list's shield must go out")
}

// 单人会话里两个回合不并发，但归属仍然是精确匹配：本次收尾不会替上一回合清理，
// 也不会碰「同一会话里此刻没有归属」的卡。上一回合自己收尾时只收自己的。
func TestCancelTurnCardsDoesNotSweepAnExclusiveSessionsStaleCards(t *testing.T) {
	resetCardCleanupState(t)
	sessionID := "turn-card-2"

	// 上一回合的卡（回合已经结束、卡漏下了）。
	beginRegisteredTurn(t, sessionID)
	staleID, staleCh := openTurnCard(t, sessionID)
	UnregisterSessionTurnCancel(sessionID)

	// 本回合。
	turnID := beginRegisteredTurn(t, sessionID)
	ownID, ownCh := openTurnCard(t, sessionID)

	require.Equal(t, 1, cancelTurnCards(turnID), "only this turn's card is swept")
	select {
	case out := <-ownCh:
		assert.Equal(t, cardreq.StateCancelled, out.State)
	case <-time.After(time.Second):
		t.Fatal("this turn's card must be cancelled")
	}
	select {
	case out := <-staleCh:
		t.Fatalf("a card owned by another turn must not be swept, got %+v", out)
	default:
	}
	pending := cardreq.Default().PendingBySession(sessionID)
	require.Len(t, pending, 1)
	assert.Equal(t, staleID, pending[0].CardID)

	// 上一回合自己不在了，它的卡只能靠作答/过期/连接断开收场；此时作答仍然有效。
	require.NoError(t, cardreq.Default().Settle(sessionID, staleID, nil))
	<-staleCh
	require.NotEqual(t, ownID, staleID)
}

func cardIDsOf(cards []cardreq.PendingCard) []string {
	out := make([]string, 0, len(cards))
	for _, c := range cards {
		out = append(out, c.CardID)
	}
	return out
}
