package service

import (
	"context"
	"errors"
	"strconv"

	"clawbench/internal/textutil"

	"clawbench/internal/forge"
	"clawbench/internal/model"
)

// A gating script runs before the AI turn for every trigger kind. This file is
// the single place that decides what the script can see: short structured
// fields become environment variables, the long free-text body goes on stdin.
//
// The registry (gateScriptVars) is ordered and labeled so the task form can
// render exactly the variables the backend will set — the frontend mirrors it
// in web/src/utils/gateScriptVars.ts, and a parity test keeps the two in step.
// Adding a variable means touching both sides.

// gateScriptScope says which trigger kinds a variable belongs to.
type gateScriptScope int

const (
	// gateScriptCommon applies to cron, email and event tasks alike.
	gateScriptCommon gateScriptScope = iota
	// gateScriptMail only exists for an email-triggered run.
	gateScriptMail
	// gateScriptEvent only exists for a forge (GitHub/GitLab) event run.
	gateScriptEvent
	// gateScriptWebhook only exists for a webhook-triggered run.
	gateScriptWebhook
)

// gateScriptVar describes one environment variable.
type gateScriptVar struct {
	// Name is the environment variable name, e.g. CLAWBENCH_MAIL_SUBJECT.
	Name string
	// LabelKey is the i18n message ID shown next to the name in the task form.
	LabelKey string
	Scope    gateScriptScope
	// Always keeps a variable even when its value is empty. Used for booleans
	// ("0" is meaningful) — every other empty field is omitted so a script can
	// test with `[ -n "$VAR" ]` and not see a misleading blank line.
	Always bool
	value  func(task *model.ScheduledTask, mc *MailEventContext, ec *EventContext, wc *WebhookEventContext) string
}

