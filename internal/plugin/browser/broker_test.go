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

// sentByClient 记下每条命令推给了哪台设备（测试里要断言「只发给选中的那台」）。
type sentByClient struct {
	mu   sync.Mutex
	byID map[string][]Command
}

func (s *sentByClient) push(clientID string, c Command) {
	s.mu.Lock()
	if s.byID == nil {
		s.byID = map[string][]Command{}
	}
	s.byID[clientID] = append(s.byID[clientID], c)
	s.mu.Unlock()
}

func (s *sentByClient) of(clientID string) []Command {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Command(nil), s.byID[clientID]...)
}

func (s *sentByClient) total() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, v := range s.byID {
		n += len(v)
	}
	return n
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

// newMultiClientBroker 造一个「多台设备都在线」的通道：在线判定与「有哪些
// 设备连着」都看同一张名单，推送按设备记下来。返回的 map 可以在测试中途改
// （模拟一台设备掉线）。
func newMultiClientBroker(t *testing.T, online ...string) (*Broker, *sentByClient) {
	t.Helper()
	b, sent, _ := newMultiClientBrokerWithLive(t, online...)
	return b, sent
}

func newMultiClientBrokerWithLive(t *testing.T, online ...string) (*Broker, *sentByClient, map[string]bool) {
	t.Helper()
	b := NewBroker()
	sent := &sentByClient{}
	live := map[string]bool{}
	for _, id := range online {
		live[id] = true
	}
	restore := b.SetHooksForTest(
		func(id string) bool { return live[id] },
		func(id string, ev Command) bool {
			if !live[id] {
				return false
			}
			sent.push(id, ev)
			return true
		},
	)
	t.Cleanup(restore)
	restoreOpen := b.SetOpenTabForTest(
		func() []string {
			ids := make([]string, 0, len(live))
			for id, up := range live {
				if up {
					ids = append(ids, id)
				}
			}
			return ids
		},
		nil,
		0,
	)
	t.Cleanup(restoreOpen)
	return b, sent, live
}

func TestExec_NoClientAtAll(t *testing.T) {
	b, _ := newTestBroker(t, false)
	_, err := b.Exec(context.Background(), "s1", "", "click", map[string]any{"ref": "r1"})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrNoOwner)
}

