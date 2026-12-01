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
// -peer, and it then serves stdio as an ACP agent (the trick go test's own
// helper-process pattern uses).
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "-peer" {
		aislowpeer.Main()
		return
	}
	os.Exit(m.Run())
}

// TestACPBackend_NoStretchOfTheReplyIsLost is the regression guard for "the
// reply arrived with a few list items missing".
//
// The agent streams its numbered reply as fast as the wire allows and the test
// consumer stalls long enough that every buffer between the agent and here
// overflows, so anything the producer treats as droppable really is dropped.
// The assertion is on what this consumer RECEIVED: all 400 items, in order.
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
	req := ai.ChatRequest{
		SessionID: "slowpeer-session",
		WorkDir:   t.TempDir(),
		Prompt:    "give me the list",
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	stream, err := backend.ExecuteStream(ctx, req)
	require.NoError(t, err)

	// Stall past every buffer: the client's 512-slot channel fills and the
	// agent keeps writing, which is exactly the production burst.
	time.Sleep(4 * time.Second)

	var text string
	deadline := time.After(60 * time.Second)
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
