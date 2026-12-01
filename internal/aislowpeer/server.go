// Package aislowpeer is a test-only ACP agent that floods a numbered reply.
//
// The burst is the point: hundreds of separate one-line chunks with no pause,
// faster than the client can consume them, so any event the producer treats as
// droppable really is dropped. The reply is a numbered list so a test can
// assert that NOT ONE item is missing from what the consumer received — the
// production symptom was "a few list items are gone from the reply".
package aislowpeer

import (
	"context"
	"fmt"
	"os"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

// Items is how many numbered lines the reply has.
const Items = 2000

// Server is an acp.Agent whose Prompt bursts a numbered reply.
type Server struct {
	acp.Agent // embedded; the methods below are the ones the backend calls
	conn      *acp.AgentSideConnection
}

// New serves an ACP agent on the given pipes (writes to out, reads from in).
// It returns once the connection is wired; the returned server is what the
// backend talks to. A second value is a stop function for the writer.
func New(in *os.File, out *os.File) (*Server, func()) {
	s := &Server{}
	// The agent connection dispatches INTO s, so it must exist before s.conn is
	// assigned: the first call it can receive is Initialize, which happens after
	// the assignment below has completed (the client is only started by the
	// backend after it spawned this process).
	// The connection owns stdin from here on: reading it anywhere else would
	// steal protocol frames (that is what made an earlier version of this peer
	// never answer Initialize).
	s.conn = acp.NewAgentSideConnection(s, out, in)
	return s, func() { _ = out.Close() }
}

func (s *Server) Initialize(ctx context.Context, p acp.InitializeRequest) (acp.InitializeResponse, error) {
	return acp.InitializeResponse{ProtocolVersion: p.ProtocolVersion}, nil
}

func (s *Server) Authenticate(context.Context, acp.AuthenticateRequest) (acp.AuthenticateResponse, error) {
	return acp.AuthenticateResponse{}, nil
}

func (s *Server) Logout(context.Context, acp.LogoutRequest) (acp.LogoutResponse, error) {
	return acp.LogoutResponse{}, nil
}

func (s *Server) Cancel(context.Context, acp.CancelNotification) error { return nil }

func (s *Server) NewSession(ctx context.Context, p acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	return acp.NewSessionResponse{SessionId: "slowpeer-session"}, nil
}

func (s *Server) LoadSession(ctx context.Context, p acp.LoadSessionRequest) (acp.LoadSessionResponse, error) {
	return acp.LoadSessionResponse{}, nil
}

func (s *Server) ListSessions(context.Context, acp.ListSessionsRequest) (acp.ListSessionsResponse, error) {
	return acp.ListSessionsResponse{}, nil
}

func (s *Server) ResumeSession(context.Context, acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
	return acp.ResumeSessionResponse{}, nil
}

func (s *Server) DeleteSession(context.Context, acp.DeleteSessionRequest) (acp.DeleteSessionResponse, error) {
	return acp.DeleteSessionResponse{}, nil
}

func (s *Server) SetSessionMode(context.Context, acp.SetSessionModeRequest) (acp.SetSessionModeResponse, error) {
	return acp.SetSessionModeResponse{}, nil
}

func (s *Server) SetSessionConfigOption(ctx context.Context, p acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
	// Echo an empty config so the client's state refresh does not fail.
	return acp.SetSessionConfigOptionResponse{}, nil
}

// Prompt bursts the numbered reply, one line per chunk.
func (s *Server) Prompt(ctx context.Context, p acp.PromptRequest) (acp.PromptResponse, error) {
	for i := 1; i <= Items; i++ {
		if err := s.conn.SessionUpdate(ctx, acp.SessionNotification{
			SessionId: p.SessionId,
			Update:    acp.UpdateAgentMessageText(fmt.Sprintf("%d. item %d\n", i, i)),
		}); err != nil {
			return acp.PromptResponse{}, err
		}
	}
	// Give the client a moment to pull what it can before the turn ends.
	time.Sleep(50 * time.Millisecond)
	return acp.PromptResponse{StopReason: acp.StopReasonEndTurn}, nil
}