func TestExec_Success(t *testing.T) {
	b, sent := newTestBroker(t, true)
	b.Claim("dev-1", "", "")

	done := make(chan struct{})
	var res Result
	var err error
	go func() {
		res, err = b.Exec(context.Background(), "s1", "", "click", map[string]any{"ref": "r7"})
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

// TestClaim_MultipleClientsAllStay 多台设备同时认领：都在名单里，谁也不接管谁。
func TestClaim_MultipleClientsAllStay(t *testing.T) {
	b, _ := newMultiClientBroker(t, "dev-1", "dev-2")
	b.Claim("dev-1", "laptop", "electron")
	b.Claim("dev-2", "Pixel 9", "android")

	clients := b.Clients()
	require.Len(t, clients, 2)
	names := []string{clients[0].Name, clients[1].Name}
	assert.ElementsMatch(t, []string{"laptop", "Pixel 9"}, names)
	for _, c := range clients {
		assert.True(t, c.TabOpen, "认领过的设备页签是开着的")
	}
}

// TestClaim_Idempotent 同一台设备重复认领（页签重开 / 页面刷新）不新增条目。
func TestClaim_Idempotent(t *testing.T) {
	b, _ := newMultiClientBroker(t, "dev-1")
	b.Claim("dev-1", "laptop", "electron")
	b.Claim("dev-1", "laptop", "electron")
	assert.Len(t, b.Clients(), 1)
}

// TestRelease_OnlyClearsOwnClaim 一台设备放弃认领：只有它自己的页签状态
// 变回「没开」，别的设备的认领不受影响。
func TestRelease_OnlyClearsOwnClaim(t *testing.T) {
	b, _ := newMultiClientBroker(t, "dev-1", "dev-2")
	b.Claim("dev-1", "", "")
	b.Claim("dev-2", "", "")

	b.Release("dev-1")
	tabOpen := map[string]bool{}
	for _, c := range b.Clients() {
		tabOpen[c.ClientID] = c.TabOpen
	}
	assert.False(t, tabOpen["dev-1"], "放弃认领的那台页签状态该变回没开")
	assert.True(t, tabOpen["dev-2"], "另一台设备的认领不能被连带清掉")
}

// TestExec_SingleClientNoSelectionNeeded 只有一台在线时不必选，直接用。
func TestExec_SingleClientNoSelectionNeeded(t *testing.T) {
	b, sent := newMultiClientBroker(t, "dev-1")
	b.Claim("dev-1", "", "")

	go func() {
		_, _ = b.Exec(context.Background(), "s1", "", "click", nil)
	}()
	require.Eventually(t, func() bool { return sent.total() == 1 }, time.Second, 5*time.Millisecond)
	require.NoError(t, b.Resolve(Result{ID: sent.of("dev-1")[0].ID, OK: true, Text: "ok"}))
}

// TestExec_SeveralClientsWithoutSelectionRefuses 多台在线且这次会话没选过：
// 不猜，报 ErrNoClientSelected，且错误文本里带着可用设备清单。
func TestExec_SeveralClientsWithoutSelectionRefuses(t *testing.T) {
	b, sent := newMultiClientBroker(t, "dev-1", "dev-2")
	b.Claim("dev-1", "laptop", "electron")
	b.Claim("dev-2", "Pixel 9", "android")

	_, err := b.Exec(context.Background(), "s1", "", "click", nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrNoClientSelected)
	assert.Contains(t, err.Error(), "laptop")
	assert.Contains(t, err.Error(), "Pixel 9")
	assert.Zero(t, sent.total(), "没选定设备时一条命令都不该发出去")
}

// TestExec_SelectedClientReceivesTheCommand 选中的那台收到命令，另一台不收到。
func TestExec_SelectedClientReceivesTheCommand(t *testing.T) {
	b, sent := newMultiClientBroker(t, "dev-1", "dev-2")
	b.Claim("dev-1", "laptop", "electron")
	b.Claim("dev-2", "Pixel 9", "android")

	_, err := b.Select("s1", "Pixel 9")
	require.NoError(t, err)

	go func() {
		_, _ = b.Exec(context.Background(), "s1", "", "click", nil)
	}()
	require.Eventually(t, func() bool { return sent.total() == 1 }, time.Second, 5*time.Millisecond)
	assert.Empty(t, sent.of("dev-1"), "没被选中的设备不该收到命令")
	require.Len(t, sent.of("dev-2"), 1)
	require.NoError(t, b.Resolve(Result{ID: sent.of("dev-2")[0].ID, OK: true, Text: "ok"}))
}

// TestExec_SelectionIsPerSession 选定只对那一次会话生效。
func TestExec_SelectionIsPerSession(t *testing.T) {
	b, _ := newMultiClientBroker(t, "dev-1", "dev-2")
	b.Claim("dev-1", "", "")
	b.Claim("dev-2", "", "")

	_, err := b.Select("s1", "dev-1")
	require.NoError(t, err)
	assert.Equal(t, "dev-1", b.Selected("s1"))
	assert.Equal(t, "dev-1", b.Selected("s2"), "没选过的会话退回全局最近一次选中")

	_, err = b.Select("s2", "dev-2")
	require.NoError(t, err)
	assert.Equal(t, "dev-2", b.Selected("s2"))
	assert.Equal(t, "dev-1", b.Selected("s1"), "另一次会话的选定不受影响")
}

// TestExec_ExplicitClientOverridesSelection 显式指定的设备临时覆盖会话选中。
func TestExec_ExplicitClientOverridesSelection(t *testing.T) {
	b, sent := newMultiClientBroker(t, "dev-1", "dev-2")
	b.Claim("dev-1", "", "")
	b.Claim("dev-2", "", "")
	_, err := b.Select("s1", "dev-1")
	require.NoError(t, err)

	go func() {
		_, _ = b.Exec(context.Background(), "s1", "dev-2", "click", nil)
	}()
	require.Eventually(t, func() bool { return sent.total() == 1 }, time.Second, 5*time.Millisecond)
	require.Len(t, sent.of("dev-2"), 1)
	require.NoError(t, b.Resolve(Result{ID: sent.of("dev-2")[0].ID, OK: true, Text: "ok"}))
	assert.Equal(t, "dev-1", b.Selected("s1"), "临时覆盖不改会话选中")
}

// TestExec_SelectedClientOfflineDoesNotSwitchToAnother 选中的设备掉线了：
// 报 ErrTargetOffline，**绝不**把命令发到另一台设备上。
func TestExec_SelectedClientOfflineDoesNotSwitchToAnother(t *testing.T) {
	b, sent, live := newMultiClientBrokerWithLive(t, "dev-1", "dev-2")
	b.Claim("dev-1", "laptop", "electron")
	b.Claim("dev-2", "Pixel 9", "android")
	_, err := b.Select("s1", "laptop")
	require.NoError(t, err)

	// laptop 掉线：socket 一断既清认领也不在线了（ws.OnClientDisconnected
	// 走的就是 Release）。
	live["dev-1"] = false
	b.Release("dev-1")

	_, err = b.Exec(context.Background(), "s1", "", "click", nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrTargetOffline)
	assert.Contains(t, err.Error(), "laptop")
	assert.Contains(t, err.Error(), "Pixel 9", "错误文本要列出此刻可用的设备")
	assert.Zero(t, sent.total(), "选中的设备离线时不该把命令发到别的设备上")
}

// TestSelect_UnknownClientListsWhatIsAvailable 写一个不存在的设备名：报错并
// 列出可用设备。
func TestSelect_UnknownClientListsWhatIsAvailable(t *testing.T) {
	b, _ := newMultiClientBroker(t, "dev-1")
	b.Claim("dev-1", "laptop", "electron")

	_, err := b.Select("s1", "ghost")
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrUnknownClient)
	assert.Contains(t, err.Error(), "laptop")
}

// TestSelect_AcceptsShortID 短编号（client_id 前 8 位）也认。
func TestSelect_AcceptsShortID(t *testing.T) {
	b, _ := newMultiClientBroker(t, "12345678-aaaa-bbbb-cccc-ddddeeeeffff")
	b.Claim("12345678-aaaa-bbbb-cccc-ddddeeeeffff", "", "")

	target, err := b.Select("s1", "12345678")
	require.NoError(t, err)
	assert.Equal(t, "12345678-aaaa-bbbb-cccc-ddddeeeeffff", target.ClientID)
	assert.Equal(t, "12345678", target.ID)
}

// TestClients_FallsBackToShortIDWhenNoName 老壳不报名字时用短 id 兜底。
func TestClients_FallsBackToShortIDWhenNoName(t *testing.T) {
	b, _ := newMultiClientBroker(t, "abcdef01-1111-2222-3333-444455556666")
	b.Claim("abcdef01-1111-2222-3333-444455556666", "", "")

	clients := b.Clients()
	require.Len(t, clients, 1)
	assert.Equal(t, "abcdef01", clients[0].Name)
}

// TestClients_DuplicateNamesGetShortID 撞名时补短编号，否则模型照着名字选会选错。
func TestClients_DuplicateNamesGetShortID(t *testing.T) {
	b, _ := newMultiClientBroker(t, "aaaaaaaa-1", "bbbbbbbb-2", "cccccccc-3")
	b.Claim("aaaaaaaa-1", "laptop", "electron")
	b.Claim("bbbbbbbb-2", "laptop", "electron")
	b.Claim("cccccccc-3", "Pixel 9", "android")

	names := map[string]string{}
	for _, c := range b.Clients() {
		names[c.ClientID] = c.Name
	}
	assert.Equal(t, "laptop (aaaaaaaa)", names["aaaaaaaa-1"])
	assert.Equal(t, "laptop (bbbbbbbb)", names["bbbbbbbb-2"])
	assert.Equal(t, "Pixel 9", names["cccccccc-3"], "不撞名的保持原样")
}

// TestClients_IncludesOnlineClientsWhoseTabIsNotOpen 在线但没开页签的设备也在
// 名单里（页签没开），选中它之后服务端会请它打开。
func TestClients_IncludesOnlineClientsWhoseTabIsNotOpen(t *testing.T) {
	b, _ := newMultiClientBroker(t, "dev-1", "dev-2")
	b.Claim("dev-1", "laptop", "electron")

	clients := b.Clients()
	require.Len(t, clients, 2)
	for _, c := range clients {
		if c.ClientID == "dev-1" {
			assert.True(t, c.TabOpen)
		} else {
			assert.False(t, c.TabOpen)
		}
	}
}

// TestClients_SkipsAndroidBackgroundClient 安卓后台通知连接不认识浏览器事件。
func TestClients_SkipsAndroidBackgroundClient(t *testing.T) {
	b, _ := newMultiClientBroker(t, "native-bg-4e16b045", "dev-1")
	clients := b.Clients()
	require.Len(t, clients, 1)
	assert.Equal(t, "dev-1", clients[0].ClientID)
}

// TestExec_PageGoneWhileCommandInFlight 命令推出去之后那台设备的页面没了
// （关掉 / 刷新 / 连接断），要立刻给模型一个准确结论，不能让它干等满超时。
func TestExec_PageGoneWhileCommandInFlight(t *testing.T) {
	b, sent := newTestBroker(t, true)
	b.Claim("dev-1", "", "")
	restoreTimeouts := b.SetTimeoutsForTest(30*time.Second, 30*time.Second)
	defer restoreTimeouts()

	done := make(chan error, 1)
	go func() {
		_, err := b.Exec(context.Background(), "s1", "", "click", map[string]any{"ref": "r1"})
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
func TestRelease_DoesNotTouchAnotherDevicesCommand(t *testing.T) {
	b, sent := newMultiClientBroker(t, "dev-1", "dev-2")
	b.Claim("dev-1", "", "")
	b.Claim("dev-2", "", "")
	_, err := b.Select("s1", "dev-1")
	require.NoError(t, err)

	done := make(chan error, 1)
	var res Result
	go func() {
		var err error
		res, err = b.Exec(context.Background(), "s1", "", "click", map[string]any{"ref": "r1"})
		done <- err
	}()
	require.Eventually(t, func() bool { return sent.total() == 1 }, time.Second, 5*time.Millisecond)

	// 另一台设备断开：它既不是目标，也没有在飞命令。
	b.Release("dev-2")

	require.NoError(t, b.Resolve(Result{ID: sent.of("dev-1")[0].ID, OK: true, Text: "ok"}))
	require.NoError(t, <-done)
	assert.Equal(t, "ok", res.Text)
}

func TestExec_ClientReportsFailure(t *testing.T) {
	b, sent := newTestBroker(t, true)
	b.Claim("dev-1", "", "")

	done := make(chan error)
	go func() {
		_, err := b.Exec(context.Background(), "s1", "", "click", nil)
		done <- err
	}()
	require.Eventually(t, func() bool { return sent.len() == 1 }, time.Second, 5*time.Millisecond)
	require.NoError(t, b.Resolve(Result{ID: sent.at(0).ID, OK: false, Error: "找不到元素 r7"}))

	err := <-done
	require.Error(t, err)
	assert.Contains(t, err.Error(), "找不到元素 r7")
}

// TestExec_SerialisesCommandsPerClient 同一台设备的命令串行。
func TestExec_SerialisesCommandsPerClient(t *testing.T) {
	b, sent := newTestBroker(t, true)
	b.Claim("dev-1", "", "")

	go func() { _, _ = b.Exec(context.Background(), "s1", "", "click", map[string]any{"ref": "r1"}) }()
	require.Eventually(t, func() bool { return sent.len() == 1 }, time.Second, 5*time.Millisecond)

	go func() { _, _ = b.Exec(context.Background(), "s2", "", "click", map[string]any{"ref": "r2"}) }()
	// 给第二条足够的时间去排队——它不该被推送。
	// 故意等待：断言是「排队中的命令没被推出去」这一否定结论，没有正向信号。
	time.Sleep(80 * time.Millisecond)
	assert.Equal(t, 1, sent.len(), "同一台设备的第二条命令必须等第一条做完")

	require.NoError(t, b.Resolve(Result{ID: sent.at(0).ID, OK: true, Text: "one"}))
	require.Eventually(t, func() bool { return sent.len() == 2 }, time.Second, 5*time.Millisecond)
	assert.Equal(t, "r2", sent.at(1).Args["ref"])
	require.NoError(t, b.Resolve(Result{ID: sent.at(1).ID, OK: true, Text: "two"}))
}

// TestExec_DifferentClientsDoNotWaitForEachOther 不同设备各走各的通道：一台在
// 飞的时候，另一台的命令立刻就能发出去。
func TestExec_DifferentClientsDoNotWaitForEachOther(t *testing.T) {
	b, sent := newMultiClientBroker(t, "dev-1", "dev-2")
	b.Claim("dev-1", "", "")
	b.Claim("dev-2", "", "")

	go func() { _, _ = b.Exec(context.Background(), "s1", "dev-1", "click", map[string]any{"ref": "r1"}) }()
	require.Eventually(t, func() bool { return len(sent.of("dev-1")) == 1 }, time.Second, 5*time.Millisecond)

	go func() { _, _ = b.Exec(context.Background(), "s2", "dev-2", "click", map[string]any{"ref": "r2"}) }()
	require.Eventually(t, func() bool { return len(sent.of("dev-2")) == 1 }, time.Second, 5*time.Millisecond,
		"另一台设备的命令不该被这台设备正在飞的命令挡住")
}

func TestExec_Timeout(t *testing.T) {
	b, sent := newTestBroker(t, true)
	b.Claim("dev-1", "", "")
	b.SetTimeoutsForTest(30*time.Millisecond, 30*time.Millisecond)

	_, err := b.Exec(context.Background(), "s1", "", "click", nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrTimeout)
	assert.Contains(t, ErrTimeout.Error(), "可能已经执行了",
		"超时文案必须提醒模型这一步可能已经执行，否则它会重试造成重复点击")
	assert.Equal(t, 1, sent.len())
	assert.Zero(t, b.Pending())
}

func TestExec_ContextCancelled(t *testing.T) {
	b, sent := newTestBroker(t, true)
	b.Claim("dev-1", "", "")
	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan error)
	go func() {
		_, err := b.Exec(ctx, "s1", "", "click", nil)
		done <- err
	}()
	require.Eventually(t, func() bool { return sent.len() == 1 }, time.Second, 5*time.Millisecond)
	cancel()
	assert.ErrorIs(t, <-done, ErrShuttingDown)
	assert.Zero(t, b.Pending())
}

func TestClose_UnblocksWaitingCommand(t *testing.T) {
	b, sent := newTestBroker(t, true)
	b.Claim("dev-1", "", "")

	done := make(chan error)
	go func() {
		_, err := b.Exec(context.Background(), "s1", "", "click", nil)
		done <- err
	}()
	require.Eventually(t, func() bool { return sent.len() == 1 }, time.Second, 5*time.Millisecond)

	b.Close()
	err := <-done
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrShuttingDown) || errors.Is(err, ErrTimeout),
		"关服时等待中的命令必须立刻返回，而不是等到超时: %v", err)
}

