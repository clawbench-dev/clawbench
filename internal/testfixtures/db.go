package testfixtures

import (
	"context"
	"database/sql"
	"os"
	"testing"

	"clawbench/internal/db"
	"clawbench/internal/dbschema"
	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// ShareTTLDB builds an in-memory database holding every table the share store
// reads: the three share tables plus the project registry and the session
// metadata the session-share reads JOIN against.
func ShareTTLDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)

	for _, ddl := range []string{
		store.ProjectsDDL,
		dbschema.FileSharesDDL,
		dbschema.SessionSharesDDL,
		dbschema.LiveNotesDDL,
		dbschema.ShareViewsDDL,
	} {
		_, err = db.ExecContext(context.Background(), ddl)
		require.NoError(t, err)
	}
	_, err = db.ExecContext(context.Background(), `CREATE TABLE IF NOT EXISTS chat_sessions (
		id TEXT PRIMARY KEY,
		project_id INTEGER NOT NULL,
		backend TEXT NOT NULL,
		title TEXT NOT NULL,
		agent_name TEXT NOT NULL DEFAULT '',
		archived INTEGER NOT NULL DEFAULT 0,
		deleted_at DATETIME
	)`)
	require.NoError(t, err)

	cleanup := store.SetDBForTest(db, db)
	t.Cleanup(cleanup)
	return db
}

// WithShareTTL pins the global share link TTL for one test.
func WithShareTTL(t *testing.T, days int) {
	t.Helper()
	orig := model.ConfigInstance
	t.Cleanup(func() { model.ConfigInstance = orig })
	model.ConfigInstance.Share.LinkTTLDays = days
}

// GroupDB builds a real database (full schema) in a private data directory.
//
// 调用方必须已经装好迁移钩子：service 包在 init() 里装真的（installDBHooks），
// 不引 service 的包要先 db.InstallNoopMigrationHooksForTest()——db.InitDB 在
// 钩子缺失时是 fail closed 的。
func GroupDB(t *testing.T) {
	t.Helper()
	tmpDir := t.TempDir()
	// The data directory deliberately does NOT live under t.TempDir(): SQLite's
	// WAL files (and any worker an earlier test left running) can be touched
	// while the framework walks the temp tree, and t.TempDir's own RemoveAll
	// then fails the test with "directory not empty". CI hit this on several
	// group tests (ubuntu and macOS). A private directory keeps that race from
	// failing a test; cleanup is best-effort and the OS reclaims it.
	dataDir, err := os.MkdirTemp("", "clawbench-groupdata-*")
	if err != nil {
		t.Fatalf("data dir: %v", err)
	}
	origBinDir, origDataDir := model.BinDir, model.DataDir
	model.BinDir = tmpDir
	model.DataDir = dataDir
	t.Cleanup(func() {
		model.BinDir = origBinDir
		model.DataDir = origDataDir
		_ = os.RemoveAll(dataDir)
	})
	restoreDB := store.SnapshotDBForTest()
	t.Cleanup(restoreDB)
	if err := db.InitDB(); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { store.Close() })
}

// MailDB builds an in-memory database with the mail tables plus the tables the
// mail paths read (notifications, scheduled_tasks), and turns the mail feature
// on for the duration of the test.
//
// The tuning values are set explicitly: `body_prefetch` 0 means "do not
// prefetch", which is a real user choice, so a zero-value fixture would
// silently switch the prefetch tests off instead of testing them.
func MailDB(t *testing.T) {
	t.Helper()
	db, err := InMemoryDB()
	if err != nil {
		t.Fatalf("init db: %v", err)
	}
	for _, ddl := range []string{dbschema.MailDDL, dbschema.MailTaskTriggerDDL, dbschema.NotificationsDDL} {
		if _, err := db.ExecContext(context.Background(), ddl); err != nil {
			t.Fatalf("ddl: %v", err)
		}
	}
	cleanup := store.SetDBForTest(db, db)
	prevDataDir := model.DataDir
	model.DataDir = t.TempDir()
	prevConfig := model.ConfigInstance
	model.ConfigInstance.Mail.Enabled = true
	model.ConfigInstance.Mail.Notify = true
	model.ConfigInstance.Mail.SyncWindow = 100
	model.ConfigInstance.Mail.BodyPrefetch = 10
	t.Cleanup(func() {
		cleanup()
		_ = db.Close()
		model.DataDir = prevDataDir
		model.ConfigInstance = prevConfig
	})
}
