package share

// Discovery block injected into the public share shell.
//
// The share SPA is client-rendered, so fetching /share/{token} returns an empty
// `#app` and a script tag — a browser fills it in, an agent gets nothing. These
// tests pin the contract that makes the page legible to a non-browser client:
// the title, the data URLs, and the plain-text fallback all have to be present,
// correctly escaped, and scoped to the token in the URL.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/livenotes"
	"clawbench/internal/model"
	"clawbench/internal/plugin/live"
	"clawbench/internal/store"
)

// shellDoc is a minimal stand-in for share.html: the pieces the injector looks
// for (a </head>, the placeholder title) plus enough surrounding markup to prove
// insertion lands in the right place.
const shellDoc = `<!DOCTYPE html>
<html lang="en">
<head>
    <meta charset="UTF-8">
    <title>ClawBench Share</title>
    <style>html,body,#app{height:100%}</style>
</head>
<body>
    <div id="app"></div>
    <script type="module" src="/src/share/main.ts"></script>
</body>
</html>`

func TestInjectShareDiscovery_FileShare(t *testing.T) {
	out := injectShareDiscovery(shellDoc, shareDiscovery{
		Token: "0123456789abcdef0123456789abcdef",
		Title: "分镜稿.md",
		Kind:  shareKindFile,
	})

	// A file share's content endpoint is the bare token path — there is no
	// /session sub-path for files, and pointing there would 404.
	assert.Contains(t, out, `href="/api/share/0123456789abcdef0123456789abcdef"`)
	assert.NotContains(t, out, "/session")
	// The title must reach both the JSON-LD name and the plain-text fallback.
	assert.Contains(t, out, `"@type":"CreativeWork"`)
	assert.Contains(t, out, "分镜稿.md")
	// Insertion happens inside <head>, before the closing tag.
	assert.Less(t, strings.Index(out, `rel="alternate"`), strings.Index(out, "</head>"))
}

func TestInjectShareDiscovery_ConversationShare(t *testing.T) {
	out := injectShareDiscovery(shellDoc, shareDiscovery{
		Token:        "0123456789abcdef0123456789abcdef",
		Title:        "Fix the login bug",
		Kind:         shareKindSession,
		MessageCount: 3,
	})

	assert.Contains(t, out, `href="/api/share/0123456789abcdef0123456789abcdef/session"`)
	assert.Contains(t, out, `"@type":"Conversation"`)
	assert.Contains(t, out, `"numberOfItems":3`)
}

func TestInjectShareDiscovery_AlwaysOffersMeta(t *testing.T) {
	// /meta is the cheapest way to ask "what is this link?" without transferring
	// the content, and it works for both kinds.
	for _, kind := range []string{shareKindFile, shareKindSession} {
		out := injectShareDiscovery(shellDoc, shareDiscovery{Token: "abcdefabcdefabcdefabcdefabcdefab", Kind: kind})
		assert.Contains(t, out, `href="/api/share/abcdefabcdefabcdefabcdefabcdefab/meta"`, kind)
	}
}

// A file share must say how to fetch the FILE, not just the page: that is what
// lets an agent (or a script) download the bytes instead of scraping markup.
func TestInjectShareDiscovery_FileShareAdvertisesDirectDownload(t *testing.T) {
	const tok = "0123456789abcdef0123456789abcdef"
	out := injectShareDiscovery(shellDoc, shareDiscovery{Token: tok, Kind: shareKindFile, DownloadAllowed: true})

	assert.Contains(t, out, `href="/api/share/`+tok+`/download"`,
		"the download URL must be a machine-readable link, not only prose")
	assert.Contains(t, out, `/api/share/`+tok+`/local`,
		"the inline endpoint is how an agent embeds the file in <img>/<video>")
	// The endpoint refuses a relative ?path=, so the hint must say absolute.
	assert.Contains(t, out, "?path=<absolute path>")
	// Plain-text readers get it too.
	assert.Contains(t, out, "Download the file itself")
}