// TestExec_SelectedClientGoesOfflineWhileQueued 排队期间目标设备掉线：
// 排队的命令立刻收场，绝不能发给别人。
func TestExec_SelectedClientGoesOfflineWhileQueued(t *testing.T) {
	b, sent, live := newMultiClientBrokerWithLive(t, "dev-1")
	b.Claim("dev-1", "", "")

	// 第一条在飞（不交回结果），第二条在它后面排队。
	go func() { _, _ = b.Exec(context.Background(), "s1", "", "click", map[string]any{"ref": "r1"}) }()
	require.Eventually(t, func() bool { return len(sent.of("dev-1")) == 1 }, time.Second, 5*time.Millisecond)

	done := make(chan error)
	go func() {
		_, err := b.Exec(context.Background(), "s2", "", "click", map[string]any{"ref": "r2"})
		done <- err
	}()
	// 故意等待：让第二条命令先进队列，之后才模拟掉线（这是测试的时序前提）。
	time.Sleep(50 * time.Millisecond)
	// 设备掉线：socket 一断既清认领也让它不在线（ws.OnClientDisconnected
	// 走的就是 Release）。在飞的那条立刻收场（ErrPageGone），排队的那条
	// 醒来后看到的是一台不在线的设备。
	live["dev-1"] = false
	b.Release("dev-1")

	select {
	case err := <-done:
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrTargetOffline, "目标设备掉线后，排队的命令不该发出去")
	case <-time.After(2 * time.Second):
		t.Fatal("目标设备掉线后，排队的命令必须立刻返回")
	}
	assert.Len(t, sent.of("dev-1"), 1, "第二条命令不该被推出去")
}

