//nolint:goconst // JSON response field names are domain strings, not config constants
package terminal

import (
	"log/slog"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"clawbench/internal/httpx"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/quickaccess"
	"clawbench/internal/terminal"
)

// terminalMgr is set via SetTerminalManager during startup.
// Access is protected by terminalMgrMu for hot-reload safety.
var (
	terminalMgr   *terminal.Manager
	terminalMgrMu sync.RWMutex
)

// SetTerminalManager sets the terminal manager for handlers.
// Goroutine-safe: concurrent handler reads are protected by RWMutex.
//
// Also wires command-history capture: the terminal package cannot call into
// service itself (service imports terminal for the history-file parsers), so
// the sink is injected here. Both creation sites — startup and hot reload —
// go through this function, so neither can forget it.
func SetTerminalManager(m *terminal.Manager) {
	if m != nil {
		m.SetCommandRecorder(func(projectPath, command string) {
			if _, err := terminal.RecordTerminalCommand(command, projectPath); err != nil {
				slog.Warn("terminal: failed to record command", slog.String("error", err.Error()))
			}
		})
	}
	terminalMgrMu.Lock()
	terminalMgr = m
	terminalMgrMu.Unlock()
}

// GetTerminalManager returns the current terminal manager (may be nil if disabled).
// Goroutine-safe for concurrent reads.
func GetTerminalManager() *terminal.Manager {
	terminalMgrMu.RLock()
	m := terminalMgr
	terminalMgrMu.RUnlock()
	return m
}

// resolveTerminalCwd resolves the terminal's working directory from the "cwd"
// query parameter. An empty value defaults to the project root. A relative
// value resolves against the project root via ValidatePath; an absolute value
// is a project-external directory used directly once validated against the
// configured roots. Writes an error and returns false on failure.
func resolveTerminalCwd(w http.ResponseWriter, r *http.Request, projectPath string) (string, bool) {
	reqCwd := r.URL.Query().Get("cwd")
	if reqCwd == "" {
		return projectPath, true
	}
	if filepath.IsAbs(reqCwd) {
		abs, err := filepath.Abs(reqCwd)
		if err != nil || !httpx.IsPathUnderAnyRoot(abs) {
			httpx.WriteLocalizedError(w, r, model.Forbidden(nil, "TerminalCwdInvalid"))
			return "", false
		}
		return abs, true
	}
	abs, ok := model.ValidatePath(projectPath, reqCwd)
	if !ok {
		httpx.WriteLocalizedError(w, r, model.Forbidden(nil, "TerminalCwdInvalid"))
		return "", false
	}
	return abs, true
}

// TerminalWebSocket handles WebSocket connections for the interactive terminal.
func TerminalWebSocket(w http.ResponseWriter, r *http.Request) {
	mgr := GetTerminalManager()
	if mgr == nil || !mgr.IsEnabled() {
		httpx.WriteLocalizedErrorf(w, r, http.StatusServiceUnavailable, "TerminalDisabled")
		return
	}

	// Get project path from cookie
	projectPath := middleware.GetProjectFromCookie(r)
	if projectPath == "" {
		httpx.WriteLocalizedError(w, r, model.Forbidden(nil, "NoProjectSelected"))
		return
	}

	// Get cwd from query parameter. A relative path resolves against the
	// project root; an ABSOLUTE one is a project-external directory (the file
	// manager can browse those and offers "open terminal here") and is used
	// directly once validated against the configured roots. ValidatePath joins,
	// so passing an absolute path through it would silently open the terminal
	// at "<project>/<abs>" instead of the requested directory.
	cwd, ok := resolveTerminalCwd(w, r, projectPath)
	if !ok {
		return
	}

	// Get optional session ID for reconnect
	sessionID := r.URL.Query().Get("session")
	// `kind=ssh` marks a tab that reattaches to an SSH session: if that
	// session is gone, HandleWebSocketKind answers with an ssh_session_ended
	// error instead of quietly starting a local shell on the server.
	kind := r.URL.Query().Get("kind")

	// Get optional initial terminal dimensions from frontend.
	// When provided, the PTY starts at the correct size instead of the
	// default 80x24, so TUI apps (vim, claude, htop) render full-size
	// from the start without waiting for the first fit()+resize round-trip.
	var initialCols, initialRows uint16
	if v := r.URL.Query().Get("cols"); v != "" {
		if n, err := strconv.ParseUint(v, 10, 16); err == nil && n > 0 {
			initialCols = uint16(n)
		}
	}
	if v := r.URL.Query().Get("rows"); v != "" {
		if n, err := strconv.ParseUint(v, 10, 16); err == nil && n > 0 {
			initialRows = uint16(n)
		}
	}

	if err := mgr.HandleWebSocketKind(w, r, projectPath, cwd, sessionID, initialCols, initialRows, kind); err != nil {
		slog.Error("terminal: websocket handler error", slog.String("error", err.Error()))
		httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "TerminalError")
	}
}

