package cardkit

import (
	"strings"
	"testing"
)

// todoSpec is the shape the sample app declares: one required number id
// (bounded below by 1 — an id is positive, a count is not).
func todoSpec() Spec {
	return Spec{
		Tag:      "todo",
		App:      "todo-app",
		Title:    "待办",
		Fallback: "待办 #{{id}}",
		Attributes: []Attr{
			{Name: "id", Required: true, Type: AttrNumber, Min: intPtr(1)},
		},
		Prompt:      "After creating a todo, emit a card block",
		PromptScope: "command:cb-todo",
	}
}

// statsSpec has two required numbers and one optional string, so the payload
// rules have something to be wrong about. total/done are COUNTS: bound at 0,
// never at 1 — "1 条待办、0 条完成" must be a valid card.
func statsSpec() Spec {
	return Spec{
		Tag:      "todo-stats",
		App:      "todo-app",
		Title:    "待办进度",
		Fallback: "待办进度：{{done}}/{{total}} 完成",
		Attributes: []Attr{
			{Name: "total", Required: true, Type: AttrNumber, Min: intPtr(0)},
			{Name: "done", Required: true, Type: AttrNumber, Min: intPtr(0)},
			{Name: "note", Type: AttrString},
		},
		Prompt:      "emit a card block when asked about progress",
		PromptScope: "always",
	}
}

// minimal returns a spec that passes every rule except the one under test.
func minimal(tag, app string) Spec {
	return Spec{Tag: tag, App: app, Title: tag, Prompt: "emit a card block", PromptScope: "always"}
}

// block wraps a JSON payload in a cb-card fence, the shape the model writes.
func block(payload string) string {
	return "```cb-card\n" + payload + "\n```"
}

func withSpecs(t *testing.T, list ...Spec) {
	t.Helper()
	if err := Set(list); err != nil {
		t.Fatalf("Set: %v", err)
	}
	t.Cleanup(ResetForTest)
}

func TestSetRejectsInvalidSpecs(t *testing.T) {
	cases := []struct {
		name string
		spec Spec
		want string
	}{
		{"uppercase tag", minimal("Task", "a"), "invalid"},
		{"empty app", minimal("task", " "), "app is required"},
		{"empty prompt", func() Spec { s := minimal("task", "a"); s.Prompt = " "; return s }(), "prompt is required"},
		{"bad scope", func() Spec { s := minimal("task", "a"); s.PromptScope = "whenever"; return s }(), "promptScope"},
		{"no title or fallback", func() Spec { s := minimal("task", "a"); s.Title = ""; return s }(), "title or fallback"},
		{"bad attr name", func() Spec { s := minimal("task", "a"); s.Attributes = []Attr{{Name: "1bad"}}; return s }(), "invalid"},
		{"dup attr", func() Spec { s := minimal("task", "a"); s.Attributes = []Attr{{Name: "id"}, {Name: "id"}}; return s }(), "twice"},
		{"bad type", func() Spec { s := minimal("task", "a"); s.Attributes = []Attr{{Name: "id", Type: "bool"}}; return s }(), "unknown type"},
		{"min on a string attribute", func() Spec {
			s := minimal("task", "a")
			s.Attributes = []Attr{{Name: "note", Type: AttrString, Min: intPtr(0)}}
			return s
		}(), "only apply to number"},
		{"min greater than max", func() Spec {
			s := minimal("task", "a")
			s.Attributes = []Attr{{Name: "count", Type: AttrNumber, Min: intPtr(5), Max: intPtr(2)}}
			return s
		}(), "greater than max"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := Set([]Spec{c.spec})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Set(%+v) = %v, want error containing %q", c.spec, err, c.want)
			}
		})
	}
}

func TestSetRejectsDuplicateTags(t *testing.T) {
	err := Set([]Spec{minimal("task", "a"), minimal("task", "b")})
	if err == nil || !strings.Contains(err.Error(), "declared twice") {
		t.Fatalf("want duplicate error, got %v", err)
	}
}

