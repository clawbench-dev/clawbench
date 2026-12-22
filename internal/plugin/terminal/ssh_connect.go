package terminal

import (
	"errors"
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
	case terminal.ErrCodeSSHEgressOffline:
		return "TerminalSSHEgressOffline"
	case terminal.ErrCodeSSHEgressRefused:
		return "TerminalSSHEgressRefused"
	case terminal.ErrCodeSSHEgressUnsupported:
		return "TerminalSSHEgressUnsupported"
	case "session_limit":
		return "TerminalSSHSessionLimit"
	default:
		return "TerminalSSHSessionFailed"
	}
}

// clampPTYDim keeps a requested PTY dimension in the sane range: 0 (use the
// default) or 1..maxPTYDim. Anything else becomes 0 rather than wrapping.
func clampPTYDim(n int) uint16 {
	if n <= 0 || n > maxPTYDim {
		return 0
	}
	return uint16(n) // #nosec G115 -- bounded by the range check above
}

const maxPTYDim = 1000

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
	AcceptNewHostKey bool `json:"accept_new_host_key,omitempty"`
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
	// Clamp the PTY size: a negative or absurd value would wrap in the uint16
	// conversion below and be handed to RequestPty as a 65535-column terminal.
	// 0 means "use the default" (80x24), which the terminal package already does.
	cols, rows := clampPTYDim(req.Cols), clampPTYDim(req.Rows)

	if strings.TrimSpace(req.ConnectionID) != "" {
		serveSavedConnect(w, r, mgr, projectPath, req, cols, rows)
		return
	}
	serveAdHocConnect(w, r, mgr, projectPath, req, cols, rows)
}

// JSON field names shared by every connect response.
const (
	jsonSessionID       = "sessionId"
	jsonErrCode         = "errcode"
	jsonMsgKey          = "msgKey"
	jsonError           = "error"
	jsonSeenHostKey     = "seen_host_key"
	jsonRecordedHostKey = "recorded_host_key"
)

// writeConnectFailure writes the "the dial failed" body the dialog renders:
// `ok:false` plus the error code, the i18n key for it, and — when a saved
// connection is involved — both host-key fingerprints.
func writeConnectFailure(w http.ResponseWriter, errCode string, err error, seen, recorded string) {
	payload := map[string]any{
		"ok":        false,
		jsonErrCode: errCode,
		jsonMsgKey:  sshErrorMsgKey(errCode),
		jsonError:   err.Error(),
	}
	if seen != "" || recorded != "" {
		payload[jsonSeenHostKey] = seen
		payload[jsonRecordedHostKey] = recorded
	}
	httpx.WriteJSON(w, http.StatusOK, payload)
}

// serveSavedConnect dials a saved connection: the server reads the address and
// credential from the ssh_connections record (never from the request body) and
// applies the TOFU host-key check.
func serveSavedConnect(w http.ResponseWriter, r *http.Request, mgr *terminal.Manager, projectPath string, req sshConnectRequest, cols, rows uint16) {
	c, cred, errCode, err := resolveDialable(req.ConnectionID)
	if err != nil {
		writeConnectionError(w, r, errCode, err)
		return
	}
	// A device-exit connection may only dial a service registered on that
	// device in the active project (design §10-3) — checked before anything is
	// dialed, so an unregistered target never reaches the device.
	if viaCode, viaErr := validateVia(c, projectPath); viaErr != nil {
		slog.Warn("terminal: ssh connect refused (device exit)",
			slog.String("connection", c.ID), slog.String("via", c.Via),
			slog.String("errcode", viaCode), slog.String("error", viaErr.Error()))
		writeConnectionError(w, r, viaCode, viaErr)
		return
	}
	target, seenFP := sshconnTarget(c, cred)

	if req.AcceptNewHostKey {
		// The user confirmed the mismatch. Only proceed when the fingerprint
		// they confirmed is the one presented now.
		code, now, perr := probeHostKey(target, r)
		if perr != nil {
			writeConnectionError(w, r, code, perr)
			return
		}
		if req.AcceptHostKeyFingerprint == "" || req.AcceptHostKeyFingerprint != now {
			writeConnectFailure(w, terminal.ErrCodeSSHHostKeyChange,
				errors.New("the server presented a different key"), now, c.HostKey)
			return
		}
		if setErr := sshconn.SetHostKey(c.ID, now); setErr != nil {
			httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		c.HostKey = now
		target, seenFP = sshconnTarget(c, cred)
	}

	sid, errCode, err := mgr.StartSSHSession(projectPath, target, cols, rows)
	if err != nil {
		slog.Warn("terminal: ssh connect (saved) failed",
			slog.String("connection", c.ID),
			slog.String("errcode", errCode),
			slog.String("error", err.Error()),
		)
		writeConnectFailure(w, errCode, err, *seenFP, c.HostKey)
		return
	}
	// First successful connect records the fingerprint (TOFU); a subsequent
	// connect just refreshes last_connected_at.
	if c.HostKey == "" && *seenFP != "" {
		if setErr := sshconn.SetHostKey(c.ID, *seenFP); setErr != nil {
			slog.Warn("terminal: failed to record host key", slog.String("error", setErr.Error()))
		}
	}
	_ = sshconn.TouchConnected(c.ID)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		jsonSessionID:   sid,
		"kind":          terminal.KindSSH,
		"connection_id": c.ID,
		"host_key":      *seenFP,
	})
}

// serveAdHocConnect dials an address typed into the dialog: the credentials
// come from the request body and nothing is saved.
func serveAdHocConnect(w http.ResponseWriter, r *http.Request, mgr *terminal.Manager, projectPath string, req sshConnectRequest, cols, rows uint16) {
	target, ok := adHocTarget(w, r, req)
	if !ok {
		return
	}
	sid, errCode, err := mgr.StartSSHSession(projectPath, target, cols, rows)
	if err != nil {
		slog.Warn("terminal: ssh connect failed",
			slog.String("host", req.Host),
			slog.Int("port", req.Port),
			slog.String("errcode", errCode),
			slog.String("error", err.Error()),
		)
		writeConnectFailure(w, errCode, err, "", "")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		jsonSessionID: sid,
		"kind":        terminal.KindSSH,
	})
}

// adHocTarget validates the typed-in address and credential. It writes the 400
// itself and reports false when the request is not usable.
func adHocTarget(w http.ResponseWriter, r *http.Request, req sshConnectRequest) (terminal.SSHTarget, bool) {
	host := strings.TrimSpace(req.Host)
	user := strings.TrimSpace(req.User)
	if host == "" || user == "" {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return terminal.SSHTarget{}, false
	}
	port := req.Port
	if port == 0 {
		port = 22
	}
	if port < 1 || port > 65535 {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return terminal.SSHTarget{}, false
	}
	target := terminal.SSHTarget{Host: host, Port: port, User: user}
	if req.Auth == "key" {
		if strings.TrimSpace(req.PrivateKey) == "" {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return terminal.SSHTarget{}, false
		}
		target.PrivateKey = req.PrivateKey
		return target, true
	}
	if req.Password == "" {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return terminal.SSHTarget{}, false
	}
	target.Password = req.Password
	return target, true
}
