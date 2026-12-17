// Package browser 是「客户端内嵌浏览器」功能的服务端那一半。
//
// 浏览器本身跑在用户的桌面客户端里（左栏的「浏览器」页签，一个 Electron
// <webview>）；这个包只做中转，一共三件事：
//
//   - 认领：谁开着浏览器页签（一次只认一台设备）；
//   - 转发：把 AI 的工具调用变成一条 WS 命令推给那台设备，等它把结果交回来；
//   - 交回：把客户端交回的结果（文字快照 / 截图）交还给 MCP 工具。
//
// 形状与 internal/confirm（危险动作确认）和 internal/secretrequest（缺凭证
// 申请）完全一样：服务端推一条 WS 事件、客户端用一个鉴权过的 HTTP 接口回答。
// 这两处踩过的坑（超时、重复回答、离线直接拒）这里照抄。
package browser

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"clawbench/internal/ws"
)

// 命令的两种超时：动作（点一下、填个字）很快，导航要等整页加载完。
const (
	// ActionTimeout 是动作类命令的等待上限。
	ActionTimeout = 30 * time.Second
	// NavigateTimeout 是导航类命令（navigate / back / reload）的等待上限。
	NavigateTimeout = 60 * time.Second
)

// 推给前端的 WS 事件名。前端已按这个名字实现，不要改。
const (
	// EventCommand 是一条要执行的浏览器命令（定向发给认领了浏览器的那台设备）。
	EventCommand = "browser_command"
	// EventOwnerChanged 是「浏览器主人换了」——前任收到它就该停手。
	EventOwnerChanged = "browser_owner_changed"
)

// 交给模型的错误文本。
//
// 每一句都要说清「现在是什么状态、人该做什么」：模型拿不到原因就只能瞎猜
// 或者反复重试，那比直接告诉它「去让用户开页签」糟糕得多。
var (
	// ErrNoOwner 没有客户端认领浏览器（页签没开，或认领的客户端已离线）。
	ErrNoOwner = errors.New("没有客户端打开浏览器页签。请让用户在桌面客户端里打开左侧的「浏览器」页签后再试")
	// ErrPaused 用户在页签里点了「暂停 AI 操作」。
	ErrPaused = errors.New("用户已暂停 AI 操作浏览器。请等用户恢复后再试")
	// ErrTimeout 等客户端交回结果超时。
	//
	// 措辞必须写明「可能已经执行了」：一次点击超时多半是页面没停下来，
	// 而不是没点出去。写成「超时，没执行」会让模型放心重试，于是同一处
	// 被点两遍（下单按钮、发送按钮）。
	ErrTimeout = errors.New("等待浏览器执行超时。这一步可能已经执行了，请先用 browser_snapshot 看一眼当前页面再决定要不要重试")
	// ErrUnknownID 结果交回来时这条命令已经不在等待中（超时、已作答、服务重启）。
	ErrUnknownID = errors.New("这条浏览器命令不存在或已过期")
	// ErrShuttingDown 服务端正在退出。
	ErrShuttingDown = errors.New("服务端正在退出，操作已取消")
	// ErrClientGone 客户端交回结果时报告「我这边出错了」。
	ErrClientGone = errors.New("客户端执行失败")
)

// Command 是一条推给客户端的命令。
//
// 字段名是前后端约定（JSON），不要改。
type Command struct {
	ID   string         `json:"id"`
	Name string         `json:"name"`
	Args map[string]any `json:"args,omitempty"`
}

// Result 是客户端交回的结果。
//
// ImageBase64 只在截图类命令里有值；它是 JPEG 的 base64（不带 data: 前缀）。
type Result struct {
	ID          string `json:"id"`
	OK          bool   `json:"ok"`
	Text        string `json:"text,omitempty"`
	ImageBase64 string `json:"image_base64,omitempty"`
	Error       string `json:"error,omitempty"`
}

// OwnerChangedEvent 是推给「被接管的前任」的事件载荷。
type OwnerChangedEvent struct {
	// Reason 目前只有 "taken_over"：另一台设备认领了浏览器。
	Reason string `json:"reason"`
}

type pending struct {
	command  Command
	decided  chan Result // 缓冲 1：结果与超时只有一个能写进去
	shutdown bool
}

// Broker 管着「谁开着浏览器」和「哪些命令在等结果」。
//
// 一个进程一份（Default()）。命令串行：同一时刻只放一条在飞，后来的排队——
// 两个会话同时点同一个页面时，并发执行的结果谁也说不清是哪一步造成的。
type Broker struct {
	mu      sync.Mutex
	owner   string // 认领了浏览器的 client_id；空 = 没人认领
	paused  bool   // 用户点了「暂停 AI 操作」
	pending map[string]*pending
	// inFlight 是正在飞的那条命令 id；空 = 没有。命令串行：同一时刻只放
	// 一条在飞，后来的等 turn 被关闭再重看一次。
	inFlight string
	// turn 在「一条命令做完了」时被关闭并换一个新的，用来唤醒排队的人。
	turn    chan struct{}
	closing bool
	now     func() time.Time
	// actionTimeout / navigateTimeout 是两类命令的等待上限。字段化是为了
	// 让测试把它压到毫秒级（见 SetTimeoutsForTest），而不是真的等 30 秒。
	actionTimeout   time.Duration
	navigateTimeout time.Duration
	// publish 把一条命令推给指定客户端，返回是否送到了（客户端在线）。
	publish func(clientID string, ev Command) bool
	// notifyOwnerChanged 告诉前任「你被接管了」。
	notifyOwnerChanged func(clientID string)
	// isOnline 问某个 client 是否还连着 WS。
	isOnline func(clientID string) bool
}