// TestExtractFenceReading pins the fence rules copied from deepseek-harness's
// action-cards scanner. Each case is one rule; the comment says which.
func TestExtractFenceReading(t *testing.T) {
	withSpecs(t, todoSpec(), statsSpec())
	payload := `{"card":"todo","data":{"id":3}}`
	cases := []struct {
		name string
		text string
		// want is how many parsed cards the text yields.
		want int
	}{
		{"plain fence", "前言\n" + block(payload) + "\n后记", 1},
		{"tilde fence", "~~~cb-card\n" + payload + "\n~~~", 1},
		{"four backticks", "````cb-card\n" + payload + "\n````", 1},
		{"info string with more words", "```cb-card x\n" + payload + "\n```", 1},
		{"language is case insensitive", "```CB-Card\n" + payload + "\n```", 1},
		{"info string word must match exactly", "```cb-cardx\n" + payload + "\n```", 0},
		{"info string is a code span, not a fence", "```cb-card x```\n" + payload, 0},
		{"opening indented three spaces", "   ```cb-card\n   " + payload + "\n   ```", 1},
		{"fence in a list item", "- ```cb-card\n  " + payload + "\n  ```", 1},
		{"fence in a numbered list item", "1. ```cb-card\n   " + payload + "\n   ```", 1},
		{"content keeps more indentation than the opening", "```cb-card\n  " + payload + "\n```", 1},
		{"unclosed fence runs to the end of the text", "```cb-card\n" + payload, 1},
		{"block quote is not a card fence", "> ```cb-card\n> " + payload + "\n> ```", 0},
		{"indented code block is not a card fence", "    ```cb-card\n    " + payload + "\n    ```", 0},
		{"fence inside another fence", "````markdown\n```cb-card\n" + payload + "\n```\n````", 0},
		{"closing line indented three spaces", "```cb-card\n" + payload + "\n   ```", 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ms := Extract(c.text)
			got := 0
			for _, m := range ms {
				if m.Parsed {
					got++
				}
			}
			if got != c.want {
				t.Fatalf("Extract(%q) parsed %d cards, want %d (%+v)", c.text, got, c.want, ms)
			}
		})
	}
}

// A line only closes a fence when it is the same character, at least as long,
// indented at most three spaces past the content column, and carries nothing
// but whitespace after it. Anything else is content, so the block runs on and
// its payload stops being one JSON object.
func TestClosingLineMustBeBare(t *testing.T) {
	withSpecs(t, todoSpec())
	payload := `{"card":"todo","data":{"id":3}}`
	for _, text := range []string{
		"```cb-card\n" + payload + "\n``` 说明",
		"````cb-card\n" + payload + "\n```",
		"```cb-card\n" + payload + "\n~~~",
		"```cb-card\n" + payload + "\n    ```",
	} {
		ms := Extract(text)
		if len(ms) != 1 {
			t.Fatalf("Extract(%q) = %+v, want one match", text, ms)
		}
		if ms[0].Parsed {
			t.Fatalf("Extract(%q) closed the fence early: %+v", text, ms[0])
		}
		if ms[0].End != len(text) {
			t.Fatalf("Extract(%q): fence ended at %d, want the end of the text", text, ms[0].End)
		}
	}
}

// A closing line that ends the fence keeps the card; the text ends at the
// fence, so the surrounding prose is preserved separately.
func TestExtractSpansAndFallback(t *testing.T) {
	withSpecs(t, todoSpec())
	text := "前文\n```cb-card\n{\"card\":\"todo\",\"data\":{\"id\":3}}\n```\n后文"
	ms := Extract(text)
	if len(ms) != 1 {
		t.Fatalf("got %d matches, want 1", len(ms))
	}
	m := ms[0]
	if !m.Parsed {
		t.Fatalf("not parsed: %s", m.Reason)
	}
	if m.Tag != "todo" {
		t.Fatalf("tag = %q", m.Tag)
	}
	if got := m.Attrs["id"]; got != int64(3) {
		t.Fatalf("id = %#v, want int64(3)", got)
	}
	if m.Text != "待办 #3" {
		t.Fatalf("fallback text = %q", m.Text)
	}
	if got := text[m.Start:m.End]; got != m.Raw {
		t.Fatalf("span = %q, Raw = %q", got, m.Raw)
	}
	if !strings.HasPrefix(m.Raw, "```cb-card") || !strings.HasSuffix(m.Raw, "```") {
		t.Fatalf("Raw does not cover the whole fence: %q", m.Raw)
	}
	if strings.Contains(m.Raw, "前文") || strings.Contains(m.Raw, "后文") {
		t.Fatalf("Raw reached outside the fence: %q", m.Raw)
	}
}

