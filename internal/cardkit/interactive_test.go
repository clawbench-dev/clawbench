package cardkit

import (
	"encoding/json"
	"strings"
	"testing"
)

// parseExample extracts the JSON object out of a FormatExample fence.
func parseExampleData(t *testing.T, spec Spec) map[string]any {
	t.Helper()
	example := FormatExample(spec)
	body := strings.TrimSuffix(strings.TrimPrefix(example, "```"+FenceLanguage+"\n"), "\n```")
	if body == example {
		t.Fatalf("example is not a %s fence: %q", FenceLanguage, example)
	}
	var obj struct {
		Card string         `json:"card"`
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &obj); err != nil {
		t.Fatalf("example body is not JSON: %v", err)
	}
	if obj.Card != spec.Tag {
		t.Fatalf("example card = %q, want %q", obj.Card, spec.Tag)
	}
	return obj.Data
}

// Every built-in spec's FormatExample must be a block its OWN payload checker
// accepts — a prompt teaching a shape the platform then refuses is worse than
// no prompt. (A platform-authored card is checked by its validator directly:
// Extract refuses model fences for it by design.)
func TestBuiltinExamplesAreValid(t *testing.T) {
	for _, tag := range []string{"scheduled-task", "ask", "confirm", TagHandoff, TagSecret} {
		spec, ok := Get(tag)
		if !ok {
			t.Fatalf("built-in %q is not registered", tag)
		}
		data := parseExampleData(t, spec)
		raw, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil {
			t.Fatal(err)
		}
		if _, reason := validateData(spec, obj); reason != "" {
			t.Fatalf("%s: its own example did not validate: reason=%s", tag, reason)
		}
	}
}

func TestAskCardParsesFromFence(t *testing.T) {
	payload := `{"card":"ask","data":{"questions":[{"header":"方案选择","question":"你选哪种？","options":[{"label":"A"},{"label":"B","description":"第二个"}]}]}}`
	ms := Extract(block(payload))
	if len(ms) != 1 || !ms[0].Parsed {
		t.Fatalf("ask block was not parsed: %+v", ms)
	}
	if ms[0].Tag != "ask" || ms[0].Text != "等待你的回答" {
		t.Fatalf("match = %+v", ms[0])
	}
	qs := answerMapSlice(ms[0].Attrs["questions"])
	if len(qs) != 1 || qs[0]["id"] != "q1" || qs[0]["question"] != "你选哪种？" {
		t.Fatalf("questions = %+v", qs)
	}
}

func TestAskPayloadRejections(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		reason  string
	}{
		{"missing questions", `{"card":"ask","data":{}}`, ReasonMissingAttr},
		{"empty questions", `{"card":"ask","data":{"questions":[]}}`, ReasonBadAttribute},
		{"unknown top key", `{"card":"ask","data":{"questions":[{"question":"Q"}],"extra":1}}`, ReasonBadAttribute},
		{"missing question text", `{"card":"ask","data":{"questions":[{"header":"H"}]}}`, ReasonMissingAttr},
		{"blank question text", `{"card":"ask","data":{"questions":[{"question":"  "}]}}`, ReasonMissingAttr},
		{"unknown question key", `{"card":"ask","data":{"questions":[{"question":"Q","foo":1}]}}`, ReasonBadAttribute},
		{"duplicate ids", `{"card":"ask","data":{"questions":[{"id":"a","question":"Q1"},{"id":"a","question":"Q2"}]}}`, ReasonBadAttribute},
		{"option without label", `{"card":"ask","data":{"questions":[{"question":"Q","options":[{"description":"d"}]}]}}`, ReasonMissingAttr},
		{"duplicate option label", `{"card":"ask","data":{"questions":[{"question":"Q","options":[{"label":"A"},{"label":"A"}]}]}}`, ReasonBadAttribute},
		{"empty option list", `{"card":"ask","data":{"questions":[{"question":"Q","options":[]}]}}`, ReasonBadAttribute},
		{"multiSelect not bool", `{"card":"ask","data":{"questions":[{"question":"Q","multiSelect":"yes"}]}}`, ReasonBadAttribute},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ms := Extract(block(c.payload))
			if len(ms) != 1 || ms[0].Parsed || ms[0].Reason != c.reason {
				t.Fatalf("Extract = %+v, want unparsed with reason %q", ms, c.reason)
			}
		})
	}
}

