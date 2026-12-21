//nolint:goconst // JSON response field names are domain strings, not config constants
package terminal

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"clawbench/internal/httpx"
	"clawbench/internal/sshconn"
)

// sshConnectionRequest is the create/update body. The credential fields are
// write-only: they are stored in the secretstore vault and never returned.
type sshConnectionRequest struct {
	Name         string `json:"name"`
	Host         string `json:"host"`
	Port         int    `json:"port"`
	Username     string `json:"username"`
	Auth         string `json:"auth"`
	Password     string `json:"password,omitempty"`
	PrivateKey   string `json:"private_key,omitempty"`
	IdentityFile string `json:"identity_file,omitempty"`
}

// credentialOf picks the field that belongs to the chosen auth kind. Sending
// the wrong one is not an error (the dialog clears it when switching), just
// ignored — what matters is that the chosen kind has its value.
func (r sshConnectionRequest) credentialOf() string {
	if r.Auth == sshconn.AuthKey {
		return r.PrivateKey
	}
	return r.Password
}

// ServeSSHConnections handles GET (list) and POST (create) on /api/ssh-connections.
//
// These records are installation-wide (no project scope) — a saved SSH target
// is reusable from any project. They are reachable only with a login session:
// a saved connection is a credential plus an address the server can dial.
func ServeSSHConnections(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		list, err := sshconn.List()
		if err != nil {
			slog.Error("ssh-connections: list failed", slog.String("error", err.Error()))
			httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": list})

	case http.MethodPost:
		var req sshConnectionRequest
		if !httpx.DecodeJSON(w, r, &req) {
			return
		}
		c := sshconn.Connection{
			Name: req.Name, Host: req.Host, Port: req.Port, Username: req.Username,
			Auth: req.Auth, IdentityFile: req.IdentityFile,
		}
		if c.Port == 0 {
			c.Port = 22
		}
		if c.Auth == "" {
			c.Auth = sshconn.AuthPassword
		}
		if c.Auth != sshconn.AuthPassword && c.Auth != sshconn.AuthKey {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		cred := req.credentialOf()
		if strings.TrimSpace(cred) == "" && strings.TrimSpace(c.IdentityFile) == "" {
			// A saved connection must have somewhere to get a credential from,
			// or "click to connect" would fail every time.
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		created, err := sshconn.Create(c, cred)
		if errors.Is(err, sshconn.ErrInvalid) {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		if err != nil {
			slog.Error("ssh-connections: create failed", slog.String("error", err.Error()))
			httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		httpx.WriteJSON(w, http.StatusCreated, map[string]any{"ok": true, "connection": created})

	default:
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

// ServeSSHConnectionByID handles the per-connection operations:
//
//	PATCH  /api/ssh-connections/{id}                  edit fields / replace credential
//	DELETE /api/ssh-connections/{id}                  delete record + stored credential
//	POST   /api/ssh-connections/{id}/test             handshake + auth, no session
//	POST   /api/ssh-connections/{id}/trust-new-host-key  accept a changed host key
func ServeSSHConnectionByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/ssh-connections/")
	if rest == "" {
		httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		return
	}
	id := rest
	action := ""
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		id, action = rest[:i], rest[i+1:]
	}

	switch {
	case action == "" && r.Method == http.MethodPatch:
		serveSSHConnectionUpdate(w, r, id)
	case action == "" && r.Method == http.MethodDelete:
		if err := sshconn.Delete(id); err != nil {
			if errors.Is(err, sshconn.ErrNotFound) {
				httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
				return
			}
			slog.Error("ssh-connections: delete failed", slog.String("error", err.Error()))
			httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
	case action == "test" && r.Method == http.MethodPost:
		serveSSHConnectionTest(w, r, id)
	case action == "trust-new-host-key" && r.Method == http.MethodPost:
		serveSSHConnectionTrustNewHostKey(w, r, id)
	default:
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

func serveSSHConnectionUpdate(w http.ResponseWriter, r *http.Request, id string) {
	current, err := sshconn.Get(id)
	if errors.Is(err, sshconn.ErrNotFound) {
		httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		return
	}
	if err != nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	var req sshConnectionRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	// An omitted field keeps its current value: the form always sends the
	// whole record, but a partial PATCH (rename only) must work too.
	if req.Name == "" {
		req.Name = current.Name
	}
	if req.Host == "" {
		req.Host = current.Host
	}
	if req.Port == 0 {
		req.Port = current.Port
	}
	if req.Username == "" {
		req.Username = current.Username
	}
	if req.Auth == "" {
		req.Auth = current.Auth
	}
	if req.Auth != sshconn.AuthPassword && req.Auth != sshconn.AuthKey {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	c := sshconn.Connection{
		Name: req.Name, Host: req.Host, Port: req.Port, Username: req.Username,
		Auth: req.Auth, IdentityFile: req.IdentityFile,
	}
	updated, err := sshconn.Update(id, c, req.credentialOf())
	if errors.Is(err, sshconn.ErrInvalid) {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	if errors.Is(err, sshconn.ErrNotFound) {
		httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		return
	}
	if err != nil {
		slog.Error("ssh-connections: update failed", slog.String("error", err.Error()))
		httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "connection": updated})
}

// serveSSHConnectionTest dials the saved connection (handshake + auth + a shell
// handshake, then closes) without creating a terminal session. It reports the
// same errcodes as the connect dialog so the UI can show the same sentence.
//
// A test does NOT record the host-key fingerprint: testing is not trusting.
func serveSSHConnectionTest(w http.ResponseWriter, r *http.Request, id string) {
	c, cred, errCode, err := resolveDialable(id)
	if err != nil {
		writeConnectionError(w, r, errCode, err)
		return
	}
	target, _ := sshconnTarget(c, cred)
	code, seen, err := testSSHTarget(target, r)
	if err != nil {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"ok":                  false,
			"errcode":             code,
			"msgKey":              sshErrorMsgKey(code),
			"error":               err.Error(),
			"seen_host_key":       seen,
			"recorded_host_key":   c.HostKey,
		})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"seen_host_key":     seen,
		"recorded_host_key": c.HostKey,
	})
}

// serveSSHConnectionTrustNewHostKey replaces the recorded fingerprint with the
// one the server presents now. The user has to confirm the mismatch first; this
// endpoint is the "确认无误" branch (the dialog shows both fingerprints).
func serveSSHConnectionTrustNewHostKey(w http.ResponseWriter, r *http.Request, id string) {
	c, cred, errCode, err := resolveDialable(id)
	if err != nil {
		writeConnectionError(w, r, errCode, err)
		return
	}
	// Re-dial without the TOFU check to read the fingerprint the server
	// presents right now, then store it — but only if the caller names it, so
	// a stale confirmation cannot overwrite a fingerprint recorded meanwhile.
	var req struct {
		Fingerprint string `json:"fingerprint"`
	}
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Fingerprint) == "" {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	target, _ := sshconnTarget(c, cred)
	code, seen, err := probeHostKey(target, r)
	if err != nil {
		writeConnectionError(w, r, code, err)
		return
	}
	if seen != req.Fingerprint {
		// Someone else changed it in between: refusing is the safe answer.
		httpx.WriteJSON(w, http.StatusConflict, map[string]any{
			"ok":      false,
			"errcode": "ssh_host_key_changed",
			"msgKey":  "TerminalSSHHostKeyChanged",
			"error":   "the server presented a different key",
		})
		return
	}
	if err := sshconn.SetHostKey(id, seen); err != nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "host_key": seen})
}
