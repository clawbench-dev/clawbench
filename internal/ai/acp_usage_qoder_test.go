package ai

import (
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

// Issue #790: Qoder's ACP adapter never sends usage_update, and its
// PromptResponse._meta.quota.token_count uses snake_case keys. These tests pin
// the two consequences: the token counters must be read (they used to be 0),
// and the context chip must get used/size from the turn's own input.

// qoderQuotaMeta is the shape qoderclicn 1.1.101 reports (issue #790, verified
// on a single "hi" turn), with the numbers scaled down for readability while
// keeping the identity total = input + output + cache_read.
func qoderQuotaMeta() map[string]any {
	return map[string]any{
		"quota": map[string]any{
			"token_count": map[string]any{
				"input_tokens":                1951.0,
				"output_tokens":               3.0,
				"cache_read_input_tokens":     1945.0,
				"cache_creation_input_tokens": 0.0,
			},
		},
	}
}

func TestQoderSnakeCaseTokenCount_Extracted(t *testing.T) {
	ext := extractMetaUsage("qoder", qoderQuotaMeta())
	require.NotNil(t, ext)
	require.NotNil(t, ext.Usage)
	assert.Equal(t, 1951+1945, ext.Usage.InputTokens,
		"input must be normalized to the full prompt (cache outside input, as Qoder reports it)")
	assert.Equal(t, 3, ext.Usage.OutputTokens)
	assert.Equal(t, 1945, ext.Usage.CachedReadTokens)
	assert.Equal(t, 1945, ext.Usage.CacheHitTokens)
	assert.Equal(t, 1951, ext.Usage.CacheMissTokens)
}

func TestQoderSnakeCaseTokenCount_MetadataAndContext(t *testing.T) {
	agent := &model.Agent{ID: "test-usage-qoder", Backend: "qoder", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-usage-qoder")

	streamCh := make(chan StreamEvent, 8)
	// A single-call turn: PromptResponse.usage carries the same numbers the
	// CLI returned before the fix (all zero) — the data only lives in _meta.
	conn.emitPromptResponseUsage(&acp.Usage{}, qoderQuotaMeta(), acp.StopReasonEndTurn, streamCh)
	close(streamCh)

	var metadataEvt, usageEvt *StreamEvent
	for ev := range streamCh {
		switch ev.Type {
		case "metadata":
			metadataEvt = &ev
		case "usage_update":
			usageEvt = &ev
		}
	}
	require.NotNil(t, metadataEvt)
	assert.Equal(t, 1951+1945, metadataEvt.Meta.InputTokens, "chat_metadata must carry the real input")
	assert.Equal(t, 3, metadataEvt.Meta.OutputTokens)
	assert.Equal(t, 1945, metadataEvt.Meta.CachedReadTokens)

	require.NotNil(t, usageEvt)
	require.NotNil(t, usageEvt.Usage)
	assert.Equal(t, 1951+1945, usageEvt.Usage.Used,
		"context chip used = the turn's input when the agent sends no usage_update")
	assert.Equal(t, 200000, usageEvt.Usage.Size, "the Qoder window is assumed to be 200k")
}

// The turn's token counters are a SUM over every model call, while occupancy is
// the LAST call's input. A multi-call turn must not report the sum as used.
func TestQoderContext_UsesLastCallInputNotTurnSum(t *testing.T) {
	agent := &model.Agent{ID: "test-usage-qoder-multi", Backend: "qodercn", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-usage-qoder-multi")

	// PromptResponse.usage is the turn total over two calls (43977 in the
	// issue's example); the per-model _meta counter is the final call's input.
	conn.emitPromptResponseUsage(
		&acp.Usage{InputTokens: 43977, OutputTokens: 6, TotalTokens: 43983},
		map[string]any{
			"quota": map[string]any{
				"token_count": map[string]any{"input_tokens": 22015.0, "output_tokens": 3.0},
			},
		},
		acp.StopReasonEndTurn,
		make(chan StreamEvent, 8),
	)

	state := conn.GetCachedUsageState()
	require.NotNil(t, state)
	assert.Equal(t, 22015, state.Used, "occupancy is the last call's input, not the turn sum")
	assert.Equal(t, 200000, state.Size)
	// The _meta counter (last call) overlays the turn's token counters the
	// same way claude/codex's aggregate does — counters are not touched here;
	// what must not use it is the occupancy above.
	assert.Equal(t, 22015, state.InputTokens)
}

// A single-call turn whose _meta carries no counter still gets a usable chip
// from the PromptResponse totals themselves.
func TestQoderContext_FallsBackToTurnTotalForSingleCall(t *testing.T) {
	agent := &model.Agent{ID: "test-usage-qoder-single", Backend: "qoder", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-usage-qoder-single")

	conn.emitPromptResponseUsage(
		&acp.Usage{InputTokens: 21954, OutputTokens: 3, TotalTokens: 21957},
		map[string]any{"quota": map[string]any{}},
		acp.StopReasonEndTurn,
		make(chan StreamEvent, 8),
	)

	state := conn.GetCachedUsageState()
	require.NotNil(t, state)
	assert.Equal(t, 21954, state.Used)
	assert.Equal(t, 200000, state.Size)
}

// Backends that DO report a window must not have their numbers replaced.
func TestApplyTurnInputAsContext_KeepsKnownWindow(t *testing.T) {
	state := &UsageState{Used: 12576, Size: 204800, InputTokens: 30000}
	applyTurnInputAsContext(state, &MetaExtraction{Usage: &MetaTokenUsage{InputTokens: 20000, Present: true}}, "claude")
	assert.Equal(t, 12576, state.Used, "a real usage_update window wins")
	assert.Equal(t, 204800, state.Size)
}

// Backends without a declared window are left untouched (no invented size).
func TestApplyTurnInputAsContext_NoWindowForOtherBackends(t *testing.T) {
	state := &UsageState{InputTokens: 5000}
	applyTurnInputAsContext(state, &MetaExtraction{Usage: &MetaTokenUsage{InputTokens: 5000, Present: true}}, "opencode")
	assert.Equal(t, 0, state.Used)
	assert.Equal(t, 0, state.Size)
}

// The 200k window is only an assumption for backends that never report one. A
// real usage_update window (compaction, model switch) must win, otherwise the
// turn-final derivation would overwrite live occupancy with a stale number and
// hide the compaction.
func TestApplyTurnInputAsContext_RealWindowFromNotificationWins(t *testing.T) {
	ext := extractMetaUsage("qoder", qoderQuotaMeta())
	require.NotNil(t, ext)
	// A prior usage_update in this turn lowered the known occupancy.
	before := &UsageState{Used: 3896, Size: 200000, InputTokens: 3896}
	after := MergeUsageState(before, &UsageState{Used: 8000, Size: 200000, InputTokens: 3896})
	applyTurnInputAsContext(after, ext, "qoder")
	assert.Equal(t, 8000, after.Used, "a window seen on the wire must not be recomputed from turn input")
	assert.Equal(t, 200000, after.Size)
}