// TestExtractKeepsUnusableBlocks: a block whose payload cannot be used is still
// reported, with Parsed false, so the caller can leave it in the text.
func TestExtractKeepsUnusableBlocks(t *testing.T) {
	withSpecs(t, todoSpec(), statsSpec())
	cases := []struct {
		name    string
		payload string
		reason  string
	}{
		{"prose before the object", `现在建好了 {"card":"todo","data":{"id":1}}`, ReasonBadAttribute},
		{"prose after the object", "{\"card\":\"todo\",\"data\":{\"id\":1}}\n就这样", ReasonBadAttribute},
		{"content is an array", `[{"card":"todo","data":{"id":1}}]`, ReasonBadAttribute},
		{"content is a scalar", `42`, ReasonBadAttribute},
		{"content is empty", ``, ReasonBadAttribute},
		{"card key missing", `{"data":{"id":1}}`, ReasonBadAttribute},
		{"card is not a string", `{"card":7,"data":{"id":1}}`, ReasonBadAttribute},
		{"card is not declared", `{"card":"nope","data":{"id":1}}`, ReasonBadAttribute},
		{"unknown top level field", `{"card":"todo","data":{"id":1},"title":"x"}`, ReasonBadAttribute},
		{"data is not an object", `{"card":"todo","data":[1]}`, ReasonBadAttribute},
		{"data is null", `{"card":"todo","data":null}`, ReasonBadAttribute},
		{"unknown data key", `{"card":"todo","data":{"id":1,"taskId":2}}`, ReasonBadAttribute},
		{"required attribute missing", `{"card":"todo","data":{}}`, ReasonMissingAttr},
		{"required attribute blank", `{"card":"todo","data":{"id":""}}`, ReasonMissingAttr},
		{"number written as string", `{"card":"todo","data":{"id":"3"}}`, ReasonBadAttribute},
		{"number is zero", `{"card":"todo","data":{"id":0}}`, ReasonBadAttribute},
		{"number is fractional", `{"card":"todo","data":{"id":1.5}}`, ReasonBadAttribute},
		{"number is negative", `{"card":"todo","data":{"id":-1}}`, ReasonBadAttribute},
		{"string attribute written as number", `{"card":"todo-stats","data":{"total":3,"done":1,"note":5}}`, ReasonBadAttribute},
		{"one of two required attributes missing", `{"card":"todo-stats","data":{"total":3}}`, ReasonMissingAttr},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			text := block(c.payload)
			ms := Extract(text)
			if len(ms) != 1 {
				t.Fatalf("got %d matches, want 1 (reason %q)", len(ms), c.reason)
			}
			m := ms[0]
			if m.Parsed {
				t.Fatalf("parsed a payload that must be refused: %+v", m)
			}
			if m.Reason != c.reason {
				t.Fatalf("reason = %q, want %q", m.Reason, c.reason)
			}
			if m.Raw != text {
				t.Fatalf("Raw = %q, want the whole fence %q", m.Raw, text)
			}
			if m.Text != "" || m.Attrs != nil {
				t.Fatalf("an unusable block carried a card: %+v", m)
			}
		})
	}
}

func TestExtractAcceptsEveryDeclaredType(t *testing.T) {
	withSpecs(t, statsSpec())
	ms := Extract(block(`{"card":"todo-stats","data":{"total":8,"done":5,"note":"今天"}}`))
	if len(ms) != 1 || !ms[0].Parsed {
		t.Fatalf("matches = %+v", ms)
	}
	attrs := ms[0].Attrs
	if attrs["total"] != int64(8) || attrs["done"] != int64(5) || attrs["note"] != "今天" {
		t.Fatalf("attrs = %#v", attrs)
	}
	if ms[0].Text != "待办进度：5/8 完成" {
		t.Fatalf("fallback = %q", ms[0].Text)
	}
}

