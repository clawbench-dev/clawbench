// Package lanscanbroker 是「客户端代扫」的服务端中转：服务端自己扫不到客户端
// 那边的网段（手机在内网、服务端在公网），所以「扫客户端所在网段」要推一条 WS
// 事件给一台在线客户端，等它扫完用鉴权过的 HTTP 接口把结果交回来。形状与
// internal/plugin/browser 完全一致。
//
// 单独成包是为了依赖方向：它要引 internal/ws（进而拖进 ai / i18n / yaml /
// 图片解码器），而这些只有服务端用得上。扫描本身的实现在父包
// internal/lanscan，桥接器（cmd/bridge）只引那一个。
package lanscanbroker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"clawbench/internal/lanscan"
	"clawbench/internal/ws"
)

// 客户端代扫：服务端自己扫不到客户端那边的网段（手机在内网、服务端在公网），
// 所以「扫客户端所在网段」由服务端推一条 WS 事件给一台在线客户端，等它扫完
// 用鉴权过的 HTTP 接口把结果交回来。形状与 internal/plugin/browser 一致。
//
// 与浏览器那套的差别只有两点：
//   - 不需要「认领」：扫一次是只读动作，谁来执行都一样，挑一台在线客户端就行；
//   - 不串行：两次扫描互不影响，可以同时在飞。

// EventScanCommand 是推给客户端的 WS 事件名。前端按这个名字实现，不要改。
const EventScanCommand = "lan_scan_command"

// ClientTimeout 是「等客户端扫完并交回结果」的上限。
//
// 客户端侧的扫描本身最多 15 秒（TotalBudget），这里给一倍余量：手机在
// 后台、网络抖动、结果回传都要时间。到点就报超时，不留悬着的等待。
const ClientTimeout = 30 * time.Second

// 交给模型/界面的错误值。每一句都要说清「现在是什么状态、下一步做什么」，
// 不能只给一句「失败」——模型拿不到原因就只能瞎重试。
//
// 这里的文本是英文（与包内其它 error 一样，本身不直接展示）；界面文案由
// handler 按错误值映射到 i18n 键（LanScanNoClient / LanScanTimeout /
// LanScanShuttingDown / LanScanInProgress），随请求语言走。
var (
	// ErrNoClient 一台在线的客户端都没有（或者只有安卓后台通知那种连接）。
	ErrNoClient = errors.New("no client is connected")
	// ErrTimeout 等客户端交回结果超时。扫描是只读动作，重试无害，所以可以直接
	// 让调用方再试一次。
	ErrTimeout = errors.New("timed out waiting for the client to finish scanning")
	// ErrShuttingDown 服务端正在退出。
	ErrShuttingDown = errors.New("the server is shutting down; the action was cancelled")
	// ErrCanceled 请求方自己取消了这次扫描（浏览器离开页面、HTTP 客户端断开）。
	// 与服务端退出是两回事，不能混报成「服务端正在退出」。
	ErrCanceled = errors.New("the scan request was cancelled")
	// ErrUnknownID 结果交回来时这次扫描已经不在等待中（超时、已交回、重启）。
	ErrUnknownID = errors.New("unknown or expired scan request")
)

// Command 是推给客户端的一次扫描请求。字段名是前后端约定。
type Command struct {
	ID   string `json:"id"`
	CIDR string `json:"cidr"`
}

