package grouprouting

import (
	"reflect"
	"strings"
	"testing"
)

// 块写法：一个 cb-schedule 围栏 + 一个 JSON 对象（card + data）。本文件钉住 Go 侧
// 的解析与剥离语义；与 web/src/utils/groupRouting.ts 的逐条对等由
// testdata/parity_corpus.json 双端测试保证。

func blk(s string) string { return "```cb-schedule\n" + s + "\n```" }

func mention(data string) string {
	return blk(`{"schedule":"group-mention","data":` + data + `}`)
}

var (
	groupEnd      = blk(`{"schedule":"group-end"}`)
	goalSatisfied = blk(`{"schedule":"goal-satisfied"}`)
)

// 大小写围栏（CB-SCHEDULE）必须两端一致：解析认（围栏规则大小写不敏感），
// 剥离侧预筛也必须大小写不敏感（否则已解析的密送块在注入边界漏出）。
func TestUppercaseFenceStripAndParse(t *testing.T) {
	text := "前\n```CB-SCHEDULE\n{\"schedule\":\"group-mention\",\"data\":{\"targets\":[\"A\"],\"private\":true,\"text\":\"SECRET\"}}\n```\n后"
	if r := Parse(text); !r.Found || len(r.Bcc) != 1 {
		t.Fatalf("uppercase fence must parse as a mention: %+v", r)
	}
	if got := StripProtocolTags(text); strings.Contains(got, "SECRET") {
		t.Fatalf("uppercase fence must strip fail-closed, got %q", got)
	}
	if got := StripGoalSatisfied("结论\n```CB-SCHEDULE\n{\"schedule\":\"goal-satisfied\"}\n```"); got != "结论" {
		t.Fatalf("uppercase goal-satisfied must be stripped, got %q", got)
	}
}

// targets 里出现非字符串项（null / 数字）整块判非法——TS 端同样是 typeof !== 'string'。
func TestTargetsNonStringEntryNotParsed(t *testing.T) {
	for _, data := range []string{`{"targets":["A",null],"text":"x"}`, `{"targets":["A",1],"text":"x"}`} {
		if r := Parse(mention(data)); r.Found {
			t.Errorf("non-string target entry must be malformed: %s → %+v", data, r)
		}
	}
}

// 没有任何调度块时剥离不改首尾空白（命中才 trim）。
func TestStripNoBlockKeepsWhitespace(t *testing.T) {
	if got := StripProtocolTags("  just text  "); got != "  just text  " {
		t.Fatalf("no-block text must be returned as-is, got %q", got)
	}
	if got := StripEndTag("  just text  "); got != "  just text  " {
		t.Fatalf("no-block StripEndTag must keep text, got %q", got)
	}
}

func TestParseSingleMention(t *testing.T) {
	r := Parse(mention(`{"targets":["B"],"text":"请回应 A 的质疑"}`))
	if !r.Found {
		t.Fatal("expected Found=true")
	}
	if r.End {
		t.Fatal("expected End=false")
	}
	if !reflect.DeepEqual(r.Speakers, []string{"B"}) {
		t.Fatalf("speakers=%v", r.Speakers)
	}
	if r.Instruction != "请回应 A 的质疑" {
		t.Fatalf("instruction=%q", r.Instruction)
	}
}

func TestParseMultipleTargets(t *testing.T) {
	r := Parse(mention(`{"targets":["A"," B ","C"],"text":"各自表态"}`))
	if !reflect.DeepEqual(r.Speakers, []string{"A", "B", "C"}) {
		t.Fatalf("speakers=%v", r.Speakers)
	}
}

func TestParseTargetsTrimmedAndEmptiesDropped(t *testing.T) {
	r := Parse(mention(`{"targets":[" ","A",""],"text":"x"}`))
	if !reflect.DeepEqual(r.Speakers, []string{"A"}) {
		t.Fatalf("speakers=%v", r.Speakers)
	}
}

func TestParseTargetsKeepCJKParenthesizedNames(t *testing.T) {
	r := Parse(mention(`{"targets":["ZCode（写码、调试）","Bob"],"text":"x"}`))
	if !reflect.DeepEqual(r.Speakers, []string{"ZCode（写码、调试）", "Bob"}) {
		t.Fatalf("speakers=%v", r.Speakers)
	}
}

func TestParseEndSignal(t *testing.T) {
	r := Parse("讨论已充分。\n" + groupEnd)
	if !r.End {
		t.Fatal("expected End=true")
	}
}

