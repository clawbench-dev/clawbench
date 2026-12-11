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
)

func TestServeAppRestartOnFailure(t *testing.T) {
	sup, reg := setupAppHost(t)
	putApp(t, reg, "hosted", `{"id":"hosted","name":"Hosted","kind":"hosted","command":["sleep","10"]}`)

	patch := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		ServeAppRestartOnFailure(rec, httptest.NewRequest(http.MethodPatch,
			"/api/apps/hosted/restart-on-failure", strings.NewReader(body)))
		return rec
	}

	rec := patch(`{"restartOnFailure":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if sup.RestartOnFailure("hosted") {
		t.Fatal("the supervisor override must turn supervision off")
	}

	raw, err := os.ReadFile(filepath.Join(reg.Dir("hosted"), apphost.ManifestFileName))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if string(doc["restartOnFailure"]) != "false" {
		t.Fatalf("manifest restartOnFailure = %s", doc["restartOnFailure"])
	}
	var name string
	_ = json.Unmarshal(doc["name"], &name)
	if name != "Hosted" {
		t.Fatalf("other manifest fields must survive, name = %q", name)
	}

	// The detail endpoint reads the effective value, not the stale manifest
	// snapshot the running instance holds.
	detailRec := httptest.NewRecorder()
	ServeAppDetail(detailRec, httptest.NewRequest(http.MethodGet, "/api/apps/hosted/detail", http.NoBody))
	var detail appDetail
	if err := json.Unmarshal(detailRec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.RestartOnFailure {
		t.Fatal("detail must report the switched-off value")
	}

	// Turn it back on.
	if rec := patch(`{"restartOnFailure":true}`); rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if !sup.RestartOnFailure("hosted") {
		t.Fatal("the supervisor override must turn supervision back on")
	}

	// A frontend app has no process, so the switch is refused.
	putApp(t, reg, "lite", `{"id":"lite","name":"L","kind":"frontend"}`)
	rec = httptest.NewRecorder()
	ServeAppRestartOnFailure(rec, httptest.NewRequest(http.MethodPatch,
		"/api/apps/lite/restart-on-failure", strings.NewReader(`{"restartOnFailure":true}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("frontend app: status %d, want 400", rec.Code)
	}
}
