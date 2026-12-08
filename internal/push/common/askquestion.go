package common

import (
	"strings"

	"clawbench/internal/askquestion"
	"clawbench/internal/model"
)

// AskQuestionMarkdown renders question cards as the Markdown bullet list the IM
// push drops into the chat.
//
// Why this exists: a question card is a `<clawbench-ask-question>` tag (or the
// converted AskUserQuestion tool block) that the UI draws as buttons. IM has no
// such card, so before this renderer the tag reached the chat as raw XML, or
// vanished together with the tag — either way the user was told "Action
// requires approval" style notifications with no question and no options.
//
// The shape matches the permission detail beside it ("**Label**: value"), so a
// notification reads the same whether the AI is asking for an approval or for a
// choice. Markup is omitted entirely for WeChat (see AskQuestionText): WeChat
// renders no Markdown at all.
//
// Returns "" when the blocks carry no card, which is the caller's signal to
// fall back to the ordinary reply text unchanged.
func AskQuestionMarkdown(blocks []model.ContentBlock) string {
	return askQuestionBody(blocks, true)
}

// AskQuestionText is AskQuestionMarkdown without markup, for WeChat.
func AskQuestionText(blocks []model.ContentBlock) string {
	return askQuestionBody(blocks, false)
}

func askQuestionBody(blocks []model.ContentBlock, markup bool) string {
	items := askQuestionItems(blocks)
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	if markup {
		b.WriteString(LabelHeading(T("PushLabelQuestion")) + "\n")
	} else {
		b.WriteString(LabelHeadingPlain(T("PushLabelQuestion")) + "\n")
	}
	for _, it := range items {
		writeAskQuestionItem(&b, it)
	}
	return strings.TrimRight(b.String(), "\n")
}

// writeAskQuestionItem renders one question: its text, then one line per option.
//
// The option description is included only when it says something the label does
// not (see askquestion.writeOptions for the same rule) — "A — A" reads as a bug.
func writeAskQuestionItem(b *strings.Builder, it askquestion.Item) {
	question := it.Question
	if question == "" {
		question = it.Header
	}
	if question != "" {
		b.WriteString("- " + question + "\n")
	}
	for _, o := range it.Options {
		label := strings.TrimSpace(o.Label)
		if label == "" {
			continue
		}
		b.WriteString("  - " + label)
		if d := strings.TrimSpace(o.Description); d != "" && d != label {
			b.WriteString(" — " + d)
		}
		b.WriteString("\n")
	}
}

// AskQuestionSpoken renders question cards as the single flowing sentence a
// voice channel reads aloud: "Which approach? (Approach): Option A — Fast,
// Option B — Safe".
//
// Separate from AskQuestionMarkdown on purpose: a list is read with the eyes, a
// comma-joined sentence is read with the ears. The wording also comes from
// askquestion.PlainText, the one shape the recommendation prompt already uses,
// so what the user hears matches what the assistant is told it asked.
//
// Returns "" when the blocks carry no card.
func AskQuestionSpoken(blocks []model.ContentBlock) string {
	items := askQuestionItems(blocks)
	if len(items) == 0 {
		return ""
	}
	return askquestion.PlainText(items)
}

// askQuestionItems collects the cards from an assistant message's blocks.
//
// Sub-agent blocks are skipped: their cards are not the main agent's question,
// and surfacing one would put the user in front of a choice the agent never
// asked them (see ConvertCardBlocks for the same rule).
func askQuestionItems(blocks []model.ContentBlock) []askquestion.Item {
	var items []askquestion.Item
	for _, b := range blocks {
		if b.ParentToolCallID != "" {
			continue
		}
		switch b.Type {
		case "tool_use":
			if strings.EqualFold(b.Name, "AskUserQuestion") {
				items = append(items, askquestion.NormalizeInput(b.Input)...)
			}
		case "text":
			items = append(items, askquestion.AllItems(askquestion.Extract(b.Text))...)
		}
	}
	return items
}