// A message may carry a mention AND an end signal.
func TestParseMentionAndEnd(t *testing.T) {
	r := Parse(mention(`{"targets":["B"],"text":"请回应"}`) + "\n" + groupEnd)
	if !r.End {
		t.Fatal("expected End=true")
	}
	if r.Instruction != "请回应" {
		t.Fatalf("instruction=%q", r.Instruction)
	}
}

// A malformed mention block (empty targets) is not Found and never parsed.
func TestParseMalformedNotParsed(t *testing.T) {
	for _, in := range []string{
		mention(`{"targets":[],"text":"空名单"}`),
		mention(`{"text":"没有 targets"}`),
		mention(`{"targets":"A","text":"字符串"}`),
		mention(`{"targets":["A",7],"text":"数字"}`),
		blk(`{"schedule":"group-mention","data":{"targets":["A"],`),
		blk(`{"schedule":"group-mention","data":{"targets":["A"]},"title":"多字段"}`),
		blk(`["group-mention"]`),
	} {
		r := Parse(in)
		if r.Found || len(r.Mentions) != 0 || len(r.Bcc) != 0 {
			t.Errorf("malformed block %q must not parse: %+v", in, r)
		}
	}
}

// Legacy XML tags are not recognised at all (intentionally unparseable).
func TestParseLegacyXMLIgnored(t *testing.T) {
	r := Parse(`<clawbench-mention targets="B">请回应</clawbench-mention><clawbench-group-end/>`)
	if r.Found || r.End || r.GoalSatisfied || len(r.Mentions) != 0 {
		t.Fatalf("legacy XML must be ignored: %+v", r)
	}
}

func TestParseNoBlock(t *testing.T) {
	r := Parse("普通发言，没有标签")
	if r.Found || r.End {
		t.Fatal("expected no signal")
	}
}

// Prose outside every engine block is the speaker's background (Before) and
// trailing prose (After).
func TestParseBeforeAfter(t *testing.T) {
	r := Parse("背景在此\n" + mention(`{"targets":["B"],"text":"请回应"}`) + "\n收尾语")
	if r.Before != "背景在此" {
		t.Fatalf("before=%q want %q", r.Before, "背景在此")
	}
	if r.After != "收尾语" {
		t.Fatalf("after=%q want %q", r.After, "收尾语")
	}
}

// A malformed mention block is not Found, but Before still slices the prose
// ahead of it (Parse never strips).
func TestParseBeforeMalformed(t *testing.T) {
	r := Parse("背景在此\n" + mention(`{"targets":[],"text":"空"}`))
	if r.Found {
		t.Fatal("empty targets must not be Found")
	}
	if r.Before != "背景在此" {
		t.Fatalf("before=%q want %q", r.Before, "背景在此")
	}
}