// gateScriptVars is the ordered registry. Order is stable so the form's guide
// panel reads in the same order as the variables are built.
var gateScriptVars = []gateScriptVar{
	{
		Name: "CLAWBENCH_TRIGGER", LabelKey: "task.form.scriptVarTrigger", Scope: gateScriptCommon,
		value: func(t *model.ScheduledTask, _ *MailEventContext, _ *EventContext, _ *WebhookEventContext) string {
			return gateScriptTriggerName(t)
		},
	},
	{
		Name: "CLAWBENCH_TASK_ID", LabelKey: "task.form.scriptVarTaskId", Scope: gateScriptCommon,
		value: func(t *model.ScheduledTask, _ *MailEventContext, _ *EventContext, _ *WebhookEventContext) string {
			return strconv.FormatInt(t.ID, 10)
		},
	},
	{
		Name: "CLAWBENCH_TASK_NAME", LabelKey: "task.form.scriptVarTaskName", Scope: gateScriptCommon,
		value: func(t *model.ScheduledTask, _ *MailEventContext, _ *EventContext, _ *WebhookEventContext) string {
			return t.Name
		},
	},
	{
		Name: "CLAWBENCH_PROJECT_PATH", LabelKey: "task.form.scriptVarProjectPath", Scope: gateScriptCommon,
		value: func(t *model.ScheduledTask, _ *MailEventContext, _ *EventContext, _ *WebhookEventContext) string {
			return t.ProjectPath
		},
	},

	// ── Email ────────────────────────────────────────────────────────────
	{
		Name: "CLAWBENCH_MAIL_ACCOUNT", LabelKey: "task.form.scriptVarMailAccount", Scope: gateScriptMail,
		value: func(_ *model.ScheduledTask, mc *MailEventContext, _ *EventContext, _ *WebhookEventContext) string {
			return mc.AccountName
		},
	},
	{
		Name: "CLAWBENCH_MAIL_FOLDER", LabelKey: "task.form.scriptVarMailFolder", Scope: gateScriptMail,
		value: func(_ *model.ScheduledTask, mc *MailEventContext, _ *EventContext, _ *WebhookEventContext) string {
			return mc.Folder
		},
	},
	{
		Name: "CLAWBENCH_MAIL_FROM", LabelKey: "task.form.scriptVarMailFrom", Scope: gateScriptMail,
		value: func(_ *model.ScheduledTask, mc *MailEventContext, _ *EventContext, _ *WebhookEventContext) string {
			return mc.From
		},
	},
	{
		Name: "CLAWBENCH_MAIL_TO", LabelKey: "task.form.scriptVarMailTo", Scope: gateScriptMail,
		value: func(_ *model.ScheduledTask, mc *MailEventContext, _ *EventContext, _ *WebhookEventContext) string {
			return mc.To
		},
	},
	{
		Name: "CLAWBENCH_MAIL_SUBJECT", LabelKey: "task.form.scriptVarMailSubject", Scope: gateScriptMail,
		value: func(_ *model.ScheduledTask, mc *MailEventContext, _ *EventContext, _ *WebhookEventContext) string {
			return mc.Subject
		},
	},
	{
		Name: "CLAWBENCH_MAIL_DATE", LabelKey: "task.form.scriptVarMailDate", Scope: gateScriptMail,
		value: func(_ *model.ScheduledTask, mc *MailEventContext, _ *EventContext, _ *WebhookEventContext) string {
			return mc.Date
		},
	},
	{
		Name: "CLAWBENCH_MAIL_HAS_ATTACHMENT", LabelKey: "task.form.scriptVarMailHasAttachment", Scope: gateScriptMail, Always: true,
		value: func(_ *model.ScheduledTask, mc *MailEventContext, _ *EventContext, _ *WebhookEventContext) string {
			return scriptBoolFlag(mc.HasAttachments)
		},
	},
	{
		Name: "CLAWBENCH_MAIL_MESSAGE_ID", LabelKey: "task.form.scriptVarMailMessageId", Scope: gateScriptMail,
		value: func(_ *model.ScheduledTask, mc *MailEventContext, _ *EventContext, _ *WebhookEventContext) string {
			if mc.MessageID <= 0 {
				return ""
			}
			return strconv.FormatInt(mc.MessageID, 10)
		},
	},

	// ── Forge event (GitHub / GitLab) ────────────────────────────────────
	{
		Name: "CLAWBENCH_EVENT_TYPE", LabelKey: "task.form.scriptVarEventType", Scope: gateScriptEvent,
		value: func(_ *model.ScheduledTask, _ *MailEventContext, ec *EventContext, _ *WebhookEventContext) string {
			return ec.EventType
		},
	},
	{
		Name: "CLAWBENCH_REPO", LabelKey: "task.form.scriptVarRepo", Scope: gateScriptEvent,
		value: func(_ *model.ScheduledTask, _ *MailEventContext, ec *EventContext, _ *WebhookEventContext) string {
			return ec.Repo
		},
	},
	{
		Name: "CLAWBENCH_ITEM_TYPE", LabelKey: "task.form.scriptVarItemType", Scope: gateScriptEvent,
		value: func(_ *model.ScheduledTask, _ *MailEventContext, ec *EventContext, _ *WebhookEventContext) string {
			return ec.ItemType
		},
	},
	{
		Name: "CLAWBENCH_ITEM_NUMBER", LabelKey: "task.form.scriptVarItemNumber", Scope: gateScriptEvent,
		value: func(_ *model.ScheduledTask, _ *MailEventContext, ec *EventContext, _ *WebhookEventContext) string {
			if ec.ItemNumber <= 0 {
				return ""
			}
			return strconv.Itoa(ec.ItemNumber)
		},
	},
	{
		Name: "CLAWBENCH_TITLE", LabelKey: "task.form.scriptVarTitle", Scope: gateScriptEvent,
		value: func(_ *model.ScheduledTask, _ *MailEventContext, ec *EventContext, _ *WebhookEventContext) string {
			return ec.Title
		},
	},
	{
		Name: "CLAWBENCH_URL", LabelKey: "task.form.scriptVarUrl", Scope: gateScriptEvent,
		value: func(_ *model.ScheduledTask, _ *MailEventContext, ec *EventContext, _ *WebhookEventContext) string {
			return ec.URL
		},
	},
	{
		Name: "CLAWBENCH_AUTHOR", LabelKey: "task.form.scriptVarAuthor", Scope: gateScriptEvent,
		value: func(_ *model.ScheduledTask, _ *MailEventContext, ec *EventContext, _ *WebhookEventContext) string {
			return ec.Author
		},
	},
	{
		Name: "CLAWBENCH_STATE", LabelKey: "task.form.scriptVarState", Scope: gateScriptEvent,
		value: func(_ *model.ScheduledTask, _ *MailEventContext, ec *EventContext, _ *WebhookEventContext) string {
			return ec.State
		},
	},
	{
		Name: "CLAWBENCH_PREV_STATE", LabelKey: "task.form.scriptVarPrevState", Scope: gateScriptEvent,
		value: func(_ *model.ScheduledTask, _ *MailEventContext, ec *EventContext, _ *WebhookEventContext) string {
			return ec.PrevState
		},
	},
	{
		Name: "CLAWBENCH_LABELS", LabelKey: "task.form.scriptVarLabels", Scope: gateScriptEvent,
		value: func(_ *model.ScheduledTask, _ *MailEventContext, ec *EventContext, _ *WebhookEventContext) string {
			return ec.Labels
		},
	},
	{
		Name: "CLAWBENCH_ASSIGNEES", LabelKey: "task.form.scriptVarAssignees", Scope: gateScriptEvent,
		value: func(_ *model.ScheduledTask, _ *MailEventContext, ec *EventContext, _ *WebhookEventContext) string {
			return ec.Assignees
		},
	},
	{
		Name: "CLAWBENCH_SOURCE_BRANCH", LabelKey: "task.form.scriptVarSourceBranch", Scope: gateScriptEvent,
		value: func(_ *model.ScheduledTask, _ *MailEventContext, ec *EventContext, _ *WebhookEventContext) string {
			return ec.SourceBranch
		},
	},
	{
		Name: "CLAWBENCH_DRAFT", LabelKey: "task.form.scriptVarDraft", Scope: gateScriptEvent, Always: true,
		value: func(_ *model.ScheduledTask, _ *MailEventContext, ec *EventContext, _ *WebhookEventContext) string {
			return scriptBoolFlag(ec.Draft)
		},
	},
	{
		Name: "CLAWBENCH_ACTOR_IS_SELF", LabelKey: "task.form.scriptVarActorIsSelf", Scope: gateScriptEvent, Always: true,
		value: func(_ *model.ScheduledTask, _ *MailEventContext, ec *EventContext, _ *WebhookEventContext) string {
			return scriptBoolFlag(ec.ActorIsSelf)
		},
	},
	{
		Name: "CLAWBENCH_PIPELINE_STATUS", LabelKey: "task.form.scriptVarPipelineStatus", Scope: gateScriptEvent,
		value: func(_ *model.ScheduledTask, _ *MailEventContext, ec *EventContext, _ *WebhookEventContext) string {
			return pipelineField(*ec, func(p *forge.PipelineRun) string { return string(p.Status) })
		},
	},
	{
		Name: "CLAWBENCH_PIPELINE_URL", LabelKey: "task.form.scriptVarPipelineUrl", Scope: gateScriptEvent,
		value: func(_ *model.ScheduledTask, _ *MailEventContext, ec *EventContext, _ *WebhookEventContext) string {
			return pipelineField(*ec, func(p *forge.PipelineRun) string { return p.URL })
		},
	},
	{
		Name: "CLAWBENCH_PIPELINE_NUMBER", LabelKey: "task.form.scriptVarPipelineNumber", Scope: gateScriptEvent,
		value: func(_ *model.ScheduledTask, _ *MailEventContext, ec *EventContext, _ *WebhookEventContext) string {
			return pipelineField(*ec, func(p *forge.PipelineRun) string {
				if p.Number <= 0 {
					return ""
				}
				return strconv.Itoa(p.Number)
			})
		},
	},
	{
		Name: "CLAWBENCH_PIPELINE_REF", LabelKey: "task.form.scriptVarPipelineRef", Scope: gateScriptEvent,
		value: func(_ *model.ScheduledTask, _ *MailEventContext, ec *EventContext, _ *WebhookEventContext) string {
			return pipelineField(*ec, func(p *forge.PipelineRun) string { return p.Ref })
		},
	},
	{
		Name: "CLAWBENCH_PIPELINE_SHA", LabelKey: "task.form.scriptVarPipelineSha", Scope: gateScriptEvent,
		value: func(_ *model.ScheduledTask, _ *MailEventContext, ec *EventContext, _ *WebhookEventContext) string {
			return pipelineField(*ec, func(p *forge.PipelineRun) string { return p.SHA })
		},
	},

	// ── Webhook ──────────────────────────────────────────────────────────
	{
		Name: "CLAWBENCH_WEBHOOK_CONTENT_TYPE", LabelKey: "task.form.scriptVarWebhookContentType", Scope: gateScriptWebhook,
		value: func(_ *model.ScheduledTask, _ *MailEventContext, _ *EventContext, wc *WebhookEventContext) string {
			return wc.ContentType
		},
	},
	{
		Name: "CLAWBENCH_WEBHOOK_RECEIVED_AT", LabelKey: "task.form.scriptVarWebhookReceivedAt", Scope: gateScriptWebhook,
		value: func(_ *model.ScheduledTask, _ *MailEventContext, _ *EventContext, wc *WebhookEventContext) string {
			return wc.ReceivedAt
		},
	},
}

