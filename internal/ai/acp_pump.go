package ai

import (
	"log/slog"
	"sync"
	"time"
)

// ACP 事件泵：把「生产」和「投递」拆开，让通知 goroutine 永不阻塞、也永不丢事件。
//
// 为什么需要
// ----------
// ACP 的 SessionUpdate 跑在 SDK 那条**所有会话共用**的通知 goroutine 上。它不
// 能阻塞：SDK 的通知队列只有 1024 格，塞满就直接把连接杀掉。所以这条路上原来
// 用的是「非阻塞发送，满了就丢」—— 丢了以后没人知道，用户看到的就是「回复里
// 编号缺了几个」，而写库的累加器读的是同一条流，所以库里也缺。
//
// 泵的做法：有空位就同步直投（绝大多数情况，零延迟、零 goroutine）；没有空位
// 才排进内存队列，由一条临时 drain goroutine 按序排空。队列空了 drain 就退出，
// 所以空闲时不留常驻 goroutine。
//
// 顺序：push 在锁内完成「直投或入队」的判定，drain 单 goroutine 顺序取出，因此
// 到达执行器的先后与 ACP 帧的先后一致 —— 这是「正文不能乱序」的底线。
type eventPump struct {
	mu       sync.Mutex
	queue    []StreamEvent
	closed   bool
	draining bool
	// out 是执行器读的那条通道（由 RegisterSession 传入）。
	out     chan<- StreamEvent
	stopped <-chan struct{} // adopted turns can lose their consumer before draining
	// dropped counts events discarded because the queue hit its hard cap.
	dropped int
	// frames counts the frames that looked up this route and are still being
	// mapped; last is the terminal event held back for them.
	frames int
	last   *StreamEvent
}

// eventPumpHardCap bounds the queue so a consumer that never drains cannot grow
// memory without limit. Deliberately far above any real burst: a long turn
// produces a few thousand events, and the queue only grows while the consumer
// is slower than the agent.
const eventPumpHardCap = 200_000

func newEventPump(out chan<- StreamEvent) *eventPump {
	return &eventPump{out: out}
}

// beginFrame and endFrame bracket the mapping of one frame, so finish can put
// the terminal event behind it: the consumer stops reading at that event.
func (p *eventPump) beginFrame() {
	p.mu.Lock()
	p.frames++
	p.mu.Unlock()
}

func (p *eventPump) endFrame(deb *toolCallDebouncer) {
	p.mu.Lock()
	p.frames--
	var last *StreamEvent
	if p.frames == 0 {
		last, p.last = p.last, nil
	}
	p.mu.Unlock()
	if last != nil {
		if deb != nil {
			deb.flushAll()
		}
		p.push(*last)
	}
}

// finish pushes the turn's terminal event once no frame is on its way.
func (p *eventPump) finish(terminal StreamEvent) {
	p.mu.Lock()
	if p.frames > 0 {
		p.last = &terminal
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	p.push(terminal)
}

// push delivers one event. It never blocks: a free slot in the channel is used
// directly, otherwise the event is queued and a drainer is started.
func (p *eventPump) push(ev StreamEvent) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	if !p.draining {
		select {
		case p.out <- ev:
			p.mu.Unlock()
			return
		default:
		}
	}
	if len(p.queue) >= eventPumpHardCap && ev.Type != "done" && ev.Type != "error" {
		// The consumer is not slow, it is gone. Dropping here is the only
		// alternative to unbounded memory; the count makes it visible. The
		// terminal event is kept, since the consumer waits for it.
		p.dropped++
		p.mu.Unlock()
		slog.Error("acp: event pump queue at hard cap, dropping event",
			"type", ev.Type, "dropped_total", p.dropped)
		return
	}
	p.queue = append(p.queue, ev)
	if !p.draining {
		p.draining = true
		go p.drain()
	}
	p.mu.Unlock()
}

// drain delivers queued events in order until the queue is empty, then exits.
// A blocked send here is correct: the consumer (the turn executor) is the only
// reader and will drain it.
func (p *eventPump) drain() {
	for {
		p.mu.Lock()
		select {
		case <-p.stopped:
			p.queue = nil
		default:
		}
		if len(p.queue) == 0 {
			// Empty: stop the drainer. `closed` does NOT stop it early — whatever
			// was accepted before the turn ended still has to be delivered.
			p.draining = false
			p.mu.Unlock()
			return
		}
		ev := p.queue[0]
		p.queue = p.queue[1:]
		p.mu.Unlock()

		func() {
			// A send on a closed channel panics; the consumer may close its end
			// when a turn is cancelled while frames are still in flight.
			defer func() {
				if r := recover(); r != nil {
					slog.Debug("acp: event pump send on closed channel, stopping", "type", ev.Type)
				}
			}()
			select {
			case p.out <- ev:
			case <-p.stopped:
			}
		}()
	}
}

// sessionPump is one session's pump plus the relay channel that low-frequency
// events (compaction signals, plugin hooks, config selects) are written to.
type sessionPump struct {
	pump    *eventPump
	relay   chan StreamEvent
	done    chan struct{}
	abandon func()
}

// close stops accepting events and waits (briefly) for the queue to drain.
//
// The wait matters: the turn's channel is closed right after UnregisterSession,
// and a frame still sitting in this queue would hit that closed channel and be
// lost — exactly the tail-of-reply loss this pump exists to prevent. The bound
// keeps a dead consumer from wedging the caller forever.
func (p *eventPump) close() {
	deadline := time.Now().Add(pumpDrainTimeout)
	p.mu.Lock()
	p.closed = true
	for (len(p.queue) > 0 || p.draining) && time.Now().Before(deadline) {
		p.mu.Unlock()
		time.Sleep(time.Millisecond)
		p.mu.Lock()
	}
	p.mu.Unlock()
}

// pumpDrainTimeout bounds how long close() waits for the consumer.
const pumpDrainTimeout = 30 * time.Second
