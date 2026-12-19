package service

import (
	"database/sql"
	"testing"
	"time"

	"clawbench/internal/dbschema"
	"clawbench/internal/livenotes"
	"clawbench/internal/model"
	"clawbench/internal/sharecore"
	"clawbench/internal/sharestore"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These three tests exercise the share layer against the live_notes table: the
// meeting share password / expiry live on a meeting record owned by
// live_notes.go, so the test has to run inside the service package. Everything
// that only touches file_shares / session_shares / share_views moved to
// internal/sharestore with the storage code.

func TestUpdateShareSecurity_FileSessionMeeting(t *testing.T) {
	db := setupShareTTLDB(t)
	defer func() { _ = db.Close() }()
	orig := model.ConfigInstance
	t.Cleanup(func() { model.ConfigInstance = orig })
	model.ConfigInstance.Share.LinkTTLDays = 0

	_, err := db.Exec(`INSERT INTO chat_sessions (id, project_id, backend, title) VALUES ('sess-sec', 0, 'claude', 'T')`)
	require.NoError(t, err)

	fileToken, _, err := sharestore.UpsertFileShareWithSecurity("/tmp/f.md", "f.md", "/tmp", "/tmp", "", nil)
	require.NoError(t, err)
	sessToken, _, err := sharestore.UpsertSessionShareWithSecurity("sess-sec", []int64{1}, "", nil)
	require.NoError(t, err)
	require.NoError(t, livenotes.StartLiveNote("tok-sec-meet", 1, "M", 1_700_000_000_000))

	hash, err := sharecore.HashPassword("pass-1234")
	require.NoError(t, err)

	// File
	found, err := sharestore.UpdateShareSecurity(sharestore.ShareKindFile, fileToken, &hash, true, sharestore.ShareExpiryForDays(5))
	require.NoError(t, err)
	assert.True(t, found)
	gotHash, ok, err := sharestore.GetFileSharePasswordHash(fileToken)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, hash, gotHash)
	fileShares, err := sharestore.ListFileShares("/tmp")
	require.NoError(t, err)
	require.Len(t, fileShares, 1)
	assert.True(t, fileShares[0].HasPassword)
	assert.NotEmpty(t, fileShares[0].ExpiresAt)

	// Session
	found, err = sharestore.UpdateShareSecurity(sharestore.ShareKindSession, sessToken, &hash, true, nil)
	require.NoError(t, err)
	assert.True(t, found)
	shares, err := sharestore.ListSessionShares("")
	require.NoError(t, err)
	require.Len(t, shares, 1)
	assert.True(t, shares[0].HasPassword)
	assert.Empty(t, shares[0].ExpiresAt, "nil expiry means permanent")

	// Meeting
	found, err = sharestore.UpdateShareSecurity(sharestore.ShareKindMeeting, "tok-sec-meet", &hash, true, sharestore.ShareExpiryForDays(2))
	require.NoError(t, err)
	assert.True(t, found)
	meetHash, ok, err := sharestore.GetLiveNoteSharePasswordHash("tok-sec-meet")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, hash, meetHash)
	records, err := livenotes.ListMeetingRecords("/tmp", 1, 10)
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.True(t, records[0].ShareHasPassword)
	assert.NotEmpty(t, records[0].ShareExpiresAt)

	// Clearing the password and expiry
	empty := ""
	found, err = sharestore.UpdateShareSecurity(sharestore.ShareKindFile, fileToken, &empty, true, nil)
	require.NoError(t, err)
	assert.True(t, found)
	gotHash, ok, err = sharestore.GetFileSharePasswordHash(fileToken)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Empty(t, gotHash)

	// Unknown token
	found, err = sharestore.UpdateShareSecurity(sharestore.ShareKindFile, "nope", &hash, false, nil)
	require.NoError(t, err)
	assert.False(t, found)

	// Sanity: the views table exists in the same fixture.
	var count int
	require.NoError(t, store.ReadDB().QueryRow(`SELECT COUNT(*) FROM share_views`).Scan(&count))
}

