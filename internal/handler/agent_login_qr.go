package handler

import (
	"errors"
	"net/http"
	"strings"

	"clawbench/internal/model"
	"clawbench/internal/service"
)

// ServeBackendLoginQR handles /api/backends/{id}/login/qr — the in-app QR
// sign-in for backends whose CLI can print a scannable code.
//
//	POST   start (or return the already-running) sign-in
//	GET    poll the current state, including the image once it exists
//	DELETE cancel a pending sign-in
//
// Keyed by BACKEND, not agent: the credential belongs to the CLI on this
// machine, so every agent of that backend shares one account. The command is
// looked up in the registry and never accepted from the request, for the same
// reason as POST /api/backends/{id}/install.
func ServeBackendLoginQR(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/backends/")
	backendID := strings.TrimSuffix(path, "/login/qr")

	spec := model.FindSpecByBackend(backendID)
	if spec == nil || spec.ID != backendID {
		writeLocalizedErrorf(w, r, http.StatusNotFound, "BackendNotFound")
		return
	}
	if strings.TrimSpace(spec.QRLoginCmd) == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "QRLoginUnavailable")
		return
	}

	switch r.Method {
	case http.MethodPost:
		status, err := service.StartAgentQRLogin(spec.ID, spec.QRLoginCmd)
		if err != nil {
			if errors.Is(err, service.ErrAgentQRLoginUnavailable) {
				writeLocalizedErrorf(w, r, http.StatusBadRequest, "QRLoginUnavailable")
				return
			}
			writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		writeJSON(w, http.StatusOK, status)
	case http.MethodGet:
		status, ok := service.GetAgentQRLogin(spec.ID)
		if !ok {
			// No attempt in this process: a well-defined idle state is easier for
			// the client than a 404 that it has to translate into one.
			writeJSON(w, http.StatusOK, service.AgentQRLoginStatus{Backend: spec.ID, State: service.AgentQRLoginIdle})
			return
		}
		writeJSON(w, http.StatusOK, status)
	case http.MethodDelete:
		service.CancelAgentQRLogin(spec.ID)
		status, ok := service.GetAgentQRLogin(spec.ID)
		if !ok {
			writeJSON(w, http.StatusOK, service.AgentQRLoginStatus{Backend: spec.ID, State: service.AgentQRLoginIdle})
			return
		}
		writeJSON(w, http.StatusOK, status)
	default:
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}
