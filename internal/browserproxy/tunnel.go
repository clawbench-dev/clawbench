// Package browserproxy 是「浏览器服务端模式」的服务端那一半：给一台已登录的
// 原生客户端开一条 TCP 出口，让它的浏览器页签（<webview>）的网络请求从服务端
// 发出。
//
// 为什么单独一个包：internal/deviceaccess 的 stream_* 帧有一条硬约束——设备
// 不能指定目标（目标由服务端存的端口映射决定，见 deviceaccess/stream.go 的
// 「No raw host:port from a caller ever reaches the device」）。浏览器隧道正好
// 相反：客户端指定 host:port，服务端去拨。所以这里用单独一组 browser_tunnel_*
// 帧，语义与 stream_* 分开，不放松原有约束。
//
// 走的是同一条设备 WS 通道（/api/connections/device/ws），鉴权沿用登录会话
// Cookie + local_id（只认原生客户端，独立桥接器不能开）。
//
// 设计见 docs/plans/2027-01-02-browser-server-mode-design.md。
package browserproxy

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"time"
)

// 隧道帧的类型名（与桌面端 desktop/src/main/browserProxy.ts 约定，不要改）。
const (
	FrameOpen   = "browser_tunnel_open"
	FrameReady  = "browser_tunnel_ready"
	FrameData   = "browser_tunnel_data"
	FrameClose  = "browser_tunnel_close"
	FrameCredit = "browser_tunnel_credit"
)

// Frame 是一条隧道帧。方向：
//
//	browser_tunnel_open   device → server  {tunnel_id, host, port}
//	browser_tunnel_ready  server → device  {tunnel_id, ok, error}
//	browser_tunnel_data   both directions  {tunnel_id, data}   (base64)
//	browser_tunnel_close  both directions  {tunnel_id}
//	browser_tunnel_credit both directions  {tunnel_id, bytes}
type Frame struct {
	Type     string `json:"type"`
	TunnelID string `json:"tunnel_id"`
	Host     string `json:"host,omitempty"`
	Port     int    `json:"port,omitempty"`
	Data     []byte `json:"data,omitempty"`
	Bytes    int    `json:"bytes,omitempty"`
	OK       bool   `json:"ok"`
	Error    string `json:"error,omitempty"`
}

// creditInitial 是每个方向一开始的发送额度（字节），与 deviceaccess 的
// stream_credit 同一套做法：发完了就等对方回一条 credit，不会无限缓冲。
const creditInitial = 256 * 1024

// maxTunnelsPerDevice / maxTunnelsTotal 是并发隧道的上限。浏览器一个页面常
// 同时开十几条连接（HTTP/1.1 每域名 6 条 + 其它资源），给足余量。
const (
	maxTunnelsPerDevice = 128
	maxTunnelsTotal     = 1024
)

// dialTimeout 是服务端拨目标的上限。
const dialTimeout = 10 * time.Second

// ErrLimit 表示并发隧道数到顶了。
var ErrLimit = errors.New("too many browser tunnels")

// tunnel 是一条已建立（或正在建立）的隧道。
type tunnel struct {
	id       string
	deviceID string
	// owner 是创建这条隧道的那次设备连接的唯一键：设备重连后新连接建的
	// 隧道不能被旧连接的清理顺手关掉（同 deviceID 两条连接会重叠）。
	owner string
	send  func(Frame) bool

	mu         sync.Mutex
	conn       net.Conn
	sendCredit int // 服务端还能给设备发多少字节
	closed     bool

	fromDevice chan []byte
	done       chan struct{}
	closeOnce  sync.Once
	creditWake chan struct{}
}

