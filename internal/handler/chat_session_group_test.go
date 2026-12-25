package handler

import (
	"net/http"
	"testing"
	"time"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A group's members each own a separate ACP connection keyed by the MEMBER row
// id, so closing the group row's connection (the pre-existing behavior) leaves
// every member process alive. Archiving must close them all (decision #57).
func TestArchiveSession_ClosesGroupMemberConnections(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	groupID, hostMemberID, err := service.CreateGroup(env.ProjectDir, "讨论组", "claude", "claude", "Host")
	require.NoError(t, err)
	memberID, err := service.AddGroupMember(env.ProjectDir, groupID, "claude", "claude", "Claude")
	require.NoError(t, err)

	// Give the group a finalized message so archiving takes the soft-archive
	// path (the empty-session path hard-deletes and has its own close).
	_, err = service.AddChatMessage(env.ProjectDir, "claude", groupID, "user", "hello", nil, false, "")
	require.NoError(t, err)

	mgr := ai.GetACPConnManager()
	for _, sid := range []string{groupID, hostMemberID, memberID} {
		conn := &ai.ACPConn{}
		conn.SetClientForTest(ai.NewClawBenchACPClient())
		conn.SetSessionMappingForTest(sid, "acp-"+sid)
		mgr.SetConnForTest(sid, conn)
	}
	t.Cleanup(func() {
		mgr.CloseConn(groupID)
		mgr.CloseConn(hostMemberID)
		mgr.CloseConn(memberID)
	})

	req := newRequest(t, http.MethodDelete, "/api/ai/session?session_id="+groupID, nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ArchiveSession, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// CloseConn runs in a goroutine (it may block on cmd.Wait()), so poll.
	require.Eventually(t, func() bool {
		return mgr.GetConn(hostMemberID) == nil && mgr.GetConn(memberID) == nil
	}, 2*time.Second, 10*time.Millisecond, "member connections must be closed when the group is archived")
}

// Destroying a group must likewise close every member connection.
func TestDestroySession_ClosesGroupMemberConnections(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	groupID, hostMemberID, err := service.CreateGroup(env.ProjectDir, "讨论组", "claude", "claude", "Host")
	require.NoError(t, err)
	memberID, err := service.AddGroupMember(env.ProjectDir, groupID, "claude", "claude", "Claude")
	require.NoError(t, err)

	mgr := ai.GetACPConnManager()
	for _, sid := range []string{groupID, hostMemberID, memberID} {
		conn := &ai.ACPConn{}
		conn.SetClientForTest(ai.NewClawBenchACPClient())
		conn.SetSessionMappingForTest(sid, "acp-"+sid)
		mgr.SetConnForTest(sid, conn)
	}
	t.Cleanup(func() {
		mgr.CloseConn(groupID)
		mgr.CloseConn(hostMemberID)
		mgr.CloseConn(memberID)
	})

	req := newRequest(t, http.MethodDelete, "/api/ai/session/destroy?session_id="+groupID, nil)
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(DestroySession, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	require.Eventually(t, func() bool {
		return mgr.GetConn(hostMemberID) == nil && mgr.GetConn(memberID) == nil
	}, 2*time.Second, 10*time.Millisecond, "member connections must be closed when the group is destroyed")
}

// Toggling auto-approve on a group must apply to every MEMBER row, not just the
// group row: members each own an ACP connection keyed by their member row id,
// and the permission handler reads the member row's flag (decision #61). The
// group row has no connection, so the old code was a dead switch.
func TestServeAISessionUpdate_GroupAutoApproveAppliesToMembers(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	groupID, hostMemberID, err := service.CreateGroup(env.ProjectDir, "讨论组", "claude", "claude", "Host")
	require.NoError(t, err)
	memberID, err := service.AddGroupMember(env.ProjectDir, groupID, "claude", "claude", "Claude")
	require.NoError(t, err)

	// Both members have live ACP connections (registered under the MEMBER id).
	mgr := ai.GetACPConnManager()
	for _, sid := range []string{hostMemberID, memberID} {
		conn := &ai.ACPConn{}
		conn.SetClientForTest(ai.NewClawBenchACPClient())
		conn.SetSessionMappingForTest(sid, "acp-"+sid)
		mgr.SetConnForTest(sid, conn)
	}
	t.Cleanup(func() {
		mgr.CloseConn(hostMemberID)
		mgr.CloseConn(memberID)
	})

	req := newRequest(t, http.MethodPatch, "/api/ai/session/update", map[string]any{
		"sessionId":   groupID,
		"autoApprove": true,
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeAISessionUpdate, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Every member row must carry auto_approve=1.
	for _, id := range []string{hostMemberID, memberID} {
		assert.True(t, service.GetSessionAutoApprove(id),
			"member row %s must have auto_approve enabled", id)
	}
	// And every live member connection must have synced its runtime flag.
	assert.True(t, mgr.GetConn(hostMemberID).IsAutoApprove(), "host connection must sync auto-approve")
	assert.True(t, mgr.GetConn(memberID).IsAutoApprove(), "member connection must sync auto-approve")

	// Toggling back off must clear every member row too.
	req = newRequest(t, http.MethodPatch, "/api/ai/session/update", map[string]any{
		"sessionId":   groupID,
		"autoApprove": false,
	})
	req = withProjectCookie(req, env.ProjectDir)
	w = callHandler(ServeAISessionUpdate, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	for _, id := range []string{hostMemberID, memberID} {
		assert.False(t, service.GetSessionAutoApprove(id),
			"member row %s must have auto_approve disabled again", id)
	}
}

// An ordinary chat still uses the single-row path (no member fan-out).
func TestServeAISessionUpdate_ChatAutoApproveStillWorks(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sid, err := service.CreateSession(env.ProjectDir, "claude", "T", "claude", "", "default", "chat")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPatch, "/api/ai/session/update", map[string]any{
		"sessionId":   sid,
		"autoApprove": true,
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeAISessionUpdate, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.True(t, service.GetSessionAutoApprove(sid))
}

// The member-closing helper must be a no-op for an ordinary chat: it must not
// look up members (there are none) or close anything.
func TestCloseGroupMemberConns_NonGroupNoop(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sid, err := service.CreateSession(env.ProjectDir, "claude", "T", "claude", "", "default", "chat")
	require.NoError(t, err)

	mgr := ai.GetACPConnManager()
	conn := &ai.ACPConn{}
	conn.SetClientForTest(ai.NewClawBenchACPClient())
	conn.SetSessionMappingForTest(sid, "acp-"+sid)
	mgr.SetConnForTest(sid, conn)
	t.Cleanup(func() { mgr.CloseConn(sid) })

	closeGroupMemberConns(sid)

	assert.NotNil(t, mgr.GetConn(sid), "a non-group session must not be touched by the member closer")
	assert.Equal(t, "chat", service.GetSessionType(sid))
	_ = model.Agents
}

// Renaming a group MEMBER row via PATCH /api/ai/session must be ignored: a member
// row is a hidden session with no meaningful title (its display name lives in
// agent_name), so a rename is a no-op rather than a confusing title_source write.
func TestServeAISessionUpdate_RenameMemberRowIgnored(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	groupID, _, err := service.CreateGroup(env.ProjectDir, "讨论组", "claude", "claude", "Host")
	require.NoError(t, err)
	memberID, err := service.AddGroupMember(env.ProjectDir, groupID, "claude", "claude", "Claude")
	require.NoError(t, err)

	req := newRequest(t, http.MethodPatch, "/api/ai/session/update", map[string]any{
		"sessionId": memberID,
		"title":     "Renamed Member",
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeAISessionUpdate, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	title, err := store.GetSessionTitle(memberID)
	require.NoError(t, err)
	assert.Equal(t, "", title, "a member row's title must not be settable via the rename path")

	// The member's authoritative name (agent_name) is untouched.
	members, err := service.ListGroupMembers(groupID)
	require.NoError(t, err)
	for _, m := range members {
		if m.ID == memberID {
			assert.Equal(t, "Claude", m.Name, "the member display name must be unchanged")
		}
	}
}

// Every delegation member has a connection of its own, so closing the lead has
// to close them as well.
func TestDelegateMemberConnectionsAreClosed(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	lead, err := service.CreateSession(env.ProjectDir, "claude", "lead", "claude", "", "default", store.SessionTypeChat)
	require.NoError(t, err)
	memberID, err := service.CreateSession(env.ProjectDir, "claude", "Writer", "claude", "", "default", store.SessionTypeDelegateMember)
	require.NoError(t, err)
	_, err = store.WriteExec("UPDATE chat_sessions SET group_id = ? WHERE id = ?", lead, memberID)
	require.NoError(t, err)

	origTeardown := acpTeardown
	t.Cleanup(func() { acpTeardown = origTeardown })
	closed := make(chan string, 2)
	acpTeardown = func(id string, _ bool) { closed <- id }
	closeGroupMemberConns(lead)
	select {
	case id := <-closed:
		assert.Equal(t, memberID, id)
	case <-time.After(2 * time.Second):
		t.Fatal("the member connection was not closed")
	}

	_, err = store.WriteExec("ALTER TABLE chat_sessions RENAME TO hidden_sessions")
	require.NoError(t, err)
	closeGroupMemberConns(lead)
	assert.Empty(t, closed)
}
