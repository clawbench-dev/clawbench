package common

import (
	"strings"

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
	// TemplateContent is a quoted-message body placeholder (quote envelope).
	TemplateContent = "Content"
	// TemplateIndices is the comma-joined attachment index list.
	TemplateIndices = "Indices"
	// TemplateValue is a user-supplied value echoed back in a refusal.
	TemplateValue = "Value"
	// TemplateName is a person's or group's display name (pairing requests).
	TemplateName = "Name"
)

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

// TurnOutcome is how an IM-originated turn ended, as the executor reports it.
// The zero value is TurnCompleted so a caller that cannot tell keeps the
// neutral wording rather than falsely claiming the user stopped the request.
type TurnOutcome int

const (
	// TurnCompleted: the answer is final.
	TurnCompleted TurnOutcome = iota
	// TurnInterrupted: stopped on purpose (the user, a group member, or a
	// server restart ended it).
	TurnInterrupted
	// TurnFailed: the backend errored; nothing more will arrive for this turn.
	TurnFailed
)

// TurnOutcomeNote is the closing line a non-completed turn states about itself,
// or "" when the turn finished normally.
func TurnOutcomeNote(outcome TurnOutcome) string {
	switch outcome {
	case TurnInterrupted:
		return T("PushTurnInterrupted")
	case TurnFailed:
		return T("PushTurnFailed")
	case TurnCompleted:
		return ""
	}
	return ""
}

// WithTurnOutcomeNote appends that line to a reply as its own paragraph. An
// empty reply becomes the note alone, so a card that streamed nothing still
// explains why it stayed blank.
func WithTurnOutcomeNote(text string, outcome TurnOutcome) string {
	note := TurnOutcomeNote(outcome)
	switch {
	case note == "":
		return text
	case strings.TrimSpace(text) == "":
		return note
	default:
		return text + "\n\n" + note
	}
}
