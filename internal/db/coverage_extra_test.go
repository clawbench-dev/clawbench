package db

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func openCoverageMemDB(t *testing.T) *sql.DB {
	t.Helper()
	d, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	d.SetMaxOpenConns(1)
	restore := store.SetDBForTest(d, d)
	t.Cleanup(func() {
		restore()
		_ = d.Close()
	})
	return d
}

func TestMigrateSessionSharesToIDOnlyCoverage(t *testing.T) {
	d := openCoverageMemDB(t)
	_, err := d.Exec(`
		CREATE TABLE session_shares (token TEXT PRIMARY KEY, session_id TEXT, payload TEXT);
		INSERT INTO session_shares (token, session_id, payload) VALUES ('t1', 's1', '{}');
	`)
	require.NoError(t, err)

	require.NoError(t, migrateSessionSharesToIDOnly())

	// Old row discarded, new shape present, index recreated.
	var n int
	require.NoError(t, d.QueryRow(`SELECT COUNT(*) FROM session_shares`).Scan(&n))
	assert.Equal(t, 0, n)
	require.NoError(t, d.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('session_shares') WHERE name = 'payload'`).Scan(&n))
	assert.Equal(t, 0, n)
	require.NoError(t, d.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('session_shares') WHERE name = 'message_ids'`).Scan(&n))
	assert.Equal(t, 1, n)
	require.NoError(t, d.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_session_shares_session'`).Scan(&n))
	assert.Equal(t, 1, n)

	// A leftover session_shares_new makes the create step fail.
	_, err = d.Exec(`CREATE TABLE session_shares_new (x TEXT)`)
	require.NoError(t, err)
	err = migrateSessionSharesToIDOnly()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "create session_shares_new")

	// Dropping the legacy table makes the clear step fail.
	_, err = d.Exec(`DROP TABLE session_shares_new; DROP TABLE session_shares`)
	require.NoError(t, err)
	err = migrateSessionSharesToIDOnly()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "clear legacy session shares")
}

func TestMigrateLiveNotesArtifactStatesCoverage(t *testing.T) {
	t.Run("fresh database is a no-op", func(t *testing.T) {
		openCoverageMemDB(t)
		assert.True(t, MigrateLiveNotesArtifactStates())
	})

	t.Run("backfills minutes and revised rows", func(t *testing.T) {
		d := openCoverageMemDB(t)
		_, err := d.Exec(`
			CREATE TABLE live_notes (
				token TEXT PRIMARY KEY, status TEXT, error TEXT, minutes TEXT, file_path TEXT,
				revise_status TEXT, revise_error TEXT, revised TEXT, updated_at TEXT
			);
			CREATE TABLE live_notes_artifacts (
				token TEXT, kind TEXT, job_status TEXT, error_code TEXT, error TEXT,
				content_at INTEGER, job_at INTEGER, started_at INTEGER,
				PRIMARY KEY (token, kind)
			);
			INSERT INTO live_notes VALUES
				('t1', 'generating', '', 'm', '', 'idle', '', '', '2026-01-01 00:00:00'),
				('t2', 'failed', 'boom', '', '', 'generating', '', 'r', '2026-01-01 00:00:00'),
				('t3', 'idle', '', 'only-minutes', '', 'idle', '', '', '2026-01-01 00:00:00');
		`)
		require.NoError(t, err)

		assert.True(t, MigrateLiveNotesArtifactStates())

		var status, code string
		require.NoError(t, d.QueryRow(
			`SELECT job_status, error_code FROM live_notes_artifacts WHERE token='t1' AND kind='minutes'`).Scan(&status, &code))
		assert.Equal(t, "failed", status)
		assert.Equal(t, "interrupted", code)
		require.NoError(t, d.QueryRow(
			`SELECT job_status, error_code FROM live_notes_artifacts WHERE token='t2' AND kind='minutes'`).Scan(&status, &code))
		assert.Equal(t, "failed", status)
		assert.Equal(t, "unknown", code)
		require.NoError(t, d.QueryRow(
			`SELECT job_status FROM live_notes_artifacts WHERE token='t2' AND kind='revised'`).Scan(&status))
		assert.Equal(t, "failed", status)
		require.NoError(t, d.QueryRow(
			`SELECT job_status FROM live_notes_artifacts WHERE token='t3' AND kind='minutes'`).Scan(&status))
		assert.Equal(t, "idle", status)
	})

	t.Run("insert failure reports incomplete", func(t *testing.T) {
		d := openCoverageMemDB(t)
		_, err := d.Exec(`
			CREATE TABLE live_notes (token TEXT, status TEXT, revise_status TEXT, updated_at TEXT);
			INSERT INTO live_notes VALUES ('t1', 'failed', 'idle', '2026-01-01 00:00:00');
		`)
		require.NoError(t, err)
		assert.False(t, MigrateLiveNotesArtifactStates())
	})

	t.Run("probe failure reports incomplete", func(t *testing.T) {
		d, err := sql.Open("sqlite", ":memory:")
		require.NoError(t, err)
		require.NoError(t, d.Close())
		restore := store.SetDBForTest(d, d)
		t.Cleanup(restore)
		assert.False(t, MigrateLiveNotesArtifactStates())
	})
}

