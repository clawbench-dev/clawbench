package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"clawbench/internal/browserproxy"
	"clawbench/internal/deviceaccess"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/portregistry"

	"github.com/coder/websocket"
)

// deviceWSCommand is one server → device command frame.
type deviceWSCommand struct {
	Type      string `json:"type"` // "probe" | "scan" | "list_interfaces"
	ID        string `json:"id"`
	ServiceID string `json:"service_id,omitempty"`
	Host      string `json:"host,omitempty"`
	Port      int    `json:"port,omitempty"`
	CIDR      string `json:"cidr,omitempty"`
}

// deviceWSResult is one device → server answer frame. It also carries the
// device's stream handshake answer (type "stream_ready" + stream_id as id).
type deviceWSResult struct {
	Type      string          `json:"type,omitempty"` // "" (command answer) | "stream_ready"
	ID        string          `json:"id"`
	OK        bool            `json:"ok"`
	Reachable bool            `json:"reachable,omitempty"`
	Error     string          `json:"error,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
}

// deviceWSStreamFrame is one stream frame in either direction (open / data /
// close). Data is base64 inside a JSON text frame, so the channel stays one
// frame type on every client.
type deviceWSStreamFrame struct {
	Type      string `json:"type"` // "stream_open" | "stream_data" | "stream_close" | "stream_ready" | "stream_credit"
	StreamID  string `json:"stream_id"`
	ServiceID string `json:"service_id,omitempty"`
	// Protocol / Params describe what to open (serial: port path + baud …).
	Protocol string         `json:"protocol,omitempty"`
	Params   map[string]any `json:"params,omitempty"`
	Host     string         `json:"host,omitempty"`
	Port     int            `json:"port,omitempty"`
	Data     []byte         `json:"data,omitempty"`
	// Bytes is the credit granted to the peer (stream_credit).
	Bytes int `json:"bytes,omitempty"`
	// OK/Error are only set on a device → server "stream_ready" (the dial
	// result for an open).
	OK    bool   `json:"ok,omitempty"`
	Error string `json:"error,omitempty"`
}

// handleDeviceInboundOpen serves a stream_open frame the DEVICE sent: it
// accepted a TCP connection on a forward bridge listener the server asked it to
// open. The target comes from the mapping the server stored for that listening
// port (the device cannot name an address), so the server answers with
// stream_ready and dials the target itself.
func handleDeviceInboundOpen(deviceID string, frame deviceWSStreamFrame, write func(any) bool) {
	if frame.StreamID == "" || frame.Port <= 0 {
		return
	}
	open := portregistry.ProxyService
	if open == nil {
		write(deviceWSStreamFrame{Type: "stream_ready", StreamID: frame.StreamID, OK: false, Error: "port registry unavailable"})
		return
	}
	st := open.OpenInboundBridgeStream(deviceID, frame.StreamID, frame.Port)
	if st.DeviceErr != "" {
		write(deviceWSStreamFrame{Type: "stream_ready", StreamID: frame.StreamID, OK: false, Error: st.DeviceErr})
		return
	}
	// The broker already sent stream_ready(OK) on the device channel; the
	// handshake here is complete and the pump runs in its own goroutine.
	go st.Run()
}

// ServeConnectionDeviceWS is the authenticated command channel for a device
// (native client or connector). A device authenticates with its one-time
// issued Bearer credential, then receives only commands addressed to its own
// stable device ID. A newer connection for the same device supersedes the old
// one; the broker fails pending commands on the replaced connection instead of
// letting a stale connection answer them.
func ServeConnectionDeviceWS(w http.ResponseWriter, r *http.Request) { //nolint:gocognit,gocyclo // many independent branches; splitting would obscure the flow
	var device deviceaccess.Device
	// viaLogin 表示这条连接是用登录会话 + local_id 认证的（原生客户端）。
	// 独立桥接器是用配对码换的 Bearer 凭据，而且 Kind 是配对时自报的——不能
	// 靠 device.Kind 判断，否则自报 kind:"native" 就能拿到服务端出口。
	viaLogin := false
	parts := strings.Fields(r.Header.Get("Authorization"))
	bearer := len(parts) == 2 && strings.EqualFold(parts[0], "Bearer")
	switch {
	case bearer:
		// An independent bridge (connector) authenticates with its pairing
		// credential.
		d, err := deviceaccess.AuthenticateDevice(parts[1])
		if errors.Is(err, deviceaccess.ErrNotFound) {
			writeLocalizedErrorf(w, r, http.StatusUnauthorized, "AccessDenied")
			return
		}
		if err != nil {
			writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		device = d
		// A standalone bridge reports its hostname on every reconnect; it only
		// becomes the default name (a user-renamed bridge keeps its name).
		if reported := r.URL.Query().Get("name"); reported != "" {
			_ = deviceaccess.ReportDeviceName(d.ID, reported)
			if updated, gErr := deviceaccess.GetDevice(d.ID); gErr == nil {
				device = updated
			}
		}
	case middleware.IsAuthenticated(r) && strings.TrimSpace(r.URL.Query().Get("local_id")) != "":
		// A native client (desktop / Android / HarmonyOS) authenticates with
		// its login session and registers itself as a bridge from its own
		// stable local_id; no pairing code or bearer credential is involved.
		q := r.URL.Query()
		var caps []string
		if raw := q.Get("capabilities"); raw != "" {
			for _, c := range strings.Split(raw, ",") {
				if c = strings.TrimSpace(c); c != "" {
					caps = append(caps, c)
				}
			}
		}
		viaLogin = true
		d, err := deviceaccess.EnsureNativeDevice(strings.TrimSpace(q.Get("local_id")), q.Get("name"), q.Get("platform"), caps)
		if errors.Is(err, deviceaccess.ErrInvalid) {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidInput")
			return
		}
		if err != nil {
			writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		device = d
	default:
		writeLocalizedErrorf(w, r, http.StatusUnauthorized, "AccessDenied")
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: wsOriginPatterns(r)})
	if err != nil {
		slog.Debug("connection device ws: accept failed", "error", err.Error())
		return
	}
	defer func() { _ = conn.CloseNow() }()
	// coder/websocket caps a single read at 32KiB by default. A stream_data
	// frame carries base64-encoded bytes (4/3 overhead), so a full 32KiB read
	// on the device side arrives as ~43KB — over the default cap — and the
	// library kills the WHOLE device channel with "message too big". The caller
	// side of a stream is capped at 256KiB (connection_stream.go), so its
	// forwarded frame is at most ~350KB; 2MiB leaves headroom for that plus the
	// connector's own 32KiB reads.
	conn.SetReadLimit(2 << 20)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	var writeMu sync.Mutex
	writeFrame := func(v any) bool {
		payload, mErr := json.Marshal(v)
		if mErr != nil {
			return false
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		wctx, wcancel := context.WithTimeout(ctx, 5*time.Second)
		defer wcancel()
		return conn.Write(wctx, websocket.MessageText, payload) == nil
	}
	send := func(cmd deviceaccess.DeviceCommand) bool {
		return writeFrame(deviceWSCommand{
			Type: cmd.Type, ID: cmd.ID, ServiceID: cmd.ServiceID,
			Host: cmd.Host, Port: cmd.Port, CIDR: cmd.CIDR,
		})
	}
	// The stream sender the broker uses for its own open/close frames. It is
	// the same socket and the same write mutex as the command sender, so a
	// stream frame can never interleave half-written with a command frame.
	streamSend := func(f deviceaccess.StreamFrame) bool {
		// The open frame carries the target endpoint taken from the registered
		// service, never a caller-supplied address.
		return writeFrame(deviceWSStreamFrame{
			Type:      "stream_" + f.Kind, // stream_open / stream_data / stream_close / stream_credit / stream_ready
			StreamID:  f.StreamID,
			ServiceID: f.ServiceID,
			Protocol:  f.Protocol,
			Params:    f.Params,
			Host:      f.Host,
			Port:      f.Port,
			Data:      f.Data,
			Bytes:     f.Bytes,
			OK:        f.OK,
			Error:     f.Error,
		})
	}

	// Stream frames (open/data/close) go over the same socket. The sender is
	// handed to Attach so there is no window where the device reads as online
	// but a stream still gets "device does not support streams".
	session := deviceaccess.DefaultBroker().AttachWithStreamSender(device.ID, device.Generation, send, streamSend)
	defer deviceaccess.DefaultBroker().Detach(session)
	// 这次连接建的全部浏览器隧道随它收场（按连接键，不按 device.ID：重连时
	// 旧连接的清理不能关掉新连接刚开的隧道）。
	connKey := fmt.Sprintf("%s#%d", device.ID, time.Now().UnixNano())
	defer browserproxy.Default().CloseOwner(connKey)

	// A superseded connection, a revoked device, or broker shutdown closes the
	// session; close the socket too so the device reconnects/re-authenticates
	// instead of holding a dead channel.
	go func() {
		select {
		case <-session.Done():
			_ = conn.CloseNow()
		case <-ctx.Done():
		}
	}()

	if err := deviceaccess.TouchDevice(device.ID, device.Generation); err != nil {
		return
	}
	// Keep the device's "online" timestamp fresh while the channel is alive;
	// the channel itself (broker.IsOnline) is the authoritative online signal.
	hbCtx, hbCancel := context.WithCancel(ctx)
	defer hbCancel()
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-hbCtx.Done():
				return
			case <-ticker.C:
				_ = deviceaccess.TouchDevice(device.ID, device.Generation)
			}
		}
	}()

	for {
		typ, data, rErr := conn.Read(ctx)
		if rErr != nil {
			return
		}
		if typ != websocket.MessageText {
			continue
		}
		// 浏览器隧道帧（browser_tunnel_*）：只有原生客户端（登录会话 + local_id）
		// 能开——独立桥接器是用配对码登记的，不该能拿用户的服务端当出口。
		// 先看前缀再反序列化：命令帧与 stream 帧不必白解一遍。
		if bytes.Contains(data, []byte("browser_tunnel_")) {
			var tunnel browserproxy.Frame
			if jErr := json.Unmarshal(data, &tunnel); jErr == nil && strings.HasPrefix(tunnel.Type, "browser_tunnel_") {
				allowed := viaLogin && model.ConfigInstance.Browser.Enabled
				switch tunnel.Type {
				case browserproxy.FrameOpen:
					if !allowed {
						writeFrame(browserproxy.Frame{Type: browserproxy.FrameReady, TunnelID: tunnel.TunnelID, OK: false, Error: "browser tunnels are only for logged-in native clients with the browser feature on"})
						break
					}
					browserproxy.Default().Open(device.ID, connKey, tunnel.TunnelID, tunnel.Host, tunnel.Port, func(f browserproxy.Frame) bool {
						return writeFrame(f)
					})
				case browserproxy.FrameData:
					browserproxy.Default().Deliver(device.ID, tunnel.TunnelID, tunnel.Data)
				case browserproxy.FrameClose:
					browserproxy.Default().CloseFromDevice(device.ID, tunnel.TunnelID)
				case browserproxy.FrameCredit:
					browserproxy.Default().ApplyCredit(device.ID, tunnel.TunnelID, tunnel.Bytes)
				}
				continue
			}
		}
		// One read loop handles both kinds of device → server frames: a command
		// answer (probe/scan) or a stream frame. The two are told apart by the
		// stream frame's type; a plain result has no type of its own.
		var stream deviceWSStreamFrame
		if jErr := json.Unmarshal(data, &stream); jErr == nil && stream.Type != "" {
			switch stream.Type {
			case "stream_open":
				// The DEVICE opened this stream: it accepted a TCP connection on
				// a listener the server told it to open (a forward mapping whose
				// far end is this bridge). The target comes from the mapping the
				// server stored for that listening port.
				handleDeviceInboundOpen(device.ID, stream, writeFrame)
			case "stream_ready":
				session.Resolve(deviceaccess.DeviceResult{ID: stream.StreamID, OK: stream.OK, Error: stream.Error})
			case "stream_data":
				deviceaccess.DefaultBroker().DeliverStreamData(device.ID, stream.StreamID, stream.Data)
			case "stream_close":
				deviceaccess.DefaultBroker().CloseStreamFromDevice(device.ID, stream.StreamID)
			case "stream_credit":
				// The device consumed what we sent and grants more send credit.
				deviceaccess.DefaultBroker().ApplyStreamCredit(stream.StreamID, stream.Bytes)
			}
			continue
		}
		var res deviceWSResult
		if jErr := json.Unmarshal(data, &res); jErr != nil || res.ID == "" {
			continue
		}
		session.Resolve(deviceaccess.DeviceResult{
			ID: res.ID, OK: res.OK, Reachable: res.Reachable, Error: res.Error, Result: res.Result,
		})
	}
}
