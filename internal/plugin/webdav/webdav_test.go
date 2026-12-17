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

	rec := doRequest(t, "PROPFIND", "/dav/", model.DefaultWebDAVUsername, "s3cret")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("got %d, want 403", rec.Code)
	}
}

// 开关开着但 root 是空：一个字节都不提供。这是"启用了 ≠ 暴露了"的保证。
func TestHandler_EmptyRootServesNothing(t *testing.T) {
	cfg := enabledConfig("")
	setConfig(t, cfg)

	rec := doRequest(t, "PROPFIND", "/dav/", model.DefaultWebDAVUsername, "s3cret")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("got %d, want 403", rec.Code)
	}
}

// 相对路径的 root 视为未配置：它的落点取决于进程 CWD。
func TestHandler_RelativeRootIsRefused(t *testing.T) {
	cfg := enabledConfig("some/relative/dir")
	setConfig(t, cfg)

	rec := doRequest(t, "PROPFIND", "/dav/", model.DefaultWebDAVUsername, "s3cret")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("got %d, want 403", rec.Code)
	}
}

// 没带凭据必须是 401 且带 realm，否则客户端不会弹输入框。
//
// realm 后面不能跟 charset：Windows 的 WebDAV 客户端解析不了它，会把整个
// 挑战当成不可用，直接报「文件夹无效」（实测）。
func TestHandler_UnauthorizedHasRealm(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, enabledConfig(root))

	rec := doRequest(t, "PROPFIND", "/dav/", "", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("got %d, want 401", rec.Code)
	}
	want := `Basic realm="ClawBench WebDAV"`
	if got := rec.Header().Get("WWW-Authenticate"); got != want {
		t.Fatalf("WWW-Authenticate = %q, want %q", got, want)
	}
}

// OPTIONS 必须允许匿名：Windows 的资源管理器先匿名探测能力，拿到 401 就不再
// 带着凭据重试，于是挂载失败。匿名 OPTIONS 只暴露 Allow / DAV 级别。
func TestHandler_OptionsIsAnonymous(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, enabledConfig(root))

	rec := doRequest(t, http.MethodOptions, "/dav/", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d, want 200", rec.Code)
	}
	if dav := rec.Header().Get("DAV"); !strings.Contains(dav, "1") {
		t.Fatalf("DAV = %q, want a WebDAV capability advert", dav)
	}
	if via := rec.Header().Get("MS-Author-Via"); via != "DAV" {
		t.Fatalf("MS-Author-Via = %q, want DAV", via)
	}
}

// 放行 OPTIONS 不等于放行读取：PROPFIND 仍然要凭据。
func TestHandler_OptionsExemptionDoesNotLeakContent(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, enabledConfig(root))

	rec := doRequest(t, "PROPFIND", "/dav/", "", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("PROPFIND without credentials: got %d, want 401", rec.Code)
	}
}

// OPTIONS 的能力声明必须和真实权限一致。
//
// 两个方向都是实际会坏事的：
//
//   - 可写时目录没报 PUT / MKCOL（x/net 上游对目录的固定清单就是这样），
//     Windows 资源管理器会把整个共享判成只读盘——新建文件、新建文件夹、
//     拖拽上传全部不可用，而服务器其实接受这些请求。
//   - 只读时报了 DELETE / MOVE / PROPPATCH，客户端会照着去做，然后一直收到
//     403 重试。
func TestHandler_OptionsAdvertisesActualCapabilities(t *testing.T) {
	root := tempRoot(t)

	cases := []struct {
		name     string
		readOnly bool
		target   string
		want     []string
		notWant  []string
	}{
		{
			name:    "writable directory",
			target:  "/dav/",
			want:    []string{"PUT", "MKCOL", "DELETE", "MOVE", "PROPPATCH", "PROPFIND"},
			notWant: nil,
		},
		{
			name:   "writable file",
			target: "/dav/hello.txt",
			want:   []string{"GET", "HEAD", "PUT", "DELETE", "COPY", "MOVE"},
		},
		{
			// 新建之前的探测：目标还不存在，要能报出创建它的方法。
			name:   "writable path that does not exist yet",
			target: "/dav/fresh.txt",
			want:   []string{"PUT", "MKCOL"},
		},
		{
			name:     "read-only directory",
			readOnly: true,
			target:   "/dav/",
			want:     []string{"OPTIONS", "GET", "HEAD", "PROPFIND"},
			notWant:  []string{"PUT", "MKCOL", "DELETE", "MOVE", "COPY", "PROPPATCH"},
		},
		{
			name:     "read-only file",
			readOnly: true,
			target:   "/dav/hello.txt",
			want:     []string{"GET", "HEAD", "PROPFIND"},
			notWant:  []string{"PUT", "DELETE", "MOVE", "PROPPATCH"},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := enabledConfig(root)
			cfg.ReadOnly = c.readOnly
			setConfig(t, cfg)

			rec := doRequest(t, http.MethodOptions, c.target, model.DefaultWebDAVUsername, "s3cret")
			if rec.Code != http.StatusOK {
				t.Fatalf("got %d, want 200", rec.Code)
			}
			allow := rec.Header().Get("Allow")
			for _, m := range c.want {
				if !strings.Contains(allow, m) {
					t.Errorf("Allow %q is missing %s", allow, m)
				}
			}
			for _, m := range c.notWant {
				if strings.Contains(allow, m) {
					t.Errorf("Allow %q must not advertise %s in read-only mode", allow, m)
				}
			}
			// 客户端靠这两个头认出这是 WebDAV，任何分支都不能省。
			if dav := rec.Header().Get("DAV"); !strings.Contains(dav, "1") {
				t.Errorf("DAV = %q, want a compliance class", dav)
			}
			if via := rec.Header().Get("MS-Author-Via"); via != "DAV" {
				t.Errorf("MS-Author-Via = %q, want DAV", via)
			}
		})
	}
}

