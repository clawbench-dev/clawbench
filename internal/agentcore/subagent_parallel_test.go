package agentcore

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"clawbench/internal/agentcore/llm"
	"clawbench/internal/agentcore/tools"
	"clawbench/internal/model"
)

// gateArrival is one model call that has reached the client: the prompt it
// carries, and the prompt-cache key (Spec.SessionID, i.e. "<parent>/sub-N")
// it was sent under.
type gateArrival struct {
	prompt    string
	sessionID string
}

// gateClient is a model client that reports every call it receives and then
// waits to be let through.
//
// It is how the parallel tests prove concurrency WITHOUT a timing threshold:
// two children can only both arrive if they really run at the same time — a
// sequential batch parks the first one on the gate and the second never
// reaches it. Each call is let through individually (one token on release), so
// a capped fan-out can be verified slot by slot.
type gateClient struct {
	arrived chan gateArrival // one signal per model call
	release chan struct{}    // one token lets the next waiting call answer
	usage   llm.Usage
}

func newGateClient() *gateClient {
	return &gateClient{
		arrived: make(chan gateArrival, 16),
		release: make(chan struct{}, 16),
		usage:   llm.Usage{InputTokens: 10, OutputTokens: 5},
	}
}

func (c *gateClient) Model() string        { return "gate" }
func (c *gateClient) SupportsVision() bool { return false }

func (c *gateClient) Stream(ctx context.Context, req llm.Request) (<-chan llm.Event, error) {
	prompt := ""
	if len(req.Messages) > 0 && len(req.Messages[0].Parts) > 0 {
		prompt = req.Messages[0].Parts[0].Text
	}
	c.arrived <- gateArrival{prompt: prompt, sessionID: req.SessionID}

	ch := make(chan llm.Event, 8)
	go func() {
		defer close(ch)
		select {
		case <-c.release:
		case <-ctx.Done():
			ch <- llm.Event{Kind: llm.KindError, Err: ctx.Err()}
			return
		}
		u := c.usage
		ch <- llm.Event{Kind: llm.KindText, Text: "report:" + prompt}
		ch <- llm.Event{Kind: llm.KindUsage, Usage: &u}
		ch <- llm.Event{Kind: llm.KindDone}
	}()
	return ch, nil
}

// waitArrival waits for one model call to start, or fails.
func waitArrival(t *testing.T, c *gateClient) gateArrival {
	t.Helper()
	select {
	case a := <-c.arrived:
		return a
	case <-time.After(5 * time.Second):
		t.Fatal("no sub-agent reached its model call in time")
		return gateArrival{}
	}
}

// noArrival fails when a model call started that should still be waiting for a
// slot.
//
// It is a bounded NEGATIVE check (50 ms), not a proof of absence: it can only
// miss a bug, never invent one. 50 ms is enough because the bug it looks for
// would show up at once — a goroutine that starts without waiting for a slot
// has nothing to wait for — so the window only has to cover one goroutine
// getting scheduled.
func noArrival(t *testing.T, c *gateClient) {
	t.Helper()
	select {
	case a := <-c.arrived:
		t.Fatalf("a sub-agent started while the concurrency cap was full (prompt %q)", a.prompt)
	case <-time.After(50 * time.Millisecond):
	}
}

// taskCall builds one `task` tool call request.
func taskCall(id, prompt string) llm.ToolCall {
	args, _ := json.Marshal(map[string]string{"description": id, "prompt": prompt})
	return llm.ToolCall{ID: id, Name: taskToolName, Arguments: string(args)}
}

// subagentBatchRunner builds a runner whose only tool is task, over client,
// under policy, plus the channel its events land on.
func subagentBatchRunner(client llm.Client, policy model.ToolPolicy) (*runner, chan Event) {
	ch := make(chan Event, 512)
	r := &runner{
		spec: Spec{
			Client: client,
			Policy: policy,
			Budget: NewTurnBudget(),
		},
		ch: ch,
	}
	r.toolIndex = map[string]tools.Tool{taskToolName: &taskTool{r: r}}
	return r, ch
}

// drainInBackground consumes the runner's events so no emit can block the
// batch under test.
func drainInBackground(ch chan Event) func() {
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-ch:
			case <-stop:
				return
			}
		}
	}()
	return func() { close(stop) }
}

// TestTaskTool_IsParallelSafe pins the declaration itself, and that a batch of
// two task calls is classified as parallel.
func TestTaskTool_IsParallelSafe(t *testing.T) {
	r, _ := subagentBatchRunner(&gateClient{}, model.ToolPolicy{Allow: []string{model.CapFSRead}})
	if !r.batchParallelSafe([]llm.ToolCall{taskCall("a", "p1"), taskCall("b", "p2")}) {
		t.Fatal("a batch of two task calls must be allowed to run at once")
	}
	// One mutating call still makes the whole batch sequential.
	r.toolIndex["edit"] = &stubTool{name: "edit"}
	if r.batchParallelSafe([]llm.ToolCall{taskCall("a", "p1"), {ID: "e", Name: "edit"}}) {
		t.Fatal("a batch with a mutating call must stay sequential")
	}
}

