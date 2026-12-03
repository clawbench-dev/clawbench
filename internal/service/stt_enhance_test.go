package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/stt"
)

// resetSTTEnhance clears the package cache and points the config at cfg for the
// duration of the test.
func resetSTTEnhance(t *testing.T, cfg model.STTConfig, dataDir string) {
	t.Helper()
	oldCfg, oldDir := model.ConfigInstance, model.DataDir
	model.ConfigInstance = model.Config{}
	model.ConfigInstance.STT = cfg
	model.DataDir = dataDir
	sttEnhanceMu.Lock()
	sttEnhanceMap = map[string]sttEnhanceEntry{}
	sttEnhanceLoaded = false
	sttEnhanceMu.Unlock()
	t.Cleanup(func() {
		model.ConfigInstance, model.DataDir = oldCfg, oldDir
		sttEnhanceMu.Lock()
		sttEnhanceMap = map[string]sttEnhanceEntry{}
		sttEnhanceLoaded = false
		sttEnhanceMu.Unlock()
	})
}

func TestSTTDocTerms(t *testing.T) {
	doc := "# ClawBench 架构\n\n" +
		"## 常用命令\n\n" +
		"项目叫 **ClawBench**，也有人写「火山引擎」。\n\n" +
		"流式识别在 `useLiveNotes.ts` 里，接口走 ACP。\n\n" +
		"```bash\ngo test ./...\n```\n"
	terms := STTDocTerms(doc)
	got := map[string]bool{}
	for _, term := range terms {
		got[term] = true
	}
	for _, want := range []string{"ClawBench", "火山引擎", "useLiveNotes.ts", "ACP", "ClawBench 架构"} {
		if !got[want] {
			t.Errorf("missing %q in %v", want, terms)
		}
	}
	if got["常用命令"] {
		t.Error("a generic heading should not become a hotword")
	}
	if got["go test"] || got["./..."] {
		t.Errorf("fenced code should not contribute terms: %v", terms)
	}
	if got["项目叫"] {
		t.Errorf("prose around the term should not be lifted: %v", terms)
	}
}

func TestSTTEnhancementModes(t *testing.T) {
	project := t.TempDir()

	// Off by default: nothing is sent.
	resetSTTEnhance(t, model.STTConfig{HotwordMode: "off", ContextMode: "off"}, t.TempDir())
	if h, c := STTEnhancement(project, stt.Limits{MaxHotwords: 10, MaxContextRunes: 10}); h != nil || c != "" {
		t.Fatalf("off modes returned %v / %q", h, c)
	}

	// Manual: the configured text, clamped to the engine's budget.
	resetSTTEnhance(t, model.STTConfig{
		HotwordMode: "manual",
		Hotwords:    "ClawBench，ACP；火山引擎",
		ContextMode: "manual",
		ContextText: "我们在聊语音识别。",
	}, t.TempDir())
	h, c := STTEnhancement(project, stt.Limits{MaxHotwords: 2, MaxContextRunes: 3})
	if len(h) != 2 || h[0] != "ClawBench" || h[1] != "ACP" {
		t.Fatalf("manual hotwords = %v", h)
	}
	if c != "我们在" {
		t.Fatalf("manual context = %q, want it clamped to 3 runes", c)
	}

	// An engine with no list/context gets nothing, whatever the mode says.
	resetSTTEnhance(t, model.STTConfig{HotwordMode: "manual", Hotwords: "a", ContextMode: "manual", ContextText: "b"}, t.TempDir())
	if h, c := STTEnhancement(project, stt.Limits{}); h != nil || c != "" {
		t.Fatalf("table engine got %v / %q", h, c)
	}
}

func TestSTTEnhancementAutoUsesProjectDocument(t *testing.T) {
	project := t.TempDir()
	writeDoc := func(text string) {
		if err := os.WriteFile(filepath.Join(project, "AGENTS.md"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeDoc("# 项目\n\n**ClawBench** 是一个多端 AI 工作台。\n")

	resetSTTEnhance(t, model.STTConfig{HotwordMode: "auto", ContextMode: "auto"}, t.TempDir())

	oldSummary := sttSummarizeDoc
	calls := 0
	sttSummarizeDoc = func(_ context.Context, doc string) (string, error) {
		calls++
		return "第一版摘要", nil
	}
	t.Cleanup(func() { sttSummarizeDoc = oldSummary })

	h, c := STTEnhancement(project, stt.Limits{MaxHotwords: 50, MaxContextRunes: 200})
	if c != "第一版摘要" {
		t.Fatalf("context = %q", c)
	}
	found := false
	for _, term := range h {
		if term == "ClawBench" {
			found = true
		}
	}
	if !found {
		t.Fatalf("hotwords = %v, want the bold project name", h)
	}

	// A second call must hit the cache (no second model call)…
	STTEnhancement(project, stt.Limits{MaxHotwords: 50, MaxContextRunes: 200})
	if calls != 1 {
		t.Fatalf("summarizer called %d times, want 1 (cached)", calls)
	}

	// …until the document changes.
	sttSummarizeDoc = func(_ context.Context, _ string) (string, error) {
		calls++
		return "第二版摘要", nil
	}
	writeDoc("# 项目\n\n**ClawBench** 更新了。\n\n新词 **ACP**。\n")
	if _, c := STTEnhancement(project, stt.Limits{MaxHotwords: 50, MaxContextRunes: 200}); c != "第二版摘要" {
		t.Fatalf("context after edit = %q, want a fresh summary", c)
	}
	if calls != 2 {
		t.Fatalf("summarizer called %d times, want 2", calls)
	}
}

func TestSTTEnhancementFallsBackWithoutModel(t *testing.T) {
	project := t.TempDir()
	doc := "# 项目\n\n这是项目的说明文字，用来兜底。\n"
	if err := os.WriteFile(filepath.Join(project, "AGENTS.md"), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	resetSTTEnhance(t, model.STTConfig{ContextMode: "auto"}, t.TempDir())

	oldSummary := sttSummarizeDoc
	sttSummarizeDoc = func(context.Context, string) (string, error) {
		return "", errNoSummaryModel
	}
	t.Cleanup(func() { sttSummarizeDoc = oldSummary })

	_, c := STTEnhancement(project, stt.Limits{MaxContextRunes: 200})
	if c == "" {
		t.Fatal("no model configured must still yield the document extract, not silence")
	}
}