// gateScriptTriggerName renders the trigger kind the script is running for.
// It follows the task's configured mode, not the raw triggerType: a manual run
// of a cron task is still a cron task as far as the gate is concerned.
func gateScriptTriggerName(task *model.ScheduledTask) string {
	switch {
	case task.IsEmailTriggered():
		return "email"
	case task.IsEventTriggered():
		return "event"
	case task.IsWebhookTriggered():
		return "webhook"
	default:
		return "cron"
	}
}

// gateScriptInput builds the environment and stdin for one run.
func gateScriptInput(task *model.ScheduledTask, mc *MailEventContext, ec *EventContext, wc *WebhookEventContext) ScriptInput {
	env := make(map[string]string, len(gateScriptVars))
	for _, v := range gateScriptVars {
		switch v.Scope {
		case gateScriptMail:
			if mc == nil {
				continue
			}
		case gateScriptEvent:
			if ec == nil {
				continue
			}
		case gateScriptWebhook:
			if wc == nil {
				continue
			}
		}
		value := v.value(task, mc, ec, wc)
		if value == "" && !v.Always {
			continue
		}
		env[v.Name] = value
	}

	in := ScriptInput{Env: env}
	switch {
	case mc != nil:
		in.Stdin = mc.Body
	case ec != nil:
		in.Stdin = eventScriptStdin(ec)
	case wc != nil:
		in.Stdin = wc.Body
	}
	return in
}

