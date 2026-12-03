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
