package delegate

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"clawbench/internal/ai"
	"clawbench/internal/dbschema"
	"clawbench/internal/handlertest"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

func setup(t *testing.T) (string, int64, group) {
	t.Helper()
	env, cleanup := handlertest.Setup(t)
	t.Cleanup(cleanup)
	for _, ddl := range []string{handlertest.FullSchema, dbschema.DelegateDDL, dbschema.DelegatePurgeDDL, dbschema.NotificationsDDL, "PRAGMA foreign_keys=ON"} {
		_, err := store.WriteExec(ddl)
		require.NoError(t, err)
	}
	old := model.GetAgentList()
	t.Cleanup(func() {
		agents := make(map[string]*model.Agent)
		for _, a := range old {
			agents[a.ID] = a
		}
		model.ReplaceAgents(agents, old)
	})
	a := &model.Agent{ID: "test-delegate", Name: "Test", Backend: "custom-acp"}
	model.ReplaceAgents(map[string]*model.Agent{a.ID: a}, []*model.Agent{a})
	previous := runtime
	t.Cleanup(func() { Wire(previous) })
	Wire(Runtime{
		HardDelete: service.HardDeleteSessionTx,
		Claim:      service.TryClaimSessionRun, Finish: service.FinishClaimedSessionRun, Cancel: service.CancelSession,
		ShuttingDown: func() bool { return false }, InitialState: service.InitialSessionSettings,
		Running: service.IsSessionRunning, NextNumber: service.NextSessionNumber,
		Pause: service.PauseSession, ResumeQueue: func(string) bool { return false }, Changed: func(string) {},
		Enqueue: func(lead, project, backend, agent, qid, text string) error {
			_, err := service.AddQueuedMessage(project, backend, lead, text, nil, qid, "", "delegate")
			return err
		},
	})
	pid, err := store.ProjectIDForPath(env.ProjectDir)
	require.NoError(t, err)
	c := agentConfig{AgentID: a.ID}
	g := group{Name: "Group", groupConfig: groupConfig{Lead: c, Members: []member{
		{agentConfig: c, Name: " Writer ", Zone: "execute", Uses: []string{"review"}},
		{agentConfig: c, Name: "Reviewer", Zone: "readonly", Uses: []string{"review"}},
	}}}
	require.NoError(t, saveGroup(&g, pid))
	return env.ProjectDir, pid, g
}

func lead(t *testing.T, pid int64, g group) string {
	t.Helper()
	out, err := createLead(pid, g, "New session")
	require.NoError(t, err)
	return out["sessionId"]
}

func TestGroupValidationAndSnapshot(t *testing.T) {
	_, pid, g := setup(t)
	require.Equal(t, "Writer", g.Members[0].Name)
	require.Empty(t, g.Members[0].Uses)
	for _, name := range []string{" writer ", "line\nbreak", "\nname", "", strings.Repeat("字", 33)} {
		edited := g
		edited.Members = append([]member(nil), g.Members...)
		edited.Members[1].Name = name
		require.Error(t, normalizeGroup(&edited, pid))
	}
	edited := g
	edited.Members = append([]member(nil), g.Members...)
	edited.Members[1].Uses = nil
	require.Error(t, normalizeGroup(&edited, pid))
	sid := lead(t, pid, g)
	g.Name = "Changed"
	require.NoError(t, saveGroup(&g, pid))
	snap, err := snapshot(sid)
	require.NoError(t, err)
	require.Equal(t, "Group", snap.Name)
	_, err = store.WriteExec("DELETE FROM delegate_groups WHERE id=?", g.ID)
	require.NoError(t, err)
	_, err = snapshot(sid)
	require.NoError(t, err)
}

