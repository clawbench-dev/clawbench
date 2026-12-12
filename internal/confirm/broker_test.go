package confirm

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// newTestBroker 造一个可注入「有没有人在线」与「推送结果」的 Broker，
// 并把事件记下来供断言。
func newTestBroker(online bool) (*Broker, *[]Event) {
	var events []Event
	b := NewBroker()
	b.hasClient = func() bool { return online }
	b.publish = func(ev Event) bool {
		events = append(events, ev)
		return true
	}
	return b, &events
}

func TestRequestAllowed(t *testing.T) {
	b, events := newTestBroker(true)
	errCh := make(chan error, 1)
	go func() {
		errCh <- b.Request(context.Background(), "/api/tasks/1", "删除任务", "任务「每日备份」每天 18:00")
	}()

	// 等到确认已被登记并且卡片已经推送，再回答。pending 先于 publish 写入，
	// 只等 pending 会在这两步之间抢跑（慢一点的机器上必现）。
	var id string
	require.Eventually(t, func() bool {
		b.mu.Lock()
		for k := range b.pending {
			id = k
		}
		b.mu.Unlock()
		return id != "" && len(*events) == 1
	}, time.Second, time.Millisecond)

	require.Len(t, *events, 1, "应该先推一张确认卡片")
	ev := (*events)[0]
	require.Equal(t, "删除任务", ev.Title)
	require.Equal(t, "任务「每日备份」每天 18:00", ev.Detail)
	require.Equal(t, "/api/tasks/1", ev.Tool)
	require.Greater(t, ev.ExpiresAt, time.Now().UnixMilli(), "expires_at 是毫秒时间戳且在未来")

	require.NoError(t, b.ResolveByUser(id, true))
	require.NoError(t, <-errCh, "允许后应放行")
	require.Zero(t, b.Pending())
}

func TestRequestDenied(t *testing.T) {
	b, _ := newTestBroker(true)
	errCh := make(chan error, 1)
	go func() { errCh <- b.Request(context.Background(), "/api/tasks/1", "删除任务", "x") }()
	id := waitOnePending(t, b)
	require.NoError(t, b.ResolveByUser(id, false))
	require.ErrorIs(t, <-errCh, ErrDenied)
}

func TestRequestOffline(t *testing.T) {
	b, events := newTestBroker(false)
	start := time.Now()
	err := b.Request(context.Background(), "/api/tasks/1", "删除任务", "x")
	require.ErrorIs(t, err, ErrNoClient)
	require.Less(t, time.Since(start), 500*time.Millisecond, "不在线必须立刻拒绝，不排队等")
	require.Empty(t, *events, "不在线时连卡片都不该推")
	require.Zero(t, b.Pending())
}

func TestRequestTimeout(t *testing.T) {
	if testing.Short() {
		t.Skip("需要 2 分钟超时")
	}
	// 直接改时间源不现实（超时用的是真实 timer），这里用一个很短的等价场景：
	// 通过把 now 拨前 2 分钟再 Request，确保 timer 立刻到期。
	b, _ := newTestBroker(true)
	b.now = func() time.Time { return time.Now().Add(-2 * time.Minute) }
	err := b.Request(context.Background(), "/api/tasks/1", "删除任务", "x")
	require.ErrorIs(t, err, ErrTimeout)
	require.Zero(t, b.Pending(), "超时的确认必须从 pending 里摘掉")
}

func TestResolveUnknownOrTwice(t *testing.T) {
	b, _ := newTestBroker(true)
	require.ErrorIs(t, b.ResolveByUser("nope", true), ErrUnknownID)

	errCh := make(chan error, 1)
	go func() { errCh <- b.Request(context.Background(), "/api/tasks/1", "删除任务", "x") }()
	id := waitOnePending(t, b)
	require.NoError(t, b.ResolveByUser(id, true))
	require.NoError(t, <-errCh)
	// 同一次确认回答第二次必须失败，不能执行两遍。
	require.ErrorIs(t, b.ResolveByUser(id, true), ErrUnknownID)
}

func TestCloseUnblocksWaiter(t *testing.T) {
	b, _ := newTestBroker(true)
	errCh := make(chan error, 1)
	go func() { errCh <- b.Request(context.Background(), "/api/tasks/1", "删除任务", "x") }()
	_ = waitOnePending(t, b)
	b.Close()
	require.ErrorIs(t, <-errCh, ErrShuttingDown)

	// 关闭后不再接受新的确认请求（不留没人回答的卡片）。
	require.ErrorIs(t, b.Request(context.Background(), "/api/tasks/1", "删除任务", "x"), ErrShuttingDown)
}

func waitOnePending(t *testing.T, b *Broker) string {
	t.Helper()
	var id string
	require.Eventually(t, func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		for k := range b.pending {
			id = k
		}
		return id != ""
	}, time.Second, time.Millisecond)
	return id
}
