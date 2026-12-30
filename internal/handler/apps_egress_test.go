package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clawbench/internal/apphost"
)

// newNetFetchCall 造一个已经过完进门校验的 appCall，payload 用 JSON 编好。
//
// 直接构造 appCall 而不走 HTTP：这一层要测的是"地址与参数的边界"，不是
// 鉴权——鉴权有它自己的测试，混在一起会让失败原因变模糊。
func newNetFetchCall(t *testing.T, svc map[string]apphost.OutboundService, payload any) (*appCall, *httptest.ResponseRecorder) {
	t.Helper()
	return newNetFetchCallFor(t, "probe", svc, payload)
}

// newNetFetchCallFor 与 newNetFetchCall 相同，但指定应用 id。
//
// 限流桶按 appId+service 分，所以测限流时必须能用一个专属 id——否则结果取决于
// 别的用例往同一个桶里加了多少。
func newNetFetchCallFor(t *testing.T, appID string, svc map[string]apphost.OutboundService, payload any) (*appCall, *httptest.ResponseRecorder) {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/apps/probe/invoke", http.NoBody)
	caps := []string{apphost.CapabilityNetFetch}
	return &appCall{
		AppID: appID,
		Manifest: &apphost.Manifest{
			ID:           appID,
			Name:         "Probe",
			Kind:         apphost.KindFrontend,
			Capabilities: caps,
			Outbound:     svc,
		},
		Capability: apphost.CapabilitySpec{
			Name:      apphost.CapabilityNetFetch,
			Transport: apphost.TransportJSON,
			Invoke:    true,
			Backend:   true,
			Card:      true,
		},
		Payload:  raw,
		Response: rec,
		Request:  req,
	}, rec
}

// outboundBody 从响应里取出 net.fetch 的结果。
func outboundBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("响应不是 JSON: %v (body=%s)", err, rec.Body.String())
	}
	return out
}

// TestNetFetchForwardsToDeclaredTarget 是快乐路径：确认能真的发出去并原样带回。
func TestNetFetchForwardsToDeclaredTarget(t *testing.T) {
	var gotPath, gotQuery, gotHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotHeader = r.Header.Get("X-Trace")
		w.Header().Set("X-Answer", "42")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("hello from upstream"))
	}))
	defer srv.Close()

	svc := map[string]apphost.OutboundService{
		// httptest 服务跑在回环上，而回环是出站禁止的地址。这里把判定放宽
		// 只针对本用例：真正的边界测试在下面几个用例里，它们不需要真连网。
		"echo": {URL: srv.URL + "/base/", Methods: []string{"POST"}, Headers: []string{"X-Trace"}},
	}
	c, rec := newNetFetchCall(t, svc, map[string]any{
		"service": "echo",
		"method":  "post",
		"path":    "thing",
		"query":   map[string]string{"q": "1"},
		"headers": map[string]string{"X-Trace": "abc"},
		"body":    `{"k":1}`,
	})

	// 这个用例要打到本地 httptest 服务，所以要临时放行回环。
	old := outboundAllowLoopbackForTest
	outboundAllowLoopbackForTest = true
	defer func() { outboundAllowLoopbackForTest = old }()

	if err := execNetFetch(c); err != nil {
		t.Fatalf("execNetFetch 返回错误: %v", err)
	}
	out := outboundBody(t, rec)
	if out["status"].(float64) != http.StatusCreated {
		t.Fatalf("状态码没有原样带回: %v", out["status"])
	}
	if out["body"] != "hello from upstream" {
		t.Fatalf("响应体没有原样带回: %q", out["body"])
	}
	headers, _ := out["headers"].(map[string]any)
	if headers["X-Answer"] != "42" {
		t.Fatalf("响应头没有带回: %v", headers)
	}
	if gotPath != "/base/thing" {
		t.Fatalf("路径拼接不对: %q", gotPath)
	}
	if gotQuery != "q=1" {
		t.Fatalf("查询串不对: %q", gotQuery)
	}
	if gotHeader != "abc" {
		t.Fatalf("白名单内的请求头没带出去: %q", gotHeader)
	}
}

