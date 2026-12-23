package share

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clawbench/internal/livenotes"
	"clawbench/internal/model"
	"clawbench/internal/plugin/live"
	"clawbench/internal/sharecore"
	"clawbench/internal/sharestore"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func createFileShareWithSecurity(t *testing.T, env *testEnv, absPath, password string, ttlDays *int) string {
	t.Helper()
	body := map[string]any{"path": absPath}
	if password != "" {
		body["password"] = password
	}
	if ttlDays != nil {
		body["ttlDays"] = *ttlDays
	}
	req := newRequest(t, http.MethodPost, "/api/share", body)
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeShareManage, req)
	assertOK(t, w)
	var resp shareResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.NotEmpty(t, resp.Token)
	return resp.Token
}

func unlockShare(t *testing.T, token, password string) (*httptest.ResponseRecorder, *http.Cookie) {
	t.Helper()
	req := newRequest(t, http.MethodPost, "/api/share/"+token+"/unlock", map[string]string{"password": password})
	w := httptest.NewRecorder()
	ServeSharePublic(w, req)
	var cookie *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == sharecore.UnlockCookieName {
			cookie = c
		}
	}
	return w, cookie
}

func getMetaWithCookie(t *testing.T, token string, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := newRequest(t, http.MethodGet, "/api/share/"+token+"/meta", nil)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	ServeSharePublic(w, req)
	return w
}

func TestSharePassword_FileLinkGateUnlockAndSettings(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	resetLiveRegistry(t)

	absPath := createShareTestFile(t, env, "docs/secret.md", "# Secret")
	ttl := 7
	token := createFileShareWithSecurity(t, env, absPath, "pass-1234", &ttl)

	// Locked meta reveals nothing but the password requirement.
	w := getMetaWithCookie(t, token, nil)
	require.Equal(t, http.StatusOK, w.Code)
	var locked map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &locked))
	assert.Equal(t, true, locked["passwordRequired"])
	assert.NotContains(t, w.Body.String(), "secret.md")
	assert.NotContains(t, w.Body.String(), "kind")

	// Content endpoint refuses without the unlock cookie.
	req := newRequest(t, http.MethodGet, "/api/share/"+token, nil)
	w = httptest.NewRecorder()
	ServeSharePublic(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	// Wrong password is refused and sets no cookie.
	w, cookie := unlockShare(t, token, "wrong-pass")
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Nil(t, cookie)

	// Correct password sets the unlock cookie scoped to the link's API path.
	w, cookie = unlockShare(t, token, "pass-1234")
	require.Equal(t, http.StatusOK, w.Code)
	require.NotNil(t, cookie)
	assert.Equal(t, "/api/share/"+token, cookie.Path)
	assert.True(t, cookie.HttpOnly)

	// Unlocked meta returns the title and records a visit.
	w = getMetaWithCookie(t, token, cookie)
	require.Equal(t, http.StatusOK, w.Code)
	var meta shareMetaResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &meta))
	assert.Equal(t, "secret.md", meta.Title)
	assert.False(t, meta.PasswordRequired)

	// Content works with the cookie.
	req = newRequest(t, http.MethodGet, "/api/share/"+token, nil)
	req.AddCookie(cookie)
	w = httptest.NewRecorder()
	ServeSharePublic(w, req)
	assert.Equal(t, http.StatusOK, w.Code)

	// Status reports the stored security fields.
	req = newRequest(t, http.MethodGet, "/api/share?path="+absPath, nil)
	withProjectCookie(req, env.ProjectDir)
	w = callHandler(ServeShareManage, req)
	var status shareResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &status))
	assert.True(t, status.HasPassword)
	assert.NotEmpty(t, status.ExpiresAt)

	// Views endpoint reports the recorded visit for the owning project.
	req = newRequest(t, http.MethodGet, "/api/share/views?kind=file&token="+token, nil)
	withProjectCookie(req, env.ProjectDir)
	w = callHandler(ServeShareViews, req)
	assertOK(t, w)
	var viewsResp struct {
		Views []sharestore.ShareView `json:"views"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &viewsResp))
	require.Len(t, viewsResp.Views, 1)
	assert.NotEmpty(t, viewsResp.Views[0].ViewedAt)

	// Changing the password invalidates the old unlock cookie.
	req = newRequest(t, http.MethodPatch, "/api/share/settings", map[string]any{
		"kind": "file", "token": token, "password": "new-pass-99",
	})
	withProjectCookie(req, env.ProjectDir)
	w = callHandler(ServeShareSettings, req)
	assertOK(t, w)

	req = newRequest(t, http.MethodGet, "/api/share/"+token, nil)
	req.AddCookie(cookie)
	w = httptest.NewRecorder()
	ServeSharePublic(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code, "old cookie must stop working after a password change")

	// Clearing the password and setting a permanent expiry makes the link open.
	req = newRequest(t, http.MethodPatch, "/api/share/settings", map[string]any{
		"kind": "file", "token": token, "password": "", "ttlDays": 0,
	})
	withProjectCookie(req, env.ProjectDir)
	w = callHandler(ServeShareSettings, req)
	assertOK(t, w)

	w = getMetaWithCookie(t, token, nil)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &meta))
	assert.Equal(t, "secret.md", meta.Title)

	req = newRequest(t, http.MethodGet, "/api/share?path="+absPath, nil)
	withProjectCookie(req, env.ProjectDir)
	w = callHandler(ServeShareManage, req)
	status = shareResponse{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &status))
	assert.False(t, status.HasPassword)
	assert.Empty(t, status.ExpiresAt)
}

func TestSharePassword_SessionLinkGate(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	resetLiveRegistry(t)

	sessionID, ids := seedShareSession(t, env, "sess-sec")
	req := newRequest(t, http.MethodPost, "/api/share/session", map[string]any{
		"sessionId":  sessionID,
		"messageIds": ids,
		"password":   "sess-pass",
		"ttlDays":    3,
	})
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeSessionShareManage, req)
	assertOK(t, w)
	var created sessionShareResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &created))
	token := created.Token
	require.NotEmpty(t, token)
	assert.True(t, created.HasPassword)
	assert.NotEmpty(t, created.ExpiresAt)

	// Locked meta and locked payload.
	w = getMetaWithCookie(t, token, nil)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"passwordRequired":true`)

	req = newRequest(t, http.MethodGet, "/api/share/"+token+"/session", nil)
	w = httptest.NewRecorder()
	ServeSharePublic(w, req)
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	// Unlock then payload works.
	uw, cookie := unlockShare(t, token, "sess-pass")
	require.Equal(t, http.StatusOK, uw.Code)
	require.NotNil(t, cookie)
	req = newRequest(t, http.MethodGet, "/api/share/"+token+"/session", nil)
	req.AddCookie(cookie)
	w = httptest.NewRecorder()
	ServeSharePublic(w, req)
	assert.Equal(t, http.StatusOK, w.Code)

	// Session status reports password/expiry.
	req = newRequest(t, http.MethodGet, "/api/share/session?session_id="+sessionID, nil)
	withProjectCookie(req, env.ProjectDir)
	w = callHandler(ServeSessionShareManage, req)
	assertOK(t, w)
	var status sessionShareStatusResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &status))
	assert.True(t, status.HasPassword)
	assert.NotEmpty(t, status.ExpiresAt)
}

