package webdav

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"golang.org/x/net/webdav"
)

// stubLockSystem 记录 Confirm 的委托情况：etagLockSystem 必须把锁令牌条件原样
// 转发给内层，只自己处理 ETag 条件。
type stubLockSystem struct {
	confirmCalls int
	conditions   []webdav.Condition
	releaseCalls int
}

func (s *stubLockSystem) Confirm(_ time.Time, _, _ string, conditions ...webdav.Condition) (func(), error) {
	s.confirmCalls++
	s.conditions = conditions
	return func() { s.releaseCalls++ }, nil
}

func (s *stubLockSystem) Create(time.Time, webdav.LockDetails) (string, error) {
	return "stub-token", nil
}

func (s *stubLockSystem) Refresh(time.Time, string, time.Duration) (webdav.LockDetails, error) {
	return webdav.LockDetails{}, nil
}

func (s *stubLockSystem) Unlock(time.Time, string) error { return nil }

func newETagLockSystem(t *testing.T, root string, inner webdav.LockSystem) *etagLockSystem {
	t.Helper()
	return &etagLockSystem{LockSystem: inner, fs: &rootedFS{root: root}}
}

// 只有锁令牌的条件整条委托给内层，release 也必须透传。
func TestETagLockSystem_TokenOnlyDelegates(t *testing.T) {
	root := tempRoot(t)
	inner := &stubLockSystem{}
	ls := newETagLockSystem(t, root, inner)
	token := webdav.Condition{Token: "opaquelocktoken:abc"}

	release, err := ls.Confirm(time.Now(), "/hello.txt", "", token)
	if err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	if release == nil {
		t.Fatal("release is nil")
	}
	if inner.confirmCalls != 1 || len(inner.conditions) != 1 || inner.conditions[0] != token {
		t.Fatalf("inner Confirm calls=%d conditions=%v, want one token condition", inner.confirmCalls, inner.conditions)
	}
	release()
	if inner.releaseCalls != 1 {
		t.Fatalf("release was not forwarded to inner lock system")
	}
}

// ETag 与令牌混合时，ETag 由本层判定，令牌仍要转给内层。
func TestETagLockSystem_MixedConditionsKeepTokens(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, writableConfig(root))
	etag := doDAVRequest(t, http.MethodGet, "/dav/hello.txt", "", nil).Header().Get("ETag")
	assertStrongETag(t, etag)

	inner := &stubLockSystem{}
	ls := newETagLockSystem(t, root, inner)
	token := webdav.Condition{Token: "opaquelocktoken:abc"}

	release, err := ls.Confirm(time.Now(), "/hello.txt", "", webdav.Condition{ETag: etag}, token)
	if err != nil || release == nil {
		t.Fatalf("Confirm: release-nil=%t err=%v", release == nil, err)
	}
	if inner.confirmCalls != 1 || len(inner.conditions) != 1 || inner.conditions[0] != token {
		t.Fatalf("inner got %v, want only the token condition", inner.conditions)
	}
}

// name0 为空时按 RFC 用 name1（请求 URI）解析 ETag 条件。
func TestETagLockSystem_EmptyName0UsesName1(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, writableConfig(root))
	etag := doDAVRequest(t, http.MethodGet, "/dav/hello.txt", "", nil).Header().Get("ETag")

	inner := &stubLockSystem{}
	ls := newETagLockSystem(t, root, inner)
	release, err := ls.Confirm(time.Now(), "", "/hello.txt", webdav.Condition{ETag: etag})
	if err != nil || release == nil {
		t.Fatalf("Confirm: release-nil=%t err=%v", release == nil, err)
	}
	if inner.confirmCalls != 0 {
		t.Fatalf("ETag-only condition must not consult the inner lock system")
	}
}

// x/net 的 confirmLocks 把 If 头资源标签（剥离前缀后）当作 name0 传进来。
// 钉住这一点：即使 name1 指向另一个文件，ETag 条件也必须只按 name0 判定。
func TestETagLockSystem_ETagUsesTaggedName0(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, writableConfig(root))
	etagB := doDAVRequest(t, http.MethodPut, "/dav/b.md", "B", nil).Header().Get("ETag")
	assertStrongETag(t, etagB)

	ls := newETagLockSystem(t, root, &stubLockSystem{})
	release, err := ls.Confirm(time.Now(), "/b.md", "/hello.txt", webdav.Condition{ETag: etagB})
	if err != nil || release == nil {
		t.Fatalf("Confirm: release-nil=%t err=%v", release == nil, err)
	}
}

// Not 条件在目标不存在时成立，不需要内层锁系统参与。
func TestETagLockSystem_NotConditionOnMissingResource(t *testing.T) {
	root := tempRoot(t)
	inner := &stubLockSystem{}
	ls := newETagLockSystem(t, root, inner)

	release, err := ls.Confirm(time.Now(), "/missing.txt", "", webdav.Condition{Not: true, ETag: `"anything"`})
	if err != nil || release == nil {
		t.Fatalf("Confirm: release-nil=%t err=%v", release == nil, err)
	}
	if inner.confirmCalls != 0 {
		t.Fatalf("Not-on-missing must not consult the inner lock system")
	}
}

// Not 条件在目标存在且标签匹配时必须失败，否则「不影响同步」的写会放行。
func TestETagLockSystem_NotConditionFailsOnMatch(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, writableConfig(root))
	etag := doDAVRequest(t, http.MethodGet, "/dav/hello.txt", "", nil).Header().Get("ETag")

	ls := newETagLockSystem(t, root, &stubLockSystem{})
	_, err := ls.Confirm(time.Now(), "/hello.txt", "", webdav.Condition{Not: true, ETag: etag})
	if !errors.Is(err, webdav.ErrConfirmationFailed) {
		t.Fatalf("Confirm error = %v, want ErrConfirmationFailed", err)
	}
}

// Stat 返回非 NotExist 错误（这里用 ENOTDIR：路径中间是一 Regular 文件）时
// 条件没法判定，普通条件和 Not 条件都必须失败——把这类错误当成"不存在"会让
// Not 条件静默放行。
func TestETagLockSystem_StatErrorBranches(t *testing.T) {
	if runtime.GOOS == "windows" {
		// The fixture relies on POSIX ENOTDIR (a path whose parent is a regular
		// file). Windows reports "path not found", i.e. fs.ErrNotExist, so the
		// not-exist branch runs instead and there is no portable way to produce
		// a different stat error without fault injection.
		t.Skip("ENOTDIR does not exist on Windows")
	}
	root := tempRoot(t)
	if err := os.WriteFile(filepath.Join(root, "blocker"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ls := newETagLockSystem(t, root, &stubLockSystem{})

	if _, err := ls.Confirm(time.Now(), "/blocker/child", "", webdav.Condition{ETag: `"x"`}); !errors.Is(err, webdav.ErrConfirmationFailed) {
		t.Fatalf("normal condition on stat error = %v, want ErrConfirmationFailed", err)
	}
	release, err := ls.Confirm(time.Now(), "/blocker/child", "", webdav.Condition{Not: true, ETag: `"x"`})
	if !errors.Is(err, webdav.ErrConfirmationFailed) || release != nil {
		t.Fatalf("Not condition on stat error: release-nil=%t err=%v, want ErrConfirmationFailed", release == nil, err)
	}
}
