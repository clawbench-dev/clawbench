package llm

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

// TestReadErrorBody_KeepsChineseWhole pins the defect the user saw: a provider
// error message in Chinese was cut at a fixed BYTE offset, splitting a
// multi-byte character, and the warning ended in a replacement character.
func TestReadErrorBody_KeepsChineseWhole(t *testing.T) {
	body := `{"error":{"message":"内容过长，请精简或新建任务。本次输入加上历史对话超过了模型上限。"}}`
	long := body + strings.Repeat("请精简内容、删掉大附件，或新建任务。", 100)

	got := readErrorBody([]byte(long))

	if !utf8.ValidString(got) {
		t.Fatalf("the body must be valid UTF-8 after the cut, got %q", got)
	}
	if strings.ContainsRune(got, utf8.RuneError) {
		t.Fatalf("the cut must not leave a replacement character, got %q", got)
	}
	if got[len(got)-len("…"):] != "…" {
		t.Fatalf("a truncated body must say so, got %q", got)
	}
	if len(got) > errorBodyLimit+len("…") {
		t.Fatalf("the body must stay within the limit, got %d bytes", len(got))
	}
}

// TestReadErrorBody_UnwrapsANestedGatewayError pins the second half of the same
// field complaint: the visible message came from a gateway whose error was a
// JSON string inside another JSON body, so the byte budget went on backslashes
// and the useful tail was never in range at all.
func TestReadErrorBody_UnwrapsANestedGatewayError(t *testing.T) {
	inner := `{"code":11115,"msg":"prompt is too long: 1293839 tokens > 1048576 maximum"}`
	raw := `{"error":{"message":` + quoteJSON(inner) + `}}`

	got := readErrorBody([]byte(raw))

	if strings.Contains(got, `\"`) {
		t.Fatalf("the escaped form must be decoded, got %q", got)
	}
	if !strings.Contains(got, "prompt is too long: 1293839 tokens > 1048576 maximum") {
		t.Fatalf("the inner message must be readable, got %q", got)
	}
}

// TestReadErrorBody_LeavesPlainAndShortBodiesAlone pins the pass-through cases:
// a plain string body, a short body and a JSON body that is not a gateway
// wrapper are all reported as before.
func TestReadErrorBody_LeavesPlainAndShortBodiesAlone(t *testing.T) {
	cases := map[string]string{
		"plain":     "upstream down",
		"shortjson": `{"error":{"message":"bad request"}}`,
		"empty":     "",
	}
	for name, body := range cases {
		if got := readErrorBody([]byte(body)); got != body {
			t.Fatalf("%s: body changed to %q", name, got)
		}
	}
}

// TestOpenAI_HTTPErrorBodyIsUTF8 pins the path the user saw: the retained body
// on HTTPError is valid UTF-8 even when the provider's message is Chinese.
func TestOpenAI_HTTPErrorBodyIsUTF8(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"message":"`+strings.Repeat("内容过长，请精简或新建任务。", 200)+`"}}`)
	}))
	defer srv.Close()

	client, err := New(Config{Protocol: ProtocolOpenAI, BaseURL: srv.URL, Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Stream(context.Background(), Request{Messages: []Message{TextMessage(RoleUser, "hi")}})
	if err == nil {
		t.Fatal("a 400 must be an error")
	}
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) {
		t.Fatalf("expected *HTTPError, got %T", err)
	}
	if !utf8.ValidString(httpErr.Body) || strings.ContainsRune(httpErr.Body, utf8.RuneError) {
		t.Fatalf("the stored body must be valid UTF-8, got %q", httpErr.Body)
	}
}

// TestOpenAI_StreamEndingWithoutDoneIsIncomplete pins the other half of the
// field report: a body cut off mid-stream (no [DONE], no finish_reason, no
// provider error) used to be reported as a finished reply, so a half-written
// answer or summary was stored as complete.
func TestOpenAI_StreamEndingWithoutDoneIsIncomplete(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"half an ans\"}}]}\n\n")
		// The body ends here: no [DONE], no finish_reason.
	}))
	defer srv.Close()

	client, _ := New(Config{Protocol: ProtocolOpenAI, BaseURL: srv.URL, Model: "m"})
	ch, err := client.Stream(context.Background(), Request{Messages: []Message{TextMessage(RoleUser, "hi")}})
	if err != nil {
		t.Fatal(err)
	}
	var last Event
	for ev := range ch {
		last = ev
	}
	if last.Kind != KindError || last.Err == nil {
		t.Fatalf("an unterminated stream with content must be an error, got %v (err=%v)", last.Kind, last.Err)
	}
	if !strings.Contains(last.Err.Error(), "incomplete") {
		t.Fatalf("the error must say the reply is incomplete, got %v", last.Err)
	}
}

// TestOpenAI_StreamEndingWithoutContentIsNoOutput pins the boundary: a stream
// that closes before producing anything is still "no output", not "incomplete".
func TestOpenAI_StreamEndingWithoutContentIsNoOutput(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
	}))
	defer srv.Close()

	client, _ := New(Config{Protocol: ProtocolOpenAI, BaseURL: srv.URL, Model: "m"})
	ch, err := client.Stream(context.Background(), Request{Messages: []Message{TextMessage(RoleUser, "hi")}})
	if err != nil {
		t.Fatal(err)
	}
	var last Event
	for ev := range ch {
		last = ev
	}
	if last.Err == nil || !strings.Contains(last.Err.Error(), "no output") {
		t.Fatalf("an empty stream must report no output, got %v", last.Err)
	}
}

// quoteJSON renders s as a JSON string literal.
func quoteJSON(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
