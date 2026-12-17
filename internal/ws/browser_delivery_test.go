package ws

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// 这些方法是浏览器页签功能加进来的：服务端要把一条命令只发给「认领了浏览器
// 的那台设备」，不能重放、不能在它掉线时假装送到；还要知道它在哪台机器上
// （决定 127.0.0.1 要不要先建端口映射）。

func TestManager_SendToClientEphemeral_UnknownClientIsFalse(t *testing.T) {
	m := newTestManager()
	if m.SendToClientEphemeral("nobody", ServerMessage{Type: MessageTypeEvent, Event: "browser_command"}) {
		t.Fatal("未知客户端必须返回 false")
	}
}

func TestManager_SendToClientEphemeral_DisconnectedIsFalse(t *testing.T) {
	m := newTestManager()
	var writeMu sync.Mutex
	m.Subscribe(nil, &writeMu, "dev-1", "")
	// 没有 StartWriter → conn/writeMu 不构成「连着」，按离线处理。
	if m.SendToClientEphemeral("dev-1", ServerMessage{Type: MessageTypeEvent, Event: "browser_command"}) {
		t.Fatal("没连着的客户端必须返回 false")
	}
}

// 在线客户端能收到定向命令，且不进断线重放缓冲（重放等于再点一次）。
func TestManager_SendToClientEphemeral_DeliversToConnected(t *testing.T) {
	m := newTestManager()

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		var wmu sync.Mutex
		if m.Subscribe(conn, &wmu, "browser-dev", "") == nil {
			return
		}
		m.StartWriter("browser-dev", conn, &wmu)
		defer m.StopWriter("browser-dev", conn)
		defer m.DisconnectClient("browser-dev")
		readClientMessages(m, conn, &wmu, "browser-dev")
		_ = conn.Close(websocket.StatusNormalClosure, "done")
	})
	server := httptest.NewServer(handler)
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+server.URL[4:], nil)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()
	time.Sleep(150 * time.Millisecond)

	if !m.IsClientConnected("browser-dev") {
		t.Fatal("连着的客户端必须判成在线")
	}
	if ids := m.ConnectedClientIDs(); len(ids) != 1 || ids[0] != "browser-dev" {
		t.Fatalf("应只列出在线的那个，得到 %v", ids)
	}
	if !m.SendToClientEphemeral("browser-dev", ServerMessage{
		Type: MessageTypeEvent, Event: "browser_command",
	}) {
		t.Fatal("在线客户端必须能收到定向命令")
	}

	readCtx, readCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer readCancel()
	_, data, readErr := conn.Read(readCtx)
	if readErr != nil {
		t.Fatalf("expected the command on the wire, got: %v", readErr)
	}
	if !strings.Contains(string(data), "browser_command") {
		t.Fatalf("expected browser_command frame, got: %s", data)
	}

	m.mu.Lock()
	sub := m.subscriptions["browser-dev"]
	m.mu.Unlock()
	if buffered := sub.GetBufferedEvents(); len(buffered) != 0 {
		t.Fatalf("定向命令不能进重放缓冲，得到 %d 条", len(buffered))
	}
}

func TestManager_IsClientConnected(t *testing.T) {
	m := newTestManager()
	var writeMu sync.Mutex
	m.Subscribe(nil, &writeMu, "dev-1", "")
	if m.IsClientConnected("dev-1") {
		t.Fatal("没有 socket 时不应判成在线")
	}
	if m.IsClientConnected("ghost") {
		t.Fatal("未知客户端不应判成在线")
	}
}

func TestManager_ConnectedClientIDs_EmptyWhenNoneConnected(t *testing.T) {
	m := newTestManager()
	var writeMu sync.Mutex
	m.Subscribe(nil, &writeMu, "offline", "")
	if ids := m.ConnectedClientIDs(); len(ids) != 0 {
		t.Fatalf("离线客户端不应列出，得到 %v", ids)
	}
}

func TestManager_ClientRemoteAddr(t *testing.T) {
	m := newTestManager()
	var writeMu sync.Mutex
	m.Subscribe(nil, &writeMu, "dev-1", "")
	if got := m.ClientRemoteAddr("dev-1"); got != "" {
		t.Fatalf("没记录过时必须是空串（未知，不是同机），得到 %q", got)
	}
	m.SetClientRemoteAddr("dev-1", "127.0.0.1:53702")
	if got := m.ClientRemoteAddr("dev-1"); got != "127.0.0.1:53702" {
		t.Fatalf("读到 %q", got)
	}
	// 未知客户端：不 panic、返回空。
	m.SetClientRemoteAddr("ghost", "127.0.0.1:1")
	if got := m.ClientRemoteAddr("ghost"); got != "" {
		t.Fatalf("未知客户端应返回空串，得到 %q", got)
	}
}

func TestSeedSubscriptionForTest(t *testing.T) {
	m := newTestManager()
	SeedSubscriptionForTest(m, "dev-9", "192.168.1.5:41000")
	if got := m.ClientRemoteAddr("dev-9"); got != "192.168.1.5:41000" {
		t.Fatalf("读到 %q", got)
	}
	// 已存在时只更新地址，不新建第二份订阅。
	SeedSubscriptionForTest(m, "dev-9", "192.168.1.6:41001")
	if got := m.ClientRemoteAddr("dev-9"); got != "192.168.1.6:41001" {
		t.Fatalf("读到 %q", got)
	}
	m.mu.Lock()
	n := len(m.subscriptions)
	m.mu.Unlock()
	if n != 1 {
		t.Fatalf("订阅表里应只有一条，得到 %d", n)
	}
	// 空参数是空操作。
	SeedSubscriptionForTest(nil, "x", "1.2.3.4:1")
	SeedSubscriptionForTest(m, "", "1.2.3.4:1")
}
