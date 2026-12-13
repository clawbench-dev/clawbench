package ai

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

// forkSessionConnForTest returns a live-looking connection that already owns an
// ACP session and has the given raw hook.
func forkSessionConnForTest(t *testing.T, hook func(ctx context.Context, method string, params any) (json.RawMessage, error)) *ACPConn {
	t.Helper()
	conn := newACPConn(&model.Agent{ID: "forker"}, "clawbench-s1")
	conn.SetAliveForTest()
	conn.acpSID = "acp-parent"
	conn.SetRawCallFnForTest(hook)
	return conn
}

// The fork must target the connection's OWN ACP session and carry the MCP
// servers: session/fork is the fifth path that establishes a session, and
// omitting them would silently drop every MCP tool.
func TestForkSession_UsesParentSessionAndMCP(t *testing.T) {
	var gotMethod string
	var gotParams map[string]any
	conn := forkSessionConnForTest(t, func(_ context.Context, method string, params any) (json.RawMessage, error) {
		gotMethod = method
		gotParams, _ = params.(map[string]any)
		return json.RawMessage(`{"sessionId":"acp-fork"}`), nil
	})

	got, err := conn.ForkSession(context.Background(), "/work")
	require.NoError(t, err)
	assert.Equal(t, "acp-fork", got)
	assert.Equal(t, "session/fork", gotMethod)
	assert.Equal(t, "acp-parent", gotParams["sessionId"])
	assert.Equal(t, "/work", gotParams["cwd"])
	_, hasMCP := gotParams["mcpServers"]
	assert.True(t, hasMCP, "session/fork must carry mcpServers like every other session-establishing path")
}

// An agent that answers without a session id did not fork; treating it as a
// success would leave the new session pointing at nothing.
func TestForkSession_EmptyResponseIsError(t *testing.T) {
	conn := forkSessionConnForTest(t, func(_ context.Context, _ string, _ any) (json.RawMessage, error) {
		return json.RawMessage(`{}`), nil
	})

	_, err := conn.ForkSession(context.Background(), "/work")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no session id")
}

// A connection without an ACP session has nothing to fork.
func TestForkSession_NoParentSessionIsError(t *testing.T) {
	conn := forkSessionConnForTest(t, func(_ context.Context, _ string, _ any) (json.RawMessage, error) {
		t.Fatal("the RPC must not run without a parent session")
		return nil, nil
	})
	conn.acpSID = ""

	_, err := conn.ForkSession(context.Background(), "/work")
	assert.ErrorIs(t, err, errRawConnClosed)
}

func TestForkSessionFrom_RejectsMissingInputs(t *testing.T) {
	_, err := ForkSessionFrom(context.Background(), nil, "s1", "/work")
	require.Error(t, err)

	_, err = ForkSessionFrom(context.Background(), &model.Agent{ID: "a"}, "", "/work")
	require.Error(t, err)
}

// A backend-native fork carries the history as a FALLBACK: it must be prepended
// only when the turn fell back to a brand-new agent session, never when the
// agent's fork resumed normally (that would duplicate the history).
func TestBuildPromptBlocks_ForkContextOnlyOnFreshSession(t *testing.T) {
	backend := &ACPBackend{}
	const ctxText = "[history]\n\n"

	t.Run("resumed session skips the fallback", func(t *testing.T) {
		req := ChatRequest{
			Prompt:                    "hello",
			ForkContext:               ctxText,
			ForkContextOnFreshSession: true,
			Resume:                    true,
		}
		blocks := backend.buildPromptBlocks(req)
		require.Len(t, blocks, 1)
		require.NotNil(t, blocks[0].Text)
		assert.Equal(t, "hello", blocks[0].Text.Text)
	})

	t.Run("fresh session prepends the fallback", func(t *testing.T) {
		req := ChatRequest{
			Prompt:                    "hello",
			ForkContext:               ctxText,
			ForkContextOnFreshSession: true,
			// applyFreshSessionResumeRule clears Resume when the agent had to
			// start a new session.
			Resume: false,
		}
		blocks := backend.buildPromptBlocks(req)
		require.Len(t, blocks, 1)
		assert.Equal(t, ctxText+"hello", blocks[0].Text.Text)
	})

	t.Run("ordinary fork context is always prepended", func(t *testing.T) {
		req := ChatRequest{Prompt: "hello", ForkContext: ctxText, Resume: true}
		blocks := backend.buildPromptBlocks(req)
		require.Len(t, blocks, 1)
		assert.Equal(t, ctxText+"hello", blocks[0].Text.Text)
	})
}