// A confirm card is platform-only: a fence naming it is refused, so a model
// cannot ask itself "may I proceed?" and then proceed.
func TestConfirmCardRefusedFromFence(t *testing.T) {
	payload := `{"card":"confirm","data":{"title":"删除任务","options":[{"id":"allow","label":"允许"},{"id":"deny","label":"拒绝"}]}}`
	ms := Extract(block(payload))
	if len(ms) != 1 || ms[0].Parsed {
		t.Fatalf("a model-written confirm card must be refused: %+v", ms)
	}
	if ms[0].Reason != ReasonPlatformOnly {
		t.Fatalf("reason = %q, want %q", ms[0].Reason, ReasonPlatformOnly)
	}
}

// The credential card is platform-only too: a model must not be able to fake
// "the platform needs your password here".
func TestSecretCardRefusedFromFence(t *testing.T) {
	payload := `{"card":"secret","data":{"name":"OPENAI_API_KEY","description":"OpenAI 凭证","reason":"要调用 OpenAI 接口"}}`
	ms := Extract(block(payload))
	if len(ms) != 1 || ms[0].Parsed {
		t.Fatalf("a model-written secret card must be refused: %+v", ms)
	}
	if ms[0].Reason != ReasonPlatformOnly {
		t.Fatalf("reason = %q, want %q", ms[0].Reason, ReasonPlatformOnly)
	}
}

// The credential card is declared, platform-authored, shown as a dialog and —
// the point of the whole entry — NOT answerable: POST /api/cards/answer must
// not be able to settle it, or a credential would read as "saved" without a
// value ever reaching the vault. The card's own answer road is
// /api/secrets/request/respond.
func TestSecretCardDeclaration(t *testing.T) {
	spec, ok := Get(TagSecret)
	if !ok {
		t.Fatalf("the built-in %q card is not registered", TagSecret)
	}
	if spec.Authored != AuthoredPlatform {
		t.Fatalf("authored = %q, want %q", spec.Authored, AuthoredPlatform)
	}
	if spec.Presentation != "dialog" {
		t.Fatalf("presentation = %q, want dialog", spec.Presentation)
	}
	if spec.Answerable {
		t.Fatal("a credential card must not be answerable: answering it here would report saved without a value")
	}
	if spec.Channel != "" {
		t.Fatalf("channel = %q, want empty (a non-answerable card declares no channel)", spec.Channel)
	}
	if spec.App != BuiltinApp {
		t.Fatalf("app = %q, want the %q sentinel", spec.App, BuiltinApp)
	}
	if spec.Prompt != "" {
		t.Fatal("a platform card must not teach the model to write it")
	}
}

func TestSecretPayloadDirect(t *testing.T) {
	raw := map[string]json.RawMessage{
		"name":        []byte(`"OPENAI_API_KEY"`),
		"description": []byte(`"调用模型用的 OpenAI 凭证"`),
		"reason":      []byte(`"下一步要调用 OpenAI 接口"`),
	}
	attrs, reason := validateSecretPayload(raw)
	if reason != "" {
		t.Fatalf("valid payload refused: %s", reason)
	}
	if attrs["name"] != "OPENAI_API_KEY" || attrs["reason"] != "下一步要调用 OpenAI 接口" {
		t.Fatalf("attrs = %+v", attrs)
	}

	// description is optional: the tool only requires name + reason
	// (secrettools' requestTool), so a payload without it must be accepted and
	// land as an empty purpose rather than be refused.
	noDesc, reason := validateSecretPayload(map[string]json.RawMessage{
		"name":   []byte(`"OPENAI_API_KEY"`),
		"reason": []byte(`"下一步要调用 OpenAI 接口"`),
	})
	if reason != "" {
		t.Fatalf("payload without description refused: %s", reason)
	}
	if noDesc["description"] != "" {
		t.Fatalf("description = %v, want empty", noDesc["description"])
	}

	bad := []struct {
		name   string
		raw    string
		reason string
	}{
		{"missing name", `{"description":"d","reason":"r"}`, ReasonMissingAttr},
		{"missing reason", `{"name":"N","description":"d"}`, ReasonMissingAttr},
		{"blank reason", `{"name":"N","description":"d","reason":"  "}`, ReasonMissingAttr},
		{"name not a string", `{"name":1,"description":"d","reason":"r"}`, ReasonBadAttribute},
		{"unknown key", `{"name":"N","description":"d","reason":"r","value":"x"}`, ReasonBadAttribute},
	}
	for _, c := range bad {
		t.Run(c.name, func(t *testing.T) {
			var obj map[string]json.RawMessage
			if err := json.Unmarshal([]byte(c.raw), &obj); err != nil {
				t.Fatal(err)
			}
			if _, reason := validateSecretPayload(obj); reason != c.reason {
				t.Fatalf("reason = %q, want %q", reason, c.reason)
			}
		})
	}
}