// Regression: a count can be 0. The sample app's progress card is exactly
// `{"done":0,"total":1}` when nothing is finished yet — the old number rule
// ("a positive integer") refused it, so the block stayed a code block in the
// transcript. A count is bounded at 0, never at 1; only an id is positive.
func TestExtractAcceptsZeroForACountAttribute(t *testing.T) {
	withSpecs(t, statsSpec(), todoSpec())
	ms := Extract(block(`{"card":"todo-stats","data":{"done":0,"total":1}}`))
	if len(ms) != 1 || !ms[0].Parsed {
		t.Fatalf("a zero count must be accepted, got %+v", ms)
	}
	if ms[0].Attrs["done"] != int64(0) || ms[0].Attrs["total"] != int64(1) {
		t.Fatalf("attrs = %#v", ms[0].Attrs)
	}
	if ms[0].Text != "待办进度：0/1 完成" {
		t.Fatalf("fallback = %q", ms[0].Text)
	}
	// A zero ID is still out of range: the id declares min: 1.
	if got := Extract(block(`{"card":"todo","data":{"id":0}}`)); len(got) != 1 || got[0].Parsed {
		t.Fatalf("an id of 0 must be refused (min: 1), got %+v", got)
	}
}

// Bounds are enforced on both sides, and an unbounded number attribute takes
// any integer (the type no longer implies "positive").
func TestExtractEnforcesDeclaredBounds(t *testing.T) {
	bounded := minimal("bounded", "a")
	bounded.Attributes = []Attr{
		{Name: "level", Required: true, Type: AttrNumber, Min: intPtr(1), Max: intPtr(3)},
		{Name: "free", Type: AttrNumber},
	}
	withSpecs(t, bounded)

	for _, ok := range []string{`{"card":"bounded","data":{"level":1}}`, `{"card":"bounded","data":{"level":3}}`} {
		if ms := Extract(block(ok)); len(ms) != 1 || !ms[0].Parsed {
			t.Fatalf("in-range payload refused: %s → %+v", ok, ms)
		}
	}
	for _, bad := range []string{`{"card":"bounded","data":{"level":0}}`, `{"card":"bounded","data":{"level":4}}`} {
		ms := Extract(block(bad))
		if len(ms) != 1 || ms[0].Parsed || ms[0].Reason != ReasonBadAttribute {
			t.Fatalf("out-of-range payload accepted: %s → %+v", bad, ms)
		}
	}
	// Unbounded number: zero and negatives are both fine.
	for _, free := range []string{`{"card":"bounded","data":{"level":1,"free":0}}`, `{"card":"bounded","data":{"level":1,"free":-7}}`} {
		if ms := Extract(block(free)); len(ms) != 1 || !ms[0].Parsed {
			t.Fatalf("unbounded number refused: %s → %+v", free, ms)
		}
	}
}

// ValidateAttrValue is the shared rule set (chat payload + manifest preview):
// the message says what is wrong, and a blank value is the caller's decision.
func TestValidateAttrValueMessages(t *testing.T) {
	num := Attr{Name: "n", Type: AttrNumber, Min: intPtr(1), Max: intPtr(5)}
	if err := ValidateAttrValue(num, []byte(`3`)); err != nil {
		t.Fatalf("valid number rejected: %v", err)
	}
	for raw, want := range map[string]string{
		`"3"`:  "must be an integer",
		`1.5`:  "must be an integer",
		`true`: "must be an integer",
		`0`:    "must be at least 1",
		`6`:    "must be at most 5",
		`-2`:   "must be at least 1",
	} {
		err := ValidateAttrValue(num, []byte(raw))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ValidateAttrValue(%s) = %v, want %q", raw, err, want)
		}
	}
	str := Attr{Name: "s", Type: AttrString}
	if err := ValidateAttrValue(str, []byte(`5`)); err == nil || !strings.Contains(err.Error(), "must be a string") {
		t.Errorf("number for a string attribute = %v, want must be a string", err)
	}
	if err := ValidateAttrValue(str, []byte(`"hi"`)); err != nil {
		t.Errorf("valid string rejected: %v", err)
	}
}

// Optional attributes may be left out, and data itself may be absent.
func TestExtractTreatsDataAsOptional(t *testing.T) {
	spec := minimal("memo", "a")
	spec.Attributes = []Attr{{Name: "note", Type: AttrString}}
	withSpecs(t, spec)
	for _, payload := range []string{`{"card":"memo"}`, `{"card":"memo","data":{}}`} {
		ms := Extract(block(payload))
		if len(ms) != 1 || !ms[0].Parsed {
			t.Fatalf("Extract(%q) = %+v", payload, ms)
		}
		if len(ms[0].Attrs) != 0 {
			t.Fatalf("attrs = %#v, want empty", ms[0].Attrs)
		}
	}
}

