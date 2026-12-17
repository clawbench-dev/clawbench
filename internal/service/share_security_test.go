package service

import (
	"strings"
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

	for i := range 205 {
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

// 分享安全与访问记录的纯函数与查询路径：每条都对应用户能看到的行为
// （密码门控拿到的哈希、过期时间、访问列表）。

func TestValidShareTTLDays(t *testing.T) {
	assert.True(t, ValidShareTTLDays(0), "0 = 永不过期，合法")
	assert.True(t, ValidShareTTLDays(model.MaxShareLinkTTLDays))
	assert.False(t, ValidShareTTLDays(-1))
	assert.False(t, ValidShareTTLDays(model.MaxShareLinkTTLDays+1))
}

func TestShareExpiryForDays_ZeroIsNil(t *testing.T) {
	assert.Nil(t, ShareExpiryForDays(0))
	assert.Nil(t, ShareExpiryForDays(-3))
	got, ok := ShareExpiryForDays(3).(string)
	require.True(t, ok)
	want := time.Now().UTC().AddDate(0, 0, 3).Format("2006-01-02")
	assert.Equal(t, want, got[:10])
}

func TestFormatShareTime(t *testing.T) {
	assert.Equal(t, "", FormatShareTime(""))
	assert.Equal(t, "2026-01-02T03:04:05Z", FormatShareTime("2026-01-02 03:04:05"))
	assert.Equal(t, "2026-01-02T03:04:05Z", FormatShareTime("2026-01-02T03:04:05Z"))
	assert.Equal(t, "garbage", FormatShareTime("garbage"), "解析不了的原样返回")
}

// 过期链接的密码哈希查不到（ok=false）：过期就不该再问密码。
func TestGetSharePasswordHash_EmptyAndMissing(t *testing.T) {
	db := setupShareTTLDB(t)
	defer func() { _ = db.Close() }()

	_, ok, err := GetFileSharePasswordHash("")
	require.NoError(t, err)
	assert.False(t, ok)
	_, ok, err = GetFileSharePasswordHash("nope")
	require.NoError(t, err)
	assert.False(t, ok)

	_, ok, err = GetSessionSharePasswordHash("")
	require.NoError(t, err)
	assert.False(t, ok)
	_, ok, err = GetSessionSharePasswordHash("nope")
	require.NoError(t, err)
	assert.False(t, ok)

	_, ok, err = GetLiveNoteSharePasswordHash("")
	require.NoError(t, err)
	assert.False(t, ok)
	_, ok, err = GetLiveNoteSharePasswordHash("nope")
	require.NoError(t, err)
	assert.False(t, ok)
}

// 重新生成链接时要能按路径 / 会话取回旧密码与过期时间；过期的取不到。
func TestGetShareSecurityByPathAndSession(t *testing.T) {
	db := setupShareTTLDB(t)
	defer func() { _ = db.Close() }()

	_, _, ok, err := GetFileShareSecurityByPath("")
	require.NoError(t, err)
	assert.False(t, ok)
	_, _, ok, err = GetSessionShareSecurityBySession("")
	require.NoError(t, err)
	assert.False(t, ok)

	hash, err := sharecore.HashPassword("pass-1234")
	require.NoError(t, err)
	fileToken, _, err := UpsertFileShareWithSecurity("/tmp/x.md", "x.md", "/tmp", "/tmp", hash, nil)
	require.NoError(t, err)
	gotHash, gotExp, ok, err := GetFileShareSecurityByPath("/tmp/x.md")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, hash, gotHash)
	assert.Empty(t, gotExp)

	_, err = db.Exec(`INSERT INTO chat_sessions (id, project_id, backend, title) VALUES ('sess-sec2', 0, 'claude', 'T')`)
	require.NoError(t, err)
	sessToken, _, err := UpsertSessionShareWithSecurity("sess-sec2", []int64{1}, hash, nil)
	require.NoError(t, err)
	gotHash, gotExp, ok, err = GetSessionShareSecurityBySession("sess-sec2")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, hash, gotHash)
	assert.Empty(t, gotExp)

	// 过期的行查不到：重新生成时不该把过期链接的密码带过去。
	_, err = db.Exec(`UPDATE file_shares SET expires_at = datetime('now', '-1 day') WHERE token = ?`, fileToken)
	require.NoError(t, err)
	_, _, ok, err = GetFileShareSecurityByPath("/tmp/x.md")
	require.NoError(t, err)
	assert.False(t, ok)

	_, err = db.Exec(`UPDATE session_shares SET expires_at = datetime('now', '-1 day') WHERE token = ?`, sessToken)
	require.NoError(t, err)
	_, _, ok, err = GetSessionShareSecurityBySession("sess-sec2")
	require.NoError(t, err)
	assert.False(t, ok)
}