func (t *tunnel) finish() {
	t.closeOnce.Do(func() {
		close(t.done)
	})
	t.mu.Lock()
	conn := t.conn
	t.closed = true
	t.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

// Hub 是进程内的隧道表。一个进程一份（Default()）。
type Hub struct {
	mu      sync.Mutex
	tunnels map[string]*tunnel
}

// NewHub 创建一张空的隧道表。
func NewHub() *Hub {
	return &Hub{tunnels: map[string]*tunnel{}}
}

var defaultHub = NewHub()

// Default 返回进程级的 Hub。
func Default() *Hub { return defaultHub }

// SetDefaultForTest 替换进程级的 Hub 并返回恢复函数（只给测试用）。
func SetDefaultForTest(h *Hub) func() {
	orig := defaultHub
	defaultHub = h
	return func() { defaultHub = orig }
}

func (h *Hub) countLocked() int { return len(h.tunnels) }

func (h *Hub) perDeviceLocked(deviceID string) int {
	n := 0
	for _, t := range h.tunnels {
		if t.deviceID == deviceID {
			n++
		}
	}
	return n
}

// Open 处理设备发来的 browser_tunnel_open：登记隧道，然后在一个 goroutine 里
// 拨目标并开始搬运字节。它立刻返回——WS 的读循环不能被一次拨号卡住。
//
// send 是把一条帧写回那台设备的函数（由设备 WS 处理器提供，与命令帧共用写锁）。
func (h *Hub) Open(deviceID, owner, tunnelID, host string, port int, send func(Frame) bool) {
	if tunnelID == "" || host == "" || port <= 0 || port > 65535 || send == nil {
		if send != nil {
			send(Frame{Type: FrameReady, TunnelID: tunnelID, OK: false, Error: "invalid tunnel request"})
		}
		return
	}
	h.mu.Lock()
	if h.countLocked() >= maxTunnelsTotal || h.perDeviceLocked(deviceID) >= maxTunnelsPerDevice {
		h.mu.Unlock()
		send(Frame{Type: FrameReady, TunnelID: tunnelID, OK: false, Error: ErrLimit.Error()})
		return
	}
	if _, exists := h.tunnels[tunnelID]; exists {
		h.mu.Unlock()
		send(Frame{Type: FrameReady, TunnelID: tunnelID, OK: false, Error: "duplicate tunnel id"})
		return
	}
	t := &tunnel{
		id:         tunnelID,
		deviceID:   deviceID,
		owner:      owner,
		send:       send,
		sendCredit: creditInitial,
		fromDevice: make(chan []byte, 32),
		done:       make(chan struct{}),
		creditWake: make(chan struct{}, 1),
	}
	h.tunnels[tunnelID] = t
	h.mu.Unlock()

	go h.dial(t, host, port)
}

func (h *Hub) dial(t *tunnel, host string, port int) {
	ctx, cancel := context.WithTimeout(context.Background(), dialTimeout)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		slog.Info("browserproxy: dial failed", "device_id", t.deviceID, "host", host, "port", port, "err", err.Error())
		h.remove(t.id)
		t.finish()
		t.send(Frame{Type: FrameReady, TunnelID: t.id, OK: false, Error: err.Error()})
		return
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		_ = conn.Close()
		// 拨号期间隧道被关了（队列溢出 / 设备断开）：dial 没跑 pump，摘表要在这里做，
		// 否则这条隧道永久留在表里占住并发上限。
		h.remove(t.id)
		return
	}
	t.conn = conn
	t.mu.Unlock()
	if !t.send(Frame{Type: FrameReady, TunnelID: t.id, OK: true}) {
		h.remove(t.id)
		t.finish()
		return
	}
	h.pump(t)
}

