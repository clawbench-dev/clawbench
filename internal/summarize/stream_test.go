package summarize

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestScanSSE_SplitsAcrossWrites(t *testing.T) {
	pr, pw := io.Pipe()
	go func() {
		// 一条 data 行被拆成两次写；一个帧又跨了空行。
		_, _ = io.WriteString(pw, "data: {\"text\":\"你")
		_, _ = io.WriteString(pw, "好\"}\n\ndata: [DONE]\n\n")
		_ = pw.Close()
	}()

	var frames []string
	if err := scanSSE(pr, func(data []byte) error {
		frames = append(frames, string(data))
		return nil
	}); err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(frames) != 2 || frames[0] != `{"text":"你好"}` || frames[1] != "[DONE]" {
		t.Fatalf("frames = %q", frames)
	}
}

func TestOpenAIDoAskPassStream_EmitsDeltas(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"你好\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"，世界\"},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	s := NewOpenAI(srv.URL, "k", "test-model")
	var deltas []string
	text, truncated, reason, err := s.DoAskPassStream(context.Background(), "sys", "", "q", 100, func(d string) error {
		deltas = append(deltas, d)
		return nil
	})
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	if text != "你好，世界" || truncated || reason != "stop" {
		t.Fatalf("text/truncated/reason = %q/%v/%q", text, truncated, reason)
	}
	if strings.Join(deltas, "") != text {
		t.Fatalf("deltas = %q", deltas)
	}
	// 请求体必须保留非流式路径的预算与推理设置，只多一个 stream。
	if body["stream"] != true {
		t.Fatalf("stream = %v", body["stream"])
	}
	if body["reasoning_effort"] != reasoningEffortNone {
		t.Fatalf("reasoning_effort = %v", body["reasoning_effort"])
	}
}

func TestOpenAIDoAskPassStream_Truncated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"半截\"},\"finish_reason\":\"length\"}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	s := NewOpenAI(srv.URL, "k", "m")
	text, truncated, reason, err := s.DoAskPassStream(context.Background(), "sys", "", "q", 10, nil)
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	if text != "半截" || !truncated || reason != "length" {
		t.Fatalf("text/truncated/reason = %q/%v/%q", text, truncated, reason)
	}
}

// 有些网关忽略 stream:true，直接回整段 JSON。这是合法降级：整段作为一个增量。
func TestOpenAIDoAskPassStream_NonStreamingFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"整段答案"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()

	s := NewOpenAI(srv.URL, "k", "m")
	var deltas []string
	text, truncated, reason, err := s.DoAskPassStream(context.Background(), "sys", "", "q", 100, func(d string) error {
		deltas = append(deltas, d)
		return nil
	})
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	if text != "整段答案" || truncated || reason != "stop" {
		t.Fatalf("text/truncated/reason = %q/%v/%q", text, truncated, reason)
	}
	if len(deltas) != 1 || deltas[0] != "整段答案" {
		t.Fatalf("deltas = %q", deltas)
	}
}

func TestAnthropicDoAskPassStream_EmitsDeltas(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"你好\"}}\n\n")
		_, _ = io.WriteString(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"，世界\"}}\n\n")
		_, _ = io.WriteString(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"}}\n\n")
		_, _ = io.WriteString(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer srv.Close()

	s := NewAnthropic(srv.URL, "k", "test-model")
	var deltas []string
	text, truncated, reason, err := s.DoAskPassStream(context.Background(), "sys", "", "q", 100, func(d string) error {
		deltas = append(deltas, d)
		return nil
	})
	if err != nil {
		t.Fatalf("stream: %v", err)
	}
	if text != "你好，世界" || truncated || reason != "end_turn" {
		t.Fatalf("text/truncated/reason = %q/%v/%q", text, truncated, reason)
	}
	if strings.Join(deltas, "") != text {
		t.Fatalf("deltas = %q", deltas)
	}
	if body["stream"] != true {
		t.Fatalf("stream = %v", body["stream"])
	}
	if body["thinking"] == nil {
		t.Fatalf("thinking must stay disabled: %v", body["thinking"])
	}
}

func TestAnthropicDoAskPassStream_ErrorEvent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"overloaded\"}}\n\n")
	}))
	defer srv.Close()

	s := NewAnthropic(srv.URL, "k", "m")
	_, _, _, err := s.DoAskPassStream(context.Background(), "sys", "", "q", 100, nil)
	if err == nil || !strings.Contains(err.Error(), "overloaded") {
		t.Fatalf("err = %v", err)
	}
}

func TestDoAskPassStream_OnDeltaAbort(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	s := NewOpenAI(srv.URL, "k", "m")
	stop := fmt.Errorf("client gone")
	_, _, _, err := s.DoAskPassStream(context.Background(), "sys", "", "q", 100, func(string) error { return stop })
	if !errors.Is(err, stop) {
		t.Fatalf("err = %v, want the onDelta error", err)
	}
}

