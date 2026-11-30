package webdav

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clawbench/internal/model"
)

// 浏览器直接打开根目录要能看到文件列表，而不是协议层的 405。
func TestHandler_GETRootRendersListing(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, enabledConfig(root))

	rec := doRequest(t, http.MethodGet, "/dav/", model.DefaultWebDAVUsername, "s3cret")
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d, want 200 (body=%q)", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("Content-Type = %q, want text/html", ct)
	}
	body := rec.Body.String()
	for _, want := range []string{"hello.txt", `href="/dav/sub/"`, "sub/"} {
		if !strings.Contains(body, want) {
			t.Fatalf("listing is missing %q:\n%s", want, body)
		}
	}
	// 隐藏清单在列表里也必须生效。
	for _, hidden := range []string{".git", ".env"} {
		if strings.Contains(body, hidden) {
			t.Fatalf("listing leaked %q:\n%s", hidden, body)
		}
	}
}

// 子目录列表要带"上一级"入口，且地址是挂载点下的绝对路径。
func TestHandler_GETSubdirRendersListingWithParent(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, enabledConfig(root))

	rec := doRequest(t, http.MethodGet, "/dav/sub/", model.DefaultWebDAVUsername, "s3cret")
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d, want 200 (body=%q)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "inner.txt") {
		t.Fatalf("listing is missing inner.txt:\n%s", body)
	}
	if !strings.Contains(body, `href="/dav/"`) {
		t.Fatalf("listing is missing the parent link:\n%s", body)
	}
	// 父级链接不能是子目录自己。
	if strings.Contains(body, `href="/dav/sub/"`) {
		t.Fatalf("parent link points at the current directory:\n%s", body)
	}
}

// 目录地址不带尾部斜杠时先重定向，否则相对链接会落到上一级。
func TestHandler_GETDirectoryWithoutSlashRedirects(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, enabledConfig(root))

	rec := doRequest(t, http.MethodGet, "/dav/sub", model.DefaultWebDAVUsername, "s3cret")
	if rec.Code != http.StatusMovedPermanently {
		t.Fatalf("got %d, want 301", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/dav/sub/" {
		t.Fatalf("Location = %q, want /dav/sub/", loc)
	}
}

// 下载文件必须仍走协议层：列表页不能把文件内容吃掉。
func TestHandler_GETFileStillServesBytes(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, enabledConfig(root))

	rec := doRequest(t, http.MethodGet, "/dav/hello.txt", model.DefaultWebDAVUsername, "s3cret")
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d, want 200", rec.Code)
	}
	if got := rec.Body.String(); got != "hi" {
		t.Fatalf("body = %q, want the file contents", got)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Fatalf("Content-Type = %q, want text/plain", ct)
	}
}

// 不存在的目录仍是 404，不能被列表页兜成 200。
func TestHandler_GETMissingDirectoryIs404(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, enabledConfig(root))

	rec := doRequest(t, http.MethodGet, "/dav/nope/", model.DefaultWebDAVUsername, "s3cret")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("got %d, want 404", rec.Code)
	}
}

// 文件名不可信：列表页里必须转义，且链接要 URL 编码。
//
// The name has to be legal on Windows too: `<` and `>` are reserved there, so a
// file called `<b>bold.txt` cannot even be created and the test died before it
// reached the assertion. `&` and `'` are legal everywhere and still need HTML
// escaping.
func TestHandler_ListingEscapesNames(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, enabledConfig(root))
	writeFile(t, filepath.Join(root, "rock&roll's.txt"), "x")
	writeFile(t, filepath.Join(root, "a b#c.txt"), "x")

	rec := doRequest(t, http.MethodGet, "/dav/", model.DefaultWebDAVUsername, "s3cret")
	body := rec.Body.String()
	if strings.Contains(body, "rock&roll") {
		t.Fatalf("file name was not HTML-escaped:\n%s", body)
	}
	if !strings.Contains(body, "rock&amp;roll&#39;s.txt") {
		t.Fatalf("escaped file name is missing:\n%s", body)
	}
	if !strings.Contains(body, `href="/dav/a%20b%23c.txt"`) {
		t.Fatalf("file href is not URL-encoded:\n%s", body)
	}
}

// 隐藏目录里的子项在列表页同样不可见（Readdir 过滤的那一层）。
func TestHandler_ListingOmitsHiddenDirs(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, enabledConfig(root))
	writeFile(t, filepath.Join(root, "node_modules", "pkg", "index.js"), "x")

	rec := doRequest(t, http.MethodGet, "/dav/", model.DefaultWebDAVUsername, "s3cret")
	if body := rec.Body.String(); strings.Contains(body, "node_modules") {
		t.Fatalf("listing leaked node_modules:\n%s", body)
	}
}

// 空目录要给出明确说明，而不是一张空表。
func TestHandler_ListingEmptyDirectory(t *testing.T) {
	root := t.TempDir()
	setConfig(t, enabledConfig(root))

	rec := doRequest(t, http.MethodGet, "/dav/", model.DefaultWebDAVUsername, "s3cret")
	if rec.Code != http.StatusOK {
		t.Fatalf("got %d, want 200", rec.Code)
	}
	if body := rec.Body.String(); !strings.Contains(body, `class="empty"`) {
		t.Fatalf("empty directory has no placeholder:\n%s", body)
	}
}

// 大小换算：列表里不该出现 1048576 这种数字。
func TestHumanSize(t *testing.T) {
	cases := map[int64]string{
		0:          "0 B",
		1023:       "1023 B",
		1024:       "1.0 KB",
		1536:       "1.5 KB",
		1048576:    "1.0 MB",
		1073741824: "1.0 GB",
	}
	for n, want := range cases {
		if got := humanSize(n); got != want {
			t.Fatalf("humanSize(%d) = %q, want %q", n, got, want)
		}
	}
}

// 排序：目录在前，其余按名字（不区分大小写）。
func TestSortEntries_DirectoriesFirst(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"zzz", "Alpha"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"beta.txt", "Apple.txt"} {
		writeFile(t, filepath.Join(root, name), "x")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	infos := make([]os.FileInfo, 0, len(entries))
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		infos = append(infos, info)
	}
	sortEntries(infos)
	got := make([]string, len(infos))
	for i, info := range infos {
		got[i] = info.Name()
	}
	want := []string{"Alpha", "zzz", "Apple.txt", "beta.txt"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
}
