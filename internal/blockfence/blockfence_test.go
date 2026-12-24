package blockfence

import (
	"strings"
	"testing"
)

func schedBlk(payload string) string { return "\n```cb-schedule\n" + payload + "\n```\n" }
func cardBlk(payload string) string  { return "\n```cb-card\n" + payload + "\n```\n" }

func TestScanReadsNameAndData(t *testing.T) {
	ms := Scan("前文\n"+schedBlk(`{"schedule":"group-mention","data":{"targets":["A"],"text":"hi"}}`)+"\n后文", ScheduleLanguage)
	if len(ms) != 1 {
		t.Fatalf("want 1 block, got %d", len(ms))
	}
	b := ms[0]
	if !b.Valid || b.Name != SchedGroupMention || !strings.Contains(string(b.Data), `"targets"`) {
		t.Fatalf("block=%+v", b)
	}
	if !strings.HasPrefix(b.Raw, "```cb-schedule") {
		t.Fatalf("raw=%q", b.Raw)
	}
}

// The two languages must not read each other: a cb-card never answers as a
// schedule signal and a cb-schedule never becomes a declared card.
func TestScanDoesNotCrossLanguages(t *testing.T) {
	card := cardBlk(`{"card":"todo","data":{"id":1}}`)
	if got := Scan(card, ScheduleLanguage); len(got) != 0 {
		t.Fatalf("a cb-card block must not be read as a schedule signal: %+v", got)
	}
	sched := schedBlk(`{"schedule":"group-end"}`)
	if got := Scan(sched, CardLanguage); len(got) != 0 {
		t.Fatalf("a cb-schedule block must not be read as a card: %+v", got)
	}
	// A cb-card block whose JSON uses the other key is invalid, not read.
	mixed := cardBlk(`{"schedule":"group-end"}`)
	ms := Scan(mixed, CardLanguage)
	if len(ms) != 1 || ms[0].Valid || ms[0].Name != "" {
		t.Fatalf("cb-card with a schedule key must be invalid: %+v", ms)
	}
}

func TestScanFenceRules(t *testing.T) {
	cases := []struct {
		name, text string
		want       int
	}{
		{"tilde fence", "~~~cb-schedule\n{}\n~~~", 1},
		{"four backticks", "````cb-schedule\n{}\n````", 1},
		{"info string extra word", "```cb-schedule x\n{}\n```", 1},
		{"case insensitive", "```CB-Schedule\n{}\n```", 1},
		{"wrong language word", "```cb-schedulex\n{}\n```", 0},
		{"inline code span", "```cb-schedule x```\n{}", 0},
		{"three-space indent opens", "   ```cb-schedule\n   {}\n   ```", 1},
		{"list item opens", "- ```cb-schedule\n  {}\n  ```", 1},
		{"blockquote not read", "> ```cb-schedule\n> {}\n> ```", 0},
		{"indented code not read", "    ```cb-schedule\n    {}\n    ```", 0},
		{"nested in another fence", "````markdown\n```cb-schedule\n{}\n```\n````", 0},
		{"unclosed runs to end", "```cb-schedule\n{}", 1},
	}
	for _, tc := range cases {
		if got := len(Scan(tc.text, ScheduleLanguage)); got != tc.want {
			t.Errorf("%s: got %d blocks, want %d", tc.name, got, tc.want)
		}
	}
}

func TestScanMalformedSalvagesName(t *testing.T) {
	b := Scan("```cb-schedule\n{\"schedule\":\"group-end\"\n```", ScheduleLanguage)
	if len(b) != 1 || b[0].Valid || b[0].Name != SchedGroupEnd {
		t.Fatalf("got %+v", b)
	}
	extra := Scan(schedBlk(`{"schedule":"group-end","title":"x"}`), ScheduleLanguage)
	if len(extra) != 1 || extra[0].Valid || extra[0].Name != SchedGroupEnd {
		t.Fatalf("extra field: got %+v", extra)
	}
	badData := Scan(schedBlk(`{"schedule":"group-end","data":[1]}`), ScheduleLanguage)
	if len(badData) != 1 || badData[0].Valid {
		t.Fatalf("non-object data must be invalid: %+v", badData)
	}
}

func TestReplace(t *testing.T) {
	text := "a\n" + schedBlk(`{"schedule":"group-end"}`) + "b\n" + schedBlk(`{"schedule":"other"}`) + "c"
	rep := Replace(text, ScheduleLanguage, func(b Block) bool { return b.Name == "other" }, func(Block) string { return "X" })
	if !strings.Contains(rep, "X") || strings.Contains(rep, "other") || !strings.Contains(rep, "group-end") {
		t.Fatalf("replace got %q", rep)
	}
}
