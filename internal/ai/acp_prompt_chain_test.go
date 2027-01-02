package ai

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

const chainTestTimeout = 5 * time.Second

func recvWithin[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(chainTestTimeout):
		t.Fatalf("timed out waiting for %s", what)
		panic("unreachable")
	}
}

// ---------------------------------------------------------------------------
// Chain decisions, driven without a wire
// ---------------------------------------------------------------------------

type fakeLegResult struct {
	resp acp.PromptResponse
	err  error
}

// fakeLeg is one prompt the chain sent; the test decides when it is answered.
type fakeLeg struct {
	text   string
	answer chan fakeLegResult
}

func (l *fakeLeg) end(reason acp.StopReason) {
	l.answer <- fakeLegResult{resp: acp.PromptResponse{StopReason: reason}}
}

func (l *fakeLeg) fail(err error) { l.answer <- fakeLegResult{err: err} }

type chainHarness struct {
	chain  *promptChain
	cancel context.CancelFunc
	sent   chan *fakeLeg
	result chan fakeLegResult
}

func startChain(t *testing.T) (*chainHarness, *fakeLeg) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	h := &chainHarness{cancel: cancel, sent: make(chan *fakeLeg, 8), result: make(chan fakeLegResult, 1)}
	h.chain = newPromptChain(ctx, func(ctx context.Context, blocks []acp.ContentBlock) (acp.PromptResponse, error) {
		leg := &fakeLeg{text: promptText(blocks), answer: make(chan fakeLegResult, 1)}
		h.sent <- leg
		select {
		case r := <-leg.answer:
			return r.resp, r.err
		case <-ctx.Done():
			return acp.PromptResponse{}, ctx.Err()
		}
	})
	go func() {
		resp, err := h.chain.run([]acp.ContentBlock{acp.TextBlock("first")}, func(acp.PromptResponse) {})
		h.result <- fakeLegResult{resp, err}
	}()
	t.Cleanup(func() {
		cancel()
		h.chain.wait()
	})
	return h, recvWithin(t, h.sent, "the first prompt")
}

type steerOutcome struct {
	joined bool
	err    error
}

func (h *chainHarness) steer(text string) <-chan steerOutcome {
	out := make(chan steerOutcome, 1)
	go func() {
		joined, err := h.chain.steer(context.Background(), []acp.ContentBlock{acp.TextBlock(text)})
		out <- steerOutcome{joined, err}
	}()
	return out
}

func (h *chainHarness) requireRunning(t *testing.T) {
	t.Helper()
	select {
	case r := <-h.result:
		t.Fatalf("the turn ended early: %+v", r)
	case <-time.After(30 * time.Millisecond):
	}
}

func TestPromptChain_ConsecutiveSteersEndWithTheLastPrompt(t *testing.T) {
	h, first := startChain(t)

	s2 := h.steer("second")
	second := recvWithin(t, h.sent, "the second prompt")
	first.end(acp.StopReasonEndTurn)
	assert.Equal(t, steerOutcome{joined: true}, recvWithin(t, s2, "the second steer"))

	s3 := h.steer("third")
	third := recvWithin(t, h.sent, "the third prompt")
	assert.Equal(t, "third", third.text)
	second.end(acp.StopReasonEndTurn)
	assert.Equal(t, steerOutcome{joined: true}, recvWithin(t, s3, "the third steer"))

	h.requireRunning(t)
	third.end(acp.StopReasonMaxTokens)
	r := recvWithin(t, h.result, "the turn")
	require.NoError(t, r.err)
	assert.Equal(t, acp.StopReasonMaxTokens, r.resp.StopReason)
}

func TestPromptChain_RefusedSteerLeavesTheTurnAlone(t *testing.T) {
	h, first := startChain(t)
	refusal := errors.New("empty prompt")

	s := h.steer("bad")
	recvWithin(t, h.sent, "the refused prompt").fail(refusal)
	got := recvWithin(t, s, "the refused steer")
	assert.False(t, got.joined)
	require.ErrorIs(t, got.err, refusal)
	h.requireRunning(t)

	// The refused prompt must be unlinked: a later steer still joins.
	s = h.steer("good")
	good := recvWithin(t, h.sent, "the next prompt")
	first.end(acp.StopReasonEndTurn)
	assert.True(t, recvWithin(t, s, "the next steer").joined)
	good.end(acp.StopReasonEndTurn)
	require.NoError(t, recvWithin(t, h.result, "the turn").err)
}

