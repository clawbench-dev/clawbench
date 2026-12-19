package handler

import (
	"errors"
	"net/http"
	"strconv"

	"clawbench/internal/model"
	"clawbench/internal/portregistry"
)

// ServeProxyPorts returns the list of registered forwarded ports with health status.
func ServeProxyPorts(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	if !requireProxyRegistry(w, r) {
		return
	}
	ports := portregistry.ProxyService.ListPorts()
	writeJSON(w, http.StatusOK, map[string]any{"ports": ports})
}

// requireProxyRegistry writes a 503 and reports false when no registry exists.
//
// The registry is created unconditionally at startup (see
// cmd/server/proxy_registry_gate.go) because it is shared by both transports,
// so nil is only reachable if creation itself failed. Every handler on this
// surface used to dereference service.ProxyService directly; each entry point
// keeps this guard so a failed startup answers with a refusal instead of a
// panic (the panic would be a 500 recovered by middleware, not a crash, but
// "port forwarding unavailable" is the honest answer).
func requireProxyRegistry(w http.ResponseWriter, r *http.Request) bool {
	if portregistry.ProxyService == nil {
		writeLocalizedErrorf(w, r, http.StatusServiceUnavailable, "PortForwardUnavailable")
		return false
	}
	return true
}

// ServeProxyPortAction handles GET (list), POST (register), PUT (update) and DELETE (unregister)
// for proxy ports. DELETE uses query parameter: /api/proxy/ports?port=5173
func ServeProxyPortAction(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		ServeProxyPorts(w, r)
	case http.MethodPost:
		registerPort(w, r)
	case http.MethodPut:
		updatePort(w, r)
	case http.MethodDelete:
		unregisterPortByQuery(w, r)
	default:
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

func registerPort(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Port      int    `json:"port"`
		Host      string `json:"host"`
		Name      string `json:"name"`
		Protocol  string `json:"protocol"`
		Direction string `json:"direction"`
		// Source is "auto" only for mappings the client creates on the user's
		// behalf (the localhost-link click handler). Absent/anything else is
		// "manual", which is never reclaimed.
		Source string `json:"source"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	if req.Port <= 0 || req.Port > 65535 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidPortNumber", map[string]any{jsonKeyPort: req.Port})
		return
	}

	if !requireProxyRegistry(w, r) {
		return
	}

	localPort, err := portregistry.ProxyService.RegisterPortWithSource(req.Port, req.Host, req.Name, req.Protocol, req.Direction, req.Source)
	if err != nil {
		writeLocalizedError(w, r, model.Forbidden(err, "AccessDenied"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{jsonKeyStatus: "ok", "localPort": localPort})
}

func updatePort(w http.ResponseWriter, r *http.Request) {
	var req struct {
		LocalPort int    `json:"localPort"`
		Port      int    `json:"port"`
		Host      string `json:"host"`
		Name      string `json:"name"`
		Protocol  string `json:"protocol"`
		Direction string `json:"direction"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	if req.LocalPort <= 0 || req.LocalPort > 65535 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidPortNumber", map[string]any{jsonKeyPort: req.LocalPort})
		return
	}

	if !requireProxyRegistry(w, r) {
		return
	}

	if err := portregistry.ProxyService.UpdatePort(req.LocalPort, req.Port, req.Host, req.Name, req.Protocol, req.Direction); err != nil {
		writeLocalizedError(w, r, model.Forbidden(err, "AccessDenied"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{jsonKeyStatus: "ok"})
}

func unregisterPortByQuery(w http.ResponseWriter, r *http.Request) {
	portStr := r.URL.Query().Get("port")
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidPortInQuery")
		return
	}

	if !requireProxyRegistry(w, r) {
		return
	}

	if err := portregistry.ProxyService.UnregisterPort(port); err != nil {
		writeLocalizedError(w, r, model.NotFound(err, "FileNotFoundShort"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{jsonKeyStatus: "ok"})
}

// ServeProxySetPortEnabled toggles a forwarded port's user-controlled enabled state.
// Body: {"localPort": 8080, "enabled": false}
func ServeProxySetPortEnabled(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPut) {
		return
	}
	var req struct {
		LocalPort int  `json:"localPort"`
		Enabled   bool `json:"enabled"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.LocalPort <= 0 || req.LocalPort > 65535 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidPortNumber", map[string]any{jsonKeyPort: req.LocalPort})
		return
	}
	if !requireProxyRegistry(w, r) {
		return
	}
	if err := portregistry.ProxyService.SetPortEnabled(req.LocalPort, req.Enabled); err != nil {
		writeLocalizedError(w, r, model.NotFound(err, "FileNotFoundShort"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{jsonKeyStatus: "ok"})
}

// ServeProxyRebind moves a forward mapping to a different local listen port.
//
// Body: {"localPort": <current key>, "newLocalPort": <port the client bound>}
//
// The client owns a forward's listener, so when its requested port is already
// occupied locally it binds the next free one and calls this to re-key the
// registry — otherwise DELETE/PUT/enable (all keyed by localPort) and the UI's
// URL would point at a port nothing listens on.
//
// Status: 400 malformed, 404 source unknown (deleted concurrently), 409 the new
// port is already a registered mapping (the client retries with another).
func ServeProxyRebind(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req struct {
		LocalPort    int `json:"localPort"`
		NewLocalPort int `json:"newLocalPort"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.LocalPort <= 0 || req.LocalPort > 65535 || req.NewLocalPort <= 0 || req.NewLocalPort > 65535 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidPortNumber", map[string]any{jsonKeyPort: req.LocalPort})
		return
	}
	if !requireProxyRegistry(w, r) {
		return
	}

	err := portregistry.ProxyService.RebindPort(req.LocalPort, req.NewLocalPort)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, map[string]any{jsonKeyStatus: "ok", "localPort": req.NewLocalPort})
	case errors.Is(err, portregistry.ErrRebindPortNotFound):
		writeLocalizedErrorf(w, r, http.StatusNotFound, "FileNotFoundShort")
	case errors.Is(err, portregistry.ErrRebindTargetTaken):
		// Distinct status so the client can retry with a different port rather
		// than treating it as a permanent failure.
		writeLocalizedErrorf(w, r, http.StatusConflict, "PortAlreadyRegistered")
	default:
		writeLocalizedError(w, r, model.Forbidden(err, "AccessDenied"))
	}
}

// ServeProxyDetect returns auto-detected listening ports on the server.
func ServeProxyDetect(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	if !requireProxyRegistry(w, r) {
		return
	}
	ports := portregistry.ProxyService.DetectListeningPorts()
	writeJSON(w, http.StatusOK, map[string]any{"ports": ports})
}