// TestExecuteTools_SubagentBatchRunsConcurrently proves two task calls in one
// batch really run at the same time — and that nothing is announced as queued
// when the cap allows both.
func TestExecuteTools_SubagentBatchRunsConcurrently(t *testing.T) {
	client := newGateClient()
	r, ch := subagentBatchRunner(client, model.ToolPolicy{Allow: []string{model.CapFSRead}})

	done := make(chan []*llm.ToolResult, 1)
	go func() {
		done <- r.executeTools(tools.Env{Ctx: context.Background()}, roundOutput{calls: []llm.ToolCall{
			taskCall("a", "find the file"),
			taskCall("b", "find the test"),
		}})
	}()

	// Both children must reach their model call BEFORE either is released: a
	// sequential batch would park the first child on the gate and never start
	// the second.
	waitArrival(t, client)
	waitArrival(t, client)
	client.release <- struct{}{}
	client.release <- struct{}{}

	results := <-done
	if len(results) != 2 || results[0].CallID != "a" || results[1].CallID != "b" {
		t.Fatalf("results must keep the model's order, got %+v", results)
	}
	if !strings.Contains(resultText(results[0]), "report:find the file") {
		t.Fatalf("each call must get its own child's report, got %q", resultText(results[0]))
	}
	if !strings.Contains(resultText(results[1]), "report:find the test") {
		t.Fatalf("each call must get its own child's report, got %q", resultText(results[1]))
	}
	// Both fit under the cap, so neither card may be painted as waiting.
	for _, ev := range drainEvents(ch) {
		if ev.Kind == EventToolArgs && ev.ToolQueued {
			t.Fatalf("no call may be queued when the cap allows both, got %+v", ev)
		}
	}
}

// TestExecuteTools_SubagentFanOutFollowsRequestOrder pins WHICH calls of a batch
// become sub-agents when the per-turn cap (MaxSubagents) is reached: the model
// wrote them in an order and that order decides.
//
// Taking the slot inside each goroutine made the refused call — and the child
// ordinal, which is also its prompt-cache key — depend on goroutine scheduling:
// with a cap of two, a batch of three could refuse the FIRST request and run
// the last two, and the same task could land on "<parent>/sub-1" or "/sub-2"
// from run to run.
func TestExecuteTools_SubagentFanOutFollowsRequestOrder(t *testing.T) {
	client := newGateClient()
	policy := model.ToolPolicy{Allow: []string{model.CapFSRead}, MaxSubagents: 2}
	r, ch := subagentBatchRunner(client, policy)
	r.spec.SessionID = "parent"
	stop := drainInBackground(ch)
	defer stop()

	done := make(chan []*llm.ToolResult, 1)
	go func() {
		done <- r.executeTools(tools.Env{Ctx: context.Background()}, roundOutput{calls: []llm.ToolCall{
			taskCall("a", "one"),
			taskCall("b", "two"),
			taskCall("c", "three"),
		}})
	}()

	keys := map[string]string{}
	for range 2 {
		a := waitArrival(t, client)
		keys[a.prompt] = a.sessionID
	}
	client.release <- struct{}{}
	client.release <- struct{}{}

	results := <-done
	if len(results) != 3 {
		t.Fatalf("expected one result per call, got %d", len(results))
	}
	if keys["one"] != "parent/sub-1" || keys["two"] != "parent/sub-2" {
		t.Fatalf("the first two calls must take ordinals 1 and 2 in request order, got %v", keys)
	}
	if _, ran := keys["three"]; ran {
		t.Fatal("the third call must be refused, but it reached the model")
	}
	if !results[2].IsError || !strings.Contains(resultText(results[2]), "2 sub-agents") {
		t.Fatalf("the third call must be refused by the fan-out cap, got %+v", results[2])
	}
	if results[0].IsError || results[1].IsError {
		t.Fatalf("the first two calls must run, got %+v / %+v", results[0], results[1])
	}
}

