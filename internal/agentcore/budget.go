package agentcore

import "sync"

// TurnBudget is the spend ledger shared by one turn and every sub-agent it
// spawns.
//
// Sharing is the point: a per-loop budget would let four sub-agents each spend
// the user's MaxRounds, so a cap set to stop a runaway turn would multiply
// instead of binding. Rounds and tool calls are counted here, and the
// sub-agent cap lives here too so a child cannot reset it.
//
// The mutex is not a formality: parallel sub-agents call these from their own
// goroutines against ONE shared ledger, so every read-modify-write here has to
// be a single locked step.
type TurnBudget struct {
	mu        sync.Mutex
	rounds    int
	toolCalls int
	subagents int
}

// NewTurnBudget creates an empty ledger.
func NewTurnBudget() *TurnBudget { return &TurnBudget{} }

// TakeRound reserves one model round and returns its 1-based ordinal. It
// reports false when the cap is reached (a limit of zero means unlimited).
//
// The check and the increment share one lock because parallel sub-agents call
// this from their own goroutines against the same ledger: a separate "is the
// cap spent?" read followed by AddRound lets every child in flight pass the
// check and overshoot MaxRounds. Same reasoning as TakeToolCall.
//
// The ordinal is also the tool-call id prefix for gateways that omit ids (see
// roundAccumulator.result), so sharing it keeps parent and child ids from
// colliding.
func (b *TurnBudget) TakeRound(limit int) (int, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if limit > 0 && b.rounds >= limit {
		return 0, false
	}
	b.rounds++
	return b.rounds, true
}

// AddRound counts one model round and returns its 1-based ordinal, ignoring
// any cap.
//
// Only for the rounds that run ABOVE the cap by design: the hand-off round that
// closes a budget-stopped turn, and the round that answers a message injected
// mid-turn. Everything on the normal path reserves through TakeRound.
//
// The ordinal is also the tool-call id prefix for gateways that omit ids (see
// roundAccumulator.result), so sharing it keeps parent and child ids from
// colliding.
func (b *TurnBudget) AddRound() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.rounds++
	return b.rounds
}

// AddToolCall counts one tool invocation.
func (b *TurnBudget) AddToolCall() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.toolCalls++
}

// TakeToolCall reserves one tool invocation and reports whether the budget
// allowed it. A limit of zero means unlimited.
//
// The check and the increment share one lock because a parallel batch calls
// this from several goroutines at once: separate "is it spent?" and "count it"
// steps would let every call in the batch pass the check and overshoot the cap.
func (b *TurnBudget) TakeToolCall(limit int) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if limit > 0 && b.toolCalls >= limit {
		return false
	}
	b.toolCalls++
	return true
}

// TakeSubagent reserves one sub-agent slot and returns its 1-based ordinal.
//
// It reports false when the cap is reached. A limit of zero means unlimited,
// matching MaxRounds and MaxToolCalls. A refused reservation must not count:
// the model may keep asking after being told no, and each refusal would
// otherwise push the cap further away.
func (b *TurnBudget) TakeSubagent(limit int) (int, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if limit > 0 && b.subagents >= limit {
		return 0, false
	}
	b.subagents++
	return b.subagents, true
}

// Rounds reports the model calls spent so far.
func (b *TurnBudget) Rounds() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.rounds
}

// ToolCalls reports the tool invocations spent so far.
func (b *TurnBudget) ToolCalls() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.toolCalls
}
