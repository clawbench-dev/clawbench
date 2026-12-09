package webdav

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// 这个用例逐行复刻 VNote 同步后端 Initialize() 里的 capability probe
// （libs/vxcore/src/sync/webdav/webdav_sync_backend.cpp:495-570）。
// 任何一步不符合，VNote 都会把这个 WebDAV 端点判定为"不支持安全同步"。
func TestVNoteCapabilityProbe(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, writableConfig(root))

	// 探测文件写在自己的目录里，避免跟 tempRoot 的 hello.txt 混淆。
	const dir = "probe"
	const a, b, c = dir + "/a.md", dir + "/b.md", dir + "/c.md"
	bodyA, bodyB := "revision A\n", "revision B\n"

	mustMkcol(t, dir)
	etagA := vnotePutCreate(t, a, bodyA)
	etagB := vnotePutCreate(t, b, bodyB)

	// PROPFIND/GET 读回：ETag 必须是强标签，内容必须与写入一致。
	if got := vnotePropfindETag(t, a); got != etagA {
		t.Fatalf("PROPFIND a etag = %q, want %q", got, etagA)
	}
	assertStrongETag(t, etagA)
	assertStrongETag(t, etagB)
	vnoteRequireBody(t, root, a, bodyA)
	vnoteRequireBody(t, root, b, bodyB)

	reject := func(step string, rec *httpResult) {
		t.Helper()
		if rec.code != http.StatusPreconditionFailed {
			t.Fatalf("%s: got %d, want 412; body=%s", step, rec.code, rec.body)
		}
	}

	// create-if-absent：已存在时必须 412，且内容不能被覆盖。
	t.Log("step: create-if-absent protection (PUT with If-None-Match: *)")
	reject("create-if-absent", vnotePut(t, a, bodyB, map[string]string{"If-None-Match": "*"}))
	vnoteRequireBody(t, root, a, bodyA)

	// 目标 ETag 不匹配：MOVE 必须 412，源和目标都不能动。
	t.Log("step: destination ETag protection (MOVE with tagged If)")
	reject("bad destination etag", vnoteMove(t, a, etagA, b, `"vnote-invalid-etag"`))
	vnoteRequireBody(t, root, a, bodyA)
	vnoteRequireBody(t, root, b, bodyB)

	// Overwrite: F 且目标存在：必须 412。
	t.Log("step: no-overwrite protection (MOVE with Overwrite: F)")
	reject("overwrite F", vnoteMove(t, a, etagA, b, ""))
	vnoteRequireBody(t, root, a, bodyA)
	vnoteRequireBody(t, root, b, bodyB)

	// 目标 ETag 匹配 + Overwrite: T：必须成功，这就是 VNote 的原子替换。
	t.Log("step: replacing probe file (MOVE with matching ETags)")
	rec := vnoteMove(t, a, etagA, b, etagB)
	if rec.code != http.StatusCreated && rec.code != http.StatusNoContent {
		t.Fatalf("matching ETags MOVE: got %d, want 201/204; body=%s", rec.code, rec.body)
	}
	vnoteRequireBody(t, root, b, bodyA)
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(a))); !os.IsNotExist(err) {
		t.Fatalf("source still exists after MOVE: %v", err)
	}

	// 删除保护：If-Match 不匹配必须 412。
	t.Log("step: deletion protection (DELETE with If-Match)")
	reject("bad delete etag", vnoteDelete(t, b, `"vnote-invalid-etag"`))
	vnoteRequireBody(t, root, b, bodyA)

	// Overwrite: F 且目标不存在：应该新建成功。
	t.Log("step: moving probe file (MOVE with Overwrite: F)")
	rec = vnoteMove(t, b, etagA, c, "")
	if rec.code != http.StatusCreated && rec.code != http.StatusNoContent {
		t.Fatalf("move to absent: got %d, want 201/204; body=%s", rec.code, rec.body)
	}
	vnoteRequireBody(t, root, c, bodyA)

	// 带正确 ETag 的 DELETE 必须成功。
	t.Log("step: removing probe files (DELETE with If-Match)")
	rec = vnoteDelete(t, c, vnotePropfindETag(t, c))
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

func vnotePutCreate(t *testing.T, path, body string) string {
	t.Helper()
	rec := doDAVRequest(t, http.MethodPut, "/dav/"+path, body, map[string]string{"If-None-Match": "*"})
	if rec.Code != http.StatusCreated && rec.Code != http.StatusNoContent {
		t.Fatalf("create %s: got %d, want 201/204; body=%s", path, rec.Code, rec.Body.String())
	}
	etag := rec.Header().Get("ETag")
	assertStrongETag(t, etag)
	return etag
}

func vnotePut(t *testing.T, path, body string, headers map[string]string) *httpResult {
	t.Helper()
	rec := doDAVRequest(t, http.MethodPut, "/dav/"+path, body, headers)
	return &httpResult{code: rec.Code, body: rec.Body.String(), etag: rec.Header().Get("ETag")}
}

// vnoteMove 复刻 WebDavTransport::Move 的请求头：源 If-Match、目标 If 标签、
// 以及按目标 ETag 是否为空选择 Overwrite: T / F。
func vnoteMove(t *testing.T, src, srcETag, dst, dstETag string) *httpResult {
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

func vnoteDelete(t *testing.T, path, etag string) *httpResult {
	t.Helper()
	rec := doDAVRequest(t, http.MethodDelete, "/dav/"+path, "",
		map[string]string{"If-Match": etag})
	return &httpResult{code: rec.Code, body: rec.Body.String(), etag: rec.Header().Get("ETag")}
}

func vnotePropfindETag(t *testing.T, path string) string {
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

func vnoteRequireBody(t *testing.T, root, path, want string) {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(body) != want {
		t.Fatalf("%s = %q, want %q", path, body, want)
	}
}
