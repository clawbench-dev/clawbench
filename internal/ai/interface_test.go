package ai

import (
	"encoding/json"
	"strings"
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
)

func TestShouldInjectSystemPrompt(t *testing.T) {
	tests := []struct {
		name              string
		systemPrompt      string
		resume            bool
		compacted         bool
		assistantMsgCount int
		promptInterval    int
		expected          bool
	}{
		{
			name:         "empty system prompt",
			systemPrompt: "",
			resume:       false,
			expected:     false,
		},
		{
			name:         "new session with system prompt",
			systemPrompt: "you are helpful",
			resume:       false,
			expected:     true,
		},
		{
			name:              "resume at interval boundary",
			systemPrompt:      "you are helpful",
			resume:            true,
			assistantMsgCount: 10,
			promptInterval:    10,
			expected:          true,
		},
		{
			name:              "resume not at interval boundary",
			systemPrompt:      "you are helpful",
			resume:            true,
			assistantMsgCount: 5,
			promptInterval:    10,
			expected:          false,
		},
		{
			name:              "resume with zero interval",
			systemPrompt:      "you are helpful",
			resume:            true,
			assistantMsgCount: 10,
			promptInterval:    0,
			expected:          false,
		},
		{
			name:              "resume with zero assistant count",
			systemPrompt:      "you are helpful",
			resume:            true,
			assistantMsgCount: 0,
			promptInterval:    10,
			expected:          false,
		},
		{
			// The whole point of the feature: the default interval is 0 (never
			// re-inject), but a compacted session must still get the prompt back.
			name:              "compacted overrides the disabled interval",
			systemPrompt:      "you are helpful",
			resume:            true,
			compacted:         true,
			assistantMsgCount: 7,
			promptInterval:    0,
			expected:          true,
		},
		{
			name:              "compacted overrides a non-boundary turn",
			systemPrompt:      "you are helpful",
			resume:            true,
			compacted:         true,
			assistantMsgCount: 5,
			promptInterval:    10,
			expected:          true,
		},
		{
			name:         "compacted without a system prompt injects nothing",
			systemPrompt: "",
			resume:       true,
			compacted:    true,
			expected:     false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			original := model.ChatSystemPromptInterval
			if tt.promptInterval > 0 || tt.resume {
				model.ChatSystemPromptInterval = tt.promptInterval
			}
			defer func() { model.ChatSystemPromptInterval = original }()

			req := ChatRequest{
				SystemPrompt:          tt.systemPrompt,
				Resume:                tt.resume,
				Compacted:             tt.compacted,
				AssistantMessageCount: tt.assistantMsgCount,
			}
			assert.Equal(t, tt.expected, req.ShouldInjectSystemPrompt())
		})
	}
}

// TestShouldInjectSystemPrompt_BuiltinAgentAlwaysInjects pins the in-process
// agent's rule: it has no agent-side session that could already hold the system
// prompt, so every turn re-sends it — even on a resumed session, where the ACP
// rule would say "don't".
//
// Two things depend on it. The identity section stays in the system prompt
// (moving it into the user message on every resumed turn duplicated it and
// changed the cached prefix), and the prompt the provider caches is the same
// text on every turn of the conversation.
func TestShouldInjectSystemPrompt_BuiltinAgentAlwaysInjects(t *testing.T) {
	origAgents := model.Agents
	model.Agents = map[string]*model.Agent{
		"builtin-a": {ID: "builtin-a", Backend: "builtin", BuiltinBackend: true},
		"acp-a":     {ID: "acp-a", Backend: "codebuddy", AcpCommand: "x acp"},
	}
	t.Cleanup(func() { model.Agents = origAgents })

	original := model.ChatSystemPromptInterval
	model.ChatSystemPromptInterval = 0
	defer func() { model.ChatSystemPromptInterval = original }()

	resumed := ChatRequest{
		SystemPrompt:          "you are helpful",
		AgentID:               "builtin-a",
		Resume:                true,
		AssistantMessageCount: 7,
	}
	assert.True(t, resumed.ShouldInjectSystemPrompt(),
		"the built-in agent re-sends its system prompt on every turn")

	// The same request for an ACP agent keeps the old rule.
	acp := resumed
	acp.AgentID = "acp-a"
	assert.False(t, acp.ShouldInjectSystemPrompt(),
		"an ACP agent's resumed turn must not re-send the system prompt")

	// An unknown agent (deleted) falls back to the ACP rule rather than
	// assuming anything about a session it cannot see.
	unknown := resumed
	unknown.AgentID = "gone"
	assert.False(t, unknown.ShouldInjectSystemPrompt())

	// The BuiltinBackend field BuildChatRequest sets is authoritative on its
	// own: a request that carries it keeps the built-in rule even when the
	// agent row cannot be resolved (a session whose agent was just deleted, or
	// a request built before the registry was reloaded). One answer, not two
	// lookups that can disagree.
	flagged := ChatRequest{
		SystemPrompt:          "you are helpful",
		AgentID:               "gone",
		Resume:                true,
		AssistantMessageCount: 7,
		BuiltinBackend:        true,
	}
	assert.True(t, flagged.ShouldInjectSystemPrompt(),
		"the built-in flag set at build time must not depend on a later lookup")
}

