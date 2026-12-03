package dingtalk

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"clawbench/internal/model"
)

func TestSplitMarkdown_Empty(t *testing.T) {
	got := splitMarkdown("", 100)
	if len(got) != 1 || got[0] != "" {
		t.Fatalf("expected one empty segment, got %#v", got)
	}
}

func TestSplitMarkdown_ShortUnchanged(t *testing.T) {
	text := "hello\nworld\n\nsecond para"
	got := splitMarkdown(text, 100)
	if len(got) != 1 {
		t.Fatalf("expected 1 segment, got %d: %#v", len(got), got)
	}
	if !strings.Contains(got[0], "hello") || !strings.Contains(got[0], "second para") {
		t.Errorf("segment lost content: %q", got[0])
	}
}

func TestSplitMarkdown_ParagraphsAndOrder(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 10; i++ {
		sb.WriteString("para ")
		sb.WriteString(strings.Repeat("x", 40))
		sb.WriteString(" line\n")
		sb.WriteString("\n")
	}
	got := splitMarkdown(sb.String(), 100)
	if len(got) < 2 {
		t.Fatalf("expected multiple segments, got %d", len(got))
	}
	joined := strings.Join(got, "\n")
	if !strings.Contains(joined, "para "+strings.Repeat("x", 40)) {
		t.Fatal("segmentation lost paragraphs")
	}
	if !strings.HasPrefix(got[0], "para ") {
		t.Errorf("first segment does not start with first paragraph: %q", got[0])
	}
	for _, s := range got {
		if utf8.RuneCountInString(s) > 100 {
			t.Errorf("segment over rune cap (%d): %.40q…", utf8.RuneCountInString(s), s)
		}
	}
}

func TestSplitMarkdown_FenceBalanceOnOversizedCode(t *testing.T) {
	text := "intro para\n\n```go\n" +
		strings.Repeat("fmt.Println()\n", 30) +
		"```\n\noutro para"
	got := splitMarkdown(text, 100)
	for i, s := range got {
		if n := strings.Count(s, "```"); n%2 != 0 {
			t.Errorf("segment %d has unbalanced fences (%d markers): %.60q…", i, n, s)
		}
	}
	joined := strings.Join(got, "\n")
	if !strings.Contains(joined, "intro para") || !strings.Contains(joined, "outro para") {
		t.Error("intro/outro lost")
	}
	if strings.Count(joined, "fmt.Println()") != 30 {
		t.Errorf("code lines lost: %d", strings.Count(joined, "fmt.Println()"))
	}
}

func TestSplitMarkdown_ReopensFenceWithInfo(t *testing.T) {
	text := "```python\n" + strings.Repeat("print(1)\n", 40) + "```\n"
	got := splitMarkdown(text, 60)
	if len(got) < 2 {
		t.Fatalf("expected split, got %d segments", len(got))
	}
	if !strings.HasSuffix(got[0], "```") {
		t.Errorf("first chunk must close the fence, got %.40q", tailOf(got[0], 40))
	}
	if !strings.HasPrefix(got[1], "```python") {
		t.Errorf("second chunk must re-open with the info hint, got %.40q", headOf(got[1], 40))
	}
}

func TestSplitMarkdown_HeadingBreaks(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("### A\n")
	sb.WriteString(strings.Repeat("a", 60) + "\n")
	sb.WriteString("### B\n")
	sb.WriteString(strings.Repeat("b", 60) + "\n")
	got := splitMarkdown(sb.String(), 80)
	if len(got) < 2 {
		t.Fatalf("expected split at heading, got %d segments", len(got))
	}
}

func TestSplitMarkdown_CJKRuneCount(t *testing.T) {
	text := strings.Repeat("中", 50) + "\n\n" + strings.Repeat("文", 50)
	got := splitMarkdown(text, 60)
	if len(got) != 2 {
		t.Fatalf("expected 2 segments for CJK, got %d: %#v", len(got), got)
	}
	for _, s := range got {
		if utf8.RuneCountInString(s) > 60 {
			t.Errorf("segment over rune cap: %d", utf8.RuneCountInString(s))
		}
	}
}

