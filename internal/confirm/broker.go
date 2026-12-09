package confirm

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"clawbench/internal/ws"
)

// 确认通道的工作方式：
//
//	MCP 工具 → 主进程 HTTP → 中间件命中危险动作
//	  → Broker.Request：生成 id、推 mcp_tool_confirm 给界面、阻塞等
//	  → 用户点允许/拒绝 → POST /api/mcp/confirm → Broker.Resolve
//	  → 中间件放行（2xx 继续执行）或返回 403
//
// 弹不弹由这里决定，模型没有选择权：它没有「这次不用确认」的参数，
// 也绕不过——危险逻辑在主进程，先弹再执行，中间没有第二条路。
const (
	// Timeout 是等用户点按钮的上限，超时按拒绝处理。
	Timeout = 2 * time.Minute

	// confirmEvent 是推给前端的事件名（前端已按这个名字实现，不要改）。
	confirmEvent = "mcp_tool_confirm"
)

var (
	// ErrNoClient：没有活跃的 WS 连接（用户不在线），直接拒绝、不排队等。
	ErrNoClient = errors.New("用户当前不在线，无法确认此操作，已取消")
	// ErrTimeout：2 分钟内没人点。
	ErrTimeout = errors.New("用户未在时限内确认，操作已取消")
	// ErrDenied：用户点了拒绝。
	ErrDenied = errors.New("用户拒绝执行此操作")
	// ErrUnknownID：确认的 id 不存在、已过期、或已被处理。
	ErrUnknownID = errors.New("确认请求不存在或已过期")
	// ErrShuttingDown：服务端正在退出，不再接受新的确认请求。
	ErrShuttingDown = errors.New("服务端正在退出，操作已取消")
)

// Event 是推给前端的 mcp_tool_confirm 事件载荷。
//
// 字段名是前后端约定，不要改。
type Event struct {
	ID        string `json:"id"`
	Tool      string `json:"tool"`
	Title     string `json:"title"`
	Detail    string `json:"detail"`
	ExpiresAt int64  `json:"expires_at"` // 毫秒时间戳
}

// pending 是一次等待中的确认。
type pending struct {
	event   Event
	decided chan bool // 缓冲 1：回答与超时只会有一个写入者胜出
	// shutdown 为 true 表示这次等待是被服务退出打断的，而不是用户拒绝。
	shutdown bool
}

// Broker 管理等待中的确认请求。
//
// 每次危险动作一个新 id；同一时刻可能有多个在等（多个工具并发调用）。
type Broker struct {
	mu        sync.Mutex
	pending   map[string]*pending
	closing   bool
	now       func() time.Time
	publish   func(Event) bool // 推事件给界面，返回是否有客户端收到
	hasClient func() bool      // 当前是否有活跃 WS 连接
}

// NewBroker 创建确认通道。
func NewBroker() *Broker {
	return &Broker{
		pending: map[string]*pending{},
		now:     time.Now,
		hasClient: func() bool {
			mgr := ws.GetManager()
			return mgr != nil && mgr.HasConnectedClients()
		},
		publish: func(ev Event) bool {
			mgr := ws.GetManager()
			if mgr == nil {
				return false
			}
			// 与其它实时事件同一写法。用 BroadcastEvent（而不是 Ephemeral）：
			// 它是可重放事件，页面恰好在事件与响应之间重连时还能看到这张卡；
			// 超时后的点击会得到「已过期」，不会误执行。
			mgr.BroadcastEvent(ws.ServerMessage{
				ID:    ws.GenerateEventID(),
				Type:  "event",
				Event: confirmEvent,
				Data:  ev,
			})
			return true
		},
	}
}

// Request 推一张确认卡片并阻塞，直到用户决定、超时或服务退出。
//
// err 非 nil 表示不放行，错误文本直接给模型看。
func (b *Broker) Request(ctx context.Context, tool, title, detail string) error {
	// 先判在线：人不在就没什么可等的，也不占一个 id。必须在登记到 pending
	// 之前判，否则会留下一张没人回答的卡片。
	if !b.hasClient() {
		return ErrNoClient
	}

	expiresAt := b.now().Add(Timeout)
	p := &pending{
		event: Event{
			ID:        newID(),
			Tool:      tool,
			Title:     title,
			Detail:    detail,
			ExpiresAt: expiresAt.UnixMilli(),
		},
		decided: make(chan bool, 1),
	}

	b.mu.Lock()
	if b.closing {
		b.mu.Unlock()
		return ErrShuttingDown
	}
	b.pending[p.event.ID] = p
	b.mu.Unlock()

	// 推送放到锁外：publish 会走 WS 发送队列，不该持有 broker 锁。
	if !b.publish(p.event) {
		// 判在线与真正推送之间客户端恰好断开：同一语义，按离线处理。
		b.take(p.event.ID)
		return ErrNoClient
	}
	slog.Info("mcp confirm: 等待用户确认", "id", p.event.ID, "tool", tool, "title", title)

	timer := time.NewTimer(time.Until(expiresAt))
	defer timer.Stop()

	select {
	case allow := <-p.decided:
		if allow {
			return nil
		}
		if p.shutdown {
			return ErrShuttingDown
		}
		return ErrDenied
	case <-timer.C:
		b.take(p.event.ID)
		// 告知前端这张卡已经不作数，避免用户对着过期的卡点。
		b.publishExpired(p.event.ID)
		return ErrTimeout
	case <-ctx.Done():
		b.take(p.event.ID)
		b.publishExpired(p.event.ID)
		return ErrShuttingDown
	}
}

// ResolveByUser 回答一次确认。调用方必须已经通过浏览器登录鉴权（见 Handler）。
//
// 从 pending 里摘掉再回答，第二次回答会得到 ErrUnknownID，不会重复执行。
func (b *Broker) ResolveByUser(id string, allow bool) error {
	// 摘除与取指针在同一把锁里完成：两个并发回答只有一个能摘到。
	b.mu.Lock()
	p, ok := b.pending[id]
	if ok {
		delete(b.pending, id)
	}
	b.mu.Unlock()
	if !ok {
		return ErrUnknownID
	}
	p.decided <- allow
	return nil
}

// take 从 pending 里摘掉 id（不存在时是空操作）。
func (b *Broker) take(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.pending, id)
}

// Pending 报告当前等待中的确认数量（用于测试与诊断）。
func (b *Broker) Pending() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.pending)
}

// Close 让所有等待中的确认立即返回「服务端正在退出」。
func (b *Broker) Close() {
	b.mu.Lock()
	b.closing = true
	ids := make([]*pending, 0, len(b.pending))
	for id, p := range b.pending {
		ids = append(ids, p)
		delete(b.pending, id)
	}
	b.mu.Unlock()
	for _, p := range ids {
		// 标记在发信号之前：等待方收到 false 后会去读它，必须在同一协程里
		// 先写完（Close 是单调用方，不存在并发写）。
		p.shutdown = true
		select {
		case p.decided <- false:
		default:
		}
	}
}

// publishExpired 通知前端某张卡已经失效。复用同一事件名，payload 里
// 多一个 expired 标记；前端不认识这个标记时忽略即可，不影响主流程。
func (b *Broker) publishExpired(id string) {
	mgr := ws.GetManager()
	if mgr == nil {
		return
	}
	mgr.BroadcastEvent(ws.ServerMessage{
		ID:    ws.GenerateEventID(),
		Type:  "event",
		Event: confirmEvent,
		Data:  map[string]any{"id": id, "expired": true},
	})
}
