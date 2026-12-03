package dingtalk

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"clawbench/internal/model"
)

// mediaTestServer wires both DingTalk endpoints (messageFiles/download and the
// temporary download URL) onto one httptest server and points the package
// variables at it.
// stringCapture is a locked sink for a value the stub's server goroutine writes
// and the test reads (see bodyCapture for the same pattern).
type stringCapture struct {
	mu sync.Mutex
	v  string
}

func (c *stringCapture) set(s string) {
	c.mu.Lock()
	c.v = s
	c.mu.Unlock()
}

func (c *stringCapture) get() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.v
}

func mediaTestServer(t *testing.T, downloadBody string, downloadStatus int) (*httptest.Server, *stringCapture) {
	t.Helper()

	codeCapture := &stringCapture{}
	mux := http.NewServeMux()
	mux.HandleFunc("/download", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-acs-dingtalk-access-token") == "" {
			t.Errorf("download API call must carry the access token header")
		}
		var req struct {
			DownloadCode string `json:"downloadCode"`
			RobotCode    string `json:"robotCode"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		codeCapture.set(req.DownloadCode)
		if req.RobotCode == "" {
			t.Errorf("download API call must carry robotCode")
		}
		w.WriteHeader(http.StatusOK)
		// The temporary URL points back at this same server.
		_, _ = w.Write([]byte(`{"downloadUrl":"` + "http://" + r.Host + `/blob"}`))
	})
	mux.HandleFunc("/blob", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(downloadStatus)
		_, _ = w.Write([]byte(downloadBody))
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	origFileURL := dingtalkMessageFileURL
	dingtalkMessageFileURL = srv.URL + "/download"
	t.Cleanup(func() { dingtalkMessageFileURL = origFileURL })

	return srv, codeCapture
}

func newMediaManager(t *testing.T) *Manager {
	t.Helper()
	mgr := NewManager(&model.DingTalkConfig{AppKey: "test-app-key"})
	mgr.cachedToken = "test-access-token"
	mgr.cachedExp = time.Now().Add(2 * time.Hour)
	t.Cleanup(func() { resetTokenCache(mgr) })
	return mgr
}

func TestExtractMedia(t *testing.T) {
	tests := []struct {
		name         string
		msgType      string
		content      any
		wantOK       bool
		wantCode     string
		wantFilename string
	}{
		{
			name:    "file message",
			msgType: "file",
			content: map[string]any{"downloadCode": "code-1", "fileName": "报告.pdf"},
			wantOK:  true, wantCode: "code-1", wantFilename: "报告.pdf",
		},
		{
			name:    "picture message has no filename",
			msgType: "picture",
			content: map[string]any{"downloadCode": "code-2"},
			wantOK:  true, wantCode: "code-2", wantFilename: "image.png",
		},
		{
			name:    "file message without filename gets a fallback",
			msgType: "file",
			content: map[string]any{"downloadCode": "code-3"},
			wantOK:  true, wantCode: "code-3", wantFilename: "attachment",
		},
		{
			name:    "text is not media",
			msgType: "text",
			content: map[string]any{"content": "hello"},
			wantOK:  false,
		},
		{
			name:    "richText is not media",
			msgType: "richText",
			content: map[string]any{"richText": []any{}},
			wantOK:  false,
		},
		{
			name:    "file message missing downloadCode",
			msgType: "file",
			content: map[string]any{"fileName": "x.pdf"},
			wantOK:  false,
		},
		{
			name:    "nil content",
			msgType: "file",
			content: nil,
			wantOK:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, filename, ok := extractMedia(tt.msgType, tt.content)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if !ok {
				return
			}
			if code != tt.wantCode {
				t.Errorf("code = %q, want %q", code, tt.wantCode)
			}
			if filename != tt.wantFilename {
				t.Errorf("filename = %q, want %q", filename, tt.wantFilename)
			}
		})
	}
}

func TestDownloadMedia_Success(t *testing.T) {
	_, gotCode := mediaTestServer(t, "file-bytes", http.StatusOK)
	mgr := newMediaManager(t)
	project := t.TempDir()

	entry, err := mgr.downloadMedia(context.Background(), "file",
		map[string]any{"downloadCode": "code-abc", "fileName": "report.txt"}, project)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if gotCode.get() != "code-abc" {
		t.Errorf("downloadCode sent = %q, want code-abc", gotCode.get())
	}
	if entry.Path != ".clawbench/uploads/report.txt" {
		t.Errorf("path = %q, want .clawbench/uploads/report.txt", entry.Path)
	}
	got, err := os.ReadFile(filepath.Join(project, filepath.FromSlash(entry.Path)))
	if err != nil {
		t.Fatalf("saved file unreadable: %v", err)
	}
	if string(got) != "file-bytes" {
		t.Errorf("saved content = %q, want file-bytes", string(got))
	}
}

