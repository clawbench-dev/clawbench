package handler

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testPNG 生成一张小 PNG，用于上传测试。
func testPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

// multipartUploadRequest 构造一次 multipart 上传请求。
func multipartUploadRequest(t *testing.T, target, appID string, data []byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if appID != "" {
		if err := mw.WriteField("appId", appID); err != nil {
			t.Fatalf("write appId: %v", err)
		}
	}
	fw, err := mw.CreateFormFile("file", "a.png")
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := fw.Write(data); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}
	r := httptest.NewRequest(http.MethodPost, target, &body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	if appID != "" {
		// 带后台的平台接口只认应用令牌：测试里按表单里的 appId 签一个。
		r.Header.Set(appCapabilityHeader, issueTestToken(appID, "/tmp"))
	}
	return r
}

func uploadCapApp(t *testing.T, caps string) {
	t.Helper()
	_, reg := setupAppHost(t)
	manifest := `{"id":"up","name":"up","kind":"hosted","command":["true"]`
	if caps != "" {
		manifest += `,"capabilities":` + caps
	}
	manifest += `}`
	putApp(t, reg, "up", manifest)
}

// TestServeAppUpload_StoresByHashAndDedupes 确认落盘命名由内容决定，重复上传不堆副本。
func TestServeAppUpload_StoresByHashAndDedupes(t *testing.T) {
	uploadCapApp(t, `["file.upload"]`)
	data := testPNG(t)
	proj := t.TempDir()

	w := httptest.NewRecorder()
	r := multipartUploadTo(t, proj, data, "shot.png")
	testRouter(r).ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200 (%s)", w.Code, w.Body.String())
	}
	var first struct {
		Path    string `json:"path"`
		Size    int    `json:"size"`
		Deduped bool   `json:"deduped"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &first); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !strings.HasPrefix(first.Path, ".clawbench/uploads/") || !strings.HasSuffix(first.Path, ".png") {
		t.Fatalf("path %q is not a platform-assigned upload path", first.Path)
	}
	if first.Deduped {
		t.Fatalf("first upload must not be reported as deduped")
	}
	if first.Size != len(data) {
		t.Fatalf("size %d, want %d", first.Size, len(data))
	}
	stored, err := os.ReadFile(filepath.Join(proj, filepath.FromSlash(first.Path)))
	if err != nil {
		t.Fatalf("stored file: %v", err)
	}
	if !bytes.Equal(stored, data) {
		t.Fatalf("stored bytes differ from uploaded bytes")
	}

	// 同一份内容再传一次：路径相同、deduped=true、目录里仍只有一个文件。
	//
	// The token must be bound to the SAME project as the first upload. The
	// handler resolves the destination from the token's project, so a token
	// pointing at another directory (multipartUploadRequest hardcodes /tmp)
	// stores a second copy there and reports deduped=false — which passes only
	// on machines where a previous run already left that file in /tmp.
	w = httptest.NewRecorder()
	{
		r := multipartUploadTo(t, proj, data, "again.png")
		testRouter(r).ServeHTTP(w, r)
	}
	if w.Code != http.StatusOK {
		t.Fatalf("second upload: %d (%s)", w.Code, w.Body.String())
	}
	var second struct {
		Path    string `json:"path"`
		Deduped bool   `json:"deduped"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &second); err != nil {
		t.Fatalf("decode second: %v", err)
	}
	if second.Path != first.Path || !second.Deduped {
		t.Fatalf("second upload = %+v, want same path and deduped=true", second)
	}
	entries, err := os.ReadDir(filepath.Join(proj, ".clawbench", "uploads"))
	if err != nil {
		t.Fatalf("read uploads dir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("uploads dir has %d entries, want 1 (dedupe)", len(entries))
	}
}

// TestServeAppUpload_RejectsNonImage 确认按内容判断类型，文本冒充 .png 也不行。
func TestServeAppUpload_RejectsNonImage(t *testing.T) {
	uploadCapApp(t, `["file.upload"]`)
	w := httptest.NewRecorder()
	r := multipartUploadTo(t, t.TempDir(), []byte("not an image"), "evil.png")
	ServeAppUpload(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 (%s)", w.Code, w.Body.String())
	}
}