// eventScriptStdin picks the text this event is "about": the new comment for a
// comment event, otherwise the item description. Both are capped like the
// prompt's own body variables so a huge description cannot flood the script.
func eventScriptStdin(ec *EventContext) string {
	if ec.EventType == "commented" && ec.CommentBody != "" {
		return textutil.TruncateRunes(ec.CommentBody, eventBodyMaxRunes, "...(truncated)")
	}
	return textutil.TruncateRunes(ec.Body, eventBodyMaxRunes, "...(truncated)")
}

// boolFlag renders a boolean as 1/0 for shell-friendly tests.
func scriptBoolFlag(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

// AppWorkspaceResolver returns the working directory an app-created task's
// script must run in, or "" when the app (and therefore its workspace) is gone.
//
// Injected at startup instead of importing internal/apphost: the scheduler sits
// below the app host, and a direct import would drag the whole process
// supervisor into every task test.
var AppWorkspaceResolver func(appID string) string

// taskScriptWorkDir decides where a task's gate script runs.
//
// A user-created task runs in the project directory — that is the place they
// had in mind when they wrote it. An app-created task must run in that app's own
// workspace: the app declared "run a script", not "run a script with the whole
// project as its working directory", and `script.run` gives it exactly the
// workspace. Falling back to the project root when the workspace is missing
// would hand the app a far bigger grant than it ever asked for, so "" (fail the
// run) is the only safe answer there.
func taskScriptWorkDir(task *model.ScheduledTask, projectPath string) string {
	if task.AppID == "" {
		return projectPath
	}
	if AppWorkspaceResolver == nil {
		return ""
	}
	return AppWorkspaceResolver(task.AppID)
}

// runGateScript runs a task's gate script in the directory that task is allowed
// to touch.
func runGateScript(ctx context.Context, task *model.ScheduledTask, projectPath string,
	mc *MailEventContext, ec *EventContext, wc *WebhookEventContext,
) ScriptResult {
	dir := taskScriptWorkDir(task, projectPath)
	if dir == "" {
		return ScriptResult{
			Outcome: ScriptFailed,
			Stderr:  "app workspace is unavailable: the app may have been removed",
			Err:     errAppWorkspaceUnavailable,
		}
	}
	return RunTaskScript(ctx, task.Script, dir, scriptTimeoutDuration(task.ScriptTimeout),
		gateScriptInput(task, mc, ec, wc))
}

var errAppWorkspaceUnavailable = errors.New("app workspace is unavailable")
