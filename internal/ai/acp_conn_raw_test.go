package ai

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

// rawRPCPeer wires a real ClientSideConnection to a scripted ACP peer that
// answers each request with reply(req). Returning "" leaves the request
// unanswered (for cancellation tests).
func rawRPCPeer(t *testing.T, reply func(req map[string]json.RawMessage) string) *acp.ClientSideConnection {
	t.Helper()
	return rawRPCPeerWithOut(t, reply)
}

func rawRPCPeerWithOut(t *testing.T, reply func(req map[string]json.RawMessage) string) *acp.ClientSideConnection {
	t.Helper()
	clientToAgentR, clientToAgentW := io.Pipe()
	agentToClientR, agentToClientW := io.Pipe()
	t.Cleanup(func() {
		_ = clientToAgentW.Close()
		_ = agentToClientW.Close()
	})

	conn := acp.NewClientSideConnection(NewClawBenchACPClient(), clientToAgentW, agentToClientR)
	go func() {
		sc := bufio.NewScanner(clientToAgentR)
		for sc.Scan() {
			var req map[string]json.RawMessage
			if json.Unmarshal(sc.Bytes(), &req) != nil {
				continue
			}
			var initMethod string
			_ = json.Unmarshal(req["method"], &initMethod)
			if initMethod == "initialize" {
				_, _ = fmt.Fprintf(agentToClientW, `{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{}}}`+"\n", req["id"])
				continue
			}
			out := reply(req)
			if out == "" {
				continue
			}
			_, _ = io.WriteString(agentToClientW, out+"\n")
		}
	}()
	return conn
}

func echoMethod(id, method string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"method":%q}}`, id, method)
}

// echoRPC answers every request with the method it carried, so the test can
// assert the mux routed the response back to the right caller.
func echoRPC(req map[string]json.RawMessage) string {
	var method string
	_ = json.Unmarshal(req["method"], &method)
	switch method {
	case "session/steer", "session/set_model":
		return echoMethod(string(req["id"]), method)
	case "_session/steering":
		return fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"outcome":"injected"}}`, req["id"])
	default:
		return fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"no such method: %s"}}`, req["id"], method)
	}
}

// liveACPConnWithPeer builds an ACPConn whose SDK connection talks to the
// scripted peer, marked alive exactly as a spawned process would be.
func liveACPConnWithPeer(t *testing.T, peer *acp.ClientSideConnection) *ACPConn {
	t.Helper()
	conn := newACPConn(&model.Agent{ID: "raw-rpc-test", Backend: "codebuddy"}, "raw-rpc-test")
	client := NewClawBenchACPClient()
	client.connRef = conn
	conn.mu.Lock()
	conn.conn = peer
	conn.client = client
	conn.rawRPC = newACPRawRPC(peer)
	conn.alive = true
	conn.acpSID = "sid-raw"
	conn.mu.Unlock()
	t.Cleanup(func() {
		conn.mu.Lock()
		conn.alive = false
		conn.conn = nil
		conn.rawRPC = nil
		conn.mu.Unlock()
	})
	return conn
}

func TestACPConn_CallRaw_RoutesResponse(t *testing.T) {
	conn := liveACPConnWithPeer(t, rawRPCPeer(t, echoRPC))

	raw, err := conn.CallRaw(context.Background(), "session/steer", map[string]any{"sessionId": "sid-raw"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"method":"session/steer"}`, string(raw))
}

func TestACPConn_CallRaw_JSONRPCErrorShape(t *testing.T) {
	conn := liveACPConnWithPeer(t, rawRPCPeer(t, func(req map[string]json.RawMessage) string {
		return fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"bad model","data":{"details":"not connected"}}}`, req["id"])
	}))

	_, err := conn.CallRaw(context.Background(), "session/set_model", map[string]any{})
	require.Error(t, err)
	var rpcErr *RawRPCError
	require.ErrorAs(t, err, &rpcErr)
	assert.Equal(t, -32602, rpcErr.Code)
	assert.Equal(t, "bad model", rpcErr.Message)
}

func TestACPConn_CallRaw_DeadConnection(t *testing.T) {
	t.Run("nil_rpc_without_peer", func(t *testing.T) {
		conn := newACPConn(&model.Agent{ID: "dead", Backend: "codebuddy"}, "dead")
		_, err := conn.CallRaw(context.Background(), "session/steer", nil)
		assert.ErrorIs(t, err, errRawConnClosed)
	})

	t.Run("alive_flag_false", func(t *testing.T) {
		conn := liveACPConnWithPeer(t, rawRPCPeer(t, echoRPC))
		conn.mu.Lock()
		conn.alive = false
		conn.mu.Unlock()
		_, err := conn.CallRaw(context.Background(), "session/steer", nil)
		assert.ErrorIs(t, err, errRawConnClosed)
	})

	t.Run("peer_pipe_closed", func(t *testing.T) {
		clientToAgentR, clientToAgentW := io.Pipe()
		agentToClientR, agentToClientW := io.Pipe()
		t.Cleanup(func() { _ = clientToAgentR.Close() })
		conn := newACPConn(&model.Agent{ID: "dead2", Backend: "codebuddy"}, "dead2")
		peer := acp.NewClientSideConnection(NewClawBenchACPClient(), clientToAgentW, agentToClientR)
		conn.mu.Lock()
		conn.conn = peer
		conn.rawRPC = newACPRawRPC(peer)
		conn.alive = true
		conn.mu.Unlock()
		// Peer goes away: its read end closes, Done() fires.
		_ = agentToClientW.Close()
		select {
		case <-peer.Done():
		case <-time.After(2 * time.Second):
			t.Fatal("Done() did not fire after peer closed")
		}
		_, err := conn.CallRaw(context.Background(), "session/steer", nil)
		assert.ErrorIs(t, err, errRawConnClosed)
	})
}

func TestACPConn_CallRaw_ContextCancel(t *testing.T) {
	conn := liveACPConnWithPeer(t, rawRPCPeer(t, func(map[string]json.RawMessage) string { return "" }))
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		// Intentional: the cancel must land while CallRaw is blocked (stimulus).
		time.Sleep(10 * time.Millisecond)
		cancel()
	}()
	_, err := conn.CallRaw(ctx, "session/steer", map[string]any{})
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
	var rpcErr *RawRPCError
	assert.NotErrorAs(t, err, &rpcErr, "a cancelled call is not a JSON-RPC answer")
}

func TestACPConn_CallExtension_RoutesResponse(t *testing.T) {
	conn := liveACPConnWithPeer(t, rawRPCPeer(t, echoRPC))

	raw, err := conn.CallExtension(context.Background(), "_session/steering", map[string]any{"sessionId": "sid-raw"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"outcome":"injected"}`, string(raw))
}