func TestTaskValidationAtomicAndMCPIdentity(t *testing.T) {
	project, pid, g := setup(t)
	sid := lead(t, pid, g)
	memberID, err := memberSession(sid, project, g.Members[0].ID)
	require.NoError(t, err)
	for _, in := range []taskInput{{Member: "unknown", Kind: "execute", Task: "x"}, {Member: "Reviewer", Kind: "execute", Task: "x"}, {Member: "Writer", Kind: "review", Task: "x"}, {Member: "Reviewer", Kind: "discuss", Task: "x"}} {
		_, _, err := submit(sid, []taskInput{{Member: "Writer", Kind: "execute", Task: "valid"}, in})
		require.Error(t, err)
	}
	var count int
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM delegate_batches").Scan(&count))
	require.Zero(t, count)
	middleware.SetMCPToken("delegate-test-token")
	t.Cleanup(func() { middleware.SetMCPToken("") })
	request := func(caller string, token bool) *http.Request {
		r := handlertest.WithProjectCookie(handlertest.NewRequest(t, "POST", prefix+"tasks", map[string]any{"tasks": []taskInput{{Member: "Writer", Kind: "execute", Task: "x"}}}), project)
		r.RemoteAddr = "127.0.0.1:1234"
		if token {
			r.Header.Set("X-ClawBench-MCP-Token", "delegate-test-token")
			r.Header.Set(middleware.SessionIDHeader, caller)
		}
		return r
	}
	for _, r := range []*http.Request{request(sid, false), request(memberID, true), request("", true)} {
		require.Equal(t, 403, handlertest.Call(submitRoute, r).Code)
	}
	require.Equal(t, 200, handlertest.Call(contextRoute, requestWithMethod(request(sid, true), "GET")).Code)
	id, ok := leadCaller(request(sid, true))
	require.True(t, ok)
	require.Equal(t, sid, id)
}

func requestWithMethod(r *http.Request, method string) *http.Request {
	r.Method = method
	return r
}

func TestBatchDeliveryRecovery(t *testing.T) {
	_, pid, g := setup(t)
	sid := lead(t, pid, g)
	e := newEngine()
	defer e.cancel()
	batch, tasks, err := submit(sid, []taskInput{{Member: "Writer", Kind: "execute", Task: "x"}, {Member: "Reviewer", Kind: "review", Task: "y"}})
	require.NoError(t, err)
	e.finish(tasks[0].ID, "done", "one", "", "")
	e.deliverReady()
	countQueue := func() int {
		var n int
		require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM queued_messages WHERE session_id=?", sid).Scan(&n))
		return n
	}
	require.Zero(t, countQueue())
	require.NoError(t, recoverTasks())
	e.deliverReady()
	e.deliverReady()
	require.Equal(t, 1, countQueue())
	got, err := queryTasks("WHERE id=?", tasks[1].ID)
	require.NoError(t, err)
	require.Equal(t, "failed", got[0].Status)
	require.Equal(t, "服务重启，任务中断", got[0].Error)
	// The crash window can contain either the queue entry or its materialized
	// history row. Both must suppress a recovery resend.
	for _, materialized := range []bool{false, true} {
		if materialized {
			_, _, ok, err := service.ClaimByQueueIDAndMaterialize(sid, "delegate-"+batch, false)
			require.NoError(t, err)
			require.True(t, ok)
		}
		_, err := store.WriteExec("UPDATE delegate_batches SET state='delivering' WHERE id=?", batch)
		require.NoError(t, err)
		e.deliverReady()
		if materialized {
			require.Zero(t, countQueue())
		} else {
			require.Equal(t, 1, countQueue())
		}
	}
}

func await[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for delegate worker")
		var zero T
		return zero
	}
}

