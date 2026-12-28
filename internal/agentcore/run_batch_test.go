package agentcore

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"clawbench/internal/agentcore/llm"
	"clawbench/internal/agentcore/tools"
	"clawbench/internal/model"
)

// stubTool is a tool whose behavior one test scripts.
//
// It exists because the real tool set cannot express the shapes these tests
// need: a call that blocks until another call has started (to prove the batch is
// concurrent), and a call that ends the batch.
type stubTool struct {
	name string
	run  func(env tools.Env) tools.Result
}

func (s *stubTool) Name() string         { return s.name }
func (s *stubTool) Snippet() string      { return s.name }
func (s *stubTool) Guidelines() []string { return nil }
func (s *stubTool) Spec() tools.Spec     { return tools.Spec{Name: s.name} }

func (s *stubTool) Run(env tools.Env, _ json.RawMessage) tools.Result {
	if s.run == nil {
		return tools.Result{Text: "ok"}
	}
	return s.run(env)
}

// safeStub is a stubTool that declares itself parallel-safe.
type safeStub struct{ *stubTool }

func (safeStub) ParallelSafe() bool { return true }

// batchRunner builds a runner over a fixed tool set, plus the channel its
// events land on.
func batchRunner(list ...tools.Tool) (*runner, chan Event) {
	ch := make(chan Event, 256)
	index := make(map[string]tools.Tool, len(list))
	for _, t := range list {
		index[t.Name()] = t
	}
	return &runner{
		spec:      Spec{Budget: NewTurnBudget()},
		ch:        ch,
		toolIndex: index,
	}, ch
}

// drainEvents reads everything buffered on ch without blocking.
func drainEvents(ch chan Event) []Event {
	var out []Event
	for {
		select {
		case ev := <-ch:
			out = append(out, ev)
		default:
			return out
		}
	}
}

func resultText(res *llm.ToolResult) string {
	var b strings.Builder
	for _, p := range res.Parts {
		b.WriteString(p.Text)
	}
	return b.String()
}

// TestRun_TruncatedRoundRunsNoTool pins the rule that a reply cut off at the
// output cap executes none of the calls it requested.
//
// The arguments of such a call are a prefix that may still parse as valid JSON,
// so a tool would act on half an instruction and report success — a write would
// leave a half-written file behind. The run must instead tell the model to
// re-issue, and the call's card must close (an unclosed card spins forever in
// the UI).
func TestRun_TruncatedRoundRunsNoTool(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "made.txt")

	client := &scriptedClient{rounds: []func(llm.Request) []llm.Event{
		func(llm.Request) []llm.Event {
			return []llm.Event{
				{Kind: llm.KindToolCallStart, ToolCall: &llm.ToolCall{ID: "c1", Name: "write"}},
				{Kind: llm.KindToolCallDelta, ToolCall: &llm.ToolCall{Arguments: `{"path":"made.txt","content":"x"}`}},
				{Kind: llm.KindDone, Truncated: true},
			}
		},
		textRound("re-issued"),
	}}

	terminal, _ := collect(t, Run(context.Background(), Spec{
		Client: client, Prompt: "write the file", WorkDir: root,
		Policy: model.ToolPolicy{Allow: []string{model.CapFSWrite}},
	}))
	if terminal.Kind != EventDone {
		t.Fatalf("expected the run to finish, got %v (%v)", terminal.Kind, terminal.Err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("a truncated round must not run its tool, but %s exists", target)
	}

	if client.roundCount() < 2 {
		t.Fatalf("the model must get a chance to re-issue, rounds = %d", client.roundCount())
	}
	second := client.request(1)
	var texts []string
	for _, m := range second.Messages {
		for _, p := range m.Parts {
			texts = append(texts, p.Text)
			if p.ToolResult != nil {
				for _, rp := range p.ToolResult.Parts {
					texts = append(texts, rp.Text)
				}
			}
		}
	}
	if !strings.Contains(strings.Join(texts, "\n"), "output-token limit") {
		t.Fatalf("the refusal must tell the model why, conversation was: %s", strings.Join(texts, "\n"))
	}
}