func TestDownloadMedia_SanitizesTraversalFilename(t *testing.T) {
	mediaTestServer(t, "x", http.StatusOK)
	mgr := newMediaManager(t)
	project := t.TempDir()

	// A malicious fileName must not escape the uploads directory.
	entry, err := mgr.downloadMedia(context.Background(), "file",
		map[string]any{"downloadCode": "c", "fileName": "../../../etc/passwd"}, project)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if entry.Path != ".clawbench/uploads/passwd" {
		t.Fatalf("path = %q, want .clawbench/uploads/passwd", entry.Path)
	}

	// The saved file must live under the project's uploads directory. Asserting
	// the absolute location (rather than stat-ing a guessed traversal target)
	// is what actually proves containment: the guessed path could be a real
	// system file like /etc/passwd and pass for the wrong reason.
	abs := filepath.Join(project, filepath.FromSlash(entry.Path))
	if _, err := os.Stat(abs); err != nil {
		t.Fatalf("attachment was not saved under the project: %v", err)
	}
	uploadsDir := filepath.Join(project, ".clawbench", "uploads")
	rel, err := filepath.Rel(uploadsDir, abs)
	if err != nil {
		t.Fatalf("rel: %v", err)
	}
	if rel != "passwd" {
		t.Errorf("saved file %q is not directly inside the uploads dir", rel)
	}
}

func TestDownloadMedia_NonMediaTypeIsRejected(t *testing.T) {
	mediaTestServer(t, "x", http.StatusOK)
	mgr := newMediaManager(t)

	_, err := mgr.downloadMedia(context.Background(), "text",
		map[string]any{"content": "hello"}, t.TempDir())
	if err == nil {
		t.Fatal("expected an error for a non-media message type")
	}
}

func TestDownloadMedia_BlobStatusError(t *testing.T) {
	mediaTestServer(t, "nope", http.StatusForbidden)
	mgr := newMediaManager(t)

	_, err := mgr.downloadMedia(context.Background(), "file",
		map[string]any{"downloadCode": "c", "fileName": "a.txt"}, t.TempDir())
	if err == nil {
		t.Fatal("expected an error when the download URL returns a non-200")
	}
	if !strings.Contains(err.Error(), "403") {
		t.Errorf("error should mention the status, got %v", err)
	}
}

func TestDownloadMedia_OversizedRejected(t *testing.T) {
	// Shrink the cap for the test rather than allocating a huge body.
	orig := model.UploadMaxSizeMB
	model.UploadMaxSizeMB = 0 // 0 -> default 100MB
	t.Cleanup(func() { model.UploadMaxSizeMB = orig })

	// Serve more than the (test-lowered) limit. We set the limit via the model
	// var, so compute a body just over it — keep it small by using a 1MB cap.
	model.UploadMaxSizeMB = 1
	big := strings.Repeat("a", 2*1024*1024)
	mediaTestServer(t, big, http.StatusOK)
	mgr := newMediaManager(t)

	_, err := mgr.downloadMedia(context.Background(), "file",
		map[string]any{"downloadCode": "c", "fileName": "big.bin"}, t.TempDir())
	if err == nil {
		t.Fatal("expected an error for an oversized attachment")
	}
	if !strings.Contains(err.Error(), "size limit") {
		t.Errorf("error should mention the size limit, got %v", err)
	}
}

