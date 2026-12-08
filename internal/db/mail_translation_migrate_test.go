package db

import (
	"database/sql"
	"testing"

	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// Databases created before the reader kept the mail's markup have no
// body_html column; the migration must add it without losing existing rows.
func TestEnsureMailTranslationBodyHTML(t *testing.T) {
	d, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	d.SetMaxOpenConns(1)
	restore := store.SetDBForTest(d, d)
	t.Cleanup(func() {
		restore()
		_ = d.Close()
	})

	// The old shape: plain-text translations only.
	_, err = store.WriteExec(`CREATE TABLE mail_translations (
		message_id  INTEGER NOT NULL,
		target_lang TEXT NOT NULL,
		body        TEXT NOT NULL DEFAULT '',
		model       TEXT NOT NULL DEFAULT '',
		created_at  INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (message_id, target_lang)
	)`)
	require.NoError(t, err)
	_, err = store.WriteExec(
		`INSERT INTO mail_translations (message_id, target_lang, body) VALUES (1, 'zh', '旧译文')`,
	)
	require.NoError(t, err)

	require.NoError(t, ensureMailTranslationBodyHTML())
	// Running again on an already-migrated database must not fail.
	require.NoError(t, ensureMailTranslationBodyHTML())

	var body, bodyHTML string
	require.NoError(t, store.ReadDB().QueryRow(
		`SELECT body, body_html FROM mail_translations WHERE message_id = 1 AND target_lang = 'zh'`,
	).Scan(&body, &bodyHTML))
	assert.Equal(t, "旧译文", body)
	assert.Equal(t, "", bodyHTML, "old rows read as plain text")
}