func TestSplitMarkdown_SingleLongLine(t *testing.T) {
	text := strings.Repeat("x", 250)
	got := splitMarkdown(text, 100)
	if len(got) < 3 {
		t.Fatalf("expected long line to split, got %d", len(got))
	}
	joined := strings.ReplaceAll(strings.Join(got, ""), "\n", "")
	if joined != text {
		t.Error("long line lost content")
	}
}

func headOf(s string, n int) string {
	if len(s) < n {
		return s
	}
	return s[:n]
}

func tailOf(s string, n int) string {
	if len(s) < n {
		return s
	}
	return s[len(s)-n:]
}

func TestDegradeTables_NarrowToBullets(t *testing.T) {
	md := "| Name | Age |\n|---|---|\n| Ann | 3 |\n| Bob | 4 |\n"
	got := degradeTables(md)
	if strings.Contains(got, "|---|") {
		t.Fatalf("table not degraded: %q", got)
	}
	if !strings.Contains(got, "**Ann**") || !strings.Contains(got, "- Age: 3") {
		t.Errorf("expected bullet form, got %q", got)
	}
}

func TestDegradeTables_WideToCodeBlock(t *testing.T) {
	md := "| a | b | c | d |\n|---|---|---|---|\n| 1 | 2 | 3 | 4 |\n"
	got := degradeTables(md)
	if !strings.Contains(got, "```\n| a | b | c | d |") {
		t.Errorf("wide table should become a code block, got %q", got)
	}
}

func TestDegradeTables_ManyRowsToCodeBlock(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("| k | v |\n|---|---|\n")
	for i := 0; i < tableDegradeMaxRows+1; i++ {
		sb.WriteString("| key | val |\n")
	}
	got := degradeTables(sb.String())
	if !strings.HasPrefix(strings.TrimSpace(got), "```") {
		t.Errorf("long table should become a code block, got %.40q", got)
	}
}

func TestDegradeTables_KeepsFenceContent(t *testing.T) {
	md := "```\n| a | b |\n|---|---|\n| 1 | 2 |\n```\n"
	got := degradeTables(md)
	if got != md {
		t.Errorf("table inside a code fence must stay verbatim: %q", got)
	}
}

func TestDegradeTables_NoTable(t *testing.T) {
	md := "normal text with | pipe but no separator\n"
	got := degradeTables(md)
	if got != md {
		t.Errorf("non-table content changed: %q", got)
	}
}

func TestSanitizeZipEntryName(t *testing.T) {
	for _, name := range []string{"../../etc/passwd", "..", "", "a\\b:c", "正常标题"} {
		got := sanitizeZipEntryName(name)
		if strings.ContainsAny(got, "/\\:*?\"<>|") {
			t.Errorf("unsafe chars kept in %q -> %q", name, got)
		}
		if got == "." || got == ".." {
			t.Errorf("dot name kept: %q", got)
		}
	}
	if got := sanitizeZipEntryName(strings.Repeat("长", 100)); len([]rune(got)) > 60 {
		t.Errorf("long name not clamped: %d runes", len([]rune(got)))
	}
}

func TestMarkdownZipPath_CreatesFile(t *testing.T) {
	path, err := markdownZipPath("标题", "# hi\ncontent")
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	defer func() { _ = os.Remove(path) }()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("zip file missing: %v", err)
	}
}

// --- sendLongMarkdown over a stub robot API ---

type sentCapture struct {
	mu     sync.Mutex
	bodies []map[string]any
}

func (s *sentCapture) add(payload map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bodies = append(s.bodies, payload)
}

func (s *sentCapture) snapshot() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]map[string]any, len(s.bodies))
	copy(out, s.bodies)
	return out
}

func stubRobotServer(t *testing.T, capture *sentCapture) (*httptest.Server, func()) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Errorf("bad payload: %v (%s)", err, body)
		}
		capture.add(payload)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	origSend := dingtalkRobotSendURL
	origToken := dingtalkTokenURL
	dingtalkRobotSendURL = srv.URL
	dingtalkTokenURL = srv.URL
	return srv, func() {
		waitStreamFrames(t)
		dingtalkRobotSendURL = origSend
		dingtalkTokenURL = origToken
		srv.Close()
	}
}

