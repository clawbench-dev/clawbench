package handler

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// multipartFieldsOnly 构造一个只有表单字段、没有文件的 multipart 请求。
func multipartFieldsOnly(t *testing.T, target string, fields map[string]string) *http.Request {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatalf("write field %s: %v", k, err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}
	r := httptest.NewRequest(http.MethodPost, target, &body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	return r
}

// TestServeAppUpload_RejectsBadRequestShape 覆盖请求本身不合法的那几条早退：
// 方法不对、不是 multipart、没有 appId、应用不存在、没有 file 字段。
func TestServeAppUpload_RejectsBadRequestShape(t *testing.T) {
	uploadCapApp(t, `["file.upload"]`)

	cases := []struct {
		name string
		req  func(t *testing.T) *http.Request
		want int
	}{
		{
			name: "wrong method",
			req: func(t *testing.T) *http.Request {
				return httptest.NewRequest(http.MethodGet, "/api/apps/_upload", http.NoBody)
			},
			want: http.StatusMethodNotAllowed,
		},
		{
			name: "not multipart",
			req: func(t *testing.T) *http.Request {
				r := httptest.NewRequest(http.MethodPost, "/api/apps/_upload", strings.NewReader(`{}`))
				r.Header.Set("Content-Type", "application/json")
				return r
			},
			want: http.StatusBadRequest,
		},
		{
			name: "missing appId",
			req: func(t *testing.T) *http.Request {
				return multipartFieldsOnly(t, "/api/apps/_upload", map[string]string{"appId": "  "})
			},
			want: http.StatusBadRequest,
		},
		{
			name: "unknown app",
			req: func(t *testing.T) *http.Request {
				return multipartFieldsOnly(t, "/api/apps/_upload", map[string]string{"appId": "nope"})
			},
			// 没有令牌的表单请求不认：带后台接口只接受凭令牌的调用，不回答
			// "这个应用在不在"。
			want: http.StatusForbidden,
		},
		{
			name: "missing file field",
			req: func(t *testing.T) *http.Request {
				return multipartFieldsOnly(t, "/api/apps/_upload", map[string]string{"appId": "up"})
			},
			want: http.StatusForbidden,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			{
				r := withProjectCookie(tc.req(t), t.TempDir())
				testRouter(r).ServeHTTP(w, r)
			}
			if w.Code != tc.want {
				t.Fatalf("status %d, want %d (%s)", w.Code, tc.want, w.Body.String())
			}
		})
	}
}

// TestServeAppUpload_RequiresProject 确认没有项目 cookie 时拒绝上传——
// 上传路径要落在某个项目里，缺归属不能猜。
func TestServeAppUpload_RequiresProject(t *testing.T) {
	uploadCapApp(t, `["file.upload"]`)

	w := httptest.NewRecorder()
	// 不带项目 cookie、也不带令牌：项目归属无从谈起，必须拒绝而不是写到某个默认目录。
	r := withoutToken(multipartUploadRequest(t, "/api/apps/_upload", "up", testPNG(t), "a.png"))
	testRouter(r).ServeHTTP(w, r)
	// 平台接口不接受没有登录态、也没有令牌的请求：项目归属无从谈起。
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403 without a project (%s)", w.Code, w.Body.String())
	}
}

// TestServeAppUpload_StoreFailureIsReported 确认落盘目录建不出来时报 500，
// 而不是当成上传成功。
func TestServeAppUpload_StoreFailureIsReported(t *testing.T) {
	uploadCapApp(t, `["file.upload"]`)
	projectDir := t.TempDir()
	// 用一个普通文件占住 .clawbench，MkdirAll 必然失败。
	if err := os.WriteFile(filepath.Join(projectDir, ".clawbench"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write blocker: %v", err)
	}

	w := httptest.NewRecorder()
	ServeAppUpload(w, withProjectCookie(
		multipartUploadRequest(t, "/api/apps/_upload", "up", testPNG(t), "a.png"), projectDir))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500 (%s)", w.Code, w.Body.String())
	}
}

