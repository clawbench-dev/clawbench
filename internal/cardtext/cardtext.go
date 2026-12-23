// Package cardtext renders the platform's answerable cards (ask / confirm) as
// human-readable text for the places that read a conversation without the chat
// UI: IM push notifications, TTS, the recommendation prompt, group-chat
// injections and the built-in agent's history replay.
//
// It reads `card` blocks straight out of the content blocks — the model's ask
// card is a declared card (internal/cardkit "ask"), so every consumer reads the
// same payload instead of re-parsing a markup format. The package depends on
// model + i18n only (leaves), so every layer can import it.
package cardtext

import (
	"strings"

	"clawbench/internal/i18n"
	"clawbench/internal/model"
)

// Option is one selectable answer of a question.
type Option struct {
	Label       string
	Description string
}

// Question is one question an ask card put to the user.
type Question struct {
	// ID is the stable question id (echoed in the answer batch).
	ID string
	// Header is the optional short heading.
	Header string
	// Question is the question text.
	Question string
	// MultiSelect reports whether several options may be chosen.
	MultiSelect bool
	// Options are the choices offered; empty means a free-text answer.
	Options []Option
}

// QuestionsFromData reads the validated ask payload (the card block's Input)
// into questions. Unknown or malformed entries are skipped: this is a reader,
// not a validator — cardkit already validated the payload when the block was
// built.
func QuestionsFromData(data map[string]any) []Question {
	raw, ok := data["questions"]
	if !ok {
		return nil
	}
	list, ok := raw.([]any)
	if !ok {
		if typed, ok := raw.([]map[string]any); ok {
			list = make([]any, 0, len(typed))
			for _, q := range typed {
				list = append(list, q)
			}
		} else {
			return nil
		}
	}
	out := make([]Question, 0, len(list))
	for i, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		q := Question{
			ID:          str(m["id"]),
			Header:      str(m["header"]),
			Question:    str(m["question"]),
			MultiSelect: m["multiSelect"] == true,
		}
		if q.ID == "" {
			q.ID = "q" + itoa(i+1)
		}
		if opts, ok := m["options"].([]any); ok {
			for _, o := range opts {
				opt, ok := o.(map[string]any)
				if !ok {
					continue
				}
				q.Options = append(q.Options, Option{
					Label:       str(opt["label"]),
					Description: str(opt["description"]),
				})
			}
		}
		out = append(out, q)
	}
	return out
}

// AskQuestions collects the ask cards of one assistant message's blocks, in
// order. Sub-agent blocks are skipped: a child's question is not the main
// agent's question to the user.
func AskQuestions(blocks []model.ContentBlock) []Question {
	var out []Question
	for _, b := range blocks {
		if b.ParentToolCallID != "" || b.Type != "card" || b.Name != "ask" {
			continue
		}
		out = append(out, QuestionsFromData(b.Input)...)
	}
	return out
}

// Confirms reports the confirm cards (the platform's "needs confirmation"
// cards) carried by blocks, in order. Sub-agent blocks are skipped.
func Confirms(blocks []model.ContentBlock) []map[string]any {
	var out []map[string]any
	for _, b := range blocks {
		if b.ParentToolCallID != "" || b.Type != "card" || b.Name != "confirm" {
			continue
		}
		out = append(out, b.Input)
	}
	return out
}

// PlainText renders questions as the single flowing sentence spoken channels
// read aloud: "Question (Header): Option — description, Option2".
func PlainText(qs []Question) string {
	var b strings.Builder
	for i, q := range qs {
		if i > 0 {
			b.WriteString(" ")
		}
		if q.Question == "" && q.Header != "" {
			b.WriteString(q.Header)
		} else {
			b.WriteString(q.Question)
			if q.Header != "" {
				b.WriteString(" (")
				b.WriteString(q.Header)
				b.WriteString(")")
			}
		}
		if len(q.Options) > 0 {
			b.WriteString(": ")
			for j, opt := range q.Options {
				if j > 0 {
					b.WriteString(", ")
				}
				b.WriteString(opt.Label)
				if opt.Description != "" && opt.Description != opt.Label {
					b.WriteString(" — ")
					b.WriteString(opt.Description)
				}
			}
		}
	}
	return b.String()
}

