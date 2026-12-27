package service_test

import (
	"context"
	"errors"
	"testing"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/service"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// forkBackendAgents installs a source agent and a second agent for the
// override-gate test, and restores the global map afterwards.
func forkBackendAgents(t *testing.T) (sourceID, otherID string) {
	t.Helper()
	orig := model.Agents
	sourceID, otherID = "backend-fork-src", "backend-fork-other"
	model.Agents = map[string]*model.Agent{
		sourceID: {ID: sourceID, Backend: "claude", AcpCommand: "claude --acp", Name: "Source"},
		otherID:  {ID: otherID, Backend: "claude", AcpCommand: "claude --acp", Name: "Other"},
	}
	t.Cleanup(func() { model.Agents = orig })
	return sourceID, otherID
}

// forkBackendSource creates a chat→chat source session with an agent-side
// session id and two messages.
func forkBackendSource(t *testing.T, agentID string) string {
	t.Helper()
	sessID, err := service.CreateSession("/project", "claude", "Original", agentID, "", "default", "chat")
	require.NoError(t, err)
	require.NoError(t, service.UpdateExternalSessionID(sessID, "acp-parent"))
	_, err = service.AddChatMessage("/project", "claude", sessID, "user", "Hello AI", nil, false, "")
	require.NoError(t, err)
	_, err = service.AddChatMessage("/project", "claude", sessID, "assistant", "Hi there!", nil, false, "")
	require.NoError(t, err)
	return sessID
}

// confirmBackendFork records a CONFIRMED probe result and marks it settled for
// this process, which is what the gate reads.
func confirmBackendFork(t *testing.T, agentID string, confirmed bool) {
	t.Helper()
	ai.GetAgentCapabilityRegistry().RecordForkSessionProbe(agentID, confirmed, true)
	t.Cleanup(ai.SetForkProbeSettledForTest(agentID))
}

// stubBackendFork replaces the agent-side fork call and returns a counter.
func stubBackendFork(t *testing.T, fn func(ctx context.Context, agent *model.Agent, source, cwd string) (string, error)) *int {
	t.Helper()
	calls := 0
	restore := service.SetForkSessionFromACPForTest(func(ctx context.Context, agent *model.Agent, source, cwd string) (string, error) {
		calls++
		return fn(ctx, agent, source, cwd)
	})
	t.Cleanup(restore)
	return &calls
}

func TestForkSession_BackendFork(t *testing.T) {
	setupDB(t)
	sourceAgent, _ := forkBackendAgents(t)
	sessID := forkBackendSource(t, sourceAgent)
	confirmBackendFork(t, sourceAgent, true)

	var gotSource, gotCwd string
	calls := stubBackendFork(t, func(_ context.Context, _ *model.Agent, source, cwd string) (string, error) {
		gotSource, gotCwd = source, cwd
		return "acp-forked", nil
	})

	newID, err := service.ForkSession(sessID, "/project", "[Fork] Original", 0, "")
	require.NoError(t, err)
	assert.Equal(t, 1, *calls)
	assert.Equal(t, sessID, gotSource)
	// The fork must run in the source project directory. Compared against the
	// canonical form, not the literal: the path is normalized on the way in, and
	// on Windows filepath.Abs("/project") is a drive-rooted path ("D:\project"),
	// so asserting the literal passes on Unix and fails on Windows for a reason
	// that has nothing to do with the fork.
	assert.Equal(t, store.NormalizeProjectPath("/project"), gotCwd,
		"the fork must run in the source project directory")
	assert.Equal(t, "acp-forked", store.GetExternalSessionID(newID),
		"the new session must resume the agent-side fork")
	assert.True(t, service.IsBackendForkPending(newID),
		"the first turn must carry the text fallback")
	assert.Empty(t, service.GetForkContext(newID),
		"a backend fork does not inject background text on the happy path")

	msgs, err := service.GetChatHistory("/project", "claude", newID)
	require.NoError(t, err)
	assert.Len(t, msgs, 2, "the UI still needs the copied rows")
}

func TestForkSession_BackendForkFallsBackOnError(t *testing.T) {
	setupDB(t)
	sourceAgent, _ := forkBackendAgents(t)
	sessID := forkBackendSource(t, sourceAgent)
	confirmBackendFork(t, sourceAgent, true)

	calls := stubBackendFork(t, func(_ context.Context, _ *model.Agent, _, _ string) (string, error) {
		return "", errors.New("agent refused to fork")
	})

	newID, err := service.ForkSession(sessID, "/project", "[Fork] Original", 0, "")
	require.NoError(t, err, "a failed backend fork must never fail the user's fork")
	assert.Equal(t, 1, *calls)
	assert.Empty(t, store.GetExternalSessionID(newID),
		"the fallback session starts with no agent-side session")
	assert.False(t, service.IsBackendForkPending(newID))

	msgs, err := service.GetChatHistory("/project", "claude", newID)
	require.NoError(t, err)
	assert.Len(t, msgs, 2)
}

func TestForkSession_BackendForkOnlyAtEnd(t *testing.T) {
	setupDB(t)
	sourceAgent, _ := forkBackendAgents(t)
	sessID := forkBackendSource(t, sourceAgent)
	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "one more", nil, false, "")
	require.NoError(t, err)
	confirmBackendFork(t, sourceAgent, true)

	calls := stubBackendFork(t, func(_ context.Context, _ *model.Agent, _, _ string) (string, error) {
		return "acp-forked", nil
	})

	msgs, err := service.GetChatHistory("/project", "claude", sessID)
	require.NoError(t, err)
	require.Len(t, msgs, 3)

	// Fork at the FIRST user message: its cut point is the first assistant
	// reply, which is not the end of the timeline.
	newID, err := service.ForkSession(sessID, "/project", "[Fork] mid", msgs[0].ID, "")
	require.NoError(t, err)
	assert.Equal(t, 0, *calls, "session/fork has no cutoff; a mid-timeline fork must replay text")
	assert.Empty(t, store.GetExternalSessionID(newID))
}

