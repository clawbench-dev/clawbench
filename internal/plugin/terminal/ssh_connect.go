package terminal

import (
	"log/slog"
	"net/http"
	"strings"

	"clawbench/internal/httpx"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/sshconn"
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
	case terminal.ErrCodeSSHHostKeyChange:
		return "TerminalSSHHostKeyChanged"
	case terminal.ErrCodeSSHSessionEnded:
		return "TerminalSSHSessionEnded"
	case "session_limit":
		return "TerminalSSHSessionLimit"
	default:
		return "TerminalSSHSessionFailed"
	}
}

// sshConnectRequest is what the SSH connect dialog posts.
//
// Two shapes:
//   - an ad-hoc connect: host/port/user + password or private_key (not saved);
//   - a saved connection: connection_id, in which case the server reads the
//     address and credential from the ssh_connections record and the other
//     fields are ignored.
//
// AcceptNewHostKey is the user's "确认无误，接受新指纹" answer after a
// ssh_host_key_changed error: it stores the fingerprint the server presented
// and proceeds. Without it a changed key always fails.
type sshConnectRequest struct {
	ConnectionID string `json:"connection_id,omitempty"`
	Host         string `json:"host"`
	Port         int    `json:"port"`
	User         string `json:"user"`
	Auth         string `json:"auth"` // "password" | "key"
	Password     string `json:"password,omitempty"`
	PrivateKey   string `json:"private_key,omitempty"`
	Cols         int    `json:"cols,omitempty"`
	Rows         int    `json:"rows,omitempty"`
	// AcceptNewHostKey confirms a changed host key for a saved connection.
	AcceptNewHostKey bool   `json:"accept_new_host_key,omitempty"`
	// AcceptHostKeyFingerprint is the fingerprint the user confirmed. It must
	// equal the one the server presents now, so a stale confirmation cannot
	// overwrite a fingerprint recorded in the meantime.
	AcceptHostKeyFingerprint string `json:"accept_host_key_fingerprint,omitempty"`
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

	// ── Saved connection path: the server reads address + credential itself ──
	if strings.TrimSpace(req.ConnectionID) != "" {
		c, cred, errCode, err := resolveDialable(req.ConnectionID)
		if err != nil {
			writeConnectionError(w, r, errCode, err)
			return
		}
		target, seenFP := sshconnTarget(c, cred)
		if req.AcceptNewHostKey {
			// The user confirmed the mismatch. Only proceed when the
			// fingerprint they confirmed is the one presented now.
			code, now, perr := probeHostKey(target, r)
			if perr != nil {
				writeConnectionError(w, r, code, perr)
				return
			}
			if req.AcceptHostKeyFingerprint == "" || req.AcceptHostKeyFingerprint != now {
				httpx.WriteJSON(w, http.StatusOK, map[string]any{
					"ok":                  false,
					"errcode":             terminal.ErrCodeSSHHostKeyChange,
					"msgKey":              sshErrorMsgKey(terminal.ErrCodeSSHHostKeyChange),
					"error":               "the server presented a different key",
					"seen_host_key":       now,
					"recorded_host_key":   c.HostKey,
				})
				return
			}
			if err := sshconn.SetHostKey(c.ID, now); err != nil {
				httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
				return
			}
			c.HostKey = now
			target, seenFP = sshconnTarget(c, cred)
		}
		sid, errCode, err := mgr.StartSSHSession(projectPath, target, uint16(req.Cols), uint16(req.Rows))
		if err != nil {
			slog.Warn("terminal: ssh connect (saved) failed",
				slog.String("connection", c.ID),
				slog.String("errcode", errCode),
				slog.String("error", err.Error()),
			)
			payload := map[string]any{
				"ok":                false,
				"errcode":           errCode,
				"msgKey":            sshErrorMsgKey(errCode),
				"error":             err.Error(),
				"seen_host_key":     *seenFP,
				"recorded_host_key": c.HostKey,
			}
			httpx.WriteJSON(w, http.StatusOK, payload)
			return
		}
		// First successful connect records the fingerprint (TOFU); a
		// subsequent connect just refreshes last_connected_at.
		if c.HostKey == "" && *seenFP != "" {
			if err := sshconn.SetHostKey(c.ID, *seenFP); err != nil {
				slog.Warn("terminal: failed to record host key", slog.String("error", err.Error()))
			}
		}
		_ = sshconn.TouchConnected(c.ID)
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"ok":            true,
			"sessionId":     sid,
			"kind":          terminal.KindSSH,
			"connection_id": c.ID,
			"host_key":      *seenFP,
		})
		return
	}

	// ── Ad-hoc path: credentials come from the request, nothing is saved ──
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