// TestExecuteTools_TruncatedBatchClosesCards pins that every refused call still
// reports an end event: the streaming phase already opened a card for it.
func TestExecuteTools_TruncatedBatchClosesCards(t *testing.T) {
	var ran atomic.Int32
	tool := &stubTool{name: "write", run: func(tools.Env) tools.Result {
		ran.Add(1)
		return tools.Result{Text: "ran"}
	}}
	r, ch := batchRunner(tool)

	results := r.executeTools(tools.Env{}, roundOutput{
		calls:     []llm.ToolCall{{ID: "c1", Name: "write", Arguments: `{"path":"a"}`}},
		truncated: true,
	})

	if ran.Load() != 0 {
		t.Fatal("the tool ran despite a truncated round")
	}
	if len(results) != 1 || !results[0].IsError {
		t.Fatalf("expected one error result, got %+v", results)
	}
	var ended bool
	for _, ev := range drainEvents(ch) {
		if ev.Kind == EventToolEnd && ev.ToolCallID == "c1" && ev.ToolIsError {
			ended = true
		}
	}
	if !ended {
		t.Fatal("the refused call must emit a tool_end, or its card never closes")
	}
}

// TestExecuteTools_SequentialBatchAnnouncesEveryCall pins that a sequential
// batch tells the UI what each waiting call will run BEFORE the first one
// starts.
//
// The streaming phase opens a card per call with no arguments, and only the
// first call of a sequential batch runs immediately, so the other cards used to
// sit blank (no command, no file) until their turn came. They must be announced
// as queued instead — and each call's own args event (queued false) must follow,
// or a card that has started running would still say it is waiting.
func TestExecuteTools_SequentialBatchAnnouncesEveryCall(t *testing.T) {
	tool := func(name string) *stubTool {
		return &stubTool{name: name, run: func(tools.Env) tools.Result {
			return tools.Result{Text: name}
		}}
	}
	r, ch := batchRunner(tool("a"), tool("b"), tool("c"))

	r.executeTools(tools.Env{}, roundOutput{calls: []llm.ToolCall{
		{ID: "1", Name: "a", Arguments: `{"command":"one"}`},
		{ID: "2", Name: "b", Arguments: `{"command":"two"}`},
		{ID: "3", Name: "c", Arguments: `{"command":"three"}`},
	}})

	events := drainEvents(ch)

	firstEnd := -1
	for i, ev := range events {
		if ev.Kind == EventToolEnd {
			firstEnd = i
			break
		}
	}
	if firstEnd < 0 {
		t.Fatal("no tool ended")
	}

	queuedAt := map[string]int{}
	for i, ev := range events {
		if ev.Kind != EventToolArgs || !ev.ToolQueued {
			continue
		}
		if i > firstEnd {
			t.Fatalf("call %q was announced as queued only after a call had already finished", ev.ToolCallID)
		}
		queuedAt[ev.ToolCallID] = i
	}
	for _, id := range []string{"1", "2", "3"} {
		if _, ok := queuedAt[id]; !ok {
			t.Fatalf("call %q was never announced as queued: its card stays blank while it waits", id)
		}
	}

	// Every call must also report the transition to running, before its result.
	for _, id := range []string{"1", "2", "3"} {
		started, ended := -1, -1
		for i, ev := range events {
			if ev.ToolCallID != id {
				continue
			}
			if ev.Kind == EventToolArgs && !ev.ToolQueued {
				started = i
			}
			if ev.Kind == EventToolEnd {
				ended = i
			}
		}
		if started < 0 {
			t.Fatalf("call %q never reported that it started; its card would still read as waiting", id)
		}
		if ended < 0 || started > ended {
			t.Fatalf("call %q started after it ended (start=%d end=%d)", id, started, ended)
		}
	}

	// The whole point: the LAST call is announced before the FIRST one finishes.
	if queuedAt["3"] > firstEnd {
		t.Fatal("a waiting call was announced after an earlier call had already ended")
	}
}

