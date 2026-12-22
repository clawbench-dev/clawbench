package terminal

import (
	"log/slog"
	"net/http"
	"strings"

	"clawbench/internal/deviceaccess"
	"clawbench/internal/httpx"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/store"
	"clawbench/internal/terminal"
)

// serialConnectRequest is what the "open a serial tab" dialog posts. A serial
// service is a registered device_services row (protocol = serial): the caller
// names the device + service, never a port path — the device resolves the path
// from its own record (design §6: the device only trusts a service_id).
type serialConnectRequest struct {
	DeviceID  string `json:"device_id"`
	ServiceID string `json:"service_id"`
}

// ServeSerialConnect opens a serial port on a device as a terminal session.
//
// Like the SSH connect, it dials first and returns the session id; the caller
// then attaches with the ordinary `/api/terminal/ws?session=<id>&kind=serial`
// path. The session kind is serial, so a reconnect to a dead session is refused
// instead of falling back to a local shell (same guard as ssh).
func ServeSerialConnect(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	mgr := GetTerminalManager()
	if mgr == nil || !mgr.IsEnabled() {
		httpx.WriteLocalizedErrorf(w, r, http.StatusServiceUnavailable, "TerminalDisabled")
		return
	}
	projectPath := middleware.GetProjectFromCookie(r)
	if projectPath == "" {
		httpx.WriteLocalizedError(w, r, model.Forbidden(nil, "NoProjectSelected"))
		return
	}

	var req serialConnectRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	req.DeviceID = strings.TrimSpace(req.DeviceID)
	req.ServiceID = strings.TrimSpace(req.ServiceID)
	if req.DeviceID == "" || req.ServiceID == "" {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}

	// The service must be a serial service ON that device, in the active
	// project, and enabled (design §6: every open re-checks project scope,
	// device existence and the service's protocol).
	projectID, err := store.ProjectIDForPath(projectPath)
	if err != nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	service, err := deviceaccess.GetDeviceService(projectID, req.ServiceID)
	if err != nil || service.DeviceID != req.DeviceID || !service.Enabled {
		httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		return
	}
	if service.Protocol != deviceaccess.ProtoSerial {
		// An ssh service opened as a serial tab would hand SSH bytes to a serial
		// reader — refuse rather than showing garbage.
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}

	sid, errCode, err := mgr.StartSerialSession(projectPath, terminal.SerialTarget{
		DeviceID:  req.DeviceID,
		ServiceID: req.ServiceID,
		Spec:      service.Spec,
	})
	if err != nil {
		slog.Warn("terminal: serial connect failed",
			slog.String("device", req.DeviceID),
			slog.String("service", req.ServiceID),
			slog.String("errcode", errCode),
			slog.String("error", err.Error()),
		)
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"ok":        false,
			jsonErrCode: errCode,
			jsonMsgKey:  serialErrorMsgKey(errCode),
			jsonError:   err.Error(),
		})
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		jsonSessionID: sid,
		"kind":        terminal.KindSerial,
		"device_id":   req.DeviceID,
		"service_id":  req.ServiceID,
	})
}

// serialErrorMsgKey maps a serial error code to the server-side i18n key.
func serialErrorMsgKey(code string) string {
	switch code {
	case terminal.ErrCodeSerialOffline:
		return "TerminalSerialDeviceOffline"
	case terminal.ErrCodeSerialUnsupported:
		return "TerminalSerialUnsupported"
	case terminal.ErrCodeSerialRefused:
		return "TerminalSerialRefused"
	default:
		return "TerminalSSHSessionFailed"
	}
}