func TestShareSettings_RequiresOwnershipAndValidPassword(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	resetLiveRegistry(t)

	absPath := createShareTestFile(t, env, "docs/owned.md", "body")
	token := createShareViaAPI(t, env, absPath)

	// Foreign project is rejected as not found.
	req := newRequest(t, http.MethodPatch, "/api/share/settings", map[string]any{
		"kind": "file", "token": token, "password": "abcd",
	})
	withProjectCookie(req, "/some/other/project")
	w := callHandler(ServeShareSettings, req)
	assert.Equal(t, http.StatusNotFound, w.Code)

	// Too-short password is rejected.
	req = newRequest(t, http.MethodPatch, "/api/share/settings", map[string]any{
		"kind": "file", "token": token, "password": "abc",
	})
	withProjectCookie(req, env.ProjectDir)
	w = callHandler(ServeShareSettings, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// Negative expiry is rejected.
	req = newRequest(t, http.MethodPatch, "/api/share/settings", map[string]any{
		"kind": "file", "token": token, "ttlDays": -1,
	})
	withProjectCookie(req, env.ProjectDir)
	w = callHandler(ServeShareSettings, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// Views of a foreign token are 404.
	req = newRequest(t, http.MethodGet, "/api/share/views?kind=file&token="+token, nil)
	withProjectCookie(req, "/some/other/project")
	w = callHandler(ServeShareViews, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestSharePassword_MeetingLinkGate(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	resetLiveRegistry(t)

	room, err := live.LiveRegistry.Create(projPath(env.ProjectDir), "保密会议")
	require.NoError(t, err)
	token := room.Token()
	pid, err := store.ProjectIDForPath(env.ProjectDir)
	require.NoError(t, err)
	require.NoError(t, livenotes.StartLiveNote(token, pid, "保密会议", 1_700_000_000_000))

	// Set a password through the unified settings endpoint.
	req := newRequest(t, http.MethodPatch, "/api/share/settings", map[string]any{
		"kind": "meeting", "token": token, "password": "meet-pass",
	})
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeShareSettings, req)
	assertOK(t, w)

	// Running room meta is locked.
	w = getMetaWithCookie(t, token, nil)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"passwordRequired":true`)
	assert.NotContains(t, w.Body.String(), "保密会议")

	// Public notes endpoint is locked too.
	w = httptest.NewRecorder()
	live.ServeShareLiveNotes(w, newRequest(t, http.MethodGet, "/api/share/"+token+"/notes", nil), token)
	assert.Equal(t, http.StatusUnauthorized, w.Code)

	// Unlock then meta/notes both work.
	uw, cookie := unlockShare(t, token, "meet-pass")
	require.Equal(t, http.StatusOK, uw.Code)
	require.NotNil(t, cookie)

	w = getMetaWithCookie(t, token, cookie)
	require.Equal(t, http.StatusOK, w.Code)
	var meta shareMetaResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &meta))
	assert.Equal(t, "保密会议", meta.Title)

	req = newRequest(t, http.MethodGet, "/api/share/"+token+"/notes", nil)
	req.AddCookie(cookie)
	w = httptest.NewRecorder()
	live.ServeShareLiveNotes(w, req, token)
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestSharePassword_RejectsInvalidStoredHash(t *testing.T) {
	// A guard that the cookie is bound to the password hash, not just the token:
	// a cookie for one hash must not unlock another hash.
	hashA, err := sharecore.HashPassword("aaaa")
	require.NoError(t, err)
	hashB, err := sharecore.HashPassword("bbbb")
	require.NoError(t, err)
	cookie := &http.Cookie{Name: sharecore.UnlockCookieName, Value: sharecore.UnlockCookieValue("tok", hashA)}
	req := httptest.NewRequest(http.MethodGet, "/api/share/tok/meta", http.NoBody)
	req.AddCookie(cookie)
	assert.True(t, sharecore.HasUnlockCookie(req, "tok", hashA))
	assert.False(t, sharecore.HasUnlockCookie(req, "tok", hashB))
	assert.False(t, strings.Contains(sharecore.UnlockCookieValue("tok", hashA), hashA))
}

// ── 统一的安全设置与访问记录接口：每种分享类型都要能改、能读、能拒 ──

func TestServeShareSettings_ValidationAndClearPassword(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	resetLiveRegistry(t)

	absPath := createShareTestFile(t, env, "docs/set.md", "body")
	token := createFileShareWithSecurity(t, env, absPath, "pass-1234", nil)

	// 非 PATCH 方法直接 405（RequireMethod 的守卫）。
	req := newRequest(t, http.MethodGet, "/api/share/settings", nil)
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeShareSettings, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// 没有项目 cookie → 403。
	req = newRequest(t, http.MethodPatch, "/api/share/settings", map[string]any{
		"kind": "file", "token": token, "ttlDays": 3,
	})
	w = callHandler(ServeShareSettings, req)
	assert.Equal(t, http.StatusForbidden, w.Code)

	// 未知 kind / 非法 token → 400。
	for _, body := range []map[string]any{
		{"kind": "weird", "token": token},
		{"kind": "file", "token": "bad token!"},
	} {
		req = newRequest(t, http.MethodPatch, "/api/share/settings", body)
		withProjectCookie(req, env.ProjectDir)
		w = callHandler(ServeShareSettings, req)
		assert.Equal(t, http.StatusBadRequest, w.Code, "%v 应被拒", body)
	}

	// 合法设置（ttlDays=0 → 永久）成功。
	req = newRequest(t, http.MethodPatch, "/api/share/settings", map[string]any{
		"kind": "file", "token": token, "ttlDays": 0,
	})
	withProjectCookie(req, env.ProjectDir)
	w = callHandler(ServeShareSettings, req)
	assertOK(t, w)

	// 清空密码（空串）成功，之后 meta 不再要求密码。
	req = newRequest(t, http.MethodPatch, "/api/share/settings", map[string]any{
		"kind": "file", "token": token, "password": "",
	})
	withProjectCookie(req, env.ProjectDir)
	w = callHandler(ServeShareSettings, req)
	assertOK(t, w)
	w = getMetaWithCookie(t, token, nil)
	require.Equal(t, http.StatusOK, w.Code)
	assert.NotContains(t, w.Body.String(), `"passwordRequired":true`)

	// 不存在的 token（合法格式但查不到）→ 404。
	req = newRequest(t, http.MethodPatch, "/api/share/settings", map[string]any{
		"kind": "file", "token": strings.Repeat("a", 32), "ttlDays": 1,
	})
	withProjectCookie(req, env.ProjectDir)
	w = callHandler(ServeShareSettings, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestServeShareViews_ReturnsRecordedVisits(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	resetLiveRegistry(t)

	absPath := createShareTestFile(t, env, "docs/viewed.md", "body")
	token := createShareViaAPI(t, env, absPath)
	require.NoError(t, sharestore.RecordShareView(sharestore.ShareKindFile, token, "10.0.0.7", "TestAgent/1.0"))

	// 非 GET → 405。
	req := newRequest(t, http.MethodPost, "/api/share/views", nil)
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeShareViews, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// 没有项目 cookie → 403。
	req = newRequest(t, http.MethodGet, "/api/share/views?kind=file&token="+token, nil)
	w = callHandler(ServeShareViews, req)
	assert.Equal(t, http.StatusForbidden, w.Code)

	// 非法 kind / token → 400。
	req = newRequest(t, http.MethodGet, "/api/share/views?kind=nope&token="+token, nil)
	withProjectCookie(req, env.ProjectDir)
	w = callHandler(ServeShareViews, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// 自己的链接 → 200 并列出访问记录。
	req = newRequest(t, http.MethodGet, "/api/share/views?kind=file&token="+token, nil)
	withProjectCookie(req, env.ProjectDir)
	w = callHandler(ServeShareViews, req)
	assertOK(t, w)
	assert.Contains(t, w.Body.String(), "10.0.0.7")
	assert.Contains(t, w.Body.String(), "TestAgent/1.0")
}

// 每种分享类型（file / session / meeting）的归属判定都要真的问一遍所属项目：
// 同项目的返回 200，别的项目返回 404。
func TestShareOwnershipPerKind(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	resetLiveRegistry(t)

	// file
	absPath := createShareTestFile(t, env, "docs/own2.md", "body")
	fileToken := createShareViaAPI(t, env, absPath)
	owned, err := shareOwnedByProject(sharestore.ShareKindFile, fileToken, env.ProjectDir)
	require.NoError(t, err)
	assert.True(t, owned)
	owned, err = shareOwnedByProject(sharestore.ShareKindFile, fileToken, "/other")
	require.NoError(t, err)
	assert.False(t, owned)

	// session
	projectID, err := store.ProjectIDForPath(env.ProjectDir)
	require.NoError(t, err)
	_, err = store.WriteExec(
		`INSERT INTO chat_sessions (id, project_id, backend, title) VALUES ('sess-own', ?, 'claude', 'T')`, projectID)
	require.NoError(t, err)
	sessToken, _, err := sharestore.UpsertSessionShareWithSecurity("sess-own", []int64{1}, "", nil)
	require.NoError(t, err)
	owned, err = shareOwnedByProject(sharestore.ShareKindSession, sessToken, env.ProjectDir)
	require.NoError(t, err)
	assert.True(t, owned, "会话分享的归属看会话所在项目")
	owned, err = shareOwnedByProject(sharestore.ShareKindSession, sessToken, "/other")
	require.NoError(t, err)
	assert.False(t, owned)

	// meeting
	pid, err := store.ProjectIDForPath(env.ProjectDir)
	require.NoError(t, err)
	require.NoError(t, livenotes.StartLiveNote("tok-own-meet", pid, "M", 1_700_000_000_000))
	owned, err = shareOwnedByProject(sharestore.ShareKindMeeting, "tok-own-meet", env.ProjectDir)
	require.NoError(t, err)
	assert.True(t, owned)
	owned, err = shareOwnedByProject(sharestore.ShareKindMeeting, "tok-own-meet", "/other")
	require.NoError(t, err)
	assert.False(t, owned)

	// 未知 kind
	owned, err = shareOwnedByProject("weird", "tok", env.ProjectDir)
	require.NoError(t, err)
	assert.False(t, owned)
}

func TestNormalizeShareKind(t *testing.T) {
	assert.Equal(t, sharestore.ShareKindFile, normalizeShareKind("file"))
	assert.Equal(t, sharestore.ShareKindFile, normalizeShareKind(" DIR "))
	assert.Equal(t, sharestore.ShareKindSession, normalizeShareKind("Session"))
	assert.Equal(t, sharestore.ShareKindMeeting, normalizeShareKind("meeting"))
	assert.Equal(t, sharestore.ShareKindMeeting, normalizeShareKind("live"))
	assert.Equal(t, "", normalizeShareKind("other"))
}

// clientIP 取 RemoteAddr 的主机部分（刻意不读 X-Forwarded-For：这条链路
// 没有可信代理，那个头谁都能伪造）。
func TestClientIP(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	req.RemoteAddr = "192.168.1.9:41000"
	assert.Equal(t, "192.168.1.9", clientIP(req))

	req.Header.Set("X-Forwarded-For", "203.0.113.5, 10.0.0.1")
	assert.Equal(t, "192.168.1.9", clientIP(req), "不能信任可伪造的 X-Forwarded-For")

	req.RemoteAddr = "192.168.1.9" // 没有端口时原样返回
	assert.Equal(t, "192.168.1.9", clientIP(req))
}

func TestBuildCreateSecurity(t *testing.T) {
	// 没传 password / ttlDays：沿用旧值。
	hash, expires, invalid, ok := buildCreateSecurity(nil, nil, true, "oldhash", "2027-01-01 00:00:00")
	require.True(t, ok)
	assert.False(t, invalid)
	assert.Equal(t, "oldhash", hash)
	assert.Equal(t, "2027-01-01 00:00:00", expires)

	// 传空串：清空密码。
	empty := ""
	hash, _, invalid, ok = buildCreateSecurity(&empty, nil, true, "oldhash", "")
	require.True(t, ok)
	assert.False(t, invalid)
	assert.Empty(t, hash)

	// 传合法新密码：换成新哈希。
	pw := "newpass123"
	hash, _, invalid, ok = buildCreateSecurity(&pw, nil, false, "", "")
	require.True(t, ok)
	assert.False(t, invalid)
	assert.NotEmpty(t, hash)
	assert.NotEqual(t, pw, hash, "存的是哈希不是明文")

	// 太短的密码：标成 invalidPassword 交给调用方回 400。
	short := "ab"
	_, _, invalid, ok = buildCreateSecurity(&short, nil, false, "", "")
	assert.True(t, invalid)
	assert.False(t, ok)

	// ttlDays=0 → 永久（nil）；>0 → 算出绝对时间。
	zero := 0
	_, expires, _, ok = buildCreateSecurity(nil, &zero, true, "", "")
	require.True(t, ok)
	assert.Nil(t, expires)
	five := 5
	_, expires, _, ok = buildCreateSecurity(nil, &five, true, "", "")
	require.True(t, ok)
	require.NotNil(t, expires)

	// 非法 ttlDays → 拒绝。
	neg := -1
	_, _, _, ok = buildCreateSecurity(nil, &neg, true, "", "")
	assert.False(t, ok)
}

// 解锁接口的错误路径：非法 token、找不到的 token、错密码、以及连续错密码后的限流。
func TestServeShareUnlock_ErrorPathsAndRateLimit(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	resetLiveRegistry(t)

	absPath := createShareTestFile(t, env, "docs/unlock.md", "body")
	token := createFileShareWithSecurity(t, env, absPath, "right-pass", nil)

	// 非 POST → 405。
	w := httptest.NewRecorder()
	ServeSharePublic(w, newRequest(t, http.MethodGet, "/api/share/"+token+"/unlock", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// 非法 token → 404（连查库都不查）。
	w = httptest.NewRecorder()
	ServeSharePublic(w, newRequest(t, http.MethodPost, "/api/share/bad%20token!/unlock", map[string]string{"password": "x"}))
	assert.Equal(t, http.StatusNotFound, w.Code)

	// 格式合法但查不到的 token → 404。
	w = httptest.NewRecorder()
	ServeSharePublic(w, newRequest(t, http.MethodPost, "/api/share/"+strings.Repeat("b", 32)+"/unlock", map[string]string{"password": "x"}))
	assert.Equal(t, http.StatusNotFound, w.Code)

	// 错密码 → 401。
	uw, cookie := unlockShare(t, token, "wrong-pass")
	assert.Equal(t, http.StatusUnauthorized, uw.Code)
	assert.Nil(t, cookie)

	// 连续错密码触发限流（5 次/分钟）。
	for i := range 6 {
		uw, _ = unlockShare(t, token, "still-wrong")
		if uw.Code == http.StatusTooManyRequests {
			break
		}
		if i == 5 {
			t.Fatal("连续错密码必须被限流（429）")
		}
	}

	// 限流期间连正确密码也被拒。
	uw, _ = unlockShare(t, token, "right-pass")
	assert.Equal(t, http.StatusTooManyRequests, uw.Code, "限流窗口内正确密码也要等")

	// 另一个 IP 不受影响（限流按 token+IP 记）。
	req := newRequest(t, http.MethodPost, "/api/share/"+token+"/unlock", map[string]string{"password": "right-pass"})
	req.RemoteAddr = "10.9.8.7:1234"
	w = httptest.NewRecorder()
	ServeSharePublic(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
}

// 没设密码的分享：解锁接口直接回 ok，不发 cookie。
func TestServeShareUnlock_NoPasswordLink(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	resetLiveRegistry(t)

	absPath := createShareTestFile(t, env, "docs/open.md", "body")
	token := createShareViaAPI(t, env, absPath)

	uw, cookie := unlockShare(t, token, "anything")
	assert.Equal(t, http.StatusOK, uw.Code)
	assert.Nil(t, cookie, "不需要密码时不该发解锁 cookie")
	assert.Contains(t, uw.Body.String(), `"ok":true`)
}

// 没设密码的会话分享也走同一条路（resolveTokenPasswordHash 的 session 分支）。
func TestServeShareUnlock_SessionLink(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	resetLiveRegistry(t)

	projectID, err := store.ProjectIDForPath(env.ProjectDir)
	require.NoError(t, err)
	_, err = store.WriteExec(
		`INSERT INTO chat_sessions (id, project_id, backend, title) VALUES ('sess-unlock', ?, 'claude', 'T')`, projectID)
	require.NoError(t, err)
	hash, err := sharecore.HashPassword("sess-pass")
	require.NoError(t, err)
	token, _, err := sharestore.UpsertSessionShareWithSecurity("sess-unlock", []int64{1}, hash, nil)
	require.NoError(t, err)

	uw, cookie := unlockShare(t, token, "sess-pass")
	assert.Equal(t, http.StatusOK, uw.Code)
	assert.NotNil(t, cookie)
}

// 归档会议的分享链接：只要已公开，解锁接口能查到它的密码哈希。
func TestServeShareUnlock_PublishedMeetingLink(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	resetLiveRegistry(t)

	projectID, err := store.ProjectIDForPath(env.ProjectDir)
	require.NoError(t, err)
	require.NoError(t, livenotes.StartLiveNote("tok-unlock-meet", projectID, "已公开的会议", 1_700_000_000_000))
	require.NoError(t, livenotes.SetMeetingShareEnabled(projectID, "tok-unlock-meet", true))
	hash, err := sharecore.HashPassword("meet-pass")
	require.NoError(t, err)
	_, err = sharestore.UpdateShareSecurity(sharestore.ShareKindMeeting, "tok-unlock-meet", &hash, false, nil)
	require.NoError(t, err)

	uw, cookie := unlockShare(t, "tok-unlock-meet", "meet-pass")
	assert.Equal(t, http.StatusOK, uw.Code)
	assert.NotNil(t, cookie)
}

// 访问记录接口在分享被删掉之后不再泄露记录（归属检查先于列表查询）。
func TestServeShareViews_AfterShareRevoked(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	resetLiveRegistry(t)

	absPath := createShareTestFile(t, env, "docs/revoked.md", "body")
	token := createShareViaAPI(t, env, absPath)
	require.NoError(t, sharestore.RecordShareView(sharestore.ShareKindFile, token, "10.1.1.1", "UA"))

	_, err := store.WriteExec(`DELETE FROM file_shares WHERE token = ?`, token)
	require.NoError(t, err)

	req := newRequest(t, http.MethodGet, "/api/share/views?kind=file&token="+token, nil)
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeShareViews, req)
	assert.Equal(t, http.StatusNotFound, w.Code, "分享已撤销就不该再能看它的访问记录")
}

// 清空本项目全部会话分享：逐条撤销（不能一条 DELETE 把别的项目的也删了）。
func TestServeSessionShareRevokeAll_ScopedToProject(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	resetLiveRegistry(t)

	projectID, err := store.ProjectIDForPath(env.ProjectDir)
	require.NoError(t, err)
	for _, id := range []string{"sess-rev-a", "sess-rev-b"} {
		_, err = store.WriteExec(
			`INSERT INTO chat_sessions (id, project_id, backend, title) VALUES (?, ?, 'claude', 'T')`, id, projectID)
		require.NoError(t, err)
		_, _, err = sharestore.UpsertSessionShareWithSecurity(id, []int64{1}, "", nil)
		require.NoError(t, err)
	}
	// 另一个项目的一条：清空本项目不能碰它。
	otherPID, err := store.ProjectIDForPath("/proj/other")
	require.NoError(t, err)
	_, err = store.WriteExec(
		`INSERT INTO chat_sessions (id, project_id, backend, title) VALUES ('sess-rev-other', ?, 'claude', 'T')`, otherPID)
	require.NoError(t, err)
	otherToken, _, err := sharestore.UpsertSessionShareWithSecurity("sess-rev-other", []int64{1}, "", nil)
	require.NoError(t, err)

	// 走真实路由：DELETE /api/share/session/list?all=1（清空本项目）。
	req := newRequest(t, http.MethodDelete, "/api/share/session/list?all=1", nil)
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeSessionShareList, req)
	assertOK(t, w)

	mine, err := sharestore.ListSessionShares(env.ProjectDir)
	require.NoError(t, err)
	assert.Empty(t, mine, "本项目全部会话分享都应被撤销")

	_, exists, err := sharestore.GetSessionShareByToken(otherToken)
	require.NoError(t, err)
	assert.True(t, exists, "别的项目的分享不能被连带撤销")
}

// 归档会议记录的 meta 分支：房间没了、但记录已公开时，meta 要报
// ended=true 并带起止时间（分享页据此打开记录页而不是去拨房间）。
func TestShareMeta_ArchivedMeetingRecord(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	resetLiveRegistry(t)

	projectID, err := store.ProjectIDForPath(env.ProjectDir)
	require.NoError(t, err)
	require.NoError(t, livenotes.StartLiveNote("tok-meta-arch", projectID, "已归档的会议", 1_700_000_000_000))
	require.NoError(t, livenotes.SetMeetingShareEnabled(projectID, "tok-meta-arch", true))

	w := httptest.NewRecorder()
	serveShareMeta(w, newRequest(t, http.MethodGet, "/api/share/tok-meta-arch/meta", nil), "tok-meta-arch")
	require.Equal(t, http.StatusOK, w.Code)
	var meta shareMetaResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &meta))
	assert.Equal(t, shareKindLive, meta.Kind)
	assert.Equal(t, "已归档的会议", meta.Title)
	assert.True(t, meta.Ended, "归档记录要报 ended=true")
	assert.NotZero(t, meta.StartedAt)

	// 设了密码但没解锁：只回 passwordRequired，不泄露标题。
	hash, err := sharecore.HashPassword("meet-pass")
	require.NoError(t, err)
	_, err = sharestore.UpdateShareSecurity(sharestore.ShareKindMeeting, "tok-meta-arch", &hash, false, nil)
	require.NoError(t, err)

	w = httptest.NewRecorder()
	serveShareMeta(w, newRequest(t, http.MethodGet, "/api/share/tok-meta-arch/meta", nil), "tok-meta-arch")
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"passwordRequired":true`)
	assert.NotContains(t, w.Body.String(), "已归档的会议")
}

// 会话分享的 meta：要带消息数与项目名，并记一条访问。
func TestShareMeta_SessionShareRecordsView(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	resetLiveRegistry(t)

	sessionID, _ := seedShareSession(t, env, "sess-meta-view")
	token := createSessionShareViaAPI(t, env, sessionID, nil)

	w := httptest.NewRecorder()
	serveShareMeta(w, newRequest(t, http.MethodGet, "/api/share/"+token+"/meta", nil), token)
	require.Equal(t, http.StatusOK, w.Code)
	var meta shareMetaResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &meta))
	assert.Equal(t, shareKindSession, meta.Kind)
	assert.Positive(t, meta.MessageCount)

	views, err := sharestore.ListShareViews(sharestore.ShareKindSession, token)
	require.NoError(t, err)
	assert.Len(t, views, 1, "打开 meta 就记一条访问")
}

