package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Every capability entry shares serveAppCapability: a non-POST is refused with
// 405 before anything else runs, and a POST without a declared capability is
// refused with 403. Both guards must stay wired for each entry the helper
// backs.
func TestServeAppCapability_Guards(t *testing.T) {
	_, reg := setupAppHost(t)
	frontendApp(t, reg, `[]`)

	entries := []struct {
		name   string
		path   string
		handle http.HandlerFunc
	}{
		{"share", "/api/apps/_share", ServeAppShare},
		{"script", "/api/apps/_script", ServeAppScript},
		{"chat_inject", "/api/apps/_chat/inject", ServeAppChatInject},
		{"file_read", "/api/apps/_read", ServeAppFileRead},
		{"file_write", "/api/apps/_write", ServeAppFileWrite},
		{"task_create", "/api/apps/_task", ServeAppTaskCreate},
		{"notify", "/api/apps/_notify", ServeAppNotify},
		{"self", "/api/apps/_self", ServeAppSelf},
		{"file_list", "/api/apps/_list", ServeAppFileList},
		{"fetch", "/api/apps/_fetch", ServeAppFetch},
	}
	for _, e := range entries {
		t.Run(e.name+"/non-POST is 405", func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, e.path, http.NoBody)
			e.handle(w, r)
			if w.Code != http.StatusMethodNotAllowed {
				t.Errorf("status = %d, want 405", w.Code)
			}
		})
		t.Run(e.name+"/undeclared capability is 403", func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, e.path, strings.NewReader(`{"appId":"x"}`))
			r.Header.Set("Content-Type", "application/json")
			e.handle(w, r)
			if w.Code != http.StatusForbidden {
				t.Errorf("status = %d, want 403: %s", w.Code, w.Body.String())
			}
		})
	}
}