func TestForkSession_BackendForkRequiresIdleSession(t *testing.T) {
	setupDB(t)
	sourceAgent, _ := forkBackendAgents(t)
	sessID := forkBackendSource(t, sourceAgent)
	confirmBackendFork(t, sourceAgent, true)

	service.SetSessionRunning(sessID, true)
	t.Cleanup(func() { service.SetSessionRunning(sessID, false) })

	calls := stubBackendFork(t, func(_ context.Context, _ *model.Agent, _, _ string) (string, error) {
		return "acp-forked", nil
	})

	newID, err := service.ForkSession(sessID, "/project", "[Fork] Original", 0, "")
	require.NoError(t, err)
	assert.Equal(t, 0, *calls, "forking a running turn is undefined")
	assert.Empty(t, store.GetExternalSessionID(newID))
}

func TestForkSession_BackendForkRequiresConfirmedCapability(t *testing.T) {
	setupDB(t)
	sourceAgent, _ := forkBackendAgents(t)
	sessID := forkBackendSource(t, sourceAgent)
	confirmBackendFork(t, sourceAgent, false)

	calls := stubBackendFork(t, func(_ context.Context, _ *model.Agent, _, _ string) (string, error) {
		return "acp-forked", nil
	})

	newID, err := service.ForkSession(sessID, "/project", "[Fork] Original", 0, "")
	require.NoError(t, err)
	assert.Equal(t, 0, *calls)
	assert.Empty(t, store.GetExternalSessionID(newID))
}

func TestForkSession_BackendForkRequiresSameAgent(t *testing.T) {
	setupDB(t)
	sourceAgent, otherAgent := forkBackendAgents(t)
	sessID := forkBackendSource(t, sourceAgent)
	confirmBackendFork(t, sourceAgent, true)

	calls := stubBackendFork(t, func(_ context.Context, _ *model.Agent, _, _ string) (string, error) {
		return "acp-forked", nil
	})

	newID, err := service.ForkSession(sessID, "/project", "[Fork] Original", 0, otherAgent)
	require.NoError(t, err)
	assert.Equal(t, 0, *calls, "a different agent has no session to fork")
	assert.Empty(t, store.GetExternalSessionID(newID))
}

// A workflow NODE session carries its own external_session_id (the node's
// backend session). Forking it must NOT use the backend-native fork: that would
// resume the node's agent-side session and bypass the background + fork_note
// injection the forked plain chat depends on.
func TestForkSession_WorkflowNodeSourceNeverUsesBackendFork(t *testing.T) {
	setupDB(t)
	sourceAgent, _ := forkBackendAgents(t)
	confirmBackendFork(t, sourceAgent, true)

	nodeSess, err := service.CreateSessionWithLockedTitle(
		"/project", "claude", "流程 · 步骤", sourceAgent, "", "workflow", "workflow_node",
	)
	require.NoError(t, err)
	require.NoError(t, service.UpdateExternalSessionID(nodeSess, "acp-node"))
	_, err = service.AddChatMessageWithAgent("/project", "claude", nodeSess, "assistant", "节点的产出", nil, false, "", nodeSess)
	require.NoError(t, err)

	calls := stubBackendFork(t, func(_ context.Context, _ *model.Agent, _, _ string) (string, error) {
		return "acp-forked", nil
	})
	newID, err := service.ForkSession(nodeSess, "/project", "🔀 流程 · 步骤", 0, "")
	require.NoError(t, err)
	assert.Equal(t, 0, *calls, "a node session fork must not use the backend-native fork")
	assert.Contains(t, service.GetForkNote(newID), "handoff", "the fork note must be set")
}