func TestSchedulerSerialResumeAndStop(t *testing.T) {
	project, pid, g := setup(t)
	first, second := lead(t, pid, g), lead(t, pid, g)
	type run struct {
		session string
		resume  bool
		release chan struct{}
	}
	started := make(chan run, 4)
	e := newEngine()
	e.runTurn = func(ctx context.Context, turn Turn) TurnResult {
		sid, backend := turn.Session, turn.Backend
		req := service.BuildChatRequest(turn.Prompt, sid, project, backend, turn.Agent, turn.Model, turn.Effort, turn.Mode, project, false)
		if _, err := service.AddChatMessage(project, backend, sid, "user", turn.Message, nil, false, ""); err != nil {
			return TurnResult{Err: err.Error()}
		}
		r := run{sid, req.Resume, make(chan struct{})}
		started <- r
		select {
		case <-ctx.Done():
			return TurnResult{CancelReason: "user"}
		case <-r.release:
			msg, err := service.AddChatMessage(project, backend, sid, "assistant", "done", nil, false, "")
			if err != nil {
				return TurnResult{Err: err.Error()}
			}
			_, _ = store.WriteExec("UPDATE chat_sessions SET external_session_id='external-test' WHERE id=?", sid)
			return TurnResult{MsgID: msg, ReceivedTerminal: true}
		}
	}
	ready := make(chan struct{})
	close(ready)
	go e.loop(ready)
	t.Cleanup(func() { e.cancel(); <-e.finished })
	task := taskInput{Member: "Writer", Kind: "execute", Task: "x"}
	_, a, err := submit(first, []taskInput{task, task})
	require.NoError(t, err)
	_, b, err := submit(second, []taskInput{task, task})
	require.NoError(t, err)
	r1 := await(t, started)
	require.False(t, r1.resume)
	require.NoError(t, e.requestStop(context.Background(), b[1].ID))
	q, err := queryTasks("WHERE id=?", b[0].ID)
	require.NoError(t, err)
	require.Equal(t, "queued", q[0].Status)
	close(r1.release)
	r2 := await(t, started)
	require.Equal(t, r1.session, r2.session)
	require.True(t, r2.resume)
	require.NoError(t, e.requestStop(context.Background(), a[1].ID))
	r3 := await(t, started)
	require.NotEqual(t, r1.session, r3.session)
	require.NoError(t, e.requestStop(context.Background(), b[0].ID))
	require.Eventually(t, func() bool {
		tasks, err := queryTasks("WHERE lead_session_id=? ORDER BY rowid", second)
		return err == nil && len(tasks) == 2 && tasks[0].Status == "cancelled" && tasks[1].Status == "cancelled"
	}, 5*time.Second, 10*time.Millisecond)
	require.Equal(t, first, service.ResolveTimelineSessionID(r1.session))
	var n int
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM chat_history WHERE session_id=?", r1.session).Scan(&n))
	require.GreaterOrEqual(t, n, 3)
	require.Equal(t, project, store.GetSessionProjectPath(r1.session))
}

func TestApprovalsAndReadonlyDenial(t *testing.T) {
	project, pid, g := setup(t)
	g.LeadApproves = true
	sid := lead(t, pid, g)
	writer, err := memberSession(sid, project, g.Members[0].ID)
	require.NoError(t, err)
	reader, err := memberSession(sid, project, g.Members[1].ID)
	require.NoError(t, err)
	e := newEngine()
	defer e.cancel()
	for _, kind := range []string{"edit", "delete", "move"} {
		require.Equal(t, ai.PermissionDeny, e.permission(context.Background(), reader, kind, "tool", "input"))
	}
	notices := make(chan string, 1)
	e.enqueue = func(_, _, _, _, qid, message string) error {
		if !strings.Contains(message, "ask_user") {
			t.Error("approval message must mention ask_user")
		}
		notices <- strings.TrimPrefix(qid, "delegate-approval-")
		return nil
	}
	for _, tc := range []struct {
		decision string
		want     ai.PermissionDecision
	}{{"approve", ai.PermissionAllow}, {"reject", ai.PermissionDeny}, {"ask_user", ai.PermissionAskUser}} {
		result := make(chan ai.PermissionDecision, 1)
		go func() { result <- e.permission(context.Background(), writer, "execute", "tool", "input") }()
		id := await(t, notices)
		require.True(t, e.waiting(writer))
		require.False(t, e.decide("different-lead", id, tc.decision))
		require.True(t, e.decide(sid, id, tc.decision))
		require.False(t, e.decide(sid, id, tc.decision))
		require.Equal(t, tc.want, await(t, result))
	}
	e.approvalTimeout = time.Millisecond
	require.Equal(t, ai.PermissionAskUser, e.permission(context.Background(), writer, "execute", "tool", "input"))
	<-notices
	require.False(t, e.waiting(writer))
	e.approvalTimeout = 10 * time.Second
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan ai.PermissionDecision, 1)
	go func() { result <- e.permission(ctx, writer, "execute", "tool", "input") }()
	await(t, notices)
	cancel()
	require.Equal(t, ai.PermissionDeny, await(t, result))
	require.False(t, e.waiting(writer))
}

