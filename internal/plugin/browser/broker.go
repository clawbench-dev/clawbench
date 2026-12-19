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
	"strings"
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
	// ClaimWait 是「请客户端开页签」之后等它认领的时长。
	//
	// 页签本身是秒开的（面板是按需加载的组件），所以这个等待很短：等不到
	// 就当它没开成（用户可能在别的页签、或者客户端关着窗口），直接报错。
	ClaimWait = 8 * time.Second
)

// 推给前端的 WS 事件名。前端已按这个名字实现，不要改。
const (
	// EventCommand 是一条要执行的浏览器命令（定向发给认领了浏览器的那台设备）。
	EventCommand = "browser_command"
	// EventOwnerChanged 是「浏览器主人换了」——前任收到它就该停手。
	EventOwnerChanged = "browser_owner_changed"
	// EventOpenTab 让一个连着 WS 的客户端把浏览器页签打开（并认领它）。
	//
	// AI 调浏览器工具时页签没开，不再直接报「没有客户端打开浏览器页签」：
	// 只要有一台设备连着，就请它把页签打开——用户能看着 AI 动手，命令也
	// 才有人执行。
	EventOpenTab = "browser_open_tab"
)

// 交给模型的错误文本。
//
// 每一句都要说清「现在是什么状态、人该做什么」：模型拿不到原因就只能瞎猜
// 或者反复重试，那比直接告诉它「去让用户开页签」糟糕得多。
var (
	// ErrNoOwner 没有任何设备能跑浏览器（没有客户端在线）。
	//
	// 以前这句在「页签没开」时也报，但页签是服务端请客户端打开的——只有
	// 连一台设备都没有时才是真的没辙，要让用户先把客户端打开。
	ErrNoOwner = errors.New("没有在线的客户端。请让用户在桌面客户端或安卓客户端里打开 ClawBench 后再试")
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
	// ErrPageGone 命令推出去之后，那台设备的浏览器页面没了（页面被关掉、
	// 刷新，或连接断了），命令不会再有结果。
	//
	// 措辞与 ErrTimeout 同一条规矩：这一步可能已经做完了，所以不能让模型
	// 放心重试（同一处被点两遍）。
	ErrPageGone = errors.New("浏览器页面已经关闭或刷新，这一步可能已经执行了。请先用 browser_snapshot 看一眼当前页面再决定要不要重试")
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
	// pageGone 表示「这条命令推出去之后那台设备的页面没了」（见 Release）。
	// 与 shutdown 同一种做法：用标记而不是比对错误文本，awaitResult 才能
	// 直接把 ErrPageGone 交出去（模型据此决定「先看一眼页面」）。
	pageGone bool
	// clientID 是这条命令推给了哪台设备。命令正在飞的时候那台设备的页面
	// 关掉/刷新了，服务端要立刻收场（见 Broker.Release），而不是让模型干等
	// 到超时——那正是「timed out waiting for the browser」这句的来历。
	clientID string
}

// Broker 管着「谁开着浏览器」和「哪些命令在等结果」。
//
// 一个进程一份（Default()）。命令串行：同一时刻只放一条在飞，后来的排队——
// 两个会话同时点同一个页面时，并发执行的结果谁也说不清是哪一步造成的。
type Broker struct {
	mu      sync.Mutex
	owner   string // 认领了浏览器的 client_id；空 = 没人认领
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
	// onlineClients 列出此刻连着 WS 的客户端 id。
	onlineClients func() []string
	// requestOpenTab 请一台客户端把浏览器页签打开（并认领它）。
	requestOpenTab func(clientID string)
	// claimWait 是「请客户端开页签」之后等它认领的时长。字段化是为了让
	// 测试把它压到毫秒级。
	claimWait time.Duration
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
		isOnline:       defaultIsOnline,
		onlineClients:  defaultOnlineClients,
		requestOpenTab: defaultRequestOpenTab,
		claimWait:      ClaimWait,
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

// backgroundClientPrefix 是安卓后台通知连接（BackgroundService 的原生 WS，
// client_id 形如 native-bg-4e16b045）的前缀。
//
// 那条连接只收会话 / 任务通知，不认识 browser_open_tab 与 browser_command。
// 把它当「在线客户端」去请它开浏览器页签，等于把请求发给空气：用户那边什么
// 都不发生，服务端白等满 ClaimWait 之后报「没有在线的客户端」。
const backgroundClientPrefix = "native-bg-"

// browserCapableClients 从在线客户端里挑出能接浏览器事件的那几台。
func browserCapableClients(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if strings.HasPrefix(id, backgroundClientPrefix) {
			continue
		}
		out = append(out, id)
	}
	return out
}

