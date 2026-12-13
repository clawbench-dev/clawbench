package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"clawbench/internal/model"
)

// ForkSessionFrom forks an existing ACP session and returns the new ACP session
// id. The caller stores that id as the forked ClawBench session's
// external_session_id, so its first turn resumes the fork instead of replaying
// the history as text.
//
// The source connection may have been reaped: GetOrCreateConn respawns it and
// resumes the source session first, which is why this can take a few seconds.
// The caller should pass a context with its own deadline.
func ForkSessionFrom(ctx context.Context, agent *model.Agent, sourceClawbenchSID, cwd string) (string, error) {
	if agent == nil {
		return "", errors.New("fork: nil agent")
	}
	if sourceClawbenchSID == "" {
		return "", errors.New("fork: empty source session")
	}
	conn, _, err := GetACPConnManager().GetOrCreateConn(ctx, agent, sourceClawbenchSID, cwd)
	if err != nil {
		return "", err
	}
	// GetOrCreateConn creates a NEW agent-side session when the stored one can
	// no longer be recovered. Forking that would silently fork an empty session,
	// so verify we are attached to the session the caller meant.
	if want := getExternalSessionID(sourceClawbenchSID); want != "" && conn.AcpSID() != want {
		return "", fmt.Errorf("fork: source session was not recovered (want %s, got %s)", want, conn.AcpSID())
	}
	return conn.ForkSession(ctx, cwd)
}

// ForkSession creates a fork of the connection's current ACP session and returns
// the new session id. The connection keeps its own session; only the returned
// id refers to the fork.
//
// MCP servers are passed explicitly: session/fork is the FIFTH path that
// establishes a session (after new / load / resume / SyncLoadSession), and a
// fork that omits them would silently lose every MCP tool.
func (c *ACPConn) ForkSession(ctx context.Context, cwd string) (string, error) {
	c.mu.Lock()
	parent := c.acpSID
	alive := c.alive && c.isAliveLocked()
	c.mu.Unlock()

	if parent == "" || !alive {
		return "", errRawConnClosed
	}
	if cwd == "" {
		cwd = c.probeCwd()
	}

	raw, err := c.CallRaw(ctx, "session/fork", map[string]any{
		"sessionId":  parent,
		"cwd":        cwd,
		"mcpServers": c.mcpServersForSession(),
	})
	if err != nil {
		return "", err
	}

	var resp struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return "", fmt.Errorf("fork: decode response: %w", err)
	}
	if resp.SessionID == "" {
		return "", errors.New("fork: agent returned no session id")
	}
	return resp.SessionID, nil
}
