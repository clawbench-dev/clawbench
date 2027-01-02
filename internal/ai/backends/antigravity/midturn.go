package antigravity

import (
	"context"

	"clawbench/internal/ai"
)

// ---------------------------------------------------------------------------
// Antigravity mid-turn injection policy (a second session/prompt)
// ---------------------------------------------------------------------------
//
// `agy acp` has no steering method: `_session/steering` answers -32601. Its own
// release notes describe the mechanism instead — "steering a running turn by
// sending another prompt". The running prompt then answers end_turn at once and
// the new one carries the rest of the turn, which is why the transport must
// support the hand-over (ai.PromptSteerer) rather than just send a request.
//
// Nothing is echoed where the message entered the turn, so the injected message
// MERGES into the running reply (MidTurnSplitsReply=false).
//
// Verified against agy 1.6.7 by TestAntigravityMidTurnE2E
// (internal/ai/acp_prompt_chain_integration_test.go).

type midTurnInjector struct{}

var midTurn ai.MidTurnInjector = midTurnInjector{}

// Inject places req.Content into the running turn. It declines when no turn is
// running or agy refused the prompt; the caller then keeps the message queued.
func (midTurnInjector) Inject(
	ctx context.Context,
	transport ai.RawRPCTransport,
	req ai.MidTurnInjectRequest,
) (ai.MidTurnInjectResult, error) {
	steerer, ok := transport.(ai.PromptSteerer)
	if !ok {
		return ai.MidTurnInjectResult{Reason: "unsupported"}, nil
	}
	if transport.AcpSessionID() == "" || !transport.PromptInFlight() {
		return ai.MidTurnInjectResult{Reason: "idle"}, nil
	}
	joined, err := steerer.SteerPrompt(ctx, req.Content)
	if err != nil {
		return ai.MidTurnInjectResult{Reason: "error"}, err
	}
	if !joined {
		return ai.MidTurnInjectResult{Reason: "idle"}, nil
	}
	return ai.MidTurnInjectResult{Injected: true}, nil
}
