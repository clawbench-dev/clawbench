package share

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clawbench/internal/plugin/live"
	"clawbench/internal/service"
	"clawbench/internal/sharecore"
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
		Views []service.ShareView `json:"views"`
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
	require.NoError(t, service.StartLiveNote(token, pid, "保密会议", 1_700_000_000_000))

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
