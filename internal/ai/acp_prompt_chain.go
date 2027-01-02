package ai

import (
	"context"
	"log/slog"
	"sync"
	"time"

	acp "github.com/coder/acp-go-sdk"
)

// ---------------------------------------------------------------------------
// Prompt hand-over — one host turn served by several session/prompt requests
// ---------------------------------------------------------------------------
//
// Some agents have no steering method at all: they steer a running turn by
// accepting ANOTHER session/prompt on the same session. Measured on `agy acp`
// 1.6.7 (acp_prompt_chain_integration_test.go):
//
//   - the earlier prompt answers end_turn within ~0.1s, although the agent is
//     still working — a running tool is not interrupted;
//   - every later frame, and the real end of the turn, belong to the newer
//     prompt, whose usage starts again from zero;
//   - a rejected prompt (JSON-RPC error) leaves the earlier one untouched.
//
// So the earlier response must not be read as "the turn is over": doing so would
// leave the rest of the reply streaming outside the turn's bookkeeping. The
// chain below keeps ACPConn.Prompt waiting until the LAST prompt has answered.

// PromptSteerer is an OPTIONAL capability of a RawRPCTransport: joining the
// running turn by sending another session/prompt. Kept apart from
// RawRPCTransport because it is only meaningful for agents that implement the
// hand-over described above. *ACPConn implements it.
type PromptSteerer interface {
	// SteerPrompt sends text as a follow-up prompt of the running turn.
	// joined == false means the agent did not take it and the caller still owns
	// the message; err then carries the agent's refusal, if it gave one.
	SteerPrompt(ctx context.Context, text string) (joined bool, err error)
}

// promptHandoverWait bounds how long SteerPrompt waits for the earlier prompt
// to hand over. Package-level so tests can shrink it.
var promptHandoverWait = 5 * time.Second

// promptLeg is one session/prompt request of a host turn.
type promptLeg struct {
	done    chan struct{} // closed once resp/err are set
	adopted chan struct{} // closed when the turn moved on to this leg
	resp    acp.PromptResponse
	err     error

	next *promptLeg // guarded by promptChain.mu
	// assumedJoined is set when SteerPrompt gave up waiting and reported the
	// message as joined. A later refusal must then surface as the turn's error:
	// nobody is left to put the message back into the queue.
	assumedJoined bool // guarded by promptChain.mu
}

func (l *promptLeg) finished() bool {
	select {
	case <-l.done:
		return true
	default:
		return false
	}
}

// promptChain is the sequence of prompts serving one host turn.
type promptChain struct {
	ctx  context.Context // the turn's prompt context; cancelling it ends every leg
	send func(ctx context.Context, blocks []acp.ContentBlock) (acp.PromptResponse, error)

	steerMu sync.Mutex // one steer at a time, so a refused leg is always the tail

	mu     sync.Mutex
	tail   *promptLeg
	closed bool // the turn's outcome is decided; nothing can join any more

	legs sync.WaitGroup
}

func newPromptChain(ctx context.Context, send func(context.Context, []acp.ContentBlock) (acp.PromptResponse, error)) *promptChain {
	return &promptChain{ctx: ctx, send: send}
}

// launchLocked appends a leg and sends it. Caller holds p.mu.
func (p *promptChain) launchLocked(blocks []acp.ContentBlock) *promptLeg {
	leg := &promptLeg{done: make(chan struct{}), adopted: make(chan struct{})}
	if p.tail != nil {
		p.tail.next = leg
	}
	p.tail = leg
	p.legs.Add(1)
	go func() {
		defer p.legs.Done()
		leg.resp, leg.err = p.send(p.ctx, blocks)
		close(leg.done)
	}()
	return leg
}

// start sends the turn's first prompt and returns its leg. Callers must do this
// BEFORE publishing the chain (Prompt installs it on the connection): a steer
// arriving while the chain has no leg yet would otherwise become the head of
// the chain, or dereference a nil predecessor when it is refused.
func (p *promptChain) start(blocks []acp.ContentBlock) *promptLeg {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.launchLocked(blocks)
}

// finish waits for the turn to settle and returns the response that really ends
// it. onHandover receives the response of every prompt that was taken over.
func (p *promptChain) finish(leg *promptLeg, onHandover func(acp.PromptResponse)) (acp.PromptResponse, error) {
	for {
		<-leg.done
		next := p.advance(leg)
		if next == nil {
			return leg.resp, leg.err
		}
		onHandover(leg.resp)
		leg = next
	}
}

// run starts the turn's first prompt and waits for it to settle.
func (p *promptChain) run(blocks []acp.ContentBlock, onHandover func(acp.PromptResponse)) (acp.PromptResponse, error) {
	return p.finish(p.start(blocks), onHandover)
}

// advance moves the turn from a finished leg to its successor, or closes the
// chain. Deciding both under one lock is what rules out the two bad outcomes: a
// message accepted after the turn was declared over, and a prompt the agent is
// running that no turn is waiting for.
func (p *promptChain) advance(leg *promptLeg) *promptLeg {
	p.mu.Lock()
	defer p.mu.Unlock()
	next := leg.next
	if leg.err != nil || next == nil || (next.finished() && next.err != nil && !next.assumedJoined) {
		p.closed = true
		return nil
	}
	close(next.adopted)
	return next
}

