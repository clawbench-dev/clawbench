package webdav

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"clawbench/internal/model"
)

// doDAVRequest 发一个带凭据、可选请求头与请求体的 WebDAV 请求。
func doDAVRequest(t *testing.T, method, target, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	req.SetBasicAuth(model.DefaultWebDAVUsername, "s3cret")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}

func writableConfig(root string) model.WebDAVConfig {
	cfg := enabledConfig(root)
	cfg.ReadOnly = false
	return cfg
}

// assertStrongETag 断言 ETag 是强标签：非空，且不带 W/ 前缀。
func assertStrongETag(t *testing.T, got string) {
	t.Helper()
	if got == "" {
		t.Fatal("ETag is empty")
	}
	if strings.HasPrefix(got, "W/") || strings.HasPrefix(got, "w/") {
		t.Fatalf("ETag is weak: %q", got)
	}
	if !strings.HasPrefix(got, `"`) || !strings.HasSuffix(got, `"`) {
		t.Fatalf("ETag is not a quoted entity tag: %q", got)
	}
}

// PUT 带 If-None-Match: * 且目标存在 → 412，且文件必须原封不动。
func TestConditionalPut_IfNoneMatchStarOnExistingIs412(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, writableConfig(root))

	rec := doDAVRequest(t, http.MethodPut, "/dav/hello.txt", "overwrite", map[string]string{
		"If-None-Match": "*",
	})
	if rec.Code != http.StatusPreconditionFailed {
		t.Fatalf("got %d, want 412; body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("DAV"); got != "1, 2" {
		t.Fatalf("DAV = %q, want %q", got, "1, 2")
	}
	assertStrongETag(t, rec.Header().Get("ETag"))
	body, err := os.ReadFile(filepath.Join(root, "hello.txt"))
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(body) != "hi" {
		t.Fatalf("file was modified despite 412: %q", body)
	}
}

// 目标不存在时 If-None-Match: * 成立，PUT 应该正常创建。
func TestConditionalPut_IfNoneMatchStarOnMissingSucceeds(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, writableConfig(root))

	rec := doDAVRequest(t, http.MethodPut, "/dav/fresh.txt", "created", map[string]string{
		"If-None-Match": "*",
	})
	if rec.Code != http.StatusCreated && rec.Code != http.StatusNoContent {
		t.Fatalf("got %d, want 201/204; body=%s", rec.Code, rec.Body.String())
	}
	assertStrongETag(t, rec.Header().Get("ETag"))
	if _, err := os.Stat(filepath.Join(root, "fresh.txt")); err != nil {
		t.Fatalf("file was not created: %v", err)
	}
}

// PUT 的 If-Match：不匹配 → 412；匹配 → 覆盖成功。
func TestConditionalPut_IfMatch(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, writableConfig(root))

	etag := doDAVRequest(t, http.MethodGet, "/dav/hello.txt", "", nil).Header().Get("ETag")
	assertStrongETag(t, etag)

	rec := doDAVRequest(t, http.MethodPut, "/dav/hello.txt", "wrong", map[string]string{
		"If-Match": `"not-the-etag"`,
	})
	if rec.Code != http.StatusPreconditionFailed {
		t.Fatalf("mismatched If-Match: got %d, want 412; body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("ETag"); got != etag {
		t.Fatalf("412 ETag = %q, want current %q", got, etag)
	}
	if body, _ := os.ReadFile(filepath.Join(root, "hello.txt")); string(body) != "hi" {
		t.Fatalf("file changed on 412: %q", body)
	}

	rec = doDAVRequest(t, http.MethodPut, "/dav/hello.txt", "right", map[string]string{
		"If-Match": etag,
	})
	if rec.Code != http.StatusCreated && rec.Code != http.StatusNoContent {
		t.Fatalf("matching If-Match: got %d, want 201/204; body=%s", rec.Code, rec.Body.String())
	}
	assertStrongETag(t, rec.Header().Get("ETag"))
	if body, _ := os.ReadFile(filepath.Join(root, "hello.txt")); string(body) != "right" {
		t.Fatalf("file was not overwritten: %q", body)
	}
}

// DELETE 的 If-Match：不匹配 → 412 且文件保留；匹配 → 204 且文件消失。
func TestConditionalDelete_IfMatch(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, writableConfig(root))

	etag := doDAVRequest(t, http.MethodGet, "/dav/hello.txt", "", nil).Header().Get("ETag")
	assertStrongETag(t, etag)

	rec := doDAVRequest(t, http.MethodDelete, "/dav/hello.txt", "", map[string]string{
		"If-Match": `"stale"`,
	})
	if rec.Code != http.StatusPreconditionFailed {
		t.Fatalf("mismatched If-Match: got %d, want 412; body=%s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(root, "hello.txt")); err != nil {
		t.Fatalf("file was deleted despite 412: %v", err)
	}

	rec = doDAVRequest(t, http.MethodDelete, "/dav/hello.txt", "", map[string]string{
		"If-Match": etag,
	})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("matching If-Match: got %d, want 204; body=%s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(root, "hello.txt")); !os.IsNotExist(err) {
		t.Fatalf("file still exists after DELETE: %v", err)
	}
}

// If-Match: * 匹配任意现存资源，但不匹配不存在的目标。
func TestConditionalIfMatchStar(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, writableConfig(root))

	rec := doDAVRequest(t, http.MethodDelete, "/dav/hello.txt", "", map[string]string{
		"If-Match": "*",
	})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("existing target: got %d, want 204", rec.Code)
	}

	rec = doDAVRequest(t, http.MethodDelete, "/dav/hello.txt", "", map[string]string{
		"If-Match": "*",
	})
	if rec.Code != http.StatusPreconditionFailed {
		t.Fatalf("missing target: got %d, want 412", rec.Code)
	}
}

