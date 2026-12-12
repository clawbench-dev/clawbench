package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clawbench/internal/apphost"
	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAppHostHelpers covers the small pure helpers the runtime and the list
// endpoint use to describe an app.
func TestAppHostHelpers(t *testing.T) {
	t.Run("appHasAgents", func(t *testing.T) {
		var nilRT *AppHostRuntime
		assert.False(t, nilRT.appHasAgents("x"))
		assert.False(t, (&AppHostRuntime{}).appHasAgents("x"))

		_, reg := setupAppHost(t)
		putApp(t, reg, "plain", `{"id":"plain","name":"P","kind":"frontend"}`)
		putApp(t, reg, "withagent", `{"id":"withagent","name":"W","kind":"frontend",
			"agents":[{"id":"a","name":"A","prompt":"x"}]}`)

		rt := &AppHostRuntime{Registry: reg}
		assert.False(t, rt.appHasAgents("plain"))
		assert.True(t, rt.appHasAgents("withagent"))
		assert.False(t, rt.appHasAgents("missing"))
	})

	t.Run("appAgentTools", func(t *testing.T) {
		assert.Empty(t, appAgentTools(&apphost.Manifest{}))

		m := &apphost.Manifest{Agents: []apphost.AppAgent{
			{ID: "a"}, // no tools
			{ID: "b", Tools: &apphost.AppAgentTools{Exec: true}},
			{ID: "c", Tools: &apphost.AppAgentTools{Read: true}},
		}}
		// Deduplicated and in least-privilege order. This is a display summary,
		// so it reports exactly the switches that were ticked (no implication
		// closure — the real grant lives on each agent row).
		assert.Equal(t, []string{model.CapFSRead, model.CapExec}, appAgentTools(m))
	})

	t.Run("appMCPServers", func(t *testing.T) {
		var nilRT *AppHostRuntime
		assert.Empty(t, nilRT.appMCPServers())

		_, reg := setupAppHost(t)
		appDir := filepath.Join(reg.Root(), "svc")
		require.NoError(t, os.MkdirAll(filepath.Join(appDir, "bin"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(appDir, "bin", "srv"), []byte("#!/bin/sh\n"), 0o755))
		putApp(t, reg, "svc", `{"id":"svc","name":"S","kind":"frontend",
			"mcp":[{"name":"todo","transport":"stdio","command":"bin/srv",
			        "args":["--dir","{{APP_DIR}}/data"],
			        "env":{"K":"v"}}]}`)

		origDataDir := model.DataDir
		model.DataDir = "/tmp/data"
		t.Cleanup(func() { model.DataDir = origDataDir })

		servers := (&AppHostRuntime{Registry: reg}).appMCPServers()
		require.Len(t, servers, 1)
		s := servers[0]
		assert.Equal(t, "todo", s.Name)
		assert.Equal(t, filepath.Join(appDir, "bin", "srv"), s.Command, "a relative command is resolved inside the app dir")
		assert.Equal(t, []string{"--dir", appDir + "/data"}, s.Args, "the author's separator is kept")
		assert.Equal(t, appDir, s.Env["CLAWBENCH_APP_DIR"])
		assert.Equal(t, "/tmp/data", s.Env["CLAWBENCH_DATA_DIR"])
		assert.Equal(t, "v", s.Env["K"])
	})
}

// TestAppEndpoints_NegativePaths walks the shared preconditions every app
// endpoint implements: wrong method, malformed id, missing app. They are the
// responses the app center renders, so each must be the specific status rather
// than a panic or a 500.
func TestAppEndpoints_NegativePaths(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "lite", `{"id":"lite","name":"L","kind":"frontend"}`)

	cases := []struct {
		name   string
		method string
		path   string
		body   string
		handle func(http.ResponseWriter, *http.Request)
		want   int
	}{
		{"detail wrong method", http.MethodPost, "/api/apps/lite/detail", "", ServeAppDetail, http.StatusMethodNotAllowed},
		{"detail bad id", http.MethodGet, "/api/apps//detail", "", ServeAppDetail, http.StatusBadRequest},
		{"detail missing app", http.MethodGet, "/api/apps/nope/detail", "", ServeAppDetail, http.StatusNotFound},
		{"log wrong method", http.MethodPost, "/api/apps/lite/log", "", ServeAppLog, http.StatusMethodNotAllowed},
		{"log bad id", http.MethodGet, "/api/apps//log", "", ServeAppLog, http.StatusBadRequest},
		{"log missing app", http.MethodGet, "/api/apps/nope/log", "", ServeAppLog, http.StatusNotFound},
		{"log frontend app", http.MethodGet, "/api/apps/lite/log", "", ServeAppLog, http.StatusOK},
		{"restart wrong method", http.MethodGet, "/api/apps/lite/restart-on-failure", "", ServeAppRestartOnFailure, http.StatusMethodNotAllowed},
		{"restart bad id", http.MethodPatch, "/api/apps//restart-on-failure", `{}`, ServeAppRestartOnFailure, http.StatusBadRequest},
		{"restart missing app", http.MethodPatch, "/api/apps/nope/restart-on-failure", `{}`, ServeAppRestartOnFailure, http.StatusNotFound},
		{"restart missing field", http.MethodPatch, "/api/apps/lite/restart-on-failure", `{}`, ServeAppRestartOnFailure, http.StatusBadRequest},
		{"start wrong method", http.MethodGet, "/api/apps/lite/start", "", ServeAppStart, http.StatusMethodNotAllowed},
		{"start bad id", http.MethodPost, "/api/apps//start", "", ServeAppStart, http.StatusBadRequest},
		{"start missing app", http.MethodPost, "/api/apps/nope/start", "", ServeAppStart, http.StatusNotFound},
		{"stop wrong method", http.MethodGet, "/api/apps/lite/stop", "", ServeAppStop, http.StatusMethodNotAllowed},
		{"stop bad id", http.MethodPost, "/api/apps//stop", "", ServeAppStop, http.StatusBadRequest},
		{"status wrong method", http.MethodPost, "/api/apps/lite/status", "", ServeAppStatus, http.StatusMethodNotAllowed},
		{"status bad id", http.MethodGet, "/api/apps//status", "", ServeAppStatus, http.StatusBadRequest},
		{"delete wrong method", http.MethodGet, "/api/apps/lite", "", ServeAppDelete, http.StatusMethodNotAllowed},
		{"install wrong method", http.MethodGet, "/api/apps/install", "", ServeAppInstall, http.StatusMethodNotAllowed},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var body *strings.Reader
			if tc.body == "" {
				body = strings.NewReader("")
			} else {
				body = strings.NewReader(tc.body)
			}
			rec := httptest.NewRecorder()
			tc.handle(rec, httptest.NewRequest(tc.method, tc.path, body))
			assert.Equal(t, tc.want, rec.Code, rec.Body.String())
		})
	}
}

