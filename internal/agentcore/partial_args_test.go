package agentcore

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"clawbench/internal/agentcore/llm"
	"clawbench/internal/model"
)

func TestPartialToolInputJSON(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{"empty", "", ""},
		{"not json", "not json", ""},
		{"open brace only", "{", ""},
		{"closed string only", `{"command":"ls"}`, `{"command":"ls"}`},
		{"string cut mid-value", `{"command":"cd /home && ls`, `{"command":"cd /home && ls"}`},
		{"key cut mid-value", `{"command":"ls","description":"查看目`, `{"command":"ls","description":"查看目"}`},
		{"key with no value yet", `{"command":"ls","description":`, `{"command":"ls"}`},
		{"value cut after colon", `{"command":"ls","timeout":`, `{"command":"ls"}`},
		{"complete number", `{"command":"ls","timeout":30}`, `{"command":"ls","timeout":30}`},
		{"dangling backslash", `{"command":"ls && echo \"hi\`, `{"command":"ls && echo \"hi"}`},
		{"windows path with trailing escaped backslash", `{"command":"cd C:\\`, `{"command":"cd C:\\"}`},
		{"incomplete nested array is skipped", `{"command":"ls","questions":[{"q":`, `{"command":"ls"}`},
		{"complete nested array kept", `{"command":"ls","questions":[1,2]}`, `{"command":"ls","questions":[1,2]}`},
		{"next key cut inside quoted comma", `{"command":"a,b","desc`, `{"command":"a,b"}`},
		// A cut \uXXXX escape cannot be decoded yet: the field is skipped for
		// this frame and appears on the next one once the escape is complete.
		{"unicode escape cut mid-sequence", `{"command":"ls \u00`, ""},
		{"invalid escape is not decoded", `{"command":"ls \q`, ""},
		{"deep nesting kept when complete", `{"a":{"b":{"c":[1,{"d":"x"}]}}}`, `{"a":{"b":{"c":[1,{"d":"x"}]}}}`},
		{"deep nesting cut is skipped", `{"a":{"b":{"c":`, ""},
		{"long string is kept", `{"command":"` + strings.Repeat("x", 4096), `{"command":"` + strings.Repeat("x", 4096) + `"}`},
		// null carries no displayable field, so it is not forwarded.
		{"bool and null values", `{"ok":true,"nothing":null,"n":1.5}`, `{"n":1.5,"ok":true}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := partialToolInputJSON(tt.raw)
			if got != tt.want {
				t.Fatalf("partialToolInputJSON(%q) = %q, want %q", tt.raw, got, tt.want)
			}
			if got != "" && !json.Valid([]byte(got)) {
				t.Fatalf("the result must always be valid JSON, got %q", got)
			}
		})
	}
}

// TestPartialToolInputJSON_LargeIntegerStaysVerbatim pins that a big integer is
// re-encoded as written: decoding through float64 turned a long id or timeout
// into scientific notation on the card.
func TestPartialToolInputJSON_LargeIntegerStaysVerbatim(t *testing.T) {
	got := partialToolInputJSON(`{"timeout":9007199254740993}`)
	if got != `{"timeout":9007199254740993}` {
		t.Fatalf("large integer must stay verbatim, got %q", got)
	}
}

// fastPartial makes a test accumulator announce on every fragment without
// touching any package-level state (a shared var would race with Run).
func fastPartial(a *roundAccumulator) *roundAccumulator {
	a.partialInterval = 0
	a.partialGlobalGap = 0
	return a
}

// TestRoundAccumulator_StreamsPartialArgs pins the bug this exists for: a call
// announced by tool_start had NO input until the whole model round finished, so
// a round asking for hundreds of calls sat as blank spinning cards for minutes.
// The first complete field must be announced while the arguments still stream.
func TestRoundAccumulator_StreamsPartialArgs(t *testing.T) {
	a := fastPartial(newRoundAccumulator(true))
	ch := make(chan Event, 64)
	r := &runner{ch: ch}
	for _, ev := range []llm.Event{
		callStart(0, "c0", "bash"),
		callDelta(0, `{"description":"`),
		callDelta(0, `查看目录","command":`),
		callDelta(0, `"ls -la"}`),
	} {
		if err := a.apply(ev, r); err != nil {
			t.Fatalf("apply: %v", err)
		}
	}

	var partials []Event
	for len(ch) > 0 {
		ev := <-ch
		if ev.Kind == EventToolArgsPartial {
			partials = append(partials, ev)
		}
	}
	if len(partials) == 0 {
		t.Fatal("no partial argument event was emitted while the arguments streamed")
	}
	last := partials[len(partials)-1]
	if last.ToolCallID != "c0" {
		t.Fatalf("the partial event must name the call, got %q", last.ToolCallID)
	}
	if last.ToolInput != `{"command":"ls -la","description":"查看目录"}` {
		t.Fatalf("the last partial event must carry the readable fields, got %q", last.ToolInput)
	}
	// The final value is still the authoritative one, assembled by result().
	if out := a.result(1); out.calls[0].Arguments != `{"description":"查看目录","command":"ls -la"}` {
		t.Fatalf("the final arguments must stay the raw accumulation, got %q", out.calls[0].Arguments)
	}
}

// TestRoundAccumulator_PartialArgsAreThrottled pins that a large argument blob
// does not produce one frame per fragment.
func TestRoundAccumulator_PartialArgsAreThrottled(t *testing.T) {
	a := newRoundAccumulator(true)
	a.partialInterval = 1 << 62 // effectively never again within the test
	a.partialGlobalGap = 0
	ch := make(chan Event, 64)
	r := &runner{ch: ch}
	_ = a.apply(callStart(0, "c0", "bash"), r)
	for _, frag := range []string{`{"command":"a`, `b`, `c`, `d`, `e"}`} {
		_ = a.apply(callDelta(0, frag), r)
	}
	partials := 0
	for len(ch) > 0 {
		if ev := <-ch; ev.Kind == EventToolArgsPartial {
			partials++
		}
	}
	if partials != 1 {
		t.Fatalf("only the first readable fragment may be announced inside one window, got %d", partials)
	}
}

// TestRoundAccumulator_PartialArgsPerCallThrottle pins that the throttle is per
// call: a second, interleaved call must get its own first frame immediately
// instead of waiting behind the first call's window.
func TestRoundAccumulator_PartialArgsPerCallThrottle(t *testing.T) {
	a := newRoundAccumulator(true)
	a.partialInterval = 1 << 62
	a.partialGlobalGap = 0
	ch := make(chan Event, 64)
	r := &runner{ch: ch}
	_ = a.apply(callStart(0, "c0", "bash"), r)
	_ = a.apply(callStart(1, "c1", "bash"), r)
	_ = a.apply(callDelta(0, `{"command":"one"}`), r)
	_ = a.apply(callDelta(1, `{"command":"two"}`), r)

	got := map[string]bool{}
	for len(ch) > 0 {
		if ev := <-ch; ev.Kind == EventToolArgsPartial {
			got[ev.ToolCallID] = true
		}
	}
	if !got["c0"] || !got["c1"] {
		t.Fatalf("each call must announce its own first frame, got %v", got)
	}
}

// TestRoundAccumulator_PartialArgsShareOneGlobalGap pins the global minimum: two
// calls arriving in the same instant must not both emit (that is what bounds a
// round of hundreds of interleaved calls).
func TestRoundAccumulator_PartialArgsShareOneGlobalGap(t *testing.T) {
	a := newRoundAccumulator(true)
	a.partialInterval = 0
	a.partialGlobalGap = 1 << 62
	ch := make(chan Event, 64)
	r := &runner{ch: ch}
	_ = a.apply(callStart(0, "c0", "bash"), r)
	_ = a.apply(callStart(1, "c1", "bash"), r)
	_ = a.apply(callDelta(0, `{"command":"one"}`), r)
	_ = a.apply(callDelta(1, `{"command":"two"}`), r)

	partials := 0
	for len(ch) > 0 {
		if ev := <-ch; ev.Kind == EventToolArgsPartial {
			partials++
		}
	}
	if partials != 1 {
		t.Fatalf("the global gap must let only one frame out per window, got %d", partials)
	}
}

// TestRoundAccumulator_EmptyCallIDIsStableFromStart pins that a gateway that
// omits the call id yields ONE card: the id is minted when the call starts, so
// the start / partial / args / end frames all carry the same one.
func TestRoundAccumulator_EmptyCallIDIsStableFromStart(t *testing.T) {
	a := fastPartial(newRoundAccumulator(true))
	a.round = 3
	ch := make(chan Event, 64)
	r := &runner{ch: ch}
	_ = a.apply(llm.Event{Kind: llm.KindToolCallStart, ToolCall: &llm.ToolCall{Name: "bash"}}, r)
	_ = a.apply(llm.Event{Kind: llm.KindToolCallDelta, ToolCall: &llm.ToolCall{Arguments: `{"command":"ls"}`}}, r)

	want := "call_3_0"
	var sawStart bool
	for len(ch) > 0 {
		ev := <-ch
		switch ev.Kind {
		case EventToolStart:
			sawStart = true
			if ev.ToolCallID != want {
				t.Fatalf("the start frame must carry the minted id %q, got %q", want, ev.ToolCallID)
			}
		case EventToolArgsPartial:
			if ev.ToolCallID != want {
				t.Fatalf("the partial frame must carry the same id %q, got %q", want, ev.ToolCallID)
			}
		}
	}
	if !sawStart {
		t.Fatal("no start event was emitted")
	}
	if out := a.result(3); out.calls[0].ID != want {
		t.Fatalf("the final call must keep the same id %q, got %q", want, out.calls[0].ID)
	}
}

// TestRun_StreamsPartialArgsBeforeRoundEnds pins the end-to-end shape: the
// partial event arrives BEFORE the model's terminal event of that round, not
// after it.
func TestRun_StreamsPartialArgsBeforeRoundEnds(t *testing.T) {
	client := &scriptedClient{rounds: []func(llm.Request) []llm.Event{
		func(llm.Request) []llm.Event {
			return []llm.Event{
				{Kind: llm.KindToolCallStart, ToolCall: &llm.ToolCall{ID: "c1", Name: "bash"}},
				{Kind: llm.KindToolCallDelta, ToolCall: &llm.ToolCall{Arguments: `{"description":"查看当前目录","command":"ls"}`}},
				{Kind: llm.KindDone},
			}
		},
		textRound("ok"),
	}}

	var partialBeforeArgs bool
	var sawPartial bool
	for ev := range Run(context.Background(), Spec{
		Client: client, Prompt: "ls", WorkDir: t.TempDir(),
		Policy: model.ToolPolicy{Allow: []string{model.CapExec}},
	}) {
		switch ev.Kind {
		case EventToolArgsPartial:
			sawPartial = true
		case EventToolArgs:
			if sawPartial {
				partialBeforeArgs = true
			}
		}
	}
	if !sawPartial {
		t.Fatal("the run must announce partial arguments before the round completes")
	}
	if !partialBeforeArgs {
		t.Fatal("the partial event must precede the final args event")
	}
}
