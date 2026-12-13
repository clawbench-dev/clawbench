package ai

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

// forkProbeConnForTest returns a live-looking connection whose raw channel is
// the given hook, so the fork probe runs without an agent process.
func forkProbeConnForTest(t *testing.T, hook func(ctx context.Context, method string, params any) (json.RawMessage, error)) *ACPConn {
	t.Helper()
	conn := newACPConn(&model.Agent{ID: "fork-probe"}, "fork-probe")
	conn.SetAliveForTest()
	conn.SetRawCallFnForTest(hook)
	return conn
}

// The probe must hit session/fork with the REAL session the agent just created:
// a made-up id cannot tell a registered stub from an implementation.
func TestProbeForkSession_UsesRealSessionID(t *testing.T) {
	var gotMethod string
	var gotParams map[string]any
	conn := forkProbeConnForTest(t, func(_ context.Context, method string, params any) (json.RawMessage, error) {
		gotMethod = method
		gotParams, _ = params.(map[string]any)
		return nil, &RawRPCError{Code: -32602, Message: "session not found"}
	})

	confirmed, answered := probeForkSession(context.Background(), conn, "sess-real")
	assert.Equal(t, "session/fork", gotMethod)
	assert.True(t, answered, "a JSON-RPC answer is an answer")
	assert.True(t, confirmed, "a refusal about the session proves the method exists")

	sid, _ := gotParams["sessionId"].(string)
	assert.Equal(t, "sess-real", sid, "the probe must fork the session the agent just created")
}

// The request schema marks cwd required. A backend that validates params before
// looking up the session would answer invalid-params for a missing cwd, which
// the probe would read as "supported" for the wrong reason.
func TestProbeForkSession_SendsAbsoluteCwd(t *testing.T) {
	var gotParams map[string]any
	conn := forkProbeConnForTest(t, func(_ context.Context, _ string, params any) (json.RawMessage, error) {
		gotParams, _ = params.(map[string]any)
		return nil, &RawRPCError{Code: -32602, Message: "session not found"}
	})

	_, _ = probeForkSession(context.Background(), conn, "sess-real")

	cwd, _ := gotParams["cwd"].(string)
	require.NotEmpty(t, cwd, "cwd is required by the session/fork schema")
	assert.Equal(t, "/", cwd, "an unset connection cwd falls back to a valid absolute path")
}

// Method not found is the definitive "no fork". This is the answer that decides
// a backend must replay history as text instead.
func TestProbeForkSession_MethodNotFoundMeansUnsupported(t *testing.T) {
	conn := forkProbeConnForTest(t, func(_ context.Context, _ string, _ any) (json.RawMessage, error) {
		return nil, &RawRPCError{Code: -32601, Message: "method not found"}
	})

	confirmed, answered := probeForkSession(context.Background(), conn, "sess-real")
	assert.True(t, answered)
	assert.False(t, confirmed)
}

// No JSON-RPC answer at all (dead channel, spawn failure) says nothing about the
// agent, so it must never be cached as "no fork".
func TestProbeForkSession_TransportFailureIsNotAnAnswer(t *testing.T) {
	conn := forkProbeConnForTest(t, func(_ context.Context, _ string, _ any) (json.RawMessage, error) {
		return nil, errRawConnClosed
	})

	_, answered := probeForkSession(context.Background(), conn, "sess-real")
	assert.False(t, answered)
}

// A successful fork is a confirmation. It creates a throwaway session, which
// the probe must delete so nothing is left behind — but only when the agent is
// known to support session/delete.
func TestProbeForkSession_SuccessMeansSupportedAndDeletesFork(t *testing.T) {
	resetGlobalRegistryForTest(t)
	GetAgentCapabilityRegistry().UpdateDeleteSession("fork-probe", true)

	var calls []string
	var deletedID string
	conn := forkProbeConnForTest(t, func(_ context.Context, method string, params any) (json.RawMessage, error) {
		calls = append(calls, method)
		if method == "session/delete" {
			m, _ := params.(map[string]any)
			deletedID, _ = m["sessionId"].(string)
			return json.RawMessage(`{}`), nil
		}
		return json.RawMessage(`{"sessionId":"fork-1"}`), nil
	})

	confirmed, answered := probeForkSession(context.Background(), conn, "sess-real")
	assert.True(t, answered)
	assert.True(t, confirmed)
	assert.Equal(t, []string{"session/fork", "session/delete"}, calls,
		"the probe must delete the session it forked")
	assert.Equal(t, "fork-1", deletedID)
}