// TestQueueEventDataMessageIDJSON guards the queue_drain / queue_inject payload
// shape: camelCase keys, and no content fields. The message's text and files
// travel in its own user_message event (it is a real chat_history row by then),
// so re-adding them here would let a client render a second bubble for the
// same message.
func TestQueueEventDataMessageIDJSON(t *testing.T) {
	data := QueueEventData{SessionID: "s1", QueueID: "pending-abc", MessageID: 42}
	b, err := json.Marshal(data)
	assert.NoError(t, err)
	assert.Contains(t, string(b), `"messageId":42`)
	assert.Contains(t, string(b), `"queueId":"pending-abc"`)
	assert.NotContains(t, string(b), `"MessageID"`)

	var decoded QueueEventData
	assert.NoError(t, json.Unmarshal(b, &decoded))
	assert.Equal(t, int64(42), decoded.MessageID)
	assert.Equal(t, "pending-abc", decoded.QueueID)

	// Structural guard: content must NOT be carried by these events.
	obj := map[string]any{}
	assert.NoError(t, json.Unmarshal(b, &obj))
	for _, banned := range []string{"text", "files", "filePaths", "queue"} {
		if _, ok := obj[banned]; ok {
			t.Fatalf("queue event must not carry %q — the message's own user_message event owns it", banned)
		}
	}
}

// TestQueueAddedDataJSON guards the queue_added payload: a queued message has no
// chat_history row yet, so it has no messageId — only the identity/content the
// queue panel needs.
func TestQueueAddedDataJSON(t *testing.T) {
	data := QueueAddedData{QueueID: "pending-abc", Text: "hello", SenderClientID: "c1"}
	b, err := json.Marshal(data)
	assert.NoError(t, err)
	assert.Contains(t, string(b), `"queueId":"pending-abc"`)
	assert.Contains(t, string(b), `"text":"hello"`)
	assert.Contains(t, string(b), `"senderClientId":"c1"`)
	assert.NotContains(t, string(b), "messageId")
}

func TestTruncateToolOutput(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "short output unchanged",
			input:    "hello world",
			expected: "hello world",
		},
		{
			name:     "exactly at limit",
			input:    strings.Repeat("a", maxToolOutputBytes),
			expected: strings.Repeat("a", maxToolOutputBytes),
		},
		{
			name:     "one over limit is truncated",
			input:    strings.Repeat("a", maxToolOutputBytes+1),
			expected: strings.Repeat("a", maxToolOutputBytes) + "\n[truncated: original 51201 bytes]",
		},
		{
			name:     "large output truncated",
			input:    strings.Repeat("x", maxToolOutputBytes*2),
			expected: strings.Repeat("x", maxToolOutputBytes) + "\n[truncated: original 102400 bytes]",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := truncateToolOutput(tt.input)
			assert.Equal(t, tt.expected, result)
		})
	}
}
