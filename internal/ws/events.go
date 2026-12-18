package ws

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"regexp"
	"sync"
	"time"

	"clawbench/internal/model"

	"github.com/coder/websocket"
)

// clientIDPattern validates client_id query parameter.
var clientIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// Chat stream callbacks — registered by the application at startup to break
// the import cycle between ws and service packages.
var (
	// OnSubscribe is called when a client subscribes to a session's streaming events.
	// It receives the Manager, clientID, and sessionID so it can emit cached state.
	OnSubscribe func(mgr *Manager, clientID, sessionID string)

	// OnCancelSession is called when a client sends a cancel message via WS.
	OnCancelSession func(sessionID string) bool

	// OnPermissionRespond is called when a client responds to a permission request via WS.
	// Returns an error if the permission was not found.
	OnPermissionRespond func(sessionID, toolCallID, optionID string, cancelled bool) error

	// OnClientDisconnected is called when a client's live WebSocket goes away
	// (tab closed, page reloaded, network dropped) — NOT on a reconnect that
	// merely replaced the connection of a still-running page.
	//
	// It exists for state the client declared over HTTP but that only holds
	// while its page is alive. The browser claim is the motivating case: it is
	// one POST /api/browser/claim when the Browser tab mounts, and the undo
	// (POST /api/browser/release) is fired from the panel's unmount — which a
	// page RELOAD never delivers, because the browser cancels in-flight
	// requests as the document goes away. The server then keeps a claim from a
	// page that no longer exists, skips "wake a client and open the tab", and
	// pushes the command into the void until it times out (60s, reported to the
	// model as "timed out waiting for the browser").
	//
	// Wiring it to the socket makes the claim's lifetime the page's lifetime,
	// which is what it always meant.
	OnClientDisconnected func(clientID string)
)