// TestNetFetchRejectsUndeclaredService 确认名字报错不会变成"探测有哪些服务"。
func TestNetFetchRejectsUndeclaredService(t *testing.T) {
	svc := map[string]apphost.OutboundService{"known": {URL: "https://api.example.com/"}}
	c, rec := newNetFetchCall(t, svc, map[string]any{"service": "other", "path": "x"})
	_ = execNetFetch(c)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("清单外的服务应当 403，实际 %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "known") {
		t.Fatalf("错误信息不该列出已声明的服务名（那等于给了探测器）: %s", rec.Body.String())
	}
}

// TestNetFetchRejectsEscapingPath 是最重要的一条：路径逃逸必须**根本没发出去**。
func TestNetFetchRejectsEscapingPath(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
	}))
	defer srv.Close()

	svc := map[string]apphost.OutboundService{
		"svc": {URL: srv.URL + "/v1/", Methods: []string{"GET"}},
	}
	old := outboundAllowLoopbackForTest
	outboundAllowLoopbackForTest = true
	defer func() { outboundAllowLoopbackForTest = old }()

	for _, p := range []string{"../admin", "a/../../b", "//evil.com/x", `a\b`, "%2e%2e/x"} {
		t.Run(p, func(t *testing.T) {
			c, rec := newNetFetchCall(t, svc, map[string]any{"service": "svc", "path": p})
			_ = execNetFetch(c)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("路径 %q 应当被拒，实际 %d", p, rec.Code)
			}
		})
	}
	if hits != 0 {
		t.Fatalf("逃逸请求真的发出去了 %d 次——白名单等于没生效", hits)
	}
}

func TestNetFetchRejectsUndeclaredMethodAndHeader(t *testing.T) {
	svc := map[string]apphost.OutboundService{
		"svc": {URL: "https://api.example.com/", Methods: []string{"GET"}, Headers: []string{"Authorization"}},
	}

	t.Run("method", func(t *testing.T) {
		c, rec := newNetFetchCall(t, svc, map[string]any{"service": "svc", "method": "DELETE"})
		_ = execNetFetch(c)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("未声明的方法应当 403，实际 %d", rec.Code)
		}
	})

	t.Run("header", func(t *testing.T) {
		c, rec := newNetFetchCall(t, svc, map[string]any{
			"service": "svc",
			"headers": map[string]string{"X-Other": "1"},
		})
		_ = execNetFetch(c)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("未声明的请求头应当 403，实际 %d", rec.Code)
		}
	})

	t.Run("平台头即使声明也剥掉", func(t *testing.T) {
		// 清单校验会挡住这类头，但执行器不能假设调用方守规矩。
		for _, name := range []string{"X-ClawBench-Token", "Cookie", "Host"} {
			if _, err := allowedOutboundHeaders(
				apphost.OutboundService{Headers: []string{name}},
				map[string]string{name: "v"},
			); err == nil {
				t.Fatalf("请求头 %q 不该被放行", name)
			}
		}
	})
}

// TestNetFetchDoesNotFollowRedirects 挡的是"重定向到元数据地址"这条经典绕过。
func TestNetFetchDoesNotFollowRedirects(t *testing.T) {
	var redirected int
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirected++
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/metadata", http.StatusFound)
	}))
	defer srv.Close()

	old := outboundAllowLoopbackForTest
	outboundAllowLoopbackForTest = true
	defer func() { outboundAllowLoopbackForTest = old }()

	svc := map[string]apphost.OutboundService{"svc": {URL: srv.URL + "/"}}
	c, rec := newNetFetchCall(t, svc, map[string]any{"service": "svc"})
	_ = execNetFetch(c)

	out := outboundBody(t, rec)
	if int(out["status"].(float64)) != http.StatusFound {
		t.Fatalf("3xx 应当原样回给应用，实际 %v", out["status"])
	}
	if redirected != 0 {
		t.Fatal("跟随了重定向——那等于把白名单交给目标站点决定")
	}
}