func TestMigrateCardSettlementsCoverage(t *testing.T) {
	t.Run("db not ready", func(t *testing.T) {
		restore := store.SetDBForTest(nil, nil)
		t.Cleanup(restore)
		assert.False(t, MigrateCardSettlements())
	})

	t.Run("read side unavailable", func(t *testing.T) {
		d, err := sql.Open("sqlite", ":memory:")
		require.NoError(t, err)
		t.Cleanup(func() { _ = d.Close() })
		restore := store.SetDBForTest(d, nil)
		t.Cleanup(restore)
		assert.True(t, MigrateCardSettlements())
	})

	t.Run("table probe error is treated as no table", func(t *testing.T) {
		readDB, err := sql.Open("sqlite", ":memory:")
		require.NoError(t, err)
		require.NoError(t, readDB.Close())
		writeDB, err := sql.Open("sqlite", ":memory:")
		require.NoError(t, err)
		t.Cleanup(func() { _ = writeDB.Close() })
		restore := store.SetDBForTest(writeDB, readDB)
		t.Cleanup(restore)
		assert.True(t, MigrateCardSettlements())
	})

	t.Run("begin failure reports incomplete", func(t *testing.T) {
		readDB, err := sql.Open("sqlite", ":memory:")
		require.NoError(t, err)
		readDB.SetMaxOpenConns(1)
		t.Cleanup(func() { _ = readDB.Close() })
		_, err = readDB.Exec(`CREATE TABLE card_decisions (id INTEGER PRIMARY KEY)`)
		require.NoError(t, err)
		writeDB, err := sql.Open("sqlite", ":memory:")
		require.NoError(t, err)
		require.NoError(t, writeDB.Close())
		restore := store.SetDBForTest(writeDB, readDB)
		t.Cleanup(restore)
		assert.False(t, MigrateCardSettlements())
	})

	t.Run("copy failure reports incomplete", func(t *testing.T) {
		d := openCoverageMemDB(t)
		_, err := d.Exec(`CREATE TABLE card_decisions (id INTEGER PRIMARY KEY)`)
		require.NoError(t, err)
		assert.False(t, MigrateCardSettlements())
	})
}

func TestMigrateForgeEventKeysCoverage(t *testing.T) {
	t.Run("query failure reports incomplete", func(t *testing.T) {
		openCoverageMemDB(t)
		assert.False(t, MigrateForgeEventKeys())
	})

	t.Run("update failure reports incomplete", func(t *testing.T) {
		d := openCoverageMemDB(t)
		_, err := d.Exec(`
			CREATE TABLE scheduled_tasks (id INTEGER PRIMARY KEY, event_types TEXT NOT NULL DEFAULT '');
			INSERT INTO scheduled_tasks (id, event_types) VALUES (1, 'opened');
			CREATE TRIGGER block_task_update BEFORE UPDATE ON scheduled_tasks
			BEGIN SELECT RAISE(ABORT, 'blocked'); END;
		`)
		require.NoError(t, err)
		assert.False(t, MigrateForgeEventKeys())
	})

	t.Run("scan failure skips the row", func(t *testing.T) {
		d := openCoverageMemDB(t)
		_, err := d.Exec(`
			CREATE TABLE scheduled_tasks (id TEXT PRIMARY KEY, event_types TEXT NOT NULL DEFAULT '');
			INSERT INTO scheduled_tasks (id, event_types) VALUES ('abc', 'opened');
		`)
		require.NoError(t, err)
		assert.True(t, MigrateForgeEventKeys())
	})
}