func TestDownloadMedia_OversizedLeavesNoPartialFile(t *testing.T) {
	orig := model.UploadMaxSizeMB
	model.UploadMaxSizeMB = 1
	t.Cleanup(func() { model.UploadMaxSizeMB = orig })

	big := strings.Repeat("a", 2*1024*1024)
	mediaTestServer(t, big, http.StatusOK)
	mgr := newMediaManager(t)
	project := t.TempDir()

	_, _ = mgr.downloadMedia(context.Background(), "file",
		map[string]any{"downloadCode": "c", "fileName": "big.bin"}, project)

	uploads := filepath.Join(project, ".clawbench", "uploads")
	entries, err := os.ReadDir(uploads)
	if err != nil {
		if os.IsNotExist(err) {
			return // nothing was created at all — also acceptable
		}
		t.Fatalf("read uploads dir: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("a rejected oversized download must leave no file, found %d", len(entries))
	}
}

func TestResolveDownloadURL_TokenExpiredRetriesOnce(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "oauth2") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"accessToken":"tok-refetch","expireIn":7200}`))
			return
		}
		calls++
		if calls == 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"downloadUrl":"http://example.invalid/blob"}`))
	}))
	defer srv.Close()

	origFileURL := dingtalkMessageFileURL
	dingtalkMessageFileURL = srv.URL
	defer func() { dingtalkMessageFileURL = origFileURL }()

	// A valid cached token is what makes the 401 path reachable: on 401 the
	// manager invalidates the cache and refetches, so the token endpoint must
	// also be stubbed. Without a cached token the first call would refetch
	// before ever hitting the download API.
	origTokenURL := dingtalkTokenURL
	dingtalkTokenURL = srv.URL + "/v1.0/oauth2/accessToken"
	defer func() { dingtalkTokenURL = origTokenURL }()

	mgr := newMediaManager(t)
	url, err := mgr.resolveDownloadURL(context.Background(), "code")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if url != "http://example.invalid/blob" {
		t.Errorf("url = %q, want the retried download url", url)
	}
	// One 401 on the download API, then one successful retry (the token
	// refetch is served by the token stub and is not counted).
	if calls != 2 {
		t.Errorf("download API calls = %d, want 2 (401 + retry)", calls)
	}
}

func TestResolveDownloadURL_EmptyURLIsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	origFileURL := dingtalkMessageFileURL
	dingtalkMessageFileURL = srv.URL
	defer func() { dingtalkMessageFileURL = origFileURL }()

	mgr := newMediaManager(t)
	if _, err := mgr.resolveDownloadURL(context.Background(), "code"); err == nil {
		t.Fatal("expected an error when downloadUrl is empty")
	}
}

// resolveURLServer points dingtalkMessageFileURL at a stub that replies 200
// with the given body, so each error branch of resolveDownloadURLOnce can be
// driven directly. DingTalk signals failure in the body (not the status), so
// the interesting cases all ride on a 200 response.
func resolveURLServer(t *testing.T, body string) *Manager {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)

	origFileURL := dingtalkMessageFileURL
	dingtalkMessageFileURL = srv.URL
	t.Cleanup(func() { dingtalkMessageFileURL = origFileURL })

	return newMediaManager(t)
}

// TestResolveDownloadURL_NonJSONBodyIsError pins the parse-failure branch: a
// proxy or HTML error page must surface as an error rather than being read as
// an empty (and therefore silently ignored) download URL.
func TestResolveDownloadURL_NonJSONBodyIsError(t *testing.T) {
	mgr := resolveURLServer(t, "<html>gateway error</html>")

	_, err := mgr.resolveDownloadURL(context.Background(), "code")
	if err == nil {
		t.Fatal("expected an error for a non-JSON response body")
	}
	if !strings.Contains(err.Error(), "parse") {
		t.Errorf("error should mention the parse failure, got %v", err)
	}
}

// TestResolveDownloadURL_APIErrorCode verifies a non-zero API code is reported
// with its message — DingTalk returns HTTP 200 with a code field on failure, so
// trusting the status alone would read the failure as a success.
func TestResolveDownloadURL_APIErrorCode(t *testing.T) {
	mgr := resolveURLServer(t, `{"code":"InvalidParameter","message":"downloadCode invalid"}`)

	_, err := mgr.resolveDownloadURL(context.Background(), "code")
	if err == nil {
		t.Fatal("expected an error for a non-zero API code")
	}
	if !strings.Contains(err.Error(), "downloadCode invalid") {
		t.Errorf("error should carry the API message, got %v", err)
	}
}

// TestResolveDownloadURL_CodeZeroIsSuccess pins that "0" means success: the
// documented sentinel must not be treated as an error code.
func TestResolveDownloadURL_CodeZeroIsSuccess(t *testing.T) {
	mgr := resolveURLServer(t, `{"code":"0","downloadUrl":"http://example.invalid/blob"}`)

	url, err := mgr.resolveDownloadURL(context.Background(), "code")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if url != "http://example.invalid/blob" {
		t.Errorf("url = %q, want the returned download url", url)
	}
}

