package delegate

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"clawbench/internal/ai"
	"clawbench/internal/handlertest"
	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

func TestReportRetention(t *testing.T) {
	for _, mode := range []string{"retention", "hard", "without_fk"} {
		t.Run(mode, func(t *testing.T) {
			project, pid, g := setup(t)
			sid := lead(t, pid, g)
			other := lead(t, pid, g)
			memberID, err := memberSession(sid, project, g.Members[0].ID)
			require.NoError(t, err)
			_, err = service.AddQueuedMessage(project, "custom-acp", memberID, "private", nil, "member-pending", "")
			require.NoError(t, err)
			body := "摘要：通过\n\n## 详情\n<details>A & B</details>\n" + strings.Repeat("证据", 16000) + "末尾"
			_, err = service.AddChatMessage(project, "custom-acp", memberID, "assistant", body, nil, false, "")
			require.NoError(t, err)
			e := newEngine()
			defer e.cancel()
			addReport := func(id string) string {
				_, tasks, err := submit(id, []taskInput{{Member: "Writer", Kind: "execute", Task: "verify"}})
				require.NoError(t, err)
				e.finish(tasks[0].ID, "done", body, "", "")
				return tasks[0].ID
			}
			taskID := addReport(sid)
			addReport(other)
			path := "sessions/" + sid + "?taskId=" + taskID
			response := handlertest.Call(sessionsRoute, userRequest(t, "GET", path, project, nil))
			require.Equal(t, 200, response.Code)
			require.Equal(t, `attachment; filename="`+taskID+`.md"`, response.Header().Get("Content-Disposition"))
			require.Equal(t, "text/markdown; charset=utf-8", response.Header().Get("Content-Type"))
			require.Equal(t, "nosniff", response.Header().Get("X-Content-Type-Options"))
			require.Equal(t, "private, no-store", response.Header().Get("Cache-Control"))
			require.Equal(t, "# Writer · execute\n\ndone · "+taskID+"\n\n"+body, response.Body.String())
			require.Equal(t, 403, handlertest.Call(sessionsRoute, mcpRequest(t, "GET", path, project, other, nil)).Code)
			summary := decode[taskState](t, handlertest.Call(sessionsRoute, mcpRequest(t, "GET", path, project, sid, nil)), 200)
			require.True(t, summary.Report)
			require.Equal(t, "通过", summary.Result)
			page := decode[map[string]any](t, handlertest.Call(sessionsRoute, mcpRequest(t, "GET", path+"&page=2", project, sid, nil)), 200)
			require.Equal(t, 1500, utf8.RuneCountInString(page["markdown"].(string)))
			_, err = pauseGroup(sid)
			require.NoError(t, err)
			if mode == "hard" {
				require.NoError(t, service.HardDeleteSession(sid))
			} else {
				require.NoError(t, service.ArchiveSession(project, "custom-acp", other))
				require.NoError(t, service.DeleteSession(project, sid))
				require.NotEqual(t, 200, handlertest.Call(sessionsRoute, userRequest(t, "GET", path, project, nil)).Code)
				cutoff := time.Now().AddDate(0, 0, -7)
				_, err = store.WriteExec("UPDATE chat_sessions SET deleted_at=datetime('now','-6 days') WHERE id=?", sid)
				require.NoError(t, err)
				ids, err := store.GetExpiredDeletedSessions(cutoff)
				require.NoError(t, err)
				require.Empty(t, ids)
				kept, err := queryTasks("WHERE id=?", taskID)
				require.NoError(t, err)
				require.Len(t, kept, 1)
				_, err = store.WriteExec("UPDATE chat_sessions SET deleted_at=datetime('now','-8 days') WHERE id=?", sid)
				require.NoError(t, err)
				ids, err = store.GetExpiredDeletedSessions(cutoff)
				require.NoError(t, err)
				require.Equal(t, []string{sid}, ids)
				if mode == "without_fk" {
					_, err = store.WriteExec("PRAGMA foreign_keys=OFF")
					require.NoError(t, err)
				}
				n, _, err := store.PurgeDeletedData(ids)
				require.NoError(t, err)
				require.EqualValues(t, 1, n)
			}
			for _, q := range []string{"chat_sessions WHERE id=?", "delegate_sessions WHERE session_id=?", "delegate_tasks WHERE lead_session_id=?", "delegate_members WHERE lead_session_id=?", "delegate_pauses WHERE lead_session_id=?", "delegate_batches WHERE lead_session_id=?"} {
				var count int
				require.NoError(t, store.ReadDB().QueryRow("SELECT count(*) FROM "+q, sid).Scan(&count))
				require.Zero(t, count, q)
			}
			var n int
			require.NoError(t, store.ReadDB().QueryRow("SELECT COUNT(*) FROM chat_history WHERE session_id=?", memberID).Scan(&n))
			require.Zero(t, n)
			require.Zero(t, service.GetQueuedCount(memberID))
			kept, err := queryTasks("WHERE lead_session_id=?", other)
			require.NoError(t, err)
			require.Len(t, kept, 1)
			require.Equal(t, body, kept[0].Result)
		})
	}
}

