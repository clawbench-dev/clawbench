package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf8"

	"clawbench/internal/filex"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func getFileAs(t *testing.T, projectDir, relPath, query string) (FileContent, *httptest.ResponseRecorder) {
	t.Helper()
	path := "/api/fs/file/" + relPath
	if query != "" {
		path += "?" + query
	}
	req := newRequest(t, http.MethodGet, path, nil)
	withProjectCookie(req, projectDir)
	w := callHandler(GetFile, req)
	var fc FileContent
	if w.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &fc))
	}
	return fc, w
}

func writeGBKFile(t *testing.T, dir, name, text string) {
	t.Helper()
	raw, err := filex.EncodeText(text, "GBK")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), raw, 0o644))
}

func TestGetFile_Encoding(t *testing.T) {
	t.Run("AutoDetectsGBK", func(t *testing.T) {
		env, teardown := setupTestEnv(t)
		defer teardown()
		text := "这是一个中文测试文件，用来检测编码。\n第二行内容。\n"
		writeGBKFile(t, env.ProjectDir, "gbk.txt", text)

		fc, w := getFileAs(t, env.ProjectDir, "gbk.txt", "")
		assertOK(t, w)
		assert.Equal(t, text, fc.Content)
		assert.Equal(t, "GB18030", fc.Encoding)
	})

	t.Run("ExplicitEncodingOverridesDetection", func(t *testing.T) {
		env, teardown := setupTestEnv(t)
		defer teardown()
		text := "你好，世界\n"
		writeGBKFile(t, env.ProjectDir, "gbk.txt", text)

		fc, w := getFileAs(t, env.ProjectDir, "gbk.txt", "encoding=gbk")
		assertOK(t, w)
		assert.Equal(t, text, fc.Content)
		assert.Equal(t, "GBK", fc.Encoding)

		// Forcing UTF-8 on GBK bytes keeps U+FFFD placeholders instead of 500.
		fc, w = getFileAs(t, env.ProjectDir, "gbk.txt", "encoding=utf-8")
		assertOK(t, w)
		assert.Equal(t, "UTF-8", fc.Encoding)
		assert.Contains(t, fc.Content, "\uFFFD")
	})

	t.Run("PlainUTF8ReportsEncoding", func(t *testing.T) {
		env, teardown := setupTestEnv(t)
		defer teardown()
		createTestFile(t, env.ProjectDir, "a.txt", "hello 你好")

		fc, w := getFileAs(t, env.ProjectDir, "a.txt", "")
		assertOK(t, w)
		assert.Equal(t, "hello 你好", fc.Content)
		assert.Equal(t, "UTF-8", fc.Encoding)
	})

	t.Run("InvalidEncodingIs400", func(t *testing.T) {
		env, teardown := setupTestEnv(t)
		defer teardown()
		createTestFile(t, env.ProjectDir, "a.txt", "hello")

		_, w := getFileAs(t, env.ProjectDir, "a.txt", "encoding=bogus")
		assertStatus(t, w, http.StatusBadRequest)
		assert.Contains(t, w.Body.String(), "InvalidEncoding")
	})

	t.Run("InvalidEncodingIs400EvenForBinaryFile", func(t *testing.T) {
		env, teardown := setupTestEnv(t)
		defer teardown()
		require.NoError(t, os.WriteFile(filepath.Join(env.ProjectDir, "a.bin"), []byte{0, 1, 2, 3}, 0o644))

		_, w := getFileAs(t, env.ProjectDir, "a.bin", "encoding=bogus")
		assertStatus(t, w, http.StatusBadRequest)
	})

	t.Run("LineWindowDecodesWithEncoding", func(t *testing.T) {
		env, teardown := setupTestEnv(t)
		defer teardown()
		text := "第一行中文内容\n第二行中文内容\n第三行中文内容\n"
		writeGBKFile(t, env.ProjectDir, "gbk.txt", text)

		fc, w := getFileAs(t, env.ProjectDir, "gbk.txt", "lineStart=2&lineEnd=2")
		assertOK(t, w)
		assert.Equal(t, "第二行中文内容", fc.Content)
		assert.Equal(t, "GB18030", fc.Encoding)
		assert.Equal(t, 4, fc.TotalLines) // trailing newline counts as a line

		// Explicit label is honored on the window path too.
		fc, w = getFileAs(t, env.ProjectDir, "gbk.txt", "lineStart=1&lineEnd=1&encoding=gbk")
		assertOK(t, w)
		assert.Equal(t, "第一行中文内容", fc.Content)
		assert.Equal(t, "GBK", fc.Encoding)
	})

	t.Run("ForceTextOnBinaryReadsAsUTF8", func(t *testing.T) {
		env, teardown := setupTestEnv(t)
		defer teardown()
		require.NoError(t, os.WriteFile(filepath.Join(env.ProjectDir, "a.bin"), []byte{0xC4, 0xE3, 0xBA, 0xC3, 0}, 0o644))

		fc, w := getFileAs(t, env.ProjectDir, "a.bin", "forceText=1")
		assertOK(t, w)
		assert.Equal(t, "UTF-8", fc.Encoding)
		// Arbitrary bytes must not be guessed into plausible Chinese.
		assert.Contains(t, fc.Content, "\uFFFD")
	})
}