// TestServeAppUpload_RejectsOversized 确认单张 2MB 上限。
func TestServeAppUpload_RejectsOversized(t *testing.T) {
	uploadCapApp(t, `["file.upload"]`)
	w := httptest.NewRecorder()
	r := multipartUploadTo(t, t.TempDir(), make([]byte, appUploadMaxBytes+1), "big.png")
	testRouter(r).ServeHTTP(w, r)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d, want 413 (%s)", w.Code, w.Body.String())
	}
}

// TestServeAppUpload_RequiresCapability 确认没声明 file.upload 就传不了。
func TestServeAppUpload_RequiresCapability(t *testing.T) {
	uploadCapApp(t, `["chat.inject"]`)
	w := httptest.NewRecorder()
	ServeAppUpload(w, multipartUploadRequest(t, "/api/apps/_upload", "up", testPNG(t)))
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403 (%s)", w.Code, w.Body.String())
	}
}

// TestServeAppUploadByID_PathRoute 确认应用页面那条路径也能上传。
func TestServeAppUploadByID_PathRoute(t *testing.T) {
	_, reg := setupAppHost(t)
	frontendApp(t, reg, `["file.upload"]`)
	projectDir := t.TempDir()

	w := httptest.NewRecorder()
	ServeAppUploadByID(w, withProjectCookie(
		multipartUploadRequest(t, "/api/apps/lite/_upload", "", testPNG(t)), projectDir))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200 (%s)", w.Code, w.Body.String())
	}
}

// TestServeAppChatInject_WithFiles 确认上传后的路径能挂进待发送区。
func TestServeAppChatInject_WithFiles(t *testing.T) {
	uploadCapApp(t, `["file.upload","chat.inject"]`)

	w := httptest.NewRecorder()
	{
		r := multipartUploadRequest(t, "/api/apps/_upload", "up", testPNG(t))
		testRouter(r).ServeHTTP(w, r)
	}
	if w.Code != http.StatusOK {
		t.Fatalf("upload: %d (%s)", w.Code, w.Body.String())
	}
	var up struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &up); err != nil {
		t.Fatalf("decode upload: %v", err)
	}

	// 只有图片、没有文字也要放行：应用可能只想"把这张图给你看"。
	body := `{"text":"","files":[{"path":"` + up.Path + `"}]}`
	w = httptest.NewRecorder()
	backendReq("up", "/api/apps/_chat/inject", body)
	{
		r := backendReq("up", "/api/apps/_chat/inject", body)
		testRouter(r).ServeHTTP(w, r)
	}
	if w.Code != http.StatusOK {
		t.Fatalf("inject: %d (%s)", w.Code, w.Body.String())
	}
	var res struct {
		Files []string `json:"files"`
		Sent  bool     `json:"sent"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode inject: %v", err)
	}
	if len(res.Files) != 1 || res.Files[0] != up.Path {
		t.Fatalf("files = %v, want [%s]", res.Files, up.Path)
	}
	if res.Sent {
		t.Fatalf("inject must never send")
	}
}

// TestServeAppChatInject_RejectsUnsafeFiles 确认只接受平台分配的上传路径。
func TestServeAppChatInject_RejectsUnsafeFiles(t *testing.T) {
	uploadCapApp(t, `["file.upload","chat.inject"]`)
	projectDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projectDir, ".clawbench", "uploads"), 0o755); err != nil {
		t.Fatalf("mkdir uploads: %v", err)
	}
	// 一个真实存在但不在 uploads 下的图片：路径检查必须挡住它。
	outside := filepath.Join(projectDir, "secret.png")
	if err := os.WriteFile(outside, testPNG(t), 0o644); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	// 用户自己粘贴上传的文件保留原名，也在 uploads 目录里——应用不能引用它。
	if err := os.WriteFile(filepath.Join(projectDir, ".clawbench", "uploads", "image_1.png"), testPNG(t), 0o644); err != nil {
		t.Fatalf("write user upload: %v", err)
	}

	cases := []struct {
		name string
		path string
		want int
	}{
		{"outside uploads", "secret.png", http.StatusForbidden},
		{"traversal", ".clawbench/uploads/../../secret.png", http.StatusForbidden},
		{"absolute", "/etc/passwd", http.StatusForbidden},
		{"missing", ".clawbench/uploads/" + strings.Repeat("a", 64) + ".png", http.StatusBadRequest},
		{"user-pasted name", ".clawbench/uploads/image_1.png", http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"text":"hi","files":[{"path":"` + tc.path + `"}]}`
			w := httptest.NewRecorder()
			backendReq("up", "/api/apps/_chat/inject", body)
			{
				r := backendReq("up", "/api/apps/_chat/inject", body)
				testRouter(r).ServeHTTP(w, r)
			}
			if w.Code != tc.want {
				t.Fatalf("status %d, want %d (%s)", w.Code, tc.want, w.Body.String())
			}
		})
	}
}

