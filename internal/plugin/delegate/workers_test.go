package delegate

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"clawbench/internal/handlertest"
	"clawbench/internal/service"
	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

func TestWorkerSessionLifecycle(t *testing.T) {
	project, pid, g := setup(t)
	sid := lead(t, pid, g)
	original, err := memberSession(sid, project, g.Members[0].ID)
	require.NoError(t, err)
	path := "sessions/" + sid + "/workers"
	create := workerRequest{Action: "create", Role: "Writer"}
	for _, caller := range []string{original, lead(t, pid, g)} {
		require.Equal(t, 403, handlertest.Call(sessionsRoute, mcpRequest(t, "POST", path, project, caller, create)).Code)
	}
	w := decode[memberState](t, handlertest.Call(sessionsRoute, mcpRequest(t, "POST", path, project, sid, create)), 200)
	require.Equal(t, "Writer-2", w.Name)
	require.NotEqual(t, original, w.SessionID)
	require.Equal(t, "Writer", w.RoleName)
	require.True(t, w.Dynamic)
	again, err := memberSession(sid, project, g.Members[0].ID)
	require.NoError(t, err)
	require.Equal(t, original, again)
	_, err = manageWorker(sid, pid, workerRequest{Action: "create", Role: "Writer", Name: "writer-2"})
	require.Error(t, err)
	reviewer, err := manageWorker(sid, pid, workerRequest{Action: "create", Role: "Reviewer"})
	require.NoError(t, err)
	_, _, err = submit(sid, []taskInput{{Member: reviewer.Name, Kind: "execute", Task: "wrong zone"}})
	require.Error(t, err)
	_, err = service.AddChatMessage(project, "custom-acp", w.SessionID, "user", "Index orders", nil, false, "New session")
	require.NoError(t, err)
	_, tasks, err := submit(sid, []taskInput{{Member: w.Name, Kind: "execute", Task: "Index orders"}})
	require.NoError(t, err)
	archive := workerRequest{Action: "archive", SessionID: w.SessionID}
	_, err = manageWorker(sid, pid, archive)
	require.Error(t, err)
	e := newEngine()
	defer e.cancel()
	e.finish(tasks[0].ID, "done", "Index created\n\n## 详情\nEvidence", "", "")
	deletion := workerRequest{Action: "delete", SessionID: w.SessionID}
	_, err = manageWorker(sid, pid, deletion)
	require.Error(t, err)
	_, err = manageWorker(sid, pid, archive)
	require.NoError(t, err)
	_, _, err = submit(sid, []taskInput{{Member: w.Name, Kind: "execute", Task: "should fail"}})
	require.Error(t, err)
	snap, err := snapshot(sid)
	require.NoError(t, err)
	state, err := readState(sid, snap)
	require.NoError(t, err)
	require.Equal(t, "archived", state.Members[2].Status)
	require.Contains(t, state.Members[2].Title, "Index orders")
	require.True(t, state.Tasks[0].Report)
	_, err = manageWorker(sid, pid, deletion)
	require.Error(t, err, "must wait for batch delivery")
	e.deliverReady()
	require.Equal(t, 403, handlertest.Call(sessionsRoute, mcpRequest(t, "POST", path, project, sid, deletion)).Code)
	decode[memberState](t, handlertest.Call(sessionsRoute, userRequest(t, "POST", path, project, deletion)), 200)
	require.Nil(t, store.GetSessionFullInfoAny(w.SessionID))
	rows, err := queryTasks("WHERE id=?", tasks[0].ID)
	require.NoError(t, err)
	require.Empty(t, rows)
	_, err = manageWorker(sid, pid, workerRequest{Action: "archive", SessionID: original})
	require.NoError(t, err)
	snap, err = snapshot(sid)
	require.NoError(t, err)
	fresh, err := memberSession(sid, project, snap.Members[0].ID)
	require.NoError(t, err)
	require.NotEqual(t, original, fresh)
	restored, err := manageWorker(sid, pid, workerRequest{Action: "restore", SessionID: original})
	require.NoError(t, err)
	require.Equal(t, "Writer-2", restored.Name)
	require.Equal(t, original, restored.SessionID)
}

