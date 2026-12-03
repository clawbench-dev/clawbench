package service

import "testing"

// The IM card streams raw assistant text, so <clawbench-deliver-result> would
// otherwise be visible in the card even though the finalized answer strips it.
// These tests pin the wrapper removal, including tags split across deltas.
func TestDeliveryTagStreamFilter(t *testing.T) {
	t.Run("wrapper removed inner text kept", func(t *testing.T) {
		f := &deliveryTagStreamFilter{}
		got := f.push(`before <clawbench-deliver-result files="/tmp/a.png">result body</clawbench-deliver-result> after`)
		if got != "before result body after" {
			t.Fatalf("filtered = %q", got)
		}
	})

	t.Run("tag split across deltas", func(t *testing.T) {
		f := &deliveryTagStreamFilter{}
		var out string
		for _, part := range []string{
			"hello <claw", "bench-deliver-re", "sult>body</clawbench-", "deliver-result> done",
		} {
			out += f.push(part)
		}
		out += f.flush()
		if out != "hello body done" {
			t.Fatalf("filtered = %q", out)
		}
	})

	t.Run("ordinary text with a lone less-than survives", func(t *testing.T) {
		f := &deliveryTagStreamFilter{}
		got := f.push("a < b then c") + f.flush()
		if got != "a < b then c" {
			t.Fatalf("filtered = %q", got)
		}
	})

	t.Run("malformed tag is left verbatim", func(t *testing.T) {
		f := &deliveryTagStreamFilter{}
		got := f.push("text <clawbench-deliver-result unclosed") + f.flush()
		if got != "text <clawbench-deliver-result unclosed" {
			t.Fatalf("filtered = %q", got)
		}
	})

	t.Run("multiple tags", func(t *testing.T) {
		f := &deliveryTagStreamFilter{}
		got := f.push("<clawbench-deliver-result>one</clawbench-deliver-result> mid <clawbench-deliver-result>two</clawbench-deliver-result>")
		if got != "one mid two" {
			t.Fatalf("filtered = %q", got)
		}
	})
}

// The ask-question payload is JSON for the card, never for a human: the whole
// span is dropped from both the live Web bubble and the IM card.
func TestDeliveryTagStreamFilter_AskQuestionDropped(t *testing.T) {
	t.Run("whole span removed", func(t *testing.T) {
		f := &deliveryTagStreamFilter{dropAsk: true}
		got := f.push(`before <clawbench-ask-question>{"questions":[{"question":"q"}]}</clawbench-ask-question> after`)
		if got != "before  after" {
			t.Fatalf("filtered = %q", got)
		}
	})

	t.Run("span split across deltas", func(t *testing.T) {
		f := &deliveryTagStreamFilter{dropAsk: true}
		var out string
		for _, part := range []string{
			"a <clawbench-ask-", "question>{\"questions\":", "[1]}</clawbench-", "ask-question> b",
		} {
			out += f.push(part)
		}
		out += f.flush()
		if out != "a  b" {
			t.Fatalf("filtered = %q", out)
		}
	})

	t.Run("unclosed span is released on flush", func(t *testing.T) {
		f := &deliveryTagStreamFilter{dropAsk: true}
		got := f.push("x <clawbench-ask-question>{\"q\":1}") + f.flush()
		if got != "x {\"q\":1}" {
			t.Fatalf("unclosed ask payload must not vanish, got %q", got)
		}
	})

	t.Run("delivery and ask in one stream", func(t *testing.T) {
		f := &deliveryTagStreamFilter{dropAsk: true}
		got := f.push(`<clawbench-ask-question>{"q":1}</clawbench-ask-question><clawbench-deliver-result>body</clawbench-deliver-result>`)
		if got != "body" {
			t.Fatalf("filtered = %q", got)
		}
	})
}

// The Web sink must KEEP the ask tag: the frontend parses it to render the live
// ask card. Only the delivery wrapper is removed there.
func TestDeliveryTagStreamFilter_AskKeptOnWeb(t *testing.T) {
	f := &deliveryTagStreamFilter{}
	got := f.push(`before <clawbench-ask-question>{"q":1}</clawbench-ask-question> after`)
	if got != `before <clawbench-ask-question>{"q":1}</clawbench-ask-question> after` {
		t.Fatalf("the Web sink must keep the ask tag verbatim, got %q", got)
	}
}