// TestServeAppUploadByID_RejectsBadRequestShape 覆盖按路径上传那条入口的早退：
// 方法不对、应用不存在、不是 multipart。
func TestServeAppUploadByID_RejectsBadRequestShape(t *testing.T) {
	_, reg := setupAppHost(t)
	frontendApp(t, reg, `["file.upload"]`)

	cases := []struct {
		name string
		req  func(t *testing.T) *http.Request
		want int
	}{
		{
			name: "wrong method",
			req: func(t *testing.T) *http.Request {
				return httptest.NewRequest(http.MethodGet, "/api/apps/lite/_upload", http.NoBody)
			},
			want: http.StatusMethodNotAllowed,
		},
		{
			name: "unknown app",
			req: func(t *testing.T) *http.Request {
				return multipartFieldsOnly(t, "/api/apps/ghost/_upload", nil)
			},
			want: http.StatusNotFound,
		},
		{
			name: "not multipart",
			req: func(t *testing.T) *http.Request {
				r := httptest.NewRequest(http.MethodPost, "/api/apps/lite/_upload", strings.NewReader(`{}`))
				r.Header.Set("Content-Type", "text/plain")
				return r
			},
			want: http.StatusBadRequest,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			ServeAppUploadByID(w, withProjectCookie(tc.req(t), t.TempDir()))
			if w.Code != tc.want {
				t.Fatalf("status %d, want %d (%s)", w.Code, tc.want, w.Body.String())
			}
		})
	}
}

// TestServeAppChatInject_FileListEdges 覆盖附件列表的三条边界：没有项目归属、
// 同一条路径写两遍、空路径。
func TestServeAppChatInject_FileListEdges(t *testing.T) {
	uploadCapApp(t, `["file.upload","chat.inject"]`)
	projectDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projectDir, ".clawbench", "uploads"), 0o755); err != nil {
		t.Fatalf("mkdir uploads: %v", err)
	}
	name := strings.Repeat("c", 64) + ".png"
	if err := os.WriteFile(filepath.Join(projectDir, ".clawbench", "uploads", name), testPNG(t), 0o644); err != nil {
		t.Fatalf("write upload: %v", err)
	}
	rel := ".clawbench/uploads/" + name

	t.Run("no project cookie", func(t *testing.T) {
		body := `{"appId":"up","payload":{"text":"hi","files":[{"path":"` + rel + `"}]}}`
		w := httptest.NewRecorder()
		testRouter(appPlatformReq(t, "/api/apps/_chat/inject", body)).ServeHTTP(w, appPlatformReq(t, "/api/apps/_chat/inject", body))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status %d, want 400 (%s)", w.Code, w.Body.String())
		}
	})

	t.Run("duplicate path is collapsed", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := backendReqWithProject("up", projectDir, "/api/apps/_chat/inject",
			`{"text":"hi","files":[{"path":"`+rel+`"},{"path":"`+rel+`"}]}`)
		testRouter(r).ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status %d, want 200 (%s)", w.Code, w.Body.String())
		}
		if got := strings.Count(w.Body.String(), name); got != 1 {
			t.Fatalf("response lists the file %d times, want 1: %s", got, w.Body.String())
		}
	})

	t.Run("blank path", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := backendReqWithProject("up", projectDir, "/api/apps/_chat/inject",
			`{"text":"hi","files":[{"path":"   "}]}`)
		testRouter(r).ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status %d, want 400 (%s)", w.Code, w.Body.String())
		}
	})
}

// TestServeAppChatInject_RejectsSymlinkEscape 确认 uploads 里指向外部的符号链接
// 不算"平台分配的图片"：文件名合规也不能读。
func TestServeAppChatInject_RejectsSymlinkEscape(t *testing.T) {
	uploadCapApp(t, `["file.upload","chat.inject"]`)
	projectDir := t.TempDir()
	uploads := filepath.Join(projectDir, ".clawbench", "uploads")
	if err := os.MkdirAll(uploads, 0o755); err != nil {
		t.Fatalf("mkdir uploads: %v", err)
	}
	outside := filepath.Join(t.TempDir(), "secret.png")
	if err := os.WriteFile(outside, testPNG(t), 0o644); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	name := strings.Repeat("d", 64) + ".png"
	if err := os.Symlink(outside, filepath.Join(uploads, name)); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}

	w := httptest.NewRecorder()
	r := backendReqWithProject("up", projectDir, "/api/apps/_chat/inject", `{"text":"hi","files":[{"path":".clawbench/uploads/`+name+`"}]}`)
	testRouter(r).ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403 (%s)", w.Code, w.Body.String())
	}
}

