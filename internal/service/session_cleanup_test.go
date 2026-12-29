package service

import (
	"database/sql"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"clawbench/internal/rag"
	"clawbench/internal/store"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mockSessionCleanupSvc implements sessionCleanupSvc for testing.
type mockSessionCleanupSvc struct {
	expiredSessions []string
	expiredErr      error
	purgeSessions   int64
	purgeMessages   int64
	purgeErr        error
	calledGet       atomic.Int32
	calledPurge     atomic.Int32
}

func (m *mockSessionCleanupSvc) GetExpiredDeletedSessions(cutoff time.Time) ([]string, error) {
	m.calledGet.Add(1)
	if m.expiredErr != nil {
		return nil, m.expiredErr
	}
	return m.expiredSessions, nil
}

func (m *mockSessionCleanupSvc) PurgeDeletedData(sessionIDs []string) (int64, int64, error) {
	m.calledPurge.Add(1)
	if m.purgeErr != nil {
		return 0, 0, m.purgeErr
	}
	return m.purgeSessions, m.purgeMessages, nil
}

// ---------- cleanup() method ----------

func TestSessionCleanup_SkipsWhenDisabled(t *testing.T) {
	cfg := model.Config{}
	cfg.Session.DeletedRetentionEnabled = false
	cfg.Session.DeletedRetentionDays = 30

	mock := &mockSessionCleanupSvc{}
	w := newSessionCleanupWorkerWithSvc(cfg, mock)

	w.cleanup()

	assert.Equal(t, int32(0), mock.calledGet.Load(), "should not query when disabled")
}

func TestSessionCleanup_SkipsWhenRetentionDaysZero(t *testing.T) {
	cfg := model.Config{}
	cfg.Session.DeletedRetentionEnabled = true
	cfg.Session.DeletedRetentionDays = 0

	mock := &mockSessionCleanupSvc{}
	w := newSessionCleanupWorkerWithSvc(cfg, mock)

	w.cleanup()

	assert.Equal(t, int32(0), mock.calledGet.Load(), "should not query when days is 0 (keep forever)")
}

func TestSessionCleanup_SkipsWhenRetentionDaysNegative(t *testing.T) {
	cfg := model.Config{}
	cfg.Session.DeletedRetentionEnabled = true
	cfg.Session.DeletedRetentionDays = -5

	mock := &mockSessionCleanupSvc{}
	w := newSessionCleanupWorkerWithSvc(cfg, mock)

	w.cleanup()

	assert.Equal(t, int32(0), mock.calledGet.Load(), "should not query when days is negative")
}

func TestSessionCleanup_NoExpiredSessions(t *testing.T) {
	cfg := model.Config{}
	cfg.Session.DeletedRetentionEnabled = true
	cfg.Session.DeletedRetentionDays = 30

	mock := &mockSessionCleanupSvc{
		expiredSessions: []string{},
	}
	w := newSessionCleanupWorkerWithSvc(cfg, mock)

	w.cleanup()

	assert.Equal(t, int32(1), mock.calledGet.Load(), "should query for expired sessions")
	assert.Equal(t, int32(0), mock.calledPurge.Load(), "should not purge when no expired sessions")
}

func TestSessionCleanup_PurgesExpiredSessions(t *testing.T) {
	cfg := model.Config{}
	cfg.Session.DeletedRetentionEnabled = true
	cfg.Session.DeletedRetentionDays = 30

	mock := &mockSessionCleanupSvc{
		expiredSessions: []string{"sess-1", "sess-2"},
		purgeSessions:   2,
		purgeMessages:   10,
	}
	w := newSessionCleanupWorkerWithSvc(cfg, mock)

	w.cleanup()

	assert.Equal(t, int32(1), mock.calledGet.Load())
	assert.Equal(t, int32(1), mock.calledPurge.Load())
}

func TestSessionCleanup_GetExpiredFails(t *testing.T) {
	cfg := model.Config{}
	cfg.Session.DeletedRetentionEnabled = true
	cfg.Session.DeletedRetentionDays = 30

	mock := &mockSessionCleanupSvc{
		expiredErr: errors.New("db error"),
	}
	w := newSessionCleanupWorkerWithSvc(cfg, mock)

	w.cleanup()

	assert.Equal(t, int32(1), mock.calledGet.Load())
	assert.Equal(t, int32(0), mock.calledPurge.Load(), "should not purge when query fails")
}

func TestSessionCleanup_PurgeFails(t *testing.T) {
	cfg := model.Config{}
	cfg.Session.DeletedRetentionEnabled = true
	cfg.Session.DeletedRetentionDays = 30

	mock := &mockSessionCleanupSvc{
		expiredSessions: []string{"sess-1"},
		purgeErr:        errors.New("db error"),
	}
	w := newSessionCleanupWorkerWithSvc(cfg, mock)

	w.cleanup()

	assert.Equal(t, int32(1), mock.calledGet.Load())
	assert.Equal(t, int32(1), mock.calledPurge.Load(), "should attempt purge even if it fails")
}

func TestSessionCleanup_ContinuesPurgeAfterChunkDeletionFails(t *testing.T) {
	cfg := model.Config{}
	cfg.Session.DeletedRetentionEnabled = true
	cfg.Session.DeletedRetentionDays = 30

	mock := &mockSessionCleanupSvc{
		expiredSessions: []string{"sess-1"},
		purgeSessions:   1,
		purgeMessages:   5,
	}

	w := newSessionCleanupWorkerWithSvc(cfg, mock)

	// Point the RAG global at a store whose underlying DB is already closed, so
	// the direct chunk-deletion call fails — it must not block the session purge.
	brokenStore, err := rag.NewSQLiteStoreForTest(":memory:")
	require.NoError(t, err)
	require.NoError(t, brokenStore.Close())

	origStore := rag.GlobalStore
	rag.GlobalStore = brokenStore
	defer func() { rag.GlobalStore = origStore }()

	w.cleanup()

	assert.Equal(t, int32(1), mock.calledPurge.Load(), "should still purge session data even if chunk deletion fails")
}

// ---------- Start/Stop lifecycle ----------

func TestSessionCleanupWorker_StartStop(t *testing.T) {
	cfg := model.Config{}
	cfg.Session.DeletedRetentionEnabled = true
	cfg.Session.DeletedRetentionDays = 30

	mock := &mockSessionCleanupSvc{}
	w := newSessionCleanupWorkerWithSvc(cfg, mock)
	w.startup = 10 * time.Millisecond

	w.Start()
	assert.True(t, w.running)

	// Wait for startup delay. Intentional: the worker's startup delay (50ms) is
	// the fixture; this lets it elapse before Stop.
	time.Sleep(50 * time.Millisecond)

	w.Stop()
	assert.False(t, w.running)
}

func TestSessionCleanupWorker_StartIdempotent(t *testing.T) {
	cfg := model.Config{}
	cfg.Session.DeletedRetentionEnabled = true
	cfg.Session.DeletedRetentionDays = 30

	mock := &mockSessionCleanupSvc{}
	w := newSessionCleanupWorkerWithSvc(cfg, mock)
	w.startup = 10 * time.Millisecond

	w.Start()
	w.Start() // second Start should be no-op

	w.Stop()
}

func TestSessionCleanupWorker_StopWhenNotRunning(t *testing.T) {
	cfg := model.Config{}
	cfg.Session.DeletedRetentionEnabled = true
	cfg.Session.DeletedRetentionDays = 30

	w := NewSessionCleanupWorker(cfg)
	// Stop when not running should be no-op
	w.Stop()
}

func TestSessionCleanupWorker_StopBeforeStartup(t *testing.T) {
	cfg := model.Config{}
	cfg.Session.DeletedRetentionEnabled = true
	cfg.Session.DeletedRetentionDays = 30

	mock := &mockSessionCleanupSvc{}
	w := newSessionCleanupWorkerWithSvc(cfg, mock)
	w.startup = 1 * time.Hour // Long startup delay
	w.interval = 1 * time.Hour

	w.Start()
	// Intentional: let the worker goroutine start before Stop (no signal for it).
	time.Sleep(20 * time.Millisecond)
	w.Stop()

	assert.Equal(t, int32(0), mock.calledGet.Load(), "should not call cleanup when stopped before startup")
}

// ---------- Global worker lifecycle ----------

func TestStartStopReconfigureSessionCleanupWorker(t *testing.T) {
	cfg := model.Config{}
	cfg.Session.DeletedRetentionEnabled = false

	// Start the global worker (startup delay is 5m so cleanup never runs in-test).
	StartSessionCleanupWorker(cfg)
	t.Cleanup(func() { StopSessionCleanupWorker() })
	assert.NotNil(t, globalSessionCleanup)

	// Reconfigure stops the old worker and starts a fresh one with new config.
	ReconfigureSessionCleanup(cfg)
	assert.NotNil(t, globalSessionCleanup)

	StopSessionCleanupWorker()
	assert.Nil(t, globalSessionCleanup, "global worker should be cleared after stop")

	// Stop when nothing is running should be a no-op.
	StopSessionCleanupWorker()
	assert.Nil(t, globalSessionCleanup)
}

// ---------- PurgeRAGChunksBySessionIDs ----------

func TestPurgeRAGChunksBySessionIDs_NoStore(t *testing.T) {
	origStore := rag.GlobalStore
	rag.GlobalStore = nil
	defer func() { rag.GlobalStore = origStore }()

	count, err := PurgeRAGChunksBySessionIDs([]string{"sess-1"})
	assert.NoError(t, err)
	assert.Equal(t, int64(0), count, "should return 0 when RAG is not initialized")
}

func TestPurgeRAGChunksBySessionIDs_DeletesFromStore(t *testing.T) {
	testDB, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	testDB.SetMaxOpenConns(1)
	defer func() { _ = testDB.Close() }()

	// A real store over an in-memory DB with a couple of chunks for two sessions.
	rs, err := rag.NewSQLiteStoreForTest(":memory:")
	require.NoError(t, err)
	defer func() { _ = rs.Close() }()
	require.NoError(t, rs.InsertChunks([]rag.Chunk{
		{SessionID: "sess-1", MessageID: 1, ChunkText: "a", ChunkTextSegmented: "a", ChunkIndex: 0, TokenCount: 1},
		{SessionID: "sess-1", MessageID: 2, ChunkText: "b", ChunkTextSegmented: "b", ChunkIndex: 1, TokenCount: 1},
		{SessionID: "sess-2", MessageID: 3, ChunkText: "c", ChunkTextSegmented: "c", ChunkIndex: 0, TokenCount: 1},
	}))

	origStore := rag.GlobalStore
	rag.GlobalStore = rs
	defer func() { rag.GlobalStore = origStore }()

	count, err := PurgeRAGChunksBySessionIDs([]string{"sess-1"})
	assert.NoError(t, err)
	assert.Equal(t, int64(2), count, "should delete the two chunks belonging to sess-1")

	remaining, err := rs.ChunkCount()
	require.NoError(t, err)
	assert.Equal(t, 1, remaining, "sess-2's chunk must survive")
}

// ---------- realSessionCleanupSvc against a real DB ----------

func TestRealSessionCleanupSvc_PurgesExpiredDeleted(t *testing.T) {
	testDB, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	testDB.SetMaxOpenConns(1)
	_, _ = testDB.Exec("PRAGMA journal_mode=WAL")
	_, _ = testDB.Exec("PRAGMA busy_timeout=5000")

	_, err = testDB.Exec(`
		CREATE TABLE IF NOT EXISTS projects (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	path TEXT NOT NULL,
	forge_bind_opt_out INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(path)
);
CREATE TABLE chat_sessions (
			id TEXT PRIMARY KEY,
			project_id INTEGER NOT NULL,
			backend TEXT NOT NULL,
			title TEXT NOT NULL,
	agent_name TEXT NOT NULL DEFAULT '',
			agent_id TEXT DEFAULT '',
			agent_source TEXT DEFAULT 'default',
			model TEXT DEFAULT '',
			session_type TEXT NOT NULL DEFAULT 'chat',
			group_id TEXT DEFAULT '',
			external_session_id TEXT DEFAULT '',
			source_session_id TEXT DEFAULT NULL,
			transport TEXT DEFAULT '',
			auto_approve INTEGER NOT NULL DEFAULT 0,
			context_state TEXT DEFAULT '',
			archived INTEGER NOT NULL DEFAULT 0,
			deleted_at DATETIME,
			last_read_at DATETIME,
			awaiting_user_at DATETIME,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(backend, id)
		);
		CREATE TABLE chat_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			project_id INTEGER NOT NULL,
			role TEXT NOT NULL CHECK(role IN ('user', 'assistant', 'system')),
			content TEXT NOT NULL,
			files TEXT,
			session_id TEXT,
			backend TEXT NOT NULL DEFAULT 'claude',
			agent_id TEXT DEFAULT '',
			injected INTEGER NOT NULL DEFAULT 0,
	source TEXT NOT NULL DEFAULT '',
			streaming INTEGER NOT NULL DEFAULT 0,
			indexed INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		);
	`)
	require.NoError(t, err)
	cleanup := store.SetDBForTest(testDB, testDB)
	defer cleanup()
	defer testDB.Close()

	// One expired deletion, one recent deletion, and one permanent archive
	// (archived=1, deleted_at NULL) that must never be selected.
	_, err = testDB.Exec(`
		INSERT INTO chat_sessions (id, project_id, backend, title, archived, deleted_at, updated_at) VALUES
		('sess-old', '/proj', 'claude', 'Old', 1, datetime('now', '-10 days'), datetime('now', '-10 days')),
		('sess-new', '/proj', 'claude', 'New', 1, datetime('now'), datetime('now')),
		('sess-arch', '/proj', 'claude', 'Archived', 1, NULL, datetime('now', '-100 days'))
	`)
	require.NoError(t, err)
	_, err = testDB.Exec(`
		INSERT INTO chat_history (project_id, role, content, session_id, backend) VALUES
		('/proj', 'user', 'msg1', 'sess-old', 'claude'),
		('/proj', 'user', 'msg2', 'sess-old', 'claude'),
		('/proj', 'user', 'msg3', 'sess-new', 'claude'),
		('/proj', 'user', 'msg4', 'sess-arch', 'claude')
	`)
	require.NoError(t, err)

	svc := &realSessionCleanupSvc{}
	cutoff := time.Now().AddDate(0, 0, -5)

	expired, err := svc.GetExpiredDeletedSessions(cutoff)
	require.NoError(t, err)
	assert.Equal(t, []string{"sess-old"}, expired)

	sessionsPurged, messagesPurged, err := svc.PurgeDeletedData(expired)
	require.NoError(t, err)
	assert.Equal(t, int64(1), sessionsPurged)
	assert.Equal(t, int64(2), messagesPurged)

	// The deleted session and its messages are gone; the recent deletion and
	// the permanent archive are untouched.
	var remaining int
	require.NoError(t, testDB.QueryRow("SELECT COUNT(*) FROM chat_sessions").Scan(&remaining))
	assert.Equal(t, 2, remaining)
	require.NoError(t, testDB.QueryRow("SELECT COUNT(*) FROM chat_history").Scan(&remaining))
	assert.Equal(t, 2, remaining)
}
