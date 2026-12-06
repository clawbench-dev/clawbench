package handler

import (
	"context"
	"fmt"
	"net/http"

	"clawbench/internal/model"
)

// DingTalkLoginView is the JSON snapshot of one DingTalk QR registration
// session. It mirrors the push engine's snapshot field for field, but lives in
// handler so this package does not have to import internal/push/* (the push
// backends call into service, which handler sits on top of). main.go adapts the
// real engine to the interface below.
//
// Deliberately contains no AppKey/AppSecret/AgentID: the QR flow only ever
// returns progress, never credentials.
type DingTalkLoginView struct {
	LoginID        string `json:"login_id"`
	State          string `json:"state"` // waiting | success | failed | expired
	QRURL          string `json:"qr_url"`
	Stage          string `json:"stage"`
	Message        string `json:"message"`
	Error          string `json:"error"`
	ExpiresAt      int64  `json:"expires_at"` // unix milliseconds
	PollIntervalMs int    `json:"poll_interval_ms"`
}

// DingTalkLoginService is the QR registration engine, injected from main.go.
type DingTalkLoginService interface {
	// Start begins a registration or returns the one already in flight.
	Start(ctx context.Context) DingTalkLoginView
	// Poll returns the current snapshot, or false for an unknown session.
	Poll(id string) (DingTalkLoginView, bool)
	// Cancel aborts a registration. Idempotent.
	Cancel(id string)
}

var dingTalkLoginSvc DingTalkLoginService

// SetDingTalkLoginService registers the QR registration engine (main.go).
func SetDingTalkLoginService(s DingTalkLoginService) { dingTalkLoginSvc = s }

// ServeDingTalkLogin handles /api/push/dingtalk/login.
//
//	POST   → start (or resume) a registration, 202 + snapshot
//	GET    → poll by ?id=, 200 + snapshot, 404 when the session is gone
//	DELETE → cancel by ?id=, 204 (idempotent)
func ServeDingTalkLogin(w http.ResponseWriter, r *http.Request) {
	if dingTalkLoginSvc == nil {
		writeLocalizedErrorf(w, r, http.StatusServiceUnavailable, "InternalError", nil)
		return
	}

	switch r.Method {
	case http.MethodPost:
		view := dingTalkLoginSvc.Start(r.Context())
		writeJSON(w, http.StatusAccepted, view)

	case http.MethodGet:
		id := r.URL.Query().Get("id")
		if id == "" {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest", nil)
			return
		}
		view, ok := dingTalkLoginSvc.Poll(id)
		if !ok {
			// Reaped or restarted: the client must start a fresh flow instead
			// of polling a dead id forever.
			writeLocalizedErrorf(w, r, http.StatusNotFound, "NotFound", nil)
			return
		}
		writeJSON(w, http.StatusOK, view)

	case http.MethodDelete:
		dingTalkLoginSvc.Cancel(r.URL.Query().Get("id"))
		w.WriteHeader(http.StatusNoContent)

	default:
		w.Header().Set("Allow", "POST, GET, DELETE")
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed", nil)
	}
}

// DingTalkCredentials is the outcome of a completed QR scan, in handler-local
// terms. Engine-owned types never cross into this package.
type DingTalkCredentials struct {
	AppKey    string
	AppSecret string
	AgentID   int64
}

// Config keys and the channel's mode value, named once: the same literals are
// asserted by the handler tests, and goconst treats a repeated literal as a
// missing constant.
const (
	dingTalkSectionKey = "dingtalk"
	configKeyPushMode  = "push_mode"
	configKeyEnabled   = "enabled"
)

// PersistDingTalkLogin stores the credentials produced by a QR scan.
//
// It only writes the in-memory config and config.yaml; applying the new
// credentials to a live manager is the caller's job (main.go calls
// handler.TriggerReconfigure after this returns). TriggerReconfigure re-acquires
// configMutex, so it must never be called from inside the write path below.
// On a write failure the in-memory snapshot is rolled back.
func PersistDingTalkLogin(creds DingTalkCredentials) error {
	return persistDingTalkCredentials(creds)
}

// persistDingTalkCredentials is the locked write path. Mirrors
// persistWeChatCredentials: mutate the in-memory config, write the YAML, and
// restore the snapshot if the write fails so memory and disk cannot diverge.
func persistDingTalkCredentials(creds DingTalkCredentials) error {
	configMutex.Lock()
	defer configMutex.Unlock()

	snapshot := model.ConfigInstance

	model.ConfigInstance.DingTalk.AppKey = creds.AppKey
	model.ConfigInstance.DingTalk.AppSecret = creds.AppSecret
	model.ConfigInstance.DingTalk.Enabled = true
	model.ConfigInstance.PushMode = dingTalkSectionKey

	patchDingTalk := map[string]any{
		configKeyEnabled: true,
		"app_key":        creds.AppKey,
		"app_secret":     creds.AppSecret,
	}
	// AgentID == 0 means the scan could not supply one — keep whatever the
	// user already configured, both in memory and on disk.
	if creds.AgentID != 0 {
		model.ConfigInstance.DingTalk.AgentID = creds.AgentID
		patchDingTalk["agent_id"] = creds.AgentID
	}

	patch := map[string]any{
		configKeyPushMode:  dingTalkSectionKey,
		dingTalkSectionKey: patchDingTalk,
	}
	if err := writeConfigYAML(patch); err != nil {
		model.ConfigInstance = snapshot
		return fmt.Errorf("persist dingtalk credentials: %w", err)
	}
	return nil
}