// TestExecuteTools_ParallelBatchRunsConcurrently proves the batch actually runs
// at once rather than merely being classified as safe.
//
// The proof is structural, not a timing threshold: each call blocks until BOTH
// have started. A sequential batch deadlocks and fails on the deadline.
func TestExecuteTools_ParallelBatchRunsConcurrently(t *testing.T) {
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	var once sync.Once

	mk := func(name string) tools.Tool {
		return safeStub{&stubTool{name: name, run: func(tools.Env) tools.Result {
			started <- struct{}{}
			<-release
			return tools.Result{Text: name}
		}}}
	}
	r, _ := batchRunner(mk("read"), mk("glob"))

	done := make(chan []*llm.ToolResult, 1)
	go func() {
		done <- r.executeTools(tools.Env{}, roundOutput{calls: []llm.ToolCall{
			{ID: "a", Name: "read"},
			{ID: "b", Name: "glob"},
		}})
	}()

	for range 2 {
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			once.Do(func() { close(release) })
			t.Fatal("the second call never started: the batch ran sequentially")
		}
	}
	close(release)

	results := <-done
	if len(results) != 2 || results[0].CallID != "a" || results[1].CallID != "b" {
		t.Fatalf("results must keep the model's order, got %+v", results)
	}
}

// TestExecuteTools_SequentialWhenAnyToolMutates pins the other half of the
// policy: one mutating call makes the WHOLE batch sequential.
//
// Two edits to the same file interleave, and a command's effect is invisible to
// a read that runs beside it — so the safe thing is to keep the batch in the
// order the model asked for.
func TestExecuteTools_SequentialWhenAnyToolMutates(t *testing.T) {
	var inFlight, peak atomic.Int32
	run := func(name string) func(tools.Env) tools.Result {
		return func(tools.Env) tools.Result {
			n := inFlight.Add(1)
			for {
				old := peak.Load()
				if n <= old || peak.CompareAndSwap(old, n) {
					break
				}
			}
			time.Sleep(30 * time.Millisecond)
			inFlight.Add(-1)
			return tools.Result{Text: name}
		}
	}
	reader := safeStub{&stubTool{name: "read", run: run("read")}}
	writer := &stubTool{name: "edit", run: run("edit")}
	r, _ := batchRunner(reader, writer)

	r.executeTools(tools.Env{}, roundOutput{calls: []llm.ToolCall{
		{ID: "a", Name: "read"},
		{ID: "b", Name: "edit"},
	}})

	if peak.Load() != 1 {
		t.Fatalf("a batch with a mutating call must run one at a time, peak = %d", peak.Load())
	}
}

// TestExecuteTools_StopsBatchWhenBudgetIsSpent pins the early-termination rule
// at its only real producer: the tool budget.
//
// When the first call spends the last slot, the rest of the batch must be
// answered without running — each still needs a result, or the protocol loses
// its call/result pairing. This replaces a version that built the Terminate
// flag by hand: that test stayed green after the budget path stopped setting it,
// which is exactly the kind of tautology a mutation check catches.
func TestExecuteTools_StopsBatchWhenBudgetIsSpent(t *testing.T) {
	var ran atomic.Int32
	tool := func(name string) *stubTool {
		return &stubTool{name: name, run: func(tools.Env) tools.Result {
			ran.Add(1)
			return tools.Result{Text: name}
		}}
	}
	r, ch := batchRunner(tool("a"), tool("b"), tool("c"))
	r.spec.Policy = model.ToolPolicy{MaxToolCalls: 1}

	results := r.executeTools(tools.Env{}, roundOutput{calls: []llm.ToolCall{
		{ID: "1", Name: "a"},
		{ID: "2", Name: "b"},
		{ID: "3", Name: "c"},
	}})

	if ran.Load() != 1 {
		t.Fatalf("only the call the budget could pay for may run, ran = %d", ran.Load())
	}
	if len(results) != 3 {
		t.Fatalf("every call needs a result, got %d", len(results))
	}
	// The call that finds the budget spent reports that, and ends the batch.
	if !results[1].Terminate {
		t.Fatal("the refused call must end the batch, or every remaining call repeats the refusal")
	}
	if !strings.Contains(resultText(results[1]), "budget") {
		t.Fatalf("the refused call must name the budget, got %q", resultText(results[1]))
	}
	// Everything after it is skipped with a shorter explanation.
	if !strings.Contains(resultText(results[2]), "ended the batch") {
		t.Fatalf("the skipped call must say why, got %q", resultText(results[2]))
	}
	// Both refused calls still close their cards, or they spin forever.
	var ended int
	for _, ev := range drainEvents(ch) {
		if ev.Kind == EventToolEnd {
			ended++
		}
	}
	if ended != 3 {
		t.Fatalf("expected three tool_end events, got %d", ended)
	}
}