// 单类开关（share.allow_files）关掉后，新建文件分享必须 409 而不是照发链接；
// 已有的链接仍然能读（开关只拦新链接）。
func TestShareCreate_BlockedWhenFilesSwitchOff(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	resetLiveRegistry(t)

	absPath := createShareTestFile(t, env, "docs/blocked.md", "body")
	model.FeaturePolicy.ShareAllowFiles = false
	t.Cleanup(func() { model.FeaturePolicy.ShareAllowFiles = true })

	req := newRequest(t, http.MethodPost, "/api/share", map[string]any{"path": absPath})
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeShareManage, req)
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Contains(t, w.Body.String(), "ShareFilesDisabled")
}

// 新建分享时的请求体校验：JSON 坏掉 / 缺 path / 非法密码 / 非法 ttlDays。
func TestShareCreate_BadRequests(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	resetLiveRegistry(t)

	// 缺 path → 400。
	req := newRequest(t, http.MethodPost, "/api/share", map[string]any{})
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeShareManage, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "MissingPath")

	absPath := createShareTestFile(t, env, "docs/badreq.md", "body")

	// 太短的密码 → 400 SharePasswordInvalid。
	req = newRequest(t, http.MethodPost, "/api/share", map[string]any{"path": absPath, "password": "ab"})
	withProjectCookie(req, env.ProjectDir)
	w = callHandler(ServeShareManage, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "SharePasswordInvalid")

	// 非法 ttlDays → 400。
	req = newRequest(t, http.MethodPost, "/api/share", map[string]any{"path": absPath, "ttlDays": -5})
	withProjectCookie(req, env.ProjectDir)
	w = callHandler(ServeShareManage, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// path 只在 query 上给也认。
	req = newRequest(t, http.MethodPost, "/api/share?path="+url.QueryEscape(absPath), nil)
	withProjectCookie(req, env.ProjectDir)
	w = callHandler(ServeShareManage, req)
	assertOK(t, w)
}