// TestExecuteTools_SubagentConcurrencyCapQueuesTheRest pins the cap: with one
// slot, the second task waits (and its card says so) until the first finishes.
func TestExecuteTools_SubagentConcurrencyCapQueuesTheRest(t *testing.T) {
	client := newGateClient()
	policy := model.ToolPolicy{Allow: []string{model.CapFSRead}, MaxParallelSubagents: 1}
	r, ch := subagentBatchRunner(client, policy)

	done := make(chan []*llm.ToolResult, 1)
	go func() {
		done <- r.executeTools(tools.Env{Ctx: context.Background()}, roundOutput{calls: []llm.ToolCall{
			taskCall("a", "first"),
			taskCall("b", "second"),
		}})
	}()

	waitArrival(t, client)
	// The waiting call must be announced as queued while it is still parked.
	queued := waitQueued(t, ch, "b")
	if queued.ToolName != taskToolName {
		t.Fatalf("expected the queued event to name the task tool, got %q", queued.ToolName)
	}
	if !strings.Contains(queued.ToolInput, "second") {
		t.Fatalf("the queued card must show what it will run, got %q", queued.ToolInput)
	}
	noArrival(t, client)

	// Letting the first child through frees the slot for the second.
	client.release <- struct{}{}
	waitArrival(t, client)
	client.release <- struct{}{}

	if results := <-done; len(results) != 2 {
		t.Fatalf("expected one result per call, got %d", len(results))
	}
}

// waitQueued reads events until the queued args event for callID shows up.
func waitQueued(t *testing.T, ch chan Event, callID string) Event {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case ev := <-ch:
			if ev.Kind == EventToolArgs && ev.ToolQueued && ev.ToolCallID == callID {
				return ev
			}
		case <-deadline:
			t.Fatalf("no queued announcement for %q", callID)
			return Event{}
		}
	}
}

// TestSubagent_ParallelUsageIsSummed pins the ledger under concurrency: every
// child's tokens must land in the parent's total, with none lost to a
// simultaneous write. Run with -race, this is also the guard on the lock.
func TestSubagent_ParallelUsageIsSummed(t *testing.T) {
	client := newGateClient()
	r, ch := subagentBatchRunner(client, model.ToolPolicy{Allow: []string{model.CapFSRead}})
	stop := drainInBackground(ch)
	defer stop()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		r.executeTools(tools.Env{Ctx: context.Background()}, roundOutput{calls: []llm.ToolCall{
			taskCall("a", "p1"),
			taskCall("b", "p2"),
			taskCall("c", "p3"),
		}})
	}()

	waitArrival(t, client)
	waitArrival(t, client)
	waitArrival(t, client)
	for range 3 {
		client.release <- struct{}{}
	}
	wg.Wait()

	total := r.usageTotal()
	if total.InputTokens != 30 || total.OutputTokens != 15 {
		t.Fatalf("every child's spend must be summed once, got in=%d out=%d",
			total.InputTokens, total.OutputTokens)
	}
}

// TestTurnBudget_TakeRoundIsAtomic pins the reservation: under concurrent
// callers exactly `limit` rounds are handed out, with distinct ordinals.
func TestTurnBudget_TakeRoundIsAtomic(t *testing.T) {
	const limit, callers = 5, 40
	b := NewTurnBudget()

	var (
		wg      sync.WaitGroup
		granted atomic.Int32
		mu      sync.Mutex
		seen    = map[int]bool{}
	)
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			round, ok := b.TakeRound(limit)
			if !ok {
				return
			}
			granted.Add(1)
			mu.Lock()
			if seen[round] {
				t.Errorf("round ordinal %d handed out twice", round)
			}
			seen[round] = true
			mu.Unlock()
		}()
	}
	wg.Wait()

	if granted.Load() != limit {
		t.Fatalf("exactly %d rounds may be granted, got %d", limit, granted.Load())
	}
	if _, ok := b.TakeRound(limit); ok {
		t.Fatal("the cap must refuse the next round")
	}
	// ONE ledger, taken many times: a fresh budget each iteration would only
	// prove that the first round of an unlimited budget is grantable.
	unlimited := NewTurnBudget()
	for i := range 10 {
		if _, ok := unlimited.TakeRound(0); !ok {
			t.Fatalf("zero must mean unlimited, refused at %d", i+1)
		}
	}
}

// TestTaskTool_PromptTeachesParallelAndSerialChoice pins the instructions the
// model decides by: the tool must say that several independent tasks go in ONE
// reply, and that a dependent one goes alone.
func TestTaskTool_PromptTeachesParallelAndSerialChoice(t *testing.T) {
	tool := &taskTool{}
	guidelines := strings.Join(tool.Guidelines(), "\n")
	if !strings.Contains(guidelines, "at the same time") {
		t.Fatalf("the guidelines must say independent tasks run at the same time, got %q", guidelines)
	}
	if !strings.Contains(guidelines, "ONE task, wait for its report") {
		t.Fatalf("the guidelines must say a dependent task goes alone, got %q", guidelines)
	}
	if !strings.Contains(tool.Spec().Description, "SAME reply") {
		t.Fatalf("the tool description must mention delegating several in one reply, got %q", tool.Spec().Description)
	}
	if !strings.Contains(subagentRole, "at the same time") {
		t.Fatalf("the sub-agent role must warn about siblings working at the same time, got %q", subagentRole)
	}
}
