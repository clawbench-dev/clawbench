package configcenter

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFetchBootstrap_ErrorBranches(t *testing.T) {
	// Bad URL (control character in host).
	if _, err := FetchBootstrap(context.Background(), "http://bad host/", time.Second); err == nil {
		t.Fatal("bad URL accepted")
	}
	// Non-200 with a body.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("boom"))
	}))
	defer srv.Close()
	if _, err := FetchBootstrap(context.Background(), srv.URL, time.Second); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("non-200 err = %v", err)
	}
	// Unparseable JSON.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("not json"))
	}))
	defer srv2.Close()
	if _, err := FetchBootstrap(context.Background(), srv2.URL, time.Second); err == nil {
		t.Fatal("bad json accepted")
	}
	// Empty config (null config field).
	srv3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"version":1}`))
	}))
	defer srv3.Close()
	if _, err := FetchBootstrap(context.Background(), srv3.URL, time.Second); err == nil {
		t.Fatal("empty config accepted")
	}
	// Default timeout path (timeout <= 0).
	srv4 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"version":2,"config":{"tts":{"engine":"openai"}}}`))
	}))
	defer srv4.Close()
	boot, err := FetchBootstrap(context.Background(), srv4.URL, 0)
	if err != nil || boot.Version != 2 {
		t.Fatalf("default timeout bootstrap = %+v, %v", boot, err)
	}
}

func TestFetchUserConfig_ErrorBranches(t *testing.T) {
	// Default timeout path and successful parse.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/config-center/users/bad/config" {
			_, _ = w.Write([]byte("not json"))
			return
		}
		_, _ = w.Write([]byte(`{"identity":"alice","config":{"tts":{"engine":"edge"}}}`))
	}))
	defer srv.Close()
	cfg, err := FetchUserConfig(context.Background(), srv.URL, "alice", 0)
	if err != nil || cfg["tts"] == nil {
		t.Fatalf("user config = %+v, %v", cfg, err)
	}
	// Bad JSON body.
	if _, err := FetchUserConfig(context.Background(), srv.URL, "bad", time.Second); err == nil {
		t.Fatal("bad json accepted")
	}
	// Non-200, non-404.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("denied"))
	}))
	defer srv2.Close()
	if _, err := FetchUserConfig(context.Background(), srv2.URL, "alice", time.Second); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("403 err = %v", err)
	}
	// Unreachable.
	if _, err := FetchUserConfig(context.Background(), "http://127.0.0.1:1", "alice", 100*time.Millisecond); err == nil {
		t.Fatal("unreachable accepted")
	}
	// Bad URL.
	if _, err := FetchUserConfig(context.Background(), "http://bad host/", "alice", time.Second); err == nil {
		t.Fatal("bad url accepted")
	}
}

func TestTruncateBody(t *testing.T) {
	if got := truncateBody([]byte("  short  ")); got != "short" {
		t.Fatalf("truncateBody short = %q", got)
	}
	long := strings.Repeat("a", 250)
	got := truncateBody([]byte(long))
	if len([]rune(got)) != 201 || !strings.HasSuffix(got, "…") {
		t.Fatalf("truncateBody long = %q (len %d)", got, len(got))
	}
	// Multi-byte runes: limit is on runes, not bytes.
	runes := strings.Repeat("中", 250)
	got = truncateBody([]byte(runes))
	if len([]rune(got)) != 201 {
		t.Fatalf("truncateBody rune len = %d", len([]rune(got)))
	}
}

func TestValidate_EmptyAndArrayBranches(t *testing.T) {
	// Empty map is a valid config (no known fields to reject).
	if err := Validate(map[string]any{}); err != nil {
		t.Fatalf("empty config rejected: %v", err)
	}
	// Null value at root → "config must not be empty".
	if err := validateFractionalNumbers("", nil); err == nil {
		t.Fatal("null root accepted")
	}
	// Null inside an array is rejected via the slice branch.
	if err := Validate(map[string]any{"tts": map[string]any{"engines": []any{nil}}}); err == nil {
		t.Fatal("null in array accepted")
	}
	// Fractional inside an array.
	if err := Validate(map[string]any{"chat": map[string]any{"sizes": []any{1.5}}}); err == nil {
		t.Fatal("fractional in array accepted")
	}
}

