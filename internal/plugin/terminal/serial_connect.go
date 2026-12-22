//nolint:goconst // error code strings are domain values, not config constants
package terminal

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"clawbench/internal/httpx"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/portregistry"
	"clawbench/internal/terminal"
)

// errNoPortRegistry is returned when the mapping table was never initialized.
var errNoPortRegistry = errors.New("port registry is not initialized")

// serialConnectRequest is what the "open a serial tab" dialog posts: the local
// port of a serial mapping. The mapping already names the bridge, the serial
// line and its parameters; the terminal simply connects to
// 127.0.0.1:<local_port> like any other TCP client.
type serialConnectRequest struct {
	LocalPort int `json:"local_port"`
}

// ServeSerialConnect opens a serial mapping's loopback port as a terminal
// session.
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
	if req.LocalPort <= 0 || req.LocalPort > 65535 {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}

	// The local port must name an existing, enabled serial mapping on a bridge:
	// the mapping is the only whitelist of what a bridge may open, so an
	// arbitrary port is never dialed as a serial line.
	if errCode, err := validateSerialMapping(req.LocalPort); err != nil {
		slog.Warn("terminal: serial connect refused (mapping)",
			slog.Int("local_port", req.LocalPort),
			slog.String("errcode", errCode),
			slog.String("error", err.Error()))
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"ok":        false,
			jsonErrCode: errCode,
			jsonMsgKey:  serialErrorMsgKey(errCode),
			jsonError:   err.Error(),
		})
		return
	}

	sid, errCode, err := mgr.StartSerialSession(projectPath, terminal.SerialTarget{
		LocalPort: req.LocalPort,
	})
	if err != nil {
		slog.Warn("terminal: serial connect failed",
			slog.Int("local_port", req.LocalPort),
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
		"local_port":  req.LocalPort,
	})
}

// validateSerialMapping checks the local port against the live mapping table:
// it must exist, be enabled, be a bridge mapping and carry the serial protocol.
func validateSerialMapping(localPort int) (errCode string, err error) {
	reg := portregistry.ProxyService
	if reg == nil {
		return "InternalError", errNoPortRegistry
	}
	for _, p := range reg.ListPorts() {
		if p.LocalPort != localPort {
			continue
		}
		if !p.Enabled {
			return terminal.ErrCodeSerialRefused,
				fmt.Errorf("mapping on port %d: the mapping is disabled", localPort)
		}
		if !p.IsBridge() {
			return terminal.ErrCodeSerialRefused,
				fmt.Errorf("mapping on port %d: the mapping is not a bridge mapping", localPort)
		}
		if model.NormalizeProtocol(p.Protocol) != model.ProtoSerial {
			return terminal.ErrCodeSerialRefused,
				fmt.Errorf("mapping on port %d: the mapping is not a serial mapping", localPort)
		}
		return "", nil
	}
	return terminal.ErrCodeSerialRefused, fmt.Errorf("no port mapping listens on port %d", localPort)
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
