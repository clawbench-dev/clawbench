// 流式事件的保序与不丢（WebSocket 投递层）。
//
// 为什么需要：一轮回复的内容分「增量」和「一串增量的终点」两类。增量原来在
// ACP 的通知 goroutine 上非阻塞发送，通道一满就丢；而执行器为了不让思考碎片挤
// 占通道，每 50ms 把思考增量收成一批 —— 这一批同样可能被整批丢掉。用户看到的
// 就是「编号缺了几个」「思考块一片空白」，而数据库里的正文是完整的。
//
// 这里给每个会话配一个发送器，唯一的代价是：同一会话的事件按到达顺序投递。
// WebSocket 本身是一条有序流，写帧的先后就是客户端看到的先后；原来没有保序，
// 所以转发闸门和思考增量批可以交错，一条「批」甚至能超过它包含的那条改内容的
// 事件。
//
// 发送器绝不无限阻塞调用方（调用方可能是 SDK 共享的通知 goroutine，卡住它会
// 拖死该连接上的所有会话）：内部队列上限很大，满了只做一次短暂等待。
package ws

import (
	"log/slog"
	"sync"
	"time"

	"clawbench/internal/ai"
)

const (
	// streamSenderQueue 是单个会话的待发队列上限。实测量级：一轮回复约 3000
	// 个增量，50ms 合并窗口后约 300 帧，这里留了十几轮的余量。
	streamSenderQueue = 2048
	// streamSenderWait 是队列满时调用方最多等多久。通知 goroutine 上任何阻塞
	// 都有代价（SDK 的 1024 通知队列满了会杀掉连接），所以必须很短。
	streamSenderWait = 50 * time.Millisecond
	// dropReasonStreamQueueFull 记录「单个会话的发送器跟不上」而丢掉的事件。
	dropReasonStreamQueueFull = "stream_queue_full"
)

type streamIntegrityState struct {
	mu         sync.Mutex
	perSession map[string]*streamSender
}

// streamSender 是一个会话的有序发送器。
type streamSender struct {
	hub       *StreamHub
	sessionID string
	queue     chan ai.StreamEvent
	done      chan struct{}
	once      sync.Once
	// lastSeq 只由 drain goroutine 读写。
	lastSeq int64
	gaps    int
	// resend 是「客户端漏收的帧」的暂存处，由 drain goroutine 独占。补发与
	// 新帧走同一条 drain，所以补发一定排在它后面那些帧的前面。
	resend []ai.StreamEvent
}

func newStreamSender(hub *StreamHub, sessionID string) *streamSender {
	s := &streamSender{
		hub:       hub,
		sessionID: sessionID,
		queue:     make(chan ai.StreamEvent, streamSenderQueue),
		done:      make(chan struct{}),
	}
	go s.drain()
	return s
}

// enqueue 把事件交给会话发送器。队列满时短暂等待后丢弃并计数（在
// /api/ws/delivery-stats 里可见），绝不在调用方 goroutine 上无限阻塞。
func (s *streamSender) enqueue(event ai.StreamEvent) {
	select {
	case s.queue <- event:
		return
	default:
	}
	timer := time.NewTimer(streamSenderWait)
	defer timer.Stop()
	select {
	case s.queue <- event:
	case <-timer.C:
		recordDeliveryDrop(dropReasonStreamQueueFull, s.sessionID, event.Type)
	}
}

// drain 按到达顺序逐个投递：先补发上一批没送达的帧，再投递新帧。
func (s *streamSender) drain() {
	for {
		if len(s.resend) > 0 {
			batch := s.resend
			s.resend = nil
			if !waitForSendRoom(s.hub, s.sessionID, len(batch)) {
				recordDeliveryDrop(dropReasonStreamQueueFull, s.sessionID, batch[0].Type)
			}
			for _, ev := range batch {
				s.noteSequence(ev)
				emitChatStreamInline(s.hub, s.sessionID, ev)
			}
			continue
		}
		select {
		case <-s.done:
			return
		case ev := <-s.queue:
			s.noteSequence(ev)
			emitChatStreamInline(s.hub, s.sessionID, ev)
		}
	}
}