// The old platform-invented tags are gone for good: no migration, no
// compatibility branch. A test so nobody "helpfully" adds one back.
func TestOldTagsAreNotCardsAnyMore(t *testing.T) {
	withSpecs(t, todoSpec())
	if _, ok := Get("scheduled-task"); !ok {
		t.Fatal("the built-in scheduled-task card must be registered")
	}
	for _, text := range []string{
		`<todo id="3" />`,
		`建好了。 <todo id="3" /> 之后会按时跑。`,
		`<scheduled-task id="42" />`,
		`建好了。 <scheduled-task id="42" /> 之后会按时跑。`,
	} {
		if ms := Extract(text); len(ms) != 0 {
			t.Fatalf("Extract(%q) still reads the old tag as a card: %+v", text, ms)
		}
	}
	// The same payload written as a card block does become a card.
	if ms := Extract(block(`{"card":"scheduled-task","data":{"id":42}}`)); len(ms) != 1 || !ms[0].Parsed {
		t.Fatalf("the card block form was refused: %+v", ms)
	}
}

func TestExtractHandlesSeveralBlocks(t *testing.T) {
	withSpecs(t, todoSpec())
	text := block(`{"card":"todo","data":{"id":1}}`) + "\n和\n" + block(`{"card":"todo","data":{"id":2}}`)
	ms := Extract(text)
	if len(ms) != 2 {
		t.Fatalf("got %d, want 2", len(ms))
	}
	if ms[0].Attrs["id"] != int64(1) || ms[1].Attrs["id"] != int64(2) {
		t.Fatalf("ids = %#v / %#v", ms[0].Attrs["id"], ms[1].Attrs["id"])
	}
	if ms[0].Start >= ms[1].Start {
		t.Fatalf("matches out of text order: %+v", ms)
	}
}

func TestSplitKeepsOrderAndUnparsedRaw(t *testing.T) {
	withSpecs(t, todoSpec())
	bad := block(`{"card":"todo","data":{}}`)
	text := "前\n" + block(`{"card":"todo","data":{"id":7}}`) + "\n中\n" + bad + "\n后"
	ms := Extract(text)
	if len(ms) != 2 {
		t.Fatalf("got %d matches, want 2: %+v", len(ms), ms)
	}
	segs := Split(text, ms)
	if len(segs) != 3 {
		t.Fatalf("got %d segments, want 3: %+v", len(segs), segs)
	}
	if segs[0].Text != "前\n" {
		t.Fatalf("seg0 = %q", segs[0].Text)
	}
	if segs[1].Match == nil || segs[1].Match.Attrs["id"] != int64(7) {
		t.Fatalf("seg1 is not the parsed card: %+v", segs[1])
	}
	// The unusable block stays in the trailing text segment, verbatim.
	if !strings.Contains(segs[2].Text, bad) {
		t.Fatalf("unusable block was lost: %q", segs[2].Text)
	}
	if !strings.HasSuffix(segs[2].Text, "后") {
		t.Fatalf("seg2 = %q", segs[2].Text)
	}
}

func TestStripLeavesUnparsedBlock(t *testing.T) {
	withSpecs(t, todoSpec())
	good := block(`{"card":"todo","data":{"id":1}}`)
	bad := block(`{"card":"todo","data":{}}`)
	text := "a\n" + good + "\nb\n" + bad + "\nc"
	got := Strip(text, Extract(text))
	if strings.Contains(got, `"id":1`) {
		t.Fatalf("parsed block survived: %q", got)
	}
	if !strings.Contains(got, bad) {
		t.Fatalf("unusable block was removed: %q", got)
	}
}

func TestPromptsForScope(t *testing.T) {
	withSpecs(t, todoSpec())
	if got := PromptsFor("command:cb-todo"); !strings.Contains(got, "card block") {
		t.Fatalf("prompt = %q", got)
	}
	// The built-in ask card owns the "always" scope (its prompt teaches the ask
	// block); an app's command-scoped prompt must not leak into it.
	if got := PromptsFor("always"); strings.Contains(got, "emit a card block") {
		t.Fatalf("an app's command prompt leaked into the always scope: %q", got)
	}
}

