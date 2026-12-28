package model

import (
	"strings"
	"time"
)

// ScheduledTask represents a cron-scheduled AI task.
type ScheduledTask struct {
	ID          int64  `json:"id"`
	ProjectPath string `json:"projectPath"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	CronExpr    string `json:"cronExpr"`
	AgentID     string `json:"agentId"`
	Prompt      string `json:"prompt"`
	// TriggerMode selects how the task runs: "cron" (default), "event" (forge),
	// "email" (new mail matching the gate below) or "webhook" (an external
	// POST to the task's webhook URL).
	TriggerMode string `json:"triggerMode,omitempty"`
	// EventTypes lists the forge event types that trigger an event task
	// (comma-separated: opened,closed,merged,reopened,commented,pipeline_done).
	//
	// An event task always watches its own project's bound repository, so there
	// is deliberately no repository field: the binding is the single source of
	// truth and cannot drift from the task configuration.
	EventTypes string `json:"eventTypes,omitempty"`
	// MailAccountID / MailFolder select the mailbox an email task watches.
	// MailFolder is the IMAP path ("" = the inbox). The account is required:
	// a mailbox belongs to a person, and firing on "whatever account happens to
	// exist" would make the same task behave differently after a second account
	// is added.
	MailAccountID int64  `json:"mailAccountId,omitempty"`
	MailFolder    string `json:"mailFolder,omitempty"`
	// MailFrom / MailSubject / MailBody are substring gates (case-insensitive,
	// ALL must match). Empty means "do not constrain on this field", so an
	// email task with no conditions fires for every new message in the folder.
	MailFrom    string `json:"mailFrom,omitempty"`
	MailSubject string `json:"mailSubject,omitempty"`
	MailBody    string `json:"mailBody,omitempty"`
	// MailHasAttachment additionally requires at least one non-inline
	// attachment.
	MailHasAttachment bool `json:"mailHasAttachment,omitempty"`
	// WebhookToken is the per-task secret carried in the public webhook URL
	// (/api/webhook/tasks/{token}). It is generated when the task is created in
	// webhook mode and can be regenerated (which invalidates the old URL). It is
	// stored in the clear because the user must be able to copy the URL again;
	// it is never logged.
	WebhookToken string `json:"webhookToken,omitempty"`
	// Script is an optional gating shell script run BEFORE the AI call. Exit
	// code 0 opens the gate and the AI turn runs; any other outcome (non-zero,
	// timeout) closes it and the run is skipped without a session. It applies
	// to every trigger kind (cron / email / forge event); the trigger's own
	// fields are exposed to the script as CLAWBENCH_* environment variables and
	// the free-text body on stdin. Its result is recorded on the execution and
	// its output is available to the prompt through the {{code}} / {{stdout}} /
	// {{stderr}} / {{output}} template variables.
	Script string `json:"script,omitempty"`
	// ScriptTimeout bounds Script in seconds; 0 means DefaultScriptTimeout.
	ScriptTimeout int `json:"scriptTimeout,omitempty"`
	// AppID is the hosted app that created this task; "" means the user did.
	//
	// It exists for two reasons, both about not letting an app exceed what it
	// was given: an app may only list/manage its own rows, and an app-created
	// task may only run its own script — never an AI prompt. A task that fires
	// while nobody is watching must not be able to spend money on the user's
	// behalf (see internal/handler/apps_task.go).
	AppID string `json:"appId,omitempty"`
	// SessionID is the session of the task's MOST RECENT execution. It is
	// written by the executor and is not a configuration field.
	SessionID string `json:"sessionId,omitempty"`
	// TargetKind selects what one run executes: "prompt" (the classic AI turn)
	// or "workflow" (create a workflow run instead). Empty is treated as
	// "prompt" by the scheduler.
	TargetKind string `json:"targetKind,omitempty"`
	// WorkflowID is the workflow to run when TargetKind is "workflow". It must
	// belong to the same project; the task form validates that at save time.
	WorkflowID string `json:"workflowId,omitempty"`
	// TargetSessionID binds the task to an existing conversation ("in-chat"
	// mode). When set, every run posts its prompt into that session instead of
	// creating a "⏰ <task name>" session, so the runs share the conversation's
	// history and the user can keep asking follow-up questions in place.
	// Empty means the classic standalone behavior (one new session per run).
	TargetSessionID   string                 `json:"targetSessionId,omitempty"`
	Status            string                 `json:"status"`     // active / paused / completed
	RepeatMode        string                 `json:"repeatMode"` // once / limited / unlimited
	MaxRuns           int                    `json:"maxRuns"`
	LastRunAt         *time.Time             `json:"lastRunAt,omitempty"`
	NextRunAt         *time.Time             `json:"nextRunAt,omitempty"`
	RunCount          int                    `json:"runCount"`
	LastReadAt        *time.Time             `json:"lastReadAt,omitempty"`
	UnreadCount       int                    `json:"unreadCount,omitempty"`
	CreatedAt         time.Time              `json:"createdAt"`
	UpdatedAt         time.Time              `json:"updatedAt"`
	RunningExecutions []RunningExecutionView `json:"runningExecutions,omitempty"`
	RunningCount      int                    `json:"runningCount,omitempty"`
}

// Trigger modes accepted in ScheduledTask.TriggerMode. Single source of truth
// for the strings: the scheduler validates against them and the plugin package
// dispatches on them, so a typo in either place is a compile error.
const (
	TriggerModeCron    = "cron"
	TriggerModeEvent   = "event"
	TriggerModeEmail   = "email"
	TriggerModeWebhook = "webhook"
)

// IsEventTriggered reports whether the task runs on forge events rather than a
// cron schedule.
func (t *ScheduledTask) IsEventTriggered() bool {
	return t.TriggerMode == TriggerModeEvent
}

// IsEmailTriggered reports whether the task runs when new mail arrives.
func (t *ScheduledTask) IsEmailTriggered() bool {
	return t.TriggerMode == TriggerModeEmail
}

// IsWebhookTriggered reports whether the task runs when an external caller
// POSTs to its webhook URL.
func (t *ScheduledTask) IsWebhookTriggered() bool {
	return t.TriggerMode == TriggerModeWebhook
}

// HasEventSource reports whether the task runs on an external event rather than
// a cron schedule. All of these kinds carry no NextRunAt.
func (t *ScheduledTask) HasEventSource() bool {
	return t.IsEventTriggered() || t.IsEmailTriggered() || t.IsWebhookTriggered()
}

// EventTypeList splits the stored comma-separated event types.
func (t *ScheduledTask) EventTypeList() []string {
	return SplitEventTypes(t.EventTypes)
}

// SplitEventTypes parses a comma-separated event subscription into a clean list,
// dropping empty entries so "a,, b" yields ["a", "b"].
func SplitEventTypes(eventTypes string) []string {
	if eventTypes == "" {
		return nil
	}
	parts := strings.Split(eventTypes, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// RunningExecutionView is the frontend-facing representation of a running task execution.
type RunningExecutionView struct {
	ID          string    `json:"id"`
	StartedAt   time.Time `json:"startedAt"`
	TriggerType string    `json:"triggerType"` // "auto" | "manual"
	// Phase distinguishes the pre-AI script stage ("script") from the AI turn
	// ("ai"), so the UI can label the row and runningCount can stay AI-only.
	Phase string `json:"phase"`
}
