package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestParseTodoLines(t *testing.T) {
	content := "# 待办\n\n- [ ] 买牛奶\n- [x] 写周报\n* [ ] 倒垃圾\n- 普通条目\n不是列表\n"
	got := parseTodoLines(content)
	want := []struct {
		title string
		done  bool
	}{
		{"买牛奶", false},
		{"写周报", true},
		{"倒垃圾", false},
		{"普通条目", false},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d items: %+v", len(got), got)
	}
	for i, w := range want {
		if got[i].Title != w.title || got[i].Done != w.done {
			t.Fatalf("item %d = %+v, want %q done=%v", i, got[i], w.title, w.done)
		}
	}
}

func TestRenderExport(t *testing.T) {
	md := renderExport([]Todo{{Title: "买牛奶"}, {Title: "写周报", Done: true}})
	if !strings.Contains(md, "# 待办") || !strings.Contains(md, "- [ ] 买牛奶") || !strings.Contains(md, "- [x] 写周报") {
		t.Fatalf("export = %q", md)
	}
}

func TestCapabilityHandlersAgainstPlatform(t *testing.T) {
	t.Setenv("APP_WORKSPACE", t.TempDir())
	project := "/tmp/todo-project"

	var calls []string
	platform := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/apps/_ask":
			_, _ = w.Write([]byte(`{"text":"先做买牛奶"}`))
		case "/api/apps/_read":
			_, _ = w.Write([]byte(`{"content":"- [ ] 买牛奶\n- [x] 写周报\n"}`))
		case "/api/apps/_share":
			_, _ = w.Write([]byte(`{"url":"/share/tok"}`))
		case "/api/apps/_task/list":
			_, _ = w.Write([]byte(`{"tasks":[]}`))
		case "/api/apps/_task":
			_, _ = w.Write([]byte(`{"task":{"id":7}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer platform.Close()

	do := func(fn http.HandlerFunc, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		r.Header.Set(headerPlatform, platform.URL)
		r.Header.Set(headerToken, "tok")
		r.Header.Set(headerProject, project)
		w := httptest.NewRecorder()
		fn(w, r)
		return w
	}

	if w := do(handleImport, `{"path":"TODO.md"}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"imported":2`) {
		t.Fatalf("import: %d %s", w.Code, w.Body.String())
	}
	if w := do(handleSummary, `{}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "先做买牛奶") {
		t.Fatalf("summary: %d %s", w.Code, w.Body.String())
	}
	if w := do(handleShare, `{}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "/share/tok") {
		t.Fatalf("share: %d %s", w.Code, w.Body.String())
	}
	if w := do(handleRemind, `{}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"taskId":7`) {
		t.Fatalf("remind: %d %s", w.Code, w.Body.String())
	}

	want := []string{"/api/apps/_read", "/api/apps/_ask", "/api/apps/_share", "/api/apps/_task/list", "/api/apps/_task"}
	if strings.Join(calls, ",") != strings.Join(want, ",") {
		t.Fatalf("platform calls = %v, want %v", calls, want)
	}
}

// TestImportMissingFileExplainsItself pins the shape of the "file not found"
// answer.
//
// The import field is prefilled with TODO.md, which most projects do not have, so
// this is the FIRST thing many users hit. Relaying the platform error verbatim
// gave them `platform returned 404: {"error":"文件未找到: TODO.md"}` — it never
// said which field to change or that the path is relative to the project, and
// the platform's own wording leaked straight into the app's UI.
func TestImportMissingFileExplainsItself(t *testing.T) {
	t.Setenv("APP_WORKSPACE", t.TempDir())

	platform := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"文件未找到: TODO.md","msgKey":"FileNotFound"}`))
	}))
	defer platform.Close()

	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"path":"TODO.md"}`))
	r.Header.Set(headerPlatform, platform.URL)
	r.Header.Set(headerToken, "tok")
	r.Header.Set(headerProject, "/tmp/todo-project")
	w := httptest.NewRecorder()
	handleImport(w, r)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (a missing file is not a gateway failure)", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "TODO.md") {
		t.Fatalf("the answer must name the file: %s", body)
	}
	if !strings.Contains(body, "项目里没有") {
		t.Fatalf("the answer must say the file does not exist: %s", body)
	}
	if strings.Contains(body, "platform returned") {
		t.Fatalf("the platform's raw error must not leak into the UI: %s", body)
	}
}

// TestImportFileReadUsesP project — sanity: an existing file still imports.
func TestImportStillWorksWhenTheFileExists(t *testing.T) {
	t.Setenv("APP_WORKSPACE", t.TempDir())

	platform := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"content":"- [ ] 买牛奶\n"}`))
	}))
	defer platform.Close()

	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"path":"docs/plan.md"}`))
	r.Header.Set(headerPlatform, platform.URL)
	r.Header.Set(headerToken, "tok")
	r.Header.Set(headerProject, "/tmp/todo-project")
	w := httptest.NewRecorder()
	handleImport(w, r)

	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"imported":1`) {
		t.Fatalf("import: %d %s", w.Code, w.Body.String())
	}
}

