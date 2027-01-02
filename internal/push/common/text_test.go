package common

import (
	"strings"
	"testing"

	"clawbench/internal/model"
)

// common.T must follow model.Language at call time (not capture it once), since
// the frontend can switch the UI language while the server keeps running — the
// push backends read the persisted value on every message.
func TestT_FollowsModelLanguage(t *testing.T) {
	orig := model.Language
	defer func() { model.Language = orig }()

	model.Language = "en"
	en := T("PushMessageSent")
	model.Language = "zh"
	zh := T("PushMessageSent")

	if en == zh {
		t.Fatalf("T did not follow model.Language: en=%q zh=%q", en, zh)
	}
	if strings.Contains(zh, "Message sent") {
		t.Errorf("zh rendering leaked English: %q", zh)
	}
}

// A missing key falls back to the key itself (i18n.T's contract), so a typo is
// visible rather than rendering an empty message.
func TestT_MissingKeyFallsBackToKey(t *testing.T) {
	orig := model.Language
	defer func() { model.Language = orig }()
	model.Language = "en"

	if got := T("NoSuchPushKeyXYZ"); got != "NoSuchPushKeyXYZ" {
		t.Errorf("expected key fallback, got %q", got)
	}
}

// Template data is interpolated, not left as a literal placeholder.
func TestT_InterpolatesTemplateData(t *testing.T) {
	orig := model.Language
	defer func() { model.Language = orig }()
	model.Language = "en"

	got := T("PushSessionNotFound", map[string]any{"ID": "deadbeef"})
	if strings.Contains(got, "{{") {
		t.Errorf("placeholder not interpolated: %q", got)
	}
	if !strings.Contains(got, "deadbeef") {
		t.Errorf("expected the ID in the output, got %q", got)
	}
}

// FormatSessionLabel falls back to the localized untitled placeholder: the
// session id is not an addressing form any more, so showing a truncated one
// would only give the user a second, unroutable name to read.
func TestFormatSessionLabel_LocalizedPrefix(t *testing.T) {
	orig := model.Language
	defer func() { model.Language = orig }()

	model.Language = "en"
	if got := FormatSessionLabel("a1b2c3d4e5f6", ""); got != T("PushNoTitle") {
		t.Errorf("en label = %q", got)
	}
	model.Language = "zh"
	if got := FormatSessionLabel("a1b2c3d4e5f6", ""); got != T("PushNoTitle") {
		t.Errorf("zh label = %q", got)
	}
	// A titled session is returned verbatim regardless of locale.
	if got := FormatSessionLabel("a1b2c3d4e5f6", "My Session"); got != "My Session" {
		t.Errorf("titled label = %q", got)
	}
}

// The reply must name the command: without it the user cannot tell which part
// of their request was dropped.
func TestCommandWithAttachmentText_NamesTheCommand(t *testing.T) {
	got := CommandWithAttachmentText("new")
	if !strings.Contains(got, "new") {
		t.Fatalf("reply must name the command, got %q", got)
	}
	if strings.TrimSpace(got) == "" {
		t.Fatal("reply must not be empty")
	}
}

// /help is the only way an IM user discovers the commands, so every command the
// parser accepts must appear in the body. The text is hand-written prose, which
// is exactly why a command added without a matching line would stay invisible.

// The help text must say what happens when there is no default session: the
// bot replies with the list instead of guessing. A first-time user only ever
// sees that branch, and the old text read as if an untargeted message always
// had somewhere to go.
func TestHelpText_StatesNoDefaultSessionFallback(t *testing.T) {
	orig := model.Language
	defer func() { model.Language = orig }()

	for _, tc := range []struct{ lang, want string }{
		{"zh", "会话列表"},
		{"en", "session list"},
	} {
		model.Language = tc.lang
		if body := HelpText(); !strings.Contains(body, tc.want) {
			t.Errorf("%s help must mention the %q fallback, got %q", tc.lang, tc.want, body)
		}
	}
}

func TestHelpText_ListsEveryCommand(t *testing.T) {
	orig := model.Language
	defer func() { model.Language = orig }()

	words := []string{
		SessionListCommand,
		SessionShowCommand,
		SessionStopCommand,
		SessionNewCommand,
		SessionStatusCommand,
		SessionModelCommand,
		SessionPushCommand,
		SessionHelpCommand,
	}

	for _, lang := range []string{"en", "zh"} {
		model.Language = lang
		body := HelpText()
		if strings.TrimSpace(body) == "" || body == "PushHelpBody" {
			t.Fatalf("%s: help body is missing or untranslated: %q", lang, body)
		}
		// Each command must be its own list item. Markdown renderers (DingTalk,
		// Feishu cards) merge consecutive plain lines into a single paragraph, so
		// a one-line-per-command body without bullets arrives as one run-on blob.
		lines := strings.Split(body, "\n")
		for _, word := range words {
			documented := false
			for _, line := range lines {
				if strings.HasPrefix(line, "- ") && strings.Contains(line, word) {
					documented = true
					break
				}
			}
			if !documented {
				t.Errorf("%s: %q must be documented as its own list item, got body:\n%s", lang, word, body)
			}
		}
		// The "@{shortID}" form is not a command, but it is the other half of
		// the addressing model — a body without it omits how to target a session.
		if !strings.Contains(body, "@") {
			t.Errorf("%s: help body does not explain the @sessionID form", lang)
		}
	}
}

// The "label: value" separator belongs to the locale, not to a Go format
// string: Chinese writes it full-width (：) and English half-width (:). This is
// what the hardcoded-CJK guard is protecting — before this, every IM line of the
// form "Session：…" rendered a Chinese colon in English too.
func TestLabelValue_FollowsLocaleSeparator(t *testing.T) {
	orig := model.Language
	defer func() { model.Language = orig }()

	model.Language = "zh"
	if got := LabelValue("会话", "标题"); got != "**会话**：标题" {
		t.Errorf("zh bold: got %q", got)
	}
	if got := LabelValuePlain("会话", "标题"); got != "会话：标题" {
		t.Errorf("zh plain: got %q", got)
	}

	model.Language = "en"
	if got := LabelValue("Session", "Title"); got != "**Session**: Title" {
		t.Errorf("en bold: got %q", got)
	}
	if got := LabelValuePlain("Session", "Title"); got != "Session: Title" {
		t.Errorf("en plain: got %q", got)
	}
}

// The heading form carries no value: its content follows on the next lines.
func TestLabelHeading_FollowsLocaleSeparator(t *testing.T) {
	orig := model.Language
	defer func() { model.Language = orig }()

	model.Language = "zh"
	if got := LabelHeading("需要你选择"); got != "**需要你选择**：" {
		t.Errorf("zh: got %q", got)
	}
	if got := LabelHeadingPlain("需要你选择"); got != "需要你选择：" {
		t.Errorf("zh plain: got %q", got)
	}

	model.Language = "en"
	if got := LabelHeading("Choice"); got != "**Choice**:" {
		t.Errorf("en: got %q", got)
	}
	if got := LabelHeadingPlain("Choice"); got != "Choice:" {
		t.Errorf("en plain: got %q", got)
	}
}
