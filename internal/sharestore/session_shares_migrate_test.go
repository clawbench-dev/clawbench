package sharestore

import (
	"testing"

	"clawbench/internal/testfixtures"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// MigrateSessionSharesToIDOnly rebuilds the legacy session_shares table (frozen
// JSON payload + redundant title/backend/message_count copies) into the
// token/session_id/message_ids shape.
//
// Every existing row is DISCARDED on purpose: a legacy row's selection lived
// inside the payload, so keeping it would leave message_ids at the '[]' default
// — which reads as "nothing left to show", i.e. a link that 404s.
//
// The InitDB path is already covered end-to-end in internal/service; this is
// the same rebuild checked against the store package's own fixture so a change
// here fails at the source.
func TestMigrateSessionSharesToIDOnly_RebuildsTable(t *testing.T) {
	db := testfixtures.ShareTTLDB(t)
	defer func() { _ = db.Close() }()

	_, err := db.Exec(`DROP TABLE session_shares`)
	require.NoError(t, err)
	_, err = db.Exec(`CREATE TABLE session_shares (
		token TEXT PRIMARY KEY,
		session_id TEXT NOT NULL,
		title TEXT NOT NULL DEFAULT '',
		backend TEXT NOT NULL DEFAULT '',
		message_count INTEGER NOT NULL DEFAULT 0,
		payload TEXT NOT NULL,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO session_shares (token, session_id, title, backend, message_count, payload)
		VALUES ('legacy', 'sess-1', 'old title', 'codebuddy', 3, '{"version":1}')`)
	require.NoError(t, err)

	require.NoError(t, MigrateSessionSharesToIDOnly())

	// The legacy columns are gone.
	for _, col := range []string{"payload", "title", "backend", "message_count"} {
		var n int
		require.NoError(t, db.QueryRow(
			"SELECT COUNT(*) FROM pragma_table_info('session_shares') WHERE name = ?", col,
		).Scan(&n))
		assert.Zero(t, n, "column %q must be dropped by the migration", col)
	}

	// The legacy row is discarded, not converted.
	var rows int
	require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM session_shares").Scan(&rows))
	assert.Zero(t, rows, "legacy rows must be discarded")

	// The new shape accepts a row.
	_, err = db.Exec(`INSERT INTO session_shares (token, session_id, message_ids) VALUES ('t', 'sess-1', '[1,2]')`)
	require.NoError(t, err)

	// DROP TABLE took the index with it; the rebuild must put it back.
	var idx int
	require.NoError(t, db.QueryRow(
		"SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_session_shares_session'",
	).Scan(&idx))
	assert.Equal(t, 1, idx, "idx_session_shares_session must be recreated after the rebuild")

	// The unique index is live, not just present: a second share for the same
	// session must be rejected.
	_, err = db.Exec(`INSERT INTO session_shares (token, session_id, message_ids) VALUES ('t2', 'sess-1', '[3]')`)
	require.Error(t, err, "the unique index on session_id must be enforced")
}
