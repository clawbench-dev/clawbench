package handler

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"time"

	"clawbench/internal/deviceaccess"
)

type connectionTestRequest struct {
	DeviceID  string `json:"device_id"`
	ServiceID string `json:"service_id"`
}

func ServeConnectionTest(w http.ResponseWriter, r *http.Request) {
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
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	actor := connectionActor(r)
	if deviceaccess.DefaultBroker().IsOnline(req.DeviceID) {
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
		return
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(service.Host, itoaPort(service.Port)))
	if err != nil {
		msg := T(r, "ConnectionProbeServerFailed")
		recordConnectionEvent(deviceaccess.ConnectionEvent{
			ProjectID: projectID, DeviceID: req.DeviceID, ServiceID: service.ID,
			Action: "probe", Actor: actor, OK: false, Detail: probeDetail("server", msg),
		})
		writeJSON(w, http.StatusOK, map[string]any{"device_id": req.DeviceID, "service_id": service.ID, "reachable": false, "via": "server", "error": msg})
		return
	}
	_ = conn.Close()
	recordConnectionEvent(deviceaccess.ConnectionEvent{
		ProjectID: projectID, DeviceID: req.DeviceID, ServiceID: service.ID,
		Action: "probe", Actor: actor, OK: true, Detail: "via=server",
	})
	writeJSON(w, http.StatusOK, map[string]any{"device_id": req.DeviceID, "service_id": service.ID, "reachable": true, "via": "server"})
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
// no user identity in this single-user install, so the MCP token (when present)
// is what distinguishes an AI-driven call from a click.
func connectionActor(r *http.Request) string {
	if r.Header.Get("X-ClawBench-MCP-Token") != "" {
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

func itoaPort(port int) string {
	return strconv.Itoa(port)
}
