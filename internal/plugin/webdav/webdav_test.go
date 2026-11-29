package webdav

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clawbench/internal/model"
)

// setConfig 把一份 WebDAV 配置塞进全局配置，并在测试结束时恢复。
func setConfig(t *testing.T, cfg model.WebDAVConfig) {
	t.Helper()
	prev := model.ConfigInstance.WebDAV
	model.ConfigInstance.WebDAV = cfg
	t.Cleanup(func() { model.ConfigInstance.WebDAV = prev })
}

// tempRoot 建一个临时共享根，里面放几个条目。
func tempRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "hello.txt"), "hi")
	mkdir(t, filepath.Join(root, "sub"))
	writeFile(t, filepath.Join(root, "sub", "inner.txt"), "inner")
	mkdir(t, filepath.Join(root, ".git"))
	writeFile(t, filepath.Join(root, ".git", "config"), "secret")
	writeFile(t, filepath.Join(root, ".env"), "API_KEY=x")
	return root
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
}

// doRequest 发一个请求给 handler，带可选凭据。
func doRequest(t *testing.T, method, target, user, pass string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, http.NoBody)
	if user != "" || pass != "" {
		req.SetBasicAuth(user, pass)
	}
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}

// enabledConfig 是"正常可用"的一份配置。
func enabledConfig(root string) model.WebDAVConfig {
	return model.WebDAVConfig{
		Enabled:  true,
		Root:     root,
		Username: "dav",
		Password: "s3cret",
		ReadOnly: true,
		Hide:     []string{".git", "node_modules", ".env", ".ssh", "config"},
	}
}

// 开关关着时，带正确凭据也进不来。
func TestHandler_DisabledRefusesEvenWithCredentials(t *testing.T) {
	root := tempRoot(t)
	cfg := enabledConfig(root)
	cfg.Enabled = false
	setConfig(t, cfg)

	rec := doRequest(t, "PROPFIND", "/dav/", "dav", "s3cret")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("got %d, want 403", rec.Code)
	}
}

// 开关开着但 root 是空：一个字节都不提供。这是"启用了 ≠ 暴露了"的保证。
func TestHandler_EmptyRootServesNothing(t *testing.T) {
	cfg := enabledConfig("")
	setConfig(t, cfg)

	rec := doRequest(t, "PROPFIND", "/dav/", "dav", "s3cret")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("got %d, want 403", rec.Code)
	}
}

// 相对路径的 root 视为未配置：它的落点取决于进程 CWD。
func TestHandler_RelativeRootIsRefused(t *testing.T) {
	cfg := enabledConfig("some/relative/dir")
	setConfig(t, cfg)

	rec := doRequest(t, "PROPFIND", "/dav/", "dav", "s3cret")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("got %d, want 403", rec.Code)
	}
}

// 没带凭据必须是 401 且带 realm，否则客户端不会弹输入框。
func TestHandler_UnauthorizedHasRealm(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, enabledConfig(root))

	rec := doRequest(t, "PROPFIND", "/dav/", "", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("got %d, want 401", rec.Code)
	}
	if realm := rec.Header().Get("WWW-Authenticate"); !strings.Contains(realm, "Basic") {
		t.Fatalf("WWW-Authenticate = %q, want a Basic challenge", realm)
	}
}

// 密码错也一样是 401。
func TestHandler_WrongPasswordRejected(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, enabledConfig(root))

	rec := doRequest(t, "PROPFIND", "/dav/", "dav", "wrong")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("got %d, want 401", rec.Code)
	}
}

// 只读模式下 PUT 被拒，且文件真的没被创建。
func TestHandler_ReadOnlyRefusesPut(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, enabledConfig(root))

	req := httptest.NewRequest(http.MethodPut, "/dav/new.txt", strings.NewReader("data"))
	req.SetBasicAuth("dav", "s3cret")
	rec := httptest.NewRecorder()
	handler(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("got %d, want 403", rec.Code)
	}
	if _, err := os.Stat(filepath.Join(root, "new.txt")); !os.IsNotExist(err) {
		t.Fatalf("file was created despite read-only mode")
	}
}