// If-None-Match 带具体标签时，命中当前 ETag 也要 412。
func TestConditionalPut_IfNoneMatchMatchingETagIs412(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, writableConfig(root))

	etag := doDAVRequest(t, http.MethodGet, "/dav/hello.txt", "", nil).Header().Get("ETag")
	assertStrongETag(t, etag)

	rec := doDAVRequest(t, http.MethodPut, "/dav/hello.txt", "nope", map[string]string{
		"If-None-Match": etag,
	})
	if rec.Code != http.StatusPreconditionFailed {
		t.Fatalf("got %d, want 412; body=%s", rec.Code, rec.Body.String())
	}
}

// PROPFIND 的 getetag 与 GET 的 ETag 都是强标签，且两边一致。
func TestConditional_StrongETagEverywhere(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, writableConfig(root))

	getETag := doDAVRequest(t, http.MethodGet, "/dav/hello.txt", "", nil).Header().Get("ETag")
	assertStrongETag(t, getETag)

	propfind := `<?xml version="1.0" encoding="utf-8" ?>` +
		`<D:propfind xmlns:D="DAV:"><D:prop><D:getetag/></D:prop></D:propfind>`
	rec := doDAVRequest(t, "PROPFIND", "/dav/hello.txt", propfind, map[string]string{
		"Depth": "0",
	})
	if rec.Code != http.StatusMultiStatus {
		t.Fatalf("PROPFIND: got %d, want 207; body=%s", rec.Code, rec.Body.String())
	}
	re := regexp.MustCompile(`getetag[^>]*>([^<]+)<`)
	match := re.FindStringSubmatch(rec.Body.String())
	if match == nil {
		t.Fatalf("PROPFIND body has no getetag: %s", rec.Body.String())
	}
	assertStrongETag(t, match[1])
	if match[1] != getETag {
		t.Fatalf("PROPFIND getetag = %q, GET ETag = %q", match[1], getETag)
	}
}

// 条件头不能绕过认证与只读保护。
func TestConditional_DoesNotBypassGuards(t *testing.T) {
	root := tempRoot(t)
	cfg := enabledConfig(root) // 只读
	setConfig(t, cfg)

	req := httptest.NewRequest(http.MethodPut, "/dav/hello.txt", strings.NewReader("x"))
	req.SetBasicAuth(model.DefaultWebDAVUsername, "s3cret")
	req.Header.Set("If-None-Match", "*")
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("read-only with condition: got %d, want 403", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPut, "/dav/hello.txt", strings.NewReader("x"))
	req.Header.Set("If-None-Match", "*")
	rec = httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous with condition: got %d, want 401", rec.Code)
	}
}

// 并发的 If-None-Match: * 只能有一个通过。只做 Stat 再写而不加锁时，所有
// 请求都会同时读到"目标不存在"，这个用例就会红。
func TestConditionalConcurrentIfNoneMatchStar(t *testing.T) {
	root := tempRoot(t)
	setConfig(t, writableConfig(root))

	const n = 8
	results := make([]int, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rec := doDAVRequest(t, http.MethodPut, "/dav/race.txt", "body", map[string]string{
				"If-None-Match": "*",
			})
			results[i] = rec.Code
		}(i)
	}
	wg.Wait()

	created := 0
	for _, code := range results {
		switch code {
		case http.StatusCreated, http.StatusNoContent:
			created++
		case http.StatusPreconditionFailed:
		default:
			t.Fatalf("unexpected status %d in %v", code, results)
		}
	}
	if created != 1 {
		t.Fatalf("created %d times, want exactly 1: %v", created, results)
	}
}

// 条件比较的表驱动单元测试：强比较、弱比较与 * 的语义。
func TestETagConditionPredicates(t *testing.T) {
	cases := []struct {
		name        string
		ifMatch     string
		ifNoneMatch string
		exists      bool
		current     string
		wantMatch   bool
		wantNone    bool
	}{
		{"match star exists", "*", "", true, `"abc"`, true, false},
		{"match star missing", "*", "", false, "", false, true},
		{"match exact", `"abc"`, "", true, `"abc"`, true, false},
		{"match wrong", `"def"`, "", true, `"abc"`, false, true},
		{"match weak candidate never matches strongly", `W/"abc"`, "", true, `"abc"`, false, true},
		{"match list", `"x", "abc"`, "", true, `"abc"`, true, false},
		{"match missing target", `"abc"`, "", false, "", false, true},
		{"none star exists", "", "*", true, `"abc"`, true, false},
		{"none star missing", "", "*", false, "", true, true},
		{"none exact", "", `"abc"`, true, `"abc"`, true, false},
		{"none weak comparison", "", `W/"abc"`, true, `"abc"`, true, false},
		{"none different", "", `"def"`, true, `"abc"`, true, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.ifMatch != "" && ifMatchSatisfied(c.ifMatch, c.exists, c.current) != c.wantMatch {
				t.Fatalf("ifMatchSatisfied(%q, %v, %q) mismatch", c.ifMatch, c.exists, c.current)
			}
			if c.ifNoneMatch != "" && ifNoneMatchSatisfied(c.ifNoneMatch, c.exists, c.current) != c.wantNone {
				t.Fatalf("ifNoneMatchSatisfied(%q, %v, %q) mismatch", c.ifNoneMatch, c.exists, c.current)
			}
		})
	}
}