func TestMigrateProjectSkillsIntoProjectCoverage(t *testing.T) {
	t.Run("empty data dir is done", func(t *testing.T) {
		orig := model.DataDir
		model.DataDir = ""
		t.Cleanup(func() { model.DataDir = orig })
		assert.True(t, MigrateProjectSkillsIntoProject())
	})

	t.Run("handles stray entries and bad project paths", func(t *testing.T) {
		withTempDataDir(t)
		d := openCoverageMemDB(t)
		_, err := d.Exec(`CREATE TABLE projects (id INTEGER PRIMARY KEY, path TEXT NOT NULL)`)
		require.NoError(t, err)

		root := filepath.Join(model.DataDir, "self-improve", "skills")
		projectDir := filepath.Join(model.DataDir, "proj")
		require.NoError(t, os.MkdirAll(root, 0o755))
		require.NoError(t, os.MkdirAll(projectDir, 0o755))
		// A regular file at the root is skipped.
		require.NoError(t, os.WriteFile(filepath.Join(root, "note.txt"), []byte("x"), 0o644))
		// p0 parses to 0 and is skipped; p1 is a valid project; p2 points at a
		// file so creating its skills directory fails.
		for _, name := range []string{"p0", "p1", "p2"} {
			require.NoError(t, os.MkdirAll(filepath.Join(root, name), 0o755))
		}
		require.NoError(t, os.WriteFile(filepath.Join(root, "p1", "readme.txt"), []byte("x"), 0o644))
		require.NoError(t, os.MkdirAll(filepath.Join(root, "p1", "skillA"), 0o755))
		require.NoError(t, os.MkdirAll(filepath.Join(root, "p1", "skillB"), 0o755))

		dstDir := filepath.Join(projectDir, ".clawbench", "skills")
		require.NoError(t, os.MkdirAll(filepath.Join(dstDir, "skillA"), 0o755))

		blocker := filepath.Join(model.DataDir, "blocker")
		require.NoError(t, os.WriteFile(blocker, []byte("x"), 0o644))
		_, err = d.Exec(`INSERT INTO projects (id, path) VALUES (1, ?), (2, ?)`, projectDir, blocker)
		require.NoError(t, err)

		assert.True(t, MigrateProjectSkillsIntoProject())

		// skillA stayed (already present), skillB moved.
		_, err = os.Stat(filepath.Join(dstDir, "skillA"))
		assert.NoError(t, err)
		_, err = os.Stat(filepath.Join(dstDir, "skillB"))
		assert.NoError(t, err)
		_, err = os.Stat(filepath.Join(root, "p1", "readme.txt"))
		assert.NoError(t, err, "non-directory entries are left alone")
		// p1 folder still has the leftover file, so it was not removed.
		_, err = os.Stat(filepath.Join(root, "p1"))
		assert.NoError(t, err)
		// p2's source folder is left in place because MkdirAll failed.
		_, err = os.Stat(filepath.Join(root, "p2"))
		assert.NoError(t, err)
	})
}

func TestMigrateLegacyFilesColumnCoverage(t *testing.T) {
	t.Run("invalid legacy paths", func(t *testing.T) {
		_, err := legacyFilePaths(`["a", 1]`)
		assert.Error(t, err)
	})

	t.Run("undecodable candidate row is skipped", func(t *testing.T) {
		d := openCoverageMemDB(t)
		_, err := d.Exec(`
			CREATE TABLE chat_history (id INTEGER PRIMARY KEY, files TEXT);
			CREATE TABLE queued_messages (id INTEGER PRIMARY KEY, files TEXT);
			CREATE TABLE scheduled_messages (id INTEGER PRIMARY KEY, files TEXT);
			INSERT INTO chat_history (id, files) VALUES (1, '["a", 1]');
		`)
		require.NoError(t, err)
		assert.True(t, MigrateLegacyFilesColumn())
		var got string
		require.NoError(t, d.QueryRow(`SELECT files FROM chat_history WHERE id = 1`).Scan(&got))
		assert.Equal(t, `["a", 1]`, got)
	})

	t.Run("update failure reports incomplete", func(t *testing.T) {
		d := openCoverageMemDB(t)
		_, err := d.Exec(`
			CREATE TABLE chat_history (id INTEGER PRIMARY KEY, files TEXT);
			CREATE TABLE queued_messages (id INTEGER PRIMARY KEY, files TEXT);
			CREATE TABLE scheduled_messages (id INTEGER PRIMARY KEY, files TEXT);
			INSERT INTO chat_history (id, files) VALUES (1, '["a"]');
			CREATE TRIGGER block_files_update BEFORE UPDATE ON chat_history
			BEGIN SELECT RAISE(ABORT, 'blocked'); END;
		`)
		require.NoError(t, err)
		assert.False(t, MigrateLegacyFilesColumn())
	})
}

