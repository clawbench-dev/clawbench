//nolint:goconst // JSON response field names are domain strings, not config constants
package terminal

import (
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"clawbench/internal/deviceaccess"
	"clawbench/internal/httpx"
	"clawbench/internal/sshconn"
	"clawbench/internal/store"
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
		// Going through a device (P3). Both empty = direct dial.
		Via:          c.Via,
		ViaServiceID: c.ViaServiceID,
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

// validateVia checks that a connection's device exit is usable for THIS project:
// the device must exist, and the service must be a registered, enabled service
// ON THAT DEVICE in the active project.
//
// This is design §10-3: a `via` connection may not dial an arbitrary host:port
// through a device — it dials the endpoint of a service the user registered on
// that device, so the device's own ACL applies. The same check
// /api/connections/stream does.
//
// It returns an error code (for the dialog) and the error to log. An empty via
// is fine: that is a direct dial, checked elsewhere.
func validateVia(c sshconn.Connection, projectPath string) (errCode string, err error) {
	if strings.TrimSpace(c.Via) == "" {
		return "", nil
	}
	if strings.TrimSpace(c.ViaServiceID) == "" {
		return terminal.ErrCodeSSHEgressRefused, errors.New("via_service_id is required when via is set")
	}
	projectID, pErr := store.ProjectIDForPath(projectPath)
	if pErr != nil {
		return "InternalError", pErr
	}
	// The service must exist in this project AND belong to the device.
	service, sErr := deviceaccess.GetDeviceService(projectID, c.ViaServiceID)
	if sErr != nil || service.DeviceID != c.Via || !service.Enabled {
		return terminal.ErrCodeSSHEgressRefused,
			errors.New("the registered service is missing, disabled, or belongs to another device")
	}
	return "", nil
}

// recordSSHAudit writes one audit row for an SSH terminal connection (design
// §8: every connection records who / where / when / result, never credentials
// or content). It reuses the connection manager's audit table and its closed
// action set (`stream`), with a detail that says what kind of stream it was.
//
// Best-effort: an audit write must never fail the connect it describes.
func recordSSHAudit(projectPath, actor, detail string, ok bool, deviceID, serviceID string) {
	var projectID int64
	if projectPath != "" {
		if id, err := store.ProjectIDForPath(projectPath); err == nil {
			projectID = id
		}
	}
	if actor == "" {
		actor = "user"
	}
	if err := deviceaccess.RecordConnectionEvent(deviceaccess.ConnectionEvent{
		ProjectID: projectID, DeviceID: deviceID, ServiceID: serviceID,
		Action: "stream", Actor: actor, OK: ok, Detail: detail,
	}); err != nil {
		slog.Warn("terminal: ssh audit write failed", slog.String("detail", detail), slog.String("error", err.Error()))
	}
}
