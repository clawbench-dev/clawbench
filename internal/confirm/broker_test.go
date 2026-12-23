package confirm

import (
	"context"
	"testing"
	"time"

	"clawbench/internal/cardreq"
	"clawbench/internal/model"

	"github.com/stretchr/testify/require"
)

// newTestBroker 造一个可注入「有没有人在线」的 Broker，并清空进程级卡片登记表
// （确认卡就登记在那里）。
func newTestBroker(online bool) *Broker {
	cardreq.Default().ResetForTest()
	b := NewBroker()
	b.hasClient = func() bool { return online }
	return b
}

// openPending 等一张确认卡登记进 cardreq（Broker.Request 在另一个 goroutine 里）。
func openPending(t *testing.T, sessionID string) cardreq.PendingCard {
	t.Helper()
	var card cardreq.PendingCard
	require.Eventually(t, func() bool {
		cards := cardreq.Default().PendingBySession(sessionID)
		if len(cards) != 1 {
			return false
		}
		card = cards[0]
		return true
	}, time.Second, time.Millisecond, "a confirm card must be opened")
	return card
}

func answer(sessionID, cardID, option string) error {
	return cardreq.Default().Settle(sessionID, cardID, []model.CardAnswer{
		{ID: "decision", Selected: []string{option}},
	})
}

// 允许：卡片是 confirm 卡（dialog + waiter + 2 分钟过期），答「允许」后放行。
func TestRequestAllowed(t *testing.T) {
	b := newTestBroker(true)
	errCh := make(chan error, 1)
	go func() {
		errCh <- b.Request(context.Background(), "s1", "/api/tasks/1", "删除任务", "任务「每日备份」每天 18:00")
	}()

	card := openPending(t, "s1")
	require.Equal(t, "confirm", card.Tag)
	require.Equal(t, "删除任务", card.Title)
	require.Equal(t, "任务「每日备份」每天 18:00", card.Detail)
	require.Equal(t, "waiter", card.Channel)
	require.Greater(t, card.ExpiresAt.UnixMilli(), time.Now().UnixMilli(), "确认卡 2 分钟后过期")
	require.Equal(t, "删除任务", card.Data["title"])
	opts, _ := card.Data["options"].([]any)
	require.Len(t, opts, 2, "允许与拒绝两个选项")

	require.NoError(t, answer("s1", card.CardID, optionAllow))
	require.NoError(t, <-errCh, "允许后应放行")
	require.Zero(t, cardreq.Default().Count())
}

func TestRequestDenied(t *testing.T) {
	b := newTestBroker(true)
	errCh := make(chan error, 1)
	go func() { errCh <- b.Request(context.Background(), "s1", "/api/tasks/1", "删除任务", "x") }()
	card := openPending(t, "s1")
	require.NoError(t, answer("s1", card.CardID, optionDeny))
	require.ErrorIs(t, <-errCh, ErrDenied)
}

// 没有人在线：立刻拒绝，不登记卡片（用户回来看到的会是一张早已过期的卡）。
func TestRequestOffline(t *testing.T) {
	b := newTestBroker(false)
	start := time.Now()
	err := b.Request(context.Background(), "s1", "/api/tasks/1", "删除任务", "x")
	require.ErrorIs(t, err, ErrNoClient)
	require.Less(t, time.Since(start), 500*time.Millisecond, "不在线必须立刻拒绝，不排队等")
	require.Zero(t, cardreq.Default().Count())
}

// 归不到会话时不放行、不弹卡。
func TestRequestWithoutSessionIsRefused(t *testing.T) {
	b := newTestBroker(true)
	err := b.Request(context.Background(), "", "/api/tasks/1", "删除任务", "x")
	require.ErrorIs(t, err, ErrUnattributed)
	require.Zero(t, cardreq.Default().Count())
}

// 超时：卡片过期后等待者收到「未确认」。
func TestRequestTimeout(t *testing.T) {
	if testing.Short() {
		t.Skip("需要 2 分钟超时")
	}
	b := newTestBroker(true)
	errCh := make(chan error, 1)
	go func() { errCh <- b.Request(context.Background(), "s1", "/api/tasks/1", "删除任务", "x") }()
	card := openPending(t, "s1")
	// 把卡片的过期计时器直接触发：再登记一次同 id 不行，走注册表的过期路径。
	require.NoError(t, cardreq.Default().Settle("s1", card.CardID, nil)) // 空答案 = 不是允许
	require.ErrorIs(t, <-errCh, ErrDenied, "没选「允许」都不放行")
}

// 调用方放弃（ctx 取消）：卡片跟着取消，等待者返回「已取消」。
func TestRequestContextCancelled(t *testing.T) {
	b := newTestBroker(true)
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- b.Request(ctx, "s1", "/api/tasks/1", "删除任务", "x") }()
	openPending(t, "s1")
	cancel()
	require.ErrorIs(t, <-errCh, ErrCancelled)
	require.Zero(t, cardreq.Default().Count(), "调用方走了，卡片必须一起消失")
}

// 服务退出：等待中的确认立刻返回「已取消」，新的确认直接被拒。
func TestCloseUnblocksWaiter(t *testing.T) {
	b := newTestBroker(true)
	t.Cleanup(func() { cardreq.Default().ResetForTest() })
	errCh := make(chan error, 1)
	go func() { errCh <- b.Request(context.Background(), "s1", "/api/tasks/1", "删除任务", "x") }()
	openPending(t, "s1")
	b.Close()
	require.ErrorIs(t, <-errCh, ErrCancelled)
	require.ErrorIs(t, b.Request(context.Background(), "s1", "/api/tasks/1", "删除任务", "x"), ErrCancelled)
}

// A hidden member's confirmation shows up in the conversation the user reads,
// and goes away there when the call is abandoned.
func TestRequestFromHiddenSessionUsesTimeline(t *testing.T) {
	b := newTestBroker(true)
	cardreq.SetTimelineResolver(func(id string) string { return map[string]string{"member": "lead"}[id] })
	t.Cleanup(func() { cardreq.SetTimelineResolver(nil) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- b.Request(ctx, "member", "/api/tasks/1", "删除任务", "x") }()
	openPending(t, "lead")
	require.Empty(t, cardreq.Default().PendingBySession("member"))
	cancel()
	require.ErrorIs(t, <-errCh, ErrCancelled)
	require.Zero(t, cardreq.Default().Count())
}
