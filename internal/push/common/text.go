package common

import (
	"clawbench/internal/i18n"
	"clawbench/internal/model"
)

// T localizes one message for the IM push backends.
//
// The push backends run on their own goroutines — an inbound IM callback or a
// terminal-event hook — with no HTTP request in scope, so they cannot use the
// per-request localizer. They read the language the frontend persists to the
// server (model.Language) instead, exactly like service.AutoContinuePrompt.
// Without this the bot wrote Chinese into every user's chat regardless of the
// UI language.
//
// Falls back to the message key when a translation is missing, matching
// i18n.T's contract, so a typo shows up as a visible key rather than an empty
// message.
func T(messageID string, templateData ...map[string]any) string {
	return i18n.T(i18n.LocalizerForLocale(model.Language), messageID, templateData...)
}

// Template placeholders shared by several push strings. Kept as constants
// because a typo in one of these silently renders "{{.Count}}" into the chat,
// and because every push backend uses the same names across many call sites.
const (
	// TemplateCount is the message count placeholder (queued/files).
	TemplateCount = "Count"
	// TemplateLabel is the session label placeholder.
	TemplateLabel = "Label"
	// TemplateID is the short session id placeholder.
	TemplateID = "ID"
	// TemplateTotal is the "out of how many" placeholder (truncated lists).
	TemplateTotal = "Total"
	// TemplateProject is the project path/label placeholder.
	TemplateProject = "Project"
	// TemplateCommand is the slash-command word placeholder.
	TemplateCommand = "Command"
	// TemplateValue is the value placeholder of a "label: value" line.
	TemplateValue = "Value"
)

// LabelValue joins a localized label and its value into one line, taking the
// separator from the locale table (see PushLabelValue).
//
// The separator has to live in the copy, not in a Go format string: Chinese
// writes the full-width colon (：) and English the half-width one (:), so a
// literal in code renders one of the two languages wrong. Every IM line of the
// form "Session：…" / "Project：…" goes through here for that reason.
func LabelValue(label, value string) string {
	return T("PushLabelValue", map[string]any{TemplateLabel: label, TemplateValue: value})
}

// LabelValuePlain is LabelValue without the Markdown emphasis, for WeChat.
func LabelValuePlain(label, value string) string {
	return T("PushLabelValuePlain", map[string]any{TemplateLabel: label, TemplateValue: value})
}

// LabelHeading renders a label followed by a block of content on the following
// lines, with the same locale-owned separator as LabelValue.
func LabelHeading(label string) string {
	return T("PushLabelHeading", map[string]any{TemplateLabel: label})
}

// LabelHeadingPlain is LabelHeading without the Markdown emphasis, for WeChat.
func LabelHeadingPlain(label string) string {
	return T("PushLabelHeadingPlain", map[string]any{TemplateLabel: label})
}

// CommandWithAttachmentText is the reply for a slash command that arrived
// together with an attachment.
//
// Commands are not routed to a session, and the attachment path delivers
// Route.Message (which a command leaves empty) — so silently continuing would
// post an empty message and drop the command word. Both backends answer with
// this instead: it names the command and tells the user to send the files
// separately, which is the only way to get both.
func CommandWithAttachmentText(command string) string {
	return T("PushCommandWithAttachment", map[string]any{TemplateCommand: command})
}

// HelpText is the command reference returned by "/help".
//
// It is one i18n string rather than a list assembled per channel so all three
// backends show the same commands: a channel composing its own list would drift
// the moment a command is added. Markdown channels use it verbatim; WeChat
// strips the emphasis markers first.
func HelpText() string {
	return T("PushHelpBody")
}