// FenceBlock renders one ask card back into the cb-card fence the model writes,
// so the built-in agent's history replay hands it the same shape its prompt
// teaches (a prose paraphrase reads as a second, conflicting example and got
// imitated).
func FenceBlock(qs []Question) string {
	if len(qs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("```cb-card\n{\"card\":\"ask\",\"data\":{\"questions\":[")
	for i, q := range qs {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`{"id":`)
		b.WriteString(jsonString(q.ID))
		if q.Header != "" {
			b.WriteString(`,"header":`)
			b.WriteString(jsonString(q.Header))
		}
		b.WriteString(`,"question":`)
		b.WriteString(jsonString(q.Question))
		if q.MultiSelect {
			b.WriteString(`,"multiSelect":true`)
		}
		if len(q.Options) > 0 {
			b.WriteString(`,"options":[`)
			for j, opt := range q.Options {
				if j > 0 {
					b.WriteByte(',')
				}
				b.WriteString(`{"label":`)
				b.WriteString(jsonString(opt.Label))
				if opt.Description != "" {
					b.WriteString(`,"description":`)
					b.WriteString(jsonString(opt.Description))
				}
				b.WriteByte('}')
			}
			b.WriteByte(']')
		}
		b.WriteByte('}')
	}
	b.WriteString("]}}\n```")
	return b.String()
}

// AnswerMessage renders an answer batch as the user message the chat shows, in
// the same wording the old card submit produced: one bold question heading per
// answered question, then "答：A、B" (labels) and/or "补充：note".
//
// Skipped questions (no selection, no custom text) are left out and do not
// advance the numbering. The returned string is empty when nothing was
// answered.
func AnswerMessage(qs []Question, answers []model.CardAnswer) string {
	if len(answers) == 0 {
		return ""
	}
	loc := i18n.LocalizerForLocale(model.Language)
	answerPrefix := i18n.T(loc, "AskAnswerPrefix")
	answerJoin := i18n.T(loc, "AskAnswerJoin")
	supplementPrefix := i18n.T(loc, "AskSupplementaryPrefix")
	fallback := i18n.T(loc, "AskQuestionFallback")

	byID := make(map[string]Question, len(qs))
	for _, q := range qs {
		byID[q.ID] = q
	}
	blocks := make([]string, 0, len(answers))
	for _, a := range answers {
		labels := make([]string, 0, len(a.Selected))
		for _, s := range a.Selected {
			if strings.TrimSpace(s) != "" {
				labels = append(labels, s)
			}
		}
		note := strings.TrimSpace(a.Custom)
		if len(labels) == 0 && note == "" {
			continue
		}
		q := byID[a.ID]
		heading := collapseSpace(q.Question)
		if heading == "" {
			heading = collapseSpace(q.Header)
		}
		if heading == "" {
			heading = fallback
		}
		lines := []string{"**" + itoa(len(blocks)+1) + ". " + heading + "**"}
		if len(labels) > 0 {
			lines = append(lines, answerPrefix+strings.Join(labels, answerJoin))
		}
		if note != "" {
			prefix := answerPrefix
			if len(labels) > 0 {
				prefix = supplementPrefix
			}
			lines = append(lines, prefix+note)
		}
		blocks = append(blocks, strings.Join(lines, "\n"))
	}
	return strings.Join(blocks, "\n\n")
}

// collapseSpace collapses every whitespace run to one space and trims.
func collapseSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func jsonString(s string) string {
	escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`, "\t", `\t`).Replace(s)
	return `"` + escaped + `"`
}

// itoa renders a small non-negative integer without importing strconv at every
// call site.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
