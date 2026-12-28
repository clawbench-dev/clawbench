package service

import (
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/ws"

	"github.com/stretchr/testify/require"
)

// TestExecuteTask_CountsPreTurnWindow pins WHERE executeTask takes its in-flight
// count: at the function's entry, not at the runTurn boundary inside
// runTaskTurns.
//
// Everything executeTask does before a turn exists touches the DB — the agent
// lookup, the execution row, the gate script's own row, BuildStandaloneTaskRequest
// (which reads the session's history) and RegisterExternalExecution. A fixture
// that restored the global handles inside that window had nothing to wait on,
// which is the same hole LaunchSessionExecution's count was moved for.
//
// The gate script is the window made observable: it runs before any session
// exists and can be made to take a known time, so sampling the counter while it
// runs answers the question without racing a microsecond-wide gap.
//
// Note what this does NOT cover: the sample is taken in the gate-script window,
// before runTaskTurns is entered, so a count taken twice (here and again inside
// runTaskTurns) would not show up — the second +1 happens after this sample.
// That the count is taken exactly once is pinned elsewhere, by runTaskTurns
// having no counter of its own and the scheduler path never going through
// runTurn.
func TestExecuteTask_CountsPreTurnWindow(t *testing.T) {
	skipOnWindows(t)
	setupSchedulerScriptDB(t)
	registerScriptAgent(t, "test-script-probe")

	mgr := ws.NewManagerForTest()
	ws.SetManagerForTest(mgr)
	t.Cleanup(func() { ws.SetManagerForTest(nil) })

	s := NewScheduler()
	t.Cleanup(s.Stop)

	projectPath := t.TempDir()
	task := &model.ScheduledTask{
		ProjectPath: projectPath,
		Name:        "Probe Task",
		CronExpr:    "0 * * * *",
		AgentID:     "script-agent",
		Prompt:      "do work",
		RepeatMode:  "unlimited",
		Script:      "sleep 1; exit 1",
		Status:      "active",
	}
	require.NoError(t, s.AddTask(task))

	_, baseInFlight := TurnActivityForTest()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.executeTask(task, task.ProjectPath, "manual", nil, nil, nil)
	}()

	// Well inside the script's 1s window: no session, no turn, and executeTask
	// is already reading and writing the DB on this goroutine.
	time.Sleep(300 * time.Millisecond)
	_, inFlight := TurnActivityForTest()
	<-done

	require.Equal(t, baseInFlight+1, inFlight,
		"executeTask's pre-turn window must be counted exactly once (baseline %d)", baseInFlight)

	_, afterInFlight := TurnActivityForTest()
	require.Equal(t, baseInFlight, afterInFlight, "the count must come back down when the run ends")
}
