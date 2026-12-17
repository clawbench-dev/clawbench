package ai

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"sync"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

// handshakeWire is a scripted ACP peer that records every JSON-RPC request the
// SDK connection sends and answers initialize + session methods.
type handshakeWire struct {
	mu       sync.Mutex
	seen     []map[string]any
	client   *acp.ClientSideConnection
	agentOut *io.PipeWriter
}

// mcpFourPathsAgentID is the agent the wire tests register in model.Agents.
const mcpFourPathsAgentID = "acp-mcp-four-paths"

func newHandshakeWire(t *testing.T) (*ACPConn, *handshakeWire) {
	agentID := mcpFourPathsAgentID
	t.Helper()
	clientToAgentR, clientToAgentW := io.Pipe()
	agentToClientR, agentToClientW := io.Pipe()
	t.Cleanup(func() {
		_ = clientToAgentW.Close()
		_ = agentToClientW.Close()
	})

	w := &handshakeWire{agentOut: agentToClientW}
	go func() {
		sc := bufio.NewScanner(clientToAgentR)
		for sc.Scan() {
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if json.Unmarshal(sc.Bytes(), &req) != nil || len(req.ID) == 0 {
				continue
			}
			var full map[string]any
			_ = json.Unmarshal(sc.Bytes(), &full)
			w.mu.Lock()
			w.seen = append(w.seen, full)
			w.mu.Unlock()

			var result any
			switch req.Method {
			case "initialize":
				result = map[string]any{
					"protocolVersion": 1,
					"agentCapabilities": map[string]any{
						"loadSession": true,
					},
				}
			case "session/new":
				result = map[string]any{"sessionId": "new-sid"}
			case "session/load":
				result = map[string]any{}
			case "session/resume":
				result = map[string]any{}
			case "session/fork":
				result = map[string]any{"sessionId": "fork-sid"}
			case "session/delete":
				result = map[string]any{}
			default:
				result = map[string]any{}
			}
			resp, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
			_, _ = w.agentOut.Write(append(resp, '\n'))
		}
	}()

	agent := &model.Agent{ID: agentID, Backend: "qwen"}
	conn := newACPConn(agent, "cb-"+agentID)
	acpConn := acp.NewClientSideConnection(NewClawBenchACPClient(), clientToAgentW, agentToClientR)
	conn.mu.Lock()
	conn.conn = acpConn
	conn.alive = true
	conn.mu.Unlock()
	w.client = acpConn
	return conn, w
}

// requests returns the recorded requests whose method equals m.
func (w *handshakeWire) requests(m string) []map[string]any {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []map[string]any
	for _, r := range w.seen {
		if r["method"] == m {
			out = append(out, r)
		}
	}
	return out
}

// mcpServersPresent reports whether the recorded request carries a non-empty
// mcpServers array naming the configured server ("probe"). Checking the name
// makes the mutation fail when a path drops the field: an empty [] would
// still satisfy Validate() but inject nothing.
func mcpServersPresent(req map[string]any) bool {
	params, _ := req["params"].(map[string]any)
	if params == nil {
		return false
	}
	servers, ok := params["mcpServers"].([]any)
	if !ok || len(servers) == 0 {
		return false
	}
	first, _ := servers[0].(map[string]any)
	return first["name"] == "probe"
}

func TestMCPServersInjectedOnAllFourSessionPaths(t *testing.T) {
	agentID := mcpFourPathsAgentID
	origDataDir := model.DataDir
	model.DataDir = t.TempDir()
	t.Cleanup(func() {
		model.DataDir = origDataDir
		model.PublishMCPSnapshot(model.MCPConfig{})
	})
	if model.Agents == nil {
		model.Agents = map[string]*model.Agent{}
	}
	orig := model.Agents[agentID]
	model.Agents[agentID] = &model.Agent{
		ID: agentID, Backend: "qwen",
		MCPServers: model.MCPServerPolicy{Mode: model.MCPPolicyAll},
	}
	t.Cleanup(func() {
		if orig != nil {
			model.Agents[agentID] = orig
		} else {
			delete(model.Agents, agentID)
		}
	})
	model.PublishMCPSnapshot(model.MCPConfig{Servers: []model.MCPServer{
		{Name: "probe", Transport: model.MCPTransportStdio, Command: "echo"},
	}})

	// 1) session/new
	conn, w := newHandshakeWire(t)
	conn.mu.Lock()
	_, err := conn.createSessionLocked(context.Background(), "/tmp", connConfigVersions{})
	conn.mu.Unlock()
	require.NoError(t, err)
	newReqs := w.requests("session/new")
	require.Len(t, newReqs, 1)
	assert.True(t, mcpServersPresent(newReqs[0]), "session/new must carry mcpServers")

	// 2) session/load via recoverViaLoadSession
	conn, w = newHandshakeWire(t)
	_, err = conn.recoverViaLoadSession(context.Background(), "/tmp", "load-sid", true)
	require.NoError(t, err)
	loadReqs := w.requests("session/load")
	require.Len(t, loadReqs, 1)
	assert.True(t, mcpServersPresent(loadReqs[0]), "session/load (recovery) must carry mcpServers")

	// 3) session/resume via recoverViaResumeSession
	conn, w = newHandshakeWire(t)
	err = conn.recoverViaResumeSession(context.Background(), "/tmp", "resume-sid", cachedConfigSnapshot{})
	require.NoError(t, err)
	resumeReqs := w.requests("session/resume")
	require.Len(t, resumeReqs, 1)
	assert.True(t, mcpServersPresent(resumeReqs[0]), "session/resume must carry mcpServers")

	// 4) SyncLoadSession
	conn, w = newHandshakeWire(t)
	err = conn.SyncLoadSession(context.Background(), "/tmp", "sync-sid")
	require.NoError(t, err)
	syncReqs := w.requests("session/load")
	require.Len(t, syncReqs, 1)
	assert.True(t, mcpServersPresent(syncReqs[0]), "SyncLoadSession must carry mcpServers")
}