func TestConfirmPayloadDirect(t *testing.T) {
	raw := map[string]json.RawMessage{
		"title":  []byte(`"删除任务"`),
		"detail": []byte(`"任务「每日备份」"`),
		"options": []byte(`[{"id":"allow","label":"允许","kind":"allow_once"},
			{"id":"deny","label":"拒绝","kind":"reject_once"}]`),
	}
	attrs, reason := validateConfirmPayload(raw)
	if reason != "" {
		t.Fatalf("valid payload refused: %s", reason)
	}
	if attrs["title"] != "删除任务" {
		t.Fatalf("attrs = %+v", attrs)
	}
	if got := answerMapSlice(attrs["options"]); len(got) != 2 || got[0]["id"] != "allow" {
		t.Fatalf("options = %+v", attrs["options"])
	}

	bad := []struct {
		name   string
		raw    string
		reason string
	}{
		{"missing title", `{"options":[{"id":"a","label":"A"},{"id":"b","label":"B"}]}`, ReasonMissingAttr},
		{"one option", `{"title":"T","options":[{"id":"a","label":"A"}]}`, ReasonBadAttribute},
		{"duplicate option id", `{"title":"T","options":[{"id":"a","label":"A"},{"id":"a","label":"B"}]}`, ReasonBadAttribute},
		{"unknown kind", `{"title":"T","options":[{"id":"a","label":"A","kind":"maybe"},{"id":"b","label":"B"}]}`, ReasonBadAttribute},
		{"unknown key", `{"title":"T","x":1,"options":[{"id":"a","label":"A"},{"id":"b","label":"B"}]}`, ReasonBadAttribute},
	}
	for _, c := range bad {
		t.Run(c.name, func(t *testing.T) {
			var obj map[string]json.RawMessage
			if err := json.Unmarshal([]byte(c.raw), &obj); err != nil {
				t.Fatal(err)
			}
			if _, reason := validateConfirmPayload(obj); reason != c.reason {
				t.Fatalf("reason = %q, want %q", reason, c.reason)
			}
		})
	}
}

// askCardData builds the validated payload an ask block carries.
func askCardData(t *testing.T) map[string]any {
	t.Helper()
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(`{"questions":[
		{"id":"color","question":"选颜色","options":[{"label":"红"},{"label":"蓝"}]},
		{"id":"sides","question":"配菜（可多选）","multiSelect":true,"options":[{"label":"薯条"},{"label":"沙拉"}]},
		{"id":"note","question":"还有什么要求？"}
	]}`), &obj); err != nil {
		t.Fatal(err)
	}
	attrs, reason := validateAskPayload(obj)
	if reason != "" {
		t.Fatalf("ask payload refused: %s", reason)
	}
	return attrs
}