// TestServeAppChatInject_RejectsTooManyFiles 确认一次最多 4 张。
func TestServeAppChatInject_RejectsTooManyFiles(t *testing.T) {
	uploadCapApp(t, `["chat.inject"]`)

	files := make([]string, 0, appInjectMaxFiles+1)
	for range appInjectMaxFiles + 1 {
		files = append(files, `{"path":".clawbench/uploads/x.png"}`)
	}
	body := `{"text":"hi","files":[` + strings.Join(files, ",") + `]}`
	w := httptest.NewRecorder()
	backendReq("up", "/api/apps/_chat/inject", body)
	{
		r := backendReq("up", "/api/apps/_chat/inject", body)
		testRouter(r).ServeHTTP(w, r)
	}
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 (%s)", w.Code, w.Body.String())
	}
}

// TestServeAppInvokeChatInject_WithFiles 确认纯前端应用那条代发路径同样带得动附件。
func TestServeAppInvokeChatInject_WithFiles(t *testing.T) {
	_, reg := setupAppHost(t)
	frontendApp(t, reg, `["file.upload","chat.inject"]`)
	projectDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projectDir, ".clawbench", "uploads"), 0o755); err != nil {
		t.Fatalf("mkdir uploads: %v", err)
	}
	name := strings.Repeat("b", 64) + ".png"
	if err := os.WriteFile(filepath.Join(projectDir, ".clawbench", "uploads", name), testPNG(t), 0o644); err != nil {
		t.Fatalf("write upload: %v", err)
	}

	r := httptest.NewRequest(http.MethodPost, "/api/apps/lite/invoke",
		strings.NewReader(`{"capability":"chat.inject","payload":{"text":"look","files":[{"path":".clawbench/uploads/`+name+`"}]}}`))
	r.Header.Set("Content-Type", "application/json")
	withProjectCookie(r, projectDir)
	w := httptest.NewRecorder()
	testRouter(r).ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200 (%s)", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `".clawbench/uploads/`+name+`"`) {
		t.Fatalf("response does not echo the file: %s", w.Body.String())
	}
}

// TestServeAppUpload_TokenRejectsMismatchedAppID 确认应用 A 的令牌不能替应用 B 上传。
//
// 与 decodePlatformRequest 的规则一致：令牌决定身份，表单里的 appId 只能
// 与它相同，不能覆盖它。
func TestServeAppUpload_TokenRejectsMismatchedAppID(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "app1", `{"id":"app1","name":"A","kind":"hosted","command":["./x"],"capabilities":["file.upload"]}`)
	putApp(t, reg, "app2", `{"id":"app2","name":"B","kind":"hosted","command":["./x"],"capabilities":["file.upload"]}`)

	r := multipartUploadRequest(t, "/api/apps/_upload", "app2", testPNG(t))
	r.Header.Set(appCapabilityHeader, appHost.Tokens.Issue("app1", "/tmp/proj"))
	w := httptest.NewRecorder()
	testRouter(r).ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403 (%s)", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "does not match") {
		t.Fatalf("body %q does not explain the mismatch", w.Body.String())
	}
}

// TestServeAppUpload_TokenWithMatchingAppID 确认令牌与表单 appId 一致时照常上传，
// 且落盘用的是令牌里绑定的项目（不是请求头自报的）。
func TestServeAppUpload_TokenWithMatchingAppID(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "app1", `{"id":"app1","name":"A","kind":"hosted","command":["./x"],"capabilities":["file.upload"]}`)
	projectDir := t.TempDir()

	r := multipartUploadRequest(t, "/api/apps/_upload", "app1", testPNG(t))
	r.Header.Set(appCapabilityHeader, appHost.Tokens.Issue("app1", projectDir))
	w := httptest.NewRecorder()
	appTokenAllowed(ServeAppUpload)(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200 (%s)", w.Code, w.Body.String())
	}
	entries, err := os.ReadDir(filepath.Join(projectDir, ".clawbench", "uploads"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("uploads = %v, err = %v; want exactly one stored file", entries, err)
	}
}
