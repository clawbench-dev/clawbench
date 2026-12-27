//nolint:goconst // JSON response field names are domain strings, not config constants
package handler

import (
	"errors"
	"net/http"
	"strings"

	"clawbench/internal/deviceaccess"
	"clawbench/internal/portregistry"
)

// ServeConnectionDevices lists known bridge devices, renames one, or deletes
// one. Deleting sets revoked and drops the live channel; a native client that
// reconnects registers itself again and reappears in the list.
func ServeConnectionDevices(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		items, err := deviceaccess.ListDevices()
		if err != nil {
			writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"devices": items})
	case http.MethodPut:
		// Rename: the name is only a display label (ID, credential, mappings
		// and the live channel are untouched). A user-chosen name wins over
		// the name a client reports on reconnect.
		var req connectionRenameRequest
		if !decodeJSON(w, r, &req) {
			return
		}
		device, err := deviceaccess.RenameDevice(req.DeviceID, req.Name)
		switch {
		case errors.Is(err, deviceaccess.ErrInvalid):
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidInput")
			return
		case errors.Is(err, deviceaccess.ErrNotFound):
			writeLocalizedErrorf(w, r, http.StatusNotFound, "ConnectionDeviceNotFound")
			return
		case err != nil:
			writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"device": device})
	case http.MethodDelete:
		deviceID := r.URL.Query().Get("device_id")
		err := deviceaccess.RevokeDevice(deviceID)
		switch {
		case errors.Is(err, deviceaccess.ErrNotFound):
			writeLocalizedErrorf(w, r, http.StatusNotFound, "ConnectionDeviceNotFound")
			return
		case err != nil:
			writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		// Revocation is immediate: drop the live command channel so a revoked
		// device cannot keep receiving/answering commands.
		deviceaccess.DefaultBroker().Disconnect(deviceID)
		// The mappings that pointed at it go with it: with the device gone
		// nothing is behind them, and a reverse bridge mapping's loopback
		// listener would stay bound (and report active) forever. A native
		// client that reconnects comes back without them.
		removed := make([]int, 0)
		if portregistry.ProxyService != nil {
			removed = portregistry.ProxyService.UnregisterPortsForDevice(deviceID)
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "removed_mappings": removed})
	default:
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

type connectionRenameRequest struct {
	DeviceID string `json:"device_id"`
	Name     string `json:"name"`
}

type connectionReconnectRequest struct {
	DeviceID string `json:"device_id"`
}

// ServeConnectionDeviceReconnect drops a bridge's live command channel so the
// client dials again. Unlike revoke it keeps the device record and credential
// valid (a native client re-registers on its own; a standalone bridge reconnects
// with its stored credential). Used by the "Reconnect" action on a bridge card.
func ServeConnectionDeviceReconnect(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req connectionReconnectRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	deviceID := strings.TrimSpace(req.DeviceID)
	if deviceID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidInput")
		return
	}
	device, err := deviceaccess.GetDevice(deviceID)
	if errors.Is(err, deviceaccess.ErrNotFound) || (err == nil && device.Revoked) {
		writeLocalizedErrorf(w, r, http.StatusNotFound, "ConnectionDeviceNotFound")
		return
	}
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	deviceaccess.DefaultBroker().Disconnect(deviceID)
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "device_id": deviceID})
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
