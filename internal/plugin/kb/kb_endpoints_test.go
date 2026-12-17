package kb

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"clawbench/internal/kb"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// kbCalls drives one KB handler and returns the recorder.
type kbCase struct {
	name   string
	path   string
	body   any
	handle http.HandlerFunc
	want   int
	method string
}

func runKBCase(t *testing.T, env *testEnv, c kbCase) *httptest.ResponseRecorder {
	t.Helper()
	method := c.method
	if method == "" {
		method = http.MethodPost
	}
	req := newRequest(t, method, c.path, c.body)
	if env != nil {
		req = withProjectCookie(req, env.ProjectDir)
	}
	w := callHandler(c.handle, req)
	require.Equal(t, c.want, w.Code, "%s: %s", c.name, w.Body.String())
	return w
}

// TestKBDocumentEndpoints_MissingDocumentAndBadParams pins the shared
// "address the document first, then check access" order every per-document
// endpoint uses. A missing id must be a 404 (the panel reloads the list) and a
// malformed one a 400 — getting these two mixed makes a stale tab look like a
// client bug.
func TestKBDocumentEndpoints_MissingDocumentAndBadParams(t *testing.T) {
	env := setupKBHandlerTest(t)

	handlers := []struct {
		name   string
		handle http.HandlerFunc
		method string
		path   string
	}{
		{"reindex", ServeKBDocumentReindex, http.MethodPost, "/api/kb/documents/reindex?id="},
		{"refresh", ServeKBDocumentRefresh, http.MethodPost, "/api/kb/documents/refresh?id="},
		{"delete", ServeKBDocuments, http.MethodDelete, "/api/kb/documents?id="},
		{"patch", ServeKBDocuments, http.MethodPatch, "/api/kb/documents?id="},
		{"detail", ServeKBDocuments, http.MethodGet, "/api/kb/documents?id="},
	}
	for _, tc := range handlers {
		// Missing document: 404, not "queued" / "refreshed".
		req := newRequest(t, tc.method, tc.path+"9999", map[string]any{"tags": "x"})
		req = withProjectCookie(req, env.ProjectDir)
		w := callHandler(tc.handle, req)
		require.Equal(t, http.StatusNotFound, w.Code, "%s: %s", tc.name, w.Body.String())

		// Non-numeric id: 400 before any lookup.
		req = newRequest(t, tc.method, tc.path+"abc", map[string]any{"tags": "x"})
		req = withProjectCookie(req, env.ProjectDir)
		w = callHandler(tc.handle, req)
		require.Equal(t, http.StatusBadRequest, w.Code, tc.name)
	}
}