// 访问记录：空 token 是空操作，超长 IP / UA 会被截断，过期行会被清掉。
func TestRecordShareView_EmptyTokenAndTruncation(t *testing.T) {
	db := setupShareTTLDB(t)
	defer func() { _ = db.Close() }()

	require.NoError(t, RecordShareView(ShareKindFile, "", "1.2.3.4", "UA"), "空 token 不该写库")
	var n int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM share_views`).Scan(&n))
	assert.Equal(t, 0, n)

	longIP := strings.Repeat("9", 100)
	longUA := strings.Repeat("u", 400)
	require.NoError(t, RecordShareView(ShareKindFile, "tok-trunc", longIP, longUA))
	views, err := ListShareViews(ShareKindFile, "tok-trunc")
	require.NoError(t, err)
	require.Len(t, views, 1)
	assert.Len(t, views[0].IP, 64, "IP 必须截到 64 字符")
	assert.Len(t, views[0].UserAgent, 300, "UA 必须截到 300 字符")
}

// 超龄的访问记录在下次写入时被清掉。
func TestRecordShareView_PrunesOldRows(t *testing.T) {
	db := setupShareTTLDB(t)
	defer func() { _ = db.Close() }()

	_, err := db.Exec(
		`INSERT INTO share_views (token, kind, ip, user_agent, viewed_at)
		 VALUES ('tok-old', 'file', '10.0.0.1', 'UA', datetime('now', '-400 days'))`)
	require.NoError(t, err)
	require.NoError(t, RecordShareView(ShareKindFile, "tok-old", "10.0.0.2", "UA-new"))

	views, err := ListShareViews(ShareKindFile, "tok-old")
	require.NoError(t, err)
	require.Len(t, views, 1)
	assert.Equal(t, "10.0.0.2", views[0].IP)
}

func TestListShareViews_EmptyToken(t *testing.T) {
	db := setupShareTTLDB(t)
	defer func() { _ = db.Close() }()
	views, err := ListShareViews(ShareKindFile, "")
	require.NoError(t, err)
	assert.Empty(t, views)
}

func TestShareViewSummaries_EmptyTokens(t *testing.T) {
	db := setupShareTTLDB(t)
	defer func() { _ = db.Close() }()
	out, err := ShareViewSummaries(ShareKindFile, nil)
	require.NoError(t, err)
	assert.Empty(t, out)
}

// 超过一批（500）的 token 要分批查询，结果合并后一个都不丢。
func TestShareViewSummaries_ChunksMoreThan500(t *testing.T) {
	db := setupShareTTLDB(t)
	defer func() { _ = db.Close() }()

	require.NoError(t, RecordShareView(ShareKindFile, "tok-first", "10.0.0.1", "UA"))
	require.NoError(t, RecordShareView(ShareKindFile, "tok-last", "10.0.0.2", "UA"))

	tokens := make([]string, 0, 502)
	tokens = append(tokens, "tok-first")
	for i := range 500 {
		tokens = append(tokens, "pad-"+itoa(i))
	}
	tokens = append(tokens, "tok-last")

	out, err := ShareViewSummaries(ShareKindFile, tokens)
	require.NoError(t, err)
	require.Len(t, out, 2, "跨批的两个 token 都必须汇总到")
	assert.Equal(t, 1, out["tok-first"].Count)
	assert.Equal(t, 1, out["tok-last"].Count)
}