func defaultOnlineClients() []string {
	mgr := ws.GetManager()
	if mgr == nil {
		return nil
	}
	return mgr.ConnectedClientIDs()
}

// defaultRequestOpenTab 请一台客户端把浏览器页签打开。
//
// 走「定向、不缓冲」那条路：页签开不开是此刻的事，断线重连后重放一遍
// 「请打开页签」会让用户莫名其妙多一个页签。
func defaultRequestOpenTab(clientID string) {
	mgr := ws.GetManager()
	if mgr == nil || clientID == "" {
		return
	}
	mgr.SendToClientEphemeral(clientID, ws.ServerMessage{
		Type:  ws.MessageTypeEvent,
		Event: EventOpenTab,
	})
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
//
// 顺带把「正推给这台设备、还没等到结果」的命令立刻收场。认领没了意味着
// 那台设备的页面不在了，命令不可能再有人执行——不收场的话模型要白等满
// 30/60 秒才拿到一句「超时」，而那正是这次要修掉的症状（只是触发条件从
// 「页签没开过」换成了「操作过程中页面被关掉」）。
//
// 措辞沿用 ErrTimeout 那条规矩：一次点击可能已经点下去了，所以要说清
// 「可能已经执行了」并让模型先看一眼页面，不能让它放心重试。
func (b *Broker) Release(clientID string) {
	b.mu.Lock()
	if b.owner == clientID {
		b.owner = ""
	}
	var orphaned []*pending
	for id, p := range b.pending {
		if p.clientID != clientID {
			continue
		}
		delete(b.pending, id)
		orphaned = append(orphaned, p)
	}
	b.mu.Unlock()
	for _, p := range orphaned {
		p.pageGone = true
		select {
		case p.decided <- Result{ID: p.command.ID, OK: false, Error: ErrPageGone.Error()}:
		default:
			// 结果已经有人写进去了（同一时刻正好交回结果）：以那条为准。
		}
	}
}

// State 返回当前状态（给 GET /api/browser/state 与测试用）。
func (b *Broker) State() (owner string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.owner
}

// HasLiveOwner 报告「此刻有设备在认领浏览器，而且它连着」。
//
// Exec 也会做同一组检查，但那里的检查发生在命令排队之后。需要「先问一句」
// 的调用方（`browser_navigate` 会在转发前先建一条端口映射）要提前知道答案：
// 没人开着页签时建的那条映射会留在注册表里，而用户从来没要过它。
func (b *Broker) HasLiveOwner() bool {
	owner := b.State()
	if owner == "" {
		return false
	}
	return b.isOnline(owner)
}

// EnsureOwner 是 ensureOwner 的导出形式：需要「先确认有人能执行」的调用方
// （serveExec 要先改写本机地址、建端口映射）可以提前调它。已经有人认领时
// 立刻返回 nil。
func (b *Broker) EnsureOwner(ctx context.Context) error {
	return b.ensureOwner(ctx)
}

// ensureOwner 在没有认领者时请一台在线的客户端打开浏览器页签，并等它认领。
//
// 三件事按顺序做，缺一条都不行：
//   - 先看有没有设备连着：一台都没有就只能报「没有在线的客户端」；
//   - 请一台（挑一台在线的）把页签打开——客户端收到 browser_open_tab 就
//     切到浏览器页签，面板挂载后自己发 claim；
//   - 等它认领，最多 ClaimWait。等到了就当没事发生，等不到就报错。
func (b *Broker) ensureOwner(ctx context.Context) error {
	if b.HasLiveOwner() {
		return nil
	}
	clients := browserCapableClients(b.onlineClients())
	if len(clients) == 0 {
		return ErrNoOwner
	}
	// 一台一台请：第一台（通常就是用户正看着的那台）开了就够。多请几台会
	// 让所有设备的页签都弹出来，还会互相接管。
	b.requestOpenTab(clients[0])
	slog.Info("browser: 请客户端打开浏览器页签", "client_id", clients[0], "clients", len(clients))

	deadline := time.NewTimer(b.claimWait)
	defer deadline.Stop()
	// 轮询比「认领时发通知」简单，也不会漏掉：认领是 HTTP 请求，跟这里不
	// 共享锁。间隔取 claimWait 的 1/8，最多几十次查询。
	interval := b.claimWait / 8
	if interval <= 0 {
		interval = time.Millisecond
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			if b.HasLiveOwner() {
				return nil
			}
		case <-deadline.C:
			if b.HasLiveOwner() {
				return nil
			}
			return ErrNoOwner
		case <-ctx.Done():
			return ErrShuttingDown
		}
	}
}