// TestResolveDownloadURL_InvalidAuthenticationIsNotRetried pins that only the
// token error is retried: InvalidAuthentication is a permanent failure, and
// retrying it would burn a token refetch on every media message.
func TestResolveDownloadURL_InvalidAuthenticationIsNotRetried(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = w.Write([]byte(`{"code":"InvalidAuthentication","message":"bad app"}`))
	}))
	defer srv.Close()

	origFileURL := dingtalkMessageFileURL
	dingtalkMessageFileURL = srv.URL
	defer func() { dingtalkMessageFileURL = origFileURL }()

	mgr := newMediaManager(t)
	_, err := mgr.resolveDownloadURL(context.Background(), "code")
	if err == nil {
		t.Fatal("expected an error for InvalidAuthentication")
	}
	if calls != 1 {
		t.Errorf("server calls = %d, want 1 (a permanent failure must not be retried)", calls)
	}
}

// TestDownloadMedia_PictureMessageUsesDerivedName verifies a picture callback
// (which carries no fileName) still produces a usable, extension-bearing entry.
func TestDownloadMedia_PictureMessageUsesDerivedName(t *testing.T) {
	mediaTestServer(t, "png-bytes", http.StatusOK)
	mgr := newMediaManager(t)
	project := t.TempDir()

	entry, err := mgr.downloadMedia(context.Background(), "picture",
		map[string]any{"downloadCode": "code-pic"}, project)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if entry.Path != ".clawbench/uploads/image.png" {
		t.Errorf("path = %q, want .clawbench/uploads/image.png", entry.Path)
	}
	got, err := os.ReadFile(filepath.Join(project, filepath.FromSlash(entry.Path)))
	if err != nil {
		t.Fatalf("saved file unreadable: %v", err)
	}
	if string(got) != "png-bytes" {
		t.Errorf("saved content = %q, want png-bytes", string(got))
	}
}

// TestDownloadMedia_MissingDownloadCodeIsRejected verifies a media-typed
// callback with no downloadCode fails before any network call.
func TestDownloadMedia_MissingDownloadCodeIsRejected(t *testing.T) {
	mediaTestServer(t, "x", http.StatusOK)
	mgr := newMediaManager(t)

	_, err := mgr.downloadMedia(context.Background(), "file",
		map[string]any{"fileName": "x.pdf"}, t.TempDir())
	if err == nil {
		t.Fatal("expected an error for a media message with no downloadCode")
	}
}

// TestDownloadMedia_NoProjectPathIsRejected verifies the download fails cleanly
// when the target session has no project root, rather than writing the file
// relative to the process CWD.
func TestDownloadMedia_NoProjectPathIsRejected(t *testing.T) {
	mediaTestServer(t, "x", http.StatusOK)
	mgr := newMediaManager(t)

	_, err := mgr.downloadMedia(context.Background(), "file",
		map[string]any{"downloadCode": "c", "fileName": "a.txt"}, "")
	if err == nil {
		t.Fatal("expected an error when the session has no project path")
	}
}

// TestResolveDownloadURLOnce_EmptyURLIsError covers the "no downloadUrl in a
// successful response" branch directly.
func TestResolveDownloadURLOnce_EmptyURLIsError(t *testing.T) {
	mgr := resolveURLServer(t, `{"code":"0"}`)

	_, err := mgr.resolveDownloadURLOnce(context.Background(), "code")
	if err == nil {
		t.Fatal("expected an error when downloadUrl is empty")
	}
	if !strings.Contains(err.Error(), "empty downloadUrl") {
		t.Errorf("error should mention the empty downloadUrl, got %v", err)
	}
}

// TestResolveDownloadURLOnce_GetTokenFailure verifies a token-acquisition
// failure aborts before the download API is called.
func TestResolveDownloadURLOnce_GetTokenFailure(t *testing.T) {
	origTokenURL := dingtalkTokenURL
	dingtalkTokenURL = "http://127.0.0.1:1/unreachable"
	defer func() { dingtalkTokenURL = origTokenURL }()

	// A manager with no cached token must fetch one, which fails.
	mgr := NewManager(&model.DingTalkConfig{AppKey: "k", AppSecret: "s"})
	resetTokenCache(mgr)

	_, err := mgr.resolveDownloadURLOnce(context.Background(), "code")
	if err == nil {
		t.Fatal("expected an error when the access token cannot be obtained")
	}
	if !strings.Contains(err.Error(), "get token") {
		t.Errorf("error should mention the token step, got %v", err)
	}
}

