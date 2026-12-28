package ai

import (
	"sync"
	"sync/atomic"
)

// 会话事件序列号。
//
// 作用：有了连续序号，投递层才能发现「中间少了一段」（进而重发），前端才能
// 判断有没有漏帧。序号必须在**事件创建处**盖上，因为通往 WebSocket 的路有好
// 几条（转发闸门、思考增量批、合并帧），在投递层再补只能得到「谁先到投递层」
// 的顺序，而合并帧已经把几十个增量合成了一条。
//
// 布局（int64，前端按同一个常量解码）：
//
//	1<<50 + 槽位*1<<30 + 流内序号
//
// 槽位取会话 id 的 24 位稳定哈希，会话之间隔 1<<30，每个会话可用 1<<28 个流内
// 序号 —— 远大于一轮回复会产生的事件数（实测量级几千），不同会话的号也永远不会
// 落进彼此这一段。外接会话（agent 自己在闲会话上开跑）排在会话内序号之后。

const (
	streamSeqBase      = int64(1) << 50
	streamSeqSpread    = int64(1) << 30
	streamSeqLaneSpan  = int64(1) << 28
	streamSeqHashSlots = uint32(1) << 24

	// streamSeqAdoptedStart 之后是 agent 自己发起的回合（外接会话）：它们不是
	// 本会话主动开启的流，排在流内序号之后，前端不会把它们算进「少了哪一段」。
	streamSeqAdoptedStart = streamSeqBase + (int64(1)<<24)*streamSeqSpread
)

// streamSeqCounter 是全局单调计数器，取模后作为会话内序号；
// adoptedSeqCounter 给外接会话单独计数。
//
// 两个都走原子操作：并行节点（同一个运行里多条会话同时在跑）会从各自的
// 协程同时调用 NumberStreamEventForSession，普通 `++` 在 -race 下是数据竞态。
var (
	streamSeqCounter  atomic.Int64
	adoptedSeqCounter atomic.Int64
)

// stableSessionHash 把任意会话 id 映射到 [0, 2^24)。
func stableSessionHash(sessionID string) uint32 {
	// FNV-1a 32：与会话 id 一一对应即可，碰撞只会让两个会话的序号交错，不进
	// 行任何「同会话」判定之外的用途。
	h := uint32(2166136261)
	for i := range len(sessionID) {
		h ^= uint32(sessionID[i])
		h *= 16777619
	}
	return h % streamSeqHashSlots
}

// StreamSessionBase 是某个会话流内序号的起点。
func StreamSessionBase(sessionID string) int64 {
	return streamSeqBase + int64(stableSessionHash(sessionID))*streamSeqSpread
}

// StreamSeqLaneSpan 是一个会话可用的流内序号数量。
func StreamSeqLaneSpan() int64 { return streamSeqLaneSpan }

// StreamSeqSessionLast 是「属于本会话」的序号上界（含外接会话），判定事件是否
// 串到了别的会话时用。
func StreamSeqSessionLast(sessionID string) int64 {
	return streamSeqAdoptedStart + (int64(streamSeqHashSlots) * streamSeqSpread)
}

// NumberStreamEventForSession 给事件盖上本会话的下一个流内序号。
func NumberStreamEventForSession(event *StreamEvent, sessionID string) {
	n := streamSeqCounter.Add(1)
	event.StreamSeq = StreamSessionBase(sessionID) + 1 + n%streamSeqLaneSpan
}

// NumberAdoptedStreamEvent 给 agent 自发起回合的事件盖号（排在流内序号之后）。
func NumberAdoptedStreamEvent(event *StreamEvent) {
	event.StreamSeq = streamSeqAdoptedStart + adoptedSeqCounter.Add(1)
}

// thinkingCloseState tracks, per parent, whether the reasoning that preceded the
// current prose has already been announced as done this turn.
//
// The ACP path used to emit `thinking_done` before every text chunk. The client
// uses that event to fetch the block's finished text, so the flood it caused
// (one per chunk, thousands per turn) filled the 512-slot stream channel — and
// what got dropped were the content deltas themselves.
//
// One event per reasoning block is enough, but "is a reasoning block open" is
// not something this layer can know for sure: the accumulator that owns the
// blocks runs above it. It uses the wire as the signal — a thought chunk opens
// reasoning, a tool call closes it — and keeps the historical guarantee when
// that signal is missing: a connection that has produced no thought chunk in
// this turn still announces once, so a genuine reasoning block is never left
// spinning. The executor drops a duplicate announcement (it is a re-render, not
// a state change), so the fallback costs nothing when it is wrong.
type thinkingCloseState struct {
	mu     sync.Mutex
	opened map[string]bool
	closed map[string]struct{}
}

// noteReasoningOpened records that the agent started reasoning for `parent`.
func (c *ACPConn) noteReasoningOpened(parent string) {
	c.thinkingClose.mu.Lock()
	defer c.thinkingClose.mu.Unlock()
	if c.thinkingClose.opened == nil {
		c.thinkingClose.opened = map[string]bool{}
	}
	if c.thinkingClose.closed == nil {
		c.thinkingClose.closed = map[string]struct{}{}
	}
	c.thinkingClose.opened[parent] = true
	delete(c.thinkingClose.closed, parent)
}

// noteReasoningClosed records that the agent stopped reasoning for `parent`
// (a tool call landed), so the next prose must announce completion again.
func (c *ACPConn) noteReasoningClosed(parent string) {
	c.thinkingClose.mu.Lock()
	defer c.thinkingClose.mu.Unlock()
	if c.thinkingClose.closed == nil {
		c.thinkingClose.closed = map[string]struct{}{}
	}
	c.thinkingClose.closed[parent] = struct{}{}
}

// completeThinking reports whether a text chunk for `parent` should announce
// that the reasoning before it is complete. True when reasoning is known to be
// open (a thought chunk arrived since the last tool call), or when none was ever
// seen this turn (the historical behavior). Announces at most once per block.
func (c *ACPConn) completeThinking(parent string) bool {
	c.thinkingClose.mu.Lock()
	defer c.thinkingClose.mu.Unlock()
	if c.thinkingClose.closed == nil {
		c.thinkingClose.closed = map[string]struct{}{}
	}
	opened, everOpened := c.thinkingClose.opened[parent]
	if opened || !everOpened {
		if _, done := c.thinkingClose.closed[parent]; done {
			return false
		}
		c.thinkingClose.closed[parent] = struct{}{}
		return true
	}
	return false
}

// resetThinkingCloseState forgets every mark; called when a turn starts.
func (c *ACPConn) resetThinkingCloseState() {
	c.thinkingClose.mu.Lock()
	defer c.thinkingClose.mu.Unlock()
	c.thinkingClose.opened = nil
	c.thinkingClose.closed = nil
}
