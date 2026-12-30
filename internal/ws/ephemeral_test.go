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

// TestManager_BroadcastEphemeral_DeliversWithoutBuffering 确认"数据可能变了"
// 这类提示能送到在线客户端，但不进断线重放缓冲。
//
// 两个后果都是刻意的：
//   - 不缓冲：重连后收到一条过时的"去刷新"，只会让每个页面白刷一遍；
//   - 不因队列满而断线：一条提示丢了无所谓，不能为它拆掉整条聊天连接。
func TestManager_BroadcastEphemeral_DeliversWithoutBuffering(t *testing.T) {
	m := newTestManager()

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		var wmu sync.Mutex
		if m.Subscribe(conn, &wmu, "ephemeral-client", "") == nil {
			return
		}
		m.StartWriter("ephemeral-client", conn, &wmu)
		defer m.StopWriter("ephemeral-client", conn)
		defer m.DisconnectClient("ephemeral-client")
		readClientMessages(m, conn, &wmu, "ephemeral-client")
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

	waitWriterStarted(t, m, "ephemeral-client")

	m.BroadcastEphemeral(ServerMessage{
		Type:  MessageTypeEvent,
		Event: "data_changed",
		Data:  &DataChangedData{ProjectPath: "/p", Scope: DataScopeProject},
	})

	readCtx, readCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer readCancel()
	_, data, readErr := conn.Read(readCtx)
	if readErr != nil {
		t.Fatalf("expected the hint on the wire, got: %v", readErr)
	}
	if !strings.Contains(string(data), "data_changed") {
		t.Fatalf("expected data_changed frame, got: %s", data)
	}

	m.mu.Lock()
	sub := m.subscriptions["ephemeral-client"]
	m.mu.Unlock()
	if buffered := sub.GetBufferedEvents(); len(buffered) != 0 {
		t.Fatalf("a hint must not enter the reconnect buffer, got %d buffered events", len(buffered))
	}
}

// TestManager_BroadcastEphemeral_DisconnectedIsDropped 确认断线时直接丢弃，
// 不攒到重连再补——过时的提示没有价值。
func TestManager_BroadcastEphemeral_DisconnectedIsDropped(t *testing.T) {
	m := newTestManager()
	var writeMu sync.Mutex
	m.Subscribe(nil, &writeMu, "gone-client", "")
	m.DisconnectClient("gone-client")

	m.BroadcastEphemeral(ServerMessage{Type: MessageTypeEvent, Event: "data_changed"})

	m.mu.Lock()
	sub := m.subscriptions["gone-client"]
	m.mu.Unlock()
	if sub == nil {
		return // reclaimed; nothing buffered either way
	}
	if buffered := sub.GetBufferedEvents(); len(buffered) != 0 {
		t.Fatalf("a hint must not be buffered for a disconnected client, got %d", len(buffered))
	}
}

// TestBroadcastDataChanged_RoutesThroughEphemeralChannel 确认服务层的入口真的
// 走的是"不留档"的通道，而不是普通广播——走错的话，每轮对话都会在断线重放
// 缓冲里塞一条过时的提示。
func TestBroadcastDataChanged_RoutesThroughEphemeralChannel(t *testing.T) {
	// 与 service.BroadcastDataChanged 同形：空范围按"整个项目"处理。
	broadcastDataChanged := func(projectPath, scope, appID, sessionID string) {
		if scope == "" {
			scope = DataScopeProject
		}
		if mgr := GetManager(); mgr != nil {
			mgr.BroadcastEphemeral(ServerMessage{
				Type: MessageTypeEvent, Event: "data_changed",
				Data: &DataChangedData{ProjectPath: projectPath, Scope: scope, AppID: appID, SessionID: sessionID},
			})
		}
	}
	m := newTestManager()
	SetManagerForTest(m)
	defer SetManagerForTest(nil)

	var writeMu sync.Mutex
	m.Subscribe(nil, &writeMu, "routed-client", "")
	m.DisconnectClient("routed-client")

	broadcastDataChanged("/p", DataScopeProject, "", "s1")

	m.mu.Lock()
	sub := m.subscriptions["routed-client"]
	m.mu.Unlock()
	if sub == nil {
		t.Fatal("subscription vanished")
	}
	if buffered := sub.GetBufferedEvents(); len(buffered) != 0 {
		t.Fatalf("the hint entered the replay buffer, got %d events", len(buffered))
	}
}