func TestPromptChain_SteerBeforeTheFirstPromptIsLaunchedDeclines(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sent := make(chan struct{}, 1)
	c := newPromptChain(ctx, func(context.Context, []acp.ContentBlock) (acp.PromptResponse, error) {
		sent <- struct{}{}
		return acp.PromptResponse{}, errors.New("refused")
	})
	joined, err := c.steer(context.Background(), []acp.ContentBlock{acp.TextBlock("early")})
	require.NoError(t, err)
	assert.False(t, joined, "nothing is running before the first prompt is launched")
	select {
	case <-sent:
		t.Fatal("a steer must not send a prompt before the turn's first one")
	default:
	}
	c.wait()
}

func TestPromptChain_SteerAfterTheTurnEndedSendsNothing(t *testing.T) {
	h, first := startChain(t)
	first.end(acp.StopReasonEndTurn)
	recvWithin(t, h.result, "the turn")

	assert.Equal(t, steerOutcome{}, recvWithin(t, h.steer("late"), "the late steer"))
	assert.Empty(t, h.sent, "a prompt sent now would start a turn nobody waits for")
}

func TestPromptChain_FailedTurnReleasesThePendingSteer(t *testing.T) {
	h, first := startChain(t)
	boom := errors.New("upstream failed")

	s := h.steer("pending")
	recvWithin(t, h.sent, "the pending prompt")
	first.fail(boom)
	require.ErrorIs(t, recvWithin(t, h.result, "the turn").err, boom)

	h.cancel() // what Prompt does on its way out
	assert.False(t, recvWithin(t, s, "the pending steer").joined, "the caller must get its message back")
}

// When the agent neither hands over nor refuses in time the message counts as
// delivered, so a refusal arriving later has to surface instead of vanishing.
func TestPromptChain_UnansweredSteerCountsAsDelivered(t *testing.T) {
	prev := promptHandoverWait
	promptHandoverWait = 20 * time.Millisecond
	t.Cleanup(func() { promptHandoverWait = prev })

	h, first := startChain(t)
	s := h.steer("slow")
	slow := recvWithin(t, h.sent, "the slow prompt")
	assert.Equal(t, steerOutcome{joined: true}, recvWithin(t, s, "the slow steer"))

	refusal := errors.New("refused late")
	slow.fail(refusal)
	first.end(acp.StopReasonEndTurn)
	require.ErrorIs(t, recvWithin(t, h.result, "the turn").err, refusal)
}

// ---------------------------------------------------------------------------
// ACPConn.Prompt over a scripted JSON-RPC peer
// ---------------------------------------------------------------------------

type wireRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
}

type wirePeer struct {
	in  chan wireRequest
	out io.Writer
}

func (p *wirePeer) reply(t *testing.T, id json.RawMessage, result string) {
	t.Helper()
	_, err := fmt.Fprintf(p.out, `{"jsonrpc":"2.0","id":%s,"result":%s}`+"\n", id, result)
	require.NoError(t, err)
}

func (p *wirePeer) next(t *testing.T, method string) wireRequest {
	t.Helper()
	for {
		req := recvWithin(t, p.in, method)
		if req.Method == method {
			return req
		}
	}
}

func startWirePrompt(ctx context.Context, t *testing.T) (*ACPConn, *wirePeer, chan StreamEvent, chan error) {
	t.Helper()
	agentIn, hostOut := io.Pipe()
	hostIn, agentOut := io.Pipe()
	t.Cleanup(func() {
		_ = hostOut.Close()
		_ = agentOut.Close()
	})
	peer := &wirePeer{in: make(chan wireRequest, 16), out: agentOut}
	go func() {
		sc := bufio.NewScanner(agentIn)
		for sc.Scan() {
			var req wireRequest
			if json.Unmarshal(sc.Bytes(), &req) == nil {
				peer.in <- req
			}
		}
	}()
	conn := liveACPConnWithPeer(t, acp.NewClientSideConnection(NewClawBenchACPClient(), hostOut, hostIn))
	events := make(chan StreamEvent, 64)
	done := make(chan error, 1)
	go func() {
		done <- conn.Prompt(ctx, []acp.ContentBlock{acp.TextBlock("work")}, events, ChatRequest{})
	}()
	return conn, peer, events, done
}

