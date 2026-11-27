package apphost

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"
)

// 闲置回收：应用被起起来之后，如果一段时间没人用它，就把它停掉。
//
// # 为什么需要
//
// 应用不随主服务一起启动（几十个应用全起一遍会让开机慢到不可接受），而是"有人
// 打开才起"。那就必须有反方向的另一半：没人用了要收回去。否则每个被点过一次的
// 应用都会开到主服务退出为止，占着端口和内存。
//
// # 判据是什么
//
// "有人用"= 应用在 running 状态，且距最后一次活动（启动成功、或转发进来过任何
// 请求）超过时限。**正在启动的应用不算闲置**：一个启动要几秒的应用，那几秒里它
// 确实还没服务任何人，但也没有闲置——第一版从 StateStarting 起算，测试里 50ms
// 的窗口直接把刚起来的应用杀了。
//
// 只统计 running：starting 有它自己的超时（健康检查），failed/stopped 没有进程
// 可停。
type IdleReclaimer struct {
	sup *Supervisor
	// timeout <= 0 表示不回收。
	timeout time.Duration
	// tick 是检查间隔。它决定"多晚才发现"，不决定"何时算闲置"，所以不需要
	// 和 timeout 同量级——一分钟一次足够，代价只是一次 map 遍历。
	tick time.Duration
	// ready 在循环第一次进入时置位。仅用于测试观测"它真的跑起来了"，
	// 免得测试靠 sleep 猜调度。
	ready atomic.Bool
}

// DefaultIdleTimeout 是没人用多久之后停掉应用。
//
// 30 分钟是个折中：短到能真正收回资源，长到用户切走再切回来时应用还在。
const DefaultIdleTimeout = 30 * time.Minute

// reclaimTick 是扫描间隔。
const reclaimTick = time.Minute

// NewIdleReclaimer 构造回收器。timeout <= 0 时 Run 直接返回，什么都不做。
func NewIdleReclaimer(sup *Supervisor, timeout time.Duration) *IdleReclaimer {
	return &IdleReclaimer{sup: sup, timeout: timeout, tick: reclaimTick}
}

// Run 阻塞地跑回收循环，直到 ctx 取消。放在 goroutine 里调。
//
// ctx 取消就退出：主服务正在关的时候还去停应用，会和应用自己的清理抢时序。
func (r *IdleReclaimer) Run(ctx context.Context) {
	if r == nil || r.sup == nil || r.timeout <= 0 {
		// 关掉这项功能：不启动任何循环。显式返回而不是让循环空转，免得
		// 一个关了的功能还每分钟醒一次。
		return
	}
	ticker := time.NewTicker(r.tick)
	defer ticker.Stop()
	r.ready.Store(true)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.reclaimOnce(ctx)
		}
	}
}

// idleVictim 是一个被判为闲置的应用。
type idleVictim struct {
	id   string
	idle time.Duration
}

// collectIdleVictims 返回此刻应该被回收的应用。
//
// 抽成独立函数而不是内联进 reclaimOnce：判据是这个功能的核心，测试要能直接
// 验证"选中谁 / 不选谁"，而不是只能通过"停没停"间接猜。timeout <= 0 表示
// 不回收，直接返回空——这个开关语义只有一处，不要在调用方各判一次。
func collectIdleVictims(s *Supervisor, timeout time.Duration, now time.Time) []idleVictim {
	if s == nil || timeout <= 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	var out []idleVictim
	for id, inst := range s.run {
		// 只认 running：starting 有它自己的健康检查超时，failed/stopped 没有
		// 进程可停。lastActive 零值说明这一轮还没记过，不能当成"很久以前"。
		if inst.state != StateRunning || inst.lastActive.IsZero() {
			continue
		}
		if idle := now.Sub(inst.lastActive); idle >= timeout {
			out = append(out, idleVictim{id: id, idle: idle})
		}
	}
	return out
}

// reclaimOnce 扫一遍，把闲置够久的应用停掉。
func (r *IdleReclaimer) reclaimOnce(ctx context.Context) {
	for _, v := range collectIdleVictims(r.sup, r.timeout, time.Now()) {
		if ctx.Err() != nil {
			return
		}
		slog.Info("app idle, stopping",
			"app", v.id, "idle", v.idle.Round(time.Second), "limit", r.timeout)
		if _, err := r.sup.Stop(ctx, v.id); err != nil {
			// 停不掉不该中断整轮：下一个应用和下一轮还要继续。留着这条日志，
			// 否则"为什么它没被回收"只能靠猜。
			slog.Warn("app idle stop failed", "app", v.id, "error", err)
		}
	}
}
