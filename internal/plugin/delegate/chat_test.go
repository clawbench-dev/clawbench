package delegate

import (
	"context"
	"database/sql"
	"testing"

	"clawbench/internal/ai"
	"clawbench/internal/handlertest"
	"clawbench/internal/service"
	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

func openChatMember(t *testing.T, project, leadID, memberID string) string {
	t.Helper()
	r := userRequest(t, "POST", "sessions/"+leadID+"/member", project, map[string]string{"id": memberID})
	sid := decode[map[string]string](t, handlertest.Call(sessionsRoute, r), 200)["sessionId"]
	require.NotEmpty(t, sid)
	require.NotEqual(t, leadID, sid)
	require.True(t, service.IsDelegateMemberSession(sid))
	return sid
}

func requireIdleChatLead(t *testing.T, leadID string) {
	t.Helper()
	var tasks, batches int
	require.NoError(t, store.ReadDB().QueryRow(`SELECT
		(SELECT COUNT(*) FROM delegate_tasks WHERE lead_session_id=?),
		(SELECT COUNT(*) FROM delegate_batches WHERE lead_session_id=?)`, leadID, leadID).Scan(&tasks, &batches))
	require.Zero(t, tasks)
	require.Zero(t, batches)
	require.False(t, service.IsSessionRunning(leadID))
	require.Zero(t, service.GetQueuedCount(leadID))
	count, err := service.GetChatMessageCount(leadID)
	require.NoError(t, err)
	require.Zero(t, count)
}

func TestMemberChatOpen(t *testing.T) {
	project, pid, g := setup(t)
	sid := lead(t, pid, g)
	path := "sessions/" + sid + "/member"
	writer := g.Members[0]
	body := map[string]string{"id": writer.ID}
	otherProject := t.TempDir()
	checkAccess := func() {
		t.Helper()
		require.Equal(t, 403, handlertest.Call(sessionsRoute, userRequest(t, "POST", path, otherProject, body)).Code)
		require.Equal(t, 403, handlertest.Call(sessionsRoute, mcpRequest(t, "POST", path, project, sid, body)).Code)
	}
	checkAccess()
	for _, id := range []string{"", "unknown", writer.Name} {
		r := userRequest(t, "POST", path, project, map[string]string{"id": id})
		require.Equal(t, 404, handlertest.Call(sessionsRoute, r).Code, id)
	}
	ids, err := service.ListDelegateMemberIDs(sid)
	require.NoError(t, err)
	require.Empty(t, ids)

	first := openChatMember(t, project, sid, writer.ID)
	checkAccess()
	require.Equal(t, first, openChatMember(t, project, sid, writer.ID))
	ids, err = service.ListDelegateMemberIDs(sid)
	require.NoError(t, err)
	require.Equal(t, []string{first}, ids)
	require.NotEqual(t, first, openChatMember(t, project, sid, g.Members[1].ID))
	require.NotEqual(t, first, openChatMember(t, project, lead(t, pid, g), writer.ID))
	requireIdleChatLead(t, sid)
}

type memberChatCall struct {
	session, project   string
	agent, backend     string
	mode, instructions string
	row                service.QueuedRow
	err                error
	release            chan struct{}
}

func memberChatEngine(t *testing.T, leadID string) (*engine, <-chan memberChatCall) {
	t.Helper()
	oldWake, oldPaused := service.WakeDelegateQueue, service.QueuePaused
	t.Cleanup(func() { service.WakeDelegateQueue, service.QueuePaused = oldWake, oldPaused })
	service.WakeDelegateQueue, service.QueuePaused = Wake, Paused

	// Drive schedule and completion from the test so we can inspect each occupied slot.
	e := runEngine(t, nil)
	e.approvalTimeout = 0
	claim := runtime.Claim
	runtime.Claim = func(id string) (context.Context, bool) {
		if id == leadID {
			t.Error("private chat tried to start the lead")
			return nil, false
		}
		return claim(id)
	}
	runtime.ResumeQueue = func(id string) bool {
		if id == leadID {
			t.Error("private chat tried to resume the lead")
		}
		return false
	}
	calls := make(chan memberChatCall)
	runtime.Chat = func(owner context.Context, session, project, _ string, prepare func() (string, string, string, string, error)) {
		defer runtime.Finish(owner, session)
		call := memberChatCall{session: session, project: project, release: make(chan struct{})}
		var ok bool
		call.row, _, ok, call.err = service.ClaimNextAndMaterialize(session)
		if ok && call.err == nil {
			call.agent, call.backend, call.mode, call.instructions, call.err = prepare()
		} else if call.err == nil {
			call.err = sql.ErrNoRows
		}
		select {
		case calls <- call:
		case <-e.ctx.Done():
			return
		}
		select {
		case <-call.release:
		case <-e.ctx.Done():
		}
	}
	return e, calls
}

func (c memberChatCall) finish(t *testing.T, e *engine) {
	t.Helper()
	close(c.release)
	id := await(t, e.completed)
	require.Equal(t, "chat:"+c.session, id)
	e.workers.Wait()
	delete(e.active, id)
	require.False(t, service.IsSessionRunning(c.session))
	_, active := e.turns.Load(c.session)
	require.False(t, active)
	_, denied := e.denied.Load(c.session)
	require.False(t, denied)
}

func TestMemberChatScheduling(t *testing.T) {
	project, pid, g := setup(t)
	auto := true
	g.Members[1].AutoApprove = &auto
	g.Members[1].Brief = "Review the patch"
	g.Members[1].ModeID = "code" // A stale mode must not grant write access.
	sid := lead(t, pid, g)
	writer := openChatMember(t, project, sid, g.Members[0].ID)
	reader := openChatMember(t, project, sid, g.Members[1].ID)
	e, calls := memberChatEngine(t, sid)
	enqueue := func(session, text string) {
		t.Helper()
		started, msgID, err := service.EnqueueAndMaybeStart(service.EnqueueStartConfig{
			SessionID: session, ProjectPath: project, BackendName: "custom-acp", AgentID: "test-delegate",
			Message: text, QueueID: "q-" + session,
		})
		require.NoError(t, err)
		require.False(t, started)
		require.Zero(t, msgID)
		await(t, e.wake)
	}

	// Another lead holds the project's writer slot. The reviewer is busy on
	// this lead, even though the service has already released its session.
	e.active["writing"] = &runningTask{
		taskState: taskState{ID: "writing", LeadID: lead(t, pid, g), MemberID: g.Members[0].ID, Kind: kindExecute},
		project:   project,
	}
	e.active["reviewing"] = &runningTask{
		taskState: taskState{ID: "reviewing", LeadID: sid, MemberID: g.Members[1].ID, Kind: "review"},
		project:   project, session: reader,
	}
	enqueue(writer, "private request")
	enqueue(reader, "private review")
	e.schedule()
	require.Len(t, e.active, 2)
	require.Equal(t, 1, service.GetQueuedCount(reader))

	// Releasing the reviewer lets it pass the blocked writer in the queue.
	delete(e.active, "reviewing")
	e.schedule()
	require.NotContains(t, e.active, "chat:"+writer)
	require.Equal(t, 1, service.GetQueuedCount(writer))
	require.Contains(t, e.active, "chat:"+reader)
	review := await(t, calls)
	require.NoError(t, review.err)
	require.Equal(t, reader, review.session)
	require.Equal(t, project, review.project)
	require.Equal(t, "private review", review.row.Content)
	require.Empty(t, review.row.Source)
	require.Equal(t, "test-delegate", review.agent)
	require.Equal(t, "custom-acp", review.backend)
	require.NotEqual(t, "code", review.mode)
	require.Contains(t, review.instructions, g.Members[1].Brief)
	require.Contains(t, review.instructions, "只读成员")
	require.True(t, e.active["chat:"+reader].executeOverlap.Load())
	require.True(t, service.IsSessionRunning(reader))
	_, active := e.turns.Load(reader)
	require.True(t, active)
	require.Equal(t, ai.PermissionAllow, Permission(context.Background(), reader, "read", "tool", "input"))
	for _, kind := range []string{"edit", "delete", "move"} {
		require.Equal(t, ai.PermissionDeny, Permission(context.Background(), reader, kind, "tool", "input"), kind)
	}
	requireIdleChatLead(t, sid)
	review.finish(t, e)

	// Settings changed while waiting must be applied to this same conversation.
	m := g.Members[0]
	m.Model, m.ModeID, m.Brief = "astro", "code", "Apply the patch"
	require.NoError(t, editMember(sid, pid, m))
	delete(e.active, "writing")
	e.schedule()
	write := await(t, calls)
	require.NoError(t, write.err)
	require.Equal(t, writer, write.session)
	require.Equal(t, "q-"+writer, write.row.QueueID)
	require.Equal(t, "private request", write.row.Content)
	require.Equal(t, m.ModeID, write.mode)
	require.Equal(t, m.Model, service.GetSessionModel(writer))
	require.Contains(t, write.instructions, m.Brief)
	require.NotContains(t, write.instructions, "只读成员")
	_, err := service.AddChatMessage(project, write.backend, writer, "assistant", "private answer", nil, false, "")
	require.NoError(t, err)
	write.finish(t, e)
	e.schedule()
	e.deliverReady()
	require.Empty(t, e.active)
	require.Zero(t, service.GetQueuedCount(writer))
	count, err := service.GetChatMessageCount(writer)
	require.NoError(t, err)
	require.Equal(t, 2, count)
	requireIdleChatLead(t, sid)
}

func TestMemberChatPause(t *testing.T) {
	project, pid, g := setup(t)
	sid := lead(t, pid, g)
	m := g.Members[0]
	writer := openChatMember(t, project, sid, m.ID)
	e, calls := memberChatEngine(t, sid)
	cfg := service.EnqueueStartConfig{
		SessionID: writer, ProjectPath: project, BackendName: "custom-acp", AgentID: m.AgentID, Message: "before pause",
	}
	_, _, err := service.EnqueueAndMaybeStart(cfg)
	require.NoError(t, err)
	require.NoError(t, e.control(sid, true))
	cfg.Message = "while paused"
	_, _, err = service.EnqueueAndMaybeStart(cfg)
	require.Error(t, err)
	e.schedule()
	require.Empty(t, e.active)
	require.Equal(t, 1, service.GetQueuedCount(writer))
	// A worker already selected before the pause must recheck at preparation.
	_, err = prepareChat(context.Background(), &runningTask{
		taskState: taskState{LeadID: sid, MemberID: m.ID, Kind: m.Zone}, session: writer, project: project,
	})
	require.ErrorIs(t, err, sql.ErrNoRows)

	require.NoError(t, e.control(sid, false))
	e.schedule()
	call := await(t, calls)
	require.NoError(t, call.err)
	require.Equal(t, writer, call.session)
	require.Equal(t, "before pause", call.row.Content)
	call.finish(t, e)
	require.Zero(t, service.GetQueuedCount(writer))
	requireIdleChatLead(t, sid)
}