func steerConn(conn *ACPConn) <-chan steerOutcome {
	out := make(chan steerOutcome, 1)
	go func() {
		joined, err := conn.SteerPrompt(context.Background(), "also this")
		out <- steerOutcome{joined, err}
	}()
	return out
}

func lastMetadata(events chan StreamEvent) *Metadata {
	var meta *Metadata
	for {
		select {
		case ev := <-events:
			if ev.Type == "metadata" {
				meta = ev.Meta
			}
		default:
			return meta
		}
	}
}

// The regression this feature hinges on: the first end_turn after an injection
// is a hand-over. Ending the turn there would cut the reply off while the agent
// keeps working.
func TestACPConn_SteerPrompt_TurnOutlivesTheHandedOverPrompt(t *testing.T) {
	conn, peer, events, done := startWirePrompt(context.Background(), t)
	first := peer.next(t, "session/prompt")

	s := steerConn(conn)
	second := peer.next(t, "session/prompt")
	// The snapshot agy reports before handing over; it restarts afterwards.
	conn.mergeMetaExtraction(&MetaExtraction{Usage: &MetaTokenUsage{InputTokens: 100, OutputTokens: 10, TotalTokens: 110, Present: true}})
	peer.reply(t, first.ID, `{"stopReason":"end_turn","usage":{"inputTokens":100,"outputTokens":10,"totalTokens":110}}`)
	assert.Equal(t, steerOutcome{joined: true}, recvWithin(t, s, "the steer"))

	select {
	case err := <-done:
		t.Fatalf("Prompt returned on the handed-over response: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	assert.True(t, conn.PromptInFlight())

	conn.mergeMetaExtraction(&MetaExtraction{Usage: &MetaTokenUsage{InputTokens: 20, OutputTokens: 5, TotalTokens: 65, Present: true}})
	peer.reply(t, second.ID, `{"stopReason":"end_turn","usage":{"inputTokens":20,"outputTokens":5,"cachedReadTokens":40,"totalTokens":65}}`)
	require.NoError(t, recvWithin(t, done, "the turn"))
	assert.False(t, conn.PromptInFlight())

	meta := lastMetadata(events)
	require.NotNil(t, meta)
	assert.Equal(t, 175, meta.TotalTokens, "both prompts belong to this turn's bill")
	assert.Equal(t, 15, meta.OutputTokens)
	assert.Equal(t, 40, meta.CacheHitTokens)
	assert.Equal(t, 120, meta.CacheMissTokens)
	assert.Equal(t, 160, meta.InputTokens, "ledger convention: input includes the cached part")
}

func TestACPConn_SteerPrompt_CancelStopsTheNewPromptAndKeepsUsage(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	conn, peer, events, done := startWirePrompt(ctx, t)
	first := peer.next(t, "session/prompt")
	s := steerConn(conn)
	peer.next(t, "session/prompt")
	// Cached tokens are reported outside inputTokens (total = 100 + 10 + 40).
	peer.reply(t, first.ID, `{"stopReason":"end_turn","usage":{"inputTokens":100,"outputTokens":10,"cachedReadTokens":40,"totalTokens":150}}`)
	require.True(t, recvWithin(t, s, "the steer").joined)

	cancel()
	require.ErrorIs(t, recvWithin(t, done, "the cancelled turn"), context.Canceled)
	peer.next(t, "session/cancel")

	meta := lastMetadata(events)
	require.NotNil(t, meta, "the handed-over prompt was billed and must reach the ledger")
	assert.Equal(t, 150, meta.TotalTokens)
	assert.Equal(t, 140, meta.InputTokens, "ledger convention: input includes the cached part")
	assert.Equal(t, 40, meta.CacheHitTokens)
	assert.Equal(t, 100, meta.CacheMissTokens)
	assert.Equal(t, string(acp.StopReasonCancelled), meta.StopReason)
}

func TestACPConn_SteerPrompt_IdleConnectionDeclines(t *testing.T) {
	conn := liveACPConnWithPeer(t, rawRPCPeer(t, func(map[string]json.RawMessage) string {
		t.Error("nothing may be sent without a running turn")
		return ""
	}))
	joined, err := conn.SteerPrompt(context.Background(), "hi")
	require.NoError(t, err)
	assert.False(t, joined)
}

// The steer whose own prompt is answered before the earlier one ends counts as
// joined: the run picks up that answer next.
func TestPromptChain_SteerAnsweredAheadOfTheEarlierPrompt(t *testing.T) {
	h, first := startChain(t)
	s := h.steer("second")
	second := recvWithin(t, h.sent, "the second prompt")
	second.end(acp.StopReasonEndTurn)
	assert.Equal(t, steerOutcome{joined: true}, recvWithin(t, s, "the early answer"))
	h.requireRunning(t)
	first.end(acp.StopReasonEndTurn)
	require.NoError(t, recvWithin(t, h.result, "the turn").err)
}

// sumPromptUsage / sumInt64Ptr: nil on either side passes the other through;
// both present adds the counters and does not mutate the inputs.
func TestSumPromptUsage(t *testing.T) {
	u := &acp.Usage{InputTokens: 10, OutputTokens: 2, TotalTokens: 12}
	assert.Same(t, u, sumPromptUsage(nil, u))
	assert.Same(t, u, sumPromptUsage(u, nil))
	assert.Nil(t, sumPromptUsage(nil, nil))

	a := &acp.Usage{InputTokens: 100, OutputTokens: 10, TotalTokens: 110, CachedReadTokens: ptrInt64(5)}
	b := &acp.Usage{InputTokens: 20, OutputTokens: 5, TotalTokens: 25, CachedReadTokens: ptrInt64(40), ThoughtTokens: ptrInt64(3)}
	sum := sumPromptUsage(a, b)
	require.NotNil(t, sum)
	assert.Equal(t, int64(120), sum.InputTokens)
	assert.Equal(t, int64(15), sum.OutputTokens)
	assert.Equal(t, int64(135), sum.TotalTokens)
	assert.Equal(t, int64(45), *sum.CachedReadTokens, "both sides add")
	assert.Equal(t, int64(5), *a.CachedReadTokens, "inputs are not modified")
	assert.Equal(t, int64(3), *sum.ThoughtTokens, "one side nil passes the other")

	assert.Same(t, a.CachedReadTokens, sumInt64Ptr(a.CachedReadTokens, nil))
	assert.Same(t, b.CachedReadTokens, sumInt64Ptr(nil, b.CachedReadTokens))
}

func ptrInt64(v int64) *int64 { return &v }

// noteHandedOverPrompt: a handed-over prompt without usage leaves the banked
// total alone; one with usage clears the per-turn accumulator and adds it.
func TestACPConn_NoteHandedOverPrompt(t *testing.T) {
	conn := newACPConn(&model.Agent{ID: "note-test", Backend: "codebuddy"}, "note-test")
	conn.metaMu.Lock()
	conn.metaAccum = &MetaExtraction{Usage: &MetaTokenUsage{InputTokens: 1}}
	conn.metaMu.Unlock()

	banked := &acp.Usage{InputTokens: 5, OutputTokens: 1, TotalTokens: 6}
	got := conn.noteHandedOverPrompt(banked, acp.PromptResponse{})
	assert.Same(t, banked, got, "no usage on the handed-over response keeps the bank")

	got = conn.noteHandedOverPrompt(banked, acp.PromptResponse{Usage: &acp.Usage{InputTokens: 7, OutputTokens: 2, TotalTokens: 9}})
	require.NotNil(t, got)
	assert.Equal(t, int64(12), got.InputTokens)
	assert.Equal(t, int64(15), got.TotalTokens)
	conn.metaMu.Lock()
	assert.Nil(t, conn.metaAccum.Usage, "accumulator cleared so the next snapshot is not mistaken for the total")
	conn.metaMu.Unlock()
}

// setACPToolOutput: an empty rawOutput object must not hide the content blocks.
func TestSetACPToolOutput_EmptyRawObjectFallsBackToContent(t *testing.T) {
	tool := &ToolCall{}
	setACPToolOutput(tool, map[string]any{}, []acp.ToolCallContent{
		{Content: &acp.ToolCallContentContent{Content: acp.ContentBlock{Text: &acp.ContentBlockText{Text: "edited ok"}}}},
	})
	assert.Equal(t, "edited ok", tool.Output)
}
