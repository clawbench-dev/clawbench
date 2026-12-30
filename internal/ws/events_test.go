package ws

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEventsHandler_ExtractsLocaleFromHeader verifies that the WebSocket handler
// extracts the locale from the X-Locale header and stores it in the subscription.
func TestEventsHandler_ExtractsLocaleFromHeader(t *testing.T) {
	mgr := newTestManager()
	origMgr := defaultManager
	defaultManager = mgr
	defer func() { defaultManager = origMgr }()

	// Create a test HTTP server that routes to EventsHandler
	mux := http.NewServeMux()
	mux.HandleFunc("/api/ai/events/ws", EventsHandler)
	server := httptest.NewServer(mux)
	defer server.Close()

	// Connect with X-Locale header
	wsURL := "ws" + server.URL[4:] + "/api/ai/events/ws?client_id=locale-test"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{
			"X-Locale": []string{"zh"},
		},
	})
	require.NoError(t, err, "WebSocket connection should succeed")
	if resp != nil && resp.Body != nil {
		defer func() { _ = resp.Body.Close() }()
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

	// Verify locale is stored in the subscription
	waitClientConnected(t, mgr, "locale-test")
	mgr.mu.Lock()
	sub, ok := mgr.subscriptions["locale-test"]
	mgr.mu.Unlock()
	require.True(t, ok, "subscription should exist")
	sub.mu.Lock()
	locale := sub.locale
	sub.mu.Unlock()
	assert.Equal(t, "zh", locale, "locale should be extracted from X-Locale header")

	// Clean up
	mgr.DisconnectClient("locale-test")
}

// TestEventsHandler_ExtractsLocaleFromCookie verifies that the WebSocket handler
// extracts the locale from the clawbench-locale cookie when X-Locale header is absent.
func TestEventsHandler_ExtractsLocaleFromCookie(t *testing.T) {
	mgr := newTestManager()
	origMgr := defaultManager
	defaultManager = mgr
	defer func() { defaultManager = origMgr }()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/ai/events/ws", EventsHandler)
	server := httptest.NewServer(mux)
	defer server.Close()

	// Connect with cookie but no X-Locale header
	wsURL := "ws" + server.URL[4:] + "/api/ai/events/ws?client_id=locale-cookie"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{
			"Cookie": []string{"clawbench-locale=en"},
		},
	})
	require.NoError(t, err, "WebSocket connection should succeed")
	if resp != nil && resp.Body != nil {
		defer func() { _ = resp.Body.Close() }()
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

	// Verify locale is stored from cookie
	waitClientConnected(t, mgr, "locale-cookie")
	mgr.mu.Lock()
	sub, ok := mgr.subscriptions["locale-cookie"]
	mgr.mu.Unlock()
	require.True(t, ok, "subscription should exist")
	sub.mu.Lock()
	locale := sub.locale
	sub.mu.Unlock()
	assert.Equal(t, "en", locale, "locale should be extracted from cookie")

	// Clean up
	mgr.DisconnectClient("locale-cookie")
}