func TestServeFileWrite_Encoding(t *testing.T) {
	t.Run("WritesBackInOriginalEncoding", func(t *testing.T) {
		env, teardown := setupTestEnv(t)
		defer teardown()
		writeGBKFile(t, env.ProjectDir, "gbk.txt", "旧内容")

		req := newRequest(t, http.MethodPost, "/api/file/write", map[string]interface{}{
			"path":     "gbk.txt",
			"content":  "新内容",
			"encoding": "GBK",
		})
		withProjectCookie(req, env.ProjectDir)
		w := callHandler(ServeFileWrite, req)
		assertOK(t, w)

		raw, err := os.ReadFile(filepath.Join(env.ProjectDir, "gbk.txt"))
		require.NoError(t, err)
		decoded, used, err := filex.DecodeText(raw, "GBK")
		require.NoError(t, err)
		assert.Equal(t, "新内容", decoded)
		assert.Equal(t, "GBK", used)
	})

	t.Run("EmptyEncodingWritesUTF8", func(t *testing.T) {
		env, teardown := setupTestEnv(t)
		defer teardown()
		createTestFile(t, env.ProjectDir, "a.txt", "old")

		req := newRequest(t, http.MethodPost, "/api/file/write", map[string]interface{}{
			"path":    "a.txt",
			"content": "新内容",
		})
		withProjectCookie(req, env.ProjectDir)
		assertOK(t, callHandler(ServeFileWrite, req))

		raw, err := os.ReadFile(filepath.Join(env.ProjectDir, "a.txt"))
		require.NoError(t, err)
		assert.Equal(t, "新内容", string(raw))
	})

	t.Run("UnrepresentableCharactersRejected", func(t *testing.T) {
		env, teardown := setupTestEnv(t)
		defer teardown()
		createTestFile(t, env.ProjectDir, "gbk.txt", "old")

		req := newRequest(t, http.MethodPost, "/api/file/write", map[string]interface{}{
			"path":     "gbk.txt",
			"content":  "你好😀",
			"encoding": "GBK",
		})
		withProjectCookie(req, env.ProjectDir)
		w := callHandler(ServeFileWrite, req)
		assertStatus(t, w, http.StatusBadRequest)
		assert.Contains(t, w.Body.String(), "EncodingEncodeFailed")

		// The file on disk is untouched.
		raw, err := os.ReadFile(filepath.Join(env.ProjectDir, "gbk.txt"))
		require.NoError(t, err)
		assert.Equal(t, "old", string(raw))
	})

	t.Run("UnknownEncodingRejected", func(t *testing.T) {
		env, teardown := setupTestEnv(t)
		defer teardown()
		createTestFile(t, env.ProjectDir, "a.txt", "old")

		req := newRequest(t, http.MethodPost, "/api/file/write", map[string]interface{}{
			"path":     "a.txt",
			"content":  "x",
			"encoding": "bogus",
		})
		withProjectCookie(req, env.ProjectDir)
		w := callHandler(ServeFileWrite, req)
		assertStatus(t, w, http.StatusBadRequest)
	})
}

