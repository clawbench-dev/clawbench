package tasks

import (
	"database/sql"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"clawbench/internal/httpx"

	"clawbench/internal/store"

	"clawbench/internal/model"
	"clawbench/internal/service"
)

// target_kind 的两种取值。写成常量是因为「缺省是 prompt、非这两种一律拒绝」
// 这条规则在 POST 与 PUT 两条路径上各出现一次，散落的字面量最容易改漏一处。
const (
	targetKindPrompt   = "prompt"
	targetKindWorkflow = "workflow"
)

// ensureWorkflowTarget validates a workflow binding for a task: the workflow
// must exist and belong to the same project. Cross-project binding is refused
// at save time so a task can never run another project's graph.
func ensureWorkflowTarget(projectPath, workflowID string) error {
	if strings.TrimSpace(workflowID) == "" {
		return fmt.Errorf("workflow is required")
	}
	var workflowProjectID int64
	if err := store.ReadDB().QueryRow(`SELECT project_id FROM workflows WHERE id = ?`, workflowID).Scan(&workflowProjectID); err != nil {
		return fmt.Errorf("workflow not found")
	}
	projectID, err := store.ProjectIDForPath(projectPath)
	if err != nil {
		return err
	}
	if workflowProjectID != projectID && workflowProjectID != 0 {
		return fmt.Errorf("workflow belongs to another project")
	}
	// 半成品流程（结构 / 配置 / 变量引用还有问题）不允许绑定定时任务：
	// 到点也跑不起来，不如在绑定时就拦住。
	if service.WorkflowRunnableHook != nil {
		if reason := service.WorkflowRunnableHook(workflowID); reason != "" {
			return fmt.Errorf("workflow is not runnable: %s", reason)
		}
	}
	return nil
}

