// Package browser 是「客户端内嵌浏览器」功能的服务端那一半。
//
// 浏览器本身跑在用户的桌面客户端里（左栏的「浏览器」页签，一个 Electron
// <webview>）；这个包只做中转，一共三件事：
//
//   - 认领：谁开着浏览器页签（多台设备可以同时开着，互不接管）；
//   - 转发：把 AI 的工具调用变成一条 WS 命令推给选中的那台设备，等它把结果交回来；
//   - 交回：把客户端交回的结果（文字快照 / 截图）交还给 MCP 工具。
//
// 形状与 internal/confirm（危险动作确认）和 internal/secretrequest（缺凭证
// 申请）完全一样：服务端推一条 WS 事件、客户端用一个鉴权过的 HTTP 接口回答。
// 这两处踩过的坑（超时、重复回答、离线直接拒）这里照抄。
package browser

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"clawbench/internal/browserproxy"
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
	// EventCommand 是一条要执行的浏览器命令（定向发给选中的那台设备）。
	EventCommand = "browser_command"
	// EventOpenTab 让一个连着 WS 的客户端把浏览器页签打开（并认领它）。
	//
	// AI 调浏览器工具时页签没开，不再直接报「没有客户端打开浏览器页签」：
	// 只要目标那台设备连着，就请它把页签打开——用户能看着 AI 动手，命令也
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
	// ErrNoClientSelected 有多台设备在线、这次会话还没选定用哪一台。
	//
	// 绝不替模型猜一台：猜错就是在用户看不见的另一台设备上点按钮（可能
	// 是另一台电脑上已登录的银行页面）。错误文本里带着可用设备清单。
	ErrNoClientSelected = errors.New("有多个在线的客户端，但这次会话还没选定用哪一台。请先用 browser_use_client 选一台，或者问用户要哪一台")
	// ErrTargetOffline 选中的那台设备不在线了。
	//
	// 不自动换台：换到另一台设备上执行，AI 以为自己在原来的页面里，手里的
	// ref 编号全对不上，还可能点错东西。由模型决定重选。
	ErrTargetOffline = errors.New("选中的客户端不在线了")
	// ErrUnknownClient browser_use_client 给的编号 / 名字对不上任何在线设备。
	ErrUnknownClient = errors.New("没有这台客户端")
	// ErrTabNotOpened 已经请那台设备打开浏览器页签，但它没有打开。
	ErrTabNotOpened = errors.New("已经请这台客户端打开浏览器页签，但它没有打开")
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

