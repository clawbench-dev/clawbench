package ai

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

// finishedTasks exists for ONE purpose: a repeated "started" announcement for an
// id that already finished must not revive it. Nothing cleared it except
// connection teardown, so a long-lived connection accumulated every task id it
// ever saw. It is now trimmed to the newest finishedTaskCap ids: the recent ones
// still block a repeated start, and the map stays bounded.
func TestFinishedTasksTrimmedToNewestCap(t *testing.T) {
	conn := &ACPConn{}
	conn.client = newConnClient(conn)
	conn.client.activeSessionID = "s"

	total := finishedTaskCap + 40
	for i := range total {
		id := fmt.Sprintf("task-%d", i)
		sendBackgroundEdge(conn, id, "shell", "started")
		sendBackgroundEdge(conn, id, "", "completed")
	}

	conn.client.mu.Lock()
	size := len(conn.client.finishedTasks)
	_, oldestKept := conn.client.finishedTasks["task-0"]
	_, newestKept := conn.client.finishedTasks[fmt.Sprintf("task-%d", total-1)]
	conn.client.mu.Unlock()

	require.LessOrEqual(t, size, finishedTaskCap, "finishedTasks must stay bounded")
	require.False(t, oldestKept, "the oldest finished id is dropped once the cap is reached")
	require.True(t, newestKept, "the newest finished ids are kept")

	// A repeated start for a still-remembered id must not revive it.
	recent := fmt.Sprintf("task-%d", total-1)
	sendBackgroundEdge(conn, recent, "shell", "started")
	require.False(t, conn.HasBackgroundWork(), "a repeated start must not revive a recently finished task")
}