// TestExecuteTool_ForwardsProgress pins that a tool's progress reports become
// events carrying the output so far.
func TestExecuteTool_ForwardsProgress(t *testing.T) {
	tool := &stubTool{name: "bash", run: func(env tools.Env) tools.Result {
		if env.OnUpdate != nil {
			env.OnUpdate("partial output")
		}
		return tools.Result{Text: "final output"}
	}}
	r, ch := batchRunner(tool)

	r.executeTools(tools.Env{}, roundOutput{calls: []llm.ToolCall{{ID: "c1", Name: "bash"}}})

	var updates []Event
	for _, ev := range drainEvents(ch) {
		if ev.Kind == EventToolUpdate {
			updates = append(updates, ev)
		}
	}
	if len(updates) != 1 {
		t.Fatalf("expected one progress event, got %d", len(updates))
	}
	if updates[0].ToolOutput != "partial output" || updates[0].ToolCallID != "c1" {
		t.Fatalf("progress event carries the wrong payload: %+v", updates[0])
	}
}

// TestEmitUpdate_DoesNotBlock pins that a stalled consumer cannot stall the
// command whose output is being reported.
func TestEmitUpdate_DoesNotBlock(t *testing.T) {
	r := &runner{ch: make(chan Event, 1)} // one slot, already filled below
	r.ch <- Event{Kind: EventToolStart}

	done := make(chan struct{})
	go func() {
		r.emitUpdate(Event{Kind: EventToolUpdate, ToolOutput: "dropped"})
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("emitUpdate blocked on a full channel")
	}
}

// TestExecuteTools_ParallelBatchCannotOverspendBudget pins that the cap holds
// when the whole batch checks it at once. A separate "is it spent?" read and
// "count it" write would let every call of the batch through with one slot
// left.
func TestExecuteTools_ParallelBatchCannotOverspendBudget(t *testing.T) {
	var ran atomic.Int32
	// A start barrier makes every call reach the budget check before any of
	// them returns, so the batch genuinely overlaps.
	started := make(chan struct{}, 8)
	release := make(chan struct{})
	tool := func(name string) *safeStub {
		return &safeStub{&stubTool{name: name, run: func(tools.Env) tools.Result {
			ran.Add(1)
			started <- struct{}{}
			<-release
			return tools.Result{Text: name}
		}}}
	}
	r, _ := batchRunner(tool("a"), tool("b"), tool("c"))
	r.spec.Policy = model.ToolPolicy{MaxToolCalls: 1}

	done := make(chan struct{})
	go func() {
		defer close(done)
		r.executeTools(tools.Env{}, roundOutput{calls: []llm.ToolCall{
			{ID: "1", Name: "a"},
			{ID: "2", Name: "b"},
			{ID: "3", Name: "c"},
		}})
	}()

	// Give the three goroutines a moment to pass (or fail) the reservation.
	time.Sleep(50 * time.Millisecond)
	close(release)
	<-done

	if got := ran.Load(); got != 1 {
		t.Fatalf("budget 1 must buy exactly one call, ran = %d", got)
	}
	if got := r.spec.Budget.ToolCalls(); got != 1 {
		t.Fatalf("ledger = %d, want 1", got)
	}
}

