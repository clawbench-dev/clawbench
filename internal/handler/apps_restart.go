package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"clawbench/internal/apphost"
)

// ServeAppRestartOnFailure handles PATCH /api/apps/<id>/restart-on-failure.
//
// The manifest stays the persisted source: this writes the field back to
// manifest.json and reloads the registry. The supervisor also gets an
// in-process override so a crash right after the toggle follows the new value
// instead of the snapshot the running process was started with.
func ServeAppRestartOnFailure(w http.ResponseWriter, r *http.Request) {
	if !requireAppHost(w) {
		return
	}
	if !requireMethod(w, r, http.MethodPatch) {
		return
	}
	id := appIDFromPath(r, "/restart-on-failure")
	if id == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidAppID")
		return
	}
	m, ok := appHost.Registry.Get(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{strReqError: errAppNotFound})
		return
	}
	if m.Kind != apphost.KindHosted {
		writeJSON(w, http.StatusBadRequest, map[string]string{strReqError: "frontend apps have no process"})
		return
	}

	var req struct {
		RestartOnFailure *bool `json:"restartOnFailure"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.RestartOnFailure == nil {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}

	if err := writeManifestRestartOnFailure(appHost.Registry.Dir(id), *req.RestartOnFailure); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{strReqError: err.Error()})
		return
	}
	// The on-disk manifest changed: reload so the next Start sees it, and keep
	// the running instance in sync through the supervisor override.
	_ = appHost.Registry.Reload()
	appHost.Supervisor.SetRestartOnFailure(id, *req.RestartOnFailure)

	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "restartOnFailure": *req.RestartOnFailure})
}

// writeManifestRestartOnFailure rewrites only the one field. The rest of the
// manifest is kept as raw JSON so a field this handler does not know about is
// not dropped.
func writeManifestRestartOnFailure(dir string, on bool) error {
	path := filepath.Join(dir, apphost.ManifestFileName)
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc map[string]json.RawMessage
	if err = json.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("manifest.json: %w", err)
	}
	doc["restartOnFailure"], err = json.Marshal(on)
	if err != nil {
		return err
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')

	tmp, err := os.CreateTemp(dir, ".manifest-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(out); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
