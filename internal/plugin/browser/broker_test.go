package browser

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sentCommands 是测试里扮演「客户端」收到的那一队命令。
//
// 带锁：推送发生在 Exec 的 goroutine 里，断言在主测试 goroutine 里，直接读
// 一个裸切片在 -race 下就是数据竞争。
type sentCommands struct {
	mu  sync.Mutex
	all []Command
}

func (s *sentCommands) push(c Command) {
	s.mu.Lock()
	s.all = append(s.all, c)
	s.mu.Unlock()
}

func (s *sentCommands) len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.all)
}

func (s *sentCommands) at(i int) Command {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.all[i]
}

// newTestBroker 造一个通道，并用假钩子替换在线判定与推送。
//
// 推送钩子把命令记下来，测试自己扮演「客户端」把结果交回去——这正是真机上
// 客户端做的事（收到 browser_command → 执行 → POST /api/browser/result）。
func newTestBroker(t *testing.T, online bool) (*Broker, *sentCommands) {
	t.Helper()
	b := NewBroker()
	sent := &sentCommands{}
	restore := b.SetHooksForTest(
		func(string) bool { return online },
		func(_ string, ev Command) bool {
			sent.push(ev)
			return true
		},
	)
	t.Cleanup(restore)
	return b, sent
}

func TestExec_NoOwner(t *testing.T) {
	b, _ := newTestBroker(t, true)
	_, err := b.Exec(context.Background(), "click", map[string]any{"ref": "r1"})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrNoOwner)
}

func TestExec_OwnerOffline(t *testing.T) {
	b, _ := newTestBroker(t, false)
	b.Claim("dev-1")
	_, err := b.Exec(context.Background(), "click", nil)
	require.Error(t, err)
	// 认领还在但设备离线：按「没有客户端」处理，不排队干等。
	assert.ErrorIs(t, err, ErrNoOwner)
}

func TestExec_Success(t *testing.T) {
	b, sent := newTestBroker(t, true)
	b.Claim("dev-1")

	done := make(chan struct{})
	var res Result
	var err error
	go func() {
		res, err = b.Exec(context.Background(), "click", map[string]any{"ref": "r7"})
		close(done)
	}()

	// 等命令被推出去，再扮演客户端交回结果。
	require.Eventually(t, func() bool { return sent.len() == 1 }, time.Second, 5*time.Millisecond)
	cmd := sent.at(0)
	assert.Equal(t, "click", cmd.Name)
	assert.Equal(t, "r7", cmd.Args["ref"])
	require.NoError(t, b.Resolve(Result{ID: cmd.ID, OK: true, Text: "snapshot..."}))

	<-done
	require.NoError(t, err)
	assert.Equal(t, "snapshot...", res.Text)
	assert.Zero(t, b.Pending(), "等待表必须清空")
}

func TestResolve_UnknownID(t *testing.T) {
	b, _ := newTestBroker(t, true)
	err := b.Resolve(Result{ID: "nope", OK: true})
	assert.ErrorIs(t, err, ErrUnknownID)
}

// TestExec_PageGoneWhileCommandInFlight 命令推出去之后那台设备的页面没了
// （关掉 / 刷新 / 连接断），要立刻给模型一个准确结论，不能让它干等满超时。
//
// 这是用户报的那个故障的同一个症状（「timed out waiting for the browser」）
// 换了个触发条件：不是「页签没开过」，而是「操作过程中页面被关掉」。
func TestExec_PageGoneWhileCommandInFlight(t *testing.T) {
	b, sent := newTestBroker(t, true)
	b.Claim("dev-1")
	// 真机上等 30 秒；这里只关心「有没有提前返回」，所以把上限压小。
	restoreTimeouts := b.SetTimeoutsForTest(30*time.Second, 30*time.Second)
	defer restoreTimeouts()

	done := make(chan error, 1)
	go func() {
		_, err := b.Exec(context.Background(), "click", map[string]any{"ref": "r1"})
		done <- err
	}()
	require.Eventually(t, func() bool { return sent.len() == 1 }, time.Second, 5*time.Millisecond)

	// 页面走了：服务端的 socket 断开钩子会调 Release。
	b.Release("dev-1")

	select {
	case err := <-done:
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrPageGone,
			"页面没了要立刻收场，而不是让模型等满 30 秒拿到一句「超时」")
		// 措辞必须写明「可能已经执行了」：一次点击可能已经点下去了，
		// 写成「没执行」会让模型放心重试，同一处被点两遍。
		assert.Contains(t, err.Error(), "可能已经执行了")
	case <-time.After(2 * time.Second):
		t.Fatal("Release 之后等待中的命令必须立刻返回，不能等满超时")
	}
	assert.Zero(t, b.Pending(), "等待表必须清空")
}