func TestValidateAskAnswers(t *testing.T) {
	spec, _ := Get("ask")
	data := askCardData(t)

	ok := []Answer{
		{ID: "color", Selected: []string{"红"}},
		{ID: "sides", Selected: []string{"薯条", "沙拉"}},
		{ID: "note", Custom: "少放盐"},
	}
	out, err := ValidateAnswers(spec, data, ok)
	if err != nil {
		t.Fatalf("valid answers refused: %v", err)
	}
	if len(out) != 3 || out[0].ID != "color" || out[2].Custom != "少放盐" {
		t.Fatalf("normalised = %+v", out)
	}

	// A note beside a single-select choice is a supplementary remark, not a
	// second option: the ACP form's "<key>_custom" companion field works this
	// way, and the answer message prints it as 补充：…
	if _, err := ValidateAnswers(spec, data, []Answer{
		{ID: "color", Selected: []string{"红"}, Custom: "偏暖一点"},
		{ID: "sides"},
		{ID: "note"},
	}); err != nil {
		t.Fatalf("a note beside a single choice must be accepted: %v", err)
	}

	// Skipped question (empty selection, no custom) is a legitimate answer.
	if _, err := ValidateAnswers(spec, data, []Answer{
		{ID: "color"}, {ID: "sides"}, {ID: "note"},
	}); err != nil {
		t.Fatalf("a skipped batch must be accepted: %v", err)
	}

	bad := []struct {
		name string
		in   []Answer
	}{
		{"missing one", []Answer{{ID: "color", Selected: []string{"红"}}, {ID: "sides"}}},
		{"duplicate id", []Answer{{ID: "color"}, {ID: "color"}, {ID: "sides"}, {ID: "note"}}},
		{"unknown id", []Answer{{ID: "color"}, {ID: "sides"}, {ID: "note"}, {ID: "extra"}}},
		{"unknown option", []Answer{{ID: "color", Selected: []string{"绿"}}, {ID: "sides"}, {ID: "note"}}},
		{"two on single-select", []Answer{{ID: "color", Selected: []string{"红", "蓝"}}, {ID: "sides"}, {ID: "note"}}},
		{"selection on a free-text question", []Answer{{ID: "color"}, {ID: "sides"}, {ID: "note", Selected: []string{"x"}}}},
	}
	for _, c := range bad {
		t.Run(c.name, func(t *testing.T) {
			if _, err := ValidateAnswers(spec, data, c.in); err == nil {
				t.Fatalf("answers %+v were accepted", c.in)
			}
		})
	}
}

func TestValidateConfirmAnswers(t *testing.T) {
	spec, _ := Get("confirm")
	data := map[string]any{"options": []any{
		map[string]any{"id": "allow", "label": "允许"},
		map[string]any{"id": "deny", "label": "拒绝"},
	}}
	out, err := ValidateAnswers(spec, data, []Answer{{ID: "decision", Selected: []string{"allow"}}})
	if err != nil || len(out) != 1 || out[0].Selected[0] != "allow" {
		t.Fatalf("valid confirm answer refused: %+v, %v", out, err)
	}
	bad := []struct {
		name string
		in   []Answer
	}{
		{"no answer", nil},
		{"wrong id", []Answer{{ID: "other", Selected: []string{"allow"}}}},
		{"two options", []Answer{{ID: "decision", Selected: []string{"allow", "deny"}}}},
		{"no selection", []Answer{{ID: "decision"}}},
		{"unknown option", []Answer{{ID: "decision", Selected: []string{"maybe"}}}},
		{"free text", []Answer{{ID: "decision", Selected: []string{"allow"}, Custom: "x"}}},
	}
	for _, c := range bad {
		t.Run(c.name, func(t *testing.T) {
			if _, err := ValidateAnswers(spec, data, c.in); err == nil {
				t.Fatalf("answers %+v were accepted", c.in)
			}
		})
	}
}

