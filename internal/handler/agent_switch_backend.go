package handler

import (
	"errors"
	"net/http"
	"strings"

	"clawbench/internal/model"
	"clawbench/internal/service"
)

// serveAgentSwitchBackend handles POST /api/agents/{id}/switch-backend.
//
// The agent keeps its id, name, persona and app source; only the AI backend and
// its backend-specific state change. The service does the swap in one
// transaction and resets every conversation to rebuild from chat history.
func serveAgentSwitchBackend(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/agents/")
	agentID := strings.TrimSuffix(path, "/switch-backend")
	if !isValidAgentID(agentID) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}

	var req struct {
		Backend string `json:"backend"`
		// HarnessID names one specific instance (a vendor can have several);
		// Backend names a vendor and lands on its default instance.
		HarnessID  string `json:"harness_id"`
		AcpCommand string `json:"acp_command"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	configMutex.Lock()
	defer configMutex.Unlock()

	if model.GetAgent(agentID) == nil {
		writeLocalizedErrorf(w, r, http.StatusNotFound, "AgentNotFound")
		return
	}

	updated, err := service.SwitchAgentBackend(r.Context(), service.SwitchBackendInput{
		AgentID:    agentID,
		Backend:    req.Backend,
		HarnessID:  req.HarnessID,
		AcpCommand: req.AcpCommand,
	})
	if err != nil {
		switch {
		case errors.Is(err, service.ErrAgentHasRunningSessions):
			writeLocalizedErrorf(w, r, http.StatusConflict, "AgentHasRunningSessions")
		default:
			// The reasons are specific and actionable ("unknown backend",
			// "custom ACP backend requires a command"). A generic 500 would
			// make the dialog look broken.
			writeJSON(w, http.StatusBadRequest, map[string]string{strReqError: err.Error()})
		}
		return
	}
	// The probe bookkeeping lives in this package, not in the service: the
	// service cleared the persisted capability and the registry record, and this
	// drops what the handler remembers about the OLD backend's probe (a failure
	// message naming its login command, a leftover in-flight slot, the attempt
	// counter the client keys its dismissal on).
	resetAutoProbeBookkeeping(agentID)
	writeJSON(w, http.StatusOK, updated)
}