// 密码错也一样是 401。
func TestHandler_WrongPasswordRejected(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, enabledConfig(root))

	rec := doRequest(t, "PROPFIND", "/dav/", model.DefaultWebDAVUsername, "wrong")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("got %d, want 401", rec.Code)
	}
}

// 只读模式下 PUT 被拒，且文件真的没被创建。
func TestHandler_ReadOnlyRefusesPut(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, enabledConfig(root))

	req := httptest.NewRequest(http.MethodPut, "/dav/new.txt", strings.NewReader("data"))
	req.SetBasicAuth(model.DefaultWebDAVUsername, "s3cret")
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
	req.SetBasicAuth(model.DefaultWebDAVUsername, "s3cret")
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
		rec := doRequest(t, http.MethodGet, target, model.DefaultWebDAVUsername, "s3cret")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s: got %d, want 404", target, rec.Code)
		}
	}
}

// 目录列表里也不能出现隐藏项。
func TestHandler_ListingOmitsHidden(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, enabledConfig(root))

	rec := doRequest(t, "PROPFIND", "/dav/", model.DefaultWebDAVUsername, "s3cret")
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
	cfg := model.WebDAVConfig{Enabled: true, Password: ""}
	if authorized(req, cfg) {
		t.Fatal("empty password must not authenticate")
	}
	// 用户名不匹配同样拒绝。
	req2 := httptest.NewRequest("PROPFIND", "/dav/", http.NoBody)
	req2.SetBasicAuth("someone-else", "s3cret")
	if authorized(req2, model.WebDAVConfig{Enabled: true, Password: "s3cret"}) {
		t.Fatal("a wrong username must not authenticate")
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

// 状态接口给出前端要显示的信息：挂载地址、固定的用户名、当前密码。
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
	// 用户名要填进挂载对话框，必须在响应里；它是固定的，不随配置变化。
	if !strings.Contains(body, `"username":"`+model.DefaultWebDAVUsername+`"`) {
		t.Fatalf("status must report the fixed username: %s", body)
	}
	// 密码也要在响应里：设置页的用途就是让用户把它复制到挂载对话框。
	if !strings.Contains(body, `"password":"s3cret"`) {
		t.Fatalf("status must report the password to copy: %s", body)
	}
}

// 自动生成的密码必须能被读到，并带上来源标记。
//
// 否则这个功能等于没开：密码是随机的，用户无法猜出它，也就没法把它填进访达 /
// 资源管理器的挂载对话框。
func TestServeStatus_ReportsGeneratedPasswordAndSource(t *testing.T) {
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
	if resp.Password != "generated-by-server" {
		t.Fatalf("generated password must be readable, got %q", resp.Password)
	}
	if !resp.PasswordAuto {
		t.Fatal("password_auto must be true for a server-generated password")
	}
	if !resp.HasPassword {
		t.Fatal("has_password must be true when a password is set")
	}
}

// 用户自己设的密码同样要能复制，但来源标记必须是 false（界面靠它显示
// 「我自己设的」而不是「自动生成」）。
func TestServeStatus_ReportsUserPasswordWithoutAutoFlag(t *testing.T) {
	root := tempRoot(t)
	cfg := enabledConfig(root)
	cfg.Password = "mine"
	cfg.PasswordAuto = false
	setConfig(t, cfg)

	req := httptest.NewRequest(http.MethodGet, "/api/webdav/status", http.NoBody)
	rec := httptest.NewRecorder()
	serveStatus(rec, req)

	var resp statusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v (body=%s)", err, rec.Body.String())
	}
	if resp.Password != "mine" {
		t.Fatalf("a user-set password must be copyable, got %q", resp.Password)
	}
	if resp.PasswordAuto {
		t.Fatal("password_auto must be false for a user-set password")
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