// NewBroker 创建通道。
func NewBroker() *Broker {
	return &Broker{
		pending:         map[string]*pending{},
		turn:            make(chan struct{}),
		now:             time.Now,
		actionTimeout:   ActionTimeout,
		navigateTimeout: NavigateTimeout,
		publish:         defaultPublish,
		notifyOwnerChanged: func(clientID string) {
			mgr := ws.GetManager()
			if mgr == nil || clientID == "" {
				return
			}
			mgr.SendToClientEphemeral(clientID, ws.ServerMessage{
				Type:  ws.MessageTypeEvent,
				Event: EventOwnerChanged,
				Data:  &OwnerChangedEvent{Reason: "taken_over"},
			})
		},
		isOnline: defaultIsOnline,
	}
}

func defaultPublish(clientID string, ev Command) bool {
	mgr := ws.GetManager()
	if mgr == nil || clientID == "" {
		return false
	}
	// 不缓冲：命令被重放等于再点一次。SendToClientEphemeral 是「定向、不
	// 缓冲、不因队列满而断连」的那条路（见 ws.Manager）。
	return mgr.SendToClientEphemeral(clientID, ws.ServerMessage{
		Type:  ws.MessageTypeEvent,
		Event: EventCommand,
		Data:  ev,
	})
}

func defaultIsOnline(clientID string) bool {
	mgr := ws.GetManager()
	if mgr == nil || clientID == "" {
		return false
	}
	return mgr.IsClientConnected(clientID)
}

var defaultBroker = NewBroker()

// Default 返回进程级的通道。
func Default() *Broker { return defaultBroker }

// SetDefaultForTest 替换进程级通道，返回恢复函数。只给测试用。
func SetDefaultForTest(b *Broker) func() {
	orig := defaultBroker
	defaultBroker = b
	return func() { defaultBroker = orig }
}

// SetHooksForTest 替换通道的在线判定与推送，返回恢复函数。只给测试用。
func (b *Broker) SetHooksForTest(isOnline func(string) bool, publish func(string, Command) bool) func() {
	origOnline, origPublish := b.isOnline, b.publish
	if isOnline != nil {
		b.isOnline = isOnline
	}
	if publish != nil {
		b.publish = publish
	}
	return func() { b.isOnline, b.publish = origOnline, origPublish }
}

// SetNotifyOwnerChangedForTest 替换「通知前任」的钩子，返回恢复函数。只给测试用。
func (b *Broker) SetNotifyOwnerChangedForTest(fn func(string)) func() {
	orig := b.notifyOwnerChanged
	if fn != nil {
		b.notifyOwnerChanged = fn
	}
	return func() { b.notifyOwnerChanged = orig }
}

// SetTimeoutsForTest 把两类命令的等待上限改成给定值，返回恢复函数。只给测试用。
//
// 真的等 30 秒会让这个包的单测变成一分钟级；超时逻辑本身与时长无关。
func (b *Broker) SetTimeoutsForTest(action, navigate time.Duration) func() {
	origAction, origNavigate := b.actionTimeout, b.navigateTimeout
	b.mu.Lock()
	b.actionTimeout, b.navigateTimeout = action, navigate
	b.mu.Unlock()
	return func() {
		b.mu.Lock()
		b.actionTimeout, b.navigateTimeout = origAction, origNavigate
		b.mu.Unlock()
	}
}

// Claim 认领浏览器。后来者认领即接管，前任会收到一条 browser_owner_changed。
//
// 认领是幂等的：同一台设备重复认领（页签重开、页面刷新）不该把前任通知
// 一遍——那不是接管，是同一个人回来了。
func (b *Broker) Claim(clientID string) {
	if clientID == "" {
		return
	}
	b.mu.Lock()
	prev := b.owner
	b.owner = clientID
	b.mu.Unlock()
	if prev != "" && prev != clientID {
		b.notifyOwnerChanged(prev)
		slog.Info("browser: owner taken over", "prev", prev, "now", clientID)
	}
}

// Release 放弃认领。只清掉自己的认领：另一台设备已经接管时，前任的
// release（页签关掉）不能把新主人的认领一起清掉。
func (b *Broker) Release(clientID string) {
	b.mu.Lock()
	if b.owner == clientID {
		b.owner = ""
	}
	b.mu.Unlock()
}

// SetPaused 设置「AI 能否操作」。false = 用户点了暂停。
func (b *Broker) SetPaused(paused bool) {
	b.mu.Lock()
	b.paused = paused
	b.mu.Unlock()
}