// TestServeAppInstall_MissingFile: a form without the `file` field is the most
// common user mistake (dragged the folder instead of the zip).
func TestServeAppInstall_MissingFile(t *testing.T) {
	setupAppHost(t)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/apps/install", strings.NewReader("not multipart"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	ServeAppInstall(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "missing file field")
}

// TestServeAppRestartOnFailure_CorruptManifest: a hand-edited manifest that no
// longer parses must surface as a 500 (server-side problem), not a silent 200.
func TestServeAppRestartOnFailure_CorruptManifest(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "hosted", `{"id":"hosted","name":"H","kind":"hosted","command":["sleep","10"]}`)
	require.NoError(t, os.WriteFile(filepath.Join(reg.Dir("hosted"), apphost.ManifestFileName), []byte("{not json"), 0o644))

	rec := httptest.NewRecorder()
	ServeAppRestartOnFailure(rec, httptest.NewRequest(http.MethodPatch,
		"/api/apps/hosted/restart-on-failure", strings.NewReader(`{"restartOnFailure":true}`)))
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

// TestServeAppDetail_CardVersion: the detail page cache-busts the card module
// with the file's mtime, so an existing entry file must produce a version.
func TestServeAppDetail_CardVersion(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "cards", `{"id":"cards","name":"C","kind":"frontend",
		"cards":[{"tag":"cb-x","title":"X","prompt":"show it","promptScope":"always","entry":"card.js"}]}`)
	require.NoError(t, os.WriteFile(filepath.Join(reg.Dir("cards"), "card.js"), []byte("export default 1"), 0o644))

	rec := httptest.NewRecorder()
	ServeAppDetail(rec, httptest.NewRequest(http.MethodGet, "/api/apps/cards/detail", http.NoBody))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var detail appDetail
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &detail))
	require.Len(t, detail.Cards, 1)
	assert.NotEmpty(t, detail.Cards[0].Version, "an existing entry file must carry a version")
}

// TestServeAppLog_HostedWithContent: the log endpoint returns the tail of
// app.log and nothing else.
func TestServeAppLog_HostedWithContent(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "hosted", `{"id":"hosted","name":"H","kind":"hosted","command":["sleep","10"]}`)
	require.NoError(t, os.WriteFile(filepath.Join(reg.Dir("hosted"), "app.log"), []byte("line-1\nline-2\n"), 0o644))

	rec := httptest.NewRecorder()
	ServeAppLog(rec, httptest.NewRequest(http.MethodGet, "/api/apps/hosted/log", http.NoBody))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var body struct {
		Lines []string `json:"lines"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, []string{"line-1", "line-2"}, body.Lines)
}