func TestStripProtected_KeepsScalarAndDropsProtectedDescendant(t *testing.T) {
	patch := StripProtected(map[string]any{
		"tts":  map[string]any{"engine": "openai"},
		"tls":  "scalar-with-protected-descendant",
		"auth": map[string]any{"enterprise": map[string]any{"enabled": true}},
	})
	if patch["tts"].(map[string]any)["engine"] != "openai" {
		t.Fatalf("tts lost: %+v", patch)
	}
	if _, ok := patch["tls"]; ok {
		t.Fatalf("tls with protected descendant kept: %+v", patch)
	}
	if _, ok := patch["auth"]; !ok {
		t.Fatalf("auth kept: %+v", patch)
	}
}

func TestMergeMarkets_MissingKindsAndNilBase(t *testing.T) {
	// remote has a kind the base does not have → new container created.
	got := MergeMarkets(nil, map[string]any{
		"skills": map[string]any{"sources": []any{map[string]any{"id": "a"}}},
	})
	sk, ok := got["skills"].(map[string]any)
	if !ok || sk["sources"] == nil {
		t.Fatalf("skills not merged: %+v", got)
	}
	// A remote kind that is not a map is ignored.
	got = MergeMarkets(map[string]any{}, map[string]any{"apps": "nope"})
	if _, ok := got["apps"]; ok {
		t.Fatalf("non-map apps accepted: %+v", got)
	}
}

func TestMergeSourceLists_DedupByURL(t *testing.T) {
	remote := []any{map[string]any{"url": "http://a"}, "scalar"}
	local := []any{map[string]any{"url": "http://a"}, map[string]any{"url": "http://b"}, "keep-me"}
	out := mergeSourceLists(remote, local)
	if len(out) != 4 {
		t.Fatalf("merged sources = %+v", out)
	}
}

func TestEqual_ValuesEqualMarshalFailure(t *testing.T) {
	if !Equal(map[string]any{"a": 1}, map[string]any{"a": 1}) {
		t.Fatal("equal maps reported unequal")
	}
	if Equal(map[string]any{"a": 1}, map[string]any{"a": 2}) {
		t.Fatal("unequal maps reported equal")
	}
}

func TestLoadInstanceCredential_EmptyAndCorrupt(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.json")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cred, err := LoadInstanceCredential(empty)
	if err != nil || cred.InstanceID != "" {
		t.Fatalf("empty file = %+v, %v", cred, err)
	}
	corrupt := filepath.Join(dir, "corrupt.json")
	if err := os.WriteFile(corrupt, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadInstanceCredential(corrupt); err == nil {
		t.Fatal("corrupt credential accepted")
	}
	// Read error (path is a directory).
	if _, err := LoadInstanceCredential(dir); err == nil {
		t.Fatal("directory as credential accepted")
	}
}

func TestSaveInstanceCredential_ErrorBranches(t *testing.T) {
	dir := t.TempDir()
	// Parent path is a file → MkdirAll fails.
	blocked := filepath.Join(dir, "blocked")
	if err := os.WriteFile(blocked, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SaveInstanceCredential(filepath.Join(blocked, "cred.json"), InstanceCredential{InstanceID: "x"}); err == nil {
		t.Fatal("save under a file path succeeded")
	}
	// Temp path is a directory → write fails.
	path := filepath.Join(dir, "cred.json")
	if err := os.MkdirAll(path+".tmp", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := SaveInstanceCredential(path, InstanceCredential{InstanceID: "x"}); err == nil {
		t.Fatal("save with dir temp path succeeded")
	}
}

func TestRegisterInstance_ErrorBranches(t *testing.T) {
	ctx := context.Background()
	// Bad URL.
	if _, err := RegisterInstance(ctx, "http://bad host/", InstanceReport{}, time.Second); err == nil {
		t.Fatal("bad url accepted")
	}
	// Unreachable.
	if _, err := RegisterInstance(ctx, "http://127.0.0.1:1", InstanceReport{}, 100*time.Millisecond); err == nil {
		t.Fatal("unreachable accepted")
	}
	// Non-201, non-409.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("boom"))
	}))
	defer srv.Close()
	if _, err := RegisterInstance(ctx, srv.URL, InstanceReport{}, time.Second); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("500 err = %v", err)
	}
	// 201 with bad JSON.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("not json"))
	}))
	defer srv2.Close()
	if _, err := RegisterInstance(ctx, srv2.URL, InstanceReport{}, time.Second); err == nil {
		t.Fatal("bad json accepted")
	}
	// 201 with an empty token.
	srv3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"token": "  "})
	}))
	defer srv3.Close()
	if _, err := RegisterInstance(ctx, srv3.URL, InstanceReport{}, time.Second); err == nil {
		t.Fatal("empty token accepted")
	}
	// timeout <= 0 → default 5s.
	srv4 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"token": "tok"})
	}))
	defer srv4.Close()
	tok, err := RegisterInstance(ctx, srv4.URL, InstanceReport{}, 0)
	if err != nil || tok != "tok" {
		t.Fatalf("default timeout register = %q, %v", tok, err)
	}
}