func TestACPConn_CallExtension_RejectsNonExtensionName(t *testing.T) {
	conn := liveACPConnWithPeer(t, rawRPCPeer(t, echoRPC))

	// The SDK's CallExtension insists on the "_" prefix; the adapter must let
	// that rejection surface rather than silently sending the method.
	_, err := conn.CallExtension(context.Background(), "session/steer", map[string]any{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must start with '_'")
}

func TestACPConn_CallExtension_DeadConnection(t *testing.T) {
	conn := newACPConn(&model.Agent{ID: "dead-ext", Backend: "codebuddy"}, "dead-ext")
	_, err := conn.CallExtension(context.Background(), "_session/steering", nil)
	assert.ErrorIs(t, err, errRawConnClosed)
}

func TestACPConn_CallExtension_ContextCancel(t *testing.T) {
	conn := liveACPConnWithPeer(t, rawRPCPeer(t, func(map[string]json.RawMessage) string { return "" }))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := conn.CallExtension(ctx, "_session/steering", map[string]any{})
	require.Error(t, err)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestACPConn_PromptInFlight(t *testing.T) {
	conn := newACPConn(&model.Agent{ID: "inflight", Backend: "codebuddy"}, "inflight")
	assert.False(t, conn.PromptInFlight(), "a fresh connection has no prompt running")

	_, cancel := context.WithCancel(context.Background())
	conn.mu.Lock()
	conn.promptCancel = cancel
	conn.mu.Unlock()
	assert.True(t, conn.PromptInFlight(), "a prompt with a live cancel func is in flight")

	conn.mu.Lock()
	conn.promptCancel = nil
	conn.mu.Unlock()
	assert.False(t, conn.PromptInFlight(), "clearing promptCancel ends the turn")
	cancel()
}

// TestACPConn_PromptInFlight_DuringPrompt drives a real Prompt that blocks on
// the peer and asserts PromptInFlight flips true while it runs and false once
// it returns — the signal mid-turn steering relies on.
func TestACPConn_PromptInFlight_DuringPrompt(t *testing.T) {
	promptSeen := make(chan struct{})
	release := make(chan struct{})
	reply := func(req map[string]json.RawMessage) string {
		var method string
		_ = json.Unmarshal(req["method"], &method)
		if method == "session/prompt" {
			close(promptSeen)
			<-release
			// stopReason "refusal"/"cancelled" avoids the zero-output end_turn
			// no-run detector; this test is only about the in-flight flag.
			return fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"refusal"}}`, req["id"])
		}
		return ""
	}
	peer := rawRPCPeerWithOut(t, reply)
	conn := liveACPConnWithPeer(t, peer)
	// Mirror what spawnLocked does: negotiate capabilities so the client
	// routes session/update frames on the typed path.
	if _, err := peer.Initialize(context.Background(), acp.InitializeRequest{ProtocolVersion: 1, ClientCapabilities: acp.ClientCapabilities{}}); err != nil {
		t.Fatalf("initialize: %v", err)
	}

	ch := make(chan StreamEvent, 8)
	done := make(chan error, 1)
	go func() {
		done <- conn.Prompt(context.Background(), []acp.ContentBlock{acp.TextBlock("hi")}, ch, ChatRequest{})
	}()
	<-promptSeen
	assert.True(t, conn.PromptInFlight(), "a running prompt must report in-flight")
	close(release)
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("Prompt did not return after the peer answered")
	}
	assert.False(t, conn.PromptInFlight(), "an ended prompt must report not in flight")
}