// ClientResult 是客户端交回的扫描结果。
type ClientResult struct {
	ID     string          `json:"id"`
	OK     bool            `json:"ok"`
	Result *lanscan.Result `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

type pendingScan struct {
	decided  chan ClientResult
	shutdown bool
}

// Broker 管「哪些扫描在等客户端交回结果」。
type Broker struct {
	mu      sync.Mutex
	pending map[string]*pendingScan
	closing bool
	timeout time.Duration

	// 下面三个钩子字段化是为了让测试不打真 WS。
	publish       func(clientID string, ev Command) bool
	onlineClients func() []string
	isOnline      func(clientID string) bool
}

// NewBroker 创建通道。
func NewBroker() *Broker {
	return &Broker{
		pending:       map[string]*pendingScan{},
		timeout:       ClientTimeout,
		publish:       defaultPublish,
		onlineClients: defaultOnlineClients,
		isOnline:      defaultIsOnline,
	}
}

// backgroundClientPrefix 是安卓后台通知连接（BackgroundService 的原生 WS，
// client_id 形如 native-bg-4e16b045）的前缀。
//
// 那条连接只收会话 / 任务通知，不认识 lan_scan_command。把它当「在线客户端」
// 去派活，等于把请求发给空气：用户那边什么都不发生，服务端白等满 30 秒。
// 与 internal/plugin/browser 的同名常量同一条理由。
const backgroundClientPrefix = "native-bg-"

// capableClients 从在线客户端里挑出能接扫描事件的。
func capableClients(ids []string) []string {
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

func defaultIsOnline(clientID string) bool {
	mgr := ws.GetManager()
	if mgr == nil || clientID == "" {
		return false
	}
	return mgr.IsClientConnected(clientID)
}

func defaultPublish(clientID string, ev Command) bool {
	mgr := ws.GetManager()
	if mgr == nil || clientID == "" {
		return false
	}
	// 不缓冲：一条扫描命令断线重连后被重放，用户会莫名其妙多扫一次内网。
	// SendToClientEphemeral 是「定向、不缓冲、不因队列满而断连」的那条路。
	return mgr.SendToClientEphemeral(clientID, ws.ServerMessage{
		Type:  ws.MessageTypeEvent,
		Event: EventScanCommand,
		Data:  ev,
	})
}

// newScanID 生成一次扫描请求的 id（16 字节随机）。
// 随机而不是自增：超时后客户端仍可能把结果交回来，那个 id 必须再也对不上
// 任何等待中的条目（自增 id 在重启后会撞上）。
func newScanID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		// 熵源坏掉时宁可返回一个固定串也不要 panic：最坏是两条请求撞 id，
		// 表现是其中一条的结果丢失（会超时），不是安全问题。
		return "lanscan-0"
	}
	return hex.EncodeToString(b)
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

// SetHooksForTest 替换在线判定与推送，并可选地缩短等待时长。只给测试用。
func (b *Broker) SetHooksForTest(
	onlineClients func() []string,
	isOnline func(string) bool,
	publish func(string, Command) bool,
	timeout time.Duration,
) func() {
	origClients, origOnline, origPublish, origTimeout := b.onlineClients, b.isOnline, b.publish, b.timeout
	if onlineClients != nil {
		b.onlineClients = onlineClients
	}
	if isOnline != nil {
		b.isOnline = isOnline
	}
	if publish != nil {
		b.publish = publish
	}
	if timeout > 0 {
		b.mu.Lock()
		b.timeout = timeout
		b.mu.Unlock()
	}
	return func() {
		b.onlineClients, b.isOnline, b.publish = origClients, origOnline, origPublish
		b.mu.Lock()
		b.timeout = origTimeout
		b.mu.Unlock()
	}
}

// Request 请一台在线客户端扫 cidr，阻塞到它交回结果、超时或服务退出。
func (b *Broker) Request(ctx context.Context, cidr string) (lanscan.Result, error) {
	clients := capableClients(b.onlineClients())
	if len(clients) == 0 {
		return lanscan.Result{}, ErrNoClient
	}

	b.mu.Lock()
	if b.closing {
		b.mu.Unlock()
		return lanscan.Result{}, ErrShuttingDown
	}
	id := newScanID()
	p := &pendingScan{decided: make(chan ClientResult, 1)}
	b.pending[id] = p
	timeout := b.timeout
	b.mu.Unlock()

	defer b.take(id)

	// 一台一台试：第一台送不到（刚掉线）就换下一台，全都送不到才报没人。
	sent := false
	for _, clientID := range clients {
		if !b.isOnline(clientID) {
			continue
		}
		if b.publish(clientID, Command{ID: id, CIDR: cidr}) {
			slog.Info("lanscan: waiting for client scan", "id", id, "cidr", cidr, "client_id", clientID)
			sent = true
			break
		}
	}
	if !sent {
		return lanscan.Result{}, ErrNoClient
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case res := <-p.decided:
		if p.shutdown {
			return lanscan.Result{}, ErrShuttingDown
		}
		if !res.OK {
			msg := res.Error
			if msg == "" {
				msg = "the client could not complete the scan"
			}
			return lanscan.Result{}, errors.New(msg)
		}
		if res.Result == nil {
			return lanscan.Result{}, errors.New("the client returned an empty scan result")
		}
		return *res.Result, nil
	case <-timer.C:
		return lanscan.Result{}, ErrTimeout
	case <-ctx.Done():
		// Only the broker shutting down is ErrShuttingDown; a caller whose own
		// request was cancelled (browser navigated away, HTTP client closed) is
		// not a server shutdown and must not be reported as one.
		b.mu.Lock()
		closing := b.closing
		b.mu.Unlock()
		if closing {
			return lanscan.Result{}, ErrShuttingDown
		}
		return lanscan.Result{}, fmt.Errorf("%w: %w", ErrCanceled, ctx.Err())
	}
}

// Resolve 交回一次扫描的结果。调用方必须已经通过登录鉴权（见 handler）。
//
// 摘除与取指针在同一把锁里完成：两个并发回答只有一个能摘到，第二次回答
// 得到 ErrUnknownID。
func (b *Broker) Resolve(res ClientResult) error {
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

// take 从等待表里摘掉一条请求（不存在时是空操作）。
func (b *Broker) take(id string) {
	b.mu.Lock()
	delete(b.pending, id)
	b.mu.Unlock()
}

// Pending 报告当前等待中的请求数（测试与诊断用）。
func (b *Broker) Pending() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.pending)
}

// Close 让所有等待中的调用立即返回「服务端正在退出」。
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
		if !ok {
			continue
		}
		p.shutdown = true
		select {
		case p.decided <- ClientResult{ID: id, OK: false, Error: ErrShuttingDown.Error()}:
		default:
		}
	}
}
