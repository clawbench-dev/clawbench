package common

import "strings"

// CardPendingDetailMarkdown renders a card that is waiting for the user as
// Markdown: the card's title on a labeled line, then the one-line detail under
// it. DingTalk's sampleMarkdown and Feishu's cards display it verbatim.
//
// The IM hint is a NOTICE, not a form: the user answers the card in ClawBench
// (the card lives in its session's chat panel), so nothing here offers a reply
// command or pretends the message itself can be answered.
func CardPendingDetailMarkdown(title, detail string) string {
	var b strings.Builder
	if title = strings.TrimSpace(title); title != "" {
		b.WriteString(LabelValue(T("PushLabelCard"), title))
		b.WriteString("\n\n")
	}
	if detail = strings.TrimSpace(detail); detail != "" {
		b.WriteString(detail)
		b.WriteString("\n\n")
	}
	return b.String()
}

// CardPendingDetailText is the plain-text form for WeChat, which renders no
// Markdown at all.
func CardPendingDetailText(title, detail string) string {
	var b strings.Builder
	if title = strings.TrimSpace(title); title != "" {
		b.WriteString(LabelValuePlain(T("PushLabelCard"), title))
		b.WriteString("\n")
	}
	if detail = strings.TrimSpace(detail); detail != "" {
		b.WriteString(detail)
		b.WriteString("\n")
	}
	return b.String()
}