// ── 目标设备没开页签时请它打开 ────────────────────────────────────────────

func TestExec_TargetTabNotOpen_AsksThatClientToOpenIt(t *testing.T) {
	b, sent := newMultiClientBroker(t, "dev-1")
	var asked []string
	restore := b.SetOpenTabForTest(
		func() []string { return []string{"dev-1"} },
		func(id string) {
			asked = append(asked, id)
			// 客户端收到 browser_open_tab 之后做的事：把页签打开并认领。
			go func() {
				// 故意等待：模拟客户端收到 browser_open_tab 后稍晚才认领。
				time.Sleep(10 * time.Millisecond)
				b.Claim(id, "", "")
			}()
		},
		300*time.Millisecond,
	)
	defer restore()

	done := make(chan error)
	go func() {
		_, err := b.Exec(context.Background(), "s1", "", "click", map[string]any{"ref": "r1"})
		done <- err
	}()
	require.Eventually(t, func() bool { return sent.total() == 1 }, time.Second, 5*time.Millisecond)
	assert.Equal(t, []string{"dev-1"}, asked, "该请目标那台客户端开页签")
	require.NoError(t, b.Resolve(Result{ID: sent.of("dev-1")[0].ID, OK: true, Text: "ok"}))
	require.NoError(t, <-done)
}

