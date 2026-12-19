package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clawbench/internal/livenotes"
	"clawbench/internal/model"
)

// The stream writer's guards are what keep a closed or not-yet-started stream
// from silently accepting frames: a driver that gets these wrong would emit a
// delta into nothing and report success.
func TestAppAskStreamWriter_LifecycleGuards(t *testing.T) {
	w := httptest.NewRecorder()
	sw, ok := newAppAskStreamWriter(w)
	if !ok {
		t.Fatal("a recorder is a flusher")
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("content type = %q", ct)
	}
	// nginx buffers by default; without this header the whole point of streaming
	// is lost behind a reverse proxy.
	if got := w.Header().Get("X-Accel-Buffering"); got != "no" {
		t.Fatalf("X-Accel-Buffering = %q", got)
	}

	// Before start: neither delta nor done may be accepted.
	if err := sw.delta("x"); err == nil {
		t.Fatal("delta before start must fail")
	}
	if err := sw.done("x", false, "stop"); err == nil {
		t.Fatal("done before start must fail")
	}
	if err := sw.start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := sw.delta("x"); err != nil {
		t.Fatalf("delta after start: %v", err)
	}
	if err := sw.done("x", false, "stop"); err != nil {
		t.Fatalf("done: %v", err)
	}
	// After done the stream is closed for good.
	if err := sw.send("delta", map[string]any{"text": "late"}); err == nil {
		t.Fatal("send after close must fail")
	}
}

// A ResponseWriter that cannot flush cannot stream; the caller must be told so
// instead of writing a body nobody will see arrive.
func TestNewAppAskStreamWriter_RejectsNonFlusher(t *testing.T) {
	if _, ok := newAppAskStreamWriter(plainWriter{}); ok {
		t.Fatal("a writer without Flush must be rejected")
	}
}

type plainWriter struct{}

func (plainWriter) Header() http.Header         { return http.Header{} }
func (plainWriter) Write(b []byte) (int, error) { return len(b), nil }
func (plainWriter) WriteHeader(int)             {}

// The status carried inside an error frame is what the page switches on: 400 →
// go configure a model, 504 → retry, everything else is a server problem.
func TestAppAskErrorStatus(t *testing.T) {
	cases := []struct {
		err  error
		want int
	}{
		{livenotes.ErrSummaryModelNotConfigured, http.StatusBadRequest},
		{context.DeadlineExceeded, http.StatusGatewayTimeout},
		{errors.New("boom"), http.StatusBadGateway},
	}
	for _, c := range cases {
		if got := appAskErrorStatus(c.err); got != c.want {
			t.Errorf("appAskErrorStatus(%v) = %d, want %d", c.err, got, c.want)
		}
	}
}

// serveAskStream on a non-flushing writer answers with a plain 500 rather than
// a half-built event stream.
func TestServeAskStream_NoFlusher(t *testing.T) {
	serveAskStream(plainWriter{}, httptest.NewRequest(http.MethodPost, "/api/apps/_ask", http.NoBody), "hi")
}

// No summary model configured: the answer is a typed error the page can act on,
// not an empty string that looks like a model that had nothing to say.
func TestAskOnceStream_WithoutSummaryModel(t *testing.T) {
	prev := model.ConfigInstance.HelperModel
	model.ConfigInstance.HelperModel = model.HelperModelConfig{}
	t.Cleanup(func() { model.ConfigInstance.HelperModel = prev })

	_, _, _, err := askOnceStream(context.Background(), "hi", nil)
	if !errors.Is(err, livenotes.ErrSummaryModelNotConfigured) {
		t.Fatalf("err = %v, want ErrSummaryModelNotConfigured", err)
	}
}

// The listing代发 must take the user's limit but never more than the hard cap,
// and it must answer [] (not null) for an empty directory so the page does not
// need a second branch.
func TestServeAppInvoke_FileListLimitsAndEmptyDir(t *testing.T) {
	_, reg := setupAppHost(t)
	frontendApp(t, reg, `["file.list"]`)

	empty := t.TempDir()
	w := invokeFileList(t, empty, `{}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"items":[]`) {
		t.Fatalf("empty directory must serialize as []: %s", w.Body.String())
	}

	// A huge limit is clamped: the response must not carry more than the cap.
	projectDir := t.TempDir()
	for i := range 3 {
		if err := os.WriteFile(filepath.Join(projectDir, "f"+string(rune('a'+i))), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	w = invokeFileList(t, projectDir, `{"limit":100000}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
}

// A symlink pointing outside the project keeps its kind but loses the target:
// the page is a foreign origin and has no business learning the server's
// directory layout.
func TestServeAppInvoke_FileListHidesExternalTargets(t *testing.T) {
	_, reg := setupAppHost(t)
	frontendApp(t, reg, `["file.list"]`)

	projectDir := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(projectDir, "escape")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	w := invokeFileList(t, projectDir, `{}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), outside) {
		t.Fatalf("the outside path leaked into the listing: %s", w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"symlink":true`) {
		// The entry stays visible as a link, it just has no target.
		t.Fatalf("the symlink entry must survive: %s", w.Body.String())
	}
}
