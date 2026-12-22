//nolint:goconst // JSON response field names are domain strings, not config constants
package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"clawbench/internal/deviceaccess"
	"clawbench/internal/middleware"
)

type connectionTestRequest struct {
	DeviceID  string `json:"device_id"`
	ServiceID string `json:"service_id"`
}

func ServeConnectionTest(w http.ResponseWriter, r *http.Request) { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	projectID, ok := connectionProjectID(w, r)
	if !ok {
		return
	}
	var req connectionTestRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.DeviceID == "" || req.ServiceID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidInput")
		return
	}
	service, err := deviceaccess.GetDeviceService(projectID, req.ServiceID)
	if err != nil && !errors.Is(err, deviceaccess.ErrNotFound) {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	if err != nil || service.DeviceID != req.DeviceID || !service.Enabled {
		writeLocalizedErrorf(w, r, http.StatusNotFound, "FileNotFoundShort")
		return
	}
	// Re-check the device on every request (a list result is not a permit):
	// it must still exist, not be revoked, and declare the capability the
	// command needs. The probe is dispatched to the device when it is online,
	// so a device without tcp_probe is refused outright rather than silently
	// downgraded to a server-side dial.
	device, devErr := deviceaccess.GetDevice(req.DeviceID)
	if devErr != nil || device.Revoked {
		writeLocalizedErrorf(w, r, http.StatusNotFound, "FileNotFoundShort")
		return
	}
	if !device.HasCapability("tcp_probe") {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "ConnectionDeviceLacksCapability", map[string]any{"Capability": "tcp_probe"})
		return
	}
	// The probe ALWAYS runs on the device: the design says "从指定发起设备能否连接
	// 目标的 TCP 端口", and a server-side fallback dial would turn this endpoint
	// into an internal port scanner the server runs on the caller's behalf (it
	// only needs a login, and no confirmation is asked for a test). An offline
	// device is therefore a 409, the same answer /api/connections/scan gives —
	// never "the server tried instead".
	if !deviceaccess.DefaultBroker().IsOnline(req.DeviceID) {
		writeLocalizedErrorf(w, r, http.StatusConflict, "ConnectionDeviceDisconnected")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	actor := connectionActor(r)
	res, dispatchErr := deviceaccess.DefaultBroker().Dispatch(ctx, req.DeviceID, deviceaccess.DeviceCommand{
		Type: "probe", ServiceID: service.ID, Host: service.Host, Port: service.Port,
	}, 3*time.Second)
	if dispatchErr != nil {
		msg := dispatchErrorMessage(r, dispatchErr)
		recordConnectionEvent(deviceaccess.ConnectionEvent{
			ProjectID: projectID, DeviceID: req.DeviceID, ServiceID: service.ID,
			Action: "probe", Actor: actor, OK: false, Detail: probeDetail("device", msg),
		})
		writeJSON(w, http.StatusOK, map[string]any{
			"device_id": req.DeviceID, "service_id": service.ID, "reachable": false,
			"via": "device", "error": msg,
		})
		return
	}
	msg := res.Error
	if !res.OK && msg == "" {
		msg = T(r, "ConnectionDeviceProbeFailed")
	}
	recordConnectionEvent(deviceaccess.ConnectionEvent{
		ProjectID: projectID, DeviceID: req.DeviceID, ServiceID: service.ID,
		Action: "probe", Actor: actor, OK: res.OK && res.Reachable, Detail: probeDetail("device", msg),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"device_id": req.DeviceID, "service_id": service.ID,
		"reachable": res.OK && res.Reachable, "via": "device", "error": msg,
	})
}

// probeDetail joins the probe source with its reason, omitting the separator
// when there is no reason to add.
func probeDetail(via, msg string) string {
	if msg == "" {
		return "via=" + via
	}
	return "via=" + via + "; " + msg
}

// connectionActor names who initiated an audited action. A browser request has
// no user identity in this single-user install, so a VALIDATED MCP token is what
// distinguishes an AI-driven call from a click. "The header is present" is not
// enough: a browser could send any non-empty value and have its click recorded
// as an AI action (middleware.ClassifyMCPToken checks the token value, the
// loopback origin and the Origin header).
func connectionActor(r *http.Request) string {
	if middleware.IsMCPTokenRequest(r) {
		return "mcp"
	}
	return "user"
}

// recordConnectionEvent appends one audit row, logging and swallowing failures:
// the audit log must never fail the action it describes.
func recordConnectionEvent(ev deviceaccess.ConnectionEvent) {
	if err := deviceaccess.RecordConnectionEvent(ev); err != nil {
		slog.Warn("connections: audit write failed", "action", ev.Action, "error", err.Error())
	}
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
