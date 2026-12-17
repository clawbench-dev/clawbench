package webdav

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"clawbench/internal/model"

	"golang.org/x/net/webdav"
)

var testPathSeq atomic.Int64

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

	mkdir(t, root+"/win")
	// 锁表是进程级的，并发跑包内其它测试也不能撞同名路径。
	target := "/dav/win/real-" + strconv.FormatInt(testPathSeq.Add(1), 10) + ".bin"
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

	dir := "d-" + strconv.FormatInt(testPathSeq.Add(1), 10)
	mkdir(t, root+"/"+dir+"/sub")
	for _, p := range []string{"/dav/" + dir + "/file.txt", "/dav/" + dir + "/other.txt", "/dav/" + dir + "/sub/deep.txt"} {
		davReq(t, http.MethodPut, p, strings.NewReader("x"), nil)
	}
	rec := davReq(t, "LOCK", "/dav/"+dir+"/file.txt", strings.NewReader(lockBody), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("LOCK file: got %d", rec.Code)
	}
	for _, p := range []string{"/dav/" + dir + "/other.txt", "/dav/" + dir + "/sub/deep.txt"} {
		if r := davReq(t, "LOCK", p, strings.NewReader(lockBody), nil); r.Code != http.StatusOK {
			t.Fatalf("LOCK %s: got %d", p, r.Code)
		}
	}

	if rec := davReq(t, http.MethodDelete, "/dav/"+dir+"/file.txt", nil, map[string]string{"If": "(<" + lockToken(rec) + ">)"}); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE: got %d", rec.Code)
	}
	if rec := davReq(t, http.MethodPut, "/dav/"+dir+"/file.txt", strings.NewReader("y"), nil); rec.Code >= 400 {
		t.Fatalf("PUT deleted path: got %d, lock should be gone", rec.Code)
	}
	for _, p := range []string{"/dav/" + dir + "/other.txt", "/dav/" + dir + "/sub/deep.txt"} {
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

	target := "/dav/held-" + strconv.FormatInt(testPathSeq.Add(1), 10) + ".txt"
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

// 账本的反向索引必须跟着 Create/Unlock 走：Unlock 成功清掉 byRoot/byTok
// 两条记录，未知令牌不 panic、也不留下残影。释放后 byTok 里不应还留着它。
func TestDeleteReleasingLS_TokenIndexTracksUnlock(t *testing.T) {
	ls := newDeleteReleasingLS()
	now := time.Now()
	tok, err := ls.Create(now, webdav.LockDetails{Root: "/a/b.txt", Duration: -1, ZeroDepth: true})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	ls.mu.Lock()
	if got := ls.byTok[tok]; got != "/a/b.txt" {
		t.Fatalf("byTok[%q] = %q, want /a/b.txt", tok, got)
	}
	if _, ok := ls.byRoot["/a/b.txt"][tok]; !ok {
		t.Fatalf("byRoot missing token %q", tok)
	}
	ls.mu.Unlock()

	// 未知令牌（例如已被别的路径释放）：Unlock 返回 ErrNoSuchLock，账本不变。
	if err := ls.Unlock(now, "no-such-token"); err == nil {
		t.Fatal("unlock of unknown token must error")
	}

	if err := ls.Unlock(now, tok); err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if _, ok := ls.byTok[tok]; ok {
		t.Fatalf("byTok still has %q after Unlock", tok)
	}
	if _, ok := ls.byRoot["/a/b.txt"]; ok {
		t.Fatalf("byRoot still has root after last token unlocked: %v", ls.byRoot)
	}
}

// 临时锁（x/net 对无 If 头的 PUT/MKCOL/COPY 请求建的那种）即使不带 Duration
// 也在索引里，Unlock 能 O(1) 把它清掉，不会让账本只增不减。
func TestDeleteReleasingLS_TemporaryLockIsIndexedAndCleared(t *testing.T) {
	ls := newDeleteReleasingLS()
	now := time.Now()
	tok, err := ls.Create(now, webdav.LockDetails{Root: "/tmp.txt", Duration: 30 * time.Second, ZeroDepth: true})
	if err != nil {
		t.Fatalf("Create temp: %v", err)
	}
	ls.mu.Lock()
	if ls.byTok[tok] != "/tmp.txt" {
		t.Fatalf("temp lock not indexed: byTok=%v", ls.byTok)
	}
	if _, ok := ls.byRoot["/tmp.txt"][tok]; !ok {
		t.Fatalf("temp lock missing from byRoot")
	}
	ls.mu.Unlock()
	if err := ls.Unlock(now, tok); err != nil {
		t.Fatalf("Unlock temp: %v", err)
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if len(ls.byTok) != 0 || len(ls.byRoot) != 0 {
		t.Fatalf("bookkeeping leaked after temp unlock: %v / %v", ls.byTok, ls.byRoot)
	}
}