func TestBatchBudgetAndPause(t *testing.T) {
	project, pid, g := setup(t)
	sid := lead(t, pid, g)
	e := newEngine()
	defer e.cancel()
	inputs := make([]taskInput, 30)
	for i := range inputs {
		inputs[i] = taskInput{Member: "Writer", Kind: "execute", Task: "verify"}
	}
	batch, tasks, err := submit(sid, inputs)
	require.NoError(t, err)
	rows := []model.ChatSession{{ID: sid, AgentSource: "delegate"}}
	service.DecorateDelegates(rows, nil)
	require.True(t, rows[0].DelegateStandby)
	_, err = claimTask(tasks[0])
	require.NoError(t, err)
	require.NoError(t, e.control(sid, true))
	require.True(t, Paused(sid))
	require.NoError(t, recoverTasks())
	_, _, err = submit(sid, inputs)
	require.Error(t, err)
	require.NoError(t, e.control(sid, false))
	e.finishRunning(tasks[0].ID, "cancelled", "", "", "")
	got, err := queryTasks("WHERE status='queued'")
	require.NoError(t, err)
	require.Len(t, got, len(inputs))
	for i := range tasks {
		tasks[i].Result = strings.Repeat("字", 5000)
		tasks[i].Status = "done"
	}
	tasks[len(tasks)-1].Error = "blocker"
	text := batchMessage(batch, tasks, 600)
	require.LessOrEqual(t, utf8.RuneCountInString(text), batchLimit)
	require.Contains(t, text, "blocker")
	require.Equal(t, 403, handlertest.Call(sessionsRoute, mcpRequest(t, "POST", "sessions/"+sid+"/pause", project, sid, nil)).Code)
}

func TestEditOnlySnapshot(t *testing.T) {
	project, pid, g := setup(t)
	sid := lead(t, pid, g)
	other := lead(t, pid, g)
	m := g.Members[0]
	memberID, err := memberSession(sid, project, m.ID)
	require.NoError(t, err)
	m.Model, m.ThinkingEffort, m.Brief, m.ModeID = "astro", "high", "new role", "code"
	m.ConfigOptions = map[string]string{"fast-mode": "true"}
	m.Zone = zoneReadonly
	require.NoError(t, editMember(sid, pid, m))
	saved, err := getGroup(pid, g.ID)
	require.NoError(t, err)
	require.Empty(t, saved.Members[0].Model)
	unchanged, err := snapshot(other)
	require.NoError(t, err)
	require.Empty(t, unchanged.Members[0].Model)
	_, tasks, err := submit(sid, []taskInput{{Member: m.Name, Kind: kindExecute, Task: "x"}})
	require.NoError(t, err)
	actual, err := claimTask(tasks[0])
	require.NoError(t, err)
	require.Equal(t, zoneExecute, actual.Zone)
	require.Equal(t, m.Brief, actual.Brief)
	require.Equal(t, "astro", service.GetSessionModel(memberID))
	require.Equal(t, "true", service.GetSessionConfigOptionPicks(memberID)["fast-mode"])
	require.Equal(t, "high", service.GetContextState(memberID).ThinkingEffort.CurrentID)
	require.Equal(t, "code", service.GetContextState(memberID).Mode.CurrentModeID)
	require.Contains(t, taskMessage(actual, tasks[0]), "new role")
}

func TestDelegateTitleAndApprovalBetweenTurns(t *testing.T) {
	project, pid, g := setup(t)
	g.LeadApproves = true
	sid := lead(t, pid, g)
	_, err := service.AddChatMessage(project, "custom-acp", sid, "user", "Review the new dashboard", nil, false, "")
	require.NoError(t, err)
	var title, source string
	require.NoError(t, store.ReadDB().QueryRow("SELECT title,title_source FROM chat_sessions WHERE id=?", sid).Scan(&title, &source))
	require.Equal(t, "Review the new dashboard", title)
	require.Equal(t, "auto", source)

	m := g.Members[0]
	memberID, err := memberSession(sid, project, m.ID)
	require.NoError(t, err)
	e := newEngine()
	defer e.cancel()
	var approvals int
	e.enqueue = func(lead, _, _, _, qid, _ string) error {
		approvals++
		require.True(t, e.decide(lead, strings.TrimPrefix(qid, "delegate-approval-"), "ask_user"))
		return nil
	}
	for i, want := range []ai.PermissionDecision{ai.PermissionAskUser, ai.PermissionAllow} {
		_, tasks, err := submit(sid, []taskInput{{Member: m.Name, Kind: kindExecute, Task: "verify"}})
		require.NoError(t, err)
		claimed, err := claimTask(tasks[0])
		require.NoError(t, err)
		e.runTurn = func(ctx context.Context, session, _, _, _, _, _, _, _ string) TurnResult {
			if i == 0 {
				auto := true
				m.AutoApprove = &auto
				require.NoError(t, editMember(sid, pid, m))
			}
			require.Equal(t, want, e.permission(ctx, session, "execute", "check", "input"))
			return TurnResult{CancelReason: "user"}
		}
		e.run(context.Background(), &runningTask{taskState: tasks[0], project: project, session: memberID}, claimed)
	}
	require.Equal(t, 1, approvals)
}
