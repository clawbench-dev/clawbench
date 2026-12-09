package webdav

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// TestConditionalWriteWorkflow 覆盖一套完整的条件写流程：创建、回读、
// 乐观并发保护、带资源标签的 MOVE、Overwrite 语义与条件删除。
//
// 这些都是 RFC 4918 定义的标准语义，文件管理器和同步类客户端依赖它们做
// 安全的并发写；任一步不符合，条件请求就形同虚设。
func TestConditionalWriteWorkflow(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, writableConfig(root))

	const dir = "workflow"
	const a, b, c = dir + "/a.md", dir + "/b.md", dir + "/c.md"
	bodyA, bodyB := "revision A\n", "revision B\n"

	mustMkcol(t, dir)
	etagA := putCreate(t, a, bodyA)
	etagB := putCreate(t, b, bodyB)

	// 回读：ETag 必须是强标签，且 GET / PROPFIND / PUT 共用同一来源。
	if got := propfindETag(t, a); got != etagA {
		t.Fatalf("PROPFIND a etag = %q, want %q", got, etagA)
	}
	assertStrongETag(t, etagA)
	assertStrongETag(t, etagB)
	requireBody(t, root, a, bodyA)
	requireBody(t, root, b, bodyB)

	reject := func(step string, rec *httpResult) {
		t.Helper()
		if rec.code != http.StatusPreconditionFailed {
			t.Fatalf("%s: got %d, want 412; body=%s", step, rec.code, rec.body)
		}
	}

	// 已存在时 If-None-Match: * 必须失败，且不能覆盖原内容。
	t.Log("step: create-if-absent protection (PUT with If-None-Match: *)")
	reject("create-if-absent", putWith(t, a, bodyB, map[string]string{"If-None-Match": "*"}))
	requireBody(t, root, a, bodyA)

	// MOVE 的目标 ETag 不匹配必须 412，源和目标都不能动。
	t.Log("step: destination ETag protection (MOVE with tagged If)")
	reject("bad destination etag", moveWith(t, a, etagA, b, `"stale-etag"`))
	requireBody(t, root, a, bodyA)
	requireBody(t, root, b, bodyB)

	// Overwrite: F 且目标已存在：必须 412。
	t.Log("step: no-overwrite protection (MOVE with Overwrite: F)")
	reject("overwrite F", moveWith(t, a, etagA, b, ""))
	requireBody(t, root, a, bodyA)
	requireBody(t, root, b, bodyB)

	// 目标 ETag 匹配 + Overwrite: T：原子替换必须成功。
	t.Log("step: replacing target (MOVE with matching ETags)")
	rec := moveWith(t, a, etagA, b, etagB)
	if rec.code != http.StatusCreated && rec.code != http.StatusNoContent {
		t.Fatalf("matching ETags MOVE: got %d, want 201/204; body=%s", rec.code, rec.body)
	}
	requireBody(t, root, b, bodyA)
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(a))); !os.IsNotExist(err) {
		t.Fatalf("source still exists after MOVE: %v", err)
	}

	// DELETE 的 If-Match 不匹配必须 412。
	t.Log("step: deletion protection (DELETE with If-Match)")
	reject("bad delete etag", deleteWith(t, b, `"stale-etag"`))
	requireBody(t, root, b, bodyA)

	// Overwrite: F 且目标不存在：新建成功。
	t.Log("step: moving to absent target (MOVE with Overwrite: F)")
	rec = moveWith(t, b, etagA, c, "")
	if rec.code != http.StatusCreated && rec.code != http.StatusNoContent {
		t.Fatalf("move to absent: got %d, want 201/204; body=%s", rec.code, rec.body)
	}
	requireBody(t, root, c, bodyA)

	// 带正确 ETag 的 DELETE 必须成功。
	t.Log("step: conditional DELETE (DELETE with If-Match)")
	rec = deleteWith(t, c, propfindETag(t, c))
	if rec.code != http.StatusNoContent {
		t.Fatalf("matching DELETE: got %d, want 204; body=%s", rec.code, rec.body)
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(c))); !os.IsNotExist(err) {
		t.Fatalf("file still exists after DELETE: %v", err)
	}
}

type httpResult struct {
	code int
	body string
	etag string
}

func mustMkcol(t *testing.T, path string) {
	t.Helper()
	rec := doDAVRequest(t, "MKCOL", "/dav/"+path, "", nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("MKCOL %s: got %d, want 201; body=%s", path, rec.Code, rec.Body.String())
	}
}

func putCreate(t *testing.T, path, body string) string {
	t.Helper()
	rec := doDAVRequest(t, http.MethodPut, "/dav/"+path, body, map[string]string{"If-None-Match": "*"})
	if rec.Code != http.StatusCreated && rec.Code != http.StatusNoContent {
		t.Fatalf("create %s: got %d, want 201/204; body=%s", path, rec.Code, rec.Body.String())
	}
	etag := rec.Header().Get("ETag")
	assertStrongETag(t, etag)
	return etag
}

func putWith(t *testing.T, path, body string, headers map[string]string) *httpResult {
	t.Helper()
	rec := doDAVRequest(t, http.MethodPut, "/dav/"+path, body, headers)
	return &httpResult{code: rec.Code, body: rec.Body.String(), etag: rec.Header().Get("ETag")}
}

// moveWith 带上源 If-Match、目标资源标签与按目标 ETag 是否为空选择的
// Overwrite: T / F，对应 RFC 4918 的带条件 MOVE。
func moveWith(t *testing.T, src, srcETag, dst, dstETag string) *httpResult {
	t.Helper()
	headers := map[string]string{
		"Destination": "http://example.com/dav/" + dst,
		"If-Match":    srcETag,
		"Overwrite":   "F",
	}
	if dstETag != "" {
		headers["Overwrite"] = "T"
		headers["If"] = fmt.Sprintf(`<http://example.com/dav/%s> ([%s])`, dst, dstETag)
	}
	rec := doDAVRequest(t, "MOVE", "/dav/"+src, "", headers)
	return &httpResult{code: rec.Code, body: rec.Body.String(), etag: rec.Header().Get("ETag")}
}

func deleteWith(t *testing.T, path, etag string) *httpResult {
	t.Helper()
	rec := doDAVRequest(t, http.MethodDelete, "/dav/"+path, "",
		map[string]string{"If-Match": etag})
	return &httpResult{code: rec.Code, body: rec.Body.String(), etag: rec.Header().Get("ETag")}
}

func propfindETag(t *testing.T, path string) string {
	t.Helper()
	body := `<?xml version="1.0" encoding="utf-8" ?>` +
		`<D:propfind xmlns:D="DAV:"><D:prop><D:resourcetype/><D:getetag/>` +
		`<D:getcontentlength/></D:prop></D:propfind>`
	rec := doDAVRequest(t, "PROPFIND", "/dav/"+path, body, map[string]string{"Depth": "0"})
	if rec.Code != http.StatusMultiStatus {
		t.Fatalf("PROPFIND %s: got %d, want 207; body=%s", path, rec.Code, rec.Body.String())
	}
	re := regexp.MustCompile(`getetag[^>]*>([^<]+)<`)
	match := re.FindStringSubmatch(rec.Body.String())
	if match == nil {
		t.Fatalf("PROPFIND %s has no getetag: %s", path, rec.Body.String())
	}
	assertStrongETag(t, match[1])
	return match[1]
}

func requireBody(t *testing.T, root, path, want string) {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(body) != want {
		t.Fatalf("%s = %q, want %q", path, body, want)
	}
}
