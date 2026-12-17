package ai

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

// cbExtraction builds the MetaExtraction CodeBuddy reports for ONE model call.
// Constructed directly rather than through the parser: these tests are about
// usage accumulation, and the parser itself is covered in
// internal/ai/backends/codebuddy/meta_test.go.
func cbExtraction(msgID, requestID string, prompt, completion int, credit float64) *MetaExtraction {
	ext := &MetaExtraction{
		Usage: &MetaTokenUsage{
			InputTokens:  prompt,
			OutputTokens: completion,
			TotalTokens:  prompt + completion,
			Credit:       credit,
			CallID:       msgID,
			Accumulate:   true,
			Present:      true,
		},
	}
	if requestID != "" {
		ext.Trace = &MetaTrace{RequestID: requestID}
	}
	return ext
}

// ---------------------------------------------------------------------------
// Cancelled-turn usage
//
// A prompt cancelled mid-turn never receives its PromptResponse, so the
// metadata event that normally carries the turn's tokens and credit is never
// emitted. The agent has already billed for every model call it made, and the
// per-turn accumulator still holds those figures — they must be forwarded
// before the accumulator is discarded.
//
// Measured on a production DB before this: 1672 cancelled assistant messages,
// 1287 with an all-zero metadata row and only 11 carrying real usage.
// ---------------------------------------------------------------------------

// TestEmitCancelledTurnUsage_EmitsAccumulatedUsage is the core regression: a
// turn with accumulated model-call usage must produce a metadata event.
func TestEmitCancelledTurnUsage_EmitsAccumulatedUsage(t *testing.T) {
	ch := make(chan StreamEvent, 10)
	conn := &ACPConn{agent: &model.Agent{ID: "cb", Backend: "codebuddy"}}

	// Two model calls billed before the cancel landed (the shape CodeBuddy
	// reports: one usage_update per call, summed by the accumulator).
	for _, call := range []struct {
		msgID  string
		prompt int
		credit float64
	}{
		{"msg-1", 38229, 1.93},
		{"msg-2", 38328, 1.92},
	} {
		conn.mergeMetaExtraction(cbExtraction(call.msgID, "req-cancel", call.prompt, 10, call.credit))
	}

	conn.emitCancelledTurnUsage(ch)
	close(ch)

	var got *StreamEvent
	for ev := range ch {
		if ev.Type == "metadata" {
			got = &ev // copy
		}
	}
	require.NotNil(t, got, "a cancelled turn that consumed usage must emit metadata")
	require.NotNil(t, got.Meta)
	assert.Equal(t, 38229+38328, got.Meta.InputTokens,
		"the turn total is the sum over every billed model call")
	assert.Equal(t, 20, got.Meta.OutputTokens)
	assert.InDelta(t, 1.93+1.92, got.Meta.Credit, 1e-9)
	assert.Equal(t, string(acp.StopReasonCancelled), got.Meta.StopReason,
		"the record must say the turn was cancelled, not look like a truncated success")
}

// A turn cancelled before any model call consumed nothing. Emitting an
// all-zero metadata row would only inflate the stats panel's message count.
func TestEmitCancelledTurnUsage_SilentWhenNothingConsumed(t *testing.T) {
	ch := make(chan StreamEvent, 10)
	conn := &ACPConn{agent: &model.Agent{ID: "cb", Backend: "codebuddy"}}

	conn.emitCancelledTurnUsage(ch)
	close(ch)

	for ev := range ch {
		assert.NotEqual(t, "metadata", ev.Type,
			"a cancel with no observed usage must not emit a metadata event")
	}
}

// The accumulator is consumed: the next turn must not inherit this one's usage.
func TestEmitCancelledTurnUsage_ClearsAccumulator(t *testing.T) {
	ch := make(chan StreamEvent, 10)
	conn := &ACPConn{agent: &model.Agent{ID: "cb", Backend: "codebuddy"}}
	conn.mergeMetaExtraction(cbExtraction("msg-1", "", 500, 5, 0))

	conn.emitCancelledTurnUsage(ch)
	close(ch)

	assert.Nil(t, conn.getMetaAccum(),
		"the cancelled turn's usage must not leak into the next turn")
}