// TestRejectTruncatedCalls_NamesTheBatchSize pins the half of the refusal that
// stops the loop: a model that packed several calls into one reply must be told
// the batch size and that only one call per reply will fit. "Re-issue the call"
// alone made it send the same oversized batch again.
func TestRejectTruncatedCalls_NamesTheBatchSize(t *testing.T) {
	r, _ := batchRunner()
	results := r.rejectTruncatedCalls([]llm.ToolCall{
		{ID: "c1", Name: "task"},
		{ID: "c2", Name: "task"},
		{ID: "c3", Name: "task"},
	})
	if len(results) != 3 {
		t.Fatalf("every call needs a result, got %d", len(results))
	}
	for _, res := range results {
		text := resultText(res)
		if !strings.Contains(text, "3 tool calls") {
			t.Fatalf("the refusal must name the batch size, got %q", text)
		}
		if !strings.Contains(text, "ONE call per reply") {
			t.Fatalf("the refusal must say how to fit, got %q", text)
		}
	}

	single, _ := batchRunner()
	one := single.rejectTruncatedCalls([]llm.ToolCall{{ID: "c1", Name: "task"}})
	if text := resultText(one[0]); !strings.Contains(text, "split the work into smaller steps") {
		t.Fatalf("a single oversized call must be told to split, got %q", text)
	}
}

// TestRun_StopsAfterRepeatedTruncatedToolRounds pins the bound on a model that
// ignores the refusal.
//
// A truncated round with tool calls runs nothing, and the round budget is
// unlimited by default — so a model that keeps re-issuing the same oversized
// batch would spin forever. After maxTruncatedToolRounds the turn ends with its
// own stop reason instead.
func TestRun_StopsAfterRepeatedTruncatedToolRounds(t *testing.T) {
	truncatedCall := func(llm.Request) []llm.Event {
		return []llm.Event{
			{Kind: llm.KindToolCallStart, ToolCall: &llm.ToolCall{ID: "c1", Name: "write"}},
			{Kind: llm.KindToolCallDelta, ToolCall: &llm.ToolCall{Arguments: `{"path":"made.txt","content":"x"}`}},
			{Kind: llm.KindDone, Truncated: true},
		}
	}
	rounds := make([]func(llm.Request) []llm.Event, 0, maxTruncatedToolRounds+1)
	for range maxTruncatedToolRounds + 1 {
		rounds = append(rounds, truncatedCall)
	}
	client := &scriptedClient{rounds: rounds}

	terminal, _ := collect(t, Run(context.Background(), Spec{
		Client: client, Prompt: "write the file", WorkDir: t.TempDir(),
		Policy: model.ToolPolicy{Allow: []string{model.CapFSWrite}},
	}))

	if terminal.Kind != EventDone {
		t.Fatalf("expected the run to finish, got %v (%v)", terminal.Kind, terminal.Err)
	}
	if terminal.StopReason != StopOutputLimit {
		t.Fatalf("stop reason = %q, want %q", terminal.StopReason, StopOutputLimit)
	}
	// maxTruncatedToolRounds refusals, then the closing round. Without the bound
	// the client's extra scripted rounds would all have been consumed.
	if got := client.roundCount(); got != maxTruncatedToolRounds+1 {
		t.Fatalf("rounds = %d, want %d", got, maxTruncatedToolRounds+1)
	}
}