// EventsHandler handles the /api/ai/events/ws WebSocket endpoint.
// Auth is handled by middleware.Auth before this function is called.
// Query parameter "client_id" identifies the client device (fallback: "default").
func EventsHandler(w http.ResponseWriter, r *http.Request) {
	mgr := GetManager()
	if mgr == nil {
		http.Error(w, "events not initialized", http.StatusServiceUnavailable)
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		OriginPatterns: []string{
			"http://" + r.Host,
			"https://" + r.Host,
			"http://localhost:*",
			"https://localhost:*",
			"http://127.0.0.1:*",
			"https://127.0.0.1:*",
		},
	})
	if err != nil {
		slog.Error("ws: accept failed", "error", err)
		return
	}

	// Extract and validate client_id from query parameter
	clientID := r.URL.Query().Get("client_id")
	if clientID == "" || !clientIDPattern.MatchString(clientID) {
		clientID = "default"
	}

	// Extract user's locale preference for push notification i18n (ISS-129)
	locale := r.Header.Get("X-Locale")
	if locale == "" {
		if c, err := r.Cookie(model.ScopedCookieName("clawbench-locale")); err == nil {
			locale = c.Value
		}
	}

	var writeMu sync.Mutex
	sub := mgr.Subscribe(conn, &writeMu, clientID, locale)
	if sub == nil {
		// Subscription rejected (e.g. limit reached) — conn already closed by Subscribe
		return
	}
	// Remember where this device connected from. `browser_navigate` reads it to
	// tell 「browser tab and server are the same machine」 from 「the tab is on
	// another computer」 — the difference decides whether a 127.0.0.1 URL has to
	// be port-forwarded before it can be opened. Recorded after Subscribe (not
	// passed into it) so the signature and its test call sites stay as they are.
	mgr.SetClientRemoteAddr(clientID, r.RemoteAddr)
	defer func() {
		// Connection-replace race guard: when this client reconnected, Subscribe
		// replaced sub.conn with the NEW connection and closed this (old) one.
		// This handler's teardown can then run AFTER the new connection was
		// installed and its subscribe processed. Disconnecting or wiping the
		// StreamHub session subscriptions here would null the new connection's
		// sub.conn and drop its live stream events server-side — a silent
		// stall that only a fresh session subscribe can repair. So the
		// connection-level cleanup runs only while THIS conn is still the
		// subscription's current connection.
		if !mgr.DisconnectClientIfCurrent(clientID, conn) {
			slog.Debug("ws: skipping teardown — connection was replaced by a newer one", "client_id", clientID)
			// Still stop this (stale) connection's writer, if any. StopWriter's
			// own writerConn identity check makes this a safe no-op for the new
			// connection's writer.
			mgr.StopWriter(clientID, conn)
			return
		}
		// Guard: StreamHub may be nil if a test swapped the global manager
		// (or the manager was reset) while this handler was connected.
		if hub := mgr.StreamHub(); hub != nil {
			hub.UnsubscribeAll(clientID)
		}
		// The page that held this connection is gone, so anything it declared
		// over HTTP (the browser claim) is gone with it. Runs only here — i.e.
		// only when THIS connection was still the current one — so a reconnect
		// from a reloading page does not clear a claim the new page just made.
		if OnClientDisconnected != nil {
			OnClientDisconnected(clientID)
		}
		// Stop the async writer goroutine for this connection before returning.
		// Events arriving after this point are buffered for reconnect replay.
		// Pass conn so StopWriter only stops this connection's writer (an old
		// handler's deferred StopWriter must not kill a reconnected writer).
		mgr.StopWriter(clientID, conn)
	}()

	// Replay buffered events on reconnect.
	// The buffer was preserved across Subscribe (manager.go no longer clears
	// it), so events that arrived while this client was disconnected — or the
	// rolling tail sent just before a connection replace — are replayed here.
	// The frontend dedups by event ID, so replaying already-seen events is safe.
	// Each replayed message is tagged Replayed=true so the frontend can
	// distinguish caught-up history from live events — without this, a page
	// reload would re-pop stale completion popups/notifications for sessions
	// that finished while the page was reloading.
	buffered := sub.GetBufferedEvents()
	if len(buffered) > 0 {
		slog.Debug("ws: replaying buffered events", "count", len(buffered), "client_id", clientID)
		for _, msg := range buffered {
			msg.Replayed = true
			data, err := json.Marshal(msg)
			if err != nil {
				slog.Warn("ws: failed to marshal buffered event for replay", "error", err, "client_id", clientID)
				continue
			}
			writeMu.Lock()
			ctx2, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = conn.Write(ctx2, websocket.MessageText, data)
			cancel()
			writeMu.Unlock()
		}
	}
	// The replay buffer has been consumed — clear it and start a fresh buffer
	// window for this connection. This must happen AFTER GetBufferedEvents
	// returns (otherwise the replay above would be empty). Deliberately not
	// done inside Subscribe: that function runs before the replay.
	sub.mu.Lock()
	sub.eventBuffer = nil
	sub.bufferStart = time.Time{}
	sub.mu.Unlock()

	// Start the async writer goroutine that drains the send queue to the socket.
	// Chat events enqueued via broadcastToSubscription are written here instead
	// of synchronously on the producer's goroutine, so a slow client can no
	// longer stall the session event loop.
	mgr.StartWriter(clientID, conn, &writeMu)

	// Ping ticker
	pingTicker := time.NewTicker(30 * time.Second)
	defer pingTicker.Stop()

	// Ping goroutine
	go func() {
		for range pingTicker.C {
			pingData, _ := json.Marshal(ServerMessage{Type: "ping"})
			if err := writeMessage(&writeMu, conn, pingData); err != nil {
				// The connection is dead. Closing it makes the client's onclose
				// fire so it reconnects immediately. Previously this goroutine
				// returned silently, leaving a connection that no longer sends
				// pings — the client only noticed via its slow heartbeat,
				// causing the intermittent disconnect/reconnect cycle.
				slog.Warn("ws: ping write failed, closing connection", "error", err, "client_id", clientID)
				_ = conn.CloseNow()
				return
			}
		}
	}()

	// Read client messages (blocks until disconnect).
	// Use the request context so the connection is closed when the client
	// disconnects or the server shuts down. Add an idle timeout to prevent
	// dead connections from lingering indefinitely (no client messages for 10min).
	// 10min accommodates the client's maximum app-layer ping interval (300s)
	// with safety margin for network latency and Doze maintenance windows.
	readClientMessages(mgr, conn, &writeMu, clientID)

	_ = conn.Close(websocket.StatusNormalClosure, "handler exiting")
}