// TestRelease_DoesNotTouchAnotherDevicesCommand 另一台设备的命令不受影响。
//
// 只有被推给「断开的那台设备」的命令才该收场；别处正在飞的命令是别人的
// 页面在执行，清掉它等于把一个正常的操作判成失败。
func TestRelease_DoesNotTouchAnotherDevicesCommand(t *testing.T) {
	b, sent := newTestBroker(t, true)
	b.Claim("dev-1")

	done := make(chan error, 1)
	var res Result
	go func() {
		var err error
		res, err = b.Exec(context.Background(), "click", map[string]any{"ref": "r1"})
		done <- err
	}()
	require.Eventually(t, func() bool { return sent.len() == 1 }, time.Second, 5*time.Millisecond)

	// 另一台设备断开：它既不是主人，也没有在飞命令。
	b.Release("dev-2")

	require.NoError(t, b.Resolve(Result{ID: sent.at(0).ID, OK: true, Text: "ok"}))
	require.NoError(t, <-done)
	assert.Equal(t, "ok", res.Text)
}

func TestExec_ClientReportsFailure(t *testing.T) {
	b, sent := newTestBroker(t, true)
	b.Claim("dev-1")

	done := make(chan error)
	go func() {
		_, err := b.Exec(context.Background(), "click", nil)
		done <- err
	}()
	require.Eventually(t, func() bool { return sent.len() == 1 }, time.Second, 5*time.Millisecond)
	require.NoError(t, b.Resolve(Result{ID: sent.at(0).ID, OK: false, Error: "找不到元素 r7"}))

	err := <-done
	require.Error(t, err)
	assert.Contains(t, err.Error(), "找不到元素 r7")
}

func TestExec_SerialisesCommands(t *testing.T) {
	b, sent := newTestBroker(t, true)
	b.Claim("dev-1")

	// 两条命令并发：第二条必须等第一条交回结果之后才被推出去。
	go func() { _, _ = b.Exec(context.Background(), "click", map[string]any{"ref": "r1"}) }()
	require.Eventually(t, func() bool { return sent.len() == 1 }, time.Second, 5*time.Millisecond)

	go func() { _, _ = b.Exec(context.Background(), "click", map[string]any{"ref": "r2"}) }()
	// 给第二条足够的时间去排队——它不该被推送。
	time.Sleep(80 * time.Millisecond)
	assert.Equal(t, 1, sent.len(), "第二条命令必须等第一条做完")

	require.NoError(t, b.Resolve(Result{ID: sent.at(0).ID, OK: true, Text: "one"}))
	require.Eventually(t, func() bool { return sent.len() == 2 }, time.Second, 5*time.Millisecond)
	assert.Equal(t, "r2", sent.at(1).Args["ref"])
	require.NoError(t, b.Resolve(Result{ID: sent.at(1).ID, OK: true, Text: "two"}))
}

func TestExec_Timeout(t *testing.T) {
	b, sent := newTestBroker(t, true)
	b.Claim("dev-1")
	// 直接把超时压到极短：测试要验证的是「等不到就报错」这条路径，
	// 而不是真的等 30 秒。
	b.SetTimeoutsForTest(30*time.Millisecond, 30*time.Millisecond)

	_, err := b.Exec(context.Background(), "click", nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrTimeout)
	assert.Contains(t, ErrTimeout.Error(), "可能已经执行了",
		"超时文案必须提醒模型这一步可能已经执行，否则它会重试造成重复点击")
	assert.Equal(t, 1, sent.len())
	assert.Zero(t, b.Pending())
}

func TestExec_ContextCancelled(t *testing.T) {
	b, sent := newTestBroker(t, true)
	b.Claim("dev-1")
	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan error)
	go func() {
		_, err := b.Exec(ctx, "click", nil)
		done <- err
	}()
	require.Eventually(t, func() bool { return sent.len() == 1 }, time.Second, 5*time.Millisecond)
	cancel()
	assert.ErrorIs(t, <-done, ErrShuttingDown)
	assert.Zero(t, b.Pending())
}

