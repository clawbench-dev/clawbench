package delegate

import (
	"context"
	"encoding/json"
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
	for _, ddl := range []string{handlertest.FullSchema, dbschema.DelegateDDL, dbschema.NotificationsDDL, "PRAGMA foreign_keys=ON"} {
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
		Claim: service.TryClaimSessionRun, Finish: service.FinishClaimedSessionRun, Cancel: service.CancelSession,
		ShuttingDown: func() bool { return false }, PersistThinking: service.PersistThinkingEffortPick,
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
	out, err := createLead(pid, g)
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
	memberID, err := memberSession(sid, project, g.Members[0])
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
	e.runTurn = func(ctx context.Context, sid, project, backend, agent, mid, effort, mode, prompt string) TurnResult {
		req := service.BuildChatRequest(prompt, sid, project, backend, agent, mid, effort, mode, project, false)
		if _, err := service.AddChatMessage(project, backend, sid, "user", prompt, nil, false, ""); err != nil {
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
	writer, err := memberSession(sid, project, g.Members[0])
	require.NoError(t, err)
	reader, err := memberSession(sid, project, g.Members[1])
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
	memberSessionID, err := memberSession(sid, project, g.Members[1])
	require.NoError(t, err)
	_, tasks, err := submit(sid, []taskInput{{Member: "Reviewer", Kind: "review", Task: "check"}})
	require.NoError(t, err)
	tasks[0].LeadID = sid
	e := newEngine()
	defer e.cancel()
	var prompts []string
	e.runTurn = func(ctx context.Context, session, project, backend, agent, mid, effort, mode, prompt string) TurnResult {
		prompts = append(prompts, prompt)
		if len(prompts) == 1 {
			require.Equal(t, ai.PermissionDeny, e.permission(ctx, session, "edit", "tool", "input"))
			return TurnResult{CancelReason: "permission_denied"}
		}
		msg, err := service.AddChatMessage(project, backend, session, "assistant", "review done", nil, false, "")
		require.NoError(t, err)
		return TurnResult{MsgID: msg, ReceivedTerminal: true}
	}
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
	memberID, err := memberSession(sid, project, g.Members[0])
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
	_, pid, g := setup(t)
	sid := lead(t, pid, g)
	state, err := readState(sid, g)
	require.NoError(t, err)
	raw, err := json.Marshal(state)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"delegate":true`)
	require.Contains(t, string(raw), `"tasks":[]`)
	require.Contains(t, string(raw), `"status":"idle"`)
}

// A deleted agent's conversations go to a replacement. The snapshot still names
// the old agent, so the member must follow its session row.
func TestSnapshotFollowsTakeover(t *testing.T) {
	project, pid, g := setup(t)
	g.Members[0].Model, g.Members[0].ThinkingEffort = "old-model", "high"
	sid := lead(t, pid, g)
	memberID, err := memberSession(sid, project, g.Members[0])
	require.NoError(t, err)
	_, err = store.WriteExec("UPDATE chat_sessions SET agent_id='replacement' WHERE id=?", memberID)
	require.NoError(t, err)

	snap, err := snapshot(sid)
	require.NoError(t, err)
	require.Equal(t, agentConfig{AgentID: "replacement"}, snap.Members[0].agentConfig)
	require.Equal(t, "Writer", snap.Members[0].Name)
	require.Equal(t, g.Members[1], snap.Members[1])
}

// Stopping a member must not notify the user as if one of their own
// conversations had been cancelled.
func TestMemberCancelIsNotNotified(t *testing.T) {
	project, pid, g := setup(t)
	sid := lead(t, pid, g)
	memberID, err := memberSession(sid, project, g.Members[0])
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