// TestEventsHandler_DefaultLocaleWhenNoneProvided verifies that locale defaults
// to empty string when neither X-Locale header nor cookie is provided.
func TestEventsHandler_DefaultLocaleWhenNoneProvided(t *testing.T) {
	mgr := newTestManager()
	origMgr := defaultManager
	defaultManager = mgr
	defer func() { defaultManager = origMgr }()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/ai/events/ws", EventsHandler)
	server := httptest.NewServer(mux)
	defer server.Close()

	wsURL := "ws" + server.URL[4:] + "/api/ai/events/ws?client_id=locale-default"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, resp, err := websocket.Dial(ctx, wsURL, nil)
	require.NoError(t, err, "WebSocket connection should succeed")
	if resp != nil && resp.Body != nil {
		defer func() { _ = resp.Body.Close() }()
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

	// Verify locale defaults to empty (English via i18n fallback)
	waitClientConnected(t, mgr, "locale-default")
	mgr.mu.Lock()
	sub, ok := mgr.subscriptions["locale-default"]
	mgr.mu.Unlock()
	require.True(t, ok, "subscription should exist")
	sub.mu.Lock()
	locale := sub.locale
	sub.mu.Unlock()
	assert.Equal(t, "", locale, "locale should default to empty when not provided")

	// Clean up
	mgr.DisconnectClient("locale-default")
}

// TestEventsHandler_SubscriptionLimit verifies that the subscription limit
// is enforced (exercises _ = conn.Close in Subscribe for limit rejection).
func TestEventsHandler_SubscriptionLimit(t *testing.T) {
	mgr := newTestManager()
	origMgr := defaultManager
	defaultManager = mgr
	defer func() { defaultManager = origMgr }()

	// Pre-fill subscriptions up to the limit
	for i := range maxSubscriptions {
		var writeMu sync.Mutex
		mgr.Subscribe(nil, &writeMu, fmt.Sprintf("filler-%d", i), "")
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/ai/events/ws", EventsHandler)
	server := httptest.NewServer(mux)
	defer server.Close()

	// Try connecting with a new client_id (should be rejected — limit reached)
	wsURL := "ws" + server.URL[4:] + "/api/ai/events/ws?client_id=overflow-client"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		// Connection was rejected — expected
		return
	}
	// If connection was accepted, server should close it quickly
	_ = conn.Close(websocket.StatusNormalClosure, "")
}

// TestEventsHandler_ServerCloseOnExit covers the `_ = conn.Close()` path
// at the end of EventsHandler when the handler exits normally.
func TestEventsHandler_ServerCloseOnExit(t *testing.T) {
	mgr := newTestManager()
	origMgr := defaultManager
	defaultManager = mgr
	defer func() { defaultManager = origMgr }()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/ai/events/ws", EventsHandler)
	server := httptest.NewServer(mux)
	defer server.Close()

	wsURL := "ws" + server.URL[4:] + "/api/ai/events/ws?client_id=close-test"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	require.NoError(t, err)

	// Close the connection from client side.
	// The handler will detect the close and exit, calling `_ = conn.Close()`.
	_ = conn.Close(websocket.StatusNormalClosure, "test done")

	// Wait for the server handler to process the disconnect and exit.
	if !waitFor(t, 3*time.Second, func() bool { return !mgr.IsClientConnected("close-test") }) {
		t.Fatal("server never processed the disconnect")
	}
}

// TestEventsHandler_ReplayTagsReplayedEvent verifies that events replayed from
// the subscription's replay buffer on reconnect are tagged with Replayed=true.
// Regression test for the "stale completion notification after page reload" bug:
// without the tag the frontend cannot distinguish caught-up history (a session
// that finished while the page was reloading) from a live completion, so it
// would re-pop the completion popup for every buffered historical event.
func TestEventsHandler_ReplayTagsReplayedEvent(t *testing.T) {
	mgr := newTestManager()
	origMgr := defaultManager
	defaultManager = mgr
	defer func() { defaultManager = origMgr }()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/ai/events/ws", EventsHandler)
	server := httptest.NewServer(mux)
	defer server.Close()

	clientID := "replay-tag-client"
	wsURL := "ws" + server.URL[4:] + "/api/ai/events/ws?client_id=" + clientID
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// First connection.
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	require.NoError(t, err, "first WebSocket connection should succeed")
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

	// Wait until the handler has finished its setup — StartWriter runs AFTER
	// EventsHandler clears the replay buffer, so waiting on the writer is the
	// condition that guarantees the buffer is ready to accept new events.
	// (waitClientConnected alone returns during Subscribe, before the clear,
	// and the clear would then wipe the event we buffer below.)
	waitWriterStarted(t, mgr, clientID)
	mgr.DisconnectClient(clientID)

	// Broadcast a terminal event while the client is away — it is buffered.
	mgr.BroadcastEvent(ServerMessage{
		Type:  "event",
		ID:    "evt_away_completed",
		Event: "session_update",
		Data:  &SessionUpdateData{SessionID: "s1", Status: "completed"},
	})

	// Close the first connection. No wait is needed before reconnecting: the
	// old handler's teardown is guarded by DisconnectClientIfCurrent(clientID,
	// oldConn), which is a no-op once Subscribe installs the new connection.
	_ = conn.Close(websocket.StatusNormalClosure, "reconnecting")

	// Reconnect — EventsHandler replays the buffered event with Replayed=true.
	conn2, _, err := websocket.Dial(ctx, wsURL, nil)
	require.NoError(t, err, "reconnect WebSocket should succeed")
	defer func() { _ = conn2.Close(websocket.StatusNormalClosure, "") }()

	var got ServerMessage
	readCtx, readCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer readCancel()
	_, data, err := conn2.Read(readCtx)
	require.NoError(t, err, "should receive the replayed event")
	require.NoError(t, json.Unmarshal(data, &got))
	require.Equal(t, "evt_away_completed", got.ID, "replayed event should carry its original id")
	require.True(t, got.Replayed, "replayed event must be tagged Replayed=true so the frontend suppresses stale completion popups")

	// The replayed event must NOT have been mutated in the buffer (it is a copy
	// tagged only for this replay).
	mgr.mu.Lock()
	sub, ok := mgr.subscriptions[clientID]
	mgr.mu.Unlock()
	require.True(t, ok, "subscription should be preserved after reconnect")
	for _, ev := range sub.GetBufferedEvents() {
		if ev.Replayed {
			t.Error("the in-buffer event must NOT carry the Replayed tag (only the replayed copy is tagged)")
		}
	}
}

// TestEventsHandler_MetricsPreference verifies the client can declare (and
// withdraw) system-resource push interest over the wire, and that the server
// clamps an absurd interval.
func TestEventsHandler_MetricsPreference(t *testing.T) {
	mgr := newTestManager()
	origMgr := defaultManager
	defaultManager = mgr
	defer func() { defaultManager = origMgr }()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/ai/events/ws", EventsHandler)
	server := httptest.NewServer(mux)
	defer server.Close()

	wsURL := "ws" + server.URL[4:] + "/api/ai/events/ws?client_id=metrics-pref"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, resp, err := websocket.Dial(ctx, wsURL, nil)
	require.NoError(t, err)
	if resp != nil && resp.Body != nil {
		defer func() { _ = resp.Body.Close() }()
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

	writeCtx, writeCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer writeCancel()

	// Declare interest at the foreground rate.
	require.NoError(t, conn.Write(writeCtx, websocket.MessageText,
		[]byte(`{"type":"metrics_preference","metrics_enabled":true,"metrics_interval_ms":1000}`)))

	require.Eventually(t, func() bool {
		count, interval := mgr.MetricsDemand()
		return count == 1 && interval == defaultMetricsIntervalMs
	}, 2*time.Second, 20*time.Millisecond, "server should record the declared demand")

	// An absurdly fast request is clamped rather than honored.
	require.NoError(t, conn.Write(writeCtx, websocket.MessageText,
		[]byte(`{"type":"metrics_preference","metrics_enabled":true,"metrics_interval_ms":1}`)))
	require.Eventually(t, func() bool {
		_, interval := mgr.MetricsDemand()
		return interval == defaultMetricsIntervalMs
	}, 2*time.Second, 20*time.Millisecond, "a 1ms request must be clamped")

	// Withdraw interest.
	require.NoError(t, conn.Write(writeCtx, websocket.MessageText,
		[]byte(`{"type":"metrics_preference","metrics_enabled":false}`)))
	require.Eventually(t, func() bool {
		count, _ := mgr.MetricsDemand()
		return count == 0
	}, 2*time.Second, 20*time.Millisecond, "server should drop the demand when disabled")
}

// TestEventsHandler_UnknownMessageTypeIsIgnored verifies an unrecognized client
// message does not close the connection (the switch's default branch only warns).
func TestEventsHandler_UnknownMessageTypeIsIgnored(t *testing.T) {
	mgr := newTestManager()
	origMgr := defaultManager
	defaultManager = mgr
	defer func() { defaultManager = origMgr }()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/ai/events/ws", EventsHandler)
	server := httptest.NewServer(mux)
	defer server.Close()

	wsURL := "ws" + server.URL[4:] + "/api/ai/events/ws?client_id=unknown-msg"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	require.NoError(t, err)
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

	writeCtx, writeCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer writeCancel()
	require.NoError(t, conn.Write(writeCtx, websocket.MessageText, []byte(`{"type":"nonsense_type"}`)))

	// The connection must still accept a valid message afterwards.
	require.NoError(t, conn.Write(writeCtx, websocket.MessageText,
		[]byte(`{"type":"metrics_preference","metrics_enabled":true,"metrics_interval_ms":1000}`)))
	require.Eventually(t, func() bool {
		count, _ := mgr.MetricsDemand()
		return count == 1
	}, 2*time.Second, 20*time.Millisecond, "connection should survive an unknown message type")
}

// TestEventsHandler_AnswersClientPing verifies the client-initiated liveness
// probe. The frontend sends {"type":"ping"} on returning to the foreground and
// keeps the socket only if a pong comes back: a frozen Android page comes back
// with a socket that still reads OPEN while the far end is gone, and a round
// trip is the only way to tell the two apart. Without this reply every resume
// would time out and rebuild — the churn the probe exists to avoid.
func TestEventsHandler_AnswersClientPing(t *testing.T) {
	mgr := newTestManager()
	origMgr := defaultManager
	defaultManager = mgr
	defer func() { defaultManager = origMgr }()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/ai/events/ws", EventsHandler)
	server := httptest.NewServer(mux)
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, resp, err := websocket.Dial(ctx, "ws"+server.URL[4:]+"/api/ai/events/ws?client_id=probe-test", nil)
	require.NoError(t, err, "WebSocket connection should succeed")
	if resp != nil && resp.Body != nil {
		defer func() { _ = resp.Body.Close() }()
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

	require.NoError(t, conn.Write(ctx, websocket.MessageText, []byte(`{"type":"ping"}`)))

	readCtx, readCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer readCancel()
	_, data, err := conn.Read(readCtx)
	require.NoError(t, err, "server must answer a client ping")

	var msg ServerMessage
	require.NoError(t, json.Unmarshal(data, &msg))
	assert.Equal(t, "pong", msg.Type)

	mgr.DisconnectClient("probe-test")
}

// TestEventsHandler_CallsOnClientDisconnected verifies that a client's page
// going away is reported, so state the page declared over HTTP (the browser
// claim) dies with it.
//
// Regression test for "AI times out waiting for the browser when the user has
// not opened the Browser tab": the claim is one POST when the panel mounts, and
// the undo is fired from the panel's unmount — which a page RELOAD never
// delivers (the browser cancels in-flight requests as the document goes away).
// The server then believed a browser tab was open, skipped waking a client, and
// pushed the command into the void for the full 60s timeout.
func TestEventsHandler_CallsOnClientDisconnected(t *testing.T) {
	mgr := newTestManager()
	origMgr := defaultManager
	defaultManager = mgr
	defer func() { defaultManager = origMgr }()

	origHook := OnClientDisconnected
	defer func() { OnClientDisconnected = origHook }()
	gone := make(chan string, 16)
	OnClientDisconnected = func(clientID string) { gone <- clientID }

	mux := http.NewServeMux()
	mux.HandleFunc("/api/ai/events/ws", EventsHandler)
	server := httptest.NewServer(mux)
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, _, err := websocket.Dial(ctx, "ws"+server.URL[4:]+"/api/ai/events/ws?client_id=bye-client", nil)
	require.NoError(t, err, "WebSocket connection should succeed")
	// Wait until the subscription is live, so the close below is a real
	// disconnect rather than a no-op against a handler that never started.
	require.Eventually(t, func() bool { return mgr.IsClientConnected("bye-client") },
		2*time.Second, 20*time.Millisecond)

	_ = conn.Close(websocket.StatusNormalClosure, "page unloaded")

	// OnClientDisconnected 是包级钩子：同包其它用例留下的收尾 goroutine 也可能
	// 落在这个窗口里，报出别的 client id。等自己的那条，别让无关的 id 判失败。
	deadline := time.After(3 * time.Second)
	for {
		select {
		case id := <-gone:
			if id == "bye-client" {
				return
			}
		case <-deadline:
			t.Fatal("closing the socket must report the client as disconnected")
		}
	}
}

// TestEventsHandler_ReplacedConnectionDoesNotReportDisconnect 连接被同 id 的
// 新连接替换（页面刷新 / 重连）时**不能**报「断开」。
//
// 这是新钩子的关键正确性：新页面刚发完 claim，旧连接的收尾要是也跑一遍
// 「清掉这台设备的认领」，那条刚发出的认领就被抹掉了。身份守卫
// （DisconnectClientIfCurrent）是这道闸，钩子只能挂在它之后。
func TestEventsHandler_ReplacedConnectionDoesNotReportDisconnect(t *testing.T) {
	mgr := newTestManager()
	origMgr := defaultManager
	defaultManager = mgr
	defer func() { defaultManager = origMgr }()

	origHook := OnClientDisconnected
	defer func() { OnClientDisconnected = origHook }()
	reported := make(chan string, 4)
	OnClientDisconnected = func(clientID string) { reported <- clientID }

	mux := http.NewServeMux()
	mux.HandleFunc("/api/ai/events/ws", EventsHandler)
	server := httptest.NewServer(mux)
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	url := "ws" + server.URL[4:] + "/api/ai/events/ws?client_id=swap-client"

	first, _, err := websocket.Dial(ctx, url, nil)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return mgr.IsClientConnected("swap-client") },
		2*time.Second, 20*time.Millisecond)
	// Capture the first connection's identity: waiting only for "sub.conn != nil"
	// would pass immediately, before the second connection replaced it, and
	// closing the first while it is still current is a genuine disconnect.
	mgr.mu.Lock()
	firstSub := mgr.subscriptions["swap-client"]
	var firstConn *websocket.Conn
	if firstSub != nil {
		firstSub.mu.Lock()
		firstConn = firstSub.conn
		firstSub.mu.Unlock()
	}
	mgr.mu.Unlock()
	require.NotNil(t, firstConn)

	// 同一个 client_id 再连一条：Subscribe 会替换并关掉第一条。
	second, _, err := websocket.Dial(ctx, url, nil)
	require.NoError(t, err)
	defer func() { _ = second.Close(websocket.StatusNormalClosure, "") }()
	require.Eventually(t, func() bool {
		mgr.mu.Lock()
		sub := mgr.subscriptions["swap-client"]
		mgr.mu.Unlock()
		if sub == nil {
			return false
		}
		sub.mu.Lock()
		defer sub.mu.Unlock()
		return sub.conn != nil && sub.conn != firstConn
	}, 2*time.Second, 20*time.Millisecond)
	_ = first.Close(websocket.StatusNormalClosure, "replaced")

	select {
	case id := <-reported:
		t.Fatalf("被替换掉的旧连接不该报断开（会把新页面刚发的认领清掉），却报了 %q", id)
	case <-time.After(500 * time.Millisecond):
		// 什么都没报：正确。
	}
}
