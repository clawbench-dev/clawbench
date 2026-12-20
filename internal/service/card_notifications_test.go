package service

import (
	"sync"
	"testing"
	"time"

	"clawbench/internal/cardreq"
	"clawbench/internal/ws"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 一张卡开始等人 → card_pending（带卡片 id / 标题 / 详情）；结算后 → card_resolved，
// 补发用的 card_pending 行也被清掉（别让离线客户端收到一个早就结束的等待）。
func TestCardRegistryEventsEmitCardStatuses(t *testing.T) {
	db := setupPushNotificationTest(t, "session-card-notify")

	mgr := ws.NewManagerForTest()
	ws.SetManagerForTest(mgr)
	defer ws.SetManagerForTest(nil)

	var writeMu sync.Mutex
	sub := mgr.Subscribe(nil, &writeMu, "card-notify-client", "")

	cardreq.Default().ResetForTest()
	t.Cleanup(cardreq.Default().ResetForTest)

	cardID, out, err := cardreq.Default().Open(cardreq.OpenRequest{
		SessionID: "session-card-notify",
		Tag:       "confirm",
		Title:     "删除任务",
		Detail:    "任务「每日备份」",
		Channel:   "waiter",
	})
	require.NoError(t, err)

	// card_pending 广播出去了，字段就是通知要用的那三个。
	var pendingData *ws.SessionUpdateData
	require.Eventually(t, func() bool {
		for _, ev := range sub.GetBufferedEvents() {
			if ev.Event != "session_update" {
				continue
			}
			if d, ok := ev.Data.(*ws.SessionUpdateData); ok && d.Status == ws.StatusCardPending {
				pendingData = d
				return true
			}
		}
		return false
	}, 2*time.Second, 10*time.Millisecond, "opening a card must announce card_pending")
	assert.Equal(t, "session-card-notify", pendingData.SessionID)
	assert.Equal(t, cardID, pendingData.CardID)
	assert.Equal(t, "删除任务", pendingData.CardTitle)
	assert.Equal(t, "任务「每日备份」", pendingData.CardDetail)

	// 离线补发队列里也有一条 card_pending（带卡片 id），结清后应被删掉。
	var payload string
	require.NoError(t, db.QueryRow(
		"SELECT payload FROM pending_events WHERE event_type = 'session_update'",
	).Scan(&payload))
	assert.Contains(t, payload, cardID)

	// 用户作答 → card_resolved 广播，等待者拿到答案，待处理的 card_pending 行消失。
	require.NoError(t, cardreq.Default().Settle("session-card-notify", cardID, nil))
	select {
	case res := <-out:
		assert.Equal(t, cardreq.StateSettled, res.State)
	case <-time.After(time.Second):
		t.Fatal("the waiter must be woken")
	}

	var sawResolved bool
	require.Eventually(t, func() bool {
		for _, ev := range sub.GetBufferedEvents() {
			if ev.Event != "session_update" {
				continue
			}
			if d, ok := ev.Data.(*ws.SessionUpdateData); ok && d.Status == ws.StatusCardResolved && d.CardID == cardID {
				sawResolved = true
				return true
			}
		}
		return false
	}, 2*time.Second, 10*time.Millisecond, "resolving a card must announce card_resolved")
	assert.True(t, sawResolved)

	require.Eventually(t, func() bool {
		return pendingEventCount(t, db) == 0
	}, time.Second, 10*time.Millisecond, "the stored card_pending event must be dropped once the card is done")
}