// deliver 投递一整批合并帧，返回没送达的帧数。
//
// 没送达的帧（订阅者的发送队列满）进入 resend，由 drain 下一轮重新投递 ——
// 「编号缺了几个」这类静默丢失就从这里补回来。不这里原地重试：订阅者也在
// drain goroutine 之外的锁里，原地转圈会把整条链卡死。
func (s *streamSender) deliver(sessionID string, events []ai.StreamEvent) int {
	undelivered := 0
	for _, ev := range events {
		msg, ok := buildChatStreamMessage(sessionID, ev)
		if !ok {
			continue
		}
		s.hub.storeEventIfNotifiable(msg, ev.Type)
		if !s.hub.deliverSubscribers(sessionID, msg) {
			undelivered++
			s.resend = append(s.resend, ev)
		}
	}
	return undelivered
}

// waitForSendRoom 在订阅者全部能接收新帧之前短暂等待。
//
// 队列满意味着客户端或它的网络暂时跟不上；这里只等很短的窗口就返回 false，
// 避免 drain 长时间空转（drain 一停，该会话的所有新帧都会排在后面）。
func waitForSendRoom(hub *StreamHub, sessionID string, n int) bool {
	deadline := time.Now().Add(streamSenderWait)
	for {
		if hub.everySubscriberCanAccept(sessionID, n) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(time.Millisecond)
	}
}

// noteSequence 发现流里的断档。
//
// 这里只「报」不「补」：能补发的只有还没丢掉事件本身的产出方（执行器），它的补
// 发会带自己的序号。这条日志说明的是客户端已经看到的缺洞 —— 以前没有任何地方
// 能说出「这条回复中间少了一段」。
func (s *streamSender) noteSequence(ev ai.StreamEvent) {
	if ev.StreamSeq == 0 {
		return
	}
	if s.lastSeq != 0 && ev.StreamSeq > s.lastSeq+1 && ev.StreamSeq <= ai.StreamSeqSessionLast(s.sessionID) {
		s.gaps++
		slog.Warn("ws: stream sequence gap, the client is missing a stretch of the reply",
			"session", s.sessionID, "type", ev.Type,
			"missing", ev.StreamSeq-s.lastSeq-1, "at_seq", ev.StreamSeq, "gaps", s.gaps)
	}
	s.lastSeq = ev.StreamSeq
}

func (s *streamSender) stop() {
	s.once.Do(func() { close(s.done) })
}

// activateStreamIntegrity 装上「按会话保序」的发送器，并把 ws 的投递能力接给
// internal/ai。由 service 层启动时调用一次；没接线时 ai 的钩子回落到原行为。
// ActivateStreamIntegrity installs the per-session ordered senders on hub and
// wires the integrity hooks internal/ai consults.
func ActivateStreamIntegrity(hub *StreamHub) {
	hub.integrity.mu.Lock()
	if hub.integrity.perSession == nil {
		hub.integrity.perSession = make(map[string]*streamSender)
	}
	hub.integrity.mu.Unlock()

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

// sender 返回会话的保序发送器，首次使用时创建。
func (h *StreamHub) sender(sessionID string) *streamSender {
	h.integrity.mu.Lock()
	defer h.integrity.mu.Unlock()
	if h.integrity.perSession == nil {
		h.integrity.perSession = make(map[string]*streamSender)
	}
	s := h.integrity.perSession[sessionID]
	if s == nil {
		s = newStreamSender(h, sessionID)
		h.integrity.perSession[sessionID] = s
	}
	return s
}

// emitChatStreamInline 是「未激活保序发送器」时的原样投递：组信封 → 写前落库
// → 扇出给订阅者。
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