func TestWorkerParallelWorktrees(t *testing.T) {
	project, pid, g := setup(t)
	sid := lead(t, pid, g)
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = project
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	git("init")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-m", "base")
	_, err := validateWorktree(project, project)
	require.Error(t, err)
	inputs := make([]taskInput, 0, 2)
	expected := map[string]string{}
	for _, name := range []string{"orders", "invoices"} {
		path := filepath.Join(filepath.Dir(project), name)
		git("worktree", "add", "-b", name, path)
		w, err := manageWorker(sid, pid, workerRequest{Action: "create", Role: "Writer", Worktree: path})
		require.NoError(t, err)
		expected[store.NormalizeProjectPath(path)] = name
		inputs = append(inputs, taskInput{Member: w.Name, Kind: "execute", Task: name})
	}
	_, tasks, err := submit(sid, inputs)
	require.NoError(t, err)
	e := newEngine()
	defer func() { e.cancel(); e.workers.Wait() }()
	started := make(chan Turn, 2)
	e.runTurn = func(ctx context.Context, in Turn) TurnResult {
		started <- in
		<-ctx.Done()
		return TurnResult{}
	}
	for _, task := range tasks {
		require.NoError(t, e.start(task))
	}
	first, second := await(t, started), await(t, started)
	require.NotEqual(t, first.Session, second.Session)
	require.NotEqual(t, first.Workspace, second.Workspace)
	for _, in := range []Turn{first, second} {
		require.Equal(t, store.NormalizeProjectPath(project), in.Project)
		require.Equal(t, expected[in.Workspace], in.Message)
		require.Contains(t, in.Prompt, in.Workspace)
	}
	next := taskState{Kind: kindExecute, LeadID: sid, MemberID: g.Members[0].ID}
	require.False(t, e.canStartAt(next, first.Project, first.Workspace))
	require.False(t, e.canStart(next, first.Project))
}

func TestGroupTransfer(t *testing.T) {
	project, pid, g := setup(t)
	other, err := os.MkdirTemp(filepath.Dir(project), "target")
	require.NoError(t, err)
	target, err := store.ProjectIDForPath(other)
	require.NoError(t, err)
	lead(t, pid, g)
	copyPath := "groups/" + g.ID + "/copy"
	duplicate := func(id int64) group {
		t.Helper()
		return decode[group](t, handlertest.Call(groupsRoute, userRequest(t, "POST", copyPath, project, map[string]any{"projectId": id})), 200)
	}
	a, b := duplicate(0), duplicate(pid)
	require.NotEqual(t, a.Name, b.Name)
	require.NotEqual(t, a.ID, g.ID)
	require.NotEqual(t, a.Members[0].ID, g.Members[0].ID)
	require.Equal(t, g.Members[1].Uses, a.Members[1].Uses)
	remote := duplicate(target)
	list := decode[struct {
		Groups []importableGroup `json:"groups"`
	}](t, handlertest.Call(groupsRoute, userRequest(t, "GET", "groups/importable", project, nil)), 200)
	require.Len(t, list.Groups, 1)
	require.Equal(t, remote.ID, list.Groups[0].ID)
	req := map[string]any{"projectId": target, "groupId": remote.ID}
	require.Equal(t, 400, handlertest.Call(groupsRoute, userRequest(t, "POST", "groups/import", other, req)).Code)
	imported := decode[group](t, handlertest.Call(groupsRoute, userRequest(t, "POST", "groups/import", project, req)), 200)
	require.NotEqual(t, remote.ID, imported.ID)
	_, err = getGroup(pid, imported.ID)
	require.NoError(t, err)
	var n int
	require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM chat_sessions WHERE project_id=?", target).Scan(&n))
	require.Zero(t, n)
}