// A cancelled turn still identifies itself: without promoting its requestId the
// replay filter keeps the PREVIOUS turn's baseline.
func TestEmitCancelledTurnUsage_RecordsCompletedRequestID(t *testing.T) {
	ch := make(chan StreamEvent, 10)
	conn := &ACPConn{agent: &model.Agent{ID: "cb", Backend: "codebuddy"}}
	conn.setLastCompletedRequestID("prev-turn-rid")
	conn.mergeMetaExtraction(cbExtraction("msg-1", "cancelled-turn-rid", 500, 5, 0))

	conn.emitCancelledTurnUsage(ch)
	close(ch)

	assert.Equal(t, "cancelled-turn-rid", conn.getLastCompletedRequestID())
}

// ---------------------------------------------------------------------------
// MergeMetadata
// ---------------------------------------------------------------------------

// A drained metadata event may only fill gaps. Substituting it would drop
// WallMs and the session-level model/transport buildResult already wrote.
func TestMergeMetadata_FillsEmptyFieldsOnly(t *testing.T) {
	dst := &Metadata{Model: "kept", WallMs: 1234, InputTokens: 100}
	src := &Metadata{
		Model:        "ignored",
		WallMs:       9999,
		InputTokens:  0, // a drained event with no input must not erase the recorded one
		OutputTokens: 50,
		Credit:       2.5,
	}

	MergeMetadata(dst, src)

	assert.Equal(t, "kept", dst.Model)
	assert.Equal(t, 1234, dst.WallMs)
	assert.Equal(t, 100, dst.InputTokens, "a zero in src must never erase dst")
	assert.Equal(t, 50, dst.OutputTokens)
	assert.InDelta(t, 2.5, dst.Credit, 1e-9)
}

// A cumulative cost must travel with its flag: the ledger diffs it against the
// previous turn's total, and storing it without the flag counts it once per
// message.
func TestMergeMetadata_CumulativeCostCarriesFlag(t *testing.T) {
	dst := &Metadata{}
	src := &Metadata{CostUSD: 1.75, CostSessionTotal: 4.5, CostCumulative: true}

	MergeMetadata(dst, src)

	assert.InDelta(t, 1.75, dst.CostUSD, 1e-9)
	assert.InDelta(t, 4.5, dst.CostSessionTotal, 1e-9)
	assert.True(t, dst.CostCumulative,
		"a filled cumulative amount without the flag would be stored verbatim")
}

func TestMergeMetadata_NilSafe(t *testing.T) {
	MergeMetadata(nil, &Metadata{InputTokens: 1})
	MergeMetadata(&Metadata{}, nil)
}