// TestRun_ClosingRoundCapsOutputAndDropsReasoning pins the shape of the closing
// request.
//
// The closing round is the last chance to tell the user what happened. Reusing
// the normal reply budget and the user's reasoning level defeats it: the usual
// reason a turn lands here is that the model spent the whole budget thinking,
// and given the same knobs it does so again, leaving no visible text. The
// closing call therefore asks for a short answer with reasoning switched off,
// while normal rounds keep the configured values.
func TestRun_ClosingRoundCapsOutputAndDropsReasoning(t *testing.T) {
	truncatedCall := func(llm.Request) []llm.Event {
		return []llm.Event{
			{Kind: llm.KindToolCallStart, ToolCall: &llm.ToolCall{ID: "c1", Name: "write"}},
			{Kind: llm.KindToolCallDelta, ToolCall: &llm.ToolCall{Arguments: `{"path":"made.txt","content":"x"}`}},
			{Kind: llm.KindDone, Truncated: true},
		}
	}
	rounds := make([]func(llm.Request) []llm.Event, 0, maxTruncatedToolRounds+1)
	for range maxTruncatedToolRounds + 1 {
		rounds = append(rounds, truncatedCall)
	}
	client := &scriptedClient{rounds: rounds}

	terminal, _ := collect(t, Run(context.Background(), Spec{
		Client: client, Prompt: "write the file", WorkDir: t.TempDir(),
		Policy:          model.ToolPolicy{Allow: []string{model.CapFSWrite}},
		MaxOutputTokens: 16000,
		ThinkingEffort:  "high",
	}))
	if terminal.Kind != EventDone {
		t.Fatalf("expected the run to finish, got %v (%v)", terminal.Kind, terminal.Err)
	}

	first := client.request(0)
	if first.MaxOutputTokens != 16000 || first.ReasoningEffort != "high" {
		t.Fatalf("normal round knobs = %d/%q, want the configured 16000/high",
			first.MaxOutputTokens, first.ReasoningEffort)
	}

	last := client.request(client.roundCount() - 1)
	if last.MaxOutputTokens != closingRoundMaxTokens {
		t.Fatalf("closing round max tokens = %d, want %d", last.MaxOutputTokens, closingRoundMaxTokens)
	}
	if last.ReasoningEffort != "" {
		t.Fatalf("closing round reasoning = %q, want it switched off", last.ReasoningEffort)
	}
	if len(last.Tools) != 0 {
		t.Fatalf("closing round declared %d tools, want none", len(last.Tools))
	}
}

// TestRun_InvalidArgumentsNeverReachTheTool pins the pre-execution schema
// check: a misspelled argument key is refused before the tool runs, with a
// message naming the offending field, so the model can correct itself.
//
// The case this exists for: write called with {"path","fileContent"} decoded
// with Content == "" and overwrote the file with zero bytes, reporting success.
func TestRun_InvalidArgumentsNeverReachTheTool(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "a.txt")
	writeFile(t, root, "original content")

	client := &scriptedClient{rounds: []func(llm.Request) []llm.Event{
		toolRound("c1", "write", `{"path":"a.txt","fileContent":"new"}`),
		textRound("fixed"),
	}}
	terminal, _ := collect(t, Run(context.Background(), Spec{
		Client: client, Prompt: "write a.txt", WorkDir: root,
		Policy: model.ToolPolicy{Allow: []string{model.CapFSWrite}},
	}))
	if terminal.Kind != EventDone {
		t.Fatalf("expected the run to finish, got %v (%v)", terminal.Kind, terminal.Err)
	}
	body, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "original content" {
		t.Fatalf("a refused call must not touch the file, got %q", body)
	}

	second := client.request(1)
	var texts []string
	for _, m := range second.Messages {
		for _, p := range m.Parts {
			if p.ToolResult != nil {
				for _, rp := range p.ToolResult.Parts {
					texts = append(texts, rp.Text)
				}
			}
		}
	}
	joined := strings.Join(texts, "\n")
	if !strings.Contains(joined, "fileContent: unknown argument") {
		t.Fatalf("the refusal must name the misspelled key, got %q", joined)
	}
	if !strings.Contains(joined, "content: required argument is missing") {
		t.Fatalf("the refusal must name the missing required key, got %q", joined)
	}
}

// TestRun_ValidArgumentsStillReachTheTool guards the other side: the check must
// not refuse a well-formed call.
func TestRun_ValidArgumentsStillReachTheTool(t *testing.T) {
	root := t.TempDir()
	client := &scriptedClient{rounds: []func(llm.Request) []llm.Event{
		toolRound("c1", "write", `{"path":"made.txt","content":"hello"}`),
		textRound("done"),
	}}
	terminal, _ := collect(t, Run(context.Background(), Spec{
		Client: client, Prompt: "write", WorkDir: root,
		Policy: model.ToolPolicy{Allow: []string{model.CapFSWrite}},
	}))
	if terminal.Kind != EventDone {
		t.Fatalf("expected the run to finish, got %v (%v)", terminal.Kind, terminal.Err)
	}
	body, err := os.ReadFile(filepath.Join(root, "made.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "hello" {
		t.Fatalf("a valid call must run, got %q", body)
	}
}
