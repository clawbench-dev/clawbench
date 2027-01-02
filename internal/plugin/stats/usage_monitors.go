package stats

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"clawbench/internal/httpx"
	"clawbench/internal/providerusage"
	"clawbench/internal/service"
	"clawbench/internal/ws"
)

// jsonBodyKey 是通知事件里正文的键名（本文件多处拼装事件体）。
const jsonBodyKey = "body"

// StartUsageMonitors wires notifications and starts the background refresh
// loop. Called from the stats plugin's Start.
func StartUsageMonitors() {
	providerusage.SetNotifyFunc(func(mon *providerusage.Monitor, stage, title, body string, snap *providerusage.Snapshot) {
		eventID := ws.GenerateEventID()
		service.RecordUsageNotification(eventID, stage, title, body)
		if mgr := ws.GetManager(); mgr != nil {
			mgr.BroadcastEvent(ws.ServerMessage{
				Type:  ws.MessageTypeEvent,
				Event: service.UsageMonitorEventType,
				Data: map[string]any{
					"title":      title,
					jsonBodyKey:  body,
					"status":     stage,
					"monitor_id": mon.ID,
					"monitor":    mon.Name,
				},
			})
		}
	})
	providerusage.Start()
}

// StopUsageMonitors stops the background refresh loop.
func StopUsageMonitors() {
	providerusage.Stop()
}

type monitorRequest struct {
	Name            string  `json:"name"`
	Provider        string  `json:"provider"`
	Command         string  `json:"command"`
	Secret          *string `json:"secret"`
	ClearSecret     bool    `json:"clearSecret"`
	IntervalSeconds *int    `json:"intervalSeconds"`
	TimeoutSeconds  *int    `json:"timeoutSeconds"`
	Enabled         *bool   `json:"enabled"`
	NotifyThreshold *int    `json:"notifyThreshold"`
	NotifyExhausted *bool   `json:"notifyExhausted"`
}

func writeMonitorError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, providerusage.ErrNotFound):
		httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
	case errors.Is(err, providerusage.ErrNameTaken):
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest", map[string]any{detailKey: "name_taken"})
	case errors.Is(err, providerusage.ErrInvalid):
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest", map[string]any{detailKey: err.Error()})
	default:
		slog.Warn("handler: usage monitor request failed", "err", err)
		httpx.WriteLocalizedError(w, r, err)
	}
}

// ServeUsageMonitors handles GET (list + providers) and POST (create).
func ServeUsageMonitors(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		views, err := providerusage.ListViews()
		if err != nil {
			writeMonitorError(w, r, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"monitors":  views,
			"providers": providerusage.ListBuiltinProviders(),
		})
	case http.MethodPost:
		serveUsageMonitorCreate(w, r)
	default:
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

func serveUsageMonitorCreate(w http.ResponseWriter, r *http.Request) {
	var req monitorRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest", map[string]any{detailKey: "body"})
		return
	}
	mon := providerusage.Monitor{
		Name:            req.Name,
		Provider:        req.Provider,
		Command:         req.Command,
		IntervalSeconds: providerusage.DefaultIntervalSeconds,
		TimeoutSeconds:  providerusage.DefaultTimeoutSeconds,
		Enabled:         true,
		NotifyThreshold: providerusage.DefaultNotifyThreshold,
		NotifyExhausted: true,
	}
	if req.Secret != nil {
		mon.Secret = *req.Secret
	}
	if req.IntervalSeconds != nil {
		mon.IntervalSeconds = *req.IntervalSeconds
	}
	if req.TimeoutSeconds != nil {
		mon.TimeoutSeconds = *req.TimeoutSeconds
	}
	if req.Enabled != nil {
		mon.Enabled = *req.Enabled
	}
	if req.NotifyThreshold != nil {
		mon.NotifyThreshold = *req.NotifyThreshold
	}
	if req.NotifyExhausted != nil {
		mon.NotifyExhausted = *req.NotifyExhausted
	}
	created, err := providerusage.CreateMonitor(mon)
	if err != nil {
		writeMonitorError(w, r, err)
		return
	}
	if created.Enabled {
		providerusage.RequestRefresh(created.ID)
	}
	view, err := providerusage.GetView(created.ID)
	if err != nil {
		writeMonitorError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, view)
}

