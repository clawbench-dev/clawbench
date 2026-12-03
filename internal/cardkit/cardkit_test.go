package cardkit

import (
	"strings"
	"testing"
)

func testSpec() Spec {
	return Spec{
		Tag:      "scheduled-task",
		App:      "task-card",
		Title:    "定时任务",
		Fallback: "已创建定时任务 #{{id}}",
		Attributes: []Attr{
			{Name: "id", Required: true, Type: AttrNumber},
		},
		Prompt:      "After creating a task, emit <scheduled-task id=\"task-id\" />",
		PromptScope: "command:cb-task",
	}
}

// minimal returns a spec that passes every rule except the one under test.
func minimal(tag, app string) Spec {
	return Spec{Tag: tag, App: app, Title: tag, Prompt: "emit <" + tag + " />", PromptScope: "always"}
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
		{"bad attr name", func() Spec { s := minimal("task", "a"); s.Attributes = []Attr{{Name: "1bad"}}; return s }(), "invalid"},
		{"dup attr", func() Spec { s := minimal("task", "a"); s.Attributes = []Attr{{Name: "id"}, {Name: "id"}}; return s }(), "twice"},
		{"bad type", func() Spec { s := minimal("task", "a"); s.Attributes = []Attr{{Name: "id", Type: "bool"}}; return s }(), "unknown type"},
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

func TestExtractValidTag(t *testing.T) {
	withSpecs(t, testSpec())
	text := `建好了。 <scheduled-task id="42" /> 之后会按时跑。`
	ms := Extract(text)
	if len(ms) != 1 {
		t.Fatalf("got %d matches, want 1", len(ms))
	}
	m := ms[0]
	if !m.Parsed {
		t.Fatalf("not parsed: %s", m.Reason)
	}
	if got := m.Attrs["id"]; got != int64(42) {
		t.Fatalf("id = %#v, want int64(42)", got)
	}
	if m.Text != "已创建定时任务 #42" {
		t.Fatalf("fallback text = %q", m.Text)
	}
	if text[m.Start:m.End] != m.Raw {
		t.Fatalf("span does not match Raw")
	}
}

func TestExtractRejectsBadPayloads(t *testing.T) {
	withSpecs(t, testSpec())
	cases := []struct {
		name string
		text string
		want string
	}{
		{"missing id", `<scheduled-task />`, ReasonMissingAttr},
		{"empty id", `<scheduled-task id="" />`, ReasonMissingAttr},
		{"non numeric", `<scheduled-task id="abc" />`, ReasonBadAttribute},
		{"zero", `<scheduled-task id="0" />`, ReasonBadAttribute},
		{"unknown attr", `<scheduled-task id="1" name="x" />`, ReasonBadAttribute},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ms := Extract(c.text)
			if len(ms) != 1 {
				t.Fatalf("got %d matches, want 1", len(ms))
			}
			if ms[0].Parsed {
				t.Fatalf("parsed a bad payload: %+v", ms[0])
			}
			if ms[0].Reason != c.want {
				t.Fatalf("reason = %q, want %q", ms[0].Reason, c.want)
			}
		})
	}
}

func TestExtractIgnoresUnknownAndPairedTags(t *testing.T) {
	withSpecs(t, testSpec())
	for _, text := range []string{
		`<other-card id="1" />`,
		`<scheduled-task id="1">body</scheduled-task>`,
		`<scheduled-task id=1 />`,
	} {
		if ms := Extract(text); len(ms) != 0 {
			t.Fatalf("Extract(%q) found %d matches, want 0", text, len(ms))
		}
	}
}

func TestExtractIgnoresFencedCode(t *testing.T) {
	withSpecs(t, testSpec())
	text := "示例：\n```html\n<scheduled-task id=\"1\" />\n```\n"
	if ms := Extract(text); len(ms) != 0 {
		t.Fatalf("found %d matches inside a fence", len(ms))
	}
}

func TestExtractHandlesSeveralTags(t *testing.T) {
	withSpecs(t, testSpec())
	ms := Extract(`<scheduled-task id="1" /> 和 <scheduled-task id="2" />`)
	if len(ms) != 2 {
		t.Fatalf("got %d, want 2", len(ms))
	}
	if ms[0].Attrs["id"] != int64(1) || ms[1].Attrs["id"] != int64(2) {
		t.Fatalf("ids = %#v / %#v", ms[0].Attrs["id"], ms[1].Attrs["id"])
	}
}

func TestSplitKeepsOrderAndUnparsedRaw(t *testing.T) {
	withSpecs(t, testSpec())
	text := `前 <scheduled-task id="7" /> 中 <scheduled-task /> 后`
	ms := Extract(text)
	segs := Split(text, ms)
	if len(segs) != 3 {
		t.Fatalf("got %d segments, want 3: %+v", len(segs), segs)
	}
	if segs[0].Text != "前 " {
		t.Fatalf("seg0 = %q", segs[0].Text)
	}
	if segs[1].Match == nil || segs[1].Match.Attrs["id"] != int64(7) {
		t.Fatalf("seg1 is not the parsed card: %+v", segs[1])
	}
	// The unparseable tag stays in the trailing text segment, verbatim.
	if !strings.Contains(segs[2].Text, `<scheduled-task />`) {
		t.Fatalf("unparsed tag was lost: %q", segs[2].Text)
	}
	if !strings.HasSuffix(segs[2].Text, "后") {
		t.Fatalf("seg2 = %q", segs[2].Text)
	}
}

func TestStripLeavesUnparsedTag(t *testing.T) {
	withSpecs(t, testSpec())
	text := `a <scheduled-task id="1" /> b <scheduled-task /> c`
	got := Strip(text, Extract(text))
	if strings.Contains(got, `id="1"`) {
		t.Fatalf("parsed tag survived: %q", got)
	}
	if !strings.Contains(got, `<scheduled-task />`) {
		t.Fatalf("unparsed tag was removed: %q", got)
	}
}

func TestPromptsForScope(t *testing.T) {
	withSpecs(t, testSpec())
	if got := PromptsFor("command:cb-task"); !strings.Contains(got, "scheduled-task") {
		t.Fatalf("prompt = %q", got)
	}
	if got := PromptsFor("always"); got != "" {
		t.Fatalf("unexpected always prompt: %q", got)
	}
}

func TestAllIsSortedByTag(t *testing.T) {
	withSpecs(t,
		minimal("zeta", "a"),
		minimal("alpha", "b"),
	)
	all := All()
	if len(all) != 2 || all[0].Tag != "alpha" || all[1].Tag != "zeta" {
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