func TestClaim_TakeOverNotifiesPreviousOwner(t *testing.T) {
	b := NewBroker()
	var mu sync.Mutex
	notified := []string{}
	b.SetNotifyOwnerChangedForTest(func(clientID string) {
		mu.Lock()
		notified = append(notified, clientID)
		mu.Unlock()
	})

	b.Claim("dev-1")
	b.Claim("dev-2")
	owner := b.State()
	assert.Equal(t, "dev-2", owner)
	require.Len(t, notified, 1)
	assert.Equal(t, "dev-1", notified[0], "被接管的前任要收到通知")

	// 同一台设备重复认领（页签重开 / 页面刷新）不是接管。
	b.Claim("dev-2")
	assert.Len(t, notified, 1, "同一个人回来不该再通知一遍")
}

func TestRelease_DoesNotClearAnotherOwner(t *testing.T) {
	b := NewBroker()
	b.Claim("dev-1")
	b.Claim("dev-2")
	// 前任关掉页签时发 release，不能把新主人的认领一起清掉。
	b.Release("dev-1")
	owner := b.State()
	assert.Equal(t, "dev-2", owner)

	b.Release("dev-2")
	owner = b.State()
	assert.Empty(t, owner)
}

func TestClose_UnblocksWaitingCommand(t *testing.T) {
	b, sent := newTestBroker(t, true)
	b.Claim("dev-1")

	done := make(chan error)
	go func() {
		_, err := b.Exec(context.Background(), "click", nil)
		done <- err
	}()
	require.Eventually(t, func() bool { return sent.len() == 1 }, time.Second, 5*time.Millisecond)

	b.Close()
	err := <-done
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrShuttingDown) || errors.Is(err, ErrTimeout),
		"关服时等待中的命令必须立刻返回，而不是等到超时: %v", err)
}