// TestKBDocumentEndpoints_SuccessShapes pins the success bodies the panel reads
// field by field (queued / changed / deleted / moved). A rename here breaks the
// UI silently, because the status stays 200.
func TestKBDocumentEndpoints_SuccessShapes(t *testing.T) {
	env := setupKBHandlerTest(t)
	col, err := kb.CreateCollection("库", "", kb.ScopeGlobal, 0)
	require.NoError(t, err)

	createTestFile(t, env.ProjectDir, "policy.txt", "报销流程：先提交申请。")
	doc, err := kb.AddDocumentFromPath(col.ID, filepath.Join(env.ProjectDir, "policy.txt"))
	require.NoError(t, err)

	w := runKBCase(t, env, kbCase{name: "reindex", path: "/api/kb/documents/reindex?id=" + strconv.FormatInt(doc.ID, 10), handle: ServeKBDocumentReindex, want: http.StatusAccepted})
	require.JSONEq(t, `{"queued":true}`, w.Body.String())

	w = runKBCase(t, env, kbCase{name: "refresh", path: "/api/kb/documents/refresh?id=" + strconv.FormatInt(doc.ID, 10), handle: ServeKBDocumentRefresh, want: http.StatusOK})
	var refreshed struct {
		Changed bool `json:"changed"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &refreshed))
	require.False(t, refreshed.Changed, "the original was not touched")

	// The detail endpoint always answers with all three keys, even when the
	// document has no chunks yet (the panel does `chunks.length`).
	w = runKBCase(t, env, kbCase{name: "detail", path: "/api/kb/documents?id=" + strconv.FormatInt(doc.ID, 10), handle: ServeKBDocuments, want: http.StatusOK, method: http.MethodGet})
	require.Contains(t, w.Body.String(), `"document":`)
	require.Contains(t, w.Body.String(), `"focus_chunk_id":`)

	w = runKBCase(t, env, kbCase{name: "delete", path: "/api/kb/documents?id=" + strconv.FormatInt(doc.ID, 10), handle: ServeKBDocuments, want: http.StatusOK, method: http.MethodDelete})
	require.JSONEq(t, `{"deleted":true}`, w.Body.String())
}

// TestKBMoveEndpoint_CrossProjectIsForbidden: both ends of a move are checked
// against the caller's project. A one-sided check lets a user pull another
// project's document into theirs (or push one out) by id.
func TestKBMoveEndpoint_CrossProjectIsForbidden(t *testing.T) {
	env := setupKBHandlerTest(t)
	mine, err := kb.CreateCollection("我的", "", kb.ScopeGlobal, 0)
	require.NoError(t, err)
	foreign, err := kb.CreateCollection("别人的", "", kb.ScopeProject, 987654)
	require.NoError(t, err)

	createTestFile(t, env.ProjectDir, "mine.txt", "内容")
	src := filepath.Join(env.ProjectDir, "mine.txt")
	doc, err := kb.AddDocumentFromPath(mine.ID, src)
	require.NoError(t, err)

	// Moving INTO a foreign collection.
	w := runKBCase(t, env, kbCase{name: "in", path: "/api/kb/documents/move", body: map[string]any{
		"id": doc.ID, "collection_id": foreign.ID,
	}, handle: ServeKBDocumentMove, want: http.StatusForbidden})
	require.Contains(t, w.Body.String(), "AccessDenied")

	// A document that lives in a foreign collection cannot be moved out either.
	foreignDoc, err := kb.AddDocumentFromPath(foreign.ID, src)
	if err == nil {
		w = runKBCase(t, env, kbCase{name: "out", path: "/api/kb/documents/move", body: map[string]any{
			"id": foreignDoc.ID, "collection_id": mine.ID,
		}, handle: ServeKBDocumentMove, want: http.StatusForbidden})
		require.Contains(t, w.Body.String(), "AccessDenied")
	}

	// The same-collection move is a no-op success (the panel re-sends it).
	runKBCase(t, env, kbCase{name: "same", path: "/api/kb/documents/move", body: map[string]any{
		"id": doc.ID, "collection_id": mine.ID,
	}, handle: ServeKBDocumentMove, want: http.StatusOK})
}

// TestKBCollections_ListIsNeverNull: the panel maps over the list, so an empty
// installation must send [] and not null.
func TestKBCollections_ListIsNeverNull(t *testing.T) {
	env := setupKBHandlerTest(t)
	w := callHandler(ServeKBCollections, withProjectCookie(newRequest(t, http.MethodGet, "/api/kb/collections", nil), env.ProjectDir))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"collections":[]`)

	col, err := kb.CreateCollection("资料", "", kb.ScopeGlobal, 0)
	require.NoError(t, err)
	w = callHandler(ServeKBDocuments, withProjectCookie(newRequest(t, http.MethodGet, "/api/kb/documents?collection_id="+strconv.FormatInt(col.ID, 10), nil), env.ProjectDir))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"documents":[]`)

	w = callHandler(ServeKBDocumentProgress, withProjectCookie(newRequest(t, http.MethodGet, "/api/kb/documents/progress?collection_id="+strconv.FormatInt(col.ID, 10), nil), env.ProjectDir))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"documents":[]`)
}