// TerminalStatus returns the current terminal session status.
func TerminalStatus(w http.ResponseWriter, r *http.Request) {
	mgr := GetTerminalManager()
	if mgr == nil {
		// No manager: the feature is switched off (a disabled feature never
		// gets a Manager — see the terminal plugin's Start hook).
		//
		// The two capability fields still report the REAL platform answers.
		// Hard-coding them to false made "switched off" indistinguishable from
		// "this OS cannot run a terminal": the settings switch greys itself out
		// on platform_supported === false, so turning the terminal off left it
		// stuck as "enabled but unsupported" until a page reload.
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"enabled":             false,
			"platform_supported":  terminal.PlatformSupported(),
			"cwd_probe_supported": terminal.CwdProbeSupported(),
		})
		return
	}

	// If session ID is specified, return that session's status
	if sessionID := r.URL.Query().Get("session"); sessionID != "" {
		found, cwd, running := mgr.SessionStatus(sessionID)
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"enabled":             mgr.IsEnabled(),
			"platform_supported":  mgr.IsPlatformSupported(),
			"cwd_probe_supported": terminal.CwdProbeSupported(),
			"hasSession":          found,
			"sessionId":           sessionID,
			"cwd":                 cwd,
			"running":             running,
		})
		return
	}

	// No session ID — return all sessions
	sessions := mgr.AllSessionStatus()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"enabled":             mgr.IsEnabled(),
		"platform_supported":  mgr.IsPlatformSupported(),
		"cwd_probe_supported": terminal.CwdProbeSupported(),
		"sessions":            sessions,
		"session_count":       mgr.SessionCount(),
	})
}

// TerminalClose closes the current terminal session.
func TerminalClose(w http.ResponseWriter, r *http.Request) {
	mgr := GetTerminalManager()
	if mgr == nil || !mgr.IsEnabled() {
		httpx.WriteLocalizedErrorf(w, r, http.StatusServiceUnavailable, "TerminalDisabled")
		return
	}

	// If session ID is specified, close only that session
	if sessionID := r.URL.Query().Get("session"); sessionID != "" {
		mgr.CloseSessionByID(sessionID)
	} else {
		mgr.CloseAllSessions()
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
	})
}

