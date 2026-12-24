package delegate

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clawbench/internal/ai"
	"clawbench/internal/handlertest"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/plugins"
	"clawbench/internal/service"
	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// userRequest is what the browser sends: a project cookie and no MCP token.
func userRequest(t *testing.T, method, path, project string, body any) *http.Request {
	t.Helper()
	return handlertest.WithProjectCookie(handlertest.NewRequest(t, method, prefix+path, body), project)
}

func decode[T any](t *testing.T, w *httptest.ResponseRecorder, status int) T {
	t.Helper()
	require.Equal(t, status, w.Code, w.Body.String())
	var out T
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	return out
}

// hideTable makes every query of a table fail, as a damaged database would.
func hideTable(t *testing.T, table string) {
	t.Helper()
	_, err := store.WriteExec("ALTER TABLE " + table + " RENAME TO hidden_" + table)
	require.NoError(t, err)
}

// runEngine installs an engine as the running one. With a nil turn nothing is
// scheduled, so submitted tasks stay queued.
func runEngine(t *testing.T, turn func(context.Context, string) TurnResult) *engine {
	t.Helper()
	e := newEngine()
	start := make(chan struct{})
	if turn != nil {
		e.runTurn = func(ctx context.Context, session, _, _, _, _, _, _, _ string) TurnResult { return turn(ctx, session) }
		close(start)
	}
	require.True(t, current.CompareAndSwap(nil, e))
	go e.loop(start)
	t.Cleanup(func() {
		e.cancel()
		<-e.finished
		current.Store(nil)
	})
	return e
}

func TestGroupRoutes(t *testing.T) {
	project, _, g := setup(t)
	call := func(method, path string, body any) *httptest.ResponseRecorder {
		return handlertest.Call(groupsRoute, userRequest(t, method, path, project, body))
	}
	type listing struct {
		Groups []group `json:"groups"`
	}

	second := g
	second.Name = "Second"
	created := decode[group](t, call("POST", "groups", second), 200)
	require.NotEqual(t, g.ID, created.ID)
	require.Empty(t, created.Issues)
	require.Len(t, decode[listing](t, call("GET", "groups", nil), 200).Groups, 2)

	created.Name = "Renamed"
	require.Equal(t, "Renamed", decode[group](t, call("PUT", "groups/"+created.ID, created), 200).Name)
	require.Equal(t, "Renamed", decode[group](t, call("GET", "groups/"+created.ID, nil), 200).Name)

	taken := created
	taken.Name = g.Name
	require.Equal(t, 400, call("PUT", "groups/"+created.ID, taken).Code)
	require.Equal(t, 400, call("POST", "groups", group{Name: "No members"}).Code)
	require.Equal(t, 404, call("PUT", "groups/unknown", second).Code)
	require.Equal(t, 404, call("GET", "groups/unknown", nil).Code)
	require.Equal(t, 405, call("POST", "groups/"+g.ID, second).Code)
	require.Equal(t, 405, call("PUT", "groups", second).Code)
	require.Equal(t, 405, call("PATCH", "groups/"+g.ID, nil).Code)
	require.Equal(t, 400, call("POST", "groups", "not an object").Code)

	require.Equal(t, 200, call("DELETE", "groups/"+created.ID, nil).Code)
	require.Equal(t, 404, call("DELETE", "groups/"+created.ID, nil).Code)

	// A group stays listed when an agent disappears; the user has to see why it
	// cannot be used.
	other := &model.Agent{ID: "other", Name: "Other", Backend: "custom-acp"}
	other.MCPServers.Unpicked = []string{model.BuiltinMCPServerName}
	model.ReplaceAgents(map[string]*model.Agent{other.ID: other}, []*model.Agent{other})
	require.Len(t, decode[group](t, call("GET", "groups/"+g.ID, nil), 200).Issues, 3)
	require.Equal(t, 400, call("PUT", "groups/"+g.ID, g).Code)

	// Without the built-in MCP server the lead would have no delegation tools.
	noTools := g
	noTools.Lead.AgentID = other.ID
	require.Contains(t, strings.Join(groupIssues(userRequest(t, "GET", "groups", project, nil), noTools, 0), "\n"), "MCP")

	noProject := handlertest.NewRequest(t, "GET", prefix+"groups", nil)
	require.NotEqual(t, 200, handlertest.Call(groupsRoute, noProject).Code)
	require.NotEqual(t, 200, handlertest.Call(sessionsRoute, handlertest.NewRequest(t, "POST", prefix+"sessions", nil)).Code)

	hideTable(t, "delegate_groups")
	require.Equal(t, 500, call("GET", "groups", nil).Code)
}