func TestSendHeartbeat_ErrorBranches(t *testing.T) {
	ctx := context.Background()
	cred := InstanceCredential{InstanceID: "i", Token: "t"}
	// Bad URL.
	if err := SendHeartbeat(ctx, "http://bad host/", cred, InstanceReport{}, time.Second); err == nil {
		t.Fatal("bad url accepted")
	}
	// Unreachable.
	if err := SendHeartbeat(ctx, "http://127.0.0.1:1", cred, InstanceReport{}, 100*time.Millisecond); err == nil {
		t.Fatal("unreachable accepted")
	}
	// Non-200, non-401/404.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("boom"))
	}))
	defer srv.Close()
	if err := SendHeartbeat(ctx, srv.URL, cred, InstanceReport{}, time.Second); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("500 err = %v", err)
	}
	// 404 → ErrInstanceRejected.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv2.Close()
	if err := SendHeartbeat(ctx, srv2.URL, cred, InstanceReport{}, time.Second); err == nil {
		t.Fatal("404 not rejected")
	}
	// timeout <= 0 → default 5s.
	srv3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv3.Close()
	if err := SendHeartbeat(ctx, srv3.URL, cred, InstanceReport{}, 0); err != nil {
		t.Fatalf("default timeout heartbeat err = %v", err)
	}
}

func TestReportUserProfile_ErrorBranches(t *testing.T) {
	ctx := context.Background()
	cred := InstanceCredential{InstanceID: "i", Token: "t"}
	// Bad URL.
	if err := ReportUserProfile(ctx, "http://bad host/", cred, "u", UserProfile{}, time.Second); err == nil {
		t.Fatal("bad url accepted")
	}
	// Unreachable.
	if err := ReportUserProfile(ctx, "http://127.0.0.1:1", cred, "u", UserProfile{}, 100*time.Millisecond); err == nil {
		t.Fatal("unreachable accepted")
	}
	// Non-200 → error.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("boom"))
	}))
	defer srv.Close()
	if err := ReportUserProfile(ctx, srv.URL, cred, "u", UserProfile{}, time.Second); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("500 err = %v", err)
	}
	// 401 → rejected.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv2.Close()
	if err := ReportUserProfile(ctx, srv2.URL, cred, "u", UserProfile{}, time.Second); err == nil {
		t.Fatal("401 not rejected")
	}
	// timeout <= 0 → default 5s.
	srv3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv3.Close()
	if err := ReportUserProfile(ctx, srv3.URL, cred, "u", UserProfile{}, 0); err != nil {
		t.Fatalf("default timeout profile err = %v", err)
	}
}

func TestNewInstanceID(t *testing.T) {
	a, err := NewInstanceID()
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewInstanceID()
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != 32 || a == b {
		t.Fatalf("ids = %q %q", a, b)
	}
}