// ServeTasks handles GET (list) and POST (create) for tasks.
func ServeTasks(w http.ResponseWriter, r *http.Request) { //nolint:gocyclo,gocognit // multi-method task list handler: one switch arm per verb plus enrichment, splitting would scatter the shared validation
	projectPath, ok := httpx.RequireProject(w, r)
	if !ok {
		return
	}

	switch r.Method {
	case http.MethodGet:
		tasks, err := service.GetTasks(projectPath)
		if err != nil {
			model.WriteError(w, model.Internal(fmt.Errorf("failed to load tasks")))
			return
		}
		if tasks == nil {
			tasks = []model.ScheduledTask{}
		}
		// Enrich tasks with running counts from in-memory map
		runningCounts := service.GlobalScheduler.GetRunningCounts()
		for i := range tasks {
			tasks[i].RunningCount = runningCounts[tasks[i].ID]
		}
		// Derive hasUnread from already-fetched tasks (avoid redundant DB query)
		hasUnread := false
		for _, t := range tasks {
			if t.UnreadCount > 0 {
				hasUnread = true
				break
			}
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"tasks": tasks, "hasUnread": hasUnread})

	case http.MethodPost:
		// The tasks master switch refuses this route at the router's feature
		// gate (see RegisterRoutes), so a client that ignores the switch cannot
		// create a task that will never fire.
		var req struct {
			Name       string `json:"name"`
			CronExpr   string `json:"cron_expr"`
			AgentID    string `json:"agent_id"`
			Prompt     string `json:"prompt"`
			RepeatMode string `json:"repeat_mode"`
			MaxRuns    int    `json:"max_runs"`
			SessionID  string `json:"session_id"`
			// TriggerMode is "cron" (default) or "event".
			TriggerMode string `json:"trigger_mode"`
			// EventTypes is the comma-separated event subscription (event mode).
			// An event task always watches its project's bound repository, so
			// there is no repository parameter.
			EventTypes string `json:"event_types"`
			// Script is an optional pre-AI shell script (every trigger kind).
			Script string `json:"script"`
			// ScriptTimeout bounds Script in seconds; 0 means the default.
			ScriptTimeout int `json:"script_timeout"`
			// TargetSessionID binds the task to an existing conversation
			// ("in-chat" mode). Empty keeps the standalone behavior (one new
			// session per run).
			TargetSessionID string `json:"target_session_id"`
			// TargetKind selects what a run executes: "prompt" (default) or
			// "workflow". A workflow task has no agent of its own; the nodes do.
			TargetKind string `json:"target_kind"`
			WorkflowID string `json:"workflow_id"`
			// Email trigger (trigger_mode == "email"): the watched mailbox and
			// the substring gates. Every non-empty gate must match.
			MailAccountID     int64  `json:"mail_account_id"`
			MailFolder        string `json:"mail_folder"`
			MailFrom          string `json:"mail_from"`
			MailSubject       string `json:"mail_subject"`
			MailBody          string `json:"mail_body"`
			MailHasAttachment bool   `json:"mail_has_attachment"`
		}
		if !httpx.DecodeJSON(w, r, &req) {
			return
		}
		// Resolve the in-chat binding FIRST: the conversation owns the agent a
		// run must use (its history can only be resumed by that agent), so the
		// task's agent is taken from it rather than from the request. Doing this
		// before the required-field check lets an in-chat task omit agent_id.
		if req.TargetSessionID != "" {
			_, sessAgent, _, err := service.InspectInChatTargetSession(req.TargetSessionID, projectPath)
			if err != nil {
				httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "TaskTargetSessionInvalid")
				return
			}
			if sessAgent != "" {
				req.AgentID = sessAgent
			}
		}
		req.TargetKind = strings.TrimSpace(req.TargetKind)
		if req.TargetKind == "" {
			req.TargetKind = targetKindPrompt
		}
		if req.TargetKind != targetKindPrompt && req.TargetKind != targetKindWorkflow {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "TaskTargetKindInvalid")
			return
		}
		if req.Name == "" {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "TaskFieldsRequired")
			return
		}
		if req.TargetKind == targetKindWorkflow {
			if err := ensureWorkflowTarget(projectPath, req.WorkflowID); err != nil {
				httpx.WriteJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "code": http.StatusBadRequest})
				return
			}
		} else if req.AgentID == "" || req.Prompt == "" {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "TaskFieldsRequired")
			return
		}
		if req.TargetKind == targetKindPrompt {
			// Server-side fallback for the disabled-agent picker filter: a new task
			// must not be created on an agent the user disabled (only affects
			// creation — existing tasks keep running so they can be cleaned up).
			if a := model.GetAgent(req.AgentID); a != nil && a.Disabled {
				httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "AgentDisabled")
				return
			}
			// Same fallback for project scope: a project-only agent from another
			// project must not be used for a NEW task in this project.
			if a := model.GetAgent(req.AgentID); a != nil && !agentVisibleInProject(a, projectPath) {
				httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "AgentNotInProject")
				return
			}
		}
		if req.TriggerMode == "" {
			req.TriggerMode = model.TriggerModeCron
		}
		if req.TriggerMode != model.TriggerModeCron && req.TriggerMode != model.TriggerModeEvent &&
			req.TriggerMode != model.TriggerModeEmail && req.TriggerMode != model.TriggerModeWebhook {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "TaskTriggerModeInvalid")
			return
		}
		if req.TriggerMode == model.TriggerModeEmail && req.MailAccountID <= 0 {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "TaskMailAccountRequired")
			return
		}
		// An event task is driven by forge events and needs no cron expression;
		// a cron task still requires one.
		if req.TriggerMode == model.TriggerModeCron && req.CronExpr == "" {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "TaskFieldsRequired")
			return
		}
		// Validate the event subscription up front so a bad configuration is a
		// 400 (a client error) rather than the 500 AddTask would produce.
		if req.TriggerMode == model.TriggerModeEvent {
			if err := service.ValidateEventSubscription(req.EventTypes); err != nil {
				httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "TaskEventTypesInvalid")
				return
			}
		}
		if req.RepeatMode == "" {
			req.RepeatMode = "unlimited"
		}
		// A negative timeout is not a value the executor can honor: it would be
		// stored as-is and silently collapse to the 300s default at run time, so
		// the API would accept a value it does not actually apply. 0 is valid —
		// the contract defines it as "use the default".
		if req.ScriptTimeout < 0 {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "TaskScriptTimeoutInvalid")
			return
		}

		task := &model.ScheduledTask{
			ProjectPath:       projectPath,
			Name:              req.Name,
			CronExpr:          req.CronExpr,
			AgentID:           req.AgentID,
			Prompt:            req.Prompt,
			RepeatMode:        req.RepeatMode,
			MaxRuns:           req.MaxRuns,
			SessionID:         req.SessionID,
			TargetSessionID:   req.TargetSessionID,
			TargetKind:        req.TargetKind,
			WorkflowID:        req.WorkflowID,
			TriggerMode:       req.TriggerMode,
			EventTypes:        req.EventTypes,
			MailAccountID:     req.MailAccountID,
			MailFolder:        req.MailFolder,
			MailFrom:          req.MailFrom,
			MailSubject:       req.MailSubject,
			MailBody:          req.MailBody,
			MailHasAttachment: req.MailHasAttachment,
			Script:            req.Script,
			ScriptTimeout:     req.ScriptTimeout,
		}

		// A webhook task's URL is its address: generate the token when the task
		// is created so the form can show the ready-to-paste URL right away.
		if task.TriggerMode == model.TriggerModeWebhook {
			token, terr := service.GenerateWebhookToken()
			if terr != nil {
				model.WriteError(w, model.Internal(fmt.Errorf("failed to create task: %w", terr)))
				return
			}
			task.WebhookToken = token
		}

		if err := service.GlobalScheduler.AddTask(task); err != nil {
			model.WriteError(w, model.Internal(fmt.Errorf("failed to create task: %w", err)))
			return
		}

		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "task": task})

	default:
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

