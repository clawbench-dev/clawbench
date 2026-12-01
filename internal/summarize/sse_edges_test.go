package summarize

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

// An unterminated last frame still counts: a gateway that closes the connection
// without the trailing blank line must not cost the caller the final delta.
func TestScanSSE_FlushesTrailingFrame(t *testing.T) {
	var got []string
	src := strings.NewReader("data: one\n\ndata: two")
	if err := scanSSE(src, func(b []byte) error { got = append(got, string(b)); return nil }); err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(got) != 2 || got[0] != "one" || got[1] != "two" {
		t.Fatalf("got %q", got)
	}
}

// Comment lines (`: ping`) are keep-alives and must not become payload, and
// several data: lines in ONE frame join with a newline (the SSE rule).
func TestScanSSE_IgnoresCommentsAndJoinsDataLines(t *testing.T) {
	var got []string
	src := strings.NewReader(": keep-alive\ndata: a\ndata: b\n\nevent: x\n: c\n")
	if err := scanSSE(src, func(b []byte) error { got = append(got, string(b)); return nil }); err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(got) != 1 || got[0] != "a\nb" {
		t.Fatalf("got %q", got)
	}
}

// A callback error stops the scan: the caller aborted (client gone), so reading
// the rest of the body would only burn tokens.
func TestScanSSE_StopsOnCallbackError(t *testing.T) {
	stop := errors.New("client gone")
	reads := 0
	src := io.MultiReader(
		strings.NewReader("data: one\n\n"),
		countingReader{&reads, strings.NewReader("data: two\n\n")},
	)
	err := scanSSE(src, func([]byte) error { return stop })
	if !errors.Is(err, stop) {
		t.Fatalf("err = %v, want the callback error", err)
	}
	if reads != 0 {
		t.Fatalf("scan kept reading after the callback failed (read %d more times)", reads)
	}
}

type countingReader struct {
	n *int
	r io.Reader
}

func (c countingReader) Read(p []byte) (int, error) {
	*c.n++
	return c.r.Read(p)
}

// A reader that fails mid-stream is an error, not a short answer.
func TestScanSSE_ReportsReadError(t *testing.T) {
	boom := errors.New("connection reset")
	if err := scanSSE(failingReader{boom}, func([]byte) error { return nil }); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the read error", err)
	}
}

type failingReader struct{ err error }

func (f failingReader) Read([]byte) (int, error) { return 0, f.err }

// AskAboutContextStream is the dispatcher the UI calls: an unsupported
// summarizer must be reported as such instead of returning an empty answer, and
// a zero budget must fall back to the recommendation default.
func TestAskAboutContextStream(t *testing.T) {
	_, _, _, err := AskAboutContextStream(context.Background(), &plainSummarizer{text: "x"}, "sys", "ctx", "q", 100, nil)
	if !errors.Is(err, ErrOneShotUnsupported) {
		t.Fatalf("err = %v, want ErrOneShotUnsupported", err)
	}
}

// streamStub reports the budget it was handed so the default can be pinned.
type streamStub struct {
	plainSummarizer
	gotMaxTokens int
}

func (s *streamStub) DoAskPassStream(_ context.Context, _, _, _ string, maxTokens int, _ func(string) error) (string, bool, string, error) {
	s.gotMaxTokens = maxTokens
	return "answer", false, "stop", nil
}

func TestAskAboutContextStream_DefaultsTheBudget(t *testing.T) {
	stub := &streamStub{}
	text, truncated, reason, err := AskAboutContextStream(context.Background(), stub, "sys", "ctx", "q", 0, nil)
	if err != nil || text != "answer" || truncated || reason != "stop" {
		t.Fatalf("text/truncated/reason/err = %q/%v/%q/%v", text, truncated, reason, err)
	}
	if stub.gotMaxTokens != recommendMaxTokens {
		t.Fatalf("maxTokens = %d, want the default %d", stub.gotMaxTokens, recommendMaxTokens)
	}
}
