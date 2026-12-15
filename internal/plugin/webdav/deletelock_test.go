package webdav

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clawbench/internal/model"
)

const lockBody = `<?xml version="1.0" encoding="utf-8" ?>
<D:lockinfo xmlns:D="DAV:">
  <D:lockscope><D:exclusive/></D:lockscope>
  <D:locktype><D:write/></D:locktype>
  <D:owner><D:href>windows</D:href></D:owner>
</D:lockinfo>`

func davReq(t *testing.T, method, target string, body io.Reader, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, body)
	req.SetBasicAuth(model.DefaultWebDAVUsername, "s3cret")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}

// Windows 资源管理器上传：PUT 空文件 → LOCK → DELETE → PUT 真内容。
// x/net 的 DELETE 不会清锁，旧实现里最后一步恒 423 直到进程重启。
func TestHandler_DeleteReleasesLockSoPutSucceeds(t *testing.T) {
	root := tempRoot(t)
	cfg := enabledConfig(root)
	cfg.ReadOnly = false
	setConfig(t, cfg)

	const target = "/dav/win/real.bin"
	mkdir(t, root+"/win")
	if rec := davReq(t, http.MethodPut, target, strings.NewReader(""), nil); rec.Code != http.StatusCreated {
		t.Fatalf("PUT empty: got %d", rec.Code)
	}
	locked := davReq(t, "LOCK", target, strings.NewReader(lockBody), nil)
	if locked.Code != http.StatusOK && locked.Code != http.StatusCreated {
		t.Fatalf("LOCK: got %d body=%s", locked.Code, locked.Body.String())
	}
	if rec := davReq(t, http.MethodDelete, target, nil, map[string]string{"If": "(<" + lockToken(locked) + ">)"}); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE: got %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := davReq(t, http.MethodPut, target, strings.NewReader("real content"), nil); rec.Code != http.StatusCreated {
		t.Fatalf("PUT after DELETE: got %d, lock survived DELETE; body=%s", rec.Code, rec.Body.String())
	}
}

// DELETE 只清被删资源及其后代上的锁；兄弟路径和上级目录上的锁不受影响。
func TestHandler_DeleteOnlyReleasesLocksUnderDeletedPath(t *testing.T) {
	root := tempRoot(t)
	cfg := enabledConfig(root)
	cfg.ReadOnly = false
	setConfig(t, cfg)

	mkdir(t, root+"/d/sub")
	for _, p := range []string{"/dav/d/file.txt", "/dav/d/other.txt", "/dav/d/sub/deep.txt"} {
		davReq(t, http.MethodPut, p, strings.NewReader("x"), nil)
	}
	rec := davReq(t, "LOCK", "/dav/d/file.txt", strings.NewReader(lockBody), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("LOCK file: got %d", rec.Code)
	}
	for _, p := range []string{"/dav/d/other.txt", "/dav/d/sub/deep.txt"} {
		if r := davReq(t, "LOCK", p, strings.NewReader(lockBody), nil); r.Code != http.StatusOK {
			t.Fatalf("LOCK %s: got %d", p, r.Code)
		}
	}

	if rec := davReq(t, http.MethodDelete, "/dav/d/file.txt", nil, map[string]string{"If": "(<" + lockToken(rec) + ">)"}); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE: got %d", rec.Code)
	}
	if rec := davReq(t, http.MethodPut, "/dav/d/file.txt", strings.NewReader("y"), nil); rec.Code >= 400 {
		t.Fatalf("PUT deleted path: got %d, lock should be gone", rec.Code)
	}
	for _, p := range []string{"/dav/d/other.txt", "/dav/d/sub/deep.txt"} {
		if rec := davReq(t, http.MethodPut, p, strings.NewReader("y"), nil); rec.Code != http.StatusLocked {
			t.Fatalf("PUT %s: got %d, want 423 (sibling lock must stay)", p, rec.Code)
		}
	}
}

// 别的客户端持有锁时 DELETE 被 423 挡下，锁必须还在（不能因为失败顺手清掉）。
func TestHandler_FailedDeleteKeepsLock(t *testing.T) {
	root := tempRoot(t)
	cfg := enabledConfig(root)
	cfg.ReadOnly = false
	setConfig(t, cfg)

	const target = "/dav/held.txt"
	davReq(t, http.MethodPut, target, strings.NewReader("x"), nil)
	rec := davReq(t, "LOCK", target, strings.NewReader(lockBody), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("LOCK: got %d", rec.Code)
	}
	token := strings.Trim(rec.Header().Get("Lock-Token"), "<>")
	if rec := davReq(t, http.MethodDelete, target, nil, nil); rec.Code != http.StatusLocked {
		t.Fatalf("DELETE without token: got %d, want 423", rec.Code)
	}
	if rec := davReq(t, http.MethodPut, target, strings.NewReader("y"), nil); rec.Code != http.StatusLocked {
		t.Fatalf("PUT after failed DELETE: got %d, want 423", rec.Code)
	}
	// 带令牌的 DELETE 成功后锁才释放。
	if rec := davReq(t, http.MethodDelete, target, nil, map[string]string{"If": "(<" + token + ">)"}); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE with token: got %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := davReq(t, http.MethodPut, target, strings.NewReader("y"), nil); rec.Code != http.StatusCreated {
		t.Fatalf("PUT after token DELETE: got %d", rec.Code)
	}
}

func lockToken(rec *httptest.ResponseRecorder) string {
	return strings.Trim(rec.Header().Get("Lock-Token"), "<>")
}
