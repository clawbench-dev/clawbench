package service

import (
	"testing"

	"clawbench/internal/model"
)

// TestGateScriptInput_WebhookVars asserts the webhook env vars are set only for
// a webhook run and the body travels on stdin.
func TestGateScriptInput_WebhookVars(t *testing.T) {
	task := &model.ScheduledTask{TriggerMode: "webhook", Name: "w", ID: 3}
	wc := &WebhookEventContext{ContentType: "application/json", ReceivedAt: "t0", Body: "payload"}
	in := gateScriptInput(task, nil, nil, wc)
	if in.Env["CLAWBENCH_WEBHOOK_CONTENT_TYPE"] != "application/json" {
		t.Fatalf("missing webhook content type env, got %v", in.Env)
	}
	if in.Env["CLAWBENCH_WEBHOOK_RECEIVED_AT"] != "t0" {
		t.Fatalf("missing webhook received-at env, got %v", in.Env)
	}
	if in.Stdin != "payload" {
		t.Fatalf("stdin = %q, want the request body", in.Stdin)
	}
	if in.Env["CLAWBENCH_TRIGGER"] != "webhook" {
		t.Fatalf("CLAWBENCH_TRIGGER = %q, want webhook", in.Env["CLAWBENCH_TRIGGER"])
	}

	// The same vars must NOT appear for a cron run.
	cron := gateScriptInput(&model.ScheduledTask{TriggerMode: "cron"}, nil, nil, nil)
	if _, ok := cron.Env["CLAWBENCH_WEBHOOK_CONTENT_TYPE"]; ok {
		t.Fatal("webhook env leaked into a cron run")
	}
}

// TriggerTaskWithWebhookContext 的三条「不真的起一次运行」的分支：总开关关着、
// 任务不存在、任务已经在跑（返回 false 让接口答 429 而不是静默丢调用）。
func TestTriggerTaskWithWebhookContext_Guards(t *testing.T) {
	setupContinuationDB(t)
	s := NewScheduler()
	t.Cleanup(s.Stop)

	orig := model.TasksEnabled
	model.TasksEnabled = false
	if !s.TriggerTaskWithWebhookContext(1, WebhookEventContext{Body: "x"}) {
		t.Fatal("tasks disabled: the call is suppressed, not reported busy")
	}
	model.TasksEnabled = orig

	// 不存在的任务：同样当作已处理（公开接口不能借此探测 id 是否存在）。
	if !s.TriggerTaskWithWebhookContext(99999, WebhookEventContext{Body: "x"}) {
		t.Fatal("unknown task must be treated as handled")
	}
}

// 同一个任务已经在跑：再触发一次返回 false（接口据此答 429）。
func TestTriggerTaskWithWebhookContext_AlreadyRunningReturnsFalse(t *testing.T) {
	setupContinuationDB(t)
	s := NewScheduler()
	t.Cleanup(s.Stop)

	task := &model.ScheduledTask{
		ProjectPath: "/project", Name: "hook", AgentID: "a1", Prompt: "p",
		TriggerMode: model.TriggerModeWebhook, WebhookToken: "tok-busy",
		RepeatMode: "unlimited", Status: "active",
	}
	if err := s.AddTask(task); err != nil {
		t.Fatalf("add task: %v", err)
	}
	// 手工占住运行槽，模拟这一轮还没结束。
	s.taskRunning.Store(task.ID, struct{}{})
	defer s.taskRunning.Delete(task.ID)

	if s.TriggerTaskWithWebhookContext(task.ID, WebhookEventContext{Body: "x"}) {
		t.Fatal("a task that is already running must report busy")
	}
}

// 公开接口按 token 找任务：空 token 直接报错（不发查询），未知 token 也报错，
// 存在的能取回——接口只答 404，不区分「没这个 token」与「任务已删」。
func TestGetTaskByWebhookToken(t *testing.T) {
	setupContinuationDB(t)
	s := NewScheduler()
	t.Cleanup(s.Stop)

	if _, err := GetTaskByWebhookToken("   "); err == nil {
		t.Fatal("an empty token must be rejected")
	}
	if _, err := GetTaskByWebhookToken("nope"); err == nil {
		t.Fatal("an unknown token must not resolve")
	}

	task := &model.ScheduledTask{
		ProjectPath: "/project", Name: "hook", AgentID: "a1", Prompt: "p",
		TriggerMode: model.TriggerModeWebhook, WebhookToken: "tok-lookup",
		RepeatMode: "unlimited", Status: "active",
	}
	if err := s.AddTask(task); err != nil {
		t.Fatalf("add task: %v", err)
	}
	got, err := GetTaskByWebhookToken("tok-lookup")
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	if got.ID != task.ID || got.TriggerMode != model.TriggerModeWebhook {
		t.Fatalf("got %+v", got)
	}
}

// RegenerateWebhookToken 换新 token：旧 token 立刻失效，新 token 可用。
func TestRegenerateWebhookToken(t *testing.T) {
	setupContinuationDB(t)
	s := NewScheduler()
	t.Cleanup(s.Stop)

	task := &model.ScheduledTask{
		ProjectPath: "/project", Name: "hook", AgentID: "a1", Prompt: "p",
		TriggerMode: model.TriggerModeWebhook, WebhookToken: "tok-old",
		RepeatMode: "unlimited", Status: "active",
	}
	if err := s.AddTask(task); err != nil {
		t.Fatalf("add task: %v", err)
	}
	fresh, err := RegenerateWebhookToken(task.ID)
	if err != nil {
		t.Fatalf("regenerate: %v", err)
	}
	if fresh == "" || fresh == "tok-old" {
		t.Fatalf("token = %q, want a new non-empty token", fresh)
	}
	if _, err := GetTaskByWebhookToken("tok-old"); err == nil {
		t.Fatal("the old token must stop resolving")
	}
	if got, err := GetTaskByWebhookToken(fresh); err != nil || got.ID != task.ID {
		t.Fatalf("the new token must resolve to the same task, got %v / %v", got, err)
	}
}

// validateTaskTrigger 对 webhook 任务走 validateWebhookTask：没 token 的任务
// 在注册阶段就被拒（AddTask / UpdateTask 都会过这道）。
func TestValidateTaskTrigger_WebhookNeedsToken(t *testing.T) {
	if err := validateTaskTrigger(&model.ScheduledTask{TriggerMode: model.TriggerModeWebhook}); err == nil {
		t.Fatal("a webhook task without a token must be rejected at registration")
	}
	if err := validateTaskTrigger(&model.ScheduledTask{
		TriggerMode: model.TriggerModeWebhook, WebhookToken: "tok",
	}); err != nil {
		t.Fatalf("a webhook task with a token must pass, got %v", err)
	}
	// 其它 trigger 模式不受 webhook 校验影响。
	if err := validateTaskTrigger(&model.ScheduledTask{TriggerMode: model.TriggerModeCron}); err != nil {
		t.Fatalf("cron task must not need a token, got %v", err)
	}
}
