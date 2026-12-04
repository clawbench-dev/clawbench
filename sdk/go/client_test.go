package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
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

func TestAsk_SendsBarePrompt(t *testing.T) {
	rec := &recorder{reply: `{"text":"answer","sessionCreated":false}`}
	srv := newPlatform(t, rec)
	c := New(srv.URL, "tok", "")

	got, err := c.Ask(context.Background(), "总结一下")
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if got.Text != "answer" || got.SessionCreated {
		t.Fatalf("unexpected result: %+v", got)
	}
	if rec.path != "/api/apps/_ask" {
		t.Fatalf("path %q", rec.path)
	}
	// _ask 的请求体是直接的 {prompt}，不包 payload —— 这是平台既有形状。
	if rec.body["prompt"] != "总结一下" {
		t.Fatalf("body %v", rec.body)
	}
	if _, wrapped := rec.body["payload"]; wrapped {
		t.Fatal("_ask must not wrap its body in payload")
	}
}

func TestNotify_SendsDirectBody(t *testing.T) {
	rec := &recorder{}
	srv := newPlatform(t, rec)
	c := New(srv.URL, "tok", "")

	if err := c.Notify(context.Background(), Notification{Title: "T", Body: "B", EventType: "demo"}); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if rec.path != "/api/apps/_notify" {
		t.Fatalf("path %q", rec.path)
	}
	if rec.body["title"] != "T" || rec.body["eventType"] != "demo" {
		t.Fatalf("body %v", rec.body)
	}
}

func TestCapabilityPayloadsAreWrapped(t *testing.T) {
	cases := []struct {
		name string
		call func(*Client) error
		path string
		key  string
		want any
	}{
		{
			name: "share",
			call: func(c *Client) error { _, err := c.Share(context.Background(), "a.txt"); return err },
			path: "/api/apps/_share",
			key:  "path",
			want: "a.txt",
		},
		{
			name: "script",
			call: func(c *Client) error {
				_, err := c.RunScript(context.Background(), "echo hi", 2*time.Second)
				return err
			},
			path: "/api/apps/_script",
			key:  "script",
			want: "echo hi",
		},
		{
			name: "inject",
			call: func(c *Client) error { return c.InjectChat(context.Background(), "hello") },
			path: "/api/apps/_chat/inject",
			key:  "text",
			want: "hello",
		},
		{
			name: "task create",
			call: func(c *Client) error {
				_, err := c.CreateTask(context.Background(), TaskSpec{Name: "n", Cron: "0 * * * *", Script: "s"})
				return err
			},
			path: "/api/apps/_task",
			key:  "cron",
			want: "0 * * * *",
		},
		{
			name: "file read",
			call: func(c *Client) error {
				_, err := c.ReadFile(context.Background(), "a.md")
				return err
			},
			path: "/api/apps/_read",
			key:  "path",
			want: "a.md",
		},
		{
			name: "file list",
			call: func(c *Client) error {
				_, err := c.ListFiles(context.Background(), "")
				return err
			},
			path: "/api/apps/_list",
			key:  "path",
			want: "",
		},
		{
			name: "card read",
			call: func(c *Client) error {
				_, err := c.ReadCard(context.Background(), "scheduled-task", "7")
				return err
			},
			path: "/api/apps/_cards",
			key:  "id",
			want: "7",
		},
		{
			name: "self",
			call: func(c *Client) error {
				_, err := c.Self(context.Background())
				return err
			},
			path: "/api/apps/_self",
			key:  "self",
			want: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := &recorder{}
			srv := newPlatform(t, rec)
			if err := tc.call(New(srv.URL, "tok", "")); err != nil {
				t.Fatalf("call: %v", err)
			}
			if rec.path != tc.path {
				t.Fatalf("path %q", rec.path)
			}
			wrapped, ok := rec.body["payload"].(map[string]any)
			if !ok {
				t.Fatalf("body is not wrapped in payload: %v", rec.body)
			}
			if wrapped[tc.key] != tc.want {
				t.Fatalf("payload[%q] = %v", tc.key, wrapped[tc.key])
			}
		})
	}
}

