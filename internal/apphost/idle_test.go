package apphost

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// fakeRunning 往托管器里塞一个"正在跑"的实例，用它来验证回收判定。
//
// 不启真进程：回收要验证的是"什么时候该停"，不是"停得干不干净"（后者由
// TestStartStop_HostedApp 覆盖）。启真进程会让每条用例都等健康检查，把一组
// 纯逻辑判断拖成几十秒。
func fakeRunning(s *Supervisor, id string, lastActive time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.run[id] = &instance{
		app:        &Manifest{ID: id, Name: id, Kind: KindHosted},
		state:      StateRunning,
		port:       30001,
		lastActive: lastActive,
	}
}

// TestReclaim_Selection 直接验证"选中谁"，不经过 Stop。
//
// 这条是回收逻辑的核心判据：running + 超过时限 = 该停。其余（starting、
// stopped、刚用过）都不该被选中。
func TestReclaim_Selection(t *testing.T) {
	now := time.Now()
	old := now.Add(-2 * time.Hour)
	fresh := now.Add(-1 * time.Minute)

	tests := []struct {
		name       string
		state      State
		lastActive time.Time
		timeout    time.Duration
		wantStop   bool
	}{
		{"running 且超时", StateRunning, old, 30 * time.Minute, true},
		{"running 但刚用过", StateRunning, fresh, 30 * time.Minute, false},
		{"starting 不算闲置", StateStarting, old, 30 * time.Minute, false},
		{"stopped 没有进程可停", StateStopped, old, 30 * time.Minute, false},
		{"failed 不该被回收", StateFailed, old, 30 * time.Minute, false},
		{"没记过活动时间就不动它", StateRunning, time.Time{}, 30 * time.Minute, false},
		{"时限为 0 = 不回收", StateRunning, old, 0, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newTestSupervisor(t)
			s.mu.Lock()
			s.run["a"] = &instance{
				app:        &Manifest{ID: "a", Name: "a", Kind: KindHosted},
				state:      tt.state,
				lastActive: tt.lastActive,
			}
			s.mu.Unlock()

			got := collectIdleVictims(s, tt.timeout, now)
			if stopped := len(got) == 1; stopped != tt.wantStop {
				t.Fatalf("selected=%v, want %v (state=%s idle=%v)",
					stopped, tt.wantStop, tt.state, now.Sub(tt.lastActive))
			}
		})
	}
}

// TestTouch_RefreshesIdleClock 确认转发一次就把应用从"闲置"里拉回来。
//
// 这条是"正在用的应用不会被回收"的保证：用户一直在页面上点，就不该被停。
func TestTouch_RefreshesIdleClock(t *testing.T) {
	s := newTestSupervisor(t)
	fakeRunning(s, "a", time.Now().Add(-2*time.Hour))

	if victims := collectIdleVictims(s, 30*time.Minute, time.Now()); len(victims) != 1 {
		t.Fatalf("前置条件：应当先被判闲置，got %d", len(victims))
	}

	s.Touch("a")

	if victims := collectIdleVictims(s, 30*time.Minute, time.Now()); len(victims) != 0 {
		t.Fatalf("Touch 之后不该再被判闲置，got %d", len(victims))
	}
}

// TestTouch_IgnoresNonRunning 确认 Touch 不会把停着的应用"弄活"。
//
// 停着的应用没有进程，记活动时间毫无意义；如果记了，下一轮回收的判据里会多出
// 一条永远不会命中的记录。
func TestTouch_IgnoresNonRunning(t *testing.T) {
	s := newTestSupervisor(t)
	s.mu.Lock()
	s.run["a"] = &instance{
		app:   &Manifest{ID: "a", Kind: KindHosted},
		state: StateStopped,
	}
	s.mu.Unlock()

	s.Touch("a")

	s.mu.Lock()
	got := s.run["a"].lastActive
	s.mu.Unlock()
	if !got.IsZero() {
		t.Fatalf("stopped app must not record activity, got %v", got)
	}
}