// TestCallPlatformRejectsForgedPlatformHeader pins the SSRF guard: the platform
// address is a header, so a local process can point it anywhere. Every such
// header must be refused before a request goes out, and the app must not fall
// back to actually calling whatever the header named.
func TestCallPlatformRejectsForgedPlatformHeader(t *testing.T) {
	var hits int32
	reachable := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer reachable.Close()
	port := reachable.URL[strings.LastIndex(reachable.URL, ":")+1:]

	forged := []string{
		"http://169.254.169.254",    // 云元数据
		"https://example.com",       // 外网
		"http://192.0.2.10:" + port, // 别的主机（TEST-NET-1，不会出现在本机网卡上）
		"ftp://127.0.0.1:" + port,   // 非 http(s)
		"127.0.0.1:" + port,         // 不是绝对地址
		"http://",                   // 没有主机
		"",                          // 头缺失
	}
	for _, base := range forged {
		r := httptest.NewRequest(http.MethodPost, "/", http.NoBody)
		if base != "" {
			r.Header.Set(headerPlatform, base)
		}
		r.Header.Set(headerToken, "tok")
		if _, err := callPlatform(r, "/api/apps/_notify", map[string]any{"title": "x"}); err == nil {
			t.Fatalf("%q: forged platform header was accepted", base)
		}
	}
	if got := atomic.LoadInt32(&hits); got != 0 {
		t.Fatalf("the forged header still triggered %d outbound request(s)", got)
	}

	// localhost is the same machine as 127.0.0.1 and must keep working.
	r := httptest.NewRequest(http.MethodPost, "/", http.NoBody)
	r.Header.Set(headerPlatform, "http://localhost:"+port+"/")
	r.Header.Set(headerToken, "tok")
	if _, err := callPlatform(r, "/api/apps/_notify", map[string]any{"title": "x"}); err != nil {
		t.Fatalf("localhost platform address rejected: %v", err)
	}
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Fatalf("platform hits = %d, want 1", got)
	}

	// A LAN address of this machine is how the page is opened from a phone or
	// another computer; the app must still accept it as its platform. Only the
	// guard is asserted: httptest listens on loopback only, so the call itself
	// could not complete over the LAN address.
	if ip := firstLANIPv4(); ip != "" {
		r := httptest.NewRequest(http.MethodPost, "/", http.NoBody)
		r.Header.Set(headerPlatform, "http://"+ip+":"+port)
		if _, err := platformBase(r); err != nil {
			t.Fatalf("local interface address %s rejected: %v", ip, err)
		}
	}

}

// TestIsLocalHostOnlyAcceptsLiterals pins the rule the guard depends on.
//
// The platform reports its own loopback address (internal/handler/apps.go), so
// the app never has to judge whether a DNS name means "this machine" — a
// question it cannot answer when the name resolves to a router's public IP
// behind NAT. That was the reported bug: opening your own instance by domain
// made every platform call fail with "is not on this machine".
//
// Names therefore stay rejected; literals this machine owns are accepted.
func TestIsLocalHostOnlyAcceptsLiterals(t *testing.T) {
	accepted := []string{"localhost", "LOCALHOST", "127.0.0.1", "::1"}
	if ip := firstLANIPv4(); ip != "" {
		accepted = append(accepted, ip)
	}
	for _, host := range accepted {
		if !isLocalHost(host) {
			t.Errorf("%q should be treated as this machine", host)
		}
	}

	rejected := []string{
		"",                // 空主机
		"example.com",     // 域名：不解析，直接拒（平台现在只报回环地址）
		"169.254.169.254", // 云元数据
		"192.0.2.10",      // TEST-NET-1，不会出现在本机网卡上
		"8.8.8.8",         // 公网
	}
	for _, host := range rejected {
		if isLocalHost(host) {
			t.Errorf("%q must not be treated as this machine", host)
		}
	}
}

// firstLANIPv4 returns one non-loopback IPv4 of this machine, or "" when the
// machine has none (CI containers often only have loopback).
func firstLANIPv4() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	for _, a := range addrs {
		ipnet, ok := a.(*net.IPNet)
		if !ok || ipnet.IP.IsLoopback() || ipnet.IP.To4() == nil {
			continue
		}
		return ipnet.IP.String()
	}
	return ""
}