// The encoding param on the absolute-path endpoint (?target=...) must behave
// the same as the project-relative one.
func TestGetFile_EncodingAbsolutePath(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	writeGBKFile(t, env.ProjectDir, "gbk.txt", "外部路径中文内容\n")

	abs := filepath.Join(env.ProjectDir, "gbk.txt")
	req := newRequest(t, http.MethodGet, "/api/fs/file?target="+url.QueryEscape(abs), nil)
	withProjectCookie(req, env.ProjectDir)
	w := callHandler(GetFile, req)
	assertOK(t, w)

	var fc FileContent
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &fc))
	assert.Equal(t, "外部路径中文内容\n", fc.Content)
	assert.Equal(t, "GB18030", fc.Encoding)
}

func TestGetFile_Encoding_UTF16RoundTrip(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	text := "你好\nworld\n"
	raw, err := filex.EncodeText(text, "UTF-16LE")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(env.ProjectDir, "u16.txt"), raw, 0o644))

	fc, w := getFileAs(t, env.ProjectDir, "u16.txt", "")
	assertOK(t, w)
	assert.Equal(t, text, fc.Content)
	assert.Equal(t, "UTF-16LE", fc.Encoding)

	// Saving back must keep the BOM, or re-opening (auto) reads it as UTF-8
	// mojibake.
	req := newRequest(t, http.MethodPost, "/api/file/write", map[string]interface{}{
		"path":     "u16.txt",
		"content":  text,
		"encoding": fc.Encoding,
	})
	withProjectCookie(req, env.ProjectDir)
	assertOK(t, callHandler(ServeFileWrite, req))

	fc2, w2 := getFileAs(t, env.ProjectDir, "u16.txt", "")
	assertOK(t, w2)
	assert.Equal(t, text, fc2.Content)
	assert.Equal(t, "UTF-16LE", fc2.Encoding)
}

func TestGetFile_Encoding_OneBadByteKeepsUTF8(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	body := "这是一个正常的中文UTF-8文件，用来测试一个坏字节的情况。\n"
	require.NoError(t, os.WriteFile(filepath.Join(env.ProjectDir, "bad.txt"), append([]byte(body), 0xB8), 0o644))

	fc, w := getFileAs(t, env.ProjectDir, "bad.txt", "")
	assertOK(t, w)
	assert.Equal(t, "UTF-8", fc.Encoding)
	assert.Contains(t, fc.Content, "这是一个正常的中文UTF-8文件")
}

func TestGetFile_Encoding_EmptyFileWindowReportsEncoding(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	createTestFile(t, env.ProjectDir, "empty.txt", "")

	fc, w := getFileAs(t, env.ProjectDir, "empty.txt", "lineStart=1&lineEnd=5")
	assertOK(t, w)
	assert.Equal(t, "UTF-8", fc.Encoding)
	assert.Equal(t, 0, fc.TotalLines)
}

func TestGetFile_Encoding_GBKWindowWithExplicitAndAuto(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	text := "第一行中文内容\n第二行中文内容\n"
	writeGBKFile(t, env.ProjectDir, "w.txt", text)

	auto, w := getFileAs(t, env.ProjectDir, "w.txt", "lineStart=1&lineEnd=1")
	assertOK(t, w)
	assert.Equal(t, "第一行中文内容", auto.Content)
	explicit, w2 := getFileAs(t, env.ProjectDir, "w.txt", "lineStart=2&lineEnd=2&encoding=gbk")
	assertOK(t, w2)
	assert.Equal(t, "第二行中文内容", explicit.Content)
	assert.Equal(t, "GBK", explicit.Encoding)
}

func TestTruncateTextBytes(t *testing.T) {
	// Short text is returned unchanged.
	assert.Equal(t, "abc", truncateTextBytes("abc", 10))
	// Over the limit: cut at a rune boundary, never inside a character.
	text := "你好世界" // 12 bytes, 3 per rune
	got := truncateTextBytes(text, 7)
	assert.Equal(t, "你好", got)
	assert.True(t, len(got) <= 7)
	assert.True(t, utf8.ValidString(got))
	// An exactly-fitting cut keeps the whole rune.
	assert.Equal(t, "你", truncateTextBytes(text, 3))
}
