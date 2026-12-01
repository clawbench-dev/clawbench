package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAskStream(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "event: start\ndata: {\"sessionCreated\":false}\n\n")
		_, _ = fmt.Fprint(w, "event: delta\ndata: {\"text\":\"你\"}\n\n")
		_, _ = fmt.Fprint(w, "event: delta\ndata: {\"text\":\"好\"}\n\n")
		_, _ = fmt.Fprint(w, "event: done\ndata: {\"text\":\"你好\",\"truncated\":true,\"finishReason\":\"length\"}\n\n")
	}))
	defer srv.Close()

	c := New(srv.URL, "tok", "/proj")
	var deltas []string
	res, err := c.AskStream(context.Background(), "hi", func(d string) { deltas = append(deltas, d) })
	if err != nil {
		t.Fatalf("AskStream: %v", err)
	}
	if res.Text != "你好" || !res.Truncated || res.FinishReason != "length" {
		t.Fatalf("result = %+v", res)
	}
	if strings.Join(deltas, "") != "你好" {
		t.Fatalf("deltas = %q", deltas)
	}
	if got["stream"] != true || got["prompt"] != "hi" {
		t.Fatalf("body = %+v", got)
	}
}

func TestAskStream_ErrorFrame(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "event: start\ndata: {}\n\n")
		_, _ = fmt.Fprint(w, "event: error\ndata: {\"error\":\"no summary model\",\"status\":400}\n\n")
	}))
	defer srv.Close()

	c := New(srv.URL, "tok", "")
	_, err := c.AskStream(context.Background(), "hi", nil)
	appErr, ok := err.(*Error)
	if !ok || appErr.Status != http.StatusBadRequest || !strings.Contains(appErr.Message, "no summary model") {
		t.Fatalf("err = %#v", err)
	}
}

func TestAskStream_NonStreamingFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"text":"整段答案","sessionCreated":false}`)
	}))
	defer srv.Close()

	c := New(srv.URL, "tok", "")
	var deltas []string
	res, err := c.AskStream(context.Background(), "hi", func(d string) { deltas = append(deltas, d) })
	if err != nil {
		t.Fatalf("AskStream: %v", err)
	}
	if res.Text != "整段答案" {
		t.Fatalf("result = %+v", res)
	}
	if len(deltas) != 1 || deltas[0] != "整段答案" {
		t.Fatalf("deltas = %q", deltas)
	}
}