func TestReadonlyRetryAfterDeniedEdit(t *testing.T) {
	project, pid, g := setup(t)
	sid := lead(t, pid, g)
	memberSessionID, err := memberSession(sid, project, g.Members[1].ID)
	require.NoError(t, err)
	_, tasks, err := submit(sid, []taskInput{{Member: "Reviewer", Kind: "review", Task: "check"}})
	require.NoError(t, err)
	tasks[0].LeadID = sid
	e := newEngine()
	defer e.cancel()
	var prompts []string
	e.runTurn = func(ctx context.Context, turn Turn) TurnResult {
		session, backend := turn.Session, turn.Backend
		prompts = append(prompts, turn.Prompt)
		if len(prompts) == 1 {
			require.Equal(t, ai.PermissionDeny, e.permission(ctx, session, "edit", "tool", "input"))
			return TurnResult{StopReason: "cancelled", ReceivedTerminal: true}
		}
		msg, err := service.AddChatMessage(project, backend, session, "assistant", "review done", nil, false, "")
		require.NoError(t, err)
		return TurnResult{MsgID: msg, ReceivedTerminal: true}
	}
	_, err = claimTask(tasks[0])
	require.NoError(t, err)
	e.run(context.Background(), &runningTask{taskState: tasks[0], project: project, session: memberSessionID}, g.Members[1])
	require.Len(t, prompts, 2)
	require.Contains(t, prompts[1], "编辑已被拒绝")
	result, err := queryTasks("WHERE id=?", tasks[0].ID)
	require.NoError(t, err)
	require.Equal(t, "done", result[0].Status)
	require.Equal(t, "review done", result[0].Result)
}

func TestPermanentDeleteMemberHistory(t *testing.T) {
	project, pid, g := setup(t)
	sid := lead(t, pid, g)
	memberID, err := memberSession(sid, project, g.Members[0].ID)
	require.NoError(t, err)
	_, err = service.AddChatMessage(project, "custom-acp", memberID, "user", "private", nil, false, "")
	require.NoError(t, err)
	require.NoError(t, service.HardDeleteSession(sid))
	for _, q := range []string{"SELECT COUNT(*) FROM chat_sessions WHERE id=?", "SELECT COUNT(*) FROM chat_history WHERE session_id=?", "SELECT COUNT(*) FROM delegate_members WHERE session_id=?"} {
		var count int
		require.NoError(t, store.ReadDB().QueryRow(q, memberID).Scan(&count))
		require.Zero(t, count)
	}
	_, err = store.WriteExec("INSERT INTO chat_history (project_id,backend,session_id,role,content) VALUES(?,?,?,?,?)", pid, "custom-acp", memberID, "assistant", "late")
	require.NoError(t, err)
	require.NoError(t, store.CleanDeletedDelegateMember(memberID))
	var count int
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM chat_history WHERE session_id=?", memberID).Scan(&count))
	require.Zero(t, count)
}