func TestMemberAgentMustExist(t *testing.T) {
	_, pid, g := setup(t)
	for _, change := range []func(*group){
		func(g *group) { g.Lead.AgentID = "gone" },
		func(g *group) { g.Members[1].AgentID = "gone" },
		func(g *group) { g.Members[1].ID = g.Members[0].ID },
	} {
		edited := g
		edited.Members = append([]member(nil), g.Members...)
		change(&edited)
		require.ErrorAs(t, saveGroup(&edited, pid), &invalid{})
	}
	require.Equal(t, "gone", agentName("gone"))
	g.Lead.AgentID = "gone"
	_, err := createLead(pid, g, "New session")
	require.ErrorContains(t, err, "gone")
}

func TestSessionRoute(t *testing.T) {
	project, pid, g := setup(t)
	sid, otherLead := lead(t, pid, g), lead(t, pid, g)
	_, tasks, err := submit(sid, []taskInput{{Member: "Writer", Kind: "execute", Task: "x"}})
	require.NoError(t, err)
	call := func(r *http.Request) *httptest.ResponseRecorder { return handlertest.Call(sessionsRoute, r) }

	type stateWithAgents struct {
		Delegate bool `json:"delegate"`
		Members  []struct {
			Name      string `json:"name"`
			AgentName string `json:"agentName"`
			Status    string `json:"status"`
		} `json:"members"`
		Tasks []taskState `json:"tasks"`
	}
	state := decode[stateWithAgents](t, call(userRequest(t, "GET", "sessions/"+sid, project, nil)), 200)
	require.True(t, state.Delegate)
	require.Equal(t, "queued", state.Members[0].Status)
	require.Len(t, state.Tasks, 1)

	// Only the lead needs the agent names: it cannot look them up.
	state = decode[stateWithAgents](t, call(mcpRequest(t, "GET", "sessions/"+sid, project, sid, nil)), 200)
	require.Equal(t, "Writer", state.Members[0].Name)
	require.Equal(t, "Test", state.Members[0].AgentName)

	taskPath := "sessions/" + sid + "?taskId="
	task := decode[taskState](t, call(mcpRequest(t, "GET", taskPath+tasks[0].ID, project, sid, nil)), 200)
	require.Equal(t, tasks[0].ID, task.ID)
	require.Equal(t, 404, call(mcpRequest(t, "GET", taskPath+"unknown", project, sid, nil)).Code)

	require.Equal(t, 403, call(mcpRequest(t, "GET", "sessions/"+sid, project, otherLead, nil)).Code)
	require.Equal(t, 403, call(userRequest(t, "GET", "sessions/unknown", project, nil)).Code)
	require.Equal(t, 405, call(userRequest(t, "POST", "sessions/"+sid, project, nil)).Code)
	require.Equal(t, 405, call(userRequest(t, "GET", "sessions", project, nil)).Code)
	require.Equal(t, 404, call(userRequest(t, "POST", "sessions", project, map[string]string{"groupId": "unknown"})).Code)
	require.Equal(t, 400, call(userRequest(t, "POST", "sessions", project, "not an object")).Code)

	plain, err := service.CreateSession(project, "custom-acp", "plain", "test-delegate", "", "", store.SessionTypeChat)
	require.NoError(t, err)
	require.False(t, decode[stateWithAgents](t, call(userRequest(t, "GET", "sessions/"+plain, project, nil)), 200).Delegate)

	hideTable(t, "delegate_tasks")
	require.Equal(t, 500, call(userRequest(t, "GET", "sessions/"+sid, project, nil)).Code)
	require.Equal(t, 500, call(mcpRequest(t, "GET", taskPath+tasks[0].ID, project, sid, nil)).Code)
	hideTable(t, "delegate_sessions")
	require.Equal(t, 500, call(userRequest(t, "GET", "sessions/"+sid, project, nil)).Code)
	require.Equal(t, 500, call(userRequest(t, "POST", "sessions", project, map[string]string{"groupId": g.ID})).Code)
}

