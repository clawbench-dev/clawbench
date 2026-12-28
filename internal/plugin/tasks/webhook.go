package tasks

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"clawbench/internal/httpx"
	"clawbench/internal/model"
	"clawbench/internal/service"
)

// webhookMaxBodyBytes caps the request body a webhook caller may POST. The
// body is data for the prompt (truncated further at render time), so a hard
// cap here only protects the process from an unbounded upload.
const webhookMaxBodyBytes = 1 << 20 // 1 MiB

// webhookPathPrefix is the public subtree: the token in the URL is the sole
// credential (same model as share links), so the route is mounted with
// m.Public and carries no session cookie.
const webhookPathPrefix = "/api/webhook/tasks/"

// ServeTaskWebhook receives an external webhook call and triggers the task the
// URL token addresses.
//
// Failure answers are deliberately uniform:
//   - unknown token → 404 (never distinguishes "no such token" from "task
//     deleted" so the endpoint cannot be used to probe for valid tokens);
//   - paused / completed task → 409 TaskWebhookPaused;
//   - task already running → 429 TaskWebhookBusy (caller may retry).
func ServeTaskWebhook(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	token := strings.TrimPrefix(r.URL.Path, webhookPathPrefix)
	token = strings.TrimRight(token, "/")
	if token == "" || strings.Contains(token, "/") {
		httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		return
	}

	// Token first, feature switch after: an unknown token must always answer
	// 404, never reveal whether the tasks feature is on (same order the share
	// endpoints use). The feature gate does not run in front of public routes,
	// so the master switch is checked here.
	task, err := service.GetTaskByWebhookToken(token)
	if err != nil || task.TriggerMode != model.TriggerModeWebhook {
		httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		return
	}
	if rejectIfTasksDisabled(w, r) {
		return
	}
	if task.Status != "active" {
		httpx.WriteLocalizedErrorf(w, r, http.StatusConflict, "TaskWebhookPaused")
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, webhookMaxBodyBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			httpx.WriteLocalizedErrorf(w, r, http.StatusRequestEntityTooLarge, "TaskWebhookBodyTooLarge")
			return
		}
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}

	wc := service.NewWebhookBodyContext(r.Header.Get("Content-Type"), body, time.Now())
	switch service.GlobalScheduler.TriggerTaskWithWebhookContext(task.ID, wc) {
	case service.WebhookTriggerBusy:
		httpx.WriteLocalizedErrorf(w, r, http.StatusTooManyRequests, "TaskWebhookBusy")
		return
	case service.WebhookTriggerDropped:
		// The task disappeared (or the switch went off) between the lookup and
		// the trigger: say so instead of reporting a run that never started.
		httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "taskId": task.ID})
}

// ServeWebhookTokenRegenerate issues a fresh token for a webhook task, which
// invalidates the old URL. Authenticated management endpoint.
func ServeWebhookTokenRegenerate(w http.ResponseWriter, r *http.Request, taskID int64, projectPath string) {
	task, err := service.GetTaskByID(taskID)
	if err != nil {
		httpx.WriteLocalizedError(w, r, model.NotFound(nil, "TaskNotFound"))
		return
	}
	if task.ProjectPath != projectPath {
		httpx.WriteLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return
	}
	if task.TriggerMode != model.TriggerModeWebhook {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "TaskTriggerModeInvalid")
		return
	}
	token, err := service.RegenerateWebhookToken(taskID)
	if err != nil {
		model.WriteError(w, model.Internal(fmt.Errorf("failed to regenerate webhook token: %w", err)))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "webhookToken": token})
}
