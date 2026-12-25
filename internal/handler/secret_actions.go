package handler

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"clawbench/internal/agentcore/tools"
	"clawbench/internal/confirm"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/secretredact"
	"clawbench/internal/secretrequest"
	"clawbench/internal/secretstore"
	"clawbench/internal/secrettools"
)

// The endpoints in this file back the credential tools exposed by the built-in
// MCP server (internal/mcpserver) to third-party CLIs. The secret values stay in
// this process: the MCP subprocess sends placeholders and receives scrubbed
// text only. They accept ONLY requests carrying a valid MCP gateway token, so a
// browser session cannot use them as a generic "run a command with secrets" API.

func requireSecretMCPToken(w http.ResponseWriter, r *http.Request) bool {
	if !middleware.IsMCPTokenRequest(r) {
		writeLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return false
	}
	return true
}

type secretToolResponse struct {
	Text    string `json:"text"`
	IsError bool   `json:"isError"`
}

// ServeSecretToolList backs the secret_list MCP tool (GET /api/secrets/tools/list).
func ServeSecretToolList(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	if !requireSecretMCPToken(w, r) {
		return
	}
	text, err := secrettools.ListText()
	if err != nil {
		slog.Error("secret tool list failed", slog.String("error", err.Error()))
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	writeJSON(w, http.StatusOK, secretToolResponse{Text: text})
}

// ServeSecretToolHTTP backs the secret_http MCP tool (POST /api/secrets/tools/http).
func ServeSecretToolHTTP(w http.ResponseWriter, r *http.Request) {
	serveSecretTool(w, r, secrettools.ToolHTTP, false)
}

// ServeSecretToolRun backs the secret_run MCP tool (POST /api/secrets/tools/run).
func ServeSecretToolRun(w http.ResponseWriter, r *http.Request) {
	serveSecretTool(w, r, secrettools.ToolRun, true)
}

// ServeSecretToolRequest backs the secret_request MCP tool
// (POST /api/secrets/tools/request). It blocks until the user answers the card.
func ServeSecretToolRequest(w http.ResponseWriter, r *http.Request) {
	serveSecretTool(w, r, secrettools.ToolRequest, false)
}

func serveSecretTool(w http.ResponseWriter, r *http.Request, toolName string, needsProject bool) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	if !requireSecretMCPToken(w, r) {
		return
	}
	var raw json.RawMessage
	if !decodeJSON(w, r, &raw) {
		return
	}

	// 会话归属（只对 secret_request 需要）：卡片要弹在这次调用所属的那个会话
	// 里，规则与需确认卡完全同一套（请求头 > 该专家唯一在跑的会话 > 主进程
	// 唯一在跑的会话）。归不到就不弹、不猜，把原因交给模型——猜错会把一张要
	// 凭证的卡片塞进别人的会话，而静默不弹会让模型以为用户在装傻。
	sessionID := ""
	if toolName == secrettools.ToolRequest {
		var why string
		sessionID, why = confirm.ResolveSession(r)
		if sessionID == "" {
			slog.Warn("secret request: cannot attribute the request to a session",
				"path", r.URL.Path, "why", why)
			model.WriteError(w, model.NewAppError(
				http.StatusConflict, secretrequest.ErrUnattributed.Error(), secretrequest.ErrUnattributed))
			return
		}
		// 无人值守：没人守着，凭证输入卡弹出来也没人填。直接拒绝，不弹卡、
		// 不等 2 分钟——与需确认的 MCP 动作同一口径。
		if confirm.SessionUnattended(sessionID) {
			slog.Info("secret request: unattended session, refusing without asking",
				"path", r.URL.Path, "session", sessionID)
			model.WriteError(w, model.NewAppError(
				http.StatusForbidden, secretrequest.ErrUnattended.Error(), secretrequest.ErrUnattended))
			return
		}
	}

	values, err := secretstore.ResolveAll()
	if err != nil {
		slog.Error("secret tool: failed to load credentials", slog.String("tool", toolName), slog.String("error", err.Error()))
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	reg := secretredact.NewRegistry()
	reg.RegisterAll(values)

	var tool tools.Tool
	for _, t := range secrettools.Tools(values, reg, secretrequest.Default()) {
		if t.Name() == toolName {
			tool = t
			break
		}
	}
	if tool == nil {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}

	root := middleware.GetProjectFromCookie(r)
	if needsProject && root == "" {
		writeJSON(w, http.StatusOK, secretToolResponse{
			Text:    "No project is selected, so a command cannot be run.",
			IsError: true,
		})
		return
	}
	res := tools.Result{}
	if violations := tools.ValidateArgs(tool.Spec(), raw); len(violations) > 0 {
		res = tools.Result{
			Text:    "invalid arguments for " + toolName + ": " + strings.Join(violations, "; "),
			IsError: true,
		}
	} else {
		res = tool.Run(tools.Env{Ctx: r.Context(), Root: root, SessionID: sessionID}, raw)
	}
	writeJSON(w, http.StatusOK, secretToolResponse{Text: res.Text, IsError: res.IsError})
}

// ServeSecretRequestRespond handles POST /api/secrets/request/respond — the UI
// answers the credential card waiting in its session. On save the value is
// written straight to the vault; the card is settled with a value-free answer
// and the waiting tool only learns the outcome, never the value.
func ServeSecretRequestRespond(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req struct {
		ID    string `json:"id"`
		Save  bool   `json:"save"`
		Value string `json:"value"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.ID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	if err := secretrequest.Default().Respond(req.ID, req.Save, req.Value); err != nil {
		switch {
		case errors.Is(err, secretrequest.ErrUnknownID):
			writeLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		case errors.Is(err, secretstore.ErrInvalidName):
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidSecretName")
		case errors.Is(err, secretstore.ErrReservedName):
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "ReservedSecretName")
		case errors.Is(err, secretstore.ErrInvalidValue):
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidSecretValue")
		case errors.Is(err, secretstore.ErrNameExists):
			writeLocalizedErrorf(w, r, http.StatusConflict, "SecretNameExists")
		default:
			slog.Error("secret request respond failed", slog.String("error", err.Error()))
			writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