// SetOpenTabForTest 替换「列出在线客户端 / 请它开页签」两个钩子，并可选地把
// 等待时长压短。返回恢复函数。只给测试用。
func (b *Broker) SetOpenTabForTest(clients func() []string, open func(string), wait time.Duration) func() {
	origClients, origOpen, origWait := b.onlineClients, b.requestOpenTab, b.claimWait
	if clients != nil {
		b.onlineClients = clients
	}
	if open != nil {
		b.requestOpenTab = open
	}
	if wait > 0 {
		b.claimWait = wait
	}
	return func() { b.onlineClients, b.requestOpenTab, b.claimWait = origClients, origOpen, origWait }
}

// Exec 执行一条浏览器命令，阻塞到有结果、超时或服务退出。
//
// 返回的 Result 里 OK=false 时 Error 就是给模型看的原因。
//
// 没人认领浏览器时**不直接报错**：只要有一台设备连着，就请它把页签打开并
// 等它认领（ensureOwner）。用户不用先去点一下那个页签——AI 一调工具，页签
// 自己就开了。连一台设备都没有才是真的没辙，那时才报 ErrNoOwner。
func (b *Broker) Exec(ctx context.Context, name string, args map[string]any) (Result, error) {
	if !b.HasLiveOwner() {
		if err := b.ensureOwner(ctx); err != nil {
			return Result{}, err
		}
	}
	owner := b.State()
	if owner == "" || !b.isOnline(owner) {
		return Result{}, ErrNoOwner
	}

	timeout := b.commandTimeout(name)

	b.mu.Lock()
	if b.closing {
		b.mu.Unlock()
		return Result{}, ErrShuttingDown
	}
	id := newID()
	p := &pending{
		command: Command{ID: id, Name: name, Args: args},
		decided: make(chan Result, 1),
		// 现在就写上目标设备：命令在排队或飞行期间那台设备的页面被关掉
		// （Release）时要能立刻认出这条命令已经没人执行了。
		clientID: owner,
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

	// 排队期间状态可能变了：主人换了、设备下线。
	ownerNow := b.State()
	if ownerNow == "" || ownerNow != owner || !b.isOnline(ownerNow) {
		return Result{}, ErrNoOwner
	}

	if !b.publish(ownerNow, p.command) {
		return Result{}, ErrNoOwner
	}
	slog.Info("browser: 等待客户端执行", "id", id, "name", name, "client_id", ownerNow)

	return b.awaitResult(ctx, id, p, timeout)
}

// commandTimeout 按命令类别取等待上限：导航要等整页加载完，动作很快。
func (b *Broker) commandTimeout(name string) time.Duration {
	switch name {
	case "navigate", "back", "reload":
		return b.navigateTimeout
	default:
		return b.actionTimeout
	}
}

// awaitResult 等客户端交回结果，超时或服务退出时把这条命令从等待表里摘掉。
func (b *Broker) awaitResult(ctx context.Context, id string, p *pending, timeout time.Duration) (Result, error) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case res := <-p.decided:
		if p.shutdown {
			return Result{}, ErrShuttingDown
		}
		if p.pageGone {
			return Result{}, ErrPageGone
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