// 写模式打开后，PUT 能成功。这一条同时证明只读拦截不是"永远拦"。
func TestHandler_WritableAllowsPut(t *testing.T) {
	root := tempRoot(t)
	cfg := enabledConfig(root)
	cfg.ReadOnly = false
	setConfig(t, cfg)

	req := httptest.NewRequest(http.MethodPut, "/dav/new.txt", strings.NewReader("data"))
	req.SetBasicAuth("dav", "s3cret")
	rec := httptest.NewRecorder()
	handler(rec, req)

	if rec.Code != http.StatusCreated && rec.Code != http.StatusNoContent {
		t.Fatalf("got %d, want 201/204", rec.Code)
	}
	body, err := os.ReadFile(filepath.Join(root, "new.txt"))
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(body) != "data" {
		t.Fatalf("body = %q, want data", body)
	}
}

// 隐藏项对客户端而言必须是"不存在"（404），不能是 403——403 等于确认了它在那儿。
func TestHandler_HiddenReturnsNotFound(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, enabledConfig(root))

	for _, target := range []string{"/dav/.env", "/dav/.git/config"} {
		rec := doRequest(t, http.MethodGet, target, "dav", "s3cret")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s: got %d, want 404", target, rec.Code)
		}
	}
}

// 目录列表里也不能出现隐藏项。
func TestHandler_ListingOmitsHidden(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, enabledConfig(root))

	rec := doRequest(t, "PROPFIND", "/dav/", "dav", "s3cret")
	body := rec.Body.String()
	for _, hidden := range []string{".git", ".env"} {
		if strings.Contains(body, hidden) {
			t.Fatalf("listing leaked %q:\n%s", hidden, body)
		}
	}
	if !strings.Contains(body, "hello.txt") {
		t.Fatalf("listing is missing a visible file:\n%s", body)
	}
}

// 向上跳的路径一律拒绝，不能落到根外面去。
func TestCleanRequestPath_RejectsTraversal(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"/", "", true},
		{"", "", true},
		{"/hello.txt", "hello.txt", true},
		{"/sub/inner.txt", "sub/inner.txt", true},
		// path.Clean 会把 ".." 吃掉，剩下的必须还在根内
		{"/../etc/passwd", "etc/passwd", true},
		{"/sub/../../etc/passwd", "etc/passwd", true},
	}
	for _, c := range cases {
		got, ok := cleanRequestPath(c.in)
		if ok != c.ok || got != c.want {
			t.Fatalf("cleanRequestPath(%q) = (%q, %v), want (%q, %v)", c.in, got, ok, c.want, c.ok)
		}
	}
}

// 借符号链接逃出根目录必须失败。
func TestRootedFS_SymlinkEscapeRefused(t *testing.T) {
	root := tempRoot(t)
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "outside.txt"), "should not be visible")
	link := filepath.Join(root, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	fs := &rootedFS{root: root, hidden: map[string]bool{}}
	if _, err := fs.Stat(t.Context(), "/escape/outside.txt"); err == nil {
		t.Fatal("symlink escape was allowed")
	}
}

// 只读判定：只有读语义的方法放行。
func TestReadOnlyAllowed(t *testing.T) {
	allowed := []string{http.MethodGet, http.MethodHead, http.MethodOptions, "PROPFIND"}
	for _, m := range allowed {
		if !readOnlyAllowed(m) {
			t.Fatalf("%s should be allowed in read-only mode", m)
		}
	}
	denied := []string{http.MethodPut, http.MethodDelete, "MKCOL", "MOVE", "COPY", "PROPPATCH", "LOCK", "UNLOCK"}
	for _, m := range denied {
		if readOnlyAllowed(m) {
			t.Fatalf("%s should be refused in read-only mode", m)
		}
	}
}

// 半套凭据（只有用户名）时任何请求都进不来。
func TestAuthorized_RequiresBothHalves(t *testing.T) {
	req := httptest.NewRequest("PROPFIND", "/dav/", http.NoBody)
	req.SetBasicAuth("", "")
	cfg := model.WebDAVConfig{Enabled: true, Username: "dav", Password: ""}
	if authorized(req, cfg) {
		t.Fatal("empty password must not authenticate")
	}
	cfg = model.WebDAVConfig{Enabled: true, Username: "", Password: "s3cret"}
	if authorized(req, cfg) {
		t.Fatal("empty username must not authenticate")
	}
}

