package terminal

import (
	"errors"
	"net/http"
	"os"
	"strings"

	"clawbench/internal/httpx"
	"clawbench/internal/sshconn"
	"clawbench/internal/terminal"
)

// resolveDialable loads a saved connection and its credential, ready to dial.
// A missing credential is reported as "configure the connection" rather than
// failing later with an authentication error that blames the wrong thing.
func resolveDialable(id string) (sshconn.Connection, string, string, error) {
	c, err := sshconn.Get(id)
	if errors.Is(err, sshconn.ErrNotFound) {
		return sshconn.Connection{}, "", "", sshconn.ErrNotFound
	}
	if err != nil {
		return sshconn.Connection{}, "", "InternalError", err
	}
	cred, err := sshconn.Secret(id)
	if err != nil {
		return sshconn.Connection{}, "", "InternalError", err
	}
	if cred == "" && strings.TrimSpace(c.IdentityFile) == "" {
		return sshconn.Connection{}, "", "ssh_auth_failed", errors.New("no credential stored for this connection")
	}
	return c, cred, "", nil
}

// sshconnTarget turns a saved connection + its credential into a dial target,
// including the recorded host-key fingerprint (TOFU) and a hook that reports
// the fingerprint the server actually presents.
func sshconnTarget(c sshconn.Connection, cred string) (terminal.SSHTarget, *string) {
	var seen string
	target := terminal.SSHTarget{
		Host: c.Host,
		Port: c.Port,
		User: c.Username,
		// HostKeyIsKnown makes the TOFU callback run even when HostKey is empty
		// (the first connect of a SAVED connection records the fingerprint;
		// an unsaved one has nowhere to record it).
		HostKey:        c.HostKey,
		HostKeyIsKnown: true,
		SeenHostKey:    func(fp string) { seen = fp },
	}
	if c.Auth == sshconn.AuthKey {
		target.PrivateKey = cred
		if target.PrivateKey == "" {
			target.PrivateKey = readIdentityFile(c.IdentityFile)
		}
	} else {
		target.Password = cred
	}
	return target, &seen
}

// readIdentityFile reads a private key file from the server's disk. Only used
// for a connection the user explicitly saved/imported with a path; a read
// failure is reported as an unusable key, not as a generic error.
func readIdentityFile(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(data)
}

// writeConnectionError maps a resolveDialable failure to an HTTP response.
func writeConnectionError(w http.ResponseWriter, r *http.Request, errCode string, err error) {
	switch {
	case errors.Is(err, sshconn.ErrNotFound):
		httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
	case errCode == "InternalError":
		httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
	default:
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"ok":      false,
			"errcode": errCode,
			"msgKey":  sshErrorMsgKey(errCode),
			"error":   err.Error(),
		})
	}
}

// testSSHTarget dials a target and immediately closes it (no session).
func testSSHTarget(target terminal.SSHTarget, _ *http.Request) (errCode string, seen string, err error) {
	return terminal.TestSSHTarget(target)
}

// probeHostKey reads the fingerprint the server presents now, accepting any key.
// The error code comes from the dial classification (unreachable / auth / …),
// so "accept the new fingerprint" reports the same reason a connect would.
func probeHostKey(target terminal.SSHTarget, _ *http.Request) (errCode string, seen string, err error) {
	fp, code, err := terminal.ProbeHostKey(target)
	if err != nil {
		return code, fp, err
	}
	return "", fp, nil
}