func TestSessionStateJSON(t *testing.T) {
	project, pid, g := setup(t)
	sid := lead(t, pid, g)
	memberID, err := memberSession(sid, project, g.Members[0].ID)
	require.NoError(t, err)
	_, err = store.WriteExec("UPDATE chat_sessions SET model=? WHERE id=?", "actual-child-model", memberID)
	require.NoError(t, err)
	state, err := readState(sid, g)
	require.NoError(t, err)
	raw, err := json.Marshal(state)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"delegate":true`)
	require.Contains(t, string(raw), `"tasks":[]`)
	require.Contains(t, string(raw), `"status":"idle"`)
	require.Equal(t, "actual-child-model", state.Members[0].Model)
}

// Stopping a member must not notify the user as if one of their own
// conversations had been cancelled.
func TestMemberCancelIsNotNotified(t *testing.T) {
	project, pid, g := setup(t)
	sid := lead(t, pid, g)
	memberID, err := memberSession(sid, project, g.Members[0].ID)
	require.NoError(t, err)
	for _, id := range []string{memberID, sid} {
		_, created := service.TryClaimSessionRun(id)
		require.True(t, created)
		require.True(t, service.CancelSession(id))
	}
	var subjects string
	require.NoError(t, store.ReadDB().QueryRow("SELECT COALESCE(GROUP_CONCAT(subject_id),'') FROM notifications").Scan(&subjects))
	require.Equal(t, sid, subjects)
}

func mcpRequest(t *testing.T, method, path, project, caller string, body any) *http.Request {
	t.Helper()
	middleware.SetMCPToken("delegate-test-token")
	t.Cleanup(func() { middleware.SetMCPToken("") })
	r := handlertest.WithProjectCookie(handlertest.NewRequest(t, method, prefix+path, body), project)
	r.RemoteAddr = "127.0.0.1:1234"
	r.Header.Set("X-ClawBench-MCP-Token", "delegate-test-token")
	r.Header.Set(middleware.SessionIDHeader, caller)
	return r
}

// An agent that could edit groups could give a read-only member write access.
func TestGroupsAreForTheUserOnly(t *testing.T) {
	project, pid, g := setup(t)
	sid := lead(t, pid, g)
	for _, method := range []string{"GET", "POST", "PUT", "DELETE"} {
		require.Equal(t, 403, handlertest.Call(groupsRoute, mcpRequest(t, method, "groups/"+g.ID, project, sid, g)).Code, method)
	}
	body := map[string]string{"groupId": g.ID}
	require.Equal(t, 403, handlertest.Call(sessionsRoute, mcpRequest(t, "POST", "sessions", project, sid, body)).Code)

	create := func() int {
		return handlertest.Call(sessionsRoute, handlertest.WithProjectCookie(handlertest.NewRequest(t, "POST", prefix+"sessions", body), project)).Code
	}
	agent := model.GetAgent("test-delegate")
	require.Equal(t, 200, create())
	limit := model.SessionMaxCount
	t.Cleanup(func() { model.SessionMaxCount = limit })
	model.SessionMaxCount = 2
	require.Equal(t, 409, create())
	model.SessionMaxCount = 0
	agent.Disabled = true
	require.Equal(t, 400, create())
}

func TestReadonlyModeOfBuiltinAgent(t *testing.T) {
	_, _, g := setup(t)
	registry := ai.GetAgentCapabilityRegistry()
	t.Cleanup(func() { registry.ResetForTest("test-delegate") })
	registry.UpdateModes("test-delegate", []ai.ModeDef{{ID: model.ModeFull}, {ID: model.ModeWrite}, {ID: model.ModeRead}})
	require.Equal(t, model.ModeRead, readonlyMode(g.Members[1]))
	require.Empty(t, readonlyMode(g.Members[0]))
}

// The permission request arrives on the agent connection, which survives a
// stop, so the pending approval has to end with the task.
func TestStopEndsPendingApproval(t *testing.T) {
	_, pid, g := setup(t)
	g.LeadApproves = true
	sid := lead(t, pid, g)
	e := newEngine()
	notices := make(chan string, 1)
	e.enqueue = func(_, _, _, _, qid, _ string) error {
		select {
		case notices <- qid:
		default:
		}
		return nil
	}
	decided := make(chan ai.PermissionDecision, 1)
	e.runTurn = func(_ context.Context, turn Turn) TurnResult {
		decided <- e.permission(context.Background(), turn.Session, "execute", "tool", "input")
		return TurnResult{CancelReason: "user"}
	}
	ready := make(chan struct{})
	close(ready)
	go e.loop(ready)
	t.Cleanup(func() { e.cancel(); <-e.finished })
	_, tasks, err := submit(sid, []taskInput{{Member: "Writer", Kind: "execute", Task: "x"}})
	require.NoError(t, err)
	id := strings.TrimPrefix(await(t, notices), "delegate-approval-")
	require.NoError(t, e.requestStop(context.Background(), tasks[0].ID))
	require.Equal(t, ai.PermissionDeny, await(t, decided))
	require.False(t, e.decide(sid, id, "approve"))
}

// Not knowing who asks must not fall back to the session's automatic approval.
func TestPermissionLookupFailureDenies(t *testing.T) {
	_, pid, g := setup(t)
	sid := lead(t, pid, g)
	e := newEngine()
	defer e.cancel()
	require.Equal(t, ai.PermissionDefault, e.permission(context.Background(), sid, "edit", "tool", "input"))
	_, err := store.WriteExec("DROP TABLE delegate_members")
	require.NoError(t, err)
	require.Equal(t, ai.PermissionDeny, e.permission(context.Background(), sid, "edit", "tool", "input"))
}

func TestResultsWaitForArchivedLead(t *testing.T) {
	_, pid, g := setup(t)
	sid := lead(t, pid, g)
	e := newEngine()
	defer e.cancel()
	_, tasks, err := submit(sid, []taskInput{{Member: "Writer", Kind: "execute", Task: "x"}})
	require.NoError(t, err)
	e.finish(tasks[0].ID, "done", "one", "", "")
	deliver := func(archived int) (queued int) {
		_, err := store.WriteExec("UPDATE chat_sessions SET archived=? WHERE id=?", archived, sid)
		require.NoError(t, err)
		e.deliverReady()
		require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM queued_messages WHERE session_id=?", sid).Scan(&queued))
		return queued
	}
	require.Zero(t, deliver(1))
	require.Equal(t, 1, deliver(0))
}

// A result may quote another batch's header; that is not a delivery.
func TestQuotedHeaderIsNotDelivery(t *testing.T) {
	project, pid, g := setup(t)
	sid := lead(t, pid, g)
	e := newEngine()
	defer e.cancel()
	batch, tasks, err := submit(sid, []taskInput{{Member: "Writer", Kind: "execute", Task: "x"}})
	require.NoError(t, err)
	_, err = store.WriteExec("INSERT INTO chat_history (project_id,backend,session_id,role,content,source) VALUES(?,'custom-acp',?,'user',?,'delegate')",
		pid, sid, batchHeader("other")+"\n\n"+batchHeader(batch))
	require.NoError(t, err)
	e.finish(tasks[0].ID, "done", "one", "", "")
	e.deliverReady()
	var queued int
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM queued_messages WHERE session_id=?", sid).Scan(&queued))
	require.Equal(t, 1, queued)
	require.Equal(t, project, store.GetSessionProjectPath(sid))
}

func TestStateKeepsEveryActiveTask(t *testing.T) {
	_, pid, g := setup(t)
	sid := lead(t, pid, g)
	inputs := make([]taskInput, 60)
	for i := range inputs {
		inputs[i] = taskInput{Member: "Writer", Kind: "execute", Task: "x"}
	}
	_, tasks, err := submit(sid, inputs)
	require.NoError(t, err)
	_, err = store.WriteExec("UPDATE delegate_tasks SET status='running' WHERE id=?", tasks[0].ID)
	require.NoError(t, err)
	state, err := readState(sid, g)
	require.NoError(t, err)
	require.Len(t, state.Tasks, 60)
	require.Equal(t, tasks[0].ID, state.Tasks[59].ID)
	_, err = store.WriteExec("UPDATE delegate_tasks SET status='done'")
	require.NoError(t, err)
	state, err = readState(sid, g)
	require.NoError(t, err)
	require.Len(t, state.Tasks, 50)
}

// A decision that arrives together with the stop must not let the tool run.
func TestStoppedTaskIgnoresApproval(t *testing.T) {
	project, pid, g := setup(t)
	g.LeadApproves = true
	sid := lead(t, pid, g)
	writer, err := memberSession(sid, project, g.Members[0].ID)
	require.NoError(t, err)
	e := newEngine()
	defer e.cancel()
	for range 50 {
		task, stop := context.WithCancel(context.Background())
		e.turns.Store(writer, task)
		// Both are ready before the request starts to wait.
		e.enqueue = func(_, _, _, _, qid, _ string) error {
			require.True(t, e.decide(sid, strings.TrimPrefix(qid, "delegate-approval-"), "approve"))
			stop()
			return nil
		}
		require.Equal(t, ai.PermissionDeny, e.permission(context.Background(), writer, "execute", "tool", "input"))
	}

	task, stop := context.WithCancel(context.Background())
	e.turns.Store(writer, task)
	e.enqueue = func(_, _, _, _, qid, _ string) error {
		stop()
		require.False(t, e.decide(sid, strings.TrimPrefix(qid, "delegate-approval-"), "approve"))
		return errors.New("queue is gone")
	}
	require.Equal(t, ai.PermissionDeny, e.permission(context.Background(), writer, "execute", "tool", "input"))
}

// Deleting an agent rewrites the members that used it. A task claimed after that
// must run with the replacement, also when its session exists already.
func TestStartUsesTheMemberAsConfiguredNow(t *testing.T) {
	project, pid, g := setup(t)
	sid := lead(t, pid, g)
	_, tasks, err := submit(sid, []taskInput{{Member: "Writer", Kind: "execute", Task: "x"}})
	require.NoError(t, err)
	tasks[0].LeadID = sid
	_, err = memberSession(sid, project, g.Members[0].ID)
	require.NoError(t, err)

	e := newEngine()
	defer e.cancel()
	agents := make(chan string, 1)
	e.runTurn = func(_ context.Context, turn Turn) TurnResult {
		agents <- turn.Agent
		return TurnResult{Err: "stop here"}
	}
	replacement := &model.Agent{ID: "replacement", Name: "Replacement", Backend: "custom-acp"}
	model.ReplaceAgents(map[string]*model.Agent{replacement.ID: replacement}, []*model.Agent{replacement})
	claim := runtime.Claim
	runtime.Claim = func(id string) (context.Context, bool) {
		_, err := store.WriteExec("UPDATE delegate_sessions SET snapshot_json=replace(snapshot_json,'test-delegate','replacement') WHERE session_id=?", sid)
		require.NoError(t, err)
		return claim(id)
	}
	require.NoError(t, e.start(tasks[0]))
	require.Equal(t, "replacement", await(t, agents))
	require.Equal(t, tasks[0].ID, await(t, e.completed))
	e.workers.Wait()
}

func TestSessionLimitHoldsForConcurrentRequests(t *testing.T) {
	project, _, g := setup(t)
	old := model.SessionMaxCount
	t.Cleanup(func() { model.SessionMaxCount = old })
	n, err := service.GetSessionCount(project)
	require.NoError(t, err)
	model.SessionMaxCount = n + 1
	codes := make(chan int, 8)
	for range cap(codes) {
		go func() {
			r := handlertest.NewRequest(t, "POST", prefix+"sessions", map[string]any{"groupId": g.ID})
			codes <- handlertest.Call(sessionsRoute, handlertest.WithProjectCookie(r, project)).Code
		}()
	}
	count := map[int]int{}
	for range cap(codes) {
		count[await(t, codes)]++
	}
	require.Equal(t, map[int]int{200: 1, 409: cap(codes) - 1}, count)
}
