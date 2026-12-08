package handler

import (
	"context"
	"fmt"
	"net/http"

	"clawbench/internal/model"
)

// FeishuLoginView is the JSON snapshot of one Feishu QR registration session.
//
// It mirrors the push engine's snapshot field for field, but lives in handler so
// this package does not have to import internal/push/* (the push backends call
// into service, which handler sits on top of). main.go adapts the real engine to
// the interface below.
//
// Deliberately contains no AppSecret: the QR flow only ever returns progress,
// never credentials.
type FeishuLoginView struct {
	LoginID   string `json:"login_id"`
	State     string `json:"state"` // waiting | success | failed | expired | cancelled
	QRURL     string `json:"qr_url"`
	Message   string `json:"message"`
	Error     string `json:"error"`
	ExpiresAt int64  `json:"expires_at"` // unix milliseconds
}

// FeishuLoginService is the QR registration engine, injected from main.go.
type FeishuLoginService interface {
	// Start begins a registration or returns the one already in flight.
	Start(ctx context.Context) FeishuLoginView
	// Poll returns the current snapshot, or false for an unknown session.
	Poll(id string) (FeishuLoginView, bool)
	// Cancel aborts a registration. Idempotent.
	Cancel(id string)
}

var feishuLoginSvc FeishuLoginService

// SetFeishuLoginService registers the QR registration engine (main.go).
func SetFeishuLoginService(s FeishuLoginService) { feishuLoginSvc = s }

// ServeFeishuLogin handles /api/push/feishu/login.
//
//	POST   → start (or resume) a registration, 202 + snapshot
//	GET    → poll by ?id=, 200 + snapshot, 404 when the session is gone
//	DELETE → cancel by ?id=, 204 (idempotent)
func ServeFeishuLogin(w http.ResponseWriter, r *http.Request) {
	if feishuLoginSvc == nil {
		writeLocalizedErrorf(w, r, http.StatusServiceUnavailable, "InternalError", nil)
		return
	}

	switch r.Method {
	case http.MethodPost:
		view := feishuLoginSvc.Start(r.Context())
		writeJSON(w, http.StatusAccepted, view)

	case http.MethodGet:
		id := r.URL.Query().Get("id")
		if id == "" {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest", nil)
			return
		}
		view, ok := feishuLoginSvc.Poll(id)
		if !ok {
			// Reaped or restarted: the client must start a fresh flow instead
			// of polling a dead id forever.
			writeLocalizedErrorf(w, r, http.StatusNotFound, "NotFound", nil)
			return
		}
		writeJSON(w, http.StatusOK, view)

	case http.MethodDelete:
		feishuLoginSvc.Cancel(r.URL.Query().Get("id"))
		w.WriteHeader(http.StatusNoContent)

	default:
		w.Header().Set("Allow", "POST, GET, DELETE")
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed", nil)
		return
	}
}

// FeishuCredentials is the outcome of a completed QR scan, in handler-local
// terms. Engine-owned types never cross into this package.
type FeishuCredentials struct {
	AppID     string
	AppSecret string
}

// PersistFeishuLogin stores the credentials produced by a QR scan.
//
// Mirrors PersistDingTalkLogin: mutate the in-memory config, write the YAML, and
// restore the snapshot if the write fails so memory and disk cannot diverge.
// Applying the new credentials to a live manager is the caller's job (main.go
// calls handler.TriggerReconfigure after this returns). TriggerReconfigure
// re-acquires configMutex, so it must never be called from inside the write path
// below.
//
// push_mode is deliberately NOT switched: unlike DingTalk, where the scan is the
// only way to fill the config, a user may be running native push and only want
// the credentials ready. The panel's own switch decides whether to enable it.
func PersistFeishuLogin(creds FeishuCredentials) error {
	return persistFeishuCredentials(creds)
}

// persistFeishuCredentials is the locked write path.
func persistFeishuCredentials(creds FeishuCredentials) error {
	configMutex.Lock()
	defer configMutex.Unlock()

	snapshot := model.ConfigInstance

	model.ConfigInstance.Feishu.AppID = creds.AppID
	model.ConfigInstance.Feishu.AppSecret = creds.AppSecret

	patch := map[string]any{
		feishuSectionKey: map[string]any{
			"app_id":     creds.AppID,
			"app_secret": creds.AppSecret,
		},
	}
	if err := writeConfigYAML(patch); err != nil {
		model.ConfigInstance = snapshot
		return fmt.Errorf("persist feishu credentials: %w", err)
	}
	return nil
}

// feishuSectionKey names the config section once: the same literal is asserted
// by the handler tests, and goconst treats a repeated literal as a missing
// constant.
const feishuSectionKey = "feishu"