// Sending session/delete to an agent that does not implement it can crash the
// process (measured on mimo). The cleanup must be gated on the confirmed
// capability, not attempted optimistically.
func TestProbeForkSession_SkipsDeleteWhenUnsupported(t *testing.T) {
	resetGlobalRegistryForTest(t)
	GetAgentCapabilityRegistry().UpdateDeleteSession("fork-probe", false)

	var calls []string
	conn := forkProbeConnForTest(t, func(_ context.Context, method string, _ any) (json.RawMessage, error) {
		calls = append(calls, method)
		return json.RawMessage(`{"sessionId":"fork-1"}`), nil
	})

	confirmed, answered := probeForkSession(context.Background(), conn, "sess-real")
	assert.True(t, answered)
	assert.True(t, confirmed)
	assert.Equal(t, []string{"session/fork"}, calls,
		"an agent without session/delete must not receive the cleanup request")
}

// A registered method whose implementation answers "internal error" is a stub
// (kimi 1.46.0 raises NotImplementedError). Counting it as supported would make
// every fork pay for a failed RPC before falling back to text replay.
func TestProbeForkSession_InternalErrorMeansUnsupported(t *testing.T) {
	conn := forkProbeConnForTest(t, func(_ context.Context, _ string, _ any) (json.RawMessage, error) {
		return nil, &RawRPCError{Code: -32603, Message: "Internal error"}
	})

	confirmed, answered := probeForkSession(context.Background(), conn, "sess-real")
	assert.True(t, answered)
	assert.False(t, confirmed, "an implementation that only returns -32603 cannot be used")
}

// Any JSON-RPC error other than "method not found" is still the agent talking
// about the METHOD (unknown session, busy, ...), so the method exists.
func TestProbeForkSession_OtherRPCErrorMeansSupported(t *testing.T) {
	conn := forkProbeConnForTest(t, func(_ context.Context, _ string, _ any) (json.RawMessage, error) {
		return nil, &RawRPCError{Code: -32000, Message: "agent busy"}
	})

	confirmed, answered := probeForkSession(context.Background(), conn, "sess-real")
	assert.True(t, answered)
	assert.True(t, confirmed)
}

