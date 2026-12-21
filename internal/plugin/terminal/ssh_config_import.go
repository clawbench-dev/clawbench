//nolint:goconst // JSON response field names are domain strings, not config constants
package terminal

import (
	"log/slog"
	"net/http"
	"strings"

	"clawbench/internal/httpx"
	"clawbench/internal/sshconfig"
	"clawbench/internal/sshconn"
)

// ServeSSHConfigImportPreview lists the host blocks of the SERVER's
// ~/.ssh/config so the user can tick which ones to import.
//
// It changes nothing: the caller decides, then posts the chosen entries to
// /api/ssh-connections/import. A missing config file is an empty list, not an
// error — "there is nothing to import" is a normal answer.
func ServeSSHConfigImportPreview(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	entries, err := sshconfig.ReadFile(sshconfig.Path())
	if err != nil {
		slog.Warn("ssh-connections: reading ssh config failed", slog.String("error", err.Error()))
		httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	// The preview carries no credentials: only the fields a connection needs.
	items := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		items = append(items, map[string]any{
			"host":          e.Host,
			"hostname":      e.HostName,
			"port":          e.Port,
			"user":          e.User,
			"identity_file": e.IdentityFile,
		})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"items": items,
		"path":  sshconfig.Path(),
	})
}

// ServeSSHConfigImport saves the entries the user ticked in the preview.
//
// It imports only what can be dialed: host/hostname, port, user and an
// identity-file PATH (the key file itself is read at connect time by the
// server — the user chose this by ticking the row). A name already taken by a
// saved connection is skipped and reported back, never overwritten.
func ServeSSHConfigImport(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	var req struct {
		Items []struct {
			Host         string `json:"host"`
			HostName     string `json:"hostname"`
			Port         int    `json:"port"`
			User         string `json:"user"`
			IdentityFile string `json:"identity_file"`
		} `json:"items"`
	}
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}

	existing, err := sshconn.List()
	if err != nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	used := make(map[string]bool, len(existing))
	for _, c := range existing {
		used[strings.ToLower(c.Name)] = true
	}

	imported, skipped := 0, 0
	for _, it := range req.Items {
		name := strings.TrimSpace(it.Host)
		if name == "" {
			skipped++
			continue
		}
		host := strings.TrimSpace(it.HostName)
		if host == "" {
			host = name
		}
		port := it.Port
		if port == 0 {
			port = 22
		}
		user := strings.TrimSpace(it.User)
		if user == "" {
			skipped++ // a connection with no user cannot be dialed
			continue
		}
		// Same name already saved: skip, never overwrite.
		if used[strings.ToLower(name)] {
			skipped++
			continue
		}
		c := sshconn.Connection{
			Name:         name,
			Host:         host,
			Port:         port,
			Username:     user,
			Auth:         sshconn.AuthKey,
			IdentityFile: strings.TrimSpace(it.IdentityFile),
		}
		if c.IdentityFile == "" {
			// Nothing to authenticate with yet: the row is still useful, the
			// user can add a password or a key path afterwards. Import it as a
			// password-auth record with no credential and let the edit form
			// fill it in.
			c.Auth = sshconn.AuthPassword
		}
		if _, err := sshconn.Create(c, ""); err != nil {
			skipped++
			continue
		}
		used[strings.ToLower(name)] = true
		imported++
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"imported": imported,
		"skipped":  skipped,
	})
}