func stubManager() *Manager {
	m := NewManager(&model.DingTalkConfig{AppKey: "app"})
	m.cachedToken = "tok"
	m.cachedExp = time.Now().Add(time.Hour)
	return m
}

func markdownTexts(bodies []map[string]any) []string {
	var out []string
	for _, b := range bodies {
		if b["msgKey"] != "sampleMarkdown" {
			continue
		}
		param, _ := b["msgParam"].(string)
		var p struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal([]byte(param), &p)
		out = append(out, p.Text)
	}
	return out
}

func fileMsgCount(bodies []map[string]any) int {
	n := 0
	for _, b := range bodies {
		if b["msgKey"] == "sampleFile" {
			n++
		}
	}
	return n
}

func TestSendLongMarkdown_SinglePartPassthrough(t *testing.T) {
	capture := &sentCapture{}
	_, cleanup := stubRobotServer(t, capture)
	defer cleanup()
	m := stubManager()

	if err := m.sendLongMarkdown(context.Background(), userTarget("u1"), "T", "short body"); err != nil {
		t.Fatalf("send: %v", err)
	}
	texts := markdownTexts(capture.snapshot())
	if len(texts) != 1 || texts[0] != "short body" {
		t.Fatalf("expected single verbatim message, got %#v", texts)
	}
}

func TestSendLongMarkdown_SplitsWithPrefixes(t *testing.T) {
	capture := &sentCapture{}
	_, cleanup := stubRobotServer(t, capture)
	defer cleanup()
	m := stubManager()

	var sb strings.Builder
	for i := 0; i < 20; i++ {
		sb.WriteString("para ")
		sb.WriteString(strings.Repeat("x", 400))
		sb.WriteString("\n\n")
	}
	if err := m.sendLongMarkdown(context.Background(), userTarget("u1"), "T", sb.String()); err != nil {
		t.Fatalf("send: %v", err)
	}
	texts := markdownTexts(capture.snapshot())
	if len(texts) < 2 {
		t.Fatalf("expected multiple segments, got %d", len(texts))
	}
	if len(texts) > segMaxCount {
		t.Fatalf("segments exceed cap: %d", len(texts))
	}
	for i, txt := range texts {
		if !strings.HasPrefix(txt, "(") && !strings.HasPrefix(txt, "（") {
			t.Errorf("segment %d missing numeric prefix: %.30q", i, txt)
		}
	}
}

func TestSendLongMarkdown_CapAttachesZipFile(t *testing.T) {
	capture := &sentCapture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)
		capture.add(payload)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "media") {
			_, _ = w.Write([]byte(`{"errcode":0,"media_id":"@media1","type":"file"}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	origSend := dingtalkRobotSendURL
	origToken := dingtalkTokenURL
	origUpload := dingtalkMediaUploadURL
	dingtalkRobotSendURL = srv.URL
	dingtalkTokenURL = srv.URL
	dingtalkMediaUploadURL = srv.URL + "/media/upload"
	defer func() {
		dingtalkRobotSendURL = origSend
		dingtalkTokenURL = origToken
		dingtalkMediaUploadURL = origUpload
	}()
	m := stubManager()

	var sb strings.Builder
	for i := 0; i < 60; i++ {
		sb.WriteString(strings.Repeat("x", 1500))
		sb.WriteString("\n\n")
	}
	if err := m.sendLongMarkdown(context.Background(), userTarget("u1"), "Title", sb.String()); err != nil {
		t.Fatalf("send: %v", err)
	}
	texts := markdownTexts(capture.snapshot())
	if len(texts) != segMaxCount {
		t.Fatalf("expected %d segments, got %d", segMaxCount, len(texts))
	}
	if n := fileMsgCount(capture.snapshot()); n != 1 {
		t.Errorf("expected one zip file message, got %d", n)
	}
}