// serveTaskSubRoute dispatches the recognized sub-resources of a task:
//
//	GET  /api/tasks/{id}/executions                     → execution history
//	GET  /api/tasks/{id}/executions/{execId}/continue   → continue-session check
//	POST /api/tasks/{id}/executions/{execId}/continue   → continue session
//
// A recognized sub-resource reached with the wrong method yields 405; an
// unrecognized one yields 404. Both outcomes are terminal — the caller
// (ServeTaskByID) returns immediately afterwards so a sub-path can never
// alias onto the parent task's CRUD operations.
func serveTaskSubRoute(w http.ResponseWriter, r *http.Request, taskID int64, subPath, projectPath string) {
	if subPath == "executions" {
		if r.Method != http.MethodGet {
			httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
			return
		}
		serveTaskExecutions(w, r, taskID, projectPath)
		return
	}

	if rest, ok := strings.CutPrefix(subPath, "executions/"); ok {
		execIDStr, execSubPath, _ := strings.Cut(rest, "/")
		// Only `executions/{execId}/continue` is a valid sub-resource. Anything
		// else — a bare execution ID, an unknown trailing segment, or a missing
		// ID — is not part of the API surface.
		if execSubPath != "continue" || execIDStr == "" {
			httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
			return
		}
		execID, err := strconv.ParseInt(execIDStr, 10, 64)
		if err != nil {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "ExecutionIdInvalid")
			return
		}
		serveContinueConversation(w, r, taskID, execID, projectPath)
		return
	}

	httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
}

