package llm

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A read error mid-stream on the Responses endpoint (here: a line over the SSE
// cap) must be reported as a terminal error wrapping ErrIncomplete, so a caller
// that may repeat the call retries it instead of storing a half reply.
func TestResponses_ReadFailureIsIncomplete(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		_, _ = io.WriteString(w, "data: "+strings.Repeat("x", maxSSELineBytes+1)+"\n\n")
	}))
	defer srv.Close()

	c := resClient(t, srv.URL)
	ch, err := c.Stream(context.Background(), Request{Messages: []Message{TextMessage(RoleUser, "hi")}})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	last := lastEvent(t, collectEvents(t, ch))
	if last.Kind != KindError || !strings.Contains(last.Err.Error(), "read stream") {
		t.Fatalf("an over-long line must be reported as a read failure, got %v / %v", last.Kind, last.Err)
	}
	if !errors.Is(last.Err, ErrIncomplete) {
		t.Fatalf("a mid-stream read error must wrap ErrIncomplete, got %v", last.Err)
	}
}
