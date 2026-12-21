package frontend

import (
	"mime"
	"net/http"
	"strings"
	"testing"
	"time"
)

// isJavaScriptType reports whether a Content-Type header value names a
// JavaScript media type. Both spellings are accepted, matching the tolerance
// documented in TestServeFileFromFS_ServesGzipSiblingWhenAccepted.
func isJavaScriptType(v string) bool {
	return strings.HasPrefix(v, "text/javascript") || strings.HasPrefix(v, "application/javascript")
}

// TestScriptMimeTypesArePinned is the regression test for issue #846: the pdf.js
// ES module worker is a `.mjs` file, and the browser refuses to execute it when
// the response is not a JavaScript media type.
func TestScriptMimeTypesArePinned(t *testing.T) {
	for _, ext := range []string{".js", ".mjs", ".cjs"} {
		if got := mime.TypeByExtension(ext); !isJavaScriptType(got) {
			t.Errorf("mime.TypeByExtension(%q) = %q, want a JavaScript media type", ext, got)
		}
	}
}

// TestServeFileFromFS_ServesMjsAsJavaScript pins the response header for the
// worker file itself, not just the mime table.
func TestServeFileFromFS_ServesMjsAsJavaScript(t *testing.T) {
	for _, ext := range []string{".js", ".mjs", ".cjs"} {
		name := "pdf.worker.min-abc12345" + ext
		fsys := assetFS(t, name, false, time.Now())

		rec := request(t, fsys, name, nil)

		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200", ext, rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); !isJavaScriptType(got) {
			t.Errorf("%s: Content-Type = %q, want a JavaScript media type", ext, got)
		}
	}
}

// TestPinScriptMimeTypesOverridesPollutedRegistry simulates a Windows machine
// whose registry maps `.mjs` to text/plain — the exact configuration behind
// issue #846 — and asserts that pinning wins. Without it, Go's mime init would
// let the registry answer stand for every extension except `.js`.
func TestPinScriptMimeTypesOverridesPollutedRegistry(t *testing.T) {
	for _, ext := range []string{".js", ".mjs", ".cjs"} {
		if err := mime.AddExtensionType(ext, "text/plain"); err != nil {
			t.Fatalf("pollute %s: %v", ext, err)
		}
		if got := mime.TypeByExtension(ext); !strings.HasPrefix(got, "text/plain") {
			t.Fatalf("precondition failed: TypeByExtension(%q) = %q, want the polluted text/plain", ext, got)
		}

		pinScriptMimeTypes()

		if got := mime.TypeByExtension(ext); !isJavaScriptType(got) {
			t.Errorf("%s: TypeByExtension = %q after re-pinning, want a JavaScript media type", ext, got)
		}
		name := "worker-abc12345" + ext
		fsys := assetFS(t, name, false, time.Now())
		rec := request(t, fsys, name, nil)
		if got := rec.Header().Get("Content-Type"); !isJavaScriptType(got) {
			t.Errorf("%s: Content-Type = %q after re-pinning, want a JavaScript media type", ext, got)
		}
	}
}
