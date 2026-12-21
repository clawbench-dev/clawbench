package handler

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"clawbench/internal/deviceaccess"
	"clawbench/internal/middleware"
	"clawbench/internal/service"
)

type connectionNetworkRequest struct {
	Name string `json:"name"`
}

type connectionDeviceRequest struct {
	NetworkID    string   `json:"network_id"`
	Name         string   `json:"name"`
	Kind         string   `json:"kind"`
	Platform     string   `json:"platform"`
	Capabilities []string `json:"capabilities"`
}

type connectionServiceRequest struct {
	ServiceID string `json:"service_id"`
	DeviceID  string `json:"device_id"`
	Name      string `json:"name"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
	Protocol  string `json:"protocol"`
	Enabled   bool   `json:"enabled"`
}

func connectionProjectID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	path := strings.TrimSpace(middleware.GetProjectFromCookie(r))
	if path == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "ProjectNotSelected")
		return 0, false
	}
	id, err := service.ProjectIDForPath(path)
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return 0, false
	}
	return id, true
}

// ServeConnectionNetworks lists networks or creates one for the connection
// manager. Network/device records are installation-wide; service records are
// separately scoped to the active project.
func ServeConnectionNetworks(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items, err := deviceaccess.ListNetworks()
		if err != nil {
			writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"networks": items})
	case http.MethodPost:
		var req connectionNetworkRequest
		if !decodeJSON(w, r, &req) {
			return
		}
		item, err := deviceaccess.CreateNetwork(req.Name)
		if errors.Is(err, deviceaccess.ErrInvalid) {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidInput")
			return
		}
		if err != nil {
			writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"network": item})
	default:
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

// ServeConnectionDevices lists known devices or creates an administrative device
// record. This endpoint does not authenticate a running device; an online
// device must be attached by the device-authentication protocol before it may
// be used as an execution endpoint.
func ServeConnectionDevices(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items, err := deviceaccess.ListDevices()
		if err != nil {
			writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"devices": items})
	case http.MethodPost:
		var req connectionDeviceRequest
		if !decodeJSON(w, r, &req) {
			return
		}
		item, credential, err := deviceaccess.RegisterDeviceCredential(req.NetworkID, req.Name, req.Kind, req.Platform, req.Capabilities)
		if errors.Is(err, deviceaccess.ErrInvalid) {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidInput")
			return
		}
		if errors.Is(err, deviceaccess.ErrNotFound) {
			writeLocalizedErrorf(w, r, http.StatusNotFound, "FileNotFoundShort")
			return
		}
		if err != nil {
			writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"device": item, "credential": credential, "warning": T(r, "ConnectionCredentialShownOnce")})
	case http.MethodDelete:
		deviceID := r.URL.Query().Get("device_id")
		if err := deviceaccess.RevokeDevice(deviceID); errors.Is(err, deviceaccess.ErrNotFound) {
			writeLocalizedErrorf(w, r, http.StatusNotFound, "FileNotFoundShort")
			return
		} else if err != nil {
			writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		// Revocation is immediate: drop the live command channel so a revoked
		// device cannot keep receiving/answering commands.
		deviceaccess.DefaultBroker().Disconnect(deviceID)
		recordConnectionEvent(deviceaccess.ConnectionEvent{
			DeviceID: deviceID, Action: "revoke", Actor: connectionActor(r), OK: true,
		})
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	default:
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

// ServeConnectionEvents lists the recent connection-manager audit rows for the
// active project (plus installation-wide rows: pairing, scanning). It returns
// only metadata — who asked, which device/service, when, and the outcome —
// never any payload of a connection. Optional `device_id` narrows the list to
// one device's own activity (the panel shows that per device).
func ServeConnectionEvents(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	projectID, ok := connectionProjectID(w, r)
	if !ok {
		return
	}
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			limit = n
		}
	}
	events, err := deviceaccess.ListConnectionEventsFor(projectID, r.URL.Query().Get("device_id"), limit)
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events})
}

func ServeConnectionDeviceHeartbeat(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	parts := strings.Fields(r.Header.Get("Authorization"))
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		writeLocalizedErrorf(w, r, http.StatusUnauthorized, "AccessDenied")
		return
	}
	device, err := deviceaccess.AuthenticateDevice(parts[1])
	if errors.Is(err, deviceaccess.ErrNotFound) {
		writeLocalizedErrorf(w, r, http.StatusUnauthorized, "AccessDenied")
		return
	}
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	if err := deviceaccess.TouchDevice(device.ID, device.Generation); err != nil {
		writeLocalizedErrorf(w, r, http.StatusUnauthorized, "AccessDenied")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"device_id": device.ID, "generation": device.Generation, "status": "online"})
}

// ServeConnectionServices lists, registers or deletes services only in the
// active project. Deletion is MCP-confirmed by the registered route guard.
func ServeConnectionServices(w http.ResponseWriter, r *http.Request) {
	projectID, ok := connectionProjectID(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		deviceID := r.URL.Query().Get("device_id")
		if deviceID == "" {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidInput")
			return
		}
		items, err := deviceaccess.ListDeviceServices(projectID, deviceID)
		if err != nil {
			writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"services": items})
	case http.MethodPost:
		var req connectionServiceRequest
		if !decodeJSON(w, r, &req) {
			return
		}
		item, err := deviceaccess.RegisterService(projectID, req.DeviceID, req.Name, req.Host, req.Port, req.Protocol)
		if errors.Is(err, deviceaccess.ErrInvalid) {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidInput")
			return
		}
		if errors.Is(err, deviceaccess.ErrNotFound) {
			writeLocalizedErrorf(w, r, http.StatusNotFound, "FileNotFoundShort")
			return
		}
		if err != nil {
			writeLocalizedErrorf(w, r, http.StatusConflict, "AccessDenied")
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"service": item})
	case http.MethodPut:
		var req connectionServiceRequest
		if !decodeJSON(w, r, &req) {
			return
		}
		item, err := deviceaccess.UpdateDeviceService(projectID, req.ServiceID, req.Name, req.Host, req.Port, req.Protocol, req.Enabled)
		if errors.Is(err, deviceaccess.ErrInvalid) {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidInput")
			return
		}
		if errors.Is(err, deviceaccess.ErrNotFound) {
			writeLocalizedErrorf(w, r, http.StatusNotFound, "FileNotFoundShort")
			return
		}
		if err != nil {
			writeLocalizedErrorf(w, r, http.StatusConflict, "AccessDenied")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"service": item})
	case http.MethodDelete:
		serviceID := r.URL.Query().Get("service_id")
		if err := deviceaccess.DeleteDeviceService(projectID, serviceID); errors.Is(err, deviceaccess.ErrNotFound) {
			writeLocalizedErrorf(w, r, http.StatusNotFound, "FileNotFoundShort")
			return
		} else if err != nil {
			writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	default:
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}