// 隐藏判断按路径分量匹配，且大小写不敏感。
func TestIsHiddenPath(t *testing.T) {
	hidden := hiddenNames(model.WebDAVConfig{Hide: []string{".git", "node_modules"}})
	// 大小写不敏感：Windows 与 macOS 默认卷都不区分，漏了它等于在那些
	// 平台上把 Node_Modules 换个大小写就绕过去。
	cases := map[string]bool{
		"":                           false,
		"hello.txt":                  false,
		"sub/inner.txt":              false,
		".git":                       true,
		".git/config":                true,
		"sub/.git/HEAD":              true,
		"../node_modules/x/index.js": true,
		"Node_Modules/x":             true,
		"sub/node_modules/pkg/a.js":  true,
		"sub/my-node_modules/a.js":   false,
	}
	for rel, want := range cases {
		if got := isHiddenPath(rel, hidden); got != want {
			t.Fatalf("isHiddenPath(%q) = %v, want %v", rel, got, want)
		}
	}
}

// 状态接口给出前端要显示的信息。
func TestServeStatus(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, enabledConfig(root))

	req := httptest.NewRequest(http.MethodGet, "/api/webdav/status", http.NoBody)
	rec := httptest.NewRecorder()
	serveStatus(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("got %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"root"`) || !strings.Contains(body, `"read_only"`) {
		t.Fatalf("unexpected body: %s", body)
	}
	if !strings.Contains(body, "dav/") {
		t.Fatalf("body is missing the mount path: %s", body)
	}
	// 用户名是公开信息（要填进挂载对话框），必须在响应里。
	if !strings.Contains(body, `"username":"dav"`) {
		t.Fatalf("status must report the username to mount with: %s", body)
	}
	// 用户自己设的密码绝不能出现在响应里：那个值对用户没有信息量，发出去只是
	// 多一处泄露面。只有服务器自动生成的才回显（下一条测试）。
	if strings.Contains(body, "s3cret") {
		t.Fatalf("status leaked the user's own password: %s", body)
	}
}

// 服务器自动生成的密码必须能从状态接口读到。
//
// 否则这个功能等于没开：密码是随机的，用户无法猜出它，也就没法把它填进访达 /
// 资源管理器的挂载对话框。这条测试钉住"自动生成 ⇒ 可读取"这一对关系。
func TestServeStatus_ExposesGeneratedPasswordOnly(t *testing.T) {
	root := tempRoot(t)
	cfg := enabledConfig(root)
	cfg.Password = "generated-by-server"
	cfg.PasswordAuto = true
	setConfig(t, cfg)

	req := httptest.NewRequest(http.MethodGet, "/api/webdav/status", http.NoBody)
	rec := httptest.NewRecorder()
	serveStatus(rec, req)

	var resp statusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v (body=%s)", err, rec.Body.String())
	}
	if resp.AutoPassword != "generated-by-server" {
		t.Fatalf("auto-generated password must be readable, got %q", resp.AutoPassword)
	}
	if !resp.HasPassword {
		t.Fatal("has_password must be true when both halves are set")
	}
}

// 用户改成自己的密码后，那个自动标记必须消失，值必须不再回显。
func TestServeStatus_HidesPasswordOnceUserSetsIt(t *testing.T) {
	root := tempRoot(t)
	cfg := enabledConfig(root)
	cfg.Password = "mine"
	cfg.PasswordAuto = false
	setConfig(t, cfg)

	req := httptest.NewRequest(http.MethodGet, "/api/webdav/status", http.NoBody)
	rec := httptest.NewRecorder()
	serveStatus(rec, req)

	if strings.Contains(rec.Body.String(), "mine") {
		t.Fatalf("a user-set password must never be echoed: %s", rec.Body.String())
	}
}

// 凭据不全时 has_password 为 false：界面靠它显示"开了但连不上"。
func TestServeStatus_ReportsMissingCredentials(t *testing.T) {
	root := tempRoot(t)
	cfg := enabledConfig(root)
	cfg.Password = ""
	setConfig(t, cfg)

	req := httptest.NewRequest(http.MethodGet, "/api/webdav/status", http.NoBody)
	rec := httptest.NewRecorder()
	serveStatus(rec, req)

	var resp statusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.HasPassword {
		t.Fatal("has_password must be false without a password")
	}
}
