package service

import (
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/sharecore"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRecordShareView_DedupesSameIPAndKeepsOthers(t *testing.T) {
	db := setupShareTTLDB(t)
	defer func() { _ = db.Close() }()

	require.NoError(t, RecordShareView(ShareKindFile, "tok-views", "10.0.0.1", "UA-1"))
	require.NoError(t, RecordShareView(ShareKindFile, "tok-views", "10.0.0.1", "UA-1b"))
	require.NoError(t, RecordShareView(ShareKindFile, "tok-views", "10.0.0.2", "UA-2"))

	views, err := ListShareViews(ShareKindFile, "tok-views")
	require.NoError(t, err)
	require.Len(t, views, 2, "the repeat visit from the same IP must be merged")
	assert.Equal(t, "10.0.0.2", views[0].IP)
	assert.Equal(t, "10.0.0.1", views[1].IP)
	assert.Equal(t, "UA-1b", views[1].UserAgent, "the merged row keeps the latest user agent")

	// A different kind is a separate log.
	require.NoError(t, RecordShareView(ShareKindSession, "tok-views", "10.0.0.1", "UA-1"))
	fileViews, err := ListShareViews(ShareKindFile, "tok-views")
	require.NoError(t, err)
	assert.Len(t, fileViews, 2)

	summaries, err := ShareViewSummaries(ShareKindFile, []string{"tok-views", "missing"})
	require.NoError(t, err)
	require.Contains(t, summaries, "tok-views")
	assert.Equal(t, 2, summaries["tok-views"].Count)
	assert.NotEmpty(t, summaries["tok-views"].LastViewedAt)
	assert.NotContains(t, summaries, "missing")
}

func TestRecordShareView_PrunesExcessRows(t *testing.T) {
	db := setupShareTTLDB(t)
	defer func() { _ = db.Close() }()

	for i := 0; i < 205; i++ {
		_, err := db.Exec(
			`INSERT INTO share_views (token, kind, ip, user_agent, viewed_at)
			 VALUES ('tok-cap', 'file', ?, 'UA', datetime('now', ?))`,
			"10.0.1."+itoa(i), "-"+itoa(i)+" minutes",
		)
		require.NoError(t, err)
	}
	require.NoError(t, RecordShareView(ShareKindFile, "tok-cap", "10.9.9.9", "UA-new"))

	views, err := ListShareViews(ShareKindFile, "tok-cap")
	require.NoError(t, err)
	assert.Len(t, views, shareViewMaxPerToken, "rows beyond the cap must be pruned")
	assert.Equal(t, "10.9.9.9", views[0].IP)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func TestUpdateShareSecurity_FileSessionMeeting(t *testing.T) {
	db := setupShareTTLDB(t)
	defer func() { _ = db.Close() }()
	orig := model.ConfigInstance
	t.Cleanup(func() { model.ConfigInstance = orig })
	model.ConfigInstance.Share.LinkTTLDays = 0

	_, err := db.Exec(`INSERT INTO chat_sessions (id, project_id, backend, title) VALUES ('sess-sec', 0, 'claude', 'T')`)
	require.NoError(t, err)

	fileToken, _, err := UpsertFileShareWithSecurity("/tmp/f.md", "f.md", "/tmp", "/tmp", "", nil)
	require.NoError(t, err)
	sessToken, _, err := UpsertSessionShareWithSecurity("sess-sec", []int64{1}, "", nil)
	require.NoError(t, err)
	require.NoError(t, StartLiveNote("tok-sec-meet", 1, "M", 1_700_000_000_000))

	hash, err := sharecore.HashPassword("pass-1234")
	require.NoError(t, err)

	// File
	found, err := UpdateShareSecurity(ShareKindFile, fileToken, &hash, true, ShareExpiryForDays(5))
	require.NoError(t, err)
	assert.True(t, found)
	gotHash, ok, err := GetFileSharePasswordHash(fileToken)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, hash, gotHash)
	fileShares, err := ListFileShares("/tmp")
	require.NoError(t, err)
	require.Len(t, fileShares, 1)
	assert.True(t, fileShares[0].HasPassword)
	assert.NotEmpty(t, fileShares[0].ExpiresAt)

	// Session
	found, err = UpdateShareSecurity(ShareKindSession, sessToken, &hash, true, nil)
	require.NoError(t, err)
	assert.True(t, found)
	shares, err := ListSessionShares("")
	require.NoError(t, err)
	require.Len(t, shares, 1)
	assert.True(t, shares[0].HasPassword)
	assert.Empty(t, shares[0].ExpiresAt, "nil expiry means permanent")

	// Meeting
	found, err = UpdateShareSecurity(ShareKindMeeting, "tok-sec-meet", &hash, true, ShareExpiryForDays(2))
	require.NoError(t, err)
	assert.True(t, found)
	meetHash, ok, err := GetLiveNoteSharePasswordHash("tok-sec-meet")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, hash, meetHash)
	records, err := ListMeetingRecords("/tmp", 1, 10)
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.True(t, records[0].ShareHasPassword)
	assert.NotEmpty(t, records[0].ShareExpiresAt)

	// Clearing the password and expiry
	empty := ""
	found, err = UpdateShareSecurity(ShareKindFile, fileToken, &empty, true, nil)
	require.NoError(t, err)
	assert.True(t, found)
	gotHash, ok, err = GetFileSharePasswordHash(fileToken)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Empty(t, gotHash)

	// Unknown token
	found, err = UpdateShareSecurity(ShareKindFile, "nope", &hash, false, nil)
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

	require.NoError(t, StartLiveNote("tok-explicit", 1, "M", 1_700_000_000_000))
	// Owner explicitly sets 5 days while unpublished.
	found, err := UpdateShareSecurity(ShareKindMeeting, "tok-explicit", nil, true, ShareExpiryForDays(5))
	require.NoError(t, err)
	assert.True(t, found)

	require.NoError(t, SetMeetingShareEnabled(1, "tok-explicit", true))
	var expires string
	require.NoError(t, db.QueryRow(`SELECT share_expires_at FROM live_notes WHERE token = 'tok-explicit'`).Scan(&expires))
	explicit := time.Now().UTC().AddDate(0, 0, 5).Format("2006-01-02")
	assert.Equal(t, explicit, expires[:10], "publishing must not overwrite an explicit expiry with the 30-day default")

	// Unpublish + republish still keeps the explicit expiry.
	require.NoError(t, SetMeetingShareEnabled(1, "tok-explicit", false))
	require.NoError(t, SetMeetingShareEnabled(1, "tok-explicit", true))
	require.NoError(t, db.QueryRow(`SELECT share_expires_at FROM live_notes WHERE token = 'tok-explicit'`).Scan(&expires))
	assert.Equal(t, explicit, expires[:10])
}