// TestServeAppUpload_WithoutAppHost 确认托管没装配时两个入口都明确报 503，
// 而不是空指针或 404。
func TestServeAppUpload_WithoutAppHost(t *testing.T) {
	prev := AppHost()
	SetAppHost(nil)
	t.Cleanup(func() { SetAppHost(prev) })

	for name, fn := range map[string]http.HandlerFunc{
		"by query": ServeAppUpload,
		"by path":  ServeAppUploadByID,
	} {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := multipartUploadRequest(t, "/api/apps/_upload", "up", testPNG(t), "a.png")
			fn(w, withProjectCookie(r, t.TempDir()))
			if w.Code != http.StatusServiceUnavailable {
				t.Fatalf("status %d, want 503 (%s)", w.Code, w.Body.String())
			}
		})
	}
}

// TestServeAppUpload_MalformedMultipart 确认 multipart 头但内容坏掉时报 413
// 的"文件非法"，而不是把半个表单当成空表单继续往下走。
func TestServeAppUpload_MalformedMultipart(t *testing.T) {
	uploadCapApp(t, `["file.upload"]`)
	_, reg := setupAppHost(t)
	frontendApp(t, reg, `["file.upload"]`)

	malformed := func(target string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, target, strings.NewReader("this is not multipart"))
		r.Header.Set("Content-Type", "multipart/form-data; boundary=xyz")
		return r
	}

	cases := []struct {
		name string
		fn   http.HandlerFunc
		req  func(t *testing.T) *http.Request
	}{
		{"by query", ServeAppUpload, func(*testing.T) *http.Request { return malformed("/api/apps/_upload") }},
		{"by path", ServeAppUploadByID, func(*testing.T) *http.Request { return malformed("/api/apps/lite/_upload") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			tc.fn(w, withProjectCookie(tc.req(t), t.TempDir()))
			if w.Code != http.StatusRequestEntityTooLarge {
				t.Fatalf("status %d, want 413 (%s)", w.Code, w.Body.String())
			}
		})
	}
}

// TestServeAppUploadByID_MissingAppID 确认路径里没写应用 id 时是 404。
func TestServeAppUploadByID_MissingAppID(t *testing.T) {
	setupAppHost(t)

	w := httptest.NewRecorder()
	r := multipartUploadRequest(t, "/api/apps/_upload", "", testPNG(t), "a.png")
	ServeAppUploadByID(w, withProjectCookie(r, t.TempDir()))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404 (%s)", w.Code, w.Body.String())
	}
}

// TestServeAppUpload_UnwritableUploadDir 确认落盘失败时报 500 并带上原因，
// 而不是回一个不存在的路径。
func TestServeAppUpload_UnwritableUploadDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		// chmod only toggles the read-only attribute there; it does not deny
		// creating files inside the directory, so this path cannot be reached.
		t.Skip("POSIX directory permissions do not apply on Windows")
	}
	uploadCapApp(t, `["file.upload"]`)
	projectDir := t.TempDir()
	uploads := filepath.Join(projectDir, ".clawbench", "uploads")
	if err := os.MkdirAll(uploads, 0o755); err != nil {
		t.Fatalf("mkdir uploads: %v", err)
	}
	if err := os.Chmod(uploads, 0o500); err != nil {
		t.Fatalf("chmod uploads: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(uploads, 0o755) })

	w := httptest.NewRecorder()
	ServeAppUpload(w, withProjectCookie(
		multipartUploadRequest(t, "/api/apps/_upload", "up", testPNG(t), "a.png"), projectDir))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500 (%s)", w.Code, w.Body.String())
	}
}

// TestServeAppInvokeChatInject_RejectsEmpty 确认代发入口收到空内容时报 400：
// 没有文字也没有文件，塞进输入框只会让用户看到一条空消息。
func TestServeAppInvokeChatInject_RejectsEmpty(t *testing.T) {
	_, reg := setupAppHost(t)
	frontendApp(t, reg, `["chat.inject"]`)

	r := httptest.NewRequest(http.MethodPost, "/api/apps/lite/invoke",
		strings.NewReader(`{"capability":"chat.inject","payload":{"text":"  ","files":[]}}`))
	r.Header.Set("Content-Type", "application/json")
	withProjectCookie(r, t.TempDir())
	w := httptest.NewRecorder()
	testRouter(r).ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 (%s)", w.Code, w.Body.String())
	}
}