// readClientMessages reads messages from the WebSocket connection, resetting
// an idle timeout on each message. Extracted into a helper for clarity.
func readClientMessages(mgr *Manager, conn *websocket.Conn, writeMu *sync.Mutex, clientID string) {
	for {
		// Create a fresh idle-timeout context for each read attempt.
		// Each cancel is called explicitly — no deferred cancel needed since
		// the loop re-creates the context on every iteration and calls
		// the previous cancel before creating a new one.
		readCtx, readCancel := context.WithTimeout(context.Background(), 10*time.Minute)

		_, data, err := conn.Read(readCtx)
		if err != nil {
			readCancel()
			slog.Debug("ws: client disconnected", "error", err, "client_id", clientID)
			return
		}

		var msg ClientMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			readCancel()
			slog.Warn("ws: invalid client message", "error", err, "client_id", clientID)
			continue
		}

		readCancel()

		switch msg.Type {
		case "pong":
			// Connection alive
		case "ping":
			// Client-initiated liveness probe. The client sends this when it
			// returns to the foreground: a frozen Android page comes back with a
			// socket that still reads OPEN while the far end dropped it long
			// ago, and only a round trip can tell a quiet connection from a dead
			// one. Answering immediately lets the client keep a live socket
			// instead of tearing it down on every resume. The write goes through
			// writeMu so it cannot interleave with the async writer.
			pong, _ := json.Marshal(ServerMessage{Type: "pong"})
			if err := writeMessage(writeMu, conn, pong); err != nil {
				slog.Debug("ws: probe reply failed", "error", err, "client_id", clientID)
				return
			}
		case "subscribe":
			handleSubscribe(mgr, conn, writeMu, clientID, msg.SessionID)
		case "unsubscribe":
			mgr.StreamHub().Unsubscribe(clientID, msg.SessionID)
		case "cancel":
			handleCancelViaWS(msg.SessionID, clientID)
		case "permission_respond":
			handlePermissionRespondViaWS(msg, clientID)
		case "metrics_preference":
			// The interval is clamped inside SetClientMetricsPreference, so a
			// client cannot request an absurdly fast sampler. conn is passed for
			// the identity guard: a replaced connection must not write onto the
			// newer connection's subscription.
			if !mgr.SetClientMetricsPreference(clientID, conn, msg.MetricsEnabled, msg.MetricsIntervalMs) {
				slog.Debug("ws: ignored metrics_preference from a stale connection", "client_id", clientID)
			}
		default:
			slog.Warn("ws: unknown client message type", "type", msg.Type, "client_id", clientID)
		}
	}
}

// handleSubscribe processes a subscribe client message: adds the client as
// a subscriber to the session and invokes the OnSubscribe callback for ACP state re-emit.
func handleSubscribe(mgr *Manager, _ *websocket.Conn, _ *sync.Mutex, clientID, sessionID string) {
	if sessionID == "" {
		slog.Warn("ws: subscribe with empty session_id", "client_id", clientID)
		return
	}

	mgr.StreamHub().Subscribe(clientID, sessionID)

	// Invoke registered callback for ACP state re-emit + stream_start
	if OnSubscribe != nil {
		OnSubscribe(mgr, clientID, sessionID)
	}

	slog.Debug("ws: client subscribed to session", "client_id", clientID, "session_id", sessionID)
}

// handleCancelViaWS processes a cancel client message by invoking the registered callback.
func handleCancelViaWS(sessionID, clientID string) {
	if sessionID == "" {
		slog.Warn("ws: cancel with empty session_id", "client_id", clientID)
		return
	}
	if OnCancelSession != nil {
		OnCancelSession(sessionID)
	}
	slog.Info("ws: session cancelled via WS", "session_id", sessionID, "client_id", clientID)
}

// handlePermissionRespondViaWS processes a permission_respond client message.
func handlePermissionRespondViaWS(msg ClientMessage, clientID string) {
	sessionID := msg.SessionID
	toolCallID := msg.ToolCallID
	if sessionID == "" || toolCallID == "" {
		slog.Warn("ws: permission_respond with missing fields", "client_id", clientID, "session_id", sessionID, "tool_call_id", toolCallID)
		return
	}

	if OnPermissionRespond != nil {
		if err := OnPermissionRespond(sessionID, toolCallID, msg.OptionID, msg.Cancelled); err != nil {
			slog.Warn("ws: permission_respond failed", "error", err, "client_id", clientID, "session_id", sessionID, "tool_call_id", toolCallID)
			return
		}
	}

	slog.Info("ws: permission responded via WS", "session_id", sessionID, "tool_call_id", toolCallID, "client_id", clientID)
}
