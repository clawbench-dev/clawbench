package aislowpeer_test

import (
	"context"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"testing"
	"time"

	"clawbench/internal/ai"
	"clawbench/internal/aislowpeer"
	"clawbench/internal/model"

	"github.com/stretchr/testify/require"
)

// TestMain doubles as the test peer: the backend spawns this same binary with
// -peer, and it then serves stdio as an ACP agent.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "-peer" {
		aislowpeer.Main()
		return
	}
	os.Exit(m.Run())
}

// TestACPBackend_NoStretchOfTheReplyIsLost is the regression guard for "the
// reply arrived with a few list items missing, and the database was missing them
// too".
//
// The agent bursts its numbered reply faster than any buffer can hold and the
// consumer stalls long enough that the 512-slot stream channel overflows, so any
// event the producer treats as droppable really is dropped. The assertion is on
// what this consumer RECEIVED — the same stream the executor accumulates into
// the DB — so it fails if a single item is missing.
func TestACPBackend_NoStretchOfTheReplyIsLost(t *testing.T) {
	self, err := os.Executable()
	require.NoError(t, err)

	agent := &model.Agent{
		ID:         "slowpeer-agent",
		Backend:    "slowpeer",
		AcpCommand: self + " -peer",
	}

	backend, err := ai.NewACPBackend(agent)
	require.NoError(t, err)
	// The peer process runs with WorkDir as its working directory. On Windows an
	// open cwd keeps the directory locked, so this must NOT be t.TempDir(): its
	// cleanup runs RemoveAll and fails the test with "The process cannot access
	// the file". A private directory is closed (which kills the peer) and then
	// removed best-effort.
	workDir, err := os.MkdirTemp("", "slowpeer-work-*")
	require.NoError(t, err)
	t.Cleanup(func() {
		ai.GetACPConnManager().CloseConnsByAgentID(agent.ID)
		_ = os.RemoveAll(workDir)
	})
	req := ai.ChatRequest{
		SessionID: "slowpeer-session",
		WorkDir:   workDir,
		Prompt:    "give me the list",
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	stream, err := backend.ExecuteStream(ctx, req)
	require.NoError(t, err)

	// Stall past every buffer: the client's channel fills and the agent keeps
	// writing, which is exactly the production burst.
	time.Sleep(4 * time.Second)

	var text string
	deadline := time.After(90 * time.Second)
collect:
	for {
		select {
		case ev, ok := <-stream:
			if !ok {
				break collect
			}
			if ev.Type == "content" {
				text += ev.Content
			}
		case <-deadline:
			t.Fatal("stream did not finish")
		}
	}

	nums := regexp.MustCompile(`(?m)^(\d+)\. item`).FindAllStringSubmatch(text, -1)
	seen := map[int]bool{}
	for _, m := range nums {
		n, _ := strconv.Atoi(m[1])
		seen[n] = true
	}
	require.Equal(t, aislowpeer.Items, len(seen), "every numbered item must arrive")
	for i := 1; i <= aislowpeer.Items; i++ {
		require.True(t, seen[i], "item %d is missing from the reply", i)
	}
}

var _ = exec.Command