// TestReclaimer_RunExitsOnCancel 确认 ctx 取消后循环会退出。
//
// 主服务关闭时回收循环必须自己走掉：如果它还在跑，StopAll 和回收会同时停同一个
// 应用，日志里会出现莫名其妙的"停一个已经停了的"。
func TestReclaimer_RunExitsOnCancel(t *testing.T) {
	s := newTestSupervisor(t)
	r := NewIdleReclaimer(s, time.Hour)
	// 把间隔压到极短，让它能在一瞬间醒很多次。
	r.tick = time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		r.Run(ctx)
		close(done)
	}()

	// 等它真的进了循环再取消：用"sleep 20ms"是在赌调度，机器忙的时候可能
	// 一次都没跑到，取消就变成了测"从未启动"。观测点选"回收器已经就绪"，有
	// 超时上限，不依赖某一次睡眠的长度。
	//
	// 不要在这里再 Store(false)：新建的回收器 ready 本来就是 false，而这一行
	// 跑在 goroutine 已经启动之后——它可能在 goroutine 置位 true 之后才执行，
	// 把刚点亮的标志又抹掉，于是 waitFor 永远等不到（Windows runner 上偶发）。
	waitFor(t, 10*time.Second, func() bool { return r.ready.Load() })
	cancel()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after ctx cancel")
	}
}

// TestReclaimer_DisabledReturnsImmediately 确认 0 分钟真的关掉了它。
func TestReclaimer_DisabledReturnsImmediately(t *testing.T) {
	s := newTestSupervisor(t)
	r := NewIdleReclaimer(s, 0)

	done := make(chan struct{})
	go func() {
		// ctx 永不取消：只有"关掉"这一条能让它返回。
		r.Run(context.Background())
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("disabled reclaimer must return immediately, not loop")
	}
}

// TestReclaimer_NilSafe 确认装配没接上时不会崩。
func TestReclaimer_NilSafe(t *testing.T) {
	var r *IdleReclaimer
	r.Run(context.Background()) // 不 panic 即通过
}

// TestIdleReclaim_StopsRealProcess 真的起一个进程，再让回收把它停掉。
//
// 上面那些用例验证的是"选中谁"，走的是假实例。这一条验证选中之后**真的停了**：
// Stop 对没有 cmd 的假实例是提前返回的，光靠它证明不了端到端可用。
func TestIdleReclaim_StopsRealProcess(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a real process")
	}
	appsDir := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("executable: %v", err)
	}
	manifest := fmt.Sprintf(`{
		"id":"fake","name":"Fake","kind":"hosted",
		"command":[%q,"-test.run=TestHelperServerProcess","--"],
		"healthPath":"/healthz",
		"env":{"CLAWBENCH_APP_TEST_HELPER":"1"}
	}`, self)
	writeApp(t, appsDir, "fake", manifest)

	reg := NewRegistry(appsDir)
	if err := reg.Reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	s := NewSupervisor(reg, 20000, 20001)
	defer func() { s.StopAll(context.Background()) }()

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()

	if _, err := s.Start(ctx, "fake"); err != nil {
		t.Fatalf("start: %v", err)
	}
	if got := s.Runtime("fake").State; got != StateRunning {
		t.Fatalf("前置条件：应用应当在跑，got %q", got)
	}

	// 把它的活动时间推回两小时前，等价于"两小时没人用"。
	s.mu.Lock()
	s.run["fake"].lastActive = time.Now().Add(-2 * time.Hour)
	s.mu.Unlock()

	NewIdleReclaimer(s, 30*time.Minute).reclaimOnce(ctx)

	if got := s.Runtime("fake").State; got != StateStopped {
		t.Fatalf("回收后状态 = %q, want stopped", got)
	}
	if port := s.Runtime("fake").Port; port != 0 {
		t.Fatalf("回收后端口应释放，got %d", port)
	}
}
