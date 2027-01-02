package workflow

import (
	"time"
)

// runtime_clock.go 是「单次运行总时长」的计时（规格 9.7）。
//
// 只统计**非等待**时间：运行停在提问 / 确认上时不计时，用户回来继续后接着算。
// 账本里两个字段：
//   - ActiveSec：已累计的非等待秒数（进入等待、运行结束、每次保存进度时结算）；
//   - WaitStartedAt：进入等待的时刻；离开等待时用它结算本段 active 时间并清空。
//
// 超时判定放在 persistProgress 里（每个调度节拍都会过），命中即把运行判失败。

// clockNow 是当前时刻（测试可替换）。
var clockNow = time.Now

// settleActive 把「从上次结算到现在」的非等待时间累加进 ActiveSec。
//
// 等待期间不累加：state.WaitStartedAt 非空表示此前的 active 时间已经在进入
// 等待时结算过，这里只把锚点往后挪。
func settleActive(state *runState, now time.Time) {
	if state == nil {
		return
	}
	state.ensure()
	if state.ActiveStartedAt == "" {
		// 老账本没有锚点：从现在开始算，之前的时间无法回填。
		state.ActiveStartedAt = now.UTC().Format(time.RFC3339)
		return
	}
	last, err := time.Parse(time.RFC3339, state.ActiveStartedAt)
	if err != nil {
		state.ActiveStartedAt = now.UTC().Format(time.RFC3339)
		return
	}
	if now.After(last) {
		sec := int(now.Sub(last) / time.Second)
		state.ActiveSec += sec
		state.ElapsedSec += sec
	}
	state.ActiveStartedAt = now.UTC().Format(time.RFC3339)
}

// runElapsed 返回这次运行「实际在跑」的累计时长（不含等待），给界面「总耗时」用。
//
// 与 activeElapsed 的区别：累计值取 ElapsedSec（点「继续」不清零），所以超时
// 被清零重新计时之后，总耗时仍是从运行开始累下来的那个数。只有还在跑（不是
// 暂停 / 已收尾）且不在等待时才把「锚点 → 现在」折进去，其余情况就是已结算的值。
func runElapsed(state *runState, running bool, now time.Time) time.Duration {
	if state == nil {
		return 0
	}
	total := time.Duration(state.ElapsedSec) * time.Second
	if !running || state.WaitStartedAt != "" || state.ActiveStartedAt == "" {
		return total
	}
	last, err := time.Parse(time.RFC3339, state.ActiveStartedAt)
	if err != nil || !now.After(last) {
		return total
	}
	return total + now.Sub(last)
}

// enterWait 在运行停下等待时结算 active 时间并记下等待锚点。
func enterWait(state *runState, now time.Time) {
	if state == nil {
		return
	}
	state.ensure()
	settleActive(state, now)
	state.WaitStartedAt = now.UTC().Format(time.RFC3339)
}

// leaveWait 在运行离开等待时清掉等待锚点——active 计时从这一刻重新开始。
func leaveWait(state *runState, now time.Time) {
	if state == nil {
		return
	}
	state.ensure()
	state.WaitStartedAt = ""
	state.ActiveStartedAt = now.UTC().Format(time.RFC3339)
}

// activeElapsed 返回当前累计的非等待时长。
//
// ActiveSec 是「上次结算为止」的累计值；锚点只在结算后刷新，所以直接把
// 「锚点 → 现在」折进去不会重复计数（结算同时也把锚点挪到了现在）。
// 等待中的运行，进入等待时已经结算过，锚点就停在那一刻，不再增长。
func activeElapsed(state *runState, now time.Time) time.Duration {
	if state == nil {
		return 0
	}
	total := time.Duration(state.ActiveSec) * time.Second
	if state.WaitStartedAt != "" || state.ActiveStartedAt == "" {
		// 等待中：进入等待时已结算，锚点停在那一刻，不再增长。
		return total
	}
	last, err := time.Parse(time.RFC3339, state.ActiveStartedAt)
	if err != nil || !now.After(last) {
		return total
	}
	return total + now.Sub(last)
}

// runTimedOut 报告运行是否已超过总时长上限。
//
// 上限取流程级的 runTimeoutMin（graph 传进来，0 = 跟随全局设置）。
func runTimedOut(state *runState, now time.Time, graph *Graph) bool {
	limit := settings().RunTimeout
	if graph != nil && graph.RunTimeoutMin > 0 {
		limit = time.Duration(graph.RunTimeoutMin) * time.Minute
	}
	if limit <= 0 {
		return false
	}
	return activeElapsed(state, now) >= limit
}