// steer sends blocks as the turn's next prompt. See PromptSteerer.
func (p *promptChain) steer(ctx context.Context, blocks []acp.ContentBlock) (bool, error) {
	p.steerMu.Lock()
	defer p.steerMu.Unlock()

	p.mu.Lock()
	if p.closed || p.ctx.Err() != nil || ctx.Err() != nil {
		p.mu.Unlock()
		return false, nil
	}
	prev := p.tail
	if prev == nil {
		// The turn's first prompt has not been sent yet: there is no running
		// prompt to join. (Prompt starts it before publishing the chain, so
		// this is a defensive guard, not the normal path.)
		p.mu.Unlock()
		return false, nil
	}
	leg := p.launchLocked(blocks)
	p.mu.Unlock()

	timer := time.NewTimer(promptHandoverWait)
	defer timer.Stop()
	select {
	case <-leg.adopted:
		return true, nil
	case <-leg.done:
	case <-timer.C:
	case <-ctx.Done():
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-leg.adopted:
		return true, nil
	default:
	}
	if !leg.finished() {
		// The agent has the message and it cannot be recalled. Putting it back
		// into the queue would deliver it twice.
		leg.assumedJoined = true
		return true, nil
	}
	if leg.err == nil {
		return true, nil // answered ahead of the earlier prompt; run picks it up
	}
	prev.next = nil
	p.tail = prev
	return false, leg.err
}

// wait blocks until every prompt has settled. On a cancel each pending prompt
// writes its own session/cancel; returning before those are on the wire could
// let one hit the NEXT turn.
func (p *promptChain) wait() {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	p.legs.Wait()
}

// SteerPrompt implements PromptSteerer.
func (c *ACPConn) SteerPrompt(ctx context.Context, text string) (bool, error) {
	c.mu.Lock()
	chain := c.promptChain
	c.mu.Unlock()
	if chain == nil {
		return false, nil
	}
	return chain.steer(ctx, []acp.ContentBlock{acp.TextBlock(text)})
}

// noteHandedOverPrompt banks the usage of a prompt that was taken over and
// returns the turn's total so far.
//
// The per-turn _meta accumulator is cleared with it: agents on this path report
// a running snapshot per PROMPT, so the next prompt's snapshot restarts from
// zero and would replace these tokens instead of adding to them.
func (c *ACPConn) noteHandedOverPrompt(banked *acp.Usage, resp acp.PromptResponse) *acp.Usage {
	slog.Info("acp conn: prompt handed over to a mid-turn message",
		"clawbench_sid", c.clawbenchSID, "stop_reason", resp.StopReason, "has_usage", resp.Usage != nil)
	// The new prompt gets a full stall window of its own.
	c.TouchModelProgress()
	if resp.Usage == nil {
		return banked
	}
	c.clearMetaAccumUsage()
	return sumPromptUsage(banked, resp.Usage)
}

// applyHandedOverUsage adds the banked usage to the turn's final figures.
func (c *ACPConn) applyHandedOverUsage(banked *acp.Usage, resp *acp.PromptResponse, err error) {
	if banked == nil {
		return
	}
	if err == nil && resp.Usage != nil {
		resp.Usage = sumPromptUsage(banked, resp.Usage)
		// The accumulator only repeats the LAST prompt's share and would
		// overwrite the sum (see emitPromptResponseUsageTo).
		c.clearMetaAccumUsage()
		return
	}
	// No final usage (typically a cancelled turn): the accumulator is the only
	// carrier left, see emitCancelledTurnUsage.
	c.metaMu.Lock()
	defer c.metaMu.Unlock()
	if c.metaAccum == nil {
		c.metaAccum = &MetaExtraction{}
	}
	if c.metaAccum.Usage == nil {
		c.metaAccum.Usage = &MetaTokenUsage{}
	}
	// Normalize through the same ledger convention the normal end-of-turn path
	// uses (InputTokens includes the cached part, with hit/miss split), so a
	// cancelled turn records the same shape as a completed one.
	norm := &Metadata{}
	applyPromptResponseUsageToMetadata(norm, banked)
	c.metaAccum.Usage.addFrom(&MetaTokenUsage{
		InputTokens:         norm.InputTokens,
		OutputTokens:        norm.OutputTokens,
		TotalTokens:         norm.TotalTokens,
		CachedReadTokens:    norm.CachedReadTokens,
		CachedWriteTokens:   norm.CachedWriteTokens,
		ThoughtTokens:       norm.ThoughtTokens,
		CacheCreationTokens: norm.CacheCreationTokens,
		CacheHitTokens:      norm.CacheHitTokens,
		CacheMissTokens:     norm.CacheMissTokens,
	})
	c.metaAccum.Usage.Present = true
}

func (c *ACPConn) clearMetaAccumUsage() {
	c.metaMu.Lock()
	defer c.metaMu.Unlock()
	if c.metaAccum != nil {
		c.metaAccum.Usage = nil
	}
}

// sumPromptUsage adds the counters of two prompts of the same turn. Either side
// may be nil; the inputs are not modified.
func sumPromptUsage(a, b *acp.Usage) *acp.Usage {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	sum := *b
	sum.InputTokens += a.InputTokens
	sum.OutputTokens += a.OutputTokens
	sum.TotalTokens += a.TotalTokens
	sum.CachedReadTokens = sumInt64Ptr(a.CachedReadTokens, b.CachedReadTokens)
	sum.CachedWriteTokens = sumInt64Ptr(a.CachedWriteTokens, b.CachedWriteTokens)
	sum.ThoughtTokens = sumInt64Ptr(a.ThoughtTokens, b.ThoughtTokens)
	return &sum
}

func sumInt64Ptr(a, b *int64) *int64 {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	sum := *a + *b
	return &sum
}

var _ PromptSteerer = (*ACPConn)(nil)
