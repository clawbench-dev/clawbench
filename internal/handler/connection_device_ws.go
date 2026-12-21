package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"clawbench/internal/deviceaccess"

	"github.com/coder/websocket"
)

// deviceWSCommand is one server → device command frame.
type deviceWSCommand struct {
	Type      string `json:"type"` // "probe" | "scan"
	ID        string `json:"id"`
	ServiceID string `json:"service_id,omitempty"`
	Host      string `json:"host,omitempty"`
	Port      int    `json:"port,omitempty"`
	CIDR      string `json:"cidr,omitempty"`
}

// deviceWSResult is one device → server answer frame.
type deviceWSResult struct {
	ID        string          `json:"id"`
	OK        bool            `json:"ok"`
	Reachable bool            `json:"reachable,omitempty"`
	Error     string          `json:"error,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
}

// ServeConnectionDeviceWS is the authenticated command channel for a device
// (native client or connector). A device authenticates with its one-time
// issued Bearer credential, then receives only commands addressed to its own
// stable device ID. A newer connection for the same device supersedes the old
// one; the broker fails pending commands on the replaced connection instead of
// letting a stale connection answer them.
func ServeConnectionDeviceWS(w http.ResponseWriter, r *http.Request) {
	parts := strings.Fields(r.Header.Get("Authorization"))
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		writeLocalizedErrorf(w, r, http.StatusUnauthorized, "AccessDenied")
		return
	}
	device, err := deviceaccess.AuthenticateDevice(parts[1])
	if errors.Is(err, deviceaccess.ErrNotFound) {
		writeLocalizedErrorf(w, r, http.StatusUnauthorized, "AccessDenied")
		return
	}
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: wsOriginPatterns(r)})
	if err != nil {
		slog.Debug("connection device ws: accept failed", "error", err.Error())
		return
	}
	defer func() { _ = conn.CloseNow() }()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	var writeMu sync.Mutex
	send := func(cmd deviceaccess.DeviceCommand) bool {
		frame := deviceWSCommand{
			Type: cmd.Type, ID: cmd.ID, ServiceID: cmd.ServiceID,
			Host: cmd.Host, Port: cmd.Port, CIDR: cmd.CIDR,
		}
		payload, mErr := json.Marshal(frame)
		if mErr != nil {
			return false
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		wctx, wcancel := context.WithTimeout(ctx, 5*time.Second)
		defer wcancel()
		return conn.Write(wctx, websocket.MessageText, payload) == nil
	}

	session := deviceaccess.DefaultBroker().Attach(device.ID, device.Generation, send)
	defer func() {
		deviceaccess.DefaultBroker().Detach(session)
		recordConnectionEvent(deviceaccess.ConnectionEvent{
			DeviceID: device.ID, Action: "disconnect", Actor: "device", OK: true,
			Detail: fmt.Sprintf("generation=%d", device.Generation),
		})
	}()
	// The channel is now the device's live one — the online signal. Audited so
	// the panel can show "office box came up" next to the probes it answered.
	recordConnectionEvent(deviceaccess.ConnectionEvent{
		DeviceID: device.ID, Action: "connect", Actor: "device", OK: true,
		Detail: fmt.Sprintf("kind=%s; generation=%d", device.Kind, device.Generation),
	})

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
		var res deviceWSResult
		if jErr := json.Unmarshal(data, &res); jErr != nil || res.ID == "" {
			continue
		}
		session.Resolve(deviceaccess.DeviceResult{
			ID: res.ID, OK: res.OK, Reachable: res.Reachable, Error: res.Error, Result: res.Result,
		})
	}
}
