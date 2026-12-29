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
	waitWriterStarted(t, m, "browser-dev")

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
