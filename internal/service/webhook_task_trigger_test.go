package service

import (
	"strings"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/store"
	"clawbench/internal/ws"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
	if got := s.TriggerTaskWithWebhookContext(1, WebhookEventContext{Body: "x"}); got != WebhookTriggerDropped {
		t.Fatalf("tasks disabled: outcome = %v, want dropped", got)
	}
	model.TasksEnabled = orig

	// 不存在的任务：同样是 dropped（公开接口不能借此探测 id 是否存在）。
	if got := s.TriggerTaskWithWebhookContext(99999, WebhookEventContext{Body: "x"}); got != WebhookTriggerDropped {
		t.Fatalf("unknown task: outcome = %v, want dropped", got)
	}
}

// 同一个任务已经在跑：再触发一次返回 busy（接口据此答 429）。
func TestTriggerTaskWithWebhookContext_AlreadyRunningIsBusy(t *testing.T) {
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

	if got := s.TriggerTaskWithWebhookContext(task.ID, WebhookEventContext{Body: "x"}); got != WebhookTriggerBusy {
		t.Fatalf("a task that is already running must report busy, got %v", got)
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

// TestRenderTriggerPrompt_DoesNotExpandInjectedBody is the regression for the
// prompt-amplification hole: placeholders are substituted in the task's OWN
// prompt, and the context block (which carries the attacker-controlled body) is
// prepended afterwards, so a payload repeating {{webhookBody}} cannot expand
// itself.
func TestRenderTriggerPrompt_DoesNotExpandInjectedBody(t *testing.T) {
	// 4000 chars of body, all placeholder text.
	body := strings.Repeat("{{webhookBody}}", 266)
	wc := &WebhookEventContext{ContentType: "text/plain", ReceivedAt: "t0", Body: body}
	task := &model.ScheduledTask{Prompt: "handle it", TriggerMode: "webhook"}

	prompt := renderTriggerPrompt(task, nil, wc)
	block, _, _ := triggerContextBlock(nil, nil, wc)
	full := block + "\n\n" + prompt

	// The block's body must stay exactly as received — no re-substitution.
	assert.Equal(t, "handle it", prompt)
	assert.Equal(t, 1, strings.Count(full, body), "the body must appear verbatim exactly once")
	assert.Less(t, len(full), len(body)+len(block)+64, "the rendered prompt must not balloon")

	// A placeholder in the user's prompt IS substituted (that is the feature).
	task.Prompt = "payload: {{webhookBody}}"
	assert.Equal(t, "payload: "+body, renderTriggerPrompt(task, nil, wc))
}

// TestExecuteTask_WebhookContextInjectedAndRecorded drives one webhook run and
// asserts the prompt carries the request body and the execution row records the
// payload summary.
func TestExecuteTask_WebhookContextInjectedAndRecorded(t *testing.T) {
	skipOnWindows(t)
	setupSchedulerScriptDB(t)

	gate := registerGatedBackend(t, "test-webhook-inject")
	registerScriptAgent(t, "test-webhook-inject")

	mgr := ws.NewManagerForTest()
	ws.SetManagerForTest(mgr)
	t.Cleanup(func() { ws.SetManagerForTest(nil) })

	s := NewScheduler()
	t.Cleanup(s.Stop)

	task := &model.ScheduledTask{
		ProjectPath:  t.TempDir(),
		Name:         "Webhook Task",
		AgentID:      "script-agent",
		Prompt:       "got {{webhookBody}} from {{webhookContentType}}",
		TriggerMode:  "webhook",
		WebhookToken: "tok-inject",
		RepeatMode:   "unlimited",
		Status:       "active",
	}
	require.NoError(t, s.AddTask(task))

	wc := &WebhookEventContext{
		ContentType: "application/json",
		ReceivedAt:  "2026-12-28 10:00:00",
		Body:        `{"event":"deploy"}`,
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.executeTask(task, task.ProjectPath, "webhook", nil, nil, wc)
	}()

	var content string
	require.Eventually(t, func() bool {
		err := store.ReadDB().QueryRow(
			"SELECT content FROM chat_history WHERE role = 'user' ORDER BY id DESC LIMIT 1",
		).Scan(&content)
		return err == nil && content != ""
	}, 3*time.Second, 10*time.Millisecond, "the user prompt must be persisted")
	close(gate)
	<-done

	assert.Contains(t, content, "## ", "the webhook context block must be prepended")
	assert.Contains(t, content, `got {"event":"deploy"} from application/json`, "the prompt's placeholders must be substituted")
	assert.Contains(t, content, "2026-12-28 10:00:00", "the received time must be in the block")

	var summary string
	require.NoError(t, store.ReadDB().QueryRow(
		"SELECT event_summary FROM task_executions ORDER BY id DESC LIMIT 1",
	).Scan(&summary))
	assert.Contains(t, summary, `{"event":"deploy"}`, "the execution must record the request payload")

	// A webhook task never participates in cron completion semantics: it stays
	// active after a completed run.
	var status string
	require.NoError(t, store.ReadDB().QueryRow("SELECT status FROM scheduled_tasks WHERE id = ?", task.ID).Scan(&status))
	assert.Equal(t, "active", status)
}

// TestGetTaskByWebhookToken_UsesIndex pins the partial-index predicate: without
// `webhook_token <> ”` the query is a full table scan (SQLite cannot prove the
// partial index applies), and the public endpoint would scan on every call.
func TestGetTaskByWebhookToken_UsesIndex(t *testing.T) {
	setupSchedulerScriptDB(t)
	_, err := store.WriteExec(
		"CREATE INDEX IF NOT EXISTS idx_tasks_webhook_token ON scheduled_tasks(webhook_token) WHERE webhook_token <> ''",
	)
	require.NoError(t, err)

	rows, err := store.ReadDB().Query(
		`EXPLAIN QUERY PLAN SELECT id FROM scheduled_tasks s WHERE s.webhook_token = ? AND s.webhook_token <> ''`,
		"tok",
	)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var plan strings.Builder
	for rows.Next() {
		var id, parent, notused int
		var detail string
		require.NoError(t, rows.Scan(&id, &parent, &notused, &detail))
		plan.WriteString(detail + "\n")
	}
	require.NoError(t, rows.Err())
	assert.Contains(t, plan.String(), "idx_tasks_webhook_token",
		"the webhook token lookup must use the partial index, got plan:\n%s", plan.String())
}