func TestControlRoute(t *testing.T) {
	project, pid, g := setup(t)
	sid := lead(t, pid, g)
	memberID := openChatMember(t, project, sid, g.Members[0].ID)
	path := "sessions/" + sid + "/"
	post := func(action string) *httptest.ResponseRecorder {
		return handlertest.Call(sessionsRoute, userRequest(t, "POST", path+action, project, nil))
	}
	require.Equal(t, 405, handlertest.Call(sessionsRoute, userRequest(t, "GET", path+"pause", project, nil)).Code)
	require.Equal(t, 403, handlertest.Call(sessionsRoute, userRequest(t, "POST", path+"pause", t.TempDir(), nil)).Code)
	require.Equal(t, 403, post("restart").Code)
	require.Equal(t, 404, handlertest.Call(sessionsRoute, userRequest(t, "POST", "sessions/"+memberID+"/pause", project, nil)).Code)
	require.Equal(t, 503, post("pause").Code)

	// Only the lead was interrupted. Resume must queue exactly one continuation.
	_, err := service.AddQueuedMessage(project, "custom-acp", sid, "approval", nil, "delegate-approval-stale", "", "delegate")
	require.NoError(t, err)
	runtime.Running = func(id string) bool { return id == sid }
	resumed := make(chan string, 1)
	runtime.ResumeQueue = func(id string) bool {
		resumed <- id
		return true
	}
	runEngine(t, func(context.Context, string) TurnResult { return TurnResult{} })
	require.Equal(t, map[string]bool{"paused": true}, decode[map[string]bool](t, post("pause"), 200))
	require.True(t, Paused(sid))
	require.True(t, Paused(memberID))
	require.Zero(t, service.GetQueuedCount(sid))
	require.Equal(t, map[string]bool{"paused": false}, decode[map[string]bool](t, post("resume"), 200))
	require.False(t, Paused(memberID))
	require.Equal(t, sid, await(t, resumed))
	require.Equal(t, 200, post("resume").Code)
	require.Empty(t, resumed)
	require.Equal(t, 1, service.GetQueuedCount(sid))

	require.NoError(t, service.ArchiveSession(project, "custom-acp", sid))
	require.Equal(t, 403, post("pause").Code)
}