// pump 双向搬运字节，直到任一侧结束。
func (h *Hub) pump(t *tunnel) {
	defer h.remove(t.id)
	defer t.finish()

	// 设备 → 目标：从 fromDevice 队列里取块写进 conn。
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case chunk := <-t.fromDevice:
				t.mu.Lock()
				conn := t.conn
				t.mu.Unlock()
				if conn == nil {
					return
				}
				if _, err := conn.Write(chunk); err != nil {
					t.finish()
					return
				}
				// 消费掉了，把额度还给设备。
				t.send(Frame{Type: FrameCredit, TunnelID: t.id, Bytes: len(chunk)})
			case <-t.done:
				return
			}
		}
	}()

	// 目标 → 设备：读一块发一块，受额度约束（额度用完就等 credit 帧）。
	buf := make([]byte, 32*1024)
	for {
		t.mu.Lock()
		conn := t.conn
		t.mu.Unlock()
		if conn == nil {
			break
		}
		n, err := conn.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			if !h.sendToDevice(t, chunk) {
				break
			}
		}
		if err != nil {
			break
		}
	}
	t.finish()
	_ = t.send(Frame{Type: FrameClose, TunnelID: t.id})
	wg.Wait()
}

// sendToDevice 在额度内把一块字节发给设备；额度不够就等对方回 credit。
func (h *Hub) sendToDevice(t *tunnel, chunk []byte) bool {
	for {
		t.mu.Lock()
		if t.closed {
			t.mu.Unlock()
			return false
		}
		if t.sendCredit >= len(chunk) {
			t.sendCredit -= len(chunk)
			t.mu.Unlock()
			return t.send(Frame{Type: FrameData, TunnelID: t.id, Data: chunk})
		}
		t.mu.Unlock()
		select {
		case <-t.creditWake:
		case <-t.done:
			return false
		case <-time.After(30 * time.Second):
			return false
		}
	}
}

// Deliver 把设备发来的一块数据交给隧道（写进目标的连接）。绝不阻塞 WS 读循环：
// 队列满了就把这条隧道结束掉（与 deviceaccess 的 stream.deliver 同一条理由）。
func (h *Hub) Deliver(deviceID, tunnelID string, data []byte) {
	t := h.get(tunnelID)
	if t == nil || t.deviceID != deviceID {
		return
	}
	if len(data) == 0 {
		return
	}
	select {
	case t.fromDevice <- data:
	case <-t.done:
	default:
		h.remove(t.id)
		t.finish()
	}
}

// ApplyCredit 把设备归还的额度记上并唤醒等待的发送方。
func (h *Hub) ApplyCredit(deviceID, tunnelID string, bytes int) {
	if bytes <= 0 {
		return
	}
	t := h.get(tunnelID)
	if t == nil || t.deviceID != deviceID {
		return
	}
	t.mu.Lock()
	t.sendCredit += bytes
	t.mu.Unlock()
	select {
	case t.creditWake <- struct{}{}:
	default:
	}
}

// CloseFromDevice 处理设备发来的 browser_tunnel_close。
func (h *Hub) CloseFromDevice(deviceID, tunnelID string) {
	t := h.get(tunnelID)
	if t == nil || t.deviceID != deviceID {
		return
	}
	h.remove(tunnelID)
	t.finish()
}

// CloseOwner 关掉某一次设备连接建的全部隧道（那条连接断开时调）。
//
// 按连接键而不是 deviceID：设备重连时新连接可能已经建了自己的隧道，旧连接
// 退出的清理不能把它们一起关掉。
func (h *Hub) CloseOwner(owner string) {
	h.mu.Lock()
	var gone []*tunnel
	for id, t := range h.tunnels {
		if t.owner == owner {
			delete(h.tunnels, id)
			gone = append(gone, t)
		}
	}
	h.mu.Unlock()
	for _, t := range gone {
		t.finish()
	}
}

// Close 关掉全部隧道（服务退出时调）。
func (h *Hub) Close() {
	h.mu.Lock()
	all := h.tunnels
	h.tunnels = map[string]*tunnel{}
	h.mu.Unlock()
	for _, t := range all {
		t.finish()
	}
}

// Active 报告当前活着的隧道数（测试与诊断用）。
func (h *Hub) Active() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.tunnels)
}

func (h *Hub) get(id string) *tunnel {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.tunnels[id]
}

func (h *Hub) remove(id string) {
	h.mu.Lock()
	delete(h.tunnels, id)
	h.mu.Unlock()
}