func TestAllIsSortedByTag(t *testing.T) {
	withSpecs(t,
		minimal("zeta", "a"),
		minimal("alpha", "b"),
	)
	all := All()
	if len(all) != 7 || all[0].Tag != "alpha" || all[1].Tag != "ask" || all[2].Tag != "confirm" ||
		all[3].Tag != "handoff" || all[4].Tag != "scheduled-task" || all[5].Tag != "secret" || all[6].Tag != "zeta" {
		t.Fatalf("All() = %+v", all)
	}
}

func TestSpecIDField(t *testing.T) {
	valid := minimal("task", "a")
	valid.Attributes = []Attr{{Name: "taskId", Required: true, Type: AttrNumber}}
	valid.IDField = "taskId"
	if err := Validate(valid); err != nil {
		t.Fatalf("valid idField rejected: %v", err)
	}
	if got := valid.IDFieldName(); got != "taskId" {
		t.Fatalf("IDFieldName = %q", got)
	}

	bad := valid
	bad.IDField = "missing"
	if err := Validate(bad); err == nil {
		t.Fatal("an idField not declared in details was accepted")
	}
}

// The platform card is always there, and refreshing (or forgetting) the app
// table cannot take it away.
func TestBuiltinScheduledTaskSurvivesSetNil(t *testing.T) {
	ResetForTest()
	t.Cleanup(ResetForTest)

	spec, ok := Get("scheduled-task")
	if !ok {
		t.Fatal("the built-in scheduled-task spec is not registered")
	}
	if spec.App != BuiltinApp {
		t.Fatalf("built-in app = %q, want the %q sentinel", spec.App, BuiltinApp)
	}
	if spec.DataSource != "task" {
		t.Fatalf("dataSource = %q, want task (the reader handler/apps_renderers.go already has)", spec.DataSource)
	}
	if len(spec.Attributes) != 1 || spec.Attributes[0].Name != "id" || !spec.Attributes[0].Required || spec.Attributes[0].Type != AttrNumber {
		t.Fatalf("attributes = %+v, want one required number id", spec.Attributes)
	}

	// apphost calls Set(nil) when the apps directory does not exist, and tests
	// call ResetForTest: neither may drop the platform's own card.
	if err := Set(nil); err != nil {
		t.Fatalf("Set(nil): %v", err)
	}
	if _, ok := Get("scheduled-task"); !ok {
		t.Fatal("Set(nil) dropped the built-in card")
	}
	ResetForTest()
	if _, ok := Get("scheduled-task"); !ok {
		t.Fatal("ResetForTest dropped the built-in card")
	}
	found := false
	for _, s := range All() {
		if s.Tag == "scheduled-task" {
			found = true
		}
	}
	if !found {
		t.Fatal("All() does not list the built-in card")
	}

	ms := Extract(block(`{"card":"scheduled-task","data":{"id":42}}`))
	if len(ms) != 1 || !ms[0].Parsed {
		t.Fatalf("the built-in card block was not read: %+v", ms)
	}
	if ms[0].Attrs["id"] != int64(42) || ms[0].Text != "已创建定时任务 #42" {
		t.Fatalf("parsed built-in block = %+v", ms[0])
	}
}

// Every built-in spec goes through the same Validate() an app declaration
// does: the sentinel App is what lets it pass, not a second rule set.
func TestBuiltinSpecsPassValidate(t *testing.T) {
	if len(builtinSpecs) == 0 {
		t.Fatal("no built-in specs")
	}
	for tag, spec := range builtinSpecs {
		if err := Validate(spec); err != nil {
			t.Fatalf("built-in %q does not pass Validate: %v", tag, err)
		}
		if spec.Tag != tag {
			t.Fatalf("built-in table key %q holds a spec tagged %q", tag, spec.Tag)
		}
		// A platform-authored card is never taught to the model, so it carries
		// no prompt; a model-authored one must teach its block.
		if spec.effectiveAuthored() != AuthoredPlatform && (spec.Prompt == "" || spec.PromptScope == "") {
			t.Fatalf("built-in %q has no prompt to teach the block", tag)
		}
	}
}

// An app declaration of a built-in tag wins while it is installed (canDeclare
// is what stops an app claiming it later), and the listing shows one spec per
// tag so the browser's tag index cannot be overwritten twice.
func TestAppSpecOverridesBuiltinAndAllDedupes(t *testing.T) {
	own := Spec{
		Tag:         "scheduled-task",
		App:         "task-card",
		Title:       "Task",
		Attributes:  []Attr{{Name: "id", Required: true, Type: AttrNumber}},
		Prompt:      "emit a card block",
		PromptScope: "command:cb-task",
	}
	withSpecs(t, own)

	got, ok := Get("scheduled-task")
	if !ok || got.App != "task-card" {
		t.Fatalf("Get = %+v, want the app's declaration", got)
	}
	count := 0
	for _, s := range All() {
		if s.Tag == "scheduled-task" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("All() lists %d specs for scheduled-task, want 1", count)
	}
}