// 会话分享的单类开关与请求校验：allow_sessions 关掉 → 409；空选 / 未知消息 → 400。
func TestSessionShareCreate_ValidationAndSwitch(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	resetLiveRegistry(t)

	sessionID, _ := seedShareSession(t, env, "sess-val")

	// allow_sessions 关掉：409 ShareSessionsDisabled。
	model.FeaturePolicy.ShareAllowSessions = false
	req := newRequest(t, http.MethodPost, "/api/share/session", map[string]any{"sessionId": sessionID})
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeSessionShareManage, req)
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Contains(t, w.Body.String(), "ShareSessionsDisabled")
	model.FeaturePolicy.ShareAllowSessions = true

	// 缺 session_id → 400。
	req = newRequest(t, http.MethodPost, "/api/share/session", map[string]any{})
	withProjectCookie(req, env.ProjectDir)
	w = callHandler(ServeSessionShareManage, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// 选中的消息 id 不存在 → 400 ShareSessionInvalidSelection。
	req = newRequest(t, http.MethodPost, "/api/share/session", map[string]any{
		"sessionId": sessionID, "messageIds": []int{999999},
	})
	withProjectCookie(req, env.ProjectDir)
	w = callHandler(ServeSessionShareManage, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// 太短的密码 → 400 SharePasswordInvalid。
	req = newRequest(t, http.MethodPost, "/api/share/session", map[string]any{
		"sessionId": sessionID, "password": "ab",
	})
	withProjectCookie(req, env.ProjectDir)
	w = callHandler(ServeSessionShareManage, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Contains(t, w.Body.String(), "SharePasswordInvalid")
}

// 撤销单个会话分享：不存在的 token / 别的项目的 token 都回同一个 404。
func TestSessionShareRevokeOne_NotFound(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	resetLiveRegistry(t)

	req := newRequest(t, http.MethodDelete, "/api/share/session/list?token="+strings.Repeat("c", 32), nil)
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeSessionShareList, req)
	assert.Equal(t, http.StatusNotFound, w.Code)

	// 既没 token 也没 all → 400。
	req = newRequest(t, http.MethodDelete, "/api/share/session/list", nil)
	withProjectCookie(req, env.ProjectDir)
	w = callHandler(ServeSessionShareList, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// shareRequestPath 的坏请求：POST 的 JSON 坏掉 → 400；POST 只给 query 上的 path 也认。
func TestShareRequestPath_BadJSONAndQueryFallback(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	resetLiveRegistry(t)

	// POST /api/share/status?path=... 走 shareRequestPath 的 query 分支。
	absPath := createShareTestFile(t, env, "docs/reqpath.md", "body")
	req := newRequest(t, http.MethodPost, "/api/share/status?path="+url.QueryEscape(absPath), nil)
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(ServeShareManage, req)
	assertOK(t, w)

	// POST 带坏 JSON → 400（DecodeJSON 的守卫）。
	req = httptest.NewRequest(http.MethodPost, "/api/share/status", strings.NewReader("{not json"))
	req.Header.Set("Content-Type", "application/json")
	withProjectCookie(req, env.ProjectDir)
	w = httptest.NewRecorder()
	ServeShareManage(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// 未授权（没解锁）的分享页 HTML 不带 discovery 块：标题与 og 标签不能泄露。
func TestServeSharePage_LockedLinkOmitsDiscovery(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	resetLiveRegistry(t)

	absPath := createShareTestFile(t, env, "docs/locked-discovery.md", "body")
	token := createFileShareWithSecurity(t, env, absPath, "pass-1234", nil)

	req := newRequest(t, http.MethodGet, "/share/"+token, nil)
	w := callHandler(ServeSharePage, req)
	require.Equal(t, http.StatusOK, w.Code)
	assert.NotContains(t, w.Body.String(), "locked-discovery.md", "没解锁不该把标题写进页面")
}

// 解锁接口的请求体坏掉时必须 400（不能当成"密码为空"往下走）。
func TestServeShareUnlock_MalformedJSON(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	resetLiveRegistry(t)

	absPath := createShareTestFile(t, env, "docs/unlock-json.md", "body")
	token := createFileShareWithSecurity(t, env, absPath, "pass-1234", nil)

	req := httptest.NewRequest(http.MethodPost, "/api/share/"+token+"/unlock", strings.NewReader("{not json"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	ServeSharePublic(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// 分享目录里的符号链接：指向分享范围内的照常列出，悬空链接不列（避免列一个
// 点进去就 404 的条目）。
func TestSharePublic_ListSymlinksInsideShare(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	dir, token := setupSharedDir(t, env)
	// 指向分享范围内真实文件的链接：应当被列出。
	require.NoError(t, os.Symlink(filepath.Join(dir, "a.md"), filepath.Join(dir, "alias.md")))
	// 悬空链接：不列。
	require.NoError(t, os.Symlink(filepath.Join(dir, "no-such-file"), filepath.Join(dir, "dangling.md")))

	req := newRequest(t, http.MethodGet, "/api/share/"+token+"/list", nil)
	w := callHandler(ServeSharePublic, req)
	assertOK(t, w)

	var resp shareListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	names := shareEntryNames(resp.Entries)
	assert.Contains(t, names, "alias.md", "指向分享范围内的链接应当列出")
	assert.NotContains(t, names, "dangling.md", "悬空链接不列")
}