// --- parseRichText ---

// TestParseRichText covers the richText payload, which is how DingTalk delivers
// a message that mixes text and images (e.g. "@abc look at this" + a
// screenshot). Before this parser existed the whole message was dropped: the
// text lived in content rather than data.Text.Content, so the bot routed an
// empty string and posted a blank message to the session.
func TestParseRichText(t *testing.T) {
	tests := []struct {
		name      string
		content   any
		wantText  string
		wantCodes []string
		wantOK    bool
	}{
		{
			name: "text and picture",
			content: map[string]any{"richText": []any{
				map[string]any{"text": "@abc look at this"},
				map[string]any{"downloadCode": "code-1", "type": "picture"},
			}},
			wantText:  "@abc look at this",
			wantCodes: []string{"code-1"},
			wantOK:    true,
		},
		{
			name: "picture only",
			content: map[string]any{"richText": []any{
				map[string]any{"downloadCode": "code-1", "type": "picture"},
			}},
			wantText:  "",
			wantCodes: []string{"code-1"},
			wantOK:    true,
		},
		{
			name: "text only",
			content: map[string]any{"richText": []any{
				map[string]any{"text": "just words"},
			}},
			wantText:  "just words",
			wantCodes: nil,
			wantOK:    true,
		},
		{
			// Fragments are runs split by formatting and images; the reference
			// starts a new line at each boundary (channel.mjs:86674), which is
			// where the picture sat. "@{shortID}" addressing still works — the
			// separator is whitespace.
			name: "fragments join with a newline",
			content: map[string]any{"richText": []any{
				map[string]any{"text": "@deadbeef "},
				map[string]any{"text": "please review"},
			}},
			wantText:  "@deadbeef \nplease review",
			wantCodes: nil,
			wantOK:    true,
		},
		{
			// The docs only define "picture", so a present downloadCode is the
			// reliable signal rather than the type field.
			name: "missing type field is still media",
			content: map[string]any{"richText": []any{
				map[string]any{"downloadCode": "code-1"},
			}},
			wantCodes: []string{"code-1"},
			wantOK:    true,
		},
		{
			name: "duplicate codes are deduped",
			content: map[string]any{"richText": []any{
				map[string]any{"downloadCode": "code-1"},
				map[string]any{"downloadCode": "code-1"},
				map[string]any{"downloadCode": "code-2"},
			}},
			wantCodes: []string{"code-1", "code-2"},
			wantOK:    true,
		},
		{
			name:      "multiple pictures keep order",
			content:   map[string]any{"richText": []any{map[string]any{"downloadCode": "a"}, map[string]any{"downloadCode": "b"}}},
			wantCodes: []string{"a", "b"},
			wantOK:    true,
		},
		{
			name:      "empty richText list",
			content:   map[string]any{"richText": []any{}},
			wantText:  "",
			wantCodes: nil,
			wantOK:    true,
		},
		{
			// The SDK types Content as interface{}, but a JSON-encoded string is
			// also possible; it must be unwrapped rather than treated as text.
			name:      "content as a JSON string",
			content:   `{"richText":[{"text":"hi"},{"downloadCode":"code-9"}]}`,
			wantText:  "hi",
			wantCodes: []string{"code-9"},
			wantOK:    true,
		},
		{
			name:    "malformed JSON string is rejected",
			content: `{"richText":`,
			wantOK:  false,
		},
		{
			name:    "unrelated object is not richText",
			content: map[string]any{"downloadCode": "code-1"},
			wantOK:  true, // decodes fine; simply has no richText entries
		},
		{
			name:    "nil content",
			content: nil,
			wantOK:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			text, codes, ok := parseRichText(tt.content)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if !ok {
				return
			}
			if text != tt.wantText {
				t.Errorf("text = %q, want %q", text, tt.wantText)
			}
			if len(codes) != len(tt.wantCodes) {
				t.Fatalf("codes = %v, want %v", codes, tt.wantCodes)
			}
			for i := range codes {
				if codes[i] != tt.wantCodes[i] {
					t.Errorf("codes[%d] = %q, want %q", i, codes[i], tt.wantCodes[i])
				}
			}
		})
	}
}