func TestNetFetchTruncatesLargeResponse(t *testing.T) {
	big := strings.Repeat("x", outboundResponseBodyLimit+1024)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(big))
	}))
	defer srv.Close()

	old := outboundAllowLoopbackForTest
	outboundAllowLoopbackForTest = true
	defer func() { outboundAllowLoopbackForTest = old }()

	svc := map[string]apphost.OutboundService{"svc": {URL: srv.URL + "/"}}
	c, rec := newNetFetchCall(t, svc, map[string]any{"service": "svc"})
	_ = execNetFetch(c)

	out := outboundBody(t, rec)
	if out["truncated"] != true {
		t.Fatal("超限的响应应当标 truncated")
	}
	if len(out["body"].(string)) != outboundResponseBodyLimit {
		t.Fatalf("截断长度不对: %d", len(out["body"].(string)))
	}
}

func TestNetFetchRejectsOversizedRequestBody(t *testing.T) {
	svc := map[string]apphost.OutboundService{"svc": {URL: "https://api.example.com/", Methods: []string{"POST"}}}
	c, rec := newNetFetchCall(t, svc, map[string]any{
		"service": "svc",
		"method":  "POST",
		"body":    strings.Repeat("x", outboundRequestBodyLimit+1),
	})
	_ = execNetFetch(c)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("超大请求体应当 413，实际 %d", rec.Code)
	}
}

func TestNetFetchRateLimit(t *testing.T) {
	// 补充速率必须为 0：前两次调用会真的去拨 api.example.com 并失败，耗时
	// 取决于 DNS 超时；只要有补充速率（哪怕 60/分钟 = 1 个/秒），一次慢拨
	// 就能把令牌补回 1 个，第三次调用便被放行，断言结果取决于网络耗时。
	restore := setOutboundLimiterForTest(0, 2)
	defer restore()

	svc := map[string]apphost.OutboundService{"svc": {URL: "https://api.example.com/"}}

	// 用独立的应用 id：限流桶按 appId+service 分桶，而这个桶是包级变量，
	// 别的用例也会往里加计数——共用一个 id 会让这条测试的结果取决于执行顺序。
	const appID = "rate-limit-probe"

	// 前两次在突发额度内；第三次必须被拦。不关心请求本身去哪（会失败），
	// 只关心限流在**发出请求之前**就已经挡住。
	codes := make([]int, 0, 3)
	for range 3 {
		c, rec := newNetFetchCallFor(t, appID, svc, map[string]any{"service": "svc"})
		_ = execNetFetch(c)
		codes = append(codes, rec.Code)
	}
	// 三条都断言：只检查 codes[2] 时，即使前两次也被误拦，这条照样绿。
	if codes[0] == http.StatusTooManyRequests || codes[1] == http.StatusTooManyRequests {
		t.Fatalf("前两次在突发额度内，不该被限流: %v", codes)
	}
	if codes[2] != http.StatusTooManyRequests {
		t.Fatalf("第三次调用应当 429，实际 %v", codes)
	}
}

// TestGuardedDialRejectsPrivateResolution 覆盖 DNS rebinding：
// 清单里是公网域名，解析到内网。
func TestGuardedDialRejectsPrivateResolution(t *testing.T) {
	// localhost 必然解析到回环，用它模拟"域名背后是内网地址"。
	_, err := guardedDialContext(t.Context(), "tcp", "localhost:80")
	if err == nil {
		t.Fatal("解析到回环地址却允许拨号——DNS rebinding 这条路没堵住")
	}
	if !strings.Contains(err.Error(), "private") {
		t.Fatalf("错误信息要说清是地址问题，实际: %v", err)
	}
}