// TestExec_AsksOnlyTheSelectedClientToOpenItsTab 选了哪台就只请哪台开页签：
// 请多台会让用户所有设备的页签都弹出来。
func TestExec_AsksOnlyTheSelectedClientToOpenItsTab(t *testing.T) {
	b, sent := newMultiClientBroker(t, "dev-1", "dev-2")
	// dev-1 开着页签，dev-2 没开；这次会话选 dev-2。
	b.Claim("dev-1", "", "")
	var asked []string
	restore := b.SetOpenTabForTest(
		func() []string { return []string{"dev-1", "dev-2"} },
		func(id string) {
			asked = append(asked, id)
			go func() {
				// 故意等待：模拟客户端收到 browser_open_tab 后稍晚才认领。
				time.Sleep(10 * time.Millisecond)
				b.Claim(id, "", "")
			}()
		},
		300*time.Millisecond,
	)
	defer restore()
	_, err := b.Select("s1", "dev-2")
	require.NoError(t, err)

	done := make(chan error)
	go func() {
		_, err := b.Exec(context.Background(), "s1", "", "click", nil)
		done <- err
	}()
	require.Eventually(t, func() bool { return len(sent.of("dev-2")) == 1 }, time.Second, 5*time.Millisecond)
	assert.Equal(t, []string{"dev-2"}, asked, "只该请选中的那台开页签")
	assert.Empty(t, sent.of("dev-1"))
	require.NoError(t, b.Resolve(Result{ID: sent.of("dev-2")[0].ID, OK: true, Text: "ok"}))
	require.NoError(t, <-done)
}