// A folder has no single file, so its bare /download is a 404. Advertising it
// would hand an agent a URL that cannot work.
func TestInjectShareDiscovery_FolderShareAdvertisesOnlyPathForm(t *testing.T) {
	const tok = "0123456789abcdef0123456789abcdef"
	out := injectShareDiscovery(shellDoc, shareDiscovery{Token: tok, Kind: shareKindDir, DownloadAllowed: true})

	assert.NotContains(t, out, `type="application/octet-stream"`)
	assert.Contains(t, out, "?path=<absolute path inside the folder>")
	assert.Contains(t, out, `/api/share/`+tok+`/list?path=`)
}

// share.allow_download=false must remove every download pointer from the
// discovery block: advertising a URL the server answers with 403 is worse than
// advertising nothing.
func TestInjectShareDiscovery_DownloadDisabledOmitsPointers(t *testing.T) {
	const tok = "0123456789abcdef0123456789abcdef"
	out := injectShareDiscovery(shellDoc, shareDiscovery{Token: tok, Kind: shareKindFile})

	assert.NotContains(t, out, "/download")
	assert.NotContains(t, out, "Download the file itself")
	assert.NotContains(t, out, "octet-stream")
}

// A conversation share has no downloadable payload at all.
func TestInjectShareDiscovery_ConversationHasNoDownloadPointer(t *testing.T) {
	out := injectShareDiscovery(shellDoc, shareDiscovery{
		Token: "0123456789abcdef0123456789abcdef",
		Kind:  shareKindSession,
	})
	assert.NotContains(t, out, "/download")
	assert.NotContains(t, out, "/local")
}

// A token is attacker-controlled (it comes straight from the URL), so anything
// that is not a plausible token must be refused outright rather than escaped
// into a URL.
func TestInjectShareDiscovery_RejectsMalformedToken(t *testing.T) {
	malicious := []string{
		`abc"><script>alert(1)</script>`,
		"abc/../../etc/passwd",
		"abc?x=1",
		"abc#frag",
		"abc def",
		strings.Repeat("a", 65), // over the length bound
		"",
	}
	for _, tok := range malicious {
		out := injectShareDiscovery(shellDoc, shareDiscovery{Token: tok, Kind: shareKindFile})
		assert.Equal(t, shellDoc, out, "token %q must leave the document untouched", tok)
	}
}

// The title is author-supplied free text (a file name or a conversation title)
// and lands in three contexts: HTML text, an HTML attribute and a JSON string.
func TestInjectShareDiscovery_EscapesTitle(t *testing.T) {
	out := injectShareDiscovery(shellDoc, shareDiscovery{
		Token: "0123456789abcdef0123456789abcdef",
		Title: `<img src=x onerror=alert(1)> & "quoted" </script>`,
		Kind:  shareKindFile,
	})

	// No raw tag survives anywhere in the injected block.
	assert.NotContains(t, out, "<img src=x")
	assert.NotContains(t, out, `"quoted"</script>`)
	// The escaped forms are what actually appear.
	assert.Contains(t, out, "&lt;img src=x")
	// json.Marshal escapes <, > and & so the JSON-LD string cannot close the
	// script element early.
	assert.Contains(t, out, `\u003c/script\u003e`)
}

// A shell without a </head> is a build problem, not a request problem: serve it
// untouched rather than corrupting it.
func TestInjectShareDiscovery_NoHeadLeavesDocumentAlone(t *testing.T) {
	doc := "<html><body>no head here</body></html>"
	out := injectShareDiscovery(doc, shareDiscovery{Token: "0123456789abcdef0123456789abcdef", Kind: shareKindFile})
	assert.Equal(t, doc, out)
}

func TestReplaceShareTitle(t *testing.T) {
	out := replaceShareTitle(shellDoc, "分镜稿.md")
	assert.Contains(t, out, "<title>分镜稿.md</title>")
	assert.NotContains(t, out, "<title>ClawBench Share</title>")
	// The rest of the document is untouched.
	assert.Contains(t, out, `<div id="app"></div>`)
}

func TestReplaceShareTitle_EmptyKeepsPlaceholder(t *testing.T) {
	assert.Equal(t, shellDoc, replaceShareTitle(shellDoc, ""))
}

// A document whose placeholder markup changed must lose only the title
// improvement — the discovery block is injected by a different function.
func TestReplaceShareTitle_MissingPlaceholderIsNoop(t *testing.T) {
	doc := "<html><head><title>Something else</title></head></html>"
	assert.Equal(t, doc, replaceShareTitle(doc, "new title"))
}