// The streaming path must survive a gateway that answers with an error status:
// the body (the upstream's reason) has to reach the caller instead of an empty
// failure. Both formats share the shape, so the table pins them together.
func TestDoAskPassStream_UpstreamErrorStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"message":"slow down"}}`)
	}))
	defer srv.Close()

	cases := map[string]func(context.Context, string, string, string, int, func(string) error) (string, bool, string, error){
		"openai":    NewOpenAI(srv.URL, "k", "m").DoAskPassStream,
		"anthropic": NewAnthropic(srv.URL, "k", "m").DoAskPassStream,
	}
	for name, call := range cases {
		_, _, _, err := call(context.Background(), "sys", "", "q", 100, nil)
		if err == nil || !strings.Contains(err.Error(), "429") || !strings.Contains(err.Error(), "slow down") {
			t.Fatalf("%s: err = %v, want the status and the upstream body", name, err)
		}
	}
}

// An unreachable endpoint is reported, not returned as an empty answer.
func TestDoAskPassStream_TransportError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close() // nothing listens on url any more

	if _, _, _, err := NewOpenAI(url, "k", "m").DoAskPassStream(context.Background(), "sys", "", "q", 100, nil); err == nil {
		t.Fatal("openai: want a transport error")
	}
	if _, _, _, err := NewAnthropic(url, "k", "m").DoAskPassStream(context.Background(), "sys", "", "q", 100, nil); err == nil {
		t.Fatal("anthropic: want a transport error")
	}
}

// A model that spends the whole budget thinking returns no answer text. The
// error has to say so — "empty" alone reads as a bug in the caller.
func TestAnthropicDoAskPassStream_ThinkingOnlyIsExplained(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"content":[{"type":"thinking","thinking":"pondering"}],"stop_reason":"max_tokens"}`)
	}))
	defer srv.Close()

	_, _, _, err := NewAnthropic(srv.URL, "k", "m").DoAskPassStream(context.Background(), "sys", "", "q", 100, nil)
	if err == nil || !strings.Contains(err.Error(), "empty recommendation output") {
		t.Fatalf("err = %v, want the empty-output explanation", err)
	}
}

// The same for a streamed reply that carries only reasoning deltas.
func TestOpenAIDoAskPassStream_ReasoningOnlyIsExplained(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"thinking\"},\"finish_reason\":\"length\"}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	_, _, _, err := NewOpenAI(srv.URL, "k", "m").DoAskPassStream(context.Background(), "sys", "", "q", 100, nil)
	if err == nil || !strings.Contains(err.Error(), "empty recommendation output") {
		t.Fatalf("err = %v, want the empty-output explanation", err)
	}
}

// A malformed SSE frame is a decode error, never a silently truncated answer.
func TestDoAskPassStream_MalformedFrameIsReported(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {not json}\n\n")
	}))
	defer srv.Close()

	if _, _, _, err := NewOpenAI(srv.URL, "k", "m").DoAskPassStream(context.Background(), "sys", "", "q", 100, nil); err == nil {
		t.Fatal("openai: want a decode error")
	}
	if _, _, _, err := NewAnthropic(srv.URL, "k", "m").DoAskPassStream(context.Background(), "sys", "", "q", 100, nil); err == nil {
		t.Fatal("anthropic: want a decode error")
	}
}

// An empty non-streaming body (no choices) is an error, not an empty answer.
func TestOpenAIDoAskPassStream_NoChoicesIsReported(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[]}`)
	}))
	defer srv.Close()

	_, _, _, err := NewOpenAI(srv.URL, "k", "m").DoAskPassStream(context.Background(), "sys", "", "q", 100, nil)
	if err == nil || !strings.Contains(err.Error(), "no choices") {
		t.Fatalf("err = %v", err)
	}
}

// An unparseable non-streaming body is a decode error.
func TestDoAskPassStream_UnparseableBodyIsReported(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, "not json at all")
	}))
	defer srv.Close()

	if _, _, _, err := NewOpenAI(srv.URL, "k", "m").DoAskPassStream(context.Background(), "sys", "", "q", 100, nil); err == nil {
		t.Fatal("openai: want a decode error")
	}
	if _, _, _, err := NewAnthropic(srv.URL, "k", "m").DoAskPassStream(context.Background(), "sys", "", "q", 100, nil); err == nil {
		t.Fatal("anthropic: want a decode error")
	}
}

// The anchoring headers are what makes a gateway route the call at all: the
// Anthropic key must ride only when one is configured, and both formats must
// ask for an event stream.
func TestDoAskPassStream_SendsFormatHeaders(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"x"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()

	if _, _, _, err := NewOpenAI(srv.URL, "k", "m").DoAskPassStream(context.Background(), "sys", "", "q", 100, nil); err != nil {
		t.Fatalf("openai: %v", err)
	}
	if got.Get("Accept") != "text/event-stream" {
		t.Fatalf("Accept = %q", got.Get("Accept"))
	}
	if got.Get("Authorization") != "Bearer k" {
		t.Fatalf("Authorization = %q", got.Get("Authorization"))
	}

	// No key configured: the header must be absent rather than empty.
	anthropicSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"content":[{"type":"text","text":"x"}],"stop_reason":"end_turn"}`)
	}))
	defer anthropicSrv.Close()

	if _, _, _, err := NewAnthropic(anthropicSrv.URL, "", "m").DoAskPassStream(context.Background(), "sys", "", "q", 100, nil); err != nil {
		t.Fatalf("anthropic: %v", err)
	}
	if _, ok := got["X-Api-Key"]; ok {
		t.Fatalf("x-api-key must be absent without a key: %v", got["X-Api-Key"])
	}
	if got.Get("Anthropic-Version") == "" {
		t.Fatal("anthropic-version header is required")
	}
}
