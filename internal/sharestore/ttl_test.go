package sharestore

import (
	"database/sql"
	"testing"

	"clawbench/internal/testfixtures"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A file link created under a TTL stops resolving once the deadline passes.
func TestFileShare_ExpiresAfterTTL(t *testing.T) {
	db := testfixtures.ShareTTLDB(t)
	defer func() { _ = db.Close() }()
	testfixtures.WithShareTTL(t, 1)

	token, _, err := UpsertFileShare("/tmp/a.md", "a.md", "/tmp", "/tmp")
	require.NoError(t, err)

	var expires sql.NullString
	require.NoError(t, db.QueryRow(`SELECT expires_at FROM file_shares WHERE token = ?`, token).Scan(&expires))
	assert.True(t, expires.Valid, "a TTL share must store an absolute expiry")

	expireRow(t, "file_shares", "token", token)
	_, _, _, ok, err := GetFileShareByToken(token)
	require.NoError(t, err)
	assert.False(t, ok, "an expired token must not resolve")

	_, _, ok, err = GetFileShareByPath("/tmp/a.md")
	require.NoError(t, err)
	assert.False(t, ok, "the status endpoint must report no active share")

	shares, err := ListFileShares("/tmp")
	require.NoError(t, err)
	assert.Empty(t, shares, "expired links must not be listed")
}

// A session link follows the same rule.
func TestSessionShare_ExpiresAfterTTL(t *testing.T) {
	db := testfixtures.ShareTTLDB(t)
	defer func() { _ = db.Close() }()
	testfixtures.WithShareTTL(t, 1)

	_, err := db.Exec(`INSERT INTO chat_sessions (id, project_id, backend, title) VALUES ('sess-ttl', 0, 'claude', 'T')`)
	require.NoError(t, err)

	token, _, err := UpsertSessionShare("sess-ttl", []int64{1, 2})
	require.NoError(t, err)

	expireRow(t, "session_shares", "token", token)
	_, ok, err := GetSessionShareByToken(token)
	require.NoError(t, err)
	assert.False(t, ok, "an expired session token must not resolve")

	_, ok, err = GetSessionShareBySession("sess-ttl")
	require.NoError(t, err)
	assert.False(t, ok, "the status endpoint must report no active share")
}

// 0 means permanent: no expiry column value is written.
func TestShare_NoTTLWritesNullExpiry(t *testing.T) {
	db := testfixtures.ShareTTLDB(t)
	defer func() { _ = db.Close() }()
	testfixtures.WithShareTTL(t, 0)

	token, _, err := UpsertFileShare("/tmp/perm.md", "perm.md", "/tmp", "/tmp")
	require.NoError(t, err)

	var expires sql.NullString
	require.NoError(t, db.QueryRow(`SELECT expires_at FROM file_shares WHERE token = ?`, token).Scan(&expires))
	assert.False(t, expires.Valid, "0 days must store NULL (never expires)")
}
