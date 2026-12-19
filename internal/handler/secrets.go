package handler

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"clawbench/internal/secretstore"
)

// ServeSecrets handles GET (list metadata) and POST (create) on /api/secrets.
// Credential values are write-only: no endpoint ever returns a stored value.
func ServeSecrets(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		list, err := secretstore.List()
		if err != nil {
			slog.Error("failed to list secrets", slog.String("error", err.Error()))
			writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		if list == nil {
			list = []secretstore.Meta{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"secrets": list})

	case http.MethodPost:
		var req struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Value       string `json:"value"`
		}
		if !decodeJSON(w, r, &req) {
			return
		}
		req.Name = strings.TrimSpace(req.Name)
		req.Description = strings.TrimSpace(req.Description)
		if err := secretstore.Create(req.Name, req.Description, req.Value); err != nil {
			writeSecretError(w, r, err)
			return
		}
		meta, err := secretstore.GetMeta(req.Name)
		if err != nil {
			writeSecretError(w, r, err)
			return
		}
		writeJSON(w, http.StatusCreated, meta)

	default:
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

// ServeSecretRotate handles POST /api/secrets/rotate-key: generate a new master
// key, re-encrypt every stored credential under it, and retire the old key. The
// values never leave the store; the response only says how many credentials
// were re-encrypted.
func ServeSecretRotate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
		return
	}
	rotated, err := secretstore.Rotate()
	if err != nil {
		slog.Error("credential key rotation failed", slog.String("error", err.Error()))
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	slog.Info("credential master key rotated", slog.Int("credentials", rotated))
	writeJSON(w, http.StatusOK, map[string]any{"rotated": rotated})
}

// ServeSecretSubRoutes handles PUT (edit/rename/reset value) and DELETE on
// /api/secrets/{name}. The path carries the CURRENT name; a rename in the body
// moves the row.
func ServeSecretSubRoutes(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/secrets/"), "/")
	if name == "" || strings.Contains(name, "/") {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidSecretName")
		return
	}

	switch r.Method {
	case http.MethodPut:
		var req struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Value       string `json:"value"`
		}
		if !decodeJSON(w, r, &req) {
			return
		}
		req.Name = strings.TrimSpace(req.Name)
		req.Description = strings.TrimSpace(req.Description)
		if err := secretstore.Update(name, req.Name, req.Description, req.Value); err != nil {
			writeSecretError(w, r, err)
			return
		}
		meta, err := secretstore.GetMeta(req.Name)
		if err != nil {
			writeSecretError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, meta)

	case http.MethodDelete:
		if err := secretstore.Delete(name); err != nil {
			slog.Error("failed to delete secret", slog.String("name", name), slog.String("error", err.Error()))
			writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true}) //nolint:goconst // shared success envelope used across handlers

	default:
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

// writeSecretError maps secretstore validation errors to HTTP statuses. The
// validation message from the store is deliberately not echoed: clients show
// localized text keyed off msgKey.
func writeSecretError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, secretstore.ErrInvalidName):
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidSecretName")
	case errors.Is(err, secretstore.ErrReservedName):
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "ReservedSecretName")
	case errors.Is(err, secretstore.ErrInvalidValue):
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidSecretValue")
	case errors.Is(err, secretstore.ErrNameExists):
		writeLocalizedErrorf(w, r, http.StatusConflict, "SecretNameExists")
	case errors.Is(err, secretstore.ErrNotFound):
		writeLocalizedErrorf(w, r, http.StatusNotFound, "SecretNotFound")
	default:
		slog.Error("secret operation failed", slog.String("error", err.Error()))
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
	}
}