// ClientInfo 是「可用的一台设备」。
//
// ID 是短编号（client_id 前 8 位）：模型靠它指代一台设备，也显示在
// browser_clients 的清单里。ClientID 是完整 id（前端用它判断「是不是我」）。
//
// Mode 是这台设备浏览器的网络模式："client"（请求从设备发出）或 "server"
// （经 WS 隧道从服务端发出）。空串表示老壳没报过，按客户端模式算。
type ClientInfo struct {
	ClientID string `json:"client_id"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	Platform string `json:"platform,omitempty"`
	// TabOpen 表示这台设备此刻开着浏览器页签（认领过）。
	TabOpen bool   `json:"tab_open"`
	Mode    string `json:"mode,omitempty"`
}

// 浏览器网络模式的取值（ClientInfo.Mode / set_mode 命令的 mode 参数）。
const (
	ModeClient = "client"
	ModeServer = "server"
)

// clientMeta 是一台设备自报的名字与平台。
//
// 认领时带上。认领撤掉后仍然保留：设备在线但页签没开时，列表里仍然叫得
// 出它的名字（不然清单里会变成一串短 id，用户挑不了）。条目按设备数增长，
// 一台设备一条，一个进程里就这么几条。
type clientMeta struct {
	label    string
	platform string
	mode     string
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

// lane 是一台设备的串行通道：同一台设备同一时刻只放一条命令在飞，后来的
// 排队。不同设备各走各的通道，互不阻塞。
type lane struct {
	inFlight string
	turn     chan struct{}
}

// Broker 管着「谁开着浏览器」「这次会话选了哪一台」和「哪些命令在等结果」。
//
// 一个进程一份（Default()）。命令**按设备**串行：同一台设备同一时刻只放
// 一条在飞，后来的排队——两个会话同时点同一个页面时，并发执行的结果谁也
// 说不清是哪一步造成的。两台设备之间互不阻塞。
type Broker struct {
	mu sync.Mutex
	// claims 是「此刻开着浏览器页签的设备」。多台设备可以同时在里面，谁也
	// 不接管谁。
	claims map[string]bool
	// meta 是每台设备自报的名字与平台（见 clientMeta）。
	meta map[string]clientMeta
	// selected 是「这次会话选中的那台设备」（会话 id → client_id）。
	// 只记在内存里：服务重启后清空，模型重新选一次即可。
	selected map[string]string
	// lastSelected 是全局最近一次选中的设备。没有会话 id 的调用（外部 CLI
	// 没带会话头）退回用它。
	lastSelected string
	pending      map[string]*pending
	// lanes 是每台设备的串行通道。
	lanes   map[string]*lane
	closing bool
	// actionTimeout / navigateTimeout 是两类命令的等待上限。字段化是为了
	// 让测试把它压到毫秒级（见 SetTimeoutsForTest），而不是真的等 30 秒。
	actionTimeout   time.Duration
	navigateTimeout time.Duration
	// publish 把一条命令推给指定客户端，返回是否送到了（客户端在线）。
	publish func(clientID string, ev Command) bool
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
		claims:          map[string]bool{},
		meta:            map[string]clientMeta{},
		selected:        map[string]string{},
		pending:         map[string]*pending{},
		lanes:           map[string]*lane{},
		actionTimeout:   ActionTimeout,
		navigateTimeout: NavigateTimeout,
		publish:         defaultPublish,
		isOnline:        defaultIsOnline,
		onlineClients:   defaultOnlineClients,
		requestOpenTab:  defaultRequestOpenTab,
		claimWait:       ClaimWait,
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

// shortID 是给模型看的设备短编号（client_id 前 8 位）。
func shortID(clientID string) string {
	if len(clientID) <= 8 {
		return clientID
	}
	return clientID[:8]
}

// Claim 认领浏览器（这台设备打开了浏览器页签）。
//
// 多台设备可以同时认领，谁也不接管谁；同一台设备重复认领（页签重开、页面
// 刷新）是幂等的，只是把名字与平台刷新一遍。
//
// label / platform 是这台设备自报的显示名与平台（主机名 / 手机型号 + 桌面端 /
// 安卓）。两个都可以为空：老壳不报时用短 id 兜底，列表里仍分得清。
func (b *Broker) Claim(clientID, label, platform string, mode ...string) {
	if clientID == "" {
		return
	}
	m := ""
	if len(mode) > 0 {
		m = normalizeMode(mode[0])
	}
	b.mu.Lock()
	b.claims[clientID] = true
	prev := b.meta[clientID]
	next := clientMeta{label: strings.TrimSpace(label), platform: strings.TrimSpace(platform), mode: m}
	// 认领时没报模式（老壳）就保留上一次记下的，别把它冲成空串。
	if m == "" {
		next.mode = prev.mode
	}
	b.meta[clientID] = next
	b.mu.Unlock()
	slog.Info("browser: 认领", "client_id", clientID, "label", label, "platform", platform, "mode", m)
}

// normalizeMode 只认 client / server 两个值，其余返回空串。
func normalizeMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case ModeClient:
		return ModeClient
	case ModeServer:
		return ModeServer
	}
	return ""
}

// SetMode 记下这台设备浏览器的网络模式（界面上切换开关 / AI 的 set_mode 命令
// 执行成功后调）。只影响清单里显示的那一列与自动切换的判断，不推送任何东西。
func (b *Broker) SetMode(clientID, mode string) {
	m := normalizeMode(mode)
	if clientID == "" || m == "" {
		return
	}
	b.mu.Lock()
	meta := b.meta[clientID]
	meta.mode = m
	b.meta[clientID] = meta
	b.mu.Unlock()
	slog.Info("browser: 模式", "client_id", clientID, "mode", m)
}

// Release 放弃认领（页签关掉 / 页面卸载 / 那台设备断线）。
//
// 只清掉自己那条认领：别的设备还在名单里，跟这台设备无关。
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
	delete(b.claims, clientID)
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

// Clients 列出此刻可用（在线、能跑浏览器）的设备，按 client_id 排序。
//
// 名单是「连着 WS 的设备」与「认领过浏览器页签的设备」的并集（后者再按
// 在线过滤一遍）：认领过的设备一定在线（socket 一断 Release 就清掉），但
// 并集让「在线判定」和「认领」在测试里可以各给各的，也不会因为一次认领
// 还没登记在线而漏掉一台。
//
// 页签没开的设备也在里面（TabOpen=false）：它们能被选中，选中后服务端会请
// 它把页签打开。撞名的设备在这里补上短编号（见 dedupeNames）。
func (b *Broker) Clients() []ClientInfo {
	seen := map[string]bool{}
	ids := make([]string, 0, 8)
	for _, id := range browserCapableClients(b.onlineClients()) {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}

	// 认领名单、页签状态、名字快照一次取齐（isOnline 走 ws manager 的锁，
	// 不能持有 b.mu 去调它：锁序反了会和 Release 路径互相等）。
	b.mu.Lock()
	claimed := make([]string, 0, len(b.claims))
	for id := range b.claims {
		claimed = append(claimed, id)
	}
	meta := make(map[string]clientMeta, len(b.meta))
	for id, m := range b.meta {
		meta[id] = m
	}
	tabOpen := make(map[string]bool, len(b.claims))
	for id := range b.claims {
		tabOpen[id] = true
	}
	b.mu.Unlock()

	for _, id := range claimed {
		if seen[id] || strings.HasPrefix(id, backgroundClientPrefix) {
			continue
		}
		if b.isOnline(id) {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	out := make([]ClientInfo, 0, len(ids))
	for _, id := range ids {
		m := meta[id]
		name := strings.TrimSpace(m.label)
		if name == "" {
			name = shortID(id)
		}
		out = append(out, ClientInfo{
			ClientID: id,
			ID:       shortID(id),
			Name:     name,
			Platform: m.platform,
			TabOpen:  tabOpen[id],
			Mode:     m.mode,
		})
	}
	dedupeNames(out)
	return out
}

// dedupeNames 给撞名的设备补短编号。
//
// 同一台电脑开两个浏览器窗口、或者两台同型号手机，自报的名字一模一样，
// 列表里分不出谁是谁——模型照着名字选就会选错。
func dedupeNames(clients []ClientInfo) {
	count := make(map[string]int, len(clients))
	for _, c := range clients {
		count[c.Name]++
	}
	for i := range clients {
		if count[clients[i].Name] > 1 {
			clients[i].Name = clients[i].Name + " (" + clients[i].ID + ")"
		}
	}
}

// formatClients 把可用设备排成给模型看的一段文字。
//
// browser_clients 的输出、以及「没选设备 / 选中的设备离线」的报错都用它：
// 模型看到报错的那一刻就该知道现在有哪些设备，不必再多调一次工具。
func formatClients(clients []ClientInfo, selectedID string) string {
	if len(clients) == 0 {
		return "（没有在线的客户端）"
	}
	lines := make([]string, 0, len(clients)+1)
	lines = append(lines, fmt.Sprintf("可用客户端 (%d)：", len(clients)))
	for _, c := range clients {
		tab := "页签未开"
		if c.TabOpen {
			tab = "页签已开"
		}
		plat := c.Platform
		if plat == "" {
			plat = "未知平台"
		}
		mark := ""
		if selectedID != "" && c.ClientID == selectedID {
			mark = "  ← 本次会话选中的"
		}
		mode := "客户端模式"
		if c.Mode == ModeServer {
			mode = "服务端模式"
		}
		lines = append(lines, fmt.Sprintf("  %s  %s  %s  %s  %s%s", c.ID, c.Name, plat, tab, mode, mark))
	}
	return strings.Join(lines, "\n")
}

// findClient 按短编号、完整 client_id 或名字找一台在线设备。
func findClient(clients []ClientInfo, ref string) (ClientInfo, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ClientInfo{}, false
	}
	for _, c := range clients {
		if c.ClientID == ref || c.ID == ref || strings.EqualFold(c.Name, ref) {
			return c, true
		}
	}
	return ClientInfo{}, false
}

// knownClient 报告 ref 是不是一台我们见过的设备的完整 id（此刻可能离线）。
//
// 用来把「这台设备离线了」与「根本没有这台设备」分开说：前者要告诉模型
// 「它离线了，现在可用的是 A、B」，后者是参数写错了。
func (b *Broker) knownClient(ref string) bool {
	if ref == "" {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.meta[ref]; ok {
		return true
	}
	_, claimed := b.claims[ref]
	return claimed
}

// Selected 返回这次会话选中的设备（没有就退回全局最近一次选中的）。
func (b *Broker) Selected(sessionID string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if sessionID != "" {
		if id := b.selected[sessionID]; id != "" {
			return id
		}
	}
	return b.lastSelected
}

// Select 把这次会话的目标定为某台设备（browser_use_client）。
//
// ref 认短编号、完整 client_id 和名字。设备必须在线：写死一个不存在的 id
// 直接报错，并列出此刻有哪些设备。
func (b *Broker) Select(sessionID, ref string) (ClientInfo, error) {
	clients := b.Clients()
	target, ok := findClient(clients, ref)
	if !ok {
		if b.knownClient(ref) {
			return ClientInfo{}, fmt.Errorf("%w：%s\n%s", ErrTargetOffline, ref, formatClients(clients, ""))
		}
		return ClientInfo{}, fmt.Errorf("%w：%q\n%s", ErrUnknownClient, ref, formatClients(clients, ""))
	}
	b.mu.Lock()
	if sessionID == "" {
		b.lastSelected = target.ClientID
	} else {
		b.selected[sessionID] = target.ClientID
		b.lastSelected = target.ClientID
	}
	b.mu.Unlock()
	return target, nil
}

// resolveTarget 决定这条命令发给哪台设备。
//
// 顺序（每一条都写在 docs/plans/2026-12-21-browser-multi-client-design.md）：
//  1. 调用方显式给的 client_id（临时覆盖，不改会话选中）；
//  2. 这次会话选中的那台；
//  3. 只有一台在线设备时就是它（只有一台还问用户是在打扰人）；
//  4. 其余一律不猜：报 ErrNoClientSelected 并列出设备清单。
//
// 选中的那台离线了报 ErrTargetOffline，**不自动换台**。
func (b *Broker) resolveTarget(sessionID, explicit string) (ClientInfo, error) {
	clients := b.Clients()
	if explicit != "" {
		c, ok := findClient(clients, explicit)
		if !ok {
			if b.knownClient(explicit) {
				return ClientInfo{}, fmt.Errorf("%w：%s\n%s", ErrTargetOffline, explicit, formatClients(clients, ""))
			}
			return ClientInfo{}, fmt.Errorf("%w：%q\n%s", ErrUnknownClient, explicit, formatClients(clients, ""))
		}
		return c, nil
	}
	if sel := b.Selected(sessionID); sel != "" {
		for _, c := range clients {
			if c.ClientID == sel {
				return c, nil
			}
		}
		return ClientInfo{}, fmt.Errorf("%w：%s\n%s", ErrTargetOffline, b.nameOf(sel), formatClients(clients, sel))
	}
	switch len(clients) {
	case 0:
		return ClientInfo{}, ErrNoOwner
	case 1:
		return clients[0], nil
	default:
		return ClientInfo{}, fmt.Errorf("%w\n%s", ErrNoClientSelected, formatClients(clients, ""))
	}
}

// nameOf 取一台设备的显示名（没报过名字就用短编号）。
func (b *Broker) nameOf(clientID string) string {
	b.mu.Lock()
	m := b.meta[clientID]
	b.mu.Unlock()
	if name := strings.TrimSpace(m.label); name != "" {
		return name
	}
	return shortID(clientID)
}

// tabOpen 报告这台设备此刻是否开着浏览器页签。
func (b *Broker) tabOpen(clientID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.claims[clientID]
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
// 目标那台设备没开着页签时**不直接报错**：只要它连着，就请它把页签打开并
// 等它认领（askOpenTab）。用户不用先去点一下那个页签——AI 一调工具，页签
// 自己就开了。连一台设备都没有才是真的没辙，那时才报 ErrNoOwner。
func (b *Broker) Exec(ctx context.Context, sessionID, clientID, name string, args map[string]any) (Result, error) {
	target, err := b.resolveTarget(sessionID, clientID)
	if err != nil {
		return Result{}, err
	}
	if !target.TabOpen {
		if oerr := b.askOpenTab(ctx, target); oerr != nil {
			return Result{}, oerr
		}
	}

	note, err := b.maybeSwitchToServerMode(ctx, sessionID, target, name, args)
	if err != nil {
		return Result{}, err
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
		clientID: target.ClientID,
	}
	b.pending[id] = p
	b.mu.Unlock()

	// 等这台设备前面的命令做完（按设备串行）。放在登记之后：即使这里被
	// 取消，下面的 finish 也会把它摘掉，不留一个没人等的条目。
	if werr := b.waitTurn(ctx, target.ClientID, id); werr != nil {
		b.finish(target.ClientID, id)
		return Result{}, werr
	}
	defer b.finish(target.ClientID, id)

	// 排队期间状态可能变了：设备下线、页签被关掉。
	if !b.isOnline(target.ClientID) {
		return Result{}, fmt.Errorf("%w：%s", ErrTargetOffline, target.Name)
	}
	if !b.tabOpen(target.ClientID) {
		return Result{}, fmt.Errorf("%w：%s", ErrTabNotOpened, target.Name)
	}
	if !b.publish(target.ClientID, p.command) {
		return Result{}, fmt.Errorf("%w：%s", ErrTargetOffline, target.Name)
	}
	slog.Info("browser: 等待客户端执行", "id", id, "name", name, "client_id", target.ClientID)

	res, err := b.awaitResult(ctx, id, p, timeout)
	if err != nil {
		if note != "" {
			// 同理不包装 err：note 是给模型的上下文提示，包装后会被哨兵文案吞掉。
			return Result{}, fmt.Errorf("%s%v", note, err) //nolint:errorlint // 同上，刻意不包装以免哨兵文案覆盖 note
		}
		return Result{}, err
	}
	if name == "set_mode" {
		if m, _ := args["mode"].(string); normalizeMode(m) != "" {
			b.SetMode(target.ClientID, m)
		}
	}
	if note != "" {
		res.Text = note + res.Text
	}
	return res, nil
}

// maybeSwitchToServerMode 自动切服务端模式：导航到回环 / 内网地址、而目标那台
// 此刻是客户端模式时，先把它切到服务端模式再导航（否则 127.0.0.1 指的是用户
// 自己的机器，多半打不开）。别的命令、公网地址都不动用户的模式。
//
// 这一步必须在拿这台设备的串行通道之前做：Exec 自己会占住那条通道，在里面
// 再调一次 Exec 会等自己。返回的 note 是成功后附在结果前面的提示。
func (b *Broker) maybeSwitchToServerMode(ctx context.Context, sessionID string, target ClientInfo, name string, args map[string]any) (string, error) {
	if name != "navigate" {
		return "", nil
	}
	url, _ := args["url"].(string)
	if !browserproxy.IsServerSideAddress(url) || target.Mode == ModeServer {
		return "", nil
	}
	// 传 target.ClientID（已经解析好的那台），不再走一遍 resolveTarget：
	// 两次解析之间新连进来一台设备会让「只有一台在线」的兜底换目标。
	if _, serr := b.Exec(ctx, sessionID, target.ClientID, "set_mode", map[string]any{"mode": ModeServer}); serr != nil {
		// 用 %v 而不是 %w：writeExecError 的 errors.Is 会先命中
		// ErrTimeout / ErrNoOwner 等哨兵，把「切模式失败」这句上下文
		// 换成一句笼统的本地化文案，模型就看不出是哪一步出的错。
		return "", fmt.Errorf("已尝试切换到服务端模式（%s 是服务端那台机器的地址），但切换失败：%v", url, serr) //nolint:errorlint // 刻意不包装：%w 会让 writeExecError 命中哨兵，丢掉这句上下文
	}
	return "（已自动切换到服务端模式：该地址从服务端发出，页面已刷新）\n", nil
}

// askOpenTab 请目标那台设备打开浏览器页签，并等它认领（最多 claimWait）。
//
// 只请这一台：请多台会让用户所有设备的页签都弹出来。已经有人开着页签时
// 根本不会走到这里（Exec 只在目标没开页签时调它）。
func (b *Broker) askOpenTab(ctx context.Context, c ClientInfo) error {
	if !b.isOnline(c.ClientID) {
		return fmt.Errorf("%w：%s", ErrTargetOffline, c.Name)
	}
	b.requestOpenTab(c.ClientID)
	slog.Info("browser: 请客户端打开浏览器页签", "client_id", c.ClientID, "name", c.Name)

	deadline := time.NewTimer(b.claimWait)
	defer deadline.Stop()
	// 轮询比「认领时发通知」简单，也不会漏掉：认领是 HTTP 请求，跟这里
	// 不共享锁。间隔取 claimWait 的 1/8，最多几十次查询。
	interval := b.claimWait / 8
	if interval <= 0 {
		interval = time.Millisecond
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-tick.C:
			if b.tabOpen(c.ClientID) {
				return nil
			}
		case <-deadline.C:
			if b.tabOpen(c.ClientID) {
				return nil
			}
			return fmt.Errorf("%w：%s", ErrTabNotOpened, c.Name)
		case <-ctx.Done():
			return ErrShuttingDown
		}
	}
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

// lane 取一台设备的串行通道（调用方必须持有 b.mu）。
func (b *Broker) lane(clientID string) *lane {
	l, ok := b.lanes[clientID]
	if !ok {
		l = &lane{turn: make(chan struct{})}
		b.lanes[clientID] = l
	}
	return l
}

// waitTurn 等这台设备前面的命令做完。串行靠「谁在飞」的字段 + 一个通知
// 通道：每次 finish 都会关闭并换一个新的通知通道，被唤醒的人重新看 inFlight。
func (b *Broker) waitTurn(ctx context.Context, clientID, id string) error {
	for {
		b.mu.Lock()
		l := b.lane(clientID)
		if l.inFlight == "" || l.inFlight == id {
			l.inFlight = id
			b.mu.Unlock()
			return nil
		}
		ch := l.turn
		b.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return ErrShuttingDown
		}
	}
}

// finish 放掉这台设备的「谁在飞」并唤醒排队的人。
func (b *Broker) finish(clientID, id string) {
	b.take(id)
	b.mu.Lock()
	l := b.lane(clientID)
	if l.inFlight == id {
		l.inFlight = ""
	}
	ch := l.turn
	l.turn = make(chan struct{})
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
	chs := make([]chan struct{}, 0, len(b.lanes))
	for _, l := range b.lanes {
		l.inFlight = ""
		chs = append(chs, l.turn)
		l.turn = make(chan struct{})
	}
	b.mu.Unlock()
	for _, ch := range chs {
		close(ch)
	}
}