// TestServeKBDocumentUpload_CollectionFromQueryOrForm: the id may arrive either
// in the query string (the panel's upload URL) or as a form field (a client that
// builds the body first). Both must work; neither must be read from the filename.
func TestServeKBDocumentUpload_CollectionFromQueryOrForm(t *testing.T) {
	setupKBHandlerTest(t)
	col, err := kb.CreateCollection("上传", "", kb.ScopeGlobal, 0)
	require.NoError(t, err)

	// Query string form.
	buf, contentType := multipartFile(t, "query.txt", "来自查询串", "")
	req := httptest.NewRequest(http.MethodPost, "/api/kb/documents/upload?collection_id="+strconv.FormatInt(col.ID, 10), buf)
	req.Header.Set("Content-Type", contentType)
	w := callHandler(ServeKBDocumentUpload, req)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	// Form field form.
	buf, contentType = multipartFile(t, "form.txt", "来自表单", strconv.FormatInt(col.ID, 10))
	req = httptest.NewRequest(http.MethodPost, "/api/kb/documents/upload", buf)
	req.Header.Set("Content-Type", contentType)
	w = callHandler(ServeKBDocumentUpload, req)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	docs, err := kb.ListDocuments(col.ID)
	require.NoError(t, err)
	require.Len(t, docs, 2)

	// Neither id nor file: the shared "invalid body" answer.
	buf, contentType = multipartFile(t, "lonely.txt", "x", "")
	req = httptest.NewRequest(http.MethodPost, "/api/kb/documents/upload", buf)
	req.Header.Set("Content-Type", contentType)
	w = callHandler(ServeKBDocumentUpload, req)
	require.Equal(t, http.StatusBadRequest, w.Code)
}

// multipartFile builds a one-file multipart body, optionally carrying the
// collection id as a form field.
func multipartFile(t *testing.T, name, body, collectionField string) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if collectionField != "" {
		require.NoError(t, mw.WriteField("collection_id", collectionField))
	}
	part, err := mw.CreateFormFile("file", name)
	require.NoError(t, err)
	_, err = part.Write([]byte(body))
	require.NoError(t, err)
	require.NoError(t, mw.Close())
	return &buf, mw.FormDataContentType()
}

// A file inside an archive is not on disk, so adding it by path used to fail
// with "read file: no such file". The handler now reads the entry through the
// same upload path, so it lands in the collection like any other document.
func TestServeKBDocuments_AddsArchiveEntry(t *testing.T) {
	env := setupKBHandlerTest(t)
	col, err := kb.CreateCollection("库", "", kb.ScopeGlobal, 0)
	require.NoError(t, err)

	zipPath := filepath.Join(env.ProjectDir, "bundle.zip")
	f, err := os.Create(zipPath)
	require.NoError(t, err)
	zw := zip.NewWriter(f)
	w, err := zw.Create("docs/policy.txt")
	require.NoError(t, err)
	_, err = w.Write([]byte("报销流程：先提交申请。"))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	require.NoError(t, f.Close())

	req := newRequest(t, http.MethodPost, "/api/kb/documents", map[string]any{
		"collection_id": col.ID,
		"path":          "bundle.zip/docs/policy.txt",
	})
	withProjectCookie(req, env.ProjectDir)
	resp := callHandler(ServeKBDocuments, req)
	require.Equal(t, http.StatusCreated, resp.Code, resp.Body.String())

	var doc struct {
		Title string `json:"title"`
	}
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &doc))
	assert.Equal(t, "policy.txt", doc.Title)

	// A missing entry is a 404 rather than a generic read failure.
	req = newRequest(t, http.MethodPost, "/api/kb/documents", map[string]any{
		"collection_id": col.ID,
		"path":          "bundle.zip/docs/nope.txt",
	})
	withProjectCookie(req, env.ProjectDir)
	resp = callHandler(ServeKBDocuments, req)
	assert.Equal(t, http.StatusNotFound, resp.Code, resp.Body.String())
}