// ServeTaskByID handles operations on a single task by ID.
// GET /api/tasks/{id} - get task details
// PUT /api/tasks/{id} - update task (pause/resume/trigger/cancel/stop)
// DELETE /api/tasks/{id} - delete task
// GET /api/tasks/{id}/executions - get execution history
//
// Sub-resource paths are dispatched by serveTaskSubRoute and never fall
// through to the task-level operations.
func ServeTaskByID(w http.ResponseWriter, r *http.Request) { //nolint:gocognit,gocyclo // multi-method task CRUD handler
	// Require project ownership for all task operations
	projectPath, ok := httpx.RequireProject(w, r)
	if !ok {
		return
	}

	// Extract task ID from path: /api/tasks/{id} or /api/tasks/{id}/executions
	path := strings.TrimPrefix(r.URL.Path, "/api/tasks/")
	parts := strings.SplitN(path, "/", 2)
	taskIDStr := parts[0]
	subPath := ""
	if len(parts) > 1 {
		subPath = parts[1]
	}

	if taskIDStr == "" {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "TaskIdRequired")
		return
	}

	taskID, err := strconv.ParseInt(taskIDStr, 10, 64)
	if err != nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "TaskIdInvalid")
		return
	}

	// Sub-path dispatch is exclusive: a request that carries a sub-resource
	// suffix is fully handled here and must never fall through to the
	// task-level CRUD switch below. Otherwise an unrecognized suffix would
	// silently alias onto the parent task — e.g. DELETE on
	// /api/tasks/{id}/executions would delete the entire task instead of
	// being rejected.
	if subPath != "" {
		serveTaskSubRoute(w, r, taskID, subPath, projectPath)
		return
	}

	switch r.Method {
	case http.MethodGet:
		task, err := service.GetTaskByID(taskID)
		if err != nil {
			httpx.WriteLocalizedError(w, r, model.NotFound(nil, "TaskNotFound"))
			return
		}
		if task.ProjectPath != projectPath {
			httpx.WriteLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
			return
		}
		// Enrich with running executions from in-memory map. RunningCount counts
		// only the AI phase (matching the list's GetRunningCounts): the script
		// phase is not a user-visible run, but it is still listed so it can be
		// cancelled.
		task.RunningExecutions = service.GlobalScheduler.GetRunningExecutions(taskID)
		task.RunningCount = 0
		for _, re := range task.RunningExecutions {
			if re.Phase == service.RunningPhaseAI {
				task.RunningCount++
			}
		}
		httpx.WriteJSON(w, http.StatusOK, task)

	case http.MethodPut:
		var req struct {
			Action      string `json:"action"`      // "pause", "resume", "read", "trigger", "cancel", "stop", or "update"
			ExecutionID string `json:"executionId"` // required for "cancel"
			Name        string `json:"name"`
			CronExpr    string `json:"cron_expr"`
			AgentID     string `json:"agent_id"`
			Prompt      string `json:"prompt"`
			RepeatMode  string `json:"repeat_mode"`
			MaxRuns     *int   `json:"max_runs"` // pointer to distinguish "not provided" (nil) from "set to 0" (ISS-043)
			// TargetSessionID is a pointer for the same partial-update reason as
			// Script: nil leaves the binding alone, "" clears it (back to one
			// new session per run).
			TargetSessionID *string `json:"target_session_id"`
			// TargetKind / WorkflowID are pointers for the same partial-update
			// reason as Script: nil leaves the binding alone.
			TargetKind *string `json:"target_kind"`
			WorkflowID *string `json:"workflow_id"`
			// TriggerMode is "cron" or "event"; empty means "leave unchanged".
			TriggerMode string `json:"trigger_mode"`
			// EventTypes configures an event-triggered task. The watched
			// repository is always the project's binding, so it is not a
			// per-task parameter.
			EventTypes string `json:"event_types"`
			// Script is an optional pre-AI shell script (every trigger kind).
			// A pointer so "not provided" (leave unchanged) is distinguishable
			// from "set to empty" (clear) — this endpoint is a partial update,
			// so an unconditional assignment would let any caller that omits
			// the field silently wipe the task's script.
			Script *string `json:"script"`
			// ScriptTimeout bounds Script in seconds; 0 means the default.
			ScriptTimeout *int `json:"script_timeout"` // pointer to distinguish "not provided" from "set to 0"
			// Email trigger fields. Pointers for the same reason as Script: this
			// is a partial update, and an unconditional assignment would wipe the
			// gates for any caller that omits them.
			MailAccountID     *int64  `json:"mail_account_id"`
			MailFolder        *string `json:"mail_folder"`
			MailFrom          *string `json:"mail_from"`
			MailSubject       *string `json:"mail_subject"`
			MailBody          *string `json:"mail_body"`
			MailHasAttachment *bool   `json:"mail_has_attachment"`
		}
		if !httpx.DecodeJSON(w, r, &req) {
			return
		}

		// For actions that need ownership verification, fetch task first
		// Actions that only need taskID (pause/resume/trigger/cancel/stop/read) also need ownership check
		task, err := service.GetTaskByID(taskID)
		if err != nil {
			httpx.WriteLocalizedError(w, r, model.NotFound(nil, "TaskNotFound"))
			return
		}
		if task.ProjectPath != projectPath {
			httpx.WriteLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
			return
		}

		// Handle actions
		if req.Action == "pause" {
			service.GlobalScheduler.PauseTask(taskID)
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}
		if req.Action == "resume" {
			if rejectIfTasksDisabled(w, r) {
				return
			}
			if err := service.GlobalScheduler.ResumeTask(taskID); err != nil {
				model.WriteError(w, model.Internal(err))
				return
			}
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}
		if req.Action == "read" {
			if req.ExecutionID != "" {
				// Per-execution read: only mark this single execution
				if err := service.MarkExecutionRead(req.ExecutionID); err != nil {
					model.WriteError(w, model.Internal(err))
					return
				}
			} else {
				// Mark all read: every finished execution of this task. Writes
				// per-execution read state, so an execution that finishes later
				// is still reported as unread.
				if err := service.MarkTaskExecutionsRead(taskID); err != nil {
					model.WriteError(w, model.Internal(err))
					return
				}
			}
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}
		if req.Action == "trigger" {
			// Manual runs are refused while the switch is off, independently of
			// the scheduler's own gate: the API must say why, not start a run
			// that silently does nothing.
			if rejectIfTasksDisabled(w, r) {
				return
			}
			// An event task's prompt is written against the event context the
			// trigger injects ({{TITLE}}, {{URL}}, ...). A manual run has no
			// event to inject, so the prompt would execute with its placeholders
			// unsubstituted — a meaningless run the user cannot distinguish from
			// a real one. Refuse instead of producing it.
			// Same reasoning for a webhook task: its prompt is written against
			// the request body injected at trigger time.
			if task.IsEventTriggered() {
				httpx.WriteLocalizedErrorf(w, r, http.StatusConflict, "TaskEventTriggerUnsupported")
				return
			}
			if task.IsWebhookTriggered() {
				httpx.WriteLocalizedErrorf(w, r, http.StatusConflict, "TaskWebhookTriggerUnsupported")
				return
			}
			if err := service.GlobalScheduler.TriggerTask(taskID); err != nil {
				// TriggerTask now returns error if task already running (ISS-187)
				if strings.Contains(err.Error(), "already has a running execution") {
					httpx.WriteLocalizedErrorf(w, r, http.StatusConflict, "TaskAlreadyRunning")
				} else {
					httpx.WriteLocalizedError(w, r, model.NotFound(err, "TaskNotFound"))
				}
				return
			}
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}
		if req.Action == "cancel" {
			if req.ExecutionID == "" {
				httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "TaskExecutionIdRequired")
				return
			}
			if err := service.GlobalScheduler.CancelExecution(req.ExecutionID); err != nil {
				httpx.WriteLocalizedError(w, r, model.NotFound(err, "TaskExecutionNotFound"))
				return
			}
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}

		// "stop" is the task-level counterpart of "cancel": it terminates every
		// running execution of the task without the caller having to know any
		// execution id. The task detail page only has the task's runningCount
		// (not the in-memory execution ids), so it cannot issue a per-execution
		// cancel. Idempotent: stopping a task with nothing running is a no-op
		// success rather than an error — the desired end state (not running) is
		// already true, and a race where the run finishes just before the click
		// must not surface as a failure.
		if req.Action == "stop" {
			service.GlobalScheduler.CancelAllExecutions(taskID)
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}

		if req.Action == "deleteExecution" {
			if req.ExecutionID == "" {
				httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "TaskExecutionIdRequired")
				return
			}
			executionID, err := strconv.ParseInt(req.ExecutionID, 10, 64)
			if err != nil {
				httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "TaskExecutionIdInvalid")
				return
			}
			if err := service.DeleteTaskExecution(executionID); err != nil {
				if strings.Contains(err.Error(), "not found") {
					httpx.WriteLocalizedError(w, r, model.NotFound(err, "TaskExecutionNotFound"))
				} else if strings.Contains(err.Error(), "cannot delete a running") {
					httpx.WriteLocalizedErrorf(w, r, http.StatusConflict, "TaskExecutionRunning")
				} else {
					model.WriteError(w, model.Internal(err))
				}
				return
			}
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}

		if req.Action == "deleteAllExecutions" {
			if err := service.DeleteAllTaskExecutions(taskID); err != nil {
				model.WriteError(w, model.Internal(err))
				return
			}
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}

		if req.Action == "regenerateWebhookToken" {
			// A webhook URL is the task's only address; regenerating it is how
			// the user rotates a leaked one. Refused while the feature is off
			// (it is a re-arm action) and for non-webhook tasks.
			if rejectIfTasksDisabled(w, r) {
				return
			}
			ServeWebhookTokenRegenerate(w, r, taskID, projectPath)
			return
		}

		// Full task update — task already fetched and verified above.
		//
		// Everything below is the "use the feature" path (edit / re-arm), so it
		// is refused while the switch is off. The read/cancel/stop/delete-*
		// actions above stay available: they are how a user inspects or cleans
		// up after the switch cancelled everything.
		//
		// This check cannot move to the router's feature gate: the actions above
		// arrive as PUT with `action` in the BODY, exactly like this update, so
		// method+path alone cannot tell "cancel a run" (must pass) from "re-arm
		// the task" (must be refused). The gate therefore exempts the whole
		// /api/tasks/ subtree and the decision stays here.
		if rejectIfTasksDisabled(w, r) {
			return
		}

		// Update fields if provided
		if req.Name != "" {
			task.Name = req.Name
		}
		if req.CronExpr != "" {
			task.CronExpr = req.CronExpr
		}
		if req.AgentID != "" {
			a := model.GetAgent(req.AgentID)
			if a != nil && a.Disabled {
				httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "AgentDisabled")
				return
			}
			// Re-pointing a task at a project-only agent from another project is
			// a NEW binding, so the scope gate applies here too.
			if a != nil && !agentVisibleInProject(a, projectPath) {
				httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "AgentNotInProject")
				return
			}
			task.AgentID = req.AgentID
		}
		if req.Prompt != "" {
			task.Prompt = req.Prompt
		}
		if req.RepeatMode != "" {
			task.RepeatMode = req.RepeatMode
		}
		// Trigger configuration. Event fields are only meaningful in event mode;
		// switching modes leaves the other mode's fields untouched so a user can
		// switch back without retyping (validated below).
		if req.TriggerMode != "" {
			prevMode := task.TriggerMode
			task.TriggerMode = req.TriggerMode
			// Re-entering webhook mode mints a fresh token: the old one may have
			// been leaked (that is why the user switched away), and reviving it
			// would make the old URL work again. Staying in webhook mode keeps
			// the token so a prompt edit does not break the sender's config.
			if req.TriggerMode == "webhook" && prevMode != "webhook" {
				token, terr := service.GenerateWebhookToken()
				if terr != nil {
					model.WriteError(w, model.Internal(fmt.Errorf("failed to update task: %w", terr)))
					return
				}
				task.WebhookToken = token
			}
		}
		if req.EventTypes != "" {
			task.EventTypes = req.EventTypes
		}
		if req.MailAccountID != nil {
			task.MailAccountID = *req.MailAccountID
		}
		if req.MailFolder != nil {
			task.MailFolder = *req.MailFolder
		}
		if req.MailFrom != nil {
			task.MailFrom = *req.MailFrom
		}
		if req.MailSubject != nil {
			task.MailSubject = *req.MailSubject
		}
		if req.MailBody != nil {
			task.MailBody = *req.MailBody
		}
		if req.MailHasAttachment != nil {
			task.MailHasAttachment = *req.MailHasAttachment
		}
		// Script is a partial-update field like every other string above: a nil
		// pointer means "not provided" and leaves the stored script alone, while
		// an explicit empty string clears it. Assigning unconditionally would
		// wipe the script for any caller that omits the key — the UI submits the
		// whole form, but the endpoint (and the AI-facing /cb-task docs) treat
		// this as a partial update, so a prompt-only edit would silently destroy
		// the script.
		if req.Script != nil {
			task.Script = *req.Script
		}
		if req.ScriptTimeout != nil {
			// Negative is rejected rather than stored-and-ignored: the executor
			// treats a non-positive timeout as the default, so persisting -1
			// would silently disagree with what the API accepted. 0 is valid.
			if *req.ScriptTimeout < 0 {
				httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "TaskScriptTimeoutInvalid")
				return
			}
			task.ScriptTimeout = *req.ScriptTimeout
		}
		// Only update MaxRuns if explicitly provided in the request (ISS-043).
		// Go's JSON decoder leaves pointer fields nil when the key is absent,
		// so we can distinguish "not provided" from "set to 0".
		if req.MaxRuns != nil {
			task.MaxRuns = *req.MaxRuns
		}
		// In-chat binding. Applied AFTER agent_id so a request that carries both
		// cannot point the task at a conversation while keeping a different
		// agent: the conversation's agent is the only one that can resume it.
		if req.TargetSessionID != nil {
			if *req.TargetSessionID == "" {
				task.TargetSessionID = ""
			} else {
				_, sessAgent, _, err := service.InspectInChatTargetSession(*req.TargetSessionID, projectPath)
				if err != nil {
					httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "TaskTargetSessionInvalid")
					return
				}
				task.TargetSessionID = *req.TargetSessionID
				if sessAgent != "" {
					task.AgentID = sessAgent
				}
			}
		}

		if req.TargetKind != nil {
			task.TargetKind = strings.TrimSpace(*req.TargetKind)
		}
		if task.TargetKind == "" {
			task.TargetKind = targetKindPrompt
		}
		if task.TargetKind != targetKindPrompt && task.TargetKind != targetKindWorkflow {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "TaskTargetKindInvalid")
			return
		}
		if req.WorkflowID != nil {
			task.WorkflowID = *req.WorkflowID
		}
		if task.TargetKind == targetKindWorkflow {
			if err := ensureWorkflowTarget(projectPath, task.WorkflowID); err != nil {
				httpx.WriteJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "code": http.StatusBadRequest})
				return
			}
		}

		// Validate the resulting configuration before persisting. A task created
		// in event mode has no cron expression stored, so switching it back to
		// cron without supplying one must be a 400 — otherwise UpdateTask would
		// fail on cron.ParseStandard("") and surface as a 500.
		switch task.TriggerMode {
		case model.TriggerModeEvent:
			if err := service.ValidateEventSubscription(task.EventTypes); err != nil {
				httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "TaskEventTypesInvalid")
				return
			}
		case model.TriggerModeEmail, model.TriggerModeWebhook:
			// Neither needs a cron expression; their own required fields are
			// validated below.
		default:
			if task.CronExpr == "" {
				httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "TaskCronRequired")
				return
			}
		}

		// A webhook task must always carry a token: the URL is its only address,
		// and an empty one would make the endpoint unreachable while the task
		// looked configured. Normally the mode switch above already minted one.
		if task.TriggerMode == model.TriggerModeWebhook && strings.TrimSpace(task.WebhookToken) == "" {
			token, terr := service.GenerateWebhookToken()
			if terr != nil {
				model.WriteError(w, model.Internal(fmt.Errorf("failed to update task: %w", terr)))
				return
			}
			task.WebhookToken = token
		}

		// Editing a completed task implies reactivation — the user wants it to run again.
		// Reset status to active and clear runCount so it starts fresh.
		if task.Status == "completed" {
			task.Status = "active"
			task.RunCount = 0
		}

		if task.TriggerMode == model.TriggerModeEmail && task.MailAccountID <= 0 {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "TaskMailAccountRequired")
			return
		}
		// Update task
		if err := service.GlobalScheduler.UpdateTask(task); err != nil {
			model.WriteError(w, model.Internal(fmt.Errorf("failed to update task: %w", err)))
			return
		}

		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "task": task})

	case http.MethodDelete:
		// Verify ownership before deletion
		task, err := service.GetTaskByID(taskID)
		if err != nil {
			httpx.WriteLocalizedError(w, r, model.NotFound(nil, "TaskNotFound"))
			return
		}
		if task.ProjectPath != projectPath {
			httpx.WriteLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
			return
		}
		// Cancel any running executions before removing the task
		service.GlobalScheduler.CancelAllExecutions(taskID)
		service.GlobalScheduler.RemoveTask(taskID)
		httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})

	default:
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

