// 流式事件完整性：服务端要保证用户看得见的事件不丢。这里只落「为什么」，接线
// 在 internal/ws（见 ws.ActivateStreamIntegrity）。
package ai

// StreamIntegrity 是投递层（internal/ws）需要实现的接线。
//
// 一律放在包变量里：internal/ai 不认识 WebSocket，internal/ws 又依赖 ai 的事件
// 类型，只能这样解耦（同 getExternalSessionID 那一组）。
type StreamIntegrity struct {
	// Emit 把一个事件投递给该会话的订阅者。同一会话的事件按调用顺序发出；
	// 是否「可丢」（例如遥测）由投递层按事件类型决定。
	Emit func(sessionID string, event StreamEvent)
	// MustDeliver 报告这个事件丢了用户是否看得见（需要重发/兜底）。
	MustDeliver func(event StreamEvent) bool
	// HasSubscriber 报告该会话当前是否有订阅者；没有时 Emit 的内容会落在
	// 投递层的重放缓冲里，而不是被当作「已送达」。
	HasSubscriber func(sessionID string) bool
}

var streamIntegrity StreamIntegrity

// ActivateStreamIntegrity 由投递层在启动时调用一次。
func ActivateStreamIntegrity(si StreamIntegrity) { streamIntegrity = si }

// ResetStreamIntegrity 仅供测试：恢复「未接线」状态。
func ResetStreamIntegrity() { streamIntegrity = StreamIntegrity{} }

// DeliverSessionEvent 把事件交给投递层。投递层只要把自己的队列收下就算送达，
// 它自己负责在订阅者队列满时补发；返回值只表示「有没有投递层」。未接线（测试、或只跑 ai 包）时返回
// false，调用方按原有逻辑继续发。
func DeliverSessionEvent(sessionID string, event StreamEvent) bool {
	if streamIntegrity.Emit == nil {
		return false
	}
	streamIntegrity.Emit(sessionID, event)
	return true
}

// SessionHasSubscriber 报告该会话是否有订阅者；未接线时恒为 true（等价于
// 「有人看」），让调用方走原有的「直接发」分支。
func SessionHasSubscriber(sessionID string) bool {
	if streamIntegrity.HasSubscriber == nil {
		return true
	}
	return streamIntegrity.HasSubscriber(sessionID)
}

// MustDeliverStreamEvent 报告这个事件丢了用户是否看得见。
//
// 顺序：投递层自己的判定（WS 帧丢弃策略等）优先；未接线时退回关键事件表。
func MustDeliverStreamEvent(event StreamEvent) bool {
	if streamIntegrity.MustDeliver != nil {
		return streamIntegrity.MustDeliver(event)
	}
	return IsCriticalStreamEvent(event.Type)
}