func TestMigrateNotificationSubjectsCoverage(t *testing.T) {
	t.Run("missing table fails add column", func(t *testing.T) {
		openCoverageMemDB(t)
		err := MigrateNotificationSubjects()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to add notifications.subject_id")
	})

	t.Run("column probe error is returned", func(t *testing.T) {
		d, err := sql.Open("sqlite", ":memory:")
		require.NoError(t, err)
		require.NoError(t, d.Close())
		restore := store.SetDBForTest(d, d)
		t.Cleanup(restore)
		err = MigrateNotificationSubjects()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to inspect notifications.subject_id")
	})

	t.Run("backfill failure is returned", func(t *testing.T) {
		d := openCoverageMemDB(t)
		_, err := d.Exec(legacyNotificationsDDL + `;
			INSERT INTO notifications (event_id, kind, event_type, title, session_id, created_at)
			VALUES ('e1', 'session', 'completed', 'S', 's-1', '2026-01-01T00:00:00.000Z');
			CREATE TRIGGER block_notification_update BEFORE UPDATE ON notifications
			BEGIN SELECT RAISE(ABORT, 'blocked'); END;
		`)
		require.NoError(t, err)
		err = MigrateNotificationSubjects()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to backfill notifications.subject_id")
	})

	t.Run("drop column failure is returned", func(t *testing.T) {
		d := openCoverageMemDB(t)
		_, err := d.Exec(legacyNotificationsDDL + `;
			CREATE INDEX idx_legacy_session ON notifications(session_id);
			INSERT INTO notifications (event_id, kind, event_type, title, session_id, created_at)
			VALUES ('e1', 'session', 'completed', 'S', 's-1', '2026-01-01T00:00:00.000Z');
		`)
		require.NoError(t, err)
		err = MigrateNotificationSubjects()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to drop notifications.session_id")
	})
}

func TestThinkingMigrationCoverage(t *testing.T) {
	t.Run("count failure reports incomplete", func(t *testing.T) {
		openCoverageMemDB(t)
		assert.False(t, MigrateThinkingFromContent())
	})

	t.Run("invalid row content fails", func(t *testing.T) {
		openCoverageMemDB(t)
		err := migrateThinkingForRow(1, "s1", "not json")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "slim thinking")
	})

	t.Run("unchanged content is a no-op", func(t *testing.T) {
		openCoverageMemDB(t)
		require.NoError(t, migrateThinkingForRow(1, "s1", `{"blocks":[]}`))
	})

	t.Run("migrates one row and reports update failure", func(t *testing.T) {
		d := openCoverageMemDB(t)
		_, err := d.Exec(`
			CREATE TABLE chat_history (id INTEGER PRIMARY KEY, content TEXT);
			CREATE TABLE chat_thinking (message_id INTEGER, session_id TEXT, think_id TEXT, seq INTEGER, text TEXT);
			INSERT INTO chat_history (id, content) VALUES (1, '{"blocks":[{"type":"thinking","text":"hello"}]}');
		`)
		require.NoError(t, err)
		content := `{"blocks":[{"type":"thinking","text":"hello"}]}`
		require.NoError(t, migrateThinkingForRow(1, "s1", content))
		var text string
		require.NoError(t, d.QueryRow(`SELECT text FROM chat_thinking WHERE message_id = 1`).Scan(&text))
		assert.Equal(t, "hello", text)

		_, err = d.Exec(`
			INSERT INTO chat_history (id, content) VALUES (2, '{"blocks":[{"type":"thinking","text":"again"}]}');
			CREATE TRIGGER block_content_update BEFORE UPDATE ON chat_history
			BEGIN SELECT RAISE(ABORT, 'blocked'); END;
		`)
		require.NoError(t, err)
		err = migrateThinkingForRow(2, "s1", `{"blocks":[{"type":"thinking","text":"again"}]}`)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "update slim content")
	})

	t.Run("begin failure is returned", func(t *testing.T) {
		d, err := sql.Open("sqlite", ":memory:")
		require.NoError(t, err)
		require.NoError(t, d.Close())
		restore := store.SetDBForTest(d, d)
		t.Cleanup(restore)
		err = migrateThinkingForRow(1, "s1", `{"blocks":[{"type":"thinking","text":"x"}]}`)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "begin tx")
	})
}
