package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// recorder 是一个记录"最后一次请求"的假平台。
type recorder struct {
	method  string
	path    string
	headers http.Header
	body    map[string]any
	status  int
	reply   string
}

func newPlatform(t *testing.T, rec *recorder) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.method = r.Method
		rec.path = r.URL.Path
		rec.headers = r.Header.Clone()
		rec.body = nil
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&rec.body)
		}
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if rec.reply != "" {
			_, _ = w.Write([]byte(rec.reply))
		} else {
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFromRequest(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	r.Header.Set(HeaderPlatform, "http://platform:20000")
	r.Header.Set(HeaderToken, "tok")
	r.Header.Set(HeaderProject, "/proj")

	c, err := FromRequest(r)
	if err != nil {
		t.Fatalf("FromRequest: %v", err)
	}
	if c.BaseURL != "http://platform:20000" || c.Token != "tok" || c.Project != "/proj" {
		t.Fatalf("unexpected client: %+v", c)
	}
}

func TestFromRequest_RequiresInjectedHeaders(t *testing.T) {
	// 没有平台头 = 不是从平台转发进来的。必须明确失败，而不是回落一个写死的地址：
	// 平台换端口后那种回落会表现为"应用能起来但一调平台就超时"。
	_, err := FromRequest(httptest.NewRequest(http.MethodGet, "/", http.NoBody))
	if err == nil {
		t.Fatal("expected an error when the platform headers are missing")
	}

	r := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	r.Header.Set(HeaderPlatform, "http://p")
	if _, err := FromRequest(r); err == nil {
		t.Fatal("expected an error when the token is missing")
	}
}

func TestCall_SendsIdentityAndRefusesOtherPaths(t *testing.T) {
	rec := &recorder{}
	srv := newPlatform(t, rec)
	c := New(srv.URL, "tok", "/proj")

	if err := c.Call(context.Background(), http.MethodPost, "/api/apps/_ask", map[string]string{"prompt": "hi"}, nil); err != nil {
		t.Fatalf("Call: %v", err)
	}
	if got := rec.headers.Get(HeaderToken); got != "tok" {
		t.Fatalf("token header %q", got)
	}
	if got := rec.headers.Get(HeaderProject); got != "/proj" {
		t.Fatalf("project header %q", got)
	}

	// 只允许应用相关接口：拿着应用令牌打平台其它 API 是不该被 SDK 鼓励的事。
	if err := c.Call(context.Background(), http.MethodGet, "/api/config", nil, nil); err == nil {
		t.Fatal("expected an error for a non-/api/apps path")
	}
}

// SDK 的能力封装（Ask / Notify / Share / ...）在 2026-12-10 被刻意砍掉了：
// 它们每一个都是一次普通 HTTP POST，应用自己写三行就有；留着等于让作者多学
// 一套只有它一个用户的知识。保留下来的只有"怎么找到平台、怎么发一次请求、
// 怎么解析错误"——下面测的就是这三件事。

// TestCallSendsCapabilityPayload 确认应用用 Call 能直接打能力入口。
func TestCallSendsCapabilityPayload(t *testing.T) {
	rec := &recorder{reply: `{"text":"answer"}`}
	srv := newPlatform(t, rec)
	c := New(srv.URL, "tok", "")

	var out struct {
		Text string `json:"text"`
	}
	err := c.Call(context.Background(), http.MethodPost, "/api/apps/_ask",
		map[string]any{"prompt": "总结一下"}, &out)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if out.Text != "answer" {
		t.Fatalf("response not decoded: %+v", out)
	}
	if rec.body["prompt"] != "总结一下" {
		t.Fatalf("body %v", rec.body)
	}
}

// TestCallSendsIdentityHeaders 是 SDK 唯一比手写 HTTP 多做的事：把"我是谁"
// 从一个已经校验过的入站请求搬到出站请求上。这一点必须成立，否则应用作者
// 手拼 HTTP 时会漏掉它。
func TestCallSendsIdentityHeaders(t *testing.T) {
	rec := &recorder{}
	srv := newPlatform(t, rec)
	c := New(srv.URL, "tok-123", "/proj/x")

	if err := c.Call(context.Background(), http.MethodPost, "/api/apps/_notify", map[string]any{"title": "T"}, nil); err != nil {
		t.Fatalf("Call: %v", err)
	}
	if got := rec.headers.Get(HeaderToken); got != "tok-123" {
		t.Fatalf("token header = %q", got)
	}
	if got := rec.headers.Get(HeaderProject); got != "/proj/x" {
		t.Fatalf("project header = %q", got)
	}
}

// TestCallCarriesMethodAndBody 确认方法没有被吞掉（GET 与 POST 都要能发）。
func TestCallCarriesMethodAndBody(t *testing.T) {
	rec := &recorder{}
	srv := newPlatform(t, rec)
	c := New(srv.URL, "tok", "")

	if err := c.Call(context.Background(), http.MethodGet, "/api/apps/_self", nil, nil); err != nil {
		t.Fatalf("Call GET: %v", err)
	}
	if rec.method != http.MethodGet {
		t.Fatalf("method = %q", rec.method)
	}
}

// TestCallSurfacesPlatformError 确认 4xx/5xx 变成 *Error 而不是被当成成功。
func TestCallSurfacesPlatformError(t *testing.T) {
	rec := &recorder{status: http.StatusForbidden, reply: `{"error":"capability not declared"}`}
	srv := newPlatform(t, rec)
	c := New(srv.URL, "tok", "")

	err := c.Call(context.Background(), http.MethodPost, "/api/apps/_notify", map[string]any{}, nil)
	if err == nil {
		t.Fatal("403 should be an error")
	}
	var appErr *Error
	if !errors.As(err, &appErr) {
		t.Fatalf("error type = %T, want *Error", err)
	}
	if !appErr.IsForbidden() {
		t.Fatalf("IsForbidden() = false, status = %d", appErr.Status)
	}
	if !strings.Contains(appErr.Error(), "capability not declared") {
		t.Fatalf("platform message lost: %v", appErr)
	}
}

// TestCallRejectsNonAppPaths 是不可退让的一条：这个客户端拿着应用令牌，
// 放开任意路径等于让应用去打平台的其它接口。
func TestCallRejectsNonAppPaths(t *testing.T) {
	rec := &recorder{}
	srv := newPlatform(t, rec)
	c := New(srv.URL, "tok", "")

	for _, path := range []string{"/api/config", "/api/chat", "/anything"} {
		if err := c.Call(context.Background(), http.MethodGet, path, nil, nil); err == nil {
			t.Fatalf("%q should be refused", path)
		}
	}
	// 被拒的请求不该真的发出去。
	if rec.path != "" {
		t.Fatalf("a refused call still reached the platform: %q", rec.path)
	}
}
