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
	// ViaMappingLocalPort selects a port mapping as the exit: a non-zero value
	// is the local port the mapping listens on (127.0.0.1:<port>). Pointer so
	// an omitted field keeps the current value while an explicit 0 switches
	// the connection back to a direct dial.
	ViaMappingLocalPort *int `json:"via_mapping_local_port,omitempty"`
	// ClearCredential drops the stored credential. Switching the auth kind
	// without a new credential would otherwise reuse the old secret under the
	// new interpretation (a PEM key used as a password, or vice versa), so the
	// update path demands either a new credential or this flag.
	ClearCredential bool `json:"clear_credential,omitempty"`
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

// fillFrom copies the current record into any field the request left out.
// A partial PATCH (rename only) must not blank the rest of the record —
// identity_file in particular: losing it leaves an imported connection with no
// credential and no key path, i.e. one that can never connect again.
func (r *sshConnectionRequest) fillFrom(current sshconn.Connection) {
	if r.Name == "" {
		r.Name = current.Name
	}
	if r.Host == "" {
		r.Host = current.Host
	}
	if r.Port == 0 {
		r.Port = current.Port
	}
	if r.Username == "" {
		r.Username = current.Username
	}
	if r.Auth == "" {
		r.Auth = current.Auth
	}
	if r.IdentityFile == "" {
		r.IdentityFile = current.IdentityFile
	}
	if r.ViaMappingLocalPort == nil {
		v := current.ViaMappingLocalPort
		r.ViaMappingLocalPort = &v
	}
}

// viaMappingLocalPort resolves the pointer field: an absent value means a
// direct dial (0).
func (r sshConnectionRequest) viaMappingLocalPort() int {
	if r.ViaMappingLocalPort == nil {
		return 0
	}
	return *r.ViaMappingLocalPort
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
			ViaMappingLocalPort: req.viaMappingLocalPort(),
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
	req.fillFrom(current)
	if req.Auth != sshconn.AuthPassword && req.Auth != sshconn.AuthKey {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	// A credential stored under one auth kind must never be reused under the
	// other: a PEM key read as a password (or a password parsed as a key) is a
	// silent wrong-credential, not a helpful fallback. Switching kinds requires
	// a new credential, or an explicit clear.
	cred := req.credentialOf()
	if req.Auth != current.Auth && strings.TrimSpace(cred) == "" && !req.ClearCredential {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	// req.fillFrom(current) already carried a missing via_mapping_local_port
	// over from the current record, so this reads the effective value.
	c := sshconn.Connection{
		Name: req.Name, Host: req.Host, Port: req.Port, Username: req.Username,
		Auth: req.Auth, IdentityFile: req.IdentityFile,
		ViaMappingLocalPort: req.viaMappingLocalPort(),
	}
	if req.ClearCredential && strings.TrimSpace(cred) == "" {
		if clearErr := sshconn.ClearSecret(id); clearErr != nil {
			slog.Error("ssh-connections: clear credential failed", slog.String("error", clearErr.Error()))
			httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
	}
	updated, err := sshconn.Update(id, c, cred)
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
			"ok":                false,
			"errcode":           code,
			"msgKey":            sshErrorMsgKey(code),
			"error":             err.Error(),
			"seen_host_key":     seen,
			"recorded_host_key": c.HostKey,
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