// ServeUsageMonitorSubRoutes handles /api/usage/monitors/{id} and the fixed
// sub-resources (/providers, /test, /{id}/refresh).
func ServeUsageMonitorSubRoutes(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/usage/monitors/")
	if serveUsageMonitorFixedRoute(w, r, path) {
		return
	}
	if idPart, sub, found := strings.Cut(path, "/"); found {
		serveUsageMonitorRefresh(w, r, idPart, sub)
		return
	}
	id, err := strconv.ParseInt(path, 10, 64)
	if err != nil || id <= 0 {
		httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		return
	}
	serveUsageMonitorByID(w, r, id)
}

// serveUsageMonitorFixedRoute handles the non-id routes (providers / test).
func serveUsageMonitorFixedRoute(w http.ResponseWriter, r *http.Request, path string) bool {
	switch path {
	case "providers":
		if !httpx.RequireMethod(w, r, http.MethodGet) {
			return true
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"providers": providerusage.ListBuiltinProviders()})
		return true
	case "test":
		if !httpx.RequireMethod(w, r, http.MethodPost) {
			return true
		}
		var req providerusage.TestRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest", map[string]any{detailKey: "body"})
			return true
		}
		snap, err := providerusage.TestMonitor(r.Context(), req)
		if err != nil {
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
			return true
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "snapshot": snap})
		return true
	}
	return false
}

// serveUsageMonitorRefresh handles /{id}/refresh (the only sub-resource).
func serveUsageMonitorRefresh(w http.ResponseWriter, r *http.Request, idPart, sub string) {
	if sub != "refresh" {
		httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		return
	}
	id, err := strconv.ParseInt(idPart, 10, 64)
	if err != nil || id <= 0 {
		httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		return
	}
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	view, err := providerusage.RefreshMonitor(r.Context(), id)
	if err != nil {
		writeMonitorError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, view)
}

// serveUsageMonitorByID dispatches one monitor's GET/PUT/PATCH/DELETE.
func serveUsageMonitorByID(w http.ResponseWriter, r *http.Request, id int64) {
	switch r.Method {
	case http.MethodGet:
		view, err := providerusage.GetView(id)
		if err != nil {
			writeMonitorError(w, r, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, view)
	case http.MethodPut, http.MethodPatch:
		serveUsageMonitorUpdate(w, r, id)
	case http.MethodDelete:
		if err := providerusage.DeleteMonitor(id); err != nil {
			writeMonitorError(w, r, err)
			return
		}
		providerusage.RemoveSnapshot(id)
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

func serveUsageMonitorUpdate(w http.ResponseWriter, r *http.Request, id int64) {
	var req monitorRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest", map[string]any{detailKey: "body"})
		return
	}
	// PUT/PATCH are both partial updates here: omitted fields keep their stored
	// values. The frontend edits one monitor at a time and always sends the
	// fields it knows; secret is only sent when changed.
	cur, err := providerusage.GetMonitor(id)
	if err != nil {
		writeMonitorError(w, r, err)
		return
	}
	patch := providerusage.MonitorPatch{
		IntervalSeconds: req.IntervalSeconds,
		TimeoutSeconds:  req.TimeoutSeconds,
		Enabled:         req.Enabled,
		NotifyThreshold: req.NotifyThreshold,
		NotifyExhausted: req.NotifyExhausted,
		ClearSecret:     req.ClearSecret,
	}
	if req.Name != "" {
		patch.Name = &req.Name
	}
	if req.Provider != "" {
		patch.Provider = &req.Provider
	}
	if req.Command != "" {
		patch.Command = &req.Command
	}
	if req.Secret != nil {
		patch.Secret = req.Secret
	}
	updated, err := providerusage.UpdateMonitor(id, patch)
	if err != nil {
		writeMonitorError(w, r, err)
		return
	}
	if cur.Enabled != updated.Enabled && !updated.Enabled {
		providerusage.RemoveSnapshot(id)
	}
	if updated.Enabled {
		providerusage.Invalidate(id)
		providerusage.RequestRefresh(id)
	}
	view, err := providerusage.GetView(id)
	if err != nil {
		writeMonitorError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, view)
}