func TestShareTokenFromPagePath(t *testing.T) {
	cases := []struct {
		path string
		want string
	}{
		{"/share/0123456789abcdef0123456789abcdef", "0123456789abcdef0123456789abcdef"},
		// A bare /share/ is not a share page.
		{"/share/", ""},
		{"/share", ""},
		// Extra segments are not page URLs (they would be data paths).
		{"/share/abc/def", ""},
		{"/other/abc", ""},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, shareTokenFromPagePath(c.path), c.path)
	}
}

// The served page must actually carry the block, and a HEAD must not.
func TestServeSharePage_InjectsDiscoveryForRealShare(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	absPath := createShareTestFile(t, env, "docs/notes.md", "# notes\n")
	token := createShareViaAPI(t, env, absPath)

	req := newRequest(t, http.MethodGet, "/share/"+token, nil)
	w := callHandler(ServeSharePage, req)
	require.Equal(t, http.StatusOK, w.Code)

	body := w.Body.String()
	require.Contains(t, body, "</head>", "the shell must have been read")
	assert.Contains(t, body, `href="/api/share/`+token+`"`)
	assert.Contains(t, body, "notes.md", "the file name must reach the page title/description")
	// Cache policy: the shell references content-hashed assets.
	assert.Equal(t, "no-cache", w.Header().Get("Cache-Control"))
	assert.Equal(t, "text/html; charset=utf-8", w.Header().Get("Content-Type"))
}

func TestServeSharePage_HeadCarriesHeadersButNoBody(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	absPath := createShareTestFile(t, env, "docs/head.md", "# head\n")
	token := createShareViaAPI(t, env, absPath)

	req := newRequest(t, http.MethodHead, "/share/"+token, nil)
	w := callHandler(ServeSharePage, req)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "no-cache", w.Header().Get("Cache-Control"))
	assert.Empty(t, w.Body.String(), "HEAD must not carry a body")
}

// An unknown token still serves the shell (the SPA renders its own not-found
// state); injecting pointers to endpoints that cannot resolve would be worse
// than injecting nothing.
func TestServeSharePage_UnknownTokenGetsNoDiscovery(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/share/ffffffffffffffffffffffffffffffff", nil)
	w := callHandler(ServeSharePage, req)
	require.Equal(t, http.StatusOK, w.Code)

	body := w.Body.String()
	assert.NotContains(t, body, `rel="alternate"`)
	assert.NotContains(t, body, `application/ld+json`)
}

// The data endpoints must answer HEAD: it is the standard way to probe a URL,
// and a 405 there makes a working share look broken to clients and agents.
func TestServeSharePublic_AllowsHead(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	absPath := createShareTestFile(t, env, "docs/head-data.md", "# head\n")
	token := createShareViaAPI(t, env, absPath)

	for _, p := range []string{"/api/share/" + token, "/api/share/" + token + "/meta"} {
		req := newRequest(t, http.MethodHead, p, nil)
		w := callHandler(ServeSharePublic, req)
		assert.Equal(t, http.StatusOK, w.Code, p)
	}
}

// The discovery block must be valid JSON-LD: a parser reading it should not
// choke, and the values should survive the round trip.
func TestInjectShareDiscovery_JSONLDIsParseable(t *testing.T) {
	out := injectShareDiscovery(shellDoc, shareDiscovery{
		Token:        "0123456789abcdef0123456789abcdef",
		Title:        `He said "hi" & left <b>`,
		Kind:         shareKindSession,
		MessageCount: 7,
	})

	const open = `<script type="application/ld+json">`
	start := strings.Index(out, open)
	require.Greater(t, start, -1)
	start += len(open)
	end := strings.Index(out[start:], "</script>")
	require.Greater(t, end, -1)

	var parsed map[string]any
	require.NoError(t, json.Unmarshal([]byte(out[start:start+end]), &parsed))
	assert.Equal(t, "Conversation", parsed["@type"])
	assert.Equal(t, `He said "hi" & left <b>`, parsed["name"], "escaping must round-trip")
	assert.Equal(t, float64(7), parsed["numberOfItems"])
}

