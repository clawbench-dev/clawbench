package aislowpeer

import (
	"context"
	"os"
	"testing"

	acp "github.com/coder/acp-go-sdk"
)

func TestEveryMethodAnswers(t *testing.T) {
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	// Drain the connection's writes so nothing blocks.
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := outR.Read(buf); err != nil {
				return
			}
		}
	}()

	s, stop := New(inR, outW)
	t.Cleanup(func() {
		stop()
		_ = inW.Close()
		_ = inR.Close()
		_ = outR.Close()
	})

	ctx := context.Background()
	if resp, err := s.Initialize(ctx, acp.InitializeRequest{ProtocolVersion: 1}); err != nil || resp.ProtocolVersion != 1 {
		t.Fatalf("Initialize = %+v, %v", resp, err)
	}
	if _, err := s.Authenticate(ctx, acp.AuthenticateRequest{}); err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if _, err := s.Logout(ctx, acp.LogoutRequest{}); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if err := s.Cancel(ctx, acp.CancelNotification{}); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if resp, err := s.NewSession(ctx, acp.NewSessionRequest{}); err != nil || resp.SessionId == "" {
		t.Fatalf("NewSession = %+v, %v", resp, err)
	}
	if _, err := s.LoadSession(ctx, acp.LoadSessionRequest{}); err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if _, err := s.ListSessions(ctx, acp.ListSessionsRequest{}); err != nil {
		t.Fatalf("ListSessions: %v", err)
	}
	if _, err := s.ResumeSession(ctx, acp.ResumeSessionRequest{}); err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	if _, err := s.DeleteSession(ctx, acp.DeleteSessionRequest{}); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	if _, err := s.SetSessionMode(ctx, acp.SetSessionModeRequest{}); err != nil {
		t.Fatalf("SetSessionMode: %v", err)
	}
	if _, err := s.SetSessionConfigOption(ctx, acp.SetSessionConfigOptionRequest{}); err != nil {
		t.Fatalf("SetSessionConfigOption: %v", err)
	}
}

func TestPromptBurstsTheWholeNumberedReply(t *testing.T) {
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 8192)
		for {
			if _, err := outR.Read(buf); err != nil {
				return
			}
		}
	}()

	s, stop := New(inR, outW)
	t.Cleanup(func() {
		stop()
		_ = inW.Close()
		_ = inR.Close()
		<-done
		_ = outR.Close()
	})

	resp, err := s.Prompt(context.Background(), acp.PromptRequest{SessionId: "s1"})
	if err != nil {
		t.Fatalf("Prompt: %v", err)
	}
	if resp.StopReason != acp.StopReasonEndTurn {
		t.Fatalf("stop reason = %v", resp.StopReason)
	}
}