// ServeQuickCommands handles GET (list) and POST (create) for quick commands,
// and PUT /reorder for batch reordering.
func ServeQuickCommands(w http.ResponseWriter, r *http.Request) { //nolint:gocyclo,gocognit // multi-method quick command handler
	switch r.Method {
	case http.MethodGet:
		projectPath := middleware.GetProjectFromCookie(r)
		cmds, err := quickaccess.GetQuickCommands(projectPath)
		if err != nil {
			slog.Error("failed to get quick commands", slog.String("error", err.Error()))
			httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		if cmds == nil {
			cmds = []quickaccess.QuickCommand{}
		}
		httpx.WriteJSON(w, http.StatusOK, cmds)

	case http.MethodPost:
		var req struct {
			Label       string `json:"label"`
			Command     string `json:"command"`
			Hidden      bool   `json:"hidden"`
			AutoExecute bool   `json:"auto_execute"`
			ProjectOnly bool   `json:"project_only"`
		}
		if !httpx.DecodeJSON(w, r, &req) {
			return
		}
		req.Label = strings.TrimSpace(req.Label)
		req.Command = strings.TrimSpace(req.Command)
		if req.Label == "" || req.Command == "" {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		if len(req.Label) > 100 || len(req.Command) > 4096 {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		projectPath := ""
		if req.ProjectOnly {
			projectPath = middleware.GetProjectFromCookie(r)
			if projectPath == "" {
				httpx.WriteLocalizedError(w, r, model.Forbidden(nil, "NoProjectSelected"))
				return
			}
		}
		id, err := quickaccess.AddQuickCommand(req.Label, req.Command, req.Hidden, req.AutoExecute, projectPath)
		if err != nil {
			slog.Error("failed to add quick command", slog.String("error", err.Error()))
			httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		httpx.WriteJSON(w, http.StatusCreated, map[string]any{
			"id": id, "label": req.Label, "command": req.Command,
			"hidden": req.Hidden, "auto_execute": req.AutoExecute, "project_only": req.ProjectOnly,
		})

	case http.MethodPut:
		// PUT /api/terminal/quick-commands/reorder
		path := strings.TrimPrefix(r.URL.Path, "/api/terminal/quick-commands")
		if strings.TrimPrefix(path, "/") == "reorder" {
			var req struct {
				IDs []int64 `json:"ids"`
			}
			if !httpx.DecodeJSON(w, r, &req) {
				return
			}
			if len(req.IDs) == 0 {
				httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true})
				return
			}
			if err := quickaccess.ReorderQuickCommands(req.IDs); err != nil {
				slog.Error("failed to reorder quick commands", slog.String("error", err.Error()))
				httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
				return
			}
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true})
			return
		}
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")

	default:
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

// ServeQuickCommandByID handles PUT (update) and DELETE for a single quick command.
func ServeQuickCommandByID(w http.ResponseWriter, r *http.Request) {
	// Extract ID from path: /api/terminal/quick-commands/{id}
	path := strings.TrimPrefix(r.URL.Path, "/api/terminal/quick-commands/")
	idStr := strings.TrimSuffix(path, "/")
	// Handle sub-paths like "reorder" — those should go to ServeQuickCommands
	if idStr == "" || idStr == "reorder" {
		ServeQuickCommands(w, r)
		return
	}
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}

	switch r.Method {
	case http.MethodPut:
		var req struct {
			Label       string `json:"label"`
			Command     string `json:"command"`
			Hidden      bool   `json:"hidden"`
			AutoExecute bool   `json:"auto_execute"`
			ProjectOnly bool   `json:"project_only"`
		}
		if !httpx.DecodeJSON(w, r, &req) {
			return
		}
		req.Label = strings.TrimSpace(req.Label)
		req.Command = strings.TrimSpace(req.Command)
		if req.Label == "" || req.Command == "" {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		if len(req.Label) > 100 || len(req.Command) > 4096 {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		projectPath := ""
		if req.ProjectOnly {
			projectPath = middleware.GetProjectFromCookie(r)
			if projectPath == "" {
				httpx.WriteLocalizedError(w, r, model.Forbidden(nil, "NoProjectSelected"))
				return
			}
		}
		if err := quickaccess.UpdateQuickCommand(id, req.Label, req.Command, req.Hidden, req.AutoExecute, projectPath); err != nil {
			slog.Error("failed to update quick command", slog.String("error", err.Error()))
			httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true})

	case http.MethodDelete:
		if err := quickaccess.DeleteQuickCommand(id); err != nil {
			slog.Error("failed to delete quick command", slog.String("error", err.Error()))
			httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true})

	default:
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

// ServeTerminalHistory handles the command-history collection:
//
//	GET    /api/terminal/history?q=&limit=   list (project + global scope)
//	DELETE /api/terminal/history             clear everything
func ServeTerminalHistory(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		limit := 0
		if v := r.URL.Query().Get("limit"); v != "" {
			if n, err := strconv.Atoi(v); err == nil {
				limit = n
			}
		}
		items, err := terminal.ListTerminalCommands(
			middleware.GetProjectFromCookie(r), r.URL.Query().Get("q"), limit)
		if err != nil {
			slog.Error("failed to list terminal history", slog.String("error", err.Error()))
			httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		if items == nil {
			items = []terminal.TerminalCommand{}
		}
		httpx.WriteJSON(w, http.StatusOK, items)

	case http.MethodDelete:
		if err := terminal.ClearTerminalHistory(); err != nil {
			slog.Error("failed to clear terminal history", slog.String("error", err.Error()))
			httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true})

	default:
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

// ServeTerminalHistoryByID handles:
//
//	POST   /api/terminal/history/sync   import from the local shells' history files
//	DELETE /api/terminal/history/{id}   remove one entry
func ServeTerminalHistoryByID(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/terminal/history/"), "/")

	if path == "sync" {
		if r.Method != http.MethodPost {
			httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
			return
		}
		added, err := terminal.SyncTerminalHistory(terminal.ReadShellHistory())
		if err != nil {
			slog.Error("failed to sync terminal history", slog.String("error", err.Error()))
			httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"added": added})
		return
	}

	id, err := strconv.ParseInt(path, 10, 64)
	if err != nil || id <= 0 {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	if r.Method != http.MethodDelete {
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
		return
	}
	if err := terminal.DeleteTerminalCommand(id); err != nil {
		slog.Error("failed to delete terminal command", slog.String("error", err.Error()))
		httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true})
}

// ServeKeyConfig handles GET (list by type) and PUT (full replace) for terminal key/symbol configuration.
func ServeKeyConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		typeFilter := r.URL.Query().Get("type")
		if typeFilter != "key" && typeFilter != "symbol" {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidType")
			return
		}
		items, err := quickaccess.GetKeyConfig(typeFilter)
		if err != nil {
			slog.Error("failed to get key config", "error", err)
			httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		if items == nil {
			items = []quickaccess.KeyConfigItem{}
		}
		httpx.WriteJSON(w, http.StatusOK, items)

	case http.MethodPut:
		var req struct {
			Type  string   `json:"type"`
			Items []string `json:"items"`
		}
		if !httpx.DecodeJSON(w, r, &req) {
			return
		}
		if req.Type != "key" && req.Type != "symbol" {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidType")
			return
		}
		if err := quickaccess.ReplaceKeyConfig(req.Type, req.Items); err != nil {
			slog.Error("failed to replace key config", "error", err)
			httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"success": true})

	default:
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}
