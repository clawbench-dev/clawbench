// 流式事件的投递接线（WebSocket 投递层）。
//
// 文件里只剩两件事：
//
//  1. emitChatStreamInline —— 把一个 ai.StreamEvent 组信封、写前落库、扇出给
//     该会话的订阅者。所有 chat_stream 帧都从这里出去。
//  2. ActivateStreamIntegrity —— 把 ws 的投递能力接给 internal/ai，让执行器
//     能问「这个会话还有没有人在看」。由 service 层启动时调用一次
//     （cmd/server/main.go），没接线时 ai 的钩子回落到原行为。
//
// 帧的顺序从哪来：同一会话的事件由执行器的单一事件循环产出，streamCoalescer
// 在那一根 goroutine 上按到达顺序 flush（见 service/stream_coalescer.go），
// WebSocket 本身是一条有序流，写帧的先后就是客户端看到的先后。所以这里不需要
// 任何队列。
//
// 这里曾经有一层「每个会话一个 drain goroutine + 队列 + 重发」的保序发送器。
// 它从引入那天（840de05d9）起就没有调用点——`hub.sender` 全仓零调用，git
// history 里也搜不到 `h.sender(`。也就是说整条跨 goroutine 的路径从来没有
// 执行过，而它读起来却像「丢帧问题已经被它解决了」。已整体删除；丢帧的兜底
// 是投递层自己的重放缓冲 + 前端按 stream_seq 发现缺口后重建，与它无关。
package ws

import (
	"clawbench/internal/ai"
)

// ActivateStreamIntegrity 把 ws 的投递能力接线给 internal/ai。
// ActivateStreamIntegrity wires the integrity hooks internal/ai consults.
func ActivateStreamIntegrity(hub *StreamHub) {
	ai.ActivateStreamIntegrity(ai.StreamIntegrity{
		Emit: func(sessionID string, event ai.StreamEvent) {
			hub.Emit(sessionID, event)
		},
		MustDeliver: func(event ai.StreamEvent) bool {
			return IsCriticalEvent(event.Type)
		},
		HasSubscriber: func(sessionID string) bool {
			return hub.HasSubscribers(sessionID)
		},
	})
}

// emitChatStreamInline 是唯一的投递路径：组信封 → 写前落库 → 扇出给订阅者。
func emitChatStreamInline(h *StreamHub, sessionID string, event ai.StreamEvent) {
	msg, ok := buildChatStreamMessage(sessionID, event)
	if !ok {
		return
	}
	// Write-ahead: persist notifiable events (user_message) before broadcast so
	// offline clients can recover them after reconnect.
	h.storeEventIfNotifiable(msg, event.Type)
	h.deliverSubscribers(sessionID, msg)
}
