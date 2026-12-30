package ai

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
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
	// empty when Initialize fails. Intentional: no completion signal exists.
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

// A successful retry must clear the earlier failure, and a later unrelated
// failure must not surface the old stderr: the reason map is keyed per agent
// (session-list conn key), overwritten by each failure and deleted on success.
func TestGetOrCreateConnNoSession_SuccessClearsEarlierFailure(t *testing.T) {
	// Drive the real success path on a per-test manager (no global state, no
	// real process): an alive pool entry makes EnsureAlive return early and the
	// method's success cleanup run.
	m := &ACPConnManager{conns: map[string]*ACPConn{}}
	const agentID = "test-nosession-recover"
	key := "__list_sessions__:" + agentID
	agent := &model.Agent{ID: agentID, Backend: "acp-stdio", AcpCommand: "echo"}

	alive := newACPConn(agent, key)
	// Keep the peer pipe open: a reader that returns EOF immediately makes
	// Done() close, and isAliveLocked then treats the conn as dead (flaky).
	peerR, peerW := io.Pipe()
	t.Cleanup(func() { _ = peerW.Close(); _ = peerR.Close() })
	alive.mu.Lock()
	alive.conn = acp.NewClientSideConnection(nil, io.Discard, peerR)
	alive.alive = true
	alive.aliveNow.Store(true)
	alive.mu.Unlock()
	m.SetConnForTest(key, alive)
	m.recordSpawnError(key, errors.New("old stderr: requires Node.js v18"))

	got := m.GetOrCreateConnNoSession(context.Background(), agent)
	require.Same(t, alive, got, "an alive session-list conn is reused without spawning")
	assert.NoError(t, m.ConsumeLastSpawnError(agentID),
		"a successful call must clear the earlier failure; nothing may be left to consume")
	m.clearSpawnErrorForAgent(agentID)

	// A fresh failure on the same agent is readable exactly once.
	m.recordSpawnError(key, errors.New("second failure"))
	require.Error(t, m.ConsumeLastSpawnError(agentID))
	assert.NoError(t, m.ConsumeLastSpawnError(agentID), "consuming clears the record")

	// Same-agent quick retry: two failures overwrite instead of stacking, and
	// the latest one wins.
	m.recordSpawnError(key, errors.New("first"))
	m.recordSpawnError(key, errors.New("second"))
	err := m.ConsumeLastSpawnError(agentID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "second", "the latest failure wins")
	assert.NoError(t, m.ConsumeLastSpawnError(agentID), "the older failure was overwritten")
}

// stderrTailBuffer must be safe to read while another goroutine writes to it
// (the drain goroutine feeding it), and must keep the newest bytes.
func TestStderrTailBuffer_ConcurrentWriteReadKeepsTail(t *testing.T) {
	buf := newStderrTailBuffer(stderrBufferLimit)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 200 {
			_, _ = buf.Write([]byte("line-"))
			_, _ = buf.Write([]byte(strings.Repeat("x", 200)))
			_, _ = buf.Write([]byte("\n"))
		}
		_, _ = buf.Write([]byte("FINAL-REASON\n"))
	}()
	for {
		select {
		case <-done:
			assert.Contains(t, buf.tail(), "FINAL-REASON",
				"the newest line written must be at the tail")
			return
		default:
			_ = buf.tail() // concurrent read: must be race-free and consistent
		}
	}
}

// 同一 agent 失败→成功→再次失败：成功之后，前一次的 stderr 原因必须已经被
// 消耗/清掉，后续失败不得把旧原因带出来。
func TestGetOrCreateConnNoSession_FailureSuccessFailureDoesNotCarryOldReason(t *testing.T) {
	mgr := GetACPConnManager()
	const agentID = "test-nosession-fsf"
	mgr.clearSpawnErrorForAgent(agentID)
	defer mgr.clearSpawnErrorForAgent(agentID)

	failing := &model.Agent{ID: agentID, Backend: "acp-stdio", AcpCommand: "echo"}
	require.Nil(t, mgr.GetOrCreateConnNoSession(context.Background(), failing))
	mgr.spawnErrMu.Lock()
	entry, ok := mgr.spawnErrs["__list_sessions__:"+agentID]
	mgr.spawnErrMu.Unlock()
	require.True(t, ok, "a failed spawn must leave a readable reason")
	require.Error(t, entry.err)

	// Simulate the next attempt succeeding: the success path deletes the
	// record (the method's own call; exercised directly because spawning a real
	// ACP agent in a unit test is not available).
	mgr.clearSpawnError("__list_sessions__:" + agentID)

	// A later, different failure must not be reported as the old one.
	mgr.recordSpawnError("__list_sessions__:"+agentID, errors.New("fresh failure"))
	got := mgr.ConsumeLastSpawnError(agentID)
	require.Error(t, got)
	assert.Contains(t, got.Error(), "fresh failure")
	assert.NotContains(t, got.Error(), "initialize")
}