// The whole point of probing: an agent that implements session/fork without
// advertising the unstable sessionCapabilities.fork field must still be
// recorded as fork-capable.
func TestRefreshForkSessionCapability_UnadvertisedImplementsGetsForkTrue(t *testing.T) {
	resetGlobalRegistryForTest(t)
	reg := GetAgentCapabilityRegistry()
	t.Cleanup(func() { forkProbeSettled.Delete("silent-forker") })

	// What such an agent's Initialize reports: no sessionCapabilities.fork.
	reg.UpdateForkSession("silent-forker", false)
	require.False(t, reg.GetForkSession("silent-forker"))

	conn := forkProbeConnForTest(t, func(_ context.Context, _ string, _ any) (json.RawMessage, error) {
		return nil, &RawRPCError{Code: -32602, Message: "session not found"}
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		refreshForkSessionCapability(context.Background(), conn, "silent-forker", "sess-silent")
	}()
	<-done

	require.Eventually(t, func() bool { return reg.GetForkSession("silent-forker") },
		time.Second, 10*time.Millisecond,
		"the probe must override the (empty) advertisement")
	assert.True(t, reg.GetForkSessionProbed("silent-forker"))
}

// An agent that really cannot fork must stay false — this is the branch that
// forces the history-replay path, so a false positive would be expensive.
func TestRefreshForkSessionCapability_UnsupportedStaysFalse(t *testing.T) {
	resetGlobalRegistryForTest(t)
	reg := GetAgentCapabilityRegistry()
	t.Cleanup(func() { forkProbeSettled.Delete("plain-forker") })

	conn := forkProbeConnForTest(t, func(_ context.Context, _ string, _ any) (json.RawMessage, error) {
		return nil, &RawRPCError{Code: -32601, Message: "method not found"}
	})
	refreshForkSessionCapability(context.Background(), conn, "plain-forker", "sess-plain")

	require.Eventually(t, func() bool { return reg.GetForkSessionProbed("plain-forker") },
		time.Second, 10*time.Millisecond, "the probe must record its answer")
	assert.False(t, reg.GetForkSession("plain-forker"))
}

// Switching an agent's backend clears the persisted capability; the in-process
// guard must be dropped too, or the new backend would never be probed.
func TestResetForkProbe_ClearsInProcessGuard(t *testing.T) {
	forkProbeSettled.Store("reset-agent", struct{}{})
	ResetForkProbe("reset-agent")
	_, settled := forkProbeSettled.Load("reset-agent")
	assert.False(t, settled)

	assert.NotPanics(t, func() { ResetForkProbe("") })
}

// A settled agent must not be probed again in the same process. A successful
// fork creates a throwaway session, and agents that implement fork but not
// session/delete cannot clean it up — re-probing on every session would leave
// one orphan per session.
func TestRefreshForkSessionCapability_SkipsWhenSettledInThisProcess(t *testing.T) {
	resetGlobalRegistryForTest(t)
	reg := GetAgentCapabilityRegistry()
	reg.RecordForkSessionProbe("settled", true, true)
	forkProbeSettled.Store("settled", struct{}{})
	t.Cleanup(func() { forkProbeSettled.Delete("settled") })

	called := make(chan struct{}, 1)
	conn := forkProbeConnForTest(t, func(_ context.Context, _ string, _ any) (json.RawMessage, error) {
		called <- struct{}{}
		return nil, nil
	})
	refreshForkSessionCapability(context.Background(), conn, "settled", "sess-1")

	select {
	case <-called:
		t.Fatal("the probe must not run once the agent is settled in this process")
	case <-time.After(50 * time.Millisecond):
	}
	assert.True(t, reg.GetForkSession("settled"))
}

// A transport failure answers nothing, so the in-process guard must be cleared
// and the next new session must be allowed to try again.
func TestRefreshForkSessionCapability_UnansweredProbeCanRetry(t *testing.T) {
	resetGlobalRegistryForTest(t)
	reg := GetAgentCapabilityRegistry()
	t.Cleanup(func() { forkProbeSettled.Delete("retry-agent") })

	failing := forkProbeConnForTest(t, func(_ context.Context, _ string, _ any) (json.RawMessage, error) {
		return nil, errRawConnClosed
	})
	refreshForkSessionCapability(context.Background(), failing, "retry-agent", "sess-1")
	require.Eventually(t, func() bool {
		_, settled := forkProbeSettled.Load("retry-agent")
		return !settled
	}, time.Second, 10*time.Millisecond, "an unanswered probe must clear the guard")
	assert.False(t, reg.GetForkSessionProbed("retry-agent"))

	answering := forkProbeConnForTest(t, func(_ context.Context, _ string, _ any) (json.RawMessage, error) {
		return nil, &RawRPCError{Code: -32602, Message: "session not found"}
	})
	refreshForkSessionCapability(context.Background(), answering, "retry-agent", "sess-2")
	require.Eventually(t, func() bool { return reg.GetForkSessionProbed("retry-agent") },
		time.Second, 10*time.Millisecond, "the retry must record its answer")
	assert.True(t, reg.GetForkSession("retry-agent"))
}

// Before any probe has answered, an agent that DOES advertise the capability
// must keep it — an install that has never been probed still forks.
func TestGetForkSession_FallsBackToAdvertisementUntilProbed(t *testing.T) {
	resetGlobalRegistryForTest(t)
	reg := GetAgentCapabilityRegistry()

	reg.UpdateForkSession("advertised", true)
	assert.True(t, reg.GetForkSession("advertised"))

	reg.UpdateForkSession("silent", false)
	assert.False(t, reg.GetForkSession("silent"))
	assert.False(t, reg.GetForkSessionProbed("silent"),
		"a silent agent's answer may still arrive from the probe")
}

// The advertisement can be wrong in the other direction: once the probe says the
// method does not exist, an advertised true must not resurrect it.
func TestGetForkSession_ProbeBeatsAdvertisement(t *testing.T) {
	resetGlobalRegistryForTest(t)
	reg := GetAgentCapabilityRegistry()

	reg.UpdateForkSession("liar", true)
	reg.RecordForkSessionProbe("liar", false, true)
	assert.False(t, reg.GetForkSession("liar"),
		"the probed fact must win over the advertisement")
}

// A transport failure answers nothing: it must not erase a confirmed true.
func TestRecordForkSessionProbe_UnansweredKeepsPreviousResult(t *testing.T) {
	resetGlobalRegistryForTest(t)
	reg := GetAgentCapabilityRegistry()

	reg.RecordForkSessionProbe("keeper", true, true)
	reg.RecordForkSessionProbe("keeper", false, false)
	assert.True(t, reg.GetForkSession("keeper"))
}

// The answer is agent-level, so it has to survive a restart: otherwise every
// launch re-probes and cost-aware callers see "unknown" until a session runs.
func TestForkSessionProbePersistsAcrossRestart(t *testing.T) {
	db := setupCapabilityDB(t)
	origDB := getRegistryDB()
	t.Cleanup(func() { SetRegistryDB(origDB) })
	SetRegistryDB(db)

	_, err := db.Exec("INSERT INTO agents (id, transport) VALUES ('fork-persist', 'acp-stdio')")
	require.NoError(t, err)

	reg := resetGlobalRegistryForTest(t)
	reg.RecordForkSessionProbe("fork-persist", true, true)

	require.Eventually(t, func() bool {
		var probed, confirmed bool
		if err := db.QueryRow(
			"SELECT acp_fork_session_probed, acp_fork_session_confirmed FROM agents WHERE id = 'fork-persist'").
			Scan(&probed, &confirmed); err != nil {
			return false
		}
		return probed && confirmed
	}, 2*time.Second, 20*time.Millisecond, "the probe result must be persisted")

	restarted := resetGlobalRegistryForTest(t)
	restarted.LoadFromDB(db)
	assert.True(t, restarted.GetForkSession("fork-persist"),
		"the confirmed capability must survive a restart")
}

// A process respawn replaces the capability snapshot; what the probe learned is
// knowledge, not handshake state, and must be carried through.
func TestForceUpdate_CarriesForkSessionProbeResult(t *testing.T) {
	resetGlobalRegistryForTest(t)
	reg := GetAgentCapabilityRegistry()
	reg.RecordForkSessionProbe("fork-force", true, true)

	applied := reg.ForceUpdateIfNeeded("fork-force", nil, nil, nil, nil, nil, false, false, false, false)
	require.True(t, applied)
	assert.True(t, reg.GetForkSession("fork-force"),
		"a handshake refresh must not drop what the probe learned")
}

// A missing agent id or connection is a no-op, not a panic: the call site runs
// on every spawn.
func TestRefreshForkSessionCapability_NoAgentOrConnIsNoop(t *testing.T) {
	resetGlobalRegistryForTest(t)
	reg := GetAgentCapabilityRegistry()
	reg.UpdateForkSession("untouched-fork", false)

	conn := forkProbeConnForTest(t, func(_ context.Context, _ string, _ any) (json.RawMessage, error) {
		t.Fatal("the probe must not run without an agent id")
		return nil, nil
	})

	assert.NotPanics(t, func() {
		refreshForkSessionCapability(context.Background(), nil, "some-agent", "sess-1")
		refreshForkSessionCapability(context.Background(), conn, "", "sess-1")
		refreshForkSessionCapability(context.Background(), conn, "some-agent", "")
	})
	assert.False(t, reg.GetForkSessionProbed("untouched-fork"),
		"a no-op call must not touch any agent's capability")
}

// The fork probe and the delete probe are independent facts: one answering must
// not overwrite the other.
func TestForkProbe_DoesNotDisturbDeleteProbe(t *testing.T) {
	resetGlobalRegistryForTest(t)
	reg := GetAgentCapabilityRegistry()

	reg.RecordForkSessionProbe("both", true, true)
	reg.RecordDeleteSessionProbe("both", false, true)

	assert.True(t, reg.GetForkSession("both"))
	assert.False(t, reg.GetDeleteSession("both"))
}