func TestFormatExampleRoundTripsThroughExtract(t *testing.T) {
	specs := make([]Spec, 0, 8)
	specs = append(specs,
		todoSpec(),
		statsSpec(),
		Spec{
			Tag: "memo", App: "a", Title: "便签", Prompt: "p", PromptScope: "always",
			Attributes: []Attr{{Name: "text", Required: true, Type: AttrString}},
		},
		minimal("plain", "a"),
		// Bounds must shape the example too: 1 is not a legal min: 3 value.
		Spec{
			Tag: "lower-bound", App: "a", Title: "下界", Prompt: "p", PromptScope: "always",
			Attributes: []Attr{{Name: "n", Required: true, Type: AttrNumber, Min: intPtr(3)}},
		},
		Spec{
			Tag: "upper-bound", App: "a", Title: "上界", Prompt: "p", PromptScope: "always",
			Attributes: []Attr{{Name: "n", Required: true, Type: AttrNumber, Max: intPtr(0)}},
		},
		builtinSpecs["scheduled-task"],
		builtinSpecs["ask"],
	)
	// Only the specs this test sets are checked below; the built-in ones are
	// already in the registry either way.
	if err := Set(specs[:len(specs)-2]); err != nil {
		t.Fatalf("Set: %v", err)
	}
	t.Cleanup(ResetForTest)

	for _, spec := range specs {
		t.Run(spec.Tag, func(t *testing.T) {
			example := FormatExample(spec)
			if !strings.HasPrefix(example, "```"+FenceLanguage+"\n") || !strings.HasSuffix(example, "\n```") {
				t.Fatalf("example is not a %s fence: %q", FenceLanguage, example)
			}
			ms := Extract(example)
			if len(ms) != 1 {
				t.Fatalf("Extract(%q) = %+v, want one match", example, ms)
			}
			m := ms[0]
			if !m.Parsed {
				t.Fatalf("the example does not validate: %s (%q)", m.Reason, example)
			}
			if m.Tag != spec.Tag {
				t.Fatalf("tag = %q, want %q", m.Tag, spec.Tag)
			}
			if m.Raw != example || m.Start != 0 || m.End != len(example) {
				t.Fatalf("span = [%d,%d) %q, want the whole example", m.Start, m.End, m.Raw)
			}
			// Every declared attribute is in the example, so the shape shown
			// is the complete one.
			for _, a := range spec.Attributes {
				if _, ok := m.Attrs[a.Name]; !ok {
					t.Fatalf("example %q is missing attribute %q", example, a.Name)
				}
			}
		})
	}
}

func TestFormatExampleShowsTheDocumentedShape(t *testing.T) {
	got := FormatExample(todoSpec())
	want := "```cb-card\n{\"card\":\"todo\",\"data\":{\"id\":1}}\n```"
	if got != want {
		t.Fatalf("FormatExample = %q, want %q", got, want)
	}
	// Declaration order is kept, and a string placeholder is the {{name}} form
	// the fallback template already uses.
	stats := FormatExample(statsSpec())
	if !strings.Contains(stats, `"data":{"total":1,"done":1,"note":"{{note}}"}`) {
		t.Fatalf("stats example = %q", stats)
	}
	plain := FormatExample(minimal("plain", "a"))
	if plain != "```cb-card\n{\"card\":\"plain\",\"data\":{}}\n```" {
		t.Fatalf("plain example = %q", plain)
	}
}

// A fenced block the model wrote to explain the format must not become a card
// when it is shown inside another fence.
func TestExtractIgnoresCardFenceInsideMarkdownFence(t *testing.T) {
	withSpecs(t, todoSpec())
	text := "这样写：\n````markdown\n```cb-card\n{\"card\":\"todo\",\"data\":{\"id\":1}}\n```\n````\n"
	if ms := Extract(text); len(ms) != 0 {
		t.Fatalf("a card fence shown inside another fence became a card: %+v", ms)
	}
}