func TestRunScript_SendsMilliseconds(t *testing.T) {
	rec := &recorder{}
	srv := newPlatform(t, rec)
	if _, err := New(srv.URL, "tok", "").RunScript(context.Background(), "x", 1500*time.Millisecond); err != nil {
		t.Fatalf("RunScript: %v", err)
	}
	wrapped := rec.body["payload"].(map[string]any)
	if wrapped["timeoutMs"] != float64(1500) {
		t.Fatalf("timeoutMs = %v", wrapped["timeoutMs"])
	}
}

func TestErrorCarriesStatusAndMessage(t *testing.T) {
	rec := &recorder{status: http.StatusForbidden, reply: `{"error":"capability not declared","msgKey":"AppCapabilityMissing"}`}
	srv := newPlatform(t, rec)

	_, err := New(srv.URL, "tok", "").Share(context.Background(), "a.txt")
	appErr, ok := err.(*Error)
	if !ok {
		t.Fatalf("expected *Error, got %T: %v", err, err)
	}
	if !appErr.IsForbidden() || appErr.Status != 403 {
		t.Fatalf("status %d", appErr.Status)
	}
	if appErr.Message != "capability not declared" || appErr.MsgKey != "AppCapabilityMissing" {
		t.Fatalf("error %+v", appErr)
	}
}

func TestErrorFromNonJSONBody(t *testing.T) {
	rec := &recorder{status: http.StatusBadGateway, reply: `<html>bad gateway</html>`}
	srv := newPlatform(t, rec)

	_, err := New(srv.URL, "tok", "").Share(context.Background(), "a.txt")
	appErr, ok := err.(*Error)
	if !ok {
		t.Fatalf("expected *Error, got %T", err)
	}
	if appErr.Message == "" {
		t.Fatal("non-JSON error bodies must still surface something readable")
	}
}

func TestUploadImage_SendsMultipart(t *testing.T) {
	var (
		gotPath, gotToken, gotProject, gotName string
		gotData                                []byte
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotToken = r.Header.Get(HeaderToken)
		gotProject = r.Header.Get(HeaderProject)
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			t.Errorf("parse multipart: %v", err)
			return
		}
		f, hdr, err := r.FormFile("file")
		if err != nil {
			t.Errorf("form file: %v", err)
			return
		}
		defer func() { _ = f.Close() }()
		gotName = hdr.Filename
		gotData, _ = io.ReadAll(f)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"path":".clawbench/uploads/abc.png","size":3,"deduped":false}`))
	}))
	t.Cleanup(srv.Close)

	out, err := New(srv.URL, "tok", "/proj").UploadImage(context.Background(), "shot.png", []byte{1, 2, 3})
	if err != nil {
		t.Fatalf("UploadImage: %v", err)
	}
	if gotPath != "/api/apps/_upload" || gotToken != "tok" || gotProject != "/proj" {
		t.Fatalf("request = %s token=%q project=%q", gotPath, gotToken, gotProject)
	}
	if gotName != "shot.png" || len(gotData) != 3 {
		t.Fatalf("file = %q (%d bytes)", gotName, len(gotData))
	}
	if out.Path != ".clawbench/uploads/abc.png" || out.Deduped {
		t.Fatalf("result = %+v", out)
	}
}

func TestInjectChatWithFiles_WrapsPaths(t *testing.T) {
	rec := &recorder{}
	srv := newPlatform(t, rec)
	if err := New(srv.URL, "tok", "").InjectChatWithFiles(context.Background(), "look", []string{
		".clawbench/uploads/a.png",
		"",
		".clawbench/uploads/b.jpg",
	}); err != nil {
		t.Fatalf("InjectChatWithFiles: %v", err)
	}
	if rec.path != "/api/apps/_chat/inject" {
		t.Fatalf("path %q", rec.path)
	}
	wrapped, ok := rec.body["payload"].(map[string]any)
	if !ok {
		t.Fatalf("body not wrapped: %v", rec.body)
	}
	if wrapped["text"] != "look" {
		t.Fatalf("text = %v", wrapped["text"])
	}
	files, ok := wrapped["files"].([]any)
	if !ok || len(files) != 2 {
		t.Fatalf("files = %v", wrapped["files"])
	}
	first, _ := files[0].(map[string]any)
	if first["path"] != ".clawbench/uploads/a.png" {
		t.Fatalf("first file = %v", first)
	}
}
