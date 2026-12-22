//nolint:goconst // JSON response field names are domain strings, not config constants
package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"clawbench/internal/deviceaccess"

	"github.com/coder/websocket"
)

// ServeConnectionStream is the caller-facing data plane: an authenticated
// WebSocket that opens a bidirectional byte stream THROUGH one registered
// device to one service registered on that device.
//
// Request: GET /api/connections/stream?device_id=…&service_id=…
//
// The caller must be logged in (this route is behind the normal auth) and the
// service must belong to the given device AND the active project — the same
// check /api/connections/test does. Nothing here accepts a host:port: the
// endpoint dialed is the service's registered one, and only that device dials
// it.
//
// After the handshake the socket is plain bytes in both directions:
//   - the client sends binary frames → forwarded to the device → its dialed
//     socket;
//   - the device's bytes arrive as binary frames on the client side.
//
// A close on either side closes the whole stream (no half-close: the target
// is a TCP socket the device dialed, and a half-closed interactive session is
// not something the device can express over this channel yet).
func ServeConnectionStream(w http.ResponseWriter, r *http.Request) { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	projectID, ok := connectionProjectID(w, r)
	if !ok {
		return
	}
	deviceID := r.URL.Query().Get("device_id")
	serviceID := r.URL.Query().Get("service_id")
	if deviceID == "" || serviceID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidInput")
		return
	}
	service, err := deviceaccess.GetDeviceService(projectID, serviceID)
	if err != nil && !errors.Is(err, deviceaccess.ErrNotFound) {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	if err != nil || service.DeviceID != deviceID || !service.Enabled {
		writeLocalizedErrorf(w, r, http.StatusNotFound, "FileNotFoundShort")
		return
	}
	// Re-check the device on every request: still present, not revoked, and it
	// must declare the data-plane capability. A device that has not implemented
	// stream frames (the native channels today) advertises no tcp_stream, so
	// the caller gets a clear refusal instead of a ten-second dial timeout.
	device, devErr := deviceaccess.GetDevice(deviceID)
	if devErr != nil || device.Revoked {
		writeLocalizedErrorf(w, r, http.StatusNotFound, "FileNotFoundShort")
		return
	}
	if !device.HasCapability("tcp_stream") {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "ConnectionDeviceLacksCapability", map[string]any{"Capability": "tcp_stream"})
		return
	}
	if !deviceaccess.DefaultBroker().IsOnline(deviceID) {
		writeLocalizedErrorf(w, r, http.StatusConflict, "ConnectionDeviceDisconnected")
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: wsOriginPatterns(r)})
	if err != nil {
		slog.Debug("connection stream: accept failed", "error", err.Error())
		return
	}
	defer func() { _ = conn.CloseNow() }()
	// The caller's binary frames are relayed to the device as a base64 JSON
	// frame (4/3 overhead), and the DEVICE's read cap is what they must fit in.
	// A 1MiB caller frame would become ~1.37MB and get the device channel killed
	// with "message too big" — taking probe/scan and every other stream on that
	// device down with it. 256KiB here is ~350KB after base64, safely inside the
	// device's 2MiB cap; a caller that sends bigger chunks is told so by the
	// library closing the stream, never by killing the device channel.
	conn.SetReadLimit(256 << 10)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	// Open the stream through the device: it dials the service's registered
	// endpoint and answers stream_ready. A refused dial is reported to the
	// caller as an Error frame and the socket closes.
	stream, err := deviceaccess.DefaultBroker().OpenStream(ctx, deviceID, deviceaccess.StreamCommand{
		ServiceID: service.ID, Protocol: service.Protocol,
		Host: service.Host, Port: service.Port,
		Params: deviceaccess.OpenParams(service.Spec),
	}, 10*time.Second)
	if err != nil {
		writeStreamErrorAndClose(conn, err)
		return
	}
	defer deviceaccess.DefaultBroker().CloseStream(stream.ID())

	recordConnectionEvent(deviceaccess.ConnectionEvent{
		ProjectID: projectID, DeviceID: deviceID, ServiceID: service.ID,
		Action: "stream", Actor: connectionActor(r), OK: true, Detail: "open",
	})

	// Device → caller: pump every chunk the device sends out as a binary frame.
	go func() {
		for {
			chunk, ok := stream.Read(ctx)
			if !ok {
				_ = conn.Close(websocket.StatusNormalClosure, "stream closed")
				return
			}
			if wErr := conn.Write(ctx, websocket.MessageBinary, chunk); wErr != nil {
				return
			}
		}
	}()

	// Caller → device: each binary frame is delivered to the stream's device.
	for {
		typ, data, rErr := conn.Read(ctx)
		if rErr != nil {
			return
		}
		if typ != websocket.MessageBinary {
			continue
		}
		if !deviceaccess.DefaultBroker().DeliverStreamToDevice(stream.ID(), data) {
			// The device session is gone (or refused the frame): the caller's
			// bytes have nowhere to go. Tell it and stop instead of silently
			// dropping the rest of the stream.
			writeStreamErrorAndClose(conn, deviceaccess.ErrDeviceOffline)
			return
		}
	}
}

// writeStreamErrorAndClose tells the caller why the stream could not open, then
// closes the socket.
func writeStreamErrorAndClose(conn *websocket.Conn, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var msg string
	switch {
	case errors.Is(err, deviceaccess.ErrDeviceOffline):
		msg = "device offline"
	case errors.Is(err, deviceaccess.ErrDispatchTimeout):
		msg = "device did not answer in time"
	case errors.Is(err, deviceaccess.ErrUnsupportedCommand):
		msg = "device does not support streams"
	case errors.Is(err, deviceaccess.ErrStreamLimit):
		msg = "too many open streams"
	default:
		msg = err.Error()
	}
	payload, _ := json.Marshal(map[string]any{"ok": false, "error": msg})
	_ = conn.Write(ctx, websocket.MessageText, payload)
	// The close reason is capped at 123 bytes by the protocol; a longer one
	// makes Close fail silently (and the peer then sees an abnormal close).
	// The close reason is capped at 123 BYTES by the protocol; cutting a
	// multi-byte string by bytes can leave invalid UTF-8, so cut by runes.
	reason := msg
	if runes := []rune(reason); len(runes) > 40 {
		reason = string(runes[:40])
	}
	_ = conn.Close(websocket.StatusNormalClosure, reason)
}