// ScriptResultView is the frontend-facing shape of a gating script result.
type ScriptResultView struct {
	ExitCode   int    `json:"exitCode"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	DurationMs int64  `json:"durationMs"`
}

// Execution is one row of a task's execution history.
type Execution struct {
	ID        int64  `json:"id"`
	MessageID int64  `json:"messageId"`
	SessionID string `json:"sessionId"`
	// SessionType distinguishes an in-chat run (the target is a normal 'chat'
	// conversation) from a standalone one (a per-run 'scheduled' session).
	// The detail view uses it to offer "open the conversation" instead of
	// "continue as a new session", and it stays correct after the task's
	// binding is changed or cleared.
	SessionType string  `json:"sessionType,omitempty"`
	TriggerType string  `json:"triggerType"`
	Status      string  `json:"status"`
	Content     *string `json:"content"`
	CreatedAt   string  `json:"createdAt"`
	IsUnread    bool    `json:"isUnread"`
	// EventURL/EventSummary identify the forge event that triggered this run,
	// so the user can trace a notification back to the issue/PR.
	EventURL     string `json:"eventUrl,omitempty"`
	EventSummary string `json:"eventSummary,omitempty"`
	// Script is the gating script's result, present only when the task has a
	// script. It lets the detail view show the exit code and output without the
	// script having to be re-run.
	Script *ScriptResultView `json:"script,omitempty"`
}

// scanExecutionRow reads one joined execution row into its response shape.
//
// Extracted from serveTaskExecutions: the row has enough nullable columns
// (content, read_at, message id, script exit code) that inlining the scan
// pushes the handler past its cognitive-complexity budget, and the mapping is a
// self-contained concern worth naming.
func scanExecutionRow(rows *sql.Rows) (Execution, error) {
	var exec Execution
	var content sql.NullString
	var readAt sql.NullTime
	var messageID sql.NullInt64
	var scriptExitCode sql.NullInt64
	var scriptStdout, scriptStderr string
	var scriptDurationMs int64
	if err := rows.Scan(&exec.ID, &messageID, &exec.SessionID, &exec.TriggerType, &exec.Status, &exec.CreatedAt, &readAt, &exec.EventURL, &exec.EventSummary,
		&scriptExitCode, &scriptStdout, &scriptStderr, &scriptDurationMs, &content, &exec.SessionType); err != nil {
		return exec, err
	}
	if messageID.Valid {
		exec.MessageID = messageID.Int64
	}
	if content.Valid {
		exec.Content = &content.String
	}
	// A NULL exit code means the task had no gating script (or the row predates
	// the column), so the card is omitted entirely rather than shown as
	// "exit 0" with no output.
	if scriptExitCode.Valid {
		exec.Script = &ScriptResultView{
			ExitCode:   int(scriptExitCode.Int64),
			Stdout:     scriptStdout,
			Stderr:     scriptStderr,
			DurationMs: scriptDurationMs,
		}
	}
	// An execution is unread if it has no read_at and is not running.
	//
	// The task-level last_read_at is deliberately NOT consulted: unread is
	// tracked per execution, so "mark all read" writes read_at on each row
	// instead of moving a watermark. A watermark could not express "this one
	// read, that one not", and it would silently absorb a run that finished
	// after the watermark was written.
	//
	// "skipped" is excluded too: a content-free skip produced no result to
	// read, so counting it would inflate the unread badge.
	exec.IsUnread = !readAt.Valid && exec.Status != "running" && exec.Status != "skipped"
	return exec, nil
}

// serveTaskExecutions returns the execution history for a task.
// It joins task_executions with chat_history to fetch the assistant content.
// Supports cursor-based pagination: ?limit=N&cursor=timestamp&cursor_id=id
// When limit > 0, returns { executions, hasMore }. Otherwise returns all (no hasMore).
func serveTaskExecutions(w http.ResponseWriter, r *http.Request, taskID int64, projectPath string) { //nolint:gocyclo // execution list with pagination
	task, err := service.GetTaskByID(taskID)
	if err != nil {
		httpx.WriteLocalizedError(w, r, model.NotFound(nil, "TaskNotFound"))
		return
	}
	if task.ProjectPath != projectPath {
		httpx.WriteLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return
	}

	// Parse pagination parameters
	limit := 0
	if limitStr := r.URL.Query().Get("limit"); limitStr != "" {
		if l, parseErr := strconv.Atoi(limitStr); parseErr == nil && l > 0 {
			limit = l
		}
	}
	cursor := r.URL.Query().Get("cursor")
	cursorID := r.URL.Query().Get("cursor_id")
	// Normalize cursor timestamp: frontend sends ISO 8601 (e.g. 2026-05-16T15:25:50Z)
	// but SQLite stores as "2026-05-16 15:25:50". Convert T→space and strip Z/+00:00.
	if cursor != "" {
		cursor = strings.ReplaceAll(cursor, "T", " ")
		cursor = strings.TrimSuffix(cursor, "Z")
		cursor = strings.TrimSuffix(cursor, "+00:00")
	}

	query := `
		SELECT te.id, ch.id, te.session_id, te.trigger_type, te.status, te.created_at,
		       te.read_at, te.event_url, te.event_summary,
		       te.script_exit_code, te.script_stdout, te.script_stderr, te.script_duration_ms,
		       ch.content AS assistant_content, COALESCE(cs.session_type, '') AS session_type
		FROM task_executions te
		LEFT JOIN chat_sessions cs ON cs.id = te.session_id
		-- Only the reply this run pinned (see service.pinExecutionReply). There
		-- is deliberately NO fallback to "the session's latest assistant
		-- message": one session can hold several replies — several runs in one
		-- conversation, a retry's attempts, or messages the user typed into the
		-- run's own ⏰ session — so "latest" is another message's answer, or an
		-- empty row, which is what rendered a bare "no text output" over a run
		-- that had answered. A row with no pin joins to nothing.
		--
		-- Rows written before every path recorded the pin are resolved by the
		-- one-shot backfill (MigrateTaskExecutionMessageIDs); the ones that
		-- cannot be resolved without guessing stay empty on purpose.
		LEFT JOIN chat_history ch ON ch.id = te.message_id
		WHERE te.task_id = ?`
	args := []any{taskID}

	// Apply cursor filter for pagination
	if cursor != "" && cursorID != "" {
		cursorIDInt, cerr := strconv.ParseInt(cursorID, 10, 64)
		if cerr == nil && cursorIDInt > 0 {
			query += " AND (te.created_at < ? OR (te.created_at = ? AND te.id < ?))"
			args = append(args, cursor, cursor, cursorIDInt)
		}
	}

	query += " ORDER BY te.created_at DESC, te.id DESC"

	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit+1)
	}

	rows, err := store.ReadDB().QueryContext(r.Context(), query, args...)
	if err != nil {
		model.WriteError(w, model.Internal(fmt.Errorf("failed to load execution history")))
		return
	}
	defer func() { _ = rows.Close() }()

	var executions []Execution
	for rows.Next() {
		exec, err := scanExecutionRow(rows)
		if err != nil {
			model.WriteError(w, model.Internal(fmt.Errorf("failed to scan execution record")))
			return
		}
		executions = append(executions, exec)
	}
	if err := rows.Err(); err != nil {
		model.WriteError(w, model.Internal(fmt.Errorf("failed to iterate execution records")))
		return
	}

	if executions == nil {
		executions = []Execution{}
	}

	// Determine hasMore using limit+1 trick
	hasMore := false
	if limit > 0 && len(executions) > limit {
		hasMore = true
		executions = executions[:limit]
	}

	result := map[string]any{"executions": executions}
	if limit > 0 {
		result["hasMore"] = hasMore
	}
	httpx.WriteJSON(w, http.StatusOK, result)
}

// serveContinueConversation handles GET (check) and POST (create) for
// continuing a task execution as a chat session.
// GET  /api/tasks/{id}/executions/{execId}/continue → {exists, sessionId}
// POST /api/tasks/{id}/executions/{execId}/continue → {ok, sessionId, alreadyExists}
func serveContinueConversation(w http.ResponseWriter, r *http.Request, taskID, execID int64, projectPath string) {
	switch r.Method {
	case http.MethodGet:
		serveContinueConversationCheck(w, r, execID, projectPath)
	case http.MethodPost:
		serveContinueConversationCreate(w, r, taskID, execID, projectPath)
	default:
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

func serveContinueConversationCheck(w http.ResponseWriter, r *http.Request, execID int64, _ string) {
	exists, sessionID, err := service.CheckContinueSession(execID)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "ExecutionNotFound")
			return
		}
		httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"exists":    exists,
		"sessionId": sessionID,
	})
}

func serveContinueConversationCreate(w http.ResponseWriter, r *http.Request, taskID, execID int64, projectPath string) {
	// Validate task ownership first
	task, err := service.GetTaskByID(taskID)
	if err != nil {
		httpx.WriteLocalizedError(w, r, model.NotFound(err, "TaskNotFound"))
		return
	}
	if task.ProjectPath != projectPath {
		httpx.WriteLocalizedError(w, r, model.Forbidden(nil, "AccessDenied"))
		return
	}

	sessionID, alreadyExists, err := service.ContinueFromExecution(execID, projectPath)
	if err != nil {
		errMsg := err.Error()
		switch {
		case strings.Contains(errMsg, "not found"):
			httpx.WriteLocalizedError(w, r, model.NotFound(err, "ExecutionNotFound"))
		case strings.Contains(errMsg, "still running"):
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "ExecutionStillRunning")
		case strings.Contains(errMsg, "session limit"):
			httpx.WriteLocalizedErrorf(w, r, http.StatusConflict, "SessionLimitReached", map[string]any{jsonMaxCount: model.SessionMaxCount})
		case strings.Contains(errMsg, "does not belong"):
			httpx.WriteLocalizedError(w, r, model.Forbidden(err, "AccessDenied"))
		default:
			httpx.WriteLocalizedError(w, r, model.Internal(err))
		}
		return
	}

	// Set session cookie for subsequent requests
	setSessionID(w, r, sessionID)

	sessionCount, _ := service.GetSessionCount(projectPath)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"sessionId":     sessionID,
		"alreadyExists": alreadyExists,
		"sessionCount":  sessionCount,
	})
}
