package handler

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"clawbench/internal/model"
)

func configureSummary(t *testing.T, baseURL, format string) {
	t.Helper()
	prev := model.ConfigInstance.AISummary
	model.ConfigInstance.AISummary = model.AISummaryConfig{
		API:    model.APIConfig{BaseURL: baseURL, Key: "test-key"},
		Format: format,
		Model:  "test-model",
	}
	t.Cleanup(func() { model.ConfigInstance.AISummary = prev })
}

type sseFrame struct {
	Event string
	Data  string
}

func readSSEFrames(t *testing.T, r io.Reader) []sseFrame {
	t.Helper()
	sc := bufio.NewScanner(r)
	var frames []sseFrame
	var event, data string
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if event != "" || data != "" {
				frames = append(frames, sseFrame{Event: event, Data: data})
			}
			event, data = "", ""
			continue
		}
		if strings.HasPrefix(line, "event: ") {
			event = strings.TrimPrefix(line, "event: ")
		} else if strings.HasPrefix(line, "data: ") {
			data = strings.TrimPrefix(line, "data: ")
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("read stream: %v", err)
	}
	return frames
}

func TestServeAppAskStream_EmitsSSEFrames(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"你\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"好\"},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	configureSummary(t, upstream.URL, "openai")

	srv := httptest.NewServer(http.HandlerFunc(ServeAppAsk))
	defer srv.Close()

	resp, err := http.Post(srv.URL, "application/json", strings.NewReader(`{"prompt":"hi","stream":true}`))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("content-type = %q", ct)
	}

	frames := readSSEFrames(t, resp.Body)
	if len(frames) < 4 {
		t.Fatalf("frames = %+v", frames)
	}
	if frames[0].Event != "start" {
		t.Fatalf("first frame = %q, want start", frames[0].Event)
	}
	var deltas []string
	for _, f := range frames {
		if f.Event != "delta" {
			continue
		}
		var payload struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(f.Data), &payload); err != nil {
			t.Fatalf("delta decode: %v", err)
		}
		deltas = append(deltas, payload.Text)
	}
	if strings.Join(deltas, "") != "你好" {
		t.Fatalf("deltas = %q", deltas)
	}
	last := frames[len(frames)-1]
	if last.Event != "done" {
		t.Fatalf("last frame = %q, want done", last.Event)
	}
	var done struct {
		Text      string `json:"text"`
		Truncated bool   `json:"truncated"`
	}
	if err := json.Unmarshal([]byte(last.Data), &done); err != nil {
		t.Fatalf("done decode: %v", err)
	}
	if done.Text != "你好" || done.Truncated {
		t.Fatalf("done = %+v", done)
	}
}

func TestServeAppAsk_NonStreamingUnchanged(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"整段答案"},"finish_reason":"stop"}]}`)
	}))
	defer upstream.Close()
	configureSummary(t, upstream.URL, "openai")

	w := httptest.NewRecorder()
	ServeAppAsk(w, httptest.NewRequest(http.MethodPost, "/api/apps/_ask",
		strings.NewReader(`{"prompt":"hi"}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); strings.Contains(ct, "event-stream") {
		t.Fatalf("content-type = %q, want JSON", ct)
	}
	if !strings.Contains(w.Body.String(), "整段答案") {
		t.Fatalf("body = %s", w.Body.String())
	}
}

// 流已经开始后才发现没配模型：状态码已经发出去了，只能把原因放进 error 帧。
func TestServeAppAskStream_MissingModelIsErrorFrame(t *testing.T) {
	prev := model.ConfigInstance.AISummary
	model.ConfigInstance.AISummary = model.AISummaryConfig{}
	t.Cleanup(func() { model.ConfigInstance.AISummary = prev })

	srv := httptest.NewServer(http.HandlerFunc(ServeAppAsk))
	defer srv.Close()

	resp, err := http.Post(srv.URL, "application/json", strings.NewReader(`{"prompt":"hi","stream":true}`))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	frames := readSSEFrames(t, resp.Body)
	if len(frames) < 2 {
		t.Fatalf("frames = %+v", frames)
	}
	if frames[0].Event != "start" {
		t.Fatalf("first frame = %q", frames[0].Event)
	}
	last := frames[len(frames)-1]
	if last.Event != "error" {
		t.Fatalf("last frame = %q, want error", last.Event)
	}
	var payload struct {
		Error  string `json:"error"`
		Status int    `json:"status"`
	}
	if err := json.Unmarshal([]byte(last.Data), &payload); err != nil {
		t.Fatalf("error decode: %v", err)
	}
	if payload.Status != http.StatusBadRequest || payload.Error == "" {
		t.Fatalf("error payload = %+v", payload)
	}
}

// 客户端断开必须把上游请求一起取消，否则用户关了面板，模型还在后台烧钱。
func TestServeAppAskStream_ClientCancelStopsUpstream(t *testing.T) {
	started := make(chan struct{})
	upstreamDone := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		close(started)
		<-r.Context().Done()
		close(upstreamDone)
	}))
	defer upstream.Close()
	configureSummary(t, upstream.URL, "openai")

	srv := httptest.NewServer(http.HandlerFunc(ServeAppAsk))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL,
		strings.NewReader(`{"prompt":"hi","stream":true}`))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream was never reached")
	}
	cancel()

	select {
	case <-upstreamDone:
	case <-time.After(3 * time.Second):
		t.Fatal("client cancellation did not reach the upstream request")
	}
}

func TestServeAppInvoke_AskStream(t *testing.T) {
	_, reg := setupAppHost(t)
	frontendApp(t, reg, `["ai.ask"]`)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()
	configureSummary(t, upstream.URL, "openai")

	srv := httptest.NewServer(http.HandlerFunc(ServeAppInvoke))
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/api/apps/lite/invoke", "application/json",
		strings.NewReader(`{"capability":"ai.ask","payload":{"prompt":"hi","stream":true}}`))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("content-type = %q, body = %s", ct, body)
	}
	frames := readSSEFrames(t, resp.Body)
	if len(frames) == 0 || frames[len(frames)-1].Event != "done" {
		t.Fatalf("frames = %+v", frames)
	}
}

// 令牌请求必须声明 ai.ask；浏览器（登录态）请求不查。
func TestServeAppAsk_TokenRequiresCapability(t *testing.T) {
	_, reg := setupAppHost(t)
	putApp(t, reg, "noask", `{"id":"noask","name":"N","kind":"hosted","command":["true"],"capabilities":["app.self"]}`)

	r := httptest.NewRequest(http.MethodPost, "/api/apps/_ask", strings.NewReader(`{"prompt":"hi"}`))
	r.Header.Set(appCapabilityHeader, appHost.Tokens.Issue("noask", "/tmp/proj"))
	w := httptest.NewRecorder()
	ServeAppAsk(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403: %s", w.Code, w.Body.String())
	}
}