// State 返回当前状态（给 GET /api/browser/state 与测试用）。
func (b *Broker) State() (owner string, paused bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.owner, b.paused
}

// Exec 执行一条浏览器命令，阻塞到有结果、超时或服务退出。
//
// 返回的 Result 里 OK=false 时 Error 就是给模型看的原因。
func (b *Broker) Exec(ctx context.Context, name string, args map[string]any) (Result, error) {
	owner, paused := b.State()
	if paused {
		return Result{}, ErrPaused
	}
	if owner == "" {
		return Result{}, ErrNoOwner
	}
	if !b.isOnline(owner) {
		// 认领还在，但设备已经离线（断网、进程被杀）。这不是「等一等就
		// 好了」——用户不在跟前，排队干等只是把模型卡住几十秒再报同一个错。
		return Result{}, ErrNoOwner
	}

	timeout := b.actionTimeout
	switch name {
	case "navigate", "back", "reload":
		timeout = b.navigateTimeout
	}

	b.mu.Lock()
	if b.closing {
		b.mu.Unlock()
		return Result{}, ErrShuttingDown
	}
	id := newID()
	p := &pending{
		command: Command{ID: id, Name: name, Args: args},
		decided: make(chan Result, 1),
	}
	b.pending[id] = p
	b.mu.Unlock()

	// 等前面的命令做完（串行）。放在登记之后：即使这里被取消，下面的
	// take 也会把它摘掉，不留一个没人等的条目。
	if err := b.waitTurn(ctx, id); err != nil {
		b.finish(id)
		return Result{}, err
	}
	defer b.finish(id)

	// 排队期间状态可能变了：主人换了、用户按了暂停、设备下线。
	ownerNow, pausedNow := b.State()
	if pausedNow {
		return Result{}, ErrPaused
	}
	if ownerNow == "" || ownerNow != owner || !b.isOnline(ownerNow) {
		return Result{}, ErrNoOwner
	}

	if !b.publish(ownerNow, p.command) {
		return Result{}, ErrNoOwner
	}
	slog.Info("browser: 等待客户端执行", "id", id, "name", name, "client_id", ownerNow)

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case res := <-p.decided:
		if p.shutdown {
			return Result{}, ErrShuttingDown
		}
		if !res.OK {
			msg := res.Error
			if msg == "" {
				msg = ErrClientGone.Error()
			}
			return Result{}, errors.New(msg)
		}
		return res, nil
	case <-timer.C:
		b.take(id)
		return Result{}, ErrTimeout
	case <-ctx.Done():
		b.take(id)
		return Result{}, ErrShuttingDown
	}
}

// waitTurn 等前面的命令做完。串行靠一个「谁在飞」的字段 + 一个通知通道：
// 每次 finish 都会关闭并换一个新的通知通道，被唤醒的人重新看 inFlight。
func (b *Broker) waitTurn(ctx context.Context, id string) error {
	for {
		b.mu.Lock()
		if b.inFlight == "" || b.inFlight == id {
			b.inFlight = id
			b.mu.Unlock()
			return nil
		}
		ch := b.turn
		b.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return ErrShuttingDown
		}
	}
}

// finish 放掉「谁在飞」并唤醒排队的人。
func (b *Broker) finish(id string) {
	b.take(id)
	b.mu.Lock()
	if b.inFlight == id {
		b.inFlight = ""
	}
	ch := b.turn
	b.turn = make(chan struct{})
	b.mu.Unlock()
	close(ch)
}

// take 从等待表里摘掉一条命令（不存在时是空操作）。
func (b *Broker) take(id string) {
	b.mu.Lock()
	delete(b.pending, id)
	b.mu.Unlock()
}

// Resolve 交回一条命令的结果。调用方必须已经通过登录鉴权（见 Handler）。
//
// 摘除与取指针在同一把锁里完成：两个并发回答只有一个能摘到，第二次回答
// 得到 ErrUnknownID，不会重复执行。
func (b *Broker) Resolve(res Result) error {
	b.mu.Lock()
	p, ok := b.pending[res.ID]
	if ok {
		delete(b.pending, res.ID)
	}
	b.mu.Unlock()
	if !ok {
		return ErrUnknownID
	}
	p.decided <- res
	return nil
}

// Pending 报告当前等待中的命令数量（用于测试与诊断）。
func (b *Broker) Pending() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.pending)
}

// Close 让所有等待中的命令立即返回「服务端正在退出」。
func (b *Broker) Close() {
	b.mu.Lock()
	b.closing = true
	ids := make([]string, 0, len(b.pending))
	for id := range b.pending {
		ids = append(ids, id)
	}
	b.mu.Unlock()
	for _, id := range ids {
		b.mu.Lock()
		p, ok := b.pending[id]
		if ok {
			delete(b.pending, id)
		}
		b.mu.Unlock()
		if ok {
			p.shutdown = true
			select {
			case p.decided <- Result{ID: id, OK: false, Error: ErrShuttingDown.Error()}:
			default:
			}
		}
	}
	b.mu.Lock()
	ch := b.turn
	b.turn = make(chan struct{})
	b.inFlight = ""
	b.mu.Unlock()
	close(ch)
}
