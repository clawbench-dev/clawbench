package ai

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

// A CLI wrapper whose interpreter is too old exits during the ACP handshake and
// prints its reason to stderr. That reason is the only thing that distinguishes
// "this machine cannot run the agent" from a transient disconnect, so it must
// reach the error the caller sees — not just the dead-process log, which a
// process that dies before Initialize returns never triggers.

func TestStderrTailOf_NilAndForeignWriter(t *testing.T) {
	assert.Equal(t, "", stderrTailOf(nil), "no cmd means no stderr")

	cmd := exec.Command("echo")
	cmd.Stderr = os.Stderr // not the strings.Builder spawnLocked installs
	assert.Equal(t, "", stderrTailOf(cmd), "an unstattable stderr writer must not be inspected")
}

func TestStderrTailOf_TrimsAndKeepsTail(t *testing.T) {
	cmd := exec.Command("echo")
	sb := &strings.Builder{}
	cmd.Stderr = sb

	sb.WriteString("\n  \n")
	assert.Equal(t, "", stderrTailOf(cmd), "whitespace-only stderr is not worth reporting")

	sb.WriteString("CodeBuddy Code requires Node.js v18.20.8 or newer.\n\n")
	assert.Equal(t, "CodeBuddy Code requires Node.js v18.20.8 or newer.", stderrTailOf(cmd),
		"the reason must be quoted without surrounding blank lines")
}

func TestStderrTailOf_KeepsNewestBytesWhenHuge(t *testing.T) {
	cmd := exec.Command("echo")
	sb := &strings.Builder{}
	cmd.Stderr = sb
	sb.WriteString(strings.Repeat("x", stderrTailLimit))
	sb.WriteString("FINAL-LINE")

	tail := stderrTailOf(cmd)
	assert.LessOrEqual(t, len(tail), stderrTailLimit+len("..."))
	assert.True(t, strings.HasPrefix(tail, "..."), "a truncated tail must be marked as truncated")
	assert.True(t, strings.HasSuffix(tail, "FINAL-LINE"),
		"the last thing the process said is what explains the failure")
}

// End-to-end through the real spawn path: the fake agent writes its complaint
// to stderr and exits without ever answering Initialize.
func TestSpawnLocked_InitializeFailureQuotesAgentStderr(t *testing.T) {
	t.Setenv("GO_WANT_STDERR_EXIT_HELPER", "1")

	agent := &model.Agent{
		ID:         "test-init-stderr",
		Backend:    "acp-stdio",
		AcpCommand: os.Args[0] + " -test.run=^TestSpawnLockedStderrExitHelper$",
	}
	conn := newACPConn(agent, "sid-init-stderr")
	conn.cwd = t.TempDir()

	err := conn.spawnLocked(context.Background())
	require.Error(t, err, "an agent that dies before answering must fail the spawn")
	assert.Contains(t, err.Error(), "requires Node.js v18.20.8 or newer",
		"the child's own explanation must ride along in the error")
	assert.Contains(t, err.Error(), "acp: initialize:",
		"the handled error must keep its original classification")

	conn.mu.Lock()
	alive, cmd := conn.alive, conn.cmd
	conn.mu.Unlock()
	assert.False(t, alive, "failed spawn must not leave the connection alive")
	assert.Nil(t, cmd, "failed spawn must clear the process handle")
}

// TestSpawnLockedStderrExitHelper is not a test on its own. It is the fake
// agent spawned by TestSpawnLocked_InitializeFailureQuotesAgentStderr: it
// mimics an npm CLI whose runtime is too old — one line on stderr, then exit.
func TestSpawnLockedStderrExitHelper(t *testing.T) {
	if os.Getenv("GO_WANT_STDERR_EXIT_HELPER") != "1" {
		return
	}
	_, _ = os.Stderr.WriteString("\nCodeBuddy Code requires Node.js v18.20.8 or newer.\n")
	// Let the parent's stderr copier drain the pipe before stdout closes.
	// Exiting immediately after the write makes the error path race with that
	// copier on some CI runners (notably macOS), leaving the captured stderr
	// empty when Initialize fails.
	time.Sleep(50 * time.Millisecond)
	os.Exit(1)
}

// The session-list endpoint is the OTHER spawn path, and it has no error
// channel: GetOrCreateConnNoSession returns nil. Without a recorded reason the
// user gets a bare "service unavailable" for a failure the child already
// explained on stderr.
func TestGetOrCreateConnNoSession_RecordsReasonForCaller(t *testing.T) {
	mgr := GetACPConnManager()
	// Isolate from other tests sharing the global manager.
	mgr.clearSpawnErrorForAgent("test-nosession-reason")
	defer mgr.clearSpawnErrorForAgent("test-nosession-reason")

	// "echo" starts but never answers Initialize, so EnsureAlive fails.
	agent := &model.Agent{ID: "test-nosession-reason", Backend: "acp-stdio", AcpCommand: "echo"}
	require.Nil(t, mgr.GetOrCreateConnNoSession(context.Background(), agent),
		"a failed spawn still returns nil")

	err := mgr.ConsumeLastSpawnError("test-nosession-reason")
	require.Error(t, err, "the reason must be available to the caller that got nil")
	assert.Contains(t, err.Error(), "initialize",
		"the reason must be the real spawn failure, not a placeholder")
}

// Consuming is one-shot: a second request must not attach the first request's
// reason to itself.
func TestConsumeLastSpawnError_IsOneShot(t *testing.T) {
	mgr := GetACPConnManager()
	mgr.clearSpawnErrorForAgent("test-consume-once")

	agent := &model.Agent{ID: "test-consume-once", Backend: "acp-stdio", AcpCommand: "echo"}
	require.Nil(t, mgr.GetOrCreateConnNoSession(context.Background(), agent))

	require.Error(t, mgr.ConsumeLastSpawnError("test-consume-once"))
	assert.NoError(t, mgr.ConsumeLastSpawnError("test-consume-once"),
		"a consumed reason must not be served again")
}

// A reason belongs to one agent only: another agent must never inherit it.
func TestConsumeLastSpawnError_NotSharedAcrossAgents(t *testing.T) {
	mgr := GetACPConnManager()
	mgr.clearSpawnErrorForAgent("test-reason-owner")
	mgr.clearSpawnErrorForAgent("test-reason-other")

	agent := &model.Agent{ID: "test-reason-owner", Backend: "acp-stdio", AcpCommand: "echo"}
	require.Nil(t, mgr.GetOrCreateConnNoSession(context.Background(), agent))

	assert.NoError(t, mgr.ConsumeLastSpawnError("test-reason-other"),
		"an unrelated agent must not borrow another agent's failure")
	require.Error(t, mgr.ConsumeLastSpawnError("test-reason-owner"),
		"the owner must still get its own reason")
}