// A token that is not one of ours must be rejected outright rather than escaped:
// the injector builds URLs from it, and "sanitizing" an unexpected shape into a
// working URL would advertise an endpoint that cannot exist.
func TestValidShareToken(t *testing.T) {
	valid := []string{
		"0123456789abcdef0123456789abcdef",
		"A-b_9",
		strings.Repeat("a", 64),
	}
	for _, tok := range valid {
		assert.True(t, validShareToken(tok), "%q must be accepted", tok)
	}

	invalid := []string{
		"",
		strings.Repeat("a", 65),
		`a"b`,
		"a b",
		"a/b",
		"<script>",
		"中文token",
	}
	for _, tok := range invalid {
		assert.False(t, validShareToken(tok), "%q must be rejected", tok)
	}
}

// shareDiscoveryFor is the only place that decides whether a page gets a block.
// Both token kinds must resolve with their own title, and an unknown token must
// resolve to nothing (the SPA renders its own not-found state).
func TestShareDiscoveryFor(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	absPath := createShareTestFile(t, env, "docs/notes.md", "# notes\n")
	fileToken := createShareViaAPI(t, env, absPath)

	sessionID, _ := seedShareSession(t, env, "sess-discovery")
	sessionToken := createSessionShareViaAPI(t, env, sessionID, nil)

	t.Run("file token", func(t *testing.T) {
		d, ok := shareDiscoveryFor(fileToken)
		require.True(t, ok)
		assert.Equal(t, shareKindFile, d.Kind)
		assert.Equal(t, "notes.md", d.Title)
	})

	t.Run("session token", func(t *testing.T) {
		d, ok := shareDiscoveryFor(sessionToken)
		require.True(t, ok)
		assert.Equal(t, shareKindSession, d.Kind)
		assert.Equal(t, "Shared chat", d.Title)
		assert.Equal(t, 2, d.MessageCount)
	})

	t.Run("unknown token", func(t *testing.T) {
		_, ok := shareDiscoveryFor("ffffffffffffffffffffffffffffffff")
		assert.False(t, ok)
	})

	// A malformed token never reaches the database lookup.
	t.Run("malformed token", func(t *testing.T) {
		_, ok := shareDiscoveryFor("not a token")
		assert.False(t, ok)
	})
}

// A conversation share must produce a page that points at the conversation data
// endpoint (with the /session sub-path), not the file one.
func TestServeSharePage_InjectsConversationDiscovery(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, _ := seedShareSession(t, env, "sess-page")
	token := createSessionShareViaAPI(t, env, sessionID, nil)

	req := newRequest(t, http.MethodGet, "/share/"+token, nil)
	w := callHandler(ServeSharePage, req)
	require.Equal(t, http.StatusOK, w.Code)

	body := w.Body.String()
	assert.Contains(t, body, `href="/api/share/`+token+`/session"`)
	assert.Contains(t, body, `"@type":"Conversation"`)
	assert.Contains(t, body, "<title>Shared chat</title>")
}

// A share page whose token is well-formed but unknown still serves the shell —
// the SPA decides what to show — and must not claim a title it cannot know.
func TestServeSharePage_UnknownTokenKeepsPlaceholderTitle(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()

	req := newRequest(t, http.MethodGet, "/share/ffffffffffffffffffffffffffffffff", nil)
	w := callHandler(ServeSharePage, req)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "<title>ClawBench Share</title>")
}

// setShareShowProjectName flips the public-share project-name policy for one
// test. It is a FeaturePolicy field, not a ConfigInstance copy: this is what
// every share endpoint reads.
func setShareShowProjectName(t *testing.T, on bool) {
	t.Helper()
	prev := model.FeaturePolicy.ShareShowProjectName
	model.FeaturePolicy.ShareShowProjectName = on
	t.Cleanup(func() { model.FeaturePolicy.ShareShowProjectName = prev })
}