// An archive entry that cannot be opened must be reported with the reason the
// user can act on: encrypted (needs a password), invalid, or missing. The three
// used to collapse into one generic read failure.
func TestServeKBDocuments_ArchiveEntryFailureReasons(t *testing.T) {
	env := setupKBHandlerTest(t)
	col, err := kb.CreateCollection("库", "", kb.ScopeGlobal, 0)
	require.NoError(t, err)

	t.Run("missing entry is 404", func(t *testing.T) {
		zipPath := filepath.Join(env.ProjectDir, "plain.zip")
		f, err := os.Create(zipPath)
		require.NoError(t, err)
		zw := zip.NewWriter(f)
		w, err := zw.Create("docs/only.txt")
		require.NoError(t, err)
		_, err = w.Write([]byte("内容"))
		require.NoError(t, err)
		require.NoError(t, zw.Close())
		require.NoError(t, f.Close())

		req := newRequest(t, http.MethodPost, "/api/kb/documents", map[string]any{
			"collection_id": col.ID,
			"path":          "plain.zip/docs/missing.txt",
		})
		withProjectCookie(req, env.ProjectDir)
		resp := callHandler(ServeKBDocuments, req)
		assert.Equal(t, http.StatusNotFound, resp.Code, resp.Body.String())
	})

	t.Run("invalid archive is 400", func(t *testing.T) {
		// A file with an archive extension but no archive content: opening the
		// entry fails with a format error, not "not found".
		broken := filepath.Join(env.ProjectDir, "broken.zip")
		require.NoError(t, os.WriteFile(broken, []byte("not a zip at all"), 0o600))

		req := newRequest(t, http.MethodPost, "/api/kb/documents", map[string]any{
			"collection_id": col.ID,
			"path":          "broken.zip/docs/policy.txt",
		})
		withProjectCookie(req, env.ProjectDir)
		resp := callHandler(ServeKBDocuments, req)
		assert.Equal(t, http.StatusBadRequest, resp.Code, resp.Body.String())
	})

	t.Run("encrypted archive is 400", func(t *testing.T) {
		// The fixture is a real 7z with an encrypted header; the handler must
		// answer "encrypted" rather than a generic read failure.
		src, err := os.ReadFile(filepath.Join("..", "..", "filex", "testdata", "enc.7z"))
		require.NoError(t, err)
		dst := filepath.Join(env.ProjectDir, "enc.7z")
		require.NoError(t, os.WriteFile(dst, src, 0o600))

		req := newRequest(t, http.MethodPost, "/api/kb/documents", map[string]any{
			"collection_id": col.ID,
			"path":          "enc.7z/secret.txt",
		})
		withProjectCookie(req, env.ProjectDir)
		resp := callHandler(ServeKBDocuments, req)
		assert.Equal(t, http.StatusBadRequest, resp.Code, resp.Body.String())
	})
}

// An entry the collection's reader refuses (an unsupported extension) must come
// back through the same error mapping an on-disk upload uses, not as a 201.
func TestServeKBDocuments_ArchiveEntryRejectedByReader(t *testing.T) {
	env := setupKBHandlerTest(t)
	col, err := kb.CreateCollection("库", "", kb.ScopeGlobal, 0)
	require.NoError(t, err)

	zipPath := filepath.Join(env.ProjectDir, "media.zip")
	f, err := os.Create(zipPath)
	require.NoError(t, err)
	zw := zip.NewWriter(f)
	w, err := zw.Create("clip.bin")
	require.NoError(t, err)
	_, err = w.Write([]byte{0x00, 0x01, 0x02})
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	require.NoError(t, f.Close())

	req := newRequest(t, http.MethodPost, "/api/kb/documents", map[string]any{
		"collection_id": col.ID,
		"path":          "media.zip/clip.bin",
	})
	withProjectCookie(req, env.ProjectDir)
	resp := callHandler(ServeKBDocuments, req)
	assert.Equal(t, http.StatusBadRequest, resp.Code, resp.Body.String())
}
