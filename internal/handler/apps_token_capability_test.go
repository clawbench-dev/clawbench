package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clawbench/internal/service"
	"clawbench/internal/store"
)

// A backend app calls these routes with its own token, and the token must carry
// the capability: an app that never declared notify.write must not be able to
// put a card in front of the user. The browser path is deliberately unchecked
// (it is the platform's own UI), which is why this needs its own case — the
// existing notify tests all go through the browser-shaped request.

func TestServeAppNotify_TokenWithoutCapabilityIsRefused(t *testing.T) {
	_, reg := setupAppHost(t)
	frontendApp(t, reg, `[]`) // no notify.write

	db, err := service.InitInMemoryDB()
	if err != nil {
		t.Fatalf("in-memory db: %v", err)
	}
	if _, err := db.Exec(service.NotificationsDDL); err != nil {
		t.Fatalf("notifications ddl: %v", err)
	}
	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		cleanup()
		_ = db.Close()
	})

	r := httptest.NewRequest(http.MethodPost, "/api/apps/_notify",
		strings.NewReader(`{"title":"t","body":"b"}`))
	r.Header.Set(appCapabilityHeader, appHost.Tokens.Issue("lite", t.TempDir()))
	w := httptest.NewRecorder()
	ServeAppNotify(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (%s)", w.Code, w.Body.String())
	}
}

func TestServeAppNotify_TokenWithCapabilityIsAccepted(t *testing.T) {
	_, reg := setupAppHost(t)
	frontendApp(t, reg, `["notify.write"]`)

	db, err := service.InitInMemoryDB()
	if err != nil {
		t.Fatalf("in-memory db: %v", err)
	}
	if _, err := db.Exec(service.NotificationsDDL); err != nil {
		t.Fatalf("notifications ddl: %v", err)
	}
	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		cleanup()
		_ = db.Close()
	})

	r := httptest.NewRequest(http.MethodPost, "/api/apps/_notify",
		strings.NewReader(`{"title":"t","body":"b","eventId":"e-token"}`))
	r.Header.Set(appCapabilityHeader, appHost.Tokens.Issue("lite", t.TempDir()))
	w := httptest.NewRecorder()
	ServeAppNotify(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"stored":true`) {
		t.Fatalf("status = %d (%s)", w.Code, w.Body.String())
	}
}

// Same rule on the inject route: a backend app without chat.inject cannot put
// text into the user's input box.
func TestServeAppChatInject_TokenWithoutCapabilityIsRefused(t *testing.T) {
	_, reg := setupAppHost(t)
	frontendApp(t, reg, `[]`)

	r := httptest.NewRequest(http.MethodPost, "/api/apps/_chat/inject",
		strings.NewReader(`{"text":"hello"}`))
	r.Header.Set(appCapabilityHeader, appHost.Tokens.Issue("lite", t.TempDir()))
	w := httptest.NewRecorder()
	ServeAppChatInject(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (%s)", w.Code, w.Body.String())
	}
}

// A token for app A naming app B in the body is refused before any capability
// check: otherwise A could run work in B's workspace on the same machine.
func TestServeAppChatInject_TokenCannotActForAnotherApp(t *testing.T) {
	_, reg := setupAppHost(t)
	frontendApp(t, reg, `["chat.inject"]`)
	putApp(t, reg, "other", `{"id":"other","name":"other","kind":"frontend","capabilities":["chat.inject"]}`)

	r := httptest.NewRequest(http.MethodPost, "/api/apps/_chat/inject",
		strings.NewReader(`{"appId":"other","text":"hello"}`))
	r.Header.Set(appCapabilityHeader, appHost.Tokens.Issue("lite", t.TempDir()))
	w := httptest.NewRecorder()
	ServeAppChatInject(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (%s)", w.Code, w.Body.String())
	}
}