// The helper being correct is not enough — it must be CALLED on the cancel
// path. Deleting the call site leaves every unit test above green (they invoke
// the helper directly). Drive a real Prompt against a scripted ACP peer in its
// own goroutine; the peer records the session/prompt request and never
// answers, so the prompt is in flight when the caller cancels. The test waits
// for that request (no sleeps) before cancelling, accumulates one billed model
// call, then asserts the metadata is on the caller's channel as soon as Prompt
// returns (the helper must run BEFORE the cancel branch returns ctx.Err()).
func TestPrompt_CancelPathEmitsUsage(t *testing.T) {
	clientToAgentR, clientToAgentW := io.Pipe()
	agentToClientR, agentToClientW := io.Pipe()
	t.Cleanup(func() {
		_ = clientToAgentW.Close()
		_ = agentToClientW.Close()
	})

	promptSeen := make(chan struct{})
	go func() {
		sc := bufio.NewScanner(clientToAgentR)
		for sc.Scan() {
			var req struct {
				Method string `json:"method"`
			}
			if json.Unmarshal(sc.Bytes(), &req) != nil {
				continue
			}
			if req.Method == "session/prompt" {
				close(promptSeen)
				// Never answer: leave the prompt in flight until cancelled.
				_, _ = io.Copy(io.Discard, clientToAgentR)
				return
			}
		}
	}()

	agent := &model.Agent{ID: "cb-cancel-path", Backend: "codebuddy"}
	conn := newACPConn(agent, "cb-cancel-path")
	acpConn := acp.NewClientSideConnection(NewClawBenchACPClient(), clientToAgentW, agentToClientR)
	conn.mu.Lock()
	conn.conn = acpConn
	conn.alive = true
	conn.acpSID = "acp-cancel-path"
	conn.mu.Unlock()

	ch := make(chan StreamEvent, 16)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- conn.Prompt(ctx, []acp.ContentBlock{acp.TextBlock("hello")}, ch, ChatRequest{})
	}()

	// Wait for the request to be on the wire, then cancel. Prompt resets the
	// accumulator at its start, so the billed call is merged while in flight.
	<-promptSeen
	conn.mergeMetaExtraction(cbExtraction("msg-cancel", "req-cancel", 700, 30, 1.25))
	cancel()

	select {
	case err := <-done:
		require.Error(t, err)
		assert.ErrorIs(t, err, context.Canceled)
	case <-time.After(5 * time.Second):
		t.Fatal("Prompt did not return after the caller's context was cancelled")
	}

	// No waiting: the metadata event must already be on the channel when
	// Prompt returns (it is emitted before the cancel branch returns).
	var got *StreamEvent
	for {
		select {
		case ev := <-ch:
			if ev.Type == "metadata" {
				got = &ev
			}
			continue
		default:
		}
		break
	}
	require.NotNil(t, got, "a cancelled prompt must emit the accumulated usage")
	require.NotNil(t, got.Meta)
	assert.Equal(t, 700, got.Meta.InputTokens)
	assert.Equal(t, 30, got.Meta.OutputTokens)
	assert.InDelta(t, 1.25, got.Meta.Credit, 1e-9)
	assert.Equal(t, string(acp.StopReasonCancelled), got.Meta.StopReason)
	assert.True(t, conn.alive, "a user cancel on a live connection must keep it alive")
}

// Agents that bill in money (Claude, OpenCode) carry the turn's cost on the
// final usage_update, not on the accumulator. A cancelled turn must still
// record it — and must record it as CUMULATIVE so the ledger diffs it against
// the previous turn instead of storing the running total per message.
func TestEmitCancelledTurnUsage_RecordsCachedCost(t *testing.T) {
	ch := make(chan StreamEvent, 10)
	conn := &ACPConn{agent: &model.Agent{ID: "cl", Backend: "claude"}}
	conn.SetCachedUsageState(&UsageState{Used: 100, Size: 200000, Cost: 0.1568, Currency: "USD"})

	conn.emitCancelledTurnUsage(ch)
	close(ch)

	var got *StreamEvent
	for ev := range ch {
		if ev.Type == "metadata" {
			got = &ev // copy
		}
	}
	require.NotNil(t, got, "a cancelled turn that accrued cost must emit metadata")
	assert.InDelta(t, 0.1568, got.Meta.CostUSD, 1e-9)
	assert.True(t, got.Meta.CostCumulative,
		"ACP cost is a session running total; without the flag the ledger sums it per message")
	assert.InDelta(t, 0.1568, got.Meta.CostSessionTotal, 1e-9)
	assert.Equal(t, string(acp.StopReasonCancelled), got.Meta.StopReason)
}

// CodeBuddy repurposes the same cost field to mean credit. It must not reach
// CostUSD (which feeds chat_metadata.cost_usd) — that would record a credit
// figure as dollars.
func TestEmitCancelledTurnUsage_CodeBuddyCostIsNotMoney(t *testing.T) {
	ch := make(chan StreamEvent, 10)
	conn := &ACPConn{agent: &model.Agent{ID: "cb", Backend: "codebuddy"}}
	conn.SetCachedUsageState(&UsageState{Used: 100, Size: 200000, Cost: 11.15})

	conn.emitCancelledTurnUsage(ch)
	close(ch)

	for ev := range ch {
		if ev.Type == "metadata" {
			assert.Zero(t, ev.Meta.CostUSD,
				"CodeBuddy's cost field carries credit; it must not be persisted as money")
		}
	}
}