// TestShareMeta_LiveProjectNameObeysPolicy pins the leak that bypassed the
// switch.
//
// The running-room branch passed room.ProjectKey() through raw, so with
// share.show_project_name OFF the project's directory name still appeared in
// this response and in the injected discovery block (og:site_name, <noscript>) —
// reachable by anyone holding a meeting link. The policy has to filter this kind
// exactly like files and sessions.
func TestShareMeta_LiveProjectNameObeysPolicy(t *testing.T) {
	resetLiveRegistry(t)
	room, err := live.LiveRegistry.Create(projPath("/proj/secret-project"), "live")
	require.NoError(t, err)

	setShareShowProjectName(t, false)
	w := httptest.NewRecorder()
	serveShareMeta(w, newRequest(t, http.MethodGet, "/api/share/"+room.Token()+"/meta", nil), room.Token())
	require.Equal(t, http.StatusOK, w.Code)
	var off shareMetaResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &off))
	assert.Equal(t, shareKindLive, off.Kind)
	assert.Empty(t, off.ProjectName, "a running meeting must not reveal the project name when the owner opted out")

	// The discovery block fed to the page reads the same decision.
	d, ok := shareDiscoveryFor(room.Token())
	require.True(t, ok)
	assert.Equal(t, shareKindLive, d.Kind)
	assert.Empty(t, d.ProjectName)
	page := injectShareDiscovery(shellDoc, d)
	assert.NotContains(t, page, "secret-project", "the page must not carry the project name after the opt-out")
	assert.NotContains(t, page, "og:site_name")

	setShareShowProjectName(t, true)
	w = httptest.NewRecorder()
	serveShareMeta(w, newRequest(t, http.MethodGet, "/api/share/"+room.Token()+"/meta", nil), room.Token())
	var on shareMetaResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &on))
	assert.Equal(t, "secret-project", on.ProjectName,
		"with the policy on, the live share keeps showing its source project like every other kind")
}

// TestShareDiscoveryFor_LiveRoomHasBlock pins the other half: a running meeting's
// share page used to get NO discovery block at all (the lookup only knew file
// and session tokens), while its own /meta answered kind=live.
func TestShareDiscoveryFor_LiveRoomHasBlock(t *testing.T) {
	resetLiveRegistry(t)
	setShareShowProjectName(t, true)
	room, err := live.LiveRegistry.Create(projPath("/proj/live-project"), "Standup")
	require.NoError(t, err)

	d, ok := shareDiscoveryFor(room.Token())
	require.True(t, ok, "a running room must resolve, or the page gets no discovery at all")
	assert.Equal(t, shareKindLive, d.Kind)
	assert.Equal(t, "Standup", d.Title)
	assert.Equal(t, "live-project", d.ProjectName)
}

// shareProjectNameForMeeting：归档会议的来源项目名同样受 show_project_name 开关控制，
// 查不到的 token / 已删项目回空串而不是报错。
func TestShareProjectNameForMeeting(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	resetLiveRegistry(t)

	orig := model.FeaturePolicy.ShareShowProjectName
	t.Cleanup(func() { model.FeaturePolicy.ShareShowProjectName = orig })

	projectID, err := store.ProjectIDForPath(env.ProjectDir)
	require.NoError(t, err)
	require.NoError(t, livenotes.StartLiveNote("tok-name-meet", projectID, "会议", 1_700_000_000_000))

	model.FeaturePolicy.ShareShowProjectName = true
	assert.Equal(t, filepath.Base(env.ProjectDir), shareProjectNameForMeeting("tok-name-meet"))

	// 开关关掉：不泄露项目目录名。
	model.FeaturePolicy.ShareShowProjectName = false
	assert.Empty(t, shareProjectNameForMeeting("tok-name-meet"))

	// 未知 token / 空 token：空串（装饰性字段，不报错）。
	model.FeaturePolicy.ShareShowProjectName = true
	assert.Empty(t, shareProjectNameForMeeting("no-such-token"))
	assert.Empty(t, shareProjectNameForMeeting(""))
}

// shareProjectName 的路径边界：空路径、根目录、"."
func TestShareProjectName_EdgePaths(t *testing.T) {
	orig := model.FeaturePolicy.ShareShowProjectName
	t.Cleanup(func() { model.FeaturePolicy.ShareShowProjectName = orig })
	model.FeaturePolicy.ShareShowProjectName = true

	assert.Empty(t, shareProjectName(""))
	assert.Empty(t, shareProjectName("/"))
	assert.Equal(t, "proj", shareProjectName("/home/u/proj/"))
	assert.Equal(t, "proj", shareProjectName("/home/u/proj"))
}
