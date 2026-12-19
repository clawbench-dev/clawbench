package sharestore

import (
	"testing"

	"clawbench/internal/sharecore"
	"clawbench/internal/testfixtures"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// hashTestPassword is the bcrypt hash a link would carry. UpdateShareSecurity
// stores whatever string it is handed (hashing happens above it), so any
// non-empty marker would do — using the real helper keeps the assertion honest.
func hashTestPassword(pw string) (string, error) {
	return sharecore.HashPassword(pw)
}

// UpdateShareSecurity is the "change the password / expiry of a link that is
// already published" path. The three kinds live in different tables with
// different column names, so each kind is checked on its own row.

func TestUpdateShareSecurity_FileKindPassword(t *testing.T) {
	db := testfixtures.ShareTTLDB(t)
	defer func() { _ = db.Close() }()

	token, _, err := UpsertFileShare("/tmp/a.md", "a.md", "/tmp", "/tmp")
	require.NoError(t, err)

	hash, err := hashTestPassword("new-pass")
	require.NoError(t, err)

	ok, err := UpdateShareSecurity(ShareKindFile, token, &hash, false, nil)
	require.NoError(t, err)
	assert.True(t, ok, "an existing token must report a row was updated")

	got, ok, err := GetFileSharePasswordHash(token)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, hash, got)
}

func TestUpdateShareSecurity_FileKindExpiry(t *testing.T) {
	db := testfixtures.ShareTTLDB(t)
	defer func() { _ = db.Close() }()

	token, _, err := UpsertFileShare("/tmp/b.md", "b.md", "/tmp", "/tmp")
	require.NoError(t, err)

	const at = "2030-01-02 03:04:05"
	ok, err := UpdateShareSecurity(ShareKindFile, token, nil, true, at)
	require.NoError(t, err)
	assert.True(t, ok)

	_, _, ok, err = GetFileShareSecurityByPath("/tmp/b.md")
	require.NoError(t, err)
	assert.True(t, ok, "the share must still be live with a future expiry")

	// A past expiry makes the link dead: the security lookup reports ok=false.
	ok, err = UpdateShareSecurity(ShareKindFile, token, nil, true, "2001-01-01 00:00:00")
	require.NoError(t, err)
	assert.True(t, ok)
	_, _, secOK, err := GetFileShareSecurityByPath("/tmp/b.md")
	require.NoError(t, err)
	assert.False(t, secOK, "an expired share must no longer resolve")
}

func TestUpdateShareSecurity_SessionKind(t *testing.T) {
	db := testfixtures.ShareTTLDB(t)
	defer func() { _ = db.Close() }()

	_, err := db.Exec(`INSERT INTO chat_sessions (id, project_id, backend, title) VALUES ('sess-upd', 0, 'claude', 'T')`)
	require.NoError(t, err)
	token, _, err := UpsertSessionShare("sess-upd", []int64{7})
	require.NoError(t, err)

	hash, err := hashTestPassword("session-pass")
	require.NoError(t, err)
	ok, err := UpdateShareSecurity(ShareKindSession, token, &hash, false, nil)
	require.NoError(t, err)
	assert.True(t, ok)

	got, ok, err := GetSessionSharePasswordHash(token)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, hash, got)

	ok, err = UpdateShareSecurity(ShareKindSession, token, nil, true, "2031-05-06 07:08:09")
	require.NoError(t, err)
	assert.True(t, ok)
	_, exp, ok, err := GetSessionShareSecurityBySession("sess-upd")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.NotEmpty(t, exp)
}

func TestUpdateShareSecurity_MeetingKind(t *testing.T) {
	db := testfixtures.ShareTTLDB(t)
	defer func() { _ = db.Close() }()

	_, err := db.Exec(`INSERT INTO live_notes (token, project_id, title, hidden) VALUES ('meet-tok', 0, 'M', 0)`)
	require.NoError(t, err)

	hash, err := hashTestPassword("meeting-pass")
	require.NoError(t, err)
	ok, err := UpdateShareSecurity(ShareKindMeeting, "meet-tok", &hash, false, nil)
	require.NoError(t, err)
	assert.True(t, ok)

	got, ok, err := GetLiveNoteSharePasswordHash("meet-tok")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, hash, got)

	// The meeting kind also flips share_expiry_explicit — a per-link expiry the
	// owner chose must not be overwritten later by the global default.
	ok, err = UpdateShareSecurity(ShareKindMeeting, "meet-tok", nil, true, "2032-01-01 00:00:00")
	require.NoError(t, err)
	assert.True(t, ok)
	var explicit int
	require.NoError(t, db.QueryRow(`SELECT share_expiry_explicit FROM live_notes WHERE token = 'meet-tok'`).Scan(&explicit))
	assert.Equal(t, 1, explicit)

	// A hidden row is out of scope: the UPDATE has "AND hidden = 0".
	_, err = db.Exec(`INSERT INTO live_notes (token, project_id, title, hidden) VALUES ('meet-hidden', 0, 'H', 1)`)
	require.NoError(t, err)
	ok, err = UpdateShareSecurity(ShareKindMeeting, "meet-hidden", &hash, false, nil)
	require.NoError(t, err)
	assert.False(t, ok, "a hidden meeting row must not be updated")
}

func TestUpdateShareSecurity_NoOpAndErrors(t *testing.T) {
	db := testfixtures.ShareTTLDB(t)
	defer func() { _ = db.Close() }()

	token, _, err := UpsertFileShare("/tmp/c.md", "c.md", "/tmp", "/tmp")
	require.NoError(t, err)

	// Neither a password nor an expiry to set: nothing to do, still "found".
	ok, err := UpdateShareSecurity(ShareKindFile, token, nil, false, nil)
	require.NoError(t, err)
	assert.True(t, ok)

	// Empty token is a no-op that reports "not updated".
	ok, err = UpdateShareSecurity(ShareKindFile, "", nil, false, nil)
	require.NoError(t, err)
	assert.False(t, ok)

	// Unknown token: the UPDATE matches no row.
	hash, err := hashTestPassword("pass-x")
	require.NoError(t, err)
	ok, err = UpdateShareSecurity(ShareKindFile, "no-such-token", &hash, false, nil)
	require.NoError(t, err)
	assert.False(t, ok)

	// Unknown kind is a hard error, not a silent no-op.
	_, err = UpdateShareSecurity("bogus", token, &hash, false, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown share kind")
}
