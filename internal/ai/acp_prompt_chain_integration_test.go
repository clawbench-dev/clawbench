//go:build integration

package ai

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

// TestAntigravityMidTurnE2E drives the production connection against a real,
// signed-in agy: a message sent while a command runs must join that turn, and
// the turn must last until the model has answered both.
//
//	go test -tags integration -v -run TestAntigravityMidTurnE2E -timeout 300s ./internal/ai/
func TestAntigravityMidTurnE2E(t *testing.T) {
	if _, err := exec.LookPath("agy"); err != nil {
		t.Skip("agy CLI not installed")
	}
	agent := &model.Agent{
		ID: "antigravity-midturn-e2e-test", Name: "Antigravity mid-turn E2E",
		Backend: "antigravity", Transport: "acp-stdio", AcpCommand: "agy acp",
	}
	env := setupACPTestEnvForAgent(t, agent)
	backend, err := NewACPBackend(agent)
	require.NoError(t, err)

	SetAutoApproveGetter(func(string) bool { return true })
	t.Cleanup(func() { SetAutoApproveGetter(func(string) bool { return false }) })
	sessionID := acpSessionID()
	// Created before the closeConn cleanup so it is removed AFTER agy has exited:
	// Windows refuses to delete a running process's working directory.
	workDir := t.TempDir()
	t.Cleanup(func() { env.closeConn(t, sessionID) })
	ctx, cancel := contextWithTimeout(t, 240*time.Second)
	defer cancel()

	command := "ping -c 9 127.0.0.1"
	if runtime.GOOS == "windows" {
		command = "ping -n 9 127.0.0.1"
	}
	ch, err := backend.ExecuteStream(ctx, ChatRequest{
		Prompt:    "Run the shell command `" + command + "` in the foreground and wait for it. Then reply with one short sentence.",
		SessionID: sessionID,
		WorkDir:   workDir,
	})
	require.NoError(t, err)

	const marker = "PINEAPPLE"
	var reply strings.Builder
	var steered chan steerOutcome
	var meta *Metadata
	for ev := range ch {
		switch ev.Type {
		case "tool_use":
			if steered == nil {
				steered = make(chan steerOutcome, 1)
				go func() {
					joined, steerErr := GetACPConnManager().GetConn(sessionID).
						SteerPrompt(ctx, "Additional requirement: end your final sentence with the word "+marker+".")
					steered <- steerOutcome{joined, steerErr}
				}()
			}
		case "content":
			reply.WriteString(ev.Content)
		case "metadata":
			meta = ev.Meta
		case "error", "warning":
			t.Errorf("unexpected %s: %s %s", ev.Type, ev.Error, ev.Content)
		}
	}
	require.NotNil(t, steered, "the model ran no tool, so nothing could be injected")
	assert.Equal(t, steerOutcome{joined: true}, recvWithin(t, steered, "the steer"))
	assert.Contains(t, reply.String(), marker, "the reply after the hand-over must stay in this turn")
	require.NotNil(t, meta)
	t.Logf("reply=%q input=%d output=%d total=%d", reply.String(), meta.InputTokens, meta.OutputTokens, meta.TotalTokens)
}
