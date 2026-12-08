package service_test

import (
	"fmt"
	"strings"
	"testing"

	"clawbench/internal/service"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestForkSession_ReplayedToolPayloadsStayInFull pins what a fork must NOT do to
// the copied conversation: cut the tool results it replays.
//
// The forked session runs on the built-in agent, whose context IS this history.
// A "fork" copies the SOURCE conversation, and those turns may hold several
// tool rounds with large outputs; the engine's compaction is what bounds them
// once replayed, because the model's window is known. Trimming payloads while
// copying (so the fork's first turn fits) would give the agent a shorter
// conversation than the user forked FROM — the "it already forgot what it just
// read" failure the budgeted history path exists to avoid.
func TestForkSession_ReplayedToolPayloadsStayInFull(t *testing.T) {
	setupDB(t)

	sessID := helperCreateSession(t, "/project", "claude", "Original")
	_, err := service.AddChatMessage("/project", "claude", sessID, "user", "read the big file", nil, false, "")
	require.NoError(t, err)

	// One assistant turn with many tool rounds and a large body each: this is
	// the shape (2400 calls, ~8.7 MB of output) that overflowing a forked
	// session looked like.
	const rounds = 40
	blocks := make([]string, 0, rounds)
	outputs := make(map[string]string, rounds)
	for i := range rounds {
		id := fmt.Sprintf("toolu_%02d", i)
		blocks = append(blocks, fmt.Sprintf(`{"type":"tool_use","id":%q,"name":"Bash","done":true}`, id))
		outputs[id] = strings.Repeat("x", 20000)
	}
	asstID, err := service.AddChatMessage("/project", "claude", sessID, "assistant",
		`{"blocks":[`+strings.Join(blocks, ",")+`]}`, nil, false, "")
	require.NoError(t, err)
	for i := range rounds {
		id := fmt.Sprintf("toolu_%02d", i)
		require.NoError(t, service.UpsertToolCall(asstID, sessID, id, "Bash", []byte(`{"command":"cat big"}`), outputs[id], "success", "cat big", true, 0))
	}

	newSessID, err := service.ForkSession(sessID, "/project", "[Fork] read the big file", 0, "")
	require.NoError(t, err)

	msgs, err := service.GetChatHistory("/project", "claude", newSessID)
	require.NoError(t, err)
	var forkAsstID int64
	for _, m := range msgs {
		if m.Role == "assistant" {
			forkAsstID = m.ID
		}
	}
	require.NotZero(t, forkAsstID, "the fork must carry the assistant turn")

	rec, err := service.GetToolCall("toolu_07", forkAsstID)
	require.NoError(t, err)
	require.NotNil(t, rec, "the tool call must be copied into the fork")
	assert.Len(t, rec.Output, 20000,
		"a copied tool result is the conversation itself and must not be trimmed")
}
