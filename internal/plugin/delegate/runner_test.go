package delegate

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

func TestOutcome(t *testing.T) {
	project, pid, g := setup(t)
	sid := lead(t, pid, g)
	message := func(blocks ...model.ContentBlock) int64 {
		raw, err := json.Marshal(map[string]any{"blocks": blocks})
		require.NoError(t, err)
		id, err := service.AddChatMessage(project, "custom-acp", sid, "assistant", string(raw), nil, false, "")
		require.NoError(t, err)
		return id
	}
	text := message(model.ContentBlock{Type: "text", Text: "the answer"})
	notice := message(model.ContentBlock{Type: "warning", Reason: "quota", Text: "no credit left"})

	for name, tc := range map[string]struct {
		in                      TurnResult
		status, result, failure string
	}{
		"done":        {TurnResult{MsgID: text, ReceivedTerminal: true}, "done", "the answer", ""},
		"asked":       {TurnResult{MsgID: text, Asked: true}, "needs_input", "the answer", ""},
		"stopped":     {TurnResult{CancelReason: "user"}, statusCancelled, "", ""},
		"interrupted": {TurnResult{CancelReason: "idle_timeout"}, statusFailed, "", "idle_timeout"},
		"error":       {TurnResult{Err: "boom"}, statusFailed, "", "boom"},
		"gave up":     {TurnResult{StopReason: stopReasonCancelled}, statusFailed, "", "中止"},
		"no terminal": {TurnResult{MsgID: text}, statusFailed, "", "终止事件"},
		"abnormal":    {TurnResult{MsgID: notice, AbnormalReason: "quota", ReceivedTerminal: true}, statusFailed, "", "quota：no credit left"},
		"empty":       {TurnResult{MsgID: text, Empty: true, ReceivedTerminal: true}, statusFailed, "", "没有返回正文"},
		"no message":  {TurnResult{ReceivedTerminal: true}, statusFailed, "", "没有返回正文"},
	} {
		t.Run(name, func(t *testing.T) {
			status, result, failure := outcome(sid, tc.in)
			require.Equal(t, tc.status, status)
			require.Equal(t, tc.result, result)
			if tc.failure == "" {
				require.Empty(t, failure)
			}
			require.Contains(t, failure, tc.failure)
		})
	}
}

func TestConcurrencyRules(t *testing.T) {
	setup(t)
	e := newEngine()
	defer e.cancel()
	add := func(id, leadID, memberID, kind, project string) *runningTask {
		r := &runningTask{taskState: taskState{ID: id, LeadID: leadID, MemberID: memberID, Kind: kind}, project: project}
		e.markOverlap(r)
		e.active[id] = r
		return r
	}
	task := func(leadID, memberID, kind string) taskState {
		return taskState{LeadID: leadID, MemberID: memberID, Kind: kind}
	}
	reader := add("1", "lead", "r1", "review", "p")
	require.False(t, reader.executeOverlap.Load())
	require.False(t, e.canStart(task("lead", "r1", "review"), "p"), "one task per member")
	add("2", "elsewhere", "w", kindExecute, "q")
	require.False(t, reader.executeOverlap.Load(), "a writer in another project does not matter")
	add("3", "lead", "w1", kindExecute, "p")
	require.True(t, reader.executeOverlap.Load())
	require.False(t, e.canStart(task("other", "w2", kindExecute), "p"), "one writer per project")
	require.True(t, e.canStart(task("other", "w2", kindExecute), "free"))
	require.True(t, add("4", "lead", "r2", "review", "p").executeOverlap.Load())
	add("5", "lead", "r3", "discuss", "p")
	require.True(t, e.canStart(task("lead", "r5", "review"), "p"))
	add("6", "lead", "r4", "review", "p")
	require.False(t, e.canStart(task("lead", "r5", "review"), "p"), "four readers per lead")
	require.True(t, e.canStart(task("other", "r5", "review"), "p"))
}

func TestScheduleSkipsWhatCannotRun(t *testing.T) {
	project, pid, g := setup(t)
	archived, broken := lead(t, pid, g), lead(t, pid, g)
	task := []taskInput{{Member: "Writer", Kind: "execute", Task: "x"}}
	_, a, err := submit(archived, task)
	require.NoError(t, err)
	_, b, err := submit(broken, task)
	require.NoError(t, err)
	_, err = store.WriteExec("UPDATE chat_sessions SET archived=1 WHERE id=?", archived)
	require.NoError(t, err)
	_, err = store.WriteExec("UPDATE delegate_tasks SET member_id='gone' WHERE id=?", b[0].ID)
	require.NoError(t, err)

	e := newEngine()
	defer e.cancel()
	// A task whose lead was archived while it ran is stopped as well.
	cancelled := make(chan string, 1)
	runtime.Cancel = func(session string) bool { cancelled <- session; return true }
	e.active["running"] = &runningTask{taskState: taskState{ID: "running", LeadID: archived}, session: "member"}
	e.schedule()
	require.Equal(t, "member", await(t, cancelled))
	got, err := queryTasks("WHERE id=?", a[0].ID)
	require.NoError(t, err)
	require.Equal(t, statusCancelled, got[0].Status)
	got, err = queryTasks("WHERE id=?", b[0].ID)
	require.NoError(t, err)
	require.Equal(t, statusFailed, got[0].Status)
	require.Contains(t, got[0].Error, "成员不存在")

	// A member that is already busy keeps its task in the queue.
	_, c, err := submit(broken, task)
	require.NoError(t, err)
	member, err := memberSession(broken, project, g.Members[0].ID)
	require.NoError(t, err)
	owner, created := service.TryClaimSessionRun(member)
	require.True(t, created)
	e.schedule()
	got, err = queryTasks("WHERE id=?", c[0].ID)
	require.NoError(t, err)
	require.Equal(t, "queued", got[0].Status)
	service.FinishClaimedSessionRun(owner, member)

	hideTable(t, "delegate_tasks")
	e.schedule()
	require.Len(t, e.active, 1)
}

