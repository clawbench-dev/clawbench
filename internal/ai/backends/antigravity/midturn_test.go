package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/ai"
	"clawbench/internal/ai/backends"
)

// plainTransport cannot hand a prompt over.
type plainTransport struct {
	sessionID string
	inFlight  bool
}

func (*plainTransport) CallRaw(context.Context, string, any) (json.RawMessage, error) {
	return nil, errors.New("agy has no private steering method")
}

func (*plainTransport) CallExtension(context.Context, string, any) (json.RawMessage, error) {
	return nil, errors.New("agy has no steering extension")
}
func (p *plainTransport) AcpSessionID() string { return p.sessionID }
func (p *plainTransport) PromptInFlight() bool { return p.inFlight }

type steerTransport struct {
	plainTransport
	joined bool
	err    error
	sent   []string
}

func (s *steerTransport) SteerPrompt(_ context.Context, text string) (bool, error) {
	s.sent = append(s.sent, text)
	return s.joined, s.err
}

func TestMidTurnPolicy(t *testing.T) {
	running := plainTransport{sessionID: "acp-sess", inFlight: true}
	refusal := errors.New("refused")
	cases := []struct {
		name      string
		transport *steerTransport
		want      ai.MidTurnInjectResult
		wantErr   error
		wantSent  bool
	}{
		{"joins", &steerTransport{plainTransport: running, joined: true}, ai.MidTurnInjectResult{Injected: true}, nil, true},
		{"turn just ended", &steerTransport{plainTransport: running}, ai.MidTurnInjectResult{Reason: "idle"}, nil, true},
		{"refused by agy", &steerTransport{plainTransport: running, err: refusal}, ai.MidTurnInjectResult{Reason: "error"}, refusal, true},
		{"no turn running", &steerTransport{plainTransport: plainTransport{sessionID: "acp-sess"}}, ai.MidTurnInjectResult{Reason: "idle"}, nil, false},
		{"no session", &steerTransport{plainTransport: plainTransport{inFlight: true}}, ai.MidTurnInjectResult{Reason: "idle"}, nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := midTurn.Inject(context.Background(), c.transport, ai.MidTurnInjectRequest{Content: "full text"})
			require.ErrorIs(t, err, c.wantErr)
			assert.Equal(t, c.want, got)
			if c.wantSent {
				assert.Equal(t, []string{"full text"}, c.transport.sent)
			} else {
				assert.Empty(t, c.transport.sent)
			}
		})
	}
}

func TestMidTurnPolicy_TransportWithoutHandover(t *testing.T) {
	got, err := midTurn.Inject(context.Background(),
		&plainTransport{sessionID: "acp-sess", inFlight: true}, ai.MidTurnInjectRequest{Content: "x"})
	require.NoError(t, err)
	assert.Equal(t, ai.MidTurnInjectResult{Reason: "unsupported"}, got)
}

func TestMidTurnPolicy_RegisteredAsMergeOnly(t *testing.T) {
	caps, ok := backends.Capabilities("antigravity")
	require.True(t, ok)
	assert.True(t, caps.SupportsMidTurn)
	assert.False(t, caps.MidTurnSplitsReply, "agy echoes no insertion point")
}