func TestControlWhileSchedulerStarting(t *testing.T) {
	project, pid, g := setup(t)
	sid := lead(t, pid, g)
	path := "sessions/" + sid + "/pause"
	e := runEngine(t, nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r := userRequest(t, "POST", path, project, nil).WithContext(ctx)
	require.Empty(t, handlertest.Call(sessionsRoute, r).Body.String())
	e.cancel()
	require.Equal(t, 503, handlertest.Call(sessionsRoute, userRequest(t, "POST", path, project, nil)).Code)
	require.False(t, Paused(sid))
}

func TestCapabilitiesRoute(t *testing.T) {
	project, pid, g := setup(t)
	a := &model.Agent{ID: g.Lead.AgentID, Backend: "custom-acp", PreferredModel: "default-model", ProjectID: &pid}
	model.ReplaceAgents(map[string]*model.Agent{a.ID: a}, []*model.Agent{a})
	path := "capabilities?agentId=" + a.ID
	call := func(r *http.Request) *httptest.ResponseRecorder { return handlertest.Call(capabilitiesRoute, r) }
	for query, want := range map[string]string{"": "default-model", "&model=selected": "selected"} {
		got := decode[map[string]any](t, call(userRequest(t, "GET", path+query, project, nil)), 200)
		require.Equal(t, want, got["modelId"])
		require.Contains(t, got, "modeState")
		require.Contains(t, got, "thinkingEffortState")
		require.Contains(t, got, "configOptions")
	}
	require.Equal(t, 403, call(mcpRequest(t, "GET", path, project, lead(t, pid, g), nil)).Code)
	require.Equal(t, 405, call(userRequest(t, "POST", path, project, nil)).Code)
	require.Equal(t, 404, call(userRequest(t, "GET", "capabilities?agentId=missing", project, nil)).Code)
	require.Equal(t, 404, call(userRequest(t, "GET", path, t.TempDir(), nil)).Code)
	require.NotEqual(t, 200, call(handlertest.NewRequest(t, "GET", prefix+path, nil)).Code)
}

func TestMemberSettingsRoute(t *testing.T) {
	project, pid, g := setup(t)
	sid := lead(t, pid, g)
	path := "sessions/" + sid + "/member"
	call := func(method string, body any) int {
		return handlertest.Call(sessionsRoute, userRequest(t, method, path, project, body)).Code
	}
	m := g.Members[1]
	m.Model, m.ModeID = "selected", "write"
	require.Equal(t, 200, call("PUT", m))
	saved, err := snapshot(sid)
	require.NoError(t, err)
	require.Equal(t, m.Model, saved.Members[1].Model)
	require.Empty(t, saved.Members[1].ModeID)
	require.Equal(t, 405, call("GET", nil))
	require.Equal(t, 400, call("PUT", "not an object"))
	m.AgentID = "different"
	require.Equal(t, 400, call("PUT", m))
	m.ID = "missing"
	require.Equal(t, 404, call("PUT", m))
}

func TestContextRoute(t *testing.T) {
	project, pid, g := setup(t)
	sid := lead(t, pid, g)
	memberID, err := memberSession(sid, project, g.Members[0].ID)
	require.NoError(t, err)
	type answer struct {
		Lead bool `json:"lead"`
	}
	for caller, want := range map[string]bool{sid: true, memberID: false, "unknown": false} {
		got := decode[answer](t, handlertest.Call(contextRoute, mcpRequest(t, "GET", "context", project, caller, nil)), 200)
		require.Equal(t, want, got.Lead, caller)
	}
	require.Equal(t, 403, handlertest.Call(contextRoute, userRequest(t, "GET", "context", project, nil)).Code)
	require.Equal(t, 405, handlertest.Call(contextRoute, userRequest(t, "POST", "context", project, nil)).Code)
}

func TestTaskRoutes(t *testing.T) {
	project, pid, g := setup(t)
	sid, otherLead := lead(t, pid, g), lead(t, pid, g)
	body := map[string]any{"tasks": []taskInput{{Member: "writer", Kind: "execute", Task: "x"}}}
	submitAs := func(body any) *httptest.ResponseRecorder {
		return handlertest.Call(submitRoute, mcpRequest(t, "POST", "tasks", project, sid, body))
	}
	stop := func(r *http.Request) int { return handlertest.Call(stopRoute, r).Code }

	// Accepting a task that nothing will ever run would leave the lead waiting.
	require.Equal(t, 503, submitAs(body).Code)
	_, tasks, err := submit(sid, []taskInput{{Member: "Writer", Kind: "execute", Task: "x"}})
	require.NoError(t, err)
	require.Equal(t, 503, stop(userRequest(t, "POST", "tasks/"+tasks[0].ID+"/stop", project, nil)))
	_, err = store.WriteExec("DELETE FROM delegate_tasks")
	require.NoError(t, err)

	sessions := make(chan string, 2)
	runEngine(t, func(ctx context.Context, session string) TurnResult {
		sessions <- session
		<-ctx.Done()
		return TurnResult{CancelReason: "user"}
	})
	out := decode[struct {
		BatchID string      `json:"batchId"`
		Tasks   []taskState `json:"tasks"`
	}](t, submitAs(body), 200)
	require.NotEmpty(t, out.BatchID)
	require.Equal(t, "Writer", out.Tasks[0].Member)
	require.Equal(t, "queued", out.Tasks[0].Status)
	await(t, sessions)

	path := "tasks/" + out.Tasks[0].ID + "/stop"
	require.Equal(t, 405, stop(userRequest(t, "GET", path, project, nil)))
	require.Equal(t, 404, stop(userRequest(t, "POST", "tasks/"+out.Tasks[0].ID+"/restart", project, nil)))
	require.Equal(t, 404, stop(userRequest(t, "POST", "tasks/unknown/stop", project, nil)))
	require.Equal(t, 403, stop(userRequest(t, "POST", path, t.TempDir(), nil)))
	require.Equal(t, 403, stop(mcpRequest(t, "POST", path, project, otherLead, nil)))
	require.Equal(t, 200, stop(mcpRequest(t, "POST", path, project, sid, nil)))
	require.Eventually(t, func() bool {
		got, err := queryTasks("WHERE id=?", out.Tasks[0].ID)
		return err == nil && got[0].Status == statusCancelled
	}, 5*time.Second, 10*time.Millisecond)

	require.Equal(t, 400, submitAs(map[string]any{"tasks": []taskInput{}}).Code)
	require.Equal(t, 400, submitAs(map[string]any{"tasks": []taskInput{{Member: "Writer", Kind: "execute", Task: " "}}}).Code)
	require.Equal(t, 400, submitAs("not an object").Code)
	require.Equal(t, 405, handlertest.Call(submitRoute, mcpRequest(t, "GET", "tasks", project, sid, nil)).Code)

	_, err = store.WriteExec("UPDATE chat_sessions SET archived=1 WHERE id=?", sid)
	require.NoError(t, err)
	_, _, err = submit(sid, []taskInput{{Member: "Writer", Kind: "execute", Task: "x"}})
	require.Error(t, err)
}

func TestApprovalRoute(t *testing.T) {
	project, pid, g := setup(t)
	g.LeadApproves = true
	sid := lead(t, pid, g)
	writer, err := memberSession(sid, project, g.Members[0].ID)
	require.NoError(t, err)
	decide := func(id string, body any) int {
		return handlertest.Call(approvalRoute, mcpRequest(t, "POST", "approvals/"+id, project, sid, body)).Code
	}
	approve := map[string]string{"decision": "approve"}
	require.Equal(t, ai.PermissionDefault, Permission(context.Background(), writer, "execute", "tool", "input"))
	require.Equal(t, 400, decide("unknown", approve))

	e := runEngine(t, nil)
	notices := make(chan string, 1)
	e.enqueue = func(_, _, _, _, qid, _ string) error {
		notices <- strings.TrimPrefix(qid, "delegate-approval-")
		return nil
	}
	decided := make(chan ai.PermissionDecision, 1)
	go func() { decided <- Permission(context.Background(), writer, "execute", "tool", "input") }()
	id := await(t, notices)
	state, err := readState(sid, g)
	require.NoError(t, err)
	require.Equal(t, "waiting_approval", state.Members[0].Status)

	require.Equal(t, 400, decide(id, map[string]string{"decision": "maybe"}))
	require.Equal(t, 400, decide(id, "not an object"))
	require.Equal(t, 403, handlertest.Call(approvalRoute, userRequest(t, "POST", "approvals/"+id, project, approve)).Code)
	require.Equal(t, 405, handlertest.Call(approvalRoute, userRequest(t, "GET", "approvals/"+id, project, nil)).Code)
	require.Equal(t, 200, decide(id, approve))
	require.Equal(t, ai.PermissionAllow, await(t, decided))
}

func TestPluginLifecycle(t *testing.T) {
	project, pid, g := setup(t)
	registered := plugins.All()
	plugins.Reset()
	t.Cleanup(func() {
		plugins.Reset()
		for _, p := range registered {
			plugins.Register(p)
		}
	})
	Register()
	p := plugins.Lookup("delegate")
	require.NotNil(t, p)

	routes := map[string]http.HandlerFunc{}
	p.MountRoutes(plugins.Mount{Auth: func(pattern string, h http.HandlerFunc) { routes[pattern] = h }})
	require.Len(t, routes, 9)
	require.Contains(t, routes, prefix+"capabilities")
	sid := lead(t, pid, g)
	// The lead reads the error text, so an agent's request is always answered in
	// Chinese; a user's keeps the language of the browser.
	r := mcpRequest(t, "POST", "tasks", project, "not-a-lead", nil)
	r.Header.Set("X-Locale", "en")
	w := handlertest.Call(routes[prefix+"tasks"], r)
	require.Equal(t, 403, w.Code)
	require.Contains(t, w.Body.String(), "主会话")
	require.Equal(t, "en", r.Header.Get("X-Locale"))
	require.Equal(t, 200, handlertest.Call(routes[prefix+"groups"], userRequest(t, "GET", "groups", project, nil)).Code)

	_, tasks, err := submit(sid, []taskInput{{Member: "Writer", Kind: "execute", Task: "x"}})
	require.NoError(t, err)
	p.Stop() // nothing runs yet
	p.Start(model.Config{})
	e := current.Load()
	require.NotNil(t, e)
	p.Start(model.Config{})
	require.Same(t, e, current.Load())
	got, err := queryTasks("WHERE id=?", tasks[0].ID)
	require.NoError(t, err)
	require.Equal(t, statusFailed, got[0].Status)
	p.Stop()
	require.Nil(t, current.Load())
	require.ErrorIs(t, e.requestStop(context.Background(), tasks[0].ID), context.Canceled)

	// Without a readable task table nothing may be scheduled.
	hideTable(t, "delegate_tasks")
	p.Start(model.Config{})
	require.Error(t, current.Load().ctx.Err())
	require.Equal(t, 503, handlertest.Call(submitRoute, mcpRequest(t, "POST", "tasks", project, sid, nil)).Code)
	p.Stop()
	require.Equal(t, middleware.MCPAuthNone, middleware.ClassifyMCPToken(userRequest(t, "GET", "groups", project, nil)))
}
