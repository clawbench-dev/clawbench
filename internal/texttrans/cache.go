package texttrans

import (
	"context"
	"database/sql"
	"errors"

	"clawbench/internal/store"
)

// getCached returns a stored translation for (hash, lang).
//
// A miss is (zero, false, nil) — "not translated yet" is an ordinary state.
func getCached(hash, lang string) (Translation, bool, error) {
	t := Translation{TargetLang: lang}
	err := store.ReadDB().QueryRowContext(
		context.Background(),
		`SELECT body, model, created_at FROM text_translations WHERE content_hash = ? AND target_lang = ?`,
		hash, lang,
	).Scan(&t.Text, &t.Model, &t.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Translation{}, false, nil
	}
	if err != nil {
		return Translation{}, false, err
	}
	return t, true, nil
}

// saveCached upserts one translation. Re-translating the same content replaces
// the row instead of accumulating history.
func saveCached(hash string, t Translation) error {
	_, err := store.WriteExec(
		`INSERT INTO text_translations (content_hash, target_lang, body, model, created_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(content_hash, target_lang) DO UPDATE SET
		   body = excluded.body,
		   model = excluded.model,
		   created_at = excluded.created_at`,
		hash, t.TargetLang, t.Text, t.Model, t.CreatedAt,
	)
	return err
}