// TestExec_OwnerChangedWhileQueued 排队期间主人换了：命令不能再发给新主人，
// 因为那是另一个人的浏览器（可能是另一台机器上的另一个页面）。
func TestExec_OwnerChangedWhileQueued(t *testing.T) {
	b, sent := newTestBroker(t, true)
	b.Claim("dev-1")

	go func() { _, _ = b.Exec(context.Background(), "click", map[string]any{"ref": "r1"}) }()
	require.Eventually(t, func() bool { return sent.len() == 1 }, time.Second, 5*time.Millisecond)

	// 第二条排队时主人被接管。
	done := make(chan error)
	go func() {
		_, err := b.Exec(context.Background(), "click", map[string]any{"ref": "r2"})
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	b.Claim("dev-2")

	require.NoError(t, b.Resolve(Result{ID: sent.at(0).ID, OK: true, Text: "one"}))
	err := <-done
	assert.ErrorIs(t, err, ErrNoOwner, "主人换了之后，排队的命令不该发给新主人")
	assert.Equal(t, 1, sent.len())
}

// ── 没人认领时自动请客户端开页签 ──────────────────────────────────────────

func TestExec_NoOwnerButClientOnline_AsksItToOpenTab(t *testing.T) {
	b, sent := newTestBroker(t, true)
	var asked []string
	restore := b.SetOpenTabForTest(
		func() []string { return []string{"dev-1"} },
		func(id string) {
			asked = append(asked, id)
			// 客户端收到 browser_open_tab 之后做的事：把页签打开并认领。
			go func() {
				time.Sleep(10 * time.Millisecond)
				b.Claim(id)
			}()
		},
		300*time.Millisecond,
	)
	defer restore()

	done := make(chan error)
	go func() {
		_, err := b.Exec(context.Background(), "click", map[string]any{"ref": "r1"})
		done <- err
	}()
	require.Eventually(t, func() bool { return sent.len() == 1 }, time.Second, 5*time.Millisecond)
	assert.Equal(t, []string{"dev-1"}, asked, "该请一台在线的客户端开页签")
	require.NoError(t, b.Resolve(Result{ID: sent.at(0).ID, OK: true, Text: "ok"}))
	require.NoError(t, <-done)
}

func TestExec_NoOwnerAndNoClientOnline_ReportsNoClient(t *testing.T) {
	b, _ := newTestBroker(t, true)
	var asked []string
	restore := b.SetOpenTabForTest(
		func() []string { return nil },
		func(id string) { asked = append(asked, id) },
		100*time.Millisecond,
	)
	defer restore()

	_, err := b.Exec(context.Background(), "click", nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrNoOwner)
	assert.Empty(t, asked, "一台设备都没有时不该去请谁开页签")
}

func TestExec_AsksOnlyOneClientToOpenTab(t *testing.T) {
	b, sent := newTestBroker(t, true)
	var asked []string
	restore := b.SetOpenTabForTest(
		func() []string { return []string{"dev-1", "dev-2", "dev-3"} },
		func(id string) { asked = append(asked, id) },
		200*time.Millisecond,
	)
	defer restore()

	done := make(chan error)
	go func() {
		_, err := b.Exec(context.Background(), "click", nil)
		done <- err
	}()
	require.Eventually(t, func() bool { return len(asked) == 1 }, time.Second, 5*time.Millisecond)
	// 等一会儿：不该再去请第二台（会让所有设备的页签都弹出来、互相接管）。
	time.Sleep(60 * time.Millisecond)
	assert.Len(t, asked, 1, "只该请一台客户端开页签")
	assert.Zero(t, sent.len(), "还没人认领，命令不该被推出去")
	// 认领之后命令才推出去。
	b.Claim(asked[0])
	require.Eventually(t, func() bool { return sent.len() == 1 }, time.Second, 5*time.Millisecond)
	require.NoError(t, b.Resolve(Result{ID: sent.at(0).ID, OK: true, Text: "ok"}))
	require.NoError(t, <-done)
}

func TestExec_OpenTabNotClaimedInTime_ReportsNoClient(t *testing.T) {
	b, _ := newTestBroker(t, true)
	restore := b.SetOpenTabForTest(
		func() []string { return []string{"dev-1"} },
		func(string) {},
		80*time.Millisecond,
	)
	defer restore()

	_, err := b.Exec(context.Background(), "click", nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrNoOwner)
}

func TestExec_HasOwnerDoesNotAskToOpenTab(t *testing.T) {
	b, sent := newTestBroker(t, true)
	b.Claim("dev-1")
	asked := 0
	restore := b.SetOpenTabForTest(
		func() []string { return []string{"dev-1"} },
		func(string) { asked++ },
		100*time.Millisecond,
	)
	defer restore()

	done := make(chan error)
	go func() {
		_, err := b.Exec(context.Background(), "click", nil)
		done <- err
	}()
	require.Eventually(t, func() bool { return sent.len() == 1 }, time.Second, 5*time.Millisecond)
	assert.Zero(t, asked, "已经有人认领时不该再去请谁开页签")
	require.NoError(t, b.Resolve(Result{ID: sent.at(0).ID, OK: true, Text: "ok"}))
	require.NoError(t, <-done)
}

func TestEnsureOwner_IsANoOpWithLiveOwner(t *testing.T) {
	b, _ := newTestBroker(t, true)
	b.Claim("dev-1")
	assert.NoError(t, b.EnsureOwner(context.Background()))
}

// 安卓后台通知连接（native-bg-*）不认识 browser_open_tab / browser_command。
// 把它当在线客户端去请它开页签，等于把请求发给空气：用户那边什么都不发生，
// 服务端白等满 ClaimWait 之后报「没有在线的客户端」。
func TestEnsureOwner_SkipsAndroidBackgroundNotificationClient(t *testing.T) {
	b, sent := newTestBroker(t, true)
	var asked []string
	restore := b.SetOpenTabForTest(
		func() []string { return []string{"native-bg-4e16b045", "dev-1"} },
		func(id string) { asked = append(asked, id) },
		200*time.Millisecond,
	)
	defer restore()

	done := make(chan error)
	go func() {
		_, err := b.Exec(context.Background(), "click", nil)
		done <- err
	}()
	require.Eventually(t, func() bool { return len(asked) == 1 }, time.Second, 5*time.Millisecond)
	assert.Equal(t, "dev-1", asked[0], "只能请真能跑浏览器的那台设备")
	b.Claim(asked[0])
	require.Eventually(t, func() bool { return sent.len() == 1 }, time.Second, 5*time.Millisecond)
	require.NoError(t, b.Resolve(Result{ID: sent.at(0).ID, OK: true, Text: "ok"}))
	require.NoError(t, <-done)
}

// 只剩安卓后台连接时，按「没有在线的客户端」报——别白等满 8 秒。
func TestEnsureOwner_OnlyAndroidBackgroundClientReportsNoClient(t *testing.T) {
	b, _ := newTestBroker(t, true)
	restore := b.SetOpenTabForTest(
		func() []string { return []string{"native-bg-4e16b045"} },
		func(string) {},
		200*time.Millisecond,
	)
	defer restore()

	_, err := b.Exec(context.Background(), "click", nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrNoOwner)
}