func TestMeetingShare_ExplicitExpirySurvivesPublishToggle(t *testing.T) {
	db := setupShareTTLDB(t)
	defer func() { _ = db.Close() }()
	orig := model.ConfigInstance
	t.Cleanup(func() { model.ConfigInstance = orig })
	model.ConfigInstance.Share.LinkTTLDays = 30

	require.NoError(t, livenotes.StartLiveNote("tok-explicit", 1, "M", 1_700_000_000_000))
	// Owner explicitly sets 5 days while unpublished.
	found, err := sharestore.UpdateShareSecurity(sharestore.ShareKindMeeting, "tok-explicit", nil, true, sharestore.ShareExpiryForDays(5))
	require.NoError(t, err)
	assert.True(t, found)

	require.NoError(t, livenotes.SetMeetingShareEnabled(1, "tok-explicit", true))
	var expires string
	require.NoError(t, db.QueryRow(`SELECT share_expires_at FROM live_notes WHERE token = 'tok-explicit'`).Scan(&expires))
	explicit := time.Now().UTC().AddDate(0, 0, 5).Format("2006-01-02")
	assert.Equal(t, explicit, expires[:10], "publishing must not overwrite an explicit expiry with the 30-day default")

	// Unpublish + republish still keeps the explicit expiry.
	require.NoError(t, livenotes.SetMeetingShareEnabled(1, "tok-explicit", false))
	require.NoError(t, livenotes.SetMeetingShareEnabled(1, "tok-explicit", true))
	require.NoError(t, db.QueryRow(`SELECT share_expires_at FROM live_notes WHERE token = 'tok-explicit'`).Scan(&expires))
	assert.Equal(t, explicit, expires[:10])
}

// A meeting publication follows the same rule; re-enabling mints a fresh
// deadline instead of inheriting the old one.
func TestMeetingShare_ExpiresAfterTTL(t *testing.T) {
	db := setupShareTTLDB(t)
	defer func() { _ = db.Close() }()
	withShareTTL(t, 1)

	require.NoError(t, livenotes.StartLiveNote("tok-ttl", 1, "Meeting", 1_700_000_000_000))
	require.NoError(t, livenotes.SetMeetingShareEnabled(1, "tok-ttl", true))

	enabled, err := livenotes.MeetingShareEnabled("tok-ttl")
	require.NoError(t, err)
	assert.True(t, enabled)

	_, err = db.Exec(`UPDATE live_notes SET share_expires_at = datetime('now', '-1 hour') WHERE token = 'tok-ttl'`)
	require.NoError(t, err)
	enabled, err = livenotes.MeetingShareEnabled("tok-ttl")
	require.NoError(t, err)
	assert.False(t, enabled, "an expired publication must read as not shared")

	// Re-publishing starts a new window.
	require.NoError(t, livenotes.SetMeetingShareEnabled(1, "tok-ttl", true))
	enabled, err = livenotes.MeetingShareEnabled("tok-ttl")
	require.NoError(t, err)
	assert.True(t, enabled, "re-enabling must mint a fresh deadline")
}

// ─── fixtures (service-side copies) ──────────────────────────────────────────
//
// The share-storage tests moved to internal/sharestore with their own fixture;
// these are the minimal copies the meeting-share tests need, because they also
// create the live_notes / chat_sessions tables.

func setupShareTTLDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)

	for _, ddl := range []string{store.ProjectsDDL, dbschema.FileSharesDDL, dbschema.SessionSharesDDL, dbschema.LiveNotesDDL, dbschema.ShareViewsDDL} {
		_, err = db.Exec(ddl)
		require.NoError(t, err)
	}
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS chat_sessions (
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

func withShareTTL(t *testing.T, days int) {
	t.Helper()
	orig := model.ConfigInstance
	t.Cleanup(func() { model.ConfigInstance = orig })
	model.ConfigInstance.Share.LinkTTLDays = days
}
