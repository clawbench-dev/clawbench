package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// invokeFileList 走完整的代发入口，顺带验证清单能力位。
func invokeFileList(t *testing.T, projectDir, payload string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/api/apps/lite/invoke",
		strings.NewReader(`{"capability":"file.list","payload":`+payload+`}`))
	withProjectCookie(r, projectDir)
	w := httptest.NewRecorder()
	testRouter(r).ServeHTTP(w, r)
	return w
}

type fileListResponse struct {
	Path      string     `json:"path"`
	Parent    *string    `json:"parent"`
	Items     []DirEntry `json:"items"`
	Total     int        `json:"total"`
	Truncated bool       `json:"truncated"`
}

func TestServeAppInvoke_FileList(t *testing.T) {
	_, reg := setupAppHost(t)
	frontendApp(t, reg, `["file.list"]`)

	projectDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectDir, "a.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(projectDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, "sub", "b.md"), []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}

	w := invokeFileList(t, projectDir, `{}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var resp fileListResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Path != "." || resp.Parent != nil {
		t.Fatalf("root path/parent = %q/%v, want \".\"/nil", resp.Path, resp.Parent)
	}
	if resp.Total != 2 || resp.Truncated {
		t.Fatalf("total/truncated = %d/%v, want 2/false", resp.Total, resp.Truncated)
	}
	// 目录优先：sub 必须排在 a.md 前面。
	if len(resp.Items) != 2 || resp.Items[0].Name != "sub" || resp.Items[0].Type != "dir" {
		t.Fatalf("items = %+v, want sub dir first", resp.Items)
	}

	// 子目录：path/parent 要能让人继续往上走。
	w = invokeFileList(t, projectDir, `{"path":"sub"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Path != "sub" || resp.Parent == nil || *resp.Parent != "" {
		t.Fatalf("path/parent = %q/%v, want sub/\"\"", resp.Path, resp.Parent)
	}
}

func TestServeAppInvoke_FileListRejectsEscape(t *testing.T) {
	_, reg := setupAppHost(t)
	frontendApp(t, reg, `["file.list"]`)

	w := invokeFileList(t, t.TempDir(), `{"path":"../etc"}`)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403: %s", w.Code, w.Body.String())
	}
}

func TestServeAppInvoke_FileListRejectsFile(t *testing.T) {
	_, reg := setupAppHost(t)
	frontendApp(t, reg, `["file.list"]`)

	projectDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectDir, "a.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	w := invokeFileList(t, projectDir, `{"path":"a.md"}`)
	// A file can never be listed AS a directory, and both statuses say so:
	// Unix reports the read as "not a directory" (400), Windows reports the
	// open as "no such directory" (404). Pinning one of them makes the case red
	// on the other OS while the behavior is identical.
	if w.Code != http.StatusBadRequest && w.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 400 or 404: %s", w.Code, w.Body.String())
	}
	// What must NOT happen is a directory listing of the file's parent.
	if strings.Contains(w.Body.String(), `"items"`) {
		t.Fatalf("a file must not be listed as a directory: %s", w.Body.String())
	}
}

// 截断必须在排序之后：否则“刷新一次换一批”，而且目录优先也会丢。
func TestServeAppInvoke_FileListTruncatesAfterSort(t *testing.T) {
	_, reg := setupAppHost(t)
	frontendApp(t, reg, `["file.list"]`)

	projectDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(projectDir, "zzz-dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range 600 {
		name := filepath.Join(projectDir, fmt.Sprintf("f%04d.txt", i))
		if err := os.WriteFile(name, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	w := invokeFileList(t, projectDir, `{"limit":2}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var resp fileListResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp.Truncated || resp.Total <= 2 || len(resp.Items) != 2 {
		t.Fatalf("truncated/total/items = %v/%d/%d", resp.Truncated, resp.Total, len(resp.Items))
	}
	if resp.Items[0].Type != "dir" || resp.Items[0].Name != "zzz-dir" {
		t.Fatalf("first item = %+v, want the directory to survive truncation", resp.Items[0])
	}
}

func TestServeAppInvoke_FileListRequiresCapability(t *testing.T) {
	_, reg := setupAppHost(t)
	frontendApp(t, reg, `["file.read"]`)

	w := invokeFileList(t, t.TempDir(), `{}`)
	if w.Code != http.StatusForbidden {
		t.Fatalf("status %d, want 403 without file.list declared: %s", w.Code, w.Body.String())
	}
}

// The代发 must fail closed on every input it cannot serve: no project, an
// unreadable directory, and a malformed JSON payload each get their own status,
// because the page shows the status and a generic 500 tells the user nothing.
func TestServeAppInvoke_FileListErrors(t *testing.T) {
	_, reg := setupAppHost(t)
	frontendApp(t, reg, `["file.list"]`)

	// No project cookie at all.
	r := httptest.NewRequest(http.MethodPost, "/api/apps/lite/invoke",
		strings.NewReader(`{"capability":"file.list","payload":{}}`))
	w := httptest.NewRecorder()
	testRouter(r).ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("no project: status %d, want 400 (%s)", w.Code, w.Body.String())
	}

	projectDir := t.TempDir()
	// A directory that does not exist.
	if w := invokeFileList(t, projectDir, `{"path":"nope"}`); w.Code != http.StatusNotFound {
		t.Fatalf("missing dir: status %d, want 404 (%s)", w.Code, w.Body.String())
	}

	// A payload that is not JSON at all.
	r = httptest.NewRequest(http.MethodPost, "/api/apps/lite/invoke",
		strings.NewReader(`{"capability":"file.list","payload":{bad}}`))
	withProjectCookie(r, projectDir)
	w = httptest.NewRecorder()
	testRouter(r).ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("bad payload: status %d, want 400 (%s)", w.Code, w.Body.String())
	}
}