func TestExec_OpenTabNotClaimedInTime_ReportsTabNotOpened(t *testing.T) {
	b, _ := newTestBroker(t, true)
	restore := b.SetOpenTabForTest(
		func() []string { return []string{"dev-1"} },
		func(string) {},
		80*time.Millisecond,
	)
	defer restore()

	_, err := b.Exec(context.Background(), "s1", "", "click", nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrTabNotOpened)
}

func TestExec_TabAlreadyOpen_DoesNotAskToOpenAgain(t *testing.T) {
	b, sent := newMultiClientBroker(t, "dev-1")
	b.Claim("dev-1", "", "")
	asked := 0
	restore := b.SetOpenTabForTest(
		func() []string { return []string{"dev-1"} },
		func(string) { asked++ },
		100*time.Millisecond,
	)
	defer restore()

	done := make(chan error)
	go func() {
		_, err := b.Exec(context.Background(), "s1", "", "click", nil)
		done <- err
	}()
	require.Eventually(t, func() bool { return sent.total() == 1 }, time.Second, 5*time.Millisecond)
	assert.Zero(t, asked, "页签已经开着时不该再去请谁开页签")
	require.NoError(t, b.Resolve(Result{ID: sent.of("dev-1")[0].ID, OK: true, Text: "ok"}))
	require.NoError(t, <-done)
}

// TestExec_NoClientOnline_ReportsNoClientWithoutAskingAnyone
func TestExec_NoClientOnline_ReportsNoClientWithoutAskingAnyone(t *testing.T) {
	b, _ := newTestBroker(t, true)
	var asked []string
	restore := b.SetOpenTabForTest(
		func() []string { return nil },
		func(id string) { asked = append(asked, id) },
		100*time.Millisecond,
	)
	defer restore()

	_, err := b.Exec(context.Background(), "s1", "", "click", nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrNoOwner)
	assert.Empty(t, asked, "一台设备都没有时不该去请谁开页签")
}

// TestExec_OnlyAndroidBackgroundClient_ReportsNoClient 只剩安卓后台连接时按
// 「没有在线的客户端」报，别白等满 8 秒。
func TestExec_OnlyAndroidBackgroundClient_ReportsNoClient(t *testing.T) {
	b, _ := newTestBroker(t, true)
	restore := b.SetOpenTabForTest(
		func() []string { return []string{"native-bg-4e16b045"} },
		func(string) {},
		200*time.Millisecond,
	)
	defer restore()

	_, err := b.Exec(context.Background(), "s1", "", "click", nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrNoOwner)
}