func TestRunWithoutAgentOrLead(t *testing.T) {
	project, pid, g := setup(t)
	sid := lead(t, pid, g)
	e := newEngine()
	defer e.cancel()
	r := &runningTask{taskState: taskState{LeadID: sid}, project: project}
	status, _, failure := e.work(context.Background(), r, member{agentConfig: agentConfig{AgentID: "gone"}})
	require.Equal(t, statusFailed, status)
	require.Contains(t, failure, "gone")
	r.LeadID = "deleted"
	status, _, _ = e.work(context.Background(), r, g.Members[0])
	require.Equal(t, statusCancelled, status)
}

// A read-only member cannot be kept from writing on every CLI, so a changed
// working tree is reported.
func TestReadonlyMemberThatChangesFilesIsReported(t *testing.T) {
	project, pid, g := setup(t)
	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		cmd.Dir = project
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	git("init")
	git("commit", "--allow-empty", "-m", "init")
	sid := lead(t, pid, g)
	session, err := memberSession(sid, project, g.Members[1].ID)
	require.NoError(t, err)

	for _, writes := range []bool{false, true} {
		_, tasks, err := submit(sid, []taskInput{{Member: "Reviewer", Kind: "review", Task: "check", Acceptance: "short"}})
		require.NoError(t, err)
		e := newEngine()
		e.runTurn = func(_ context.Context, turn Turn) TurnResult {
			session, project, backend, prompt := turn.Session, turn.Project, turn.Backend, turn.Prompt
			require.Contains(t, prompt, "验收要求：short")
			require.Contains(t, prompt, "只读成员")
			if writes {
				require.NoError(t, os.WriteFile(filepath.Join(project, "new.txt"), []byte("x"), 0o600))
			}
			id, err := service.AddChatMessage(project, backend, session, "assistant", "fine", nil, false, "")
			require.NoError(t, err)
			return TurnResult{MsgID: id, ReceivedTerminal: true}
		}
		_, err = claimTask(tasks[0])
		require.NoError(t, err)
		e.run(context.Background(), &runningTask{taskState: tasks[0], project: project, session: session}, g.Members[1])
		e.cancel()
		got, err := queryTasks("WHERE id=?", tasks[0].ID)
		require.NoError(t, err)
		require.Equal(t, "done", got[0].Status)
		require.Equal(t, writes, got[0].Warning != "")
	}
}

func TestDeliveryReportsProblemsAndRetries(t *testing.T) {
	_, pid, g := setup(t)
	sid := lead(t, pid, g)
	e := newEngine()
	defer e.cancel()
	batch, tasks, err := submit(sid, []taskInput{{Member: "Writer", Kind: "execute", Task: "x"}, {Member: "Writer", Kind: "execute", Task: "y"}})
	require.NoError(t, err)
	e.finish(tasks[0].ID, "done", strings.Repeat("长", 4001), "", "files changed")
	e.finish(tasks[1].ID, statusFailed, "", "boom", "")

	e.enqueue = func(_, _, _, _, _, _ string) error { return context.DeadlineExceeded }
	e.deliverReady()
	require.Contains(t, e.undelivered, batch)

	var message string
	e.enqueue = func(_, _, _, _, _, text string) error { message = text; return nil }
	e.deliverReady()
	require.NotContains(t, e.undelivered, batch)
	for _, want := range []string{"警告：files changed", "错误：boom", "结果已截断"} {
		require.Contains(t, message, want)
	}

	message = ""
	e.deliverReady()
	require.Empty(t, message, "a delivered batch is not sent again")
	e.cancel()
	require.Error(t, e.send(sid, "q", "text"))
	require.ErrorIs(t, e.send("deleted", "q", "text"), errLeadGone)
}

func TestLeadPrompt(t *testing.T) {
	_, pid, g := setup(t)
	g.Members[0].Model = "model-x"
	g.Members[0].Brief = strings.Repeat("前", 3000)
	g.Members[1].Brief = "check the tests"
	sid := lead(t, pid, g)
	prompt := LeadPrompt(sid)
	require.Contains(t, prompt, "Writer（可派 execute；Test model-x）")
	require.Contains(t, prompt, "Reviewer（可派 review；Test）：check the tests")
	require.LessOrEqual(t, utf8.RuneCountInString(prompt), 1200)
	require.Empty(t, LeadPrompt("an ordinary chat"))
}
