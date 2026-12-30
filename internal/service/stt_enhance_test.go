package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/projectdoc"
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

func containsTerm(terms []string, want string) bool {
	for _, term := range terms {
		if term == want {
			return true
		}
	}
	return false
}

func TestParseSTTEnrichment(t *testing.T) {
	got, err := parseSTTEnrichment(`{"context":"项目说明","terms":["ClawBench","ACP"]}`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got.Context != "项目说明" || len(got.Terms) != 2 {
		t.Fatalf("got %+v", got)
	}

	// A fenced answer with prose around it is still the same answer.
	got, err = parseSTTEnrichment("好的，结果如下：\n```json\n{\"context\":\"说明\",\"terms\":[\"ACP\"]}\n```")
	if err != nil || got.Context != "说明" || len(got.Terms) != 1 {
		t.Fatalf("fenced answer: %+v, %v", got, err)
	}

	// Terms that are sentences or duplicates are dropped.
	got, _ = parseSTTEnrichment(`{"context":"说明","terms":["ACP","ACP","这是一个完整的句子。",""]}`)
	if len(got.Terms) != 1 || got.Terms[0] != "ACP" {
		t.Fatalf("terms = %v, want only ACP", got.Terms)
	}

	for _, bad := range []string{"", "没有 JSON", "{}", `{"context":"","terms":[]}`} {
		if _, err := parseSTTEnrichment(bad); err == nil {
			t.Errorf("parseSTTEnrichment(%q) should fail", bad)
		}
	}
}

func waitForSTTCondition(t *testing.T, cond func() bool) {
	t.Helper()
	// Generous ceiling: the condition is met by a background goroutine that
	// also writes the on-disk cache, and the Windows runner's temp-dir I/O made
	// the 2s window flaky (measured: "condition not met within 2s"). This is a
	// bound on how long a PASSING run waits, not a timeout assertion.
	const limit = 15 * time.Second
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("condition not met within %s", limit)
}

// TestSTTEnhancementAutoUsesProjectDocument covers the two-stage answer: the
// first open gets the document extract immediately (never waits for the model),
// the summary arrives in the background and the next open uses it.
func TestSTTEnhancementAutoUsesProjectDocument(t *testing.T) {
	project := t.TempDir()
	writeDoc := func(text string) {
		if err := os.WriteFile(filepath.Join(project, "AGENTS.md"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeDoc("# 项目\n\n**ClawBench** 是一个多端 AI 工作台。\n")

	resetSTTEnhance(t, model.STTConfig{HotwordMode: "auto", ContextMode: "auto"}, t.TempDir())
	pid := int64(1)
	model.ReplaceProviders([]*model.Provider{{
		ID: pid, Name: "Test", Protocol: model.ProviderProtocolOpenAI,
		BaseURL: "http://summary.invalid", APIKey: "k", AuthMode: model.ProviderAuthAuto,
	}})
	model.ConfigInstance.HelperModel.ProviderID = &pid
	model.ConfigInstance.HelperModel.Model = "summary-model"

	oldEnrich := sttEnrichDoc
	calls := 0
	sttEnrichDoc = func(_ context.Context, doc string) (sttEnriched, error) {
		calls++
		if strings.Contains(doc, "ACP") {
			return sttEnriched{Context: "第二版摘要", Terms: []string{"ACP"}}, nil
		}
		return sttEnriched{Context: "第一版摘要", Terms: []string{"ClawBench", "语音识别"}}, nil
	}
	t.Cleanup(func() { sttEnrichDoc = oldEnrich })

	limits := stt.Limits{MaxHotwords: 50, MaxContextRunes: 200}
	h, c := STTEnhancement(project, limits)
	if c == "" || c == "第一版摘要" {
		t.Fatalf("the first open must return the document extract, not wait for the model: %q", c)
	}
	if !strings.Contains(c, "ClawBench") {
		t.Fatalf("extract = %q", c)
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

	waitForSTTCondition(t, func() bool {
		_, c := STTEnhancement(project, limits)
		return c == "第一版摘要"
	})
	if calls != 1 {
		t.Fatalf("model called %d times, want 1", calls)
	}
	// The model's own terms land in the same cache entry, merged after the
	// structural ones.
	h, _ = STTEnhancement(project, limits)
	if !containsTerm(h, "语音识别") || !containsTerm(h, "ClawBench") {
		t.Fatalf("hotwords = %v, want structural + model terms", h)
	}

	// A later open must hit the cache, not call the model again.
	STTEnhancement(project, limits)
	if calls != 1 {
		t.Fatalf("summarizer called %d times, want the cached summary", calls)
	}

	// Editing the document serves the new extract immediately, then the new
	// summary once it lands.
	writeDoc("# 项目\n\n**ClawBench** 更新了。\n\n新词 **ACP**。\n")
	if _, c := STTEnhancement(project, limits); c == "第二版摘要" {
		t.Fatal("a changed document must not return the old summary")
	}
	waitForSTTCondition(t, func() bool {
		_, c := STTEnhancement(project, limits)
		return c == "第二版摘要"
	})
	if calls != 2 {
		t.Fatalf("summarizer called %d times, want 2", calls)
	}
}

// TestSTTEnhancementNoModelNeverSummarizes locks the no-model case: nothing is
// called, nothing is retried, and the extract is used as the context.
func TestSTTEnhancementNoModelNeverSummarizes(t *testing.T) {
	project := t.TempDir()
	doc := "# 项目\n\n这是项目的说明文字，用来兜底。\n"
	if err := os.WriteFile(filepath.Join(project, "AGENTS.md"), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	// No HelperModel endpoint: modelKey is empty.
	resetSTTEnhance(t, model.STTConfig{ContextMode: "auto"}, t.TempDir())

	oldEnrich := sttEnrichDoc
	calls := 0
	sttEnrichDoc = func(context.Context, string) (sttEnriched, error) {
		calls++
		return sttEnriched{}, errNoSummaryModel
	}
	t.Cleanup(func() { sttEnrichDoc = oldEnrich })

	limits := stt.Limits{MaxContextRunes: 200}
	_, first := STTEnhancement(project, limits)
	_, second := STTEnhancement(project, limits)
	// 故意等待：给可能存在的后台 goroutine 一个运行窗口（否定断言，无正向信号）。
	time.Sleep(50 * time.Millisecond)
	if calls != 0 {
		t.Fatalf("model called %d times with no model configured", calls)
	}
	if first == "" || first != second {
		t.Fatalf("contexts = %q / %q, want the same extract twice", first, second)
	}
}

// TestSTTEnhancementPreview covers the settings preview: it waits for the model,
// caches the result, and only re-runs on an explicit refresh.
func TestSTTEnhancementPreview(t *testing.T) {
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "AGENTS.md"), []byte("# 项目\n\n**ClawBench** 说明\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	resetSTTEnhance(t, model.STTConfig{HotwordMode: "auto", ContextMode: "auto"}, t.TempDir())
	pid := int64(1)
	model.ReplaceProviders([]*model.Provider{{
		ID: pid, Name: "Test", Protocol: model.ProviderProtocolOpenAI,
		BaseURL: "http://summary.invalid", APIKey: "k", AuthMode: model.ProviderAuthAuto,
	}})
	model.ConfigInstance.HelperModel.ProviderID = &pid
	model.ConfigInstance.HelperModel.Model = "summary-model"

	oldEnrich := sttEnrichDoc
	calls := 0
	sttEnrichDoc = func(context.Context, string) (sttEnriched, error) {
		calls++
		return sttEnriched{Context: "模型给的上下文", Terms: []string{"ACP"}}, nil
	}
	t.Cleanup(func() { sttEnrichDoc = oldEnrich })

	limits := stt.Limits{MaxHotwords: 50, MaxContextRunes: 200}
	view := STTEnhancementPreview(project, limits, false)
	if view.Source != "model" || view.Context != "模型给的上下文" {
		t.Fatalf("view = %+v", view)
	}
	if !containsTerm(view.Hotwords, "ACP") || !containsTerm(view.Hotwords, "ClawBench") {
		t.Fatalf("hotwords = %v, want structural + model terms", view.Hotwords)
	}
	if view.Document != "AGENTS.md" || !view.ModelReady {
		t.Fatalf("document/model = %q/%v", view.Document, view.ModelReady)
	}

	// Cached: a second look must not call the model again.
	STTEnhancementPreview(project, limits, false)
	if calls != 1 {
		t.Fatalf("model called %d times, want the cached answer", calls)
	}

	// Refresh forces a new call.
	STTEnhancementPreview(project, limits, true)
	if calls != 2 {
		t.Fatalf("refresh called the model %d times, want 2 total", calls)
	}

	// No model: the preview shows the extract and says so.
	model.ConfigInstance.HelperModel = model.HelperModelConfig{}
	view = STTEnhancementPreview(project, limits, true)
	if view.Source != "extract" || view.ModelReady {
		t.Fatalf("no-model view = %+v", view)
	}

	// Manual mode does not touch the document at all.
	resetSTTEnhance(t, model.STTConfig{HotwordMode: "manual", Hotwords: "A，B", ContextMode: "manual", ContextText: "手动上下文"}, t.TempDir())
	view = STTEnhancementPreview(project, limits, false)
	if view.Source != "manual" || view.Context != "手动上下文" || len(view.Hotwords) != 2 {
		t.Fatalf("manual view = %+v", view)
	}

	// Both off.
	resetSTTEnhance(t, model.STTConfig{}, t.TempDir())
	if view := STTEnhancementPreview(project, limits, false); view.Source != "off" {
		t.Fatalf("off view = %+v", view)
	}
}

// TestSTTSummaryModelKeyUsesProviderDefault covers the other half of #786.
//
// Leaving the model name blank means "use the bound provider's default" (the
// request path resolves it through SummaryModel). The enhancement gate used to
// read the raw Model field, so that configuration produced an empty key and
// turned the whole feature off: no background summary, and the settings preview
// reported "no model configured" while a model really was available.
func TestSTTSummaryModelKeyUsesProviderDefault(t *testing.T) {
	model.ReplaceProviders([]*model.Provider{{
		ID:           7,
		Name:         "Summary",
		Protocol:     model.ProviderProtocolOpenAI,
		BaseURL:      "https://summary.invalid",
		APIKey:       "k",
		Models:       []string{"provider-default"},
		DefaultModel: "provider-default",
	}})
	t.Cleanup(func() { model.ReplaceProviders(nil) })

	resetSTTEnhance(t, model.STTConfig{}, t.TempDir())
	pid := int64(7)
	model.ConfigInstance.HelperModel.ProviderID = &pid
	model.ConfigInstance.HelperModel.Model = ""

	if got := sttSummaryModelKey(); got != "provider-default" {
		t.Fatalf("sttSummaryModelKey() = %q, want the provider default", got)
	}

	// An explicit name still wins over the provider default.
	model.ConfigInstance.HelperModel.Model = "explicit"
	if got := sttSummaryModelKey(); got != "explicit" {
		t.Fatalf("sttSummaryModelKey() = %q, want the explicit model", got)
	}

	// A provider that curates no default leaves the key empty: the caller then
	// falls back to its own constant, and the enhancement is not gated on it.
	model.ConfigInstance.HelperModel.Model = ""
	model.ReplaceProviders([]*model.Provider{{
		ID:       7,
		Name:     "Summary",
		Protocol: model.ProviderProtocolOpenAI,
		BaseURL:  "https://summary.invalid",
		APIKey:   "k",
	}})
	if got := sttSummaryModelKey(); got != "" {
		t.Fatalf("sttSummaryModelKey() = %q, want empty when no model is known", got)
	}
}

// TestSTTEnhancementStaleSnapshotDoesNotResummarize 钉住「已经摘要过的文档不再
// 调模型」：sttEnhanceCached 读到的快照可能已经过期（后台摘要刚好在它读完之后
// 落地并清掉 in-flight 标记）。判定必须在锁内重新读缓存，信调用方传来的旧快照
// 就会为同一份文档再起一次模型调用——CI 上偶发「model called 2 times」就是它。
func TestSTTEnhancementStaleSnapshotDoesNotResummarize(t *testing.T) {
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "AGENTS.md"), []byte("# 项目\n\n**ClawBench** 说明\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	resetSTTEnhance(t, model.STTConfig{HotwordMode: "auto", ContextMode: "auto"}, t.TempDir())
	pid := int64(1)
	model.ReplaceProviders([]*model.Provider{{
		ID: pid, Name: "Test", Protocol: model.ProviderProtocolOpenAI,
		BaseURL: "http://summary.invalid", APIKey: "k", AuthMode: model.ProviderAuthAuto,
	}})
	model.ConfigInstance.HelperModel.ProviderID = &pid
	model.ConfigInstance.HelperModel.Model = "summary-model"

	oldEnrich := sttEnrichDoc
	calls := 0
	sttEnrichDoc = func(context.Context, string) (sttEnriched, error) {
		calls++
		return sttEnriched{Context: "模型摘要", Terms: []string{"ACP"}}, nil
	}
	t.Cleanup(func() { sttEnrichDoc = oldEnrich })

	// 缓存里已经是「摘要完成」的状态：同一份文档、同一个模型键。
	name, doc := projectdoc.Document(project)
	size, modTime := sttEnhanceFileStamp(project, name)
	modelKey := sttSummaryModelKey()
	sttEnhanceMu.Lock()
	sttEnhanceLoadLocked()
	sttEnhanceMap[project] = sttEnhanceEntry{
		File: name, Size: size, ModTime: modTime, Model: modelKey,
		Hotwords: clampSTTTerms(STTDocTerms(doc)),
		Context:  "模型摘要",
		Enriched: true,
	}
	sttEnhanceMu.Unlock()

	// 即使调用方拿着「还没摘要」的旧快照来（老签名会直接把这份快照传进来），
	// 也不能再为同一份文档起一次模型调用。
	sttEnhanceSummarizeInBackground(project, name, doc, size, modTime, modelKey)
	// 故意等待：给后台 goroutine 一个运行窗口，断言「没有再次调用模型」（否定断言）。
	time.Sleep(50 * time.Millisecond)
	if calls != 0 {
		t.Fatalf("model called %d times for an already-summarized document, want 0", calls)
	}

	// 正常打开同样命中缓存。
	limits := stt.Limits{MaxHotwords: 50, MaxContextRunes: 200}
	if _, c := STTEnhancement(project, limits); c != "模型摘要" {
		t.Fatalf("context = %q, want the cached summary", c)
	}
}