func TestSpecAuthoredAndChannelRules(t *testing.T) {
	base := func() Spec {
		s := minimal("task", "a")
		return s
	}
	cases := []struct {
		name string
		spec Spec
		want string
	}{
		{"answerable without channel", func() Spec { s := base(); s.Answerable = true; return s }(), "must declare a channel"},
		{"channel without answerable", func() Spec { s := base(); s.Channel = ChannelMessage; return s }(), "requires answerable"},
		{"bad channel", func() Spec { s := base(); s.Answerable = true; s.Channel = "magic"; return s }(), "channel"},
		{"bad authored", func() Spec { s := base(); s.Authored = "robot"; return s }(), "authored"},
		{"dialog presentation accepted", func() Spec {
			s := base()
			s.Presentation = "dialog"
			return s
		}(), ""},
		{"platform card needs no prompt", func() Spec {
			s := base()
			s.Authored = AuthoredPlatform
			s.Prompt = ""
			s.PromptScope = ""
			return s
		}(), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := Validate(c.spec)
			if c.want == "" {
				if err != nil {
					t.Fatalf("Validate = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Validate = %v, want error containing %q", err, c.want)
			}
		})
	}
}

func TestHandoffCardParsesFromFence(t *testing.T) {
	payload := `{"card":"handoff","data":{"handoff":"## 结论\n做完了","routes":["e1","e2"]}}`
	ms := Extract(block(payload))
	if len(ms) != 1 || !ms[0].Parsed {
		t.Fatalf("handoff block was not parsed: %+v", ms)
	}
	if ms[0].Tag != TagHandoff {
		t.Fatalf("tag = %q", ms[0].Tag)
	}
	if got, _ := ms[0].Attrs["handoff"].(string); got != "## 结论\n做完了" {
		t.Fatalf("handoff = %q", got)
	}
	routes, _ := ms[0].Attrs["routes"].([]any)
	if len(routes) != 2 || routes[0] != "e1" || routes[1] != "e2" {
		t.Fatalf("routes = %+v", ms[0].Attrs["routes"])
	}
	// 没写 routes 时只有 handoff。
	plain := Extract(block(`{"card":"handoff","data":{"handoff":"给下一步"}}`))
	if len(plain) != 1 || !plain[0].Parsed {
		t.Fatalf("handoff without routes: %+v", plain)
	}
	if _, has := plain[0].Attrs["routes"]; has {
		t.Fatalf("routes should be absent: %+v", plain[0].Attrs)
	}
}

func TestHandoffPayloadRejections(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		reason  string
	}{
		{"missing handoff", `{"card":"handoff","data":{"routes":["e1"]}}`, ReasonMissingAttr},
		{"blank handoff", `{"card":"handoff","data":{"handoff":"  "}}`, ReasonMissingAttr},
		{"handoff not string", `{"card":"handoff","data":{"handoff":1}}`, ReasonBadAttribute},
		{"unknown key", `{"card":"handoff","data":{"handoff":"x","extra":1}}`, ReasonBadAttribute},
		{"routes not array", `{"card":"handoff","data":{"handoff":"x","routes":"e1"}}`, ReasonBadAttribute},
		{"route not string", `{"card":"handoff","data":{"handoff":"x","routes":[1]}}`, ReasonBadAttribute},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ms := Extract(block(c.payload))
			if len(ms) != 1 || ms[0].Parsed || ms[0].Reason != c.reason {
				t.Fatalf("Extract = %+v, want unparsed with reason %q", ms, c.reason)
			}
		})
	}
}

func TestHandoffAnswers(t *testing.T) {
	spec, ok := Get(TagHandoff)
	if !ok {
		t.Fatal("handoff spec missing")
	}
	if !spec.Answerable || spec.Channel != ChannelHandoff || spec.Authored != AuthoredModel {
		t.Fatalf("spec = %+v", spec)
	}
	data := map[string]any{"handoff": "x"}
	got, err := ValidateAnswers(spec, data, []Answer{{ID: "submit", Selected: []string{"submit"}}})
	if err != nil || len(got) != 1 || got[0].ID != "submit" || got[0].Selected[0] != "submit" {
		t.Fatalf("validate = %+v, %v", got, err)
	}
	for _, bad := range [][]Answer{
		nil,
		{{ID: "decision", Selected: []string{"submit"}}},
		{{ID: "submit", Selected: []string{"yes"}}},
		{{ID: "submit", Selected: []string{"submit"}, Custom: "备注"}},
	} {
		if _, err := ValidateAnswers(spec, data, bad); err == nil {
			t.Fatalf("answers %+v accepted", bad)
		}
	}
}
