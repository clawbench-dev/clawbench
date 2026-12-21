package terminal

import (
	"log/slog"
	"net/http"
	"strings"

	"clawbench/internal/httpx"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/terminal"
)

// sshErrorMsgKey maps an ssh connect error code to the server-side i18n key
// holding the user-facing sentence (internal/i18n/locales/active.*.yaml).
func sshErrorMsgKey(code string) string {
	switch code {
	case terminal.ErrCodeSSHUnreachable:
		return "TerminalSSHUnreachable"
	case terminal.ErrCodeSSHAuthFailed:
		return "TerminalSSHAuthFailed"
	case terminal.ErrCodeSSHKeyInvalid:
		return "TerminalSSHKeyInvalid"
	case terminal.ErrCodeSSHHandshake:
		return "TerminalSSHHandshakeFailed"
	case terminal.ErrCodeSSHSessionEnded:
		return "TerminalSSHSessionEnded"
	case "session_limit":
		return "TerminalSSHSessionLimit"
	default:
		return "TerminalSSHSessionFailed"
	}
}

// sshConnectRequest is what the SSH connect dialog posts.
type sshConnectRequest struct {
	Host       string `json:"host"`
	Port       int    `json:"port"`
	User       string `json:"user"`
	Auth       string `json:"auth"` // "password" | "key"
	Password   string `json:"password,omitempty"`
	PrivateKey string `json:"private_key,omitempty"`
	Cols       int    `json:"cols,omitempty"`
	Rows       int    `json:"rows,omitempty"`
}

// ServeSSHConnect dials an SSH shell and returns the id of the session it
// created. The caller then attaches with the ordinary
// `/api/terminal/ws?session=<id>&kind=ssh` path — the credentials never reach a
// URL, an access log, or the WebSocket query string.
//
// A dial failure (wrong password, unreachable host, bad key) is a 200 with
// `ok: false` and an error code, not a 4xx: the dialog shows the reason inline
// and the request itself was well-formed. Only a malformed body or a disabled
// terminal is a non-200.
func ServeSSHConnect(w http.ResponseWriter, r *http.Request) {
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

	var req sshConnectRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	req.Host = strings.TrimSpace(req.Host)
	req.User = strings.TrimSpace(req.User)
	if req.Host == "" || req.User == "" {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	if req.Port == 0 {
		req.Port = 22
	}
	if req.Port < 1 || req.Port > 65535 {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	target := terminal.SSHTarget{
		Host: req.Host, Port: req.Port, User: req.User,
	}
	if req.Auth == "key" {
		if strings.TrimSpace(req.PrivateKey) == "" {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		target.PrivateKey = req.PrivateKey
	} else {
		if req.Password == "" {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		target.Password = req.Password
	}

	sid, errCode, err := mgr.StartSSHSession(projectPath, target, uint16(req.Cols), uint16(req.Rows))
	if err != nil {
		slog.Warn("terminal: ssh connect failed",
			slog.String("host", req.Host),
			slog.Int("port", req.Port),
			slog.String("errcode", errCode),
			slog.String("error", err.Error()),
		)
		// The frontend maps the code to its own localized copy; `msgKey` is the
		// server-side i18n key for the same message, and `error` is a fallback
		// for a code this build does not know yet.
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"ok":      false,
			"errcode": errCode,
			"msgKey":  sshErrorMsgKey(errCode),
			"error":   err.Error(),
		})
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"sessionId": sid,
		"kind":      terminal.KindSSH,
	})
}
