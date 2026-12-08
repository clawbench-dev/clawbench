package mailstore

import (
	"context"
	"database/sql"
	"errors"

	"clawbench/internal/store"
)

// MailTranslation is one cached translated body.
//
// Translations are keyed by (message, target language): the same mail opened in
// two languages keeps two rows, and asking for the same language again is free.
type MailTranslation struct {
	MessageID  int64  `json:"messageId"`
	TargetLang string `json:"targetLang"`
	Body       string `json:"body"`
	// BodyHTML is the translated mail with its original markup (images, tables,
	// links) kept in place. Empty when the mail had no HTML part, or when the
	// HTML translation could not be aligned and the plain-text one was used.
	BodyHTML  string `json:"bodyHtml"`
	Model     string `json:"model"`
	CreatedAt int64  `json:"createdAt"`
}

// GetMailTranslation returns the cached translation, if one exists.
//
// A missing row is (zero, false, nil) — "not translated yet" is an ordinary
// state, not an error.
func GetMailTranslation(messageID int64, targetLang string) (MailTranslation, bool, error) {
	t := MailTranslation{MessageID: messageID, TargetLang: targetLang}
	err := store.ReadDB().QueryRowContext(
		context.Background(),
		`SELECT body, body_html, model, created_at FROM mail_translations WHERE message_id = ? AND target_lang = ?`,
		messageID, targetLang,
	).Scan(&t.Body, &t.BodyHTML, &t.Model, &t.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return MailTranslation{}, false, nil
	}
	if err != nil {
		return MailTranslation{}, false, err
	}
	return t, true, nil
}

// LatestMailTranslation returns the most recently produced translation of a
// message, whichever language it is in.
//
// The reader uses it to restore the translation it showed last time: reopening
// a mail must not start from an empty state when the work was already done.
func LatestMailTranslation(messageID int64) (MailTranslation, bool, error) {
	t := MailTranslation{MessageID: messageID}
	err := store.ReadDB().QueryRowContext(
		context.Background(),
		`SELECT target_lang, body, body_html, model, created_at FROM mail_translations
		 WHERE message_id = ? ORDER BY created_at DESC, target_lang LIMIT 1`,
		messageID,
	).Scan(&t.TargetLang, &t.Body, &t.BodyHTML, &t.Model, &t.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return MailTranslation{}, false, nil
	}
	if err != nil {
		return MailTranslation{}, false, err
	}
	return t, true, nil
}

// SaveMailTranslation upserts a translation. Translating the same message into
// the same language again (the explicit "retranslate" action) replaces the row
// instead of accumulating history.
func SaveMailTranslation(t MailTranslation) error {
	_, err := store.WriteExec(
		`INSERT INTO mail_translations (message_id, target_lang, body, body_html, model, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(message_id, target_lang) DO UPDATE SET
		   body = excluded.body,
		   body_html = excluded.body_html,
		   model = excluded.model,
		   created_at = excluded.created_at`,
		t.MessageID, t.TargetLang, t.Body, t.BodyHTML, t.Model, t.CreatedAt,
	)
	return err
}