// StripEndTag removes the end-signal and goal-satisfied blocks and leaves
// everything else.
func TestStripEndTag(t *testing.T) {
	cases := []struct{ in, want string }{
		{"no block here", "no block here"},
		{"讨论充分。\n" + groupEnd + "\n结论：可以发布", "讨论充分。\n\n结论：可以发布"},
		{groupEnd, ""},
		{"完成。\n" + goalSatisfied, "完成。"},
		{goalSatisfied, ""},
		{"结论\n" + goalSatisfied + "\n" + groupEnd, "结论"},
		// legacy XML stays put (not recognised)
		{"讨论充分。<clawbench-group-end/>", "讨论充分。<clawbench-group-end/>"},
	}
	for _, tc := range cases {
		if got := StripEndTag(tc.in); got != tc.want {
			t.Errorf("StripEndTag(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// StripGoalSatisfied is the SINGLE-CHAT primitive: only the goal-satisfied
// block goes, mention blocks and prose stay untouched.
func TestStripGoalSatisfied(t *testing.T) {
	m := mention(`{"targets":["A"],"text":"请继续"}`)
	cases := []struct{ in, want string }{
		{"no block here", "no block here"},
		{"任务已完成。\n" + goalSatisfied, "任务已完成。"},
		{goalSatisfied, ""},
		{"a\n" + goalSatisfied + "\nb", "a\n\nb"},
		{"done\n" + goalSatisfied + "\n" + groupEnd, "done\n\n" + groupEnd},
		{m, m},
	}
	for _, tc := range cases {
		if got := StripGoalSatisfied(tc.in); got != tc.want {
			t.Errorf("StripGoalSatisfied(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// ── Auto-cruise completion signal (goal-satisfied) ───────────────────────

func TestParseGoalSatisfied(t *testing.T) {
	r := Parse("任务已完成，验收通过。\n" + goalSatisfied)
	if !r.GoalSatisfied {
		t.Fatal("expected GoalSatisfied=true")
	}
	if r.End {
		t.Fatal("goal-satisfied must not imply End")
	}
}

func TestParseGoalSatisfiedAbsent(t *testing.T) {
	if Parse("还在讨论中，未完成。").GoalSatisfied {
		t.Fatal("expected GoalSatisfied=false")
	}
}

func TestParseGoalSatisfiedWithEnd(t *testing.T) {
	r := Parse(goalSatisfied + "\n" + groupEnd)
	if !r.GoalSatisfied || !r.End {
		t.Fatalf("goalSatisfied=%v end=%v, want both true", r.GoalSatisfied, r.End)
	}
}

// A goal-satisfied written inside a mention's text string is prose (a JSON
// string), not a top-level block, so it never counts as the signal.
func TestParseGoalSatisfiedInsideMentionTextNotCounted(t *testing.T) {
	r := Parse(mention(`{"targets":["A"],"text":"我想结束 ` + blk(`{\"schedule\":\"goal-satisfied\"}`) + `"}`))
	if r.GoalSatisfied || r.End {
		t.Fatal("a status word inside a mention text must not count as a signal")
	}
}

// status blocks are fail-closed: a truncated/malformed JSON naming the card
// still reports the signal (streaming must not leak or lose the stop).
func TestParseMalformedStatusStillRecognisedAndStripped(t *testing.T) {
	bad := "```cb-schedule\n{\"schedule\":\"goal-satisfied\"\n```"
	if !Parse("结论。\n" + bad).GoalSatisfied {
		t.Fatal("malformed goal-satisfied block must still be recognised")
	}
	if got := StripProtocolTags("结论。\n" + bad); got != "结论。" {
		t.Fatalf("malformed status block must be stripped, got %q", got)
	}
}

// ── Private notes (密送) ─────────────────────────────────────────────────

func TestParsePrivateSingleTarget(t *testing.T) {
	r := Parse(mention(`{"targets":["A"],"text":"请表态"}`) + "\n" +
		mention(`{"targets":["A"],"private":true,"text":"你重点看性能"}`))
	if len(r.Bcc) != 1 {
		t.Fatalf("bcc=%v want 1 entry", r.Bcc)
	}
	if !reflect.DeepEqual(r.Bcc[0].Targets, []string{"A"}) {
		t.Fatalf("targets=%v", r.Bcc[0].Targets)
	}
	if r.Bcc[0].Content != "你重点看性能" {
		t.Fatalf("content=%q", r.Bcc[0].Content)
	}
	if r.Instruction != "请表态" {
		t.Fatalf("instruction=%q want %q", r.Instruction, "请表态")
	}
	if strings.Contains(r.Instruction, "性能") {
		t.Fatalf("private note leaked into instruction: %q", r.Instruction)
	}
}

func TestParsePrivateMultipleTargetsTrimmed(t *testing.T) {
	r := Parse(mention(`{"targets":[" A ","B"],"private":true,"text":"都注意"}`))
	if len(r.Bcc) != 1 || !reflect.DeepEqual(r.Bcc[0].Targets, []string{"A", "B"}) {
		t.Fatalf("bcc=%v", r.Bcc)
	}
}

// A private block placed BEFORE a public mention must not leak into Before.
func TestParsePrivateBeforeBlockNotInBefore(t *testing.T) {
	r := Parse(mention(`{"targets":["A"],"private":true,"text":"私下话"}`) + "\n背景在此\n" +
		mention(`{"targets":["A"],"text":"请回应"}`))
	if strings.Contains(r.Before, "私下话") {
		t.Fatalf("private note leaked into before: %q", r.Before)
	}
	if !strings.Contains(r.Before, "背景在此") {
		t.Fatalf("background lost: %q", r.Before)
	}
	if len(r.Bcc) != 1 || r.Bcc[0].Content != "私下话" {
		t.Fatalf("bcc=%v", r.Bcc)
	}
}

func TestParsePrivateOrderPreserved(t *testing.T) {
	r := Parse(mention(`{"targets":["A","B"],"text":"表态"}`) + "\n" +
		mention(`{"targets":["A"],"private":true,"text":"给A一"}`) + "\n" +
		mention(`{"targets":["B"],"private":true,"text":"给B二"}`))
	if len(r.Bcc) != 2 {
		t.Fatalf("bcc=%v", r.Bcc)
	}
	if r.Bcc[0].Content != "给A一" || r.Bcc[1].Content != "给B二" {
		t.Fatalf("order/content wrong: %v", r.Bcc)
	}
}

// A real end block alongside a private note is honored.
func TestParsePrivateWithEnd(t *testing.T) {
	r := Parse(mention(`{"targets":["A"],"text":"表态"}`) + "\n" +
		mention(`{"targets":["A"],"private":true,"text":"私"}`) + "\n" + groupEnd)
	if !r.End {
		t.Fatal("expected End=true")
	}
	if len(r.Bcc) != 1 {
		t.Fatalf("bcc=%v", r.Bcc)
	}
	if strings.Contains(r.Instruction, "group-end") || strings.Contains(r.Instruction, "私") {
		t.Fatalf("leak into instruction: %q", r.Instruction)
	}
}

// ── Fail-closed stripping for injection ───────────────────────────────────

func TestStripProtocolTags(t *testing.T) {
	cases := []struct{ in, want string }{
		{"no block here", "no block here"},
		{mention(`{"targets":["A"],"text":"请回应"}`), "请回应"},
		{"前\n" + mention(`{"targets":["A"],"text":"中"}`) + "\n后", "前\n中\n后"},
		{mention(`{"targets":["A"],"private":true,"text":"秘密"}`), ""},
		{"公开\n" + mention(`{"targets":["A"],"private":true,"text":"秘密"}`) + "\n尾巴", "公开\n\n尾巴"},
		{"收尾\n" + groupEnd, "收尾"},
		// A malformed mention block is dropped whole (fail-closed at the
		// injection boundary): its text is not addressed to the reader.
		{"前\n" + mention(`{"targets":[],"text":"秘密"}`) + "\n后", "前\n\n后"},
		// An unknown card block is NOT an engine signal and stays verbatim.
		{"前\n" + blk(`{"card":"todo","data":{"id":1}}`) + "\n后", "前\n" + blk(`{"card":"todo","data":{"id":1}}`) + "\n后"},
	}
	for _, tc := range cases {
		if got := StripProtocolTags(tc.in); got != tc.want {
			t.Errorf("StripProtocolTags(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// ReplaceMentions hands malformed mention blocks to fn with a nil entry.
func TestReplaceMentionsMalformedNil(t *testing.T) {
	calls := 0
	got := ReplaceMentions("前\n"+mention(`{"targets":[],"text":"坏"}`)+"\n后", func(e *MentionEntry) string {
		calls++
		if e != nil {
			t.Errorf("malformed block must hand nil, got %+v", e)
		}
		return "REPLACED"
	})
	if calls != 1 {
		t.Fatalf("calls=%d", calls)
	}
	if got != "前\nREPLACED\n后" {
		t.Fatalf("got %q", got)
	}
}

// ── Public-mention joining ────────────────────────────────────────────────

func TestParseDedupSpeakersAcrossMentions(t *testing.T) {
	r := Parse(mention(`{"targets":["A"],"text":"先说"}`) + "\n" + mention(`{"targets":["A","B"],"text":"再说"}`))
	if !reflect.DeepEqual(r.Speakers, []string{"A", "B"}) {
		t.Fatalf("speakers=%v", r.Speakers)
	}
	if r.Instruction != "先说\n\n再说" {
		t.Fatalf("instruction=%q", r.Instruction)
	}
}

func TestParseModeParallel(t *testing.T) {
	r := Parse(mention(`{"targets":["A","B"],"mode":"parallel","text":"同时"}`))
	if len(r.Groups) != 1 || !r.Groups[0].Parallel {
		t.Fatalf("groups=%+v", r.Groups)
	}
	for _, tc := range []struct {
		mode string
		want bool
	}{
		{`"sequential"`, false},
		{`"PARALLEL"`, true},
		{`"turbo"`, false},
		{`1`, false},
	} {
		r := Parse(mention(`{"targets":["A"],"mode":` + tc.mode + `,"text":"x"}`))
		if len(r.Groups) != 1 || r.Groups[0].Parallel != tc.want {
			t.Errorf("mode=%s → groups=%+v", tc.mode, r.Groups)
		}
	}
}
