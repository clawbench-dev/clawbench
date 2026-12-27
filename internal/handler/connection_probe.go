//nolint:goconst // JSON response field names are domain strings, not config constants
package handler

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strconv"
	"time"

	"clawbench/internal/deviceaccess"
	"clawbench/internal/model"
	"clawbench/internal/portregistry"
)

type connectionTestRequest struct {
	LocalPort int `json:"local_port"`
}

// ServeConnectionTest tests the target of one registered mapping:
//
//   - a bridge mapping is probed ON its bridge device (`probe` command over the
//     live device channel);
//   - a local forward mapping is dialed by the server itself (the target lives
//     on the server's side of that mapping);
//   - a local reverse mapping is refused: its target lives on a client, and
//     only that owning client may dial it through the tunnel. The server-side
//     check here would only reach the parked listener, never the target.
func ServeConnectionTest(w http.ResponseWriter, r *http.Request) { //nolint:gocyclo,gocognit // many independent branches; splitting would obscure the flow
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req connectionTestRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.LocalPort <= 0 || req.LocalPort > 65535 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidInput")
		return
	}
	if !requireProxyRegistry(w, r) {
		return
	}
	var mapping *model.ForwardedPort
	for _, p := range portregistry.ProxyService.ListPorts() {
		if p.LocalPort == req.LocalPort {
			cp := p
			mapping = &cp
			break
		}
	}
	if mapping == nil {
		writeLocalizedErrorf(w, r, http.StatusNotFound, "ConnectionMappingNotFound")
		return
	}
	if !mapping.Enabled {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
		return
	}

	if mapping.IsBridge() && mapping.IsReverse() {
		// Reverse bridge mapping: the target lives on the BRIDGE's side, so the
		// probe has to run on that device.
		// A serial target has no TCP endpoint to probe.
		if mapping.Protocol == model.ProtoSerial || mapping.Port <= 0 {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
			return
		}
		// Re-check the device on every request (a list result is not a permit):
		// it must still exist, not be revoked, declare tcp_probe and be online.
		device, devErr := deviceaccess.GetDevice(mapping.DeviceID)
		if devErr != nil || device.Revoked {
			writeLocalizedErrorf(w, r, http.StatusNotFound, "ConnectionDeviceNotFound")
			return
		}
		if !device.HasCapability("tcp_probe") {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "ConnectionDeviceLacksCapability", map[string]any{"Capability": capabilityLabel(r, "tcp_probe")})
			return
		}
		if !deviceaccess.DefaultBroker().IsOnline(mapping.DeviceID) {
			writeLocalizedErrorf(w, r, http.StatusConflict, "ConnectionDeviceDisconnected")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		res, dispatchErr := deviceaccess.DefaultBroker().Dispatch(ctx, mapping.DeviceID, deviceaccess.DeviceCommand{
			Type: "probe", Host: mapping.Host, Port: mapping.Port,
		}, 3*time.Second)
		if dispatchErr != nil {
			msg := dispatchErrorMessage(r, dispatchErr)
			writeJSON(w, http.StatusOK, map[string]any{
				"local_port": mapping.LocalPort, "reachable": false,
				"via": "device", "error": msg,
			})
			return
		}
		msg := res.Error
		if !res.OK && msg == "" {
			msg = T(r, "ConnectionDeviceProbeFailed")
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"local_port": mapping.LocalPort,
			"reachable":  res.OK && res.Reachable,
			"via":        "device",
			"error":      msg,
		})
		return
	}

	// Local target: a reverse mapping's target lives on a client (the client
	// dials it through the tunnel when it is the owning client); the server
	// cannot reach it from here.
	if mapping.IsReverse() {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
		return
	}
	host := mapping.Host
	if host == "" {
		host = "127.0.0.1"
	}
	addr := net.JoinHostPort(host, strconv.Itoa(mapping.Port))
	dialer := net.Dialer{Timeout: 3 * time.Second}
	conn, err := dialer.DialContext(r.Context(), "tcp", addr)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"local_port": mapping.LocalPort, "reachable": false,
			"via": "server", "error": err.Error(),
		})
		return
	}
	_ = conn.Close()
	writeJSON(w, http.StatusOK, map[string]any{
		"local_port": mapping.LocalPort, "reachable": true,
		"via": "server", "error": "",
	})
}

func dispatchErrorMessage(r *http.Request, err error) string {
	switch {
	case errors.Is(err, deviceaccess.ErrDeviceOffline):
		return T(r, "ConnectionDeviceDisconnected")
	case errors.Is(err, deviceaccess.ErrDispatchTimeout):
		return T(r, "ConnectionDeviceNoReply")
	case errors.Is(err, context.DeadlineExceeded):
		return T(r, "ConnectionDeviceWaitTimeout")
	default:
		return T(r, "ConnectionDeviceTestFailed")
	}
}
