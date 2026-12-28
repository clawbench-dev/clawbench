package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"clawbench/internal/livenotes"
	"clawbench/internal/model"
	"clawbench/internal/projectdoc"
	"clawbench/internal/stt"
	"clawbench/internal/summarize"
)

// Recognition enhancement for the voice input.
//
// The recogniser can be told two things that make it hear technical speech more
// accurately:
//
//   - hotwords: the project's own spellings (ClawBench, ACP, useLiveNotes.ts),
//     so a word that sounds like something else is written the project's way;
//   - context: a sentence or two about what the project is, which resolves
//     homophones ("函数" vs "涵数") that a bare acoustic model has to guess.
//
// Both are derived from the SAME project document the meeting proofreader uses
// (AGENTS.md and its siblings), so the voice input and the meeting minutes
// agree on what the project's vocabulary is.

const (
	// sttEnhanceMaxTerms bounds the list handed to an engine. Doubao accepts
	// thousands; a project document only yields a few dozen real terms, so this
	// is a guard against a pathological document, not a tuning knob.
	sttEnhanceMaxTerms = 500
	// sttEnhanceMaxContextRunes keeps the context inside every engine's window
	// (Doubao 800 tokens, Whisper ~224 tokens) and short enough to stay a hint.
	sttEnhanceMaxContextRunes = 800
	// sttEnhanceSummaryTimeout bounds the one-off summary call. It runs while
	// the user is opening the microphone, so it must not hang the session.
	sttEnhanceSummaryTimeout = 8 * time.Second
	// sttEnhanceTermMaxRunes drops sentence-shaped fragments picked up from
	// bold text or headings.
	sttEnhanceTermMaxRunes = 20
)

// sttEnrichPrompt asks for both halves of the hint in one call: the "what is
// this project" blurb and the project's own spellings. One call because the two
// answer the same question and a second round trip would only add latency.
//
// The term rules are strict on purpose: an ASR hotword list that contains
// generic words ("项目", "配置") makes the recogniser match them where nobody
// said them, which is worse than an empty list.
const sttEnrichPrompt = `你在为一个语音识别引擎准备提示。阅读给出的项目说明，只输出一个 JSON 对象，不要任何解释：
{"context":"...","terms":["..."]}

要求：
1. context 不超过 200 字，说明这个项目是做什么的，写清最可能出现的领域词；不要 Markdown、不要分点、不要客套话；
2. terms 是说话时最可能出现的专有名词、产品名、技术术语、文件名、缩写，5~40 个，重要的放前面；
3. terms 必须原样来自文档，不许改写、翻译或编造；文档里没有的名字不要写；
4. 不要放「项目」「配置」「命令」「测试」这类通用词。`

// sttEnriched is what the model returns for one project document.
type sttEnriched struct {
	Context string   `json:"context"`
	Terms   []string `json:"terms"`
}

// sttDocHeading matches a markdown heading line.
var sttDocHeading = regexp.MustCompile(`(?m)^#{1,6}\s+(.+?)\s*#*\s*$`)

// sttDocBold matches bold text.
var sttDocBold = regexp.MustCompile(`\*\*([^*\n]{1,60})\*\*|__([^_\n]{1,60})__`)

// sttDocQuote matches CJK quotation marks. Straight quotes are deliberately
// not matched: they wrap ordinary prose far more often than a term.
var sttDocQuote = regexp.MustCompile(`[「『“]([^」』”\n]{1,60})[」』”]`)

// sttDocFence matches a fenced code block, removed before extraction: commands
// and sample code are full of identifiers that are not terms.
var sttDocFence = regexp.MustCompile("(?ms)^```.*?^```") //nolint:gocritic // (?m) makes ^ a line anchor here; gocritic's badRegexp ignores inline flags

// STT enhancement modes. These are also the values persisted in the config and
// echoed by the settings preview, so they are spelled once.
const (
	sttModeAuto   = sourceAuto
	sttModeManual = sourceManual
	sttModeOff    = "off"
)

// sttGenericHeadings are section names that carry no domain meaning. A heading
// becomes a hotword because headings usually name a real thing ("五条硬约束"),
// but "常用命令" would only bias the recogniser toward a phrase nobody says.
var sttGenericHeadings = map[string]bool{
	"简介": true, "介绍": true, "概述": true, "说明": true, "目录": true,
	"示例": true, "例子": true, "注意事项": true, "常见问题": true, "背景": true,
	"目标": true, "命令": true, "常用命令": true, "配置": true, "测试": true,
	"开发": true, "部署": true, "安装": true, "使用": true, "参考": true,
	"overview": true, "introduction": true, "usage": true, "install": true,
	"installation": true, "configuration": true, "commands": true, "testing": true,
	"development": true, "deployment": true, "examples": true, "notes": true,
}

// STTEnhancement returns what to send with a recognition session for this
// project, honoring the configured modes. An empty result means "send nothing",
// which is also what happens when both modes are off.
func STTEnhancement(projectPath string, limits stt.Limits) (hotwords []string, contextText string) {
	hotwordMode, contextMode := sttEnhanceModes()
	if hotwordMode == "" && contextMode == "" {
		return nil, ""
	}
	// An engine that takes no list/context gets nothing, whatever the mode says.
	if limits.MaxHotwords <= 0 {
		hotwordMode = ""
	}
	if limits.MaxContextRunes <= 0 {
		contextMode = ""
	}

	cfg := model.ConfigInstance.STT
	if hotwordMode == sttModeManual {
		hotwords = clampSTTTerms(stt.ParseHotwords(cfg.Hotwords))
	}
	if contextMode == sttModeManual {
		contextText = clampSTTContext(cfg.ContextText)
	}
	if (hotwordMode != sttModeAuto && contextMode != sttModeAuto) || projectPath == "" {
		return clampToLimits(hotwords, contextText, limits)
	}

	name, doc := projectdoc.Document(projectPath)
	if doc == "" {
		return clampToLimits(hotwords, contextText, limits)
	}
	entry := sttEnhanceCached(projectPath, name, doc)
	if hotwordMode == sttModeAuto {
		hotwords = entry.Hotwords
	}
	if contextMode == sttModeAuto {
		contextText = entry.Context
	}
	return clampToLimits(hotwords, contextText, limits)
}

// sttEnhanceModes normalizes the two mode settings to "" (off), "auto" or
// "manual". Anything unrecognized is off, so a hand-edited config cannot make
// the recogniser send something the user did not ask for.
func sttEnhanceModes() (hotwordMode, contextMode string) {
	cfg := model.ConfigInstance.STT
	return normalizeSTTMode(cfg.HotwordMode), normalizeSTTMode(cfg.ContextMode)
}

func normalizeSTTMode(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case sttModeAuto:
		return sttModeAuto
	case sttModeManual:
		return sttModeManual
	default:
		return ""
	}
}

// STTEnhancementView is the settings preview: exactly what the recogniser would
// be given for this project right now.
type STTEnhancementView struct {
	Hotwords    []string `json:"hotwords"`
	Context     string   `json:"context"`
	Source      string   `json:"source"` // off | manual | extract | model
	ModelReady  bool     `json:"model_ready"`
	Document    string   `json:"document"`
	HotwordMode string   `json:"hotword_mode"`
	ContextMode string   `json:"context_mode"`
}

// STTEnhancementPreview answers the settings page. Unlike the microphone path it
// MAY wait for the model: the user asked to see the result, so a spinner is
// better than showing a stale extract. It also warms the cache, which is why the
// next microphone open is instant.
//
// refresh drops the cached entry first, forcing a new model call.
func STTEnhancementPreview(projectPath string, limits stt.Limits, refresh bool) STTEnhancementView {
	hotwordMode, contextMode := sttEnhanceModes()
	view := STTEnhancementView{
		HotwordMode: hotwordMode,
		ContextMode: contextMode,
		ModelReady:  sttSummaryModelKey() != "",
		Source:      sttModeOff,
	}
	if view.HotwordMode == "" {
		view.HotwordMode = sttModeOff
	}
	if view.ContextMode == "" {
		view.ContextMode = sttModeOff
	}
	if limits.MaxHotwords <= 0 {
		hotwordMode = ""
	}
	if limits.MaxContextRunes <= 0 {
		contextMode = ""
	}

	cfg := model.ConfigInstance.STT
	if hotwordMode == sttModeManual {
		view.Hotwords = clampSTTTerms(stt.ParseHotwords(cfg.Hotwords))
		view.Source = sttModeManual
	}
	if contextMode == sttModeManual {
		view.Context = clampSTTContext(cfg.ContextText)
		view.Source = sttModeManual
	}

	if hotwordMode == sttModeAuto || contextMode == sttModeAuto {
		if entry, ok := sttEnhanceSync(projectPath, refresh); ok {
			view.Document = entry.File
			if hotwordMode == sttModeAuto {
				view.Hotwords = entry.Hotwords
			}
			if contextMode == sttModeAuto {
				view.Context = entry.Context
			}
			if entry.Enriched {
				view.Source = "model"
			} else if view.Source == sttModeOff {
				view.Source = "extract"
			}
		}
	}
	view.Hotwords, view.Context = clampToLimits(view.Hotwords, view.Context, limits)
	return view
}

// sttEnhanceSync computes the auto half synchronously, waiting for the model.
func sttEnhanceSync(projectPath string, refresh bool) (sttEnhanceEntry, bool) {
	name, doc := projectdoc.Document(projectPath)
	if doc == "" {
		return sttEnhanceEntry{}, false
	}
	size, modTime := sttEnhanceFileStamp(projectPath, name)
	modelKey := sttSummaryModelKey()

	sttEnhanceMu.Lock()
	sttEnhanceLoadLocked()
	if refresh {
		delete(sttEnhanceMap, projectPath)
	}
	e, found := sttEnhanceMap[projectPath]
	sttEnhanceMu.Unlock()
	if !refresh && found && e.File == name && e.Size == size && e.ModTime == modTime &&
		e.Model == modelKey && (e.Enriched || modelKey == "") {
		return e, true
	}

	entry := sttEnhanceEntry{
		File:     name,
		Size:     size,
		ModTime:  modTime,
		Model:    modelKey,
		Hotwords: clampSTTTerms(STTDocTerms(doc)),
		Context:  clampSTTContext(sttDocFallbackContext(doc)),
	}
	if modelKey != "" {
		if enriched, err := sttEnrichDocument(doc); err == nil {
			if enriched.Context != "" {
				entry.Context = enriched.Context
			}
			entry.Hotwords = mergeSTTTerms(STTDocTerms(doc), enriched.Terms)
			entry.Enriched = true
		} else {
			entry.TriedAt = time.Now().Unix()
		}
	}

	sttEnhanceMu.Lock()
	sttEnhanceLoadLocked()
	sttEnhanceMap[projectPath] = entry
	sttEnhanceSaveLocked()
	sttEnhanceMu.Unlock()
	return entry, true
}

// clampToLimits applies the engine's budgets to the final answer.
func clampToLimits(hotwords []string, contextText string, limits stt.Limits) ([]string, string) {
	if limits.MaxHotwords <= 0 {
		hotwords = nil
	} else if len(hotwords) > limits.MaxHotwords {
		hotwords = hotwords[:limits.MaxHotwords]
	}
	if limits.MaxContextRunes <= 0 {
		return hotwords, ""
	}
	runes := []rune(contextText)
	if len(runes) > limits.MaxContextRunes {
		contextText = strings.TrimSpace(string(runes[:limits.MaxContextRunes]))
	}
	return hotwords, contextText
}

func clampSTTTerms(terms []string) []string {
	if len(terms) > sttEnhanceMaxTerms {
		return terms[:sttEnhanceMaxTerms]
	}
	return terms
}

func clampSTTContext(text string) string {
	text = strings.TrimSpace(text)
	runes := []rune(text)
	if len(runes) > sttEnhanceMaxContextRunes {
		text = strings.TrimSpace(string(runes[:sttEnhanceMaxContextRunes]))
	}
	return text
}

// ── Cache ───────────────────────────────────────────────────────────────────

// sttEnhanceEntry is one project's derived data, valid for one version of its
// context document.
type sttEnhanceEntry struct {
	File     string   `json:"file"`
	Size     int64    `json:"size"`
	ModTime  int64    `json:"mod_time"`
	Model    string   `json:"model"`
	Hotwords []string `json:"hotwords"`
	Context  string   `json:"context"`
	// Enriched is true when Context and the model's terms came from the model.
	// False means the extract + structural terms: that is what the first session
	// gets, because the model call runs in the background rather than awaited.
	Enriched bool `json:"enriched"`
	// TriedAt is the unix time of the last summary attempt. A failed attempt
	// keeps the extract and is retried after sttEnhanceRetryAfter, so a network
	// blip does not pin the project to the extract forever.
	TriedAt int64 `json:"tried_at"`
}

// sttEnhanceRetryAfter is the cooldown after a failed summary.
const sttEnhanceRetryAfter = 10 * time.Minute

var (
	sttEnhanceMu     sync.Mutex
	sttEnhanceLoaded bool
	sttEnhanceMap    = map[string]sttEnhanceEntry{}
	// sttEnhanceInFlight holds the projects whose summary is being computed, so
	// a burst of microphone opens does not start one summary per open.
	sttEnhanceInFlight = map[string]bool{}
)

// sttEnrichDoc turns a project document into the context blurb and the term
// list. A package variable so tests can run without a model.
var sttEnrichDoc = func(ctx context.Context, doc string) (sttEnriched, error) {
	summarizer := summarize.NewAISummarizer(model.ResolveHelperModelConfig(model.SummaryTaskSTTEnhance))
	if summarizer == nil {
		return sttEnriched{}, errNoSummaryModel
	}
	asker, ok := summarizer.(interface {
		DoAskPass(ctx context.Context, systemPrompt, stable, rolling string, maxTokens int) (string, error)
	})
	if !ok {
		return sttEnriched{}, errNoSummaryModel
	}
	raw, err := asker.DoAskPass(ctx, sttEnrichPrompt, doc, "", 700)
	if err != nil {
		return sttEnriched{}, err
	}
	return parseSTTEnrichment(raw)
}

// parseSTTEnrichment reads the model's JSON answer.
//
// The shape is enforced rather than guessed: a model that answers in prose is
// treated as a failed call and the caller keeps the extract. A wrong-but-parsed
// answer (say, an empty object) would silently replace a good term list.
func parseSTTEnrichment(raw string) (sttEnriched, error) {
	text := strings.TrimSpace(raw)
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start < 0 || end <= start {
		return sttEnriched{}, errors.New("stt enhancement: answer is not a JSON object")
	}
	var out sttEnriched
	if err := json.Unmarshal([]byte(text[start:end+1]), &out); err != nil {
		return sttEnriched{}, fmt.Errorf("stt enhancement: decode answer: %w", err)
	}
	out.Context = clampSTTContext(cleanSTTSummary(out.Context))
	out.Terms = normalizeSTTModelTerms(out.Terms)
	if out.Context == "" && len(out.Terms) == 0 {
		return sttEnriched{}, errors.New("stt enhancement: empty answer")
	}
	return out, nil
}

// normalizeSTTModelTerms keeps only usable spellings: the model is told not to
// invent, but it still answers with sentences now and then.
func normalizeSTTModelTerms(terms []string) []string {
	out := make([]string, 0, len(terms))
	seen := map[string]bool{}
	for _, term := range terms {
		term = strings.TrimSpace(strings.Trim(term, "`\"'"))
		if !sttLooksLikeTerm(term, true) || seen[term] {
			continue
		}
		seen[term] = true
		out = append(out, term)
	}
	return clampSTTTerms(out)
}

// mergeSTTTerms puts the structural terms first: they are guaranteed to exist
// verbatim in the document, and engines weight the first words more heavily.
func mergeSTTTerms(structural, model []string) []string {
	out := make([]string, 0, len(structural)+len(model))
	seen := map[string]bool{}
	for _, list := range [][]string{structural, model} {
		for _, term := range list {
			if term == "" || seen[term] {
				continue
			}
			seen[term] = true
			out = append(out, term)
		}
	}
	return clampSTTTerms(out)
}

var errNoSummaryModel = errors.New("no summary model configured")

// sttEnhanceCached returns the derived data for a project.
//
// Hotwords are pure local work and are always ready. The context summary is a
// model call and is NEVER awaited here: a cached summary is returned, and on a
// miss the document extract is returned immediately while the summary is
// computed in the background for the next session. Waiting would put a model
// call on the first microphone open — exactly when the user is watching for
// text to appear.
func sttEnhanceCached(projectPath, fileName, doc string) sttEnhanceEntry {
	size, modTime := sttEnhanceFileStamp(projectPath, fileName)
	modelKey := sttSummaryModelKey()

	sttEnhanceMu.Lock()
	sttEnhanceLoadLocked()
	e, ok := sttEnhanceMap[projectPath]
	sttEnhanceMu.Unlock()

	if ok && e.File == fileName && e.Size == size && e.ModTime == modTime && e.Model == modelKey {
		sttEnhanceSummarizeInBackground(projectPath, fileName, doc, size, modTime, modelKey)
		return e
	}

	// New or changed document: everything local is ready now.
	entry := sttEnhanceEntry{
		File:     fileName,
		Size:     size,
		ModTime:  modTime,
		Model:    modelKey,
		Hotwords: clampSTTTerms(STTDocTerms(doc)),
		Context:  clampSTTContext(sttDocFallbackContext(doc)),
	}
	sttEnhanceMu.Lock()
	sttEnhanceLoadLocked()
	sttEnhanceMap[projectPath] = entry
	sttEnhanceSaveLocked()
	sttEnhanceMu.Unlock()

	sttEnhanceSummarizeInBackground(projectPath, fileName, doc, size, modTime, modelKey)
	return entry
}

// sttSummaryModelKey identifies the summary configuration. The cache is keyed
// on it so configuring a model later invalidates the previous extract without
// the document having to change.
//
// It must be SummaryModel(), not the raw Model field: leaving the model blank
// means "use the provider's default" everywhere else (btw, live minutes), and
// the request below resolves the same way. Reading the raw field answered ""
// for that configuration, which turned the whole enhancement off — the
// background summary never ran and the settings preview claimed no model was
// configured.
func sttSummaryModelKey() string {
	cfg := model.ResolveHelperModelConfig(model.SummaryTaskSTTEnhance)
	if _, _, _, ok := cfg.SummaryEndpoint(); !ok {
		return ""
	}
	return cfg.SummaryModel()
}

// sttEnhanceSummarizeInBackground starts at most one summary for a project whose
// cached context is still the document extract.
//
// The entry is re-read under the lock instead of trusting the caller's snapshot:
// a summary that lands between sttEnhanceCached's read and this call leaves the
// caller holding Enriched=false, and the in-flight guard is cleared by then — so
// a stale snapshot starts a second model call for the same document.
func sttEnhanceSummarizeInBackground(projectPath, fileName, doc string, size, modTime int64, modelKey string) {
	if modelKey == "" { // no model configured: a call would be doomed on every open
		return
	}

	sttEnhanceMu.Lock()
	if !sttEnhanceStartSummaryLocked(projectPath, fileName, size, modTime, modelKey) {
		sttEnhanceMu.Unlock()
		return
	}
	sttEnhanceMu.Unlock()

	go func() {
		defer func() {
			sttEnhanceMu.Lock()
			delete(sttEnhanceInFlight, projectPath)
			sttEnhanceMu.Unlock()
		}()

		enriched, err := sttEnrichDocument(doc)

		sttEnhanceMu.Lock()
		defer sttEnhanceMu.Unlock()
		sttEnhanceLoadLocked()
		cur, ok := sttEnhanceMap[projectPath]
		if !ok || cur.File != fileName || cur.Size != size || cur.ModTime != modTime || cur.Model != modelKey {
			// The document changed while the summary was running; this answer
			// describes an older file.
			return
		}
		cur.TriedAt = time.Now().Unix()
		if err == nil {
			if enriched.Context != "" {
				cur.Context = enriched.Context
			}
			// Merge instead of replace: the structural pass catches names the
			// model may have skipped, and they cost nothing.
			cur.Hotwords = mergeSTTTerms(STTDocTerms(doc), enriched.Terms)
			cur.Enriched = true
		}
		sttEnhanceMap[projectPath] = cur
		sttEnhanceSaveLocked()
	}()
}

// sttEnhanceStartSummaryLocked decides, with the cache lock held, whether this
// open may start a summary — and claims the in-flight slot when it may.
//
// Reading the entry here rather than trusting the caller's snapshot is the
// point: a summary that lands between sttEnhanceCached's read and its call
// leaves the caller holding Enriched=false after the in-flight slot was already
// released, so a stale snapshot starts a second model call for one document.
func sttEnhanceStartSummaryLocked(projectPath, fileName string, size, modTime int64, modelKey string) bool {
	sttEnhanceLoadLocked()
	cur, ok := sttEnhanceMap[projectPath]
	if !ok || cur.File != fileName || cur.Size != size || cur.ModTime != modTime || cur.Model != modelKey {
		return false // the document changed before the summary started
	}
	// Already summarized, or a failed attempt is still cooling down.
	if cur.Enriched || (cur.TriedAt != 0 && time.Since(time.Unix(cur.TriedAt, 0)) < sttEnhanceRetryAfter) {
		return false
	}
	if sttEnhanceInFlight[projectPath] {
		return false
	}
	sttEnhanceInFlight[projectPath] = true
	return true
}

// sttEnrichDocument runs the model call under the time budget.
func sttEnrichDocument(doc string) (sttEnriched, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sttEnhanceSummaryTimeout)
	defer cancel()
	return sttEnrichDoc(ctx, doc)
}

// cleanSTTSummary strips markdown noise a model sometimes adds anyway.
func cleanSTTSummary(text string) string {
	text = strings.TrimSpace(text)
	text = strings.TrimPrefix(text, "```")
	text = strings.TrimSuffix(text, "```")
	return strings.Join(strings.Fields(text), " ")
}

// sttDocFallbackContext is the no-model fallback: the first lines of the
// document, which is where a project explains itself.
func sttDocFallbackContext(doc string) string {
	doc = sttDocFence.ReplaceAllString(doc, "")
	doc = strings.Join(strings.Fields(doc), " ")
	return doc
}

func sttEnhanceFileStamp(projectPath, fileName string) (int64, int64) {
	info, err := os.Stat(filepath.Join(projectPath, fileName))
	if err != nil {
		return 0, 0
	}
	return info.Size(), info.ModTime().UnixNano()
}

// sttEnhanceCachePath is where the derived data survives a restart.
func sttEnhanceCachePath() string {
	if model.DataDir == "" {
		return ""
	}
	return filepath.Join(model.DataDir, "stt-enhance-cache.json")
}

func sttEnhanceLoadLocked() {
	if sttEnhanceLoaded {
		return
	}
	sttEnhanceLoaded = true
	path := sttEnhanceCachePath()
	if path == "" {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var stored struct {
		Entries map[string]sttEnhanceEntry `json:"entries"`
	}
	if json.Unmarshal(data, &stored) != nil || stored.Entries == nil {
		return
	}
	sttEnhanceMap = stored.Entries
}

func sttEnhanceSaveLocked() {
	path := sttEnhanceCachePath()
	if path == "" {
		return
	}
	data, err := json.Marshal(struct {
		Entries map[string]sttEnhanceEntry `json:"entries"`
	}{Entries: sttEnhanceMap})
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	_ = os.WriteFile(path, data, 0o644)
}

// ── Term extraction ─────────────────────────────────────────────────────────

// STTDocTerms lifts the project's own spellings out of a document.
//
// Four sources, in priority order: code spans, quoted terms, bold text and
// headings, then bare code-shaped tokens. The meeting proofreader keeps only
// the last two kinds because it feeds a model that already sees the prose; a
// recogniser sees no prose at all, so a Chinese term that only appears in a
// heading or in bold is worth as much as an identifier.
func STTDocTerms(doc string) []string {
	if strings.TrimSpace(doc) == "" {
		return nil
	}
	doc = sttDocFence.ReplaceAllString(doc, "")
	seen := map[string]bool{}
	out := make([]string, 0, 64)
	addTerm := func(term string, allowSpaces bool) {
		term = strings.TrimSpace(term)
		term = strings.Trim(term, " \t`*_\"'")
		if !sttLooksLikeTerm(term, allowSpaces) || seen[term] {
			return
		}
		seen[term] = true
		out = append(out, term)
	}
	add := func(term string) { addTerm(term, false) }

	for _, m := range livenotes.LiveNoteBacktickSpan.FindAllStringSubmatch(doc, -1) {
		if livenotes.LiveNoteLooksLikeTerm(m[1]) {
			add(m[1])
		}
	}
	for _, m := range sttDocQuote.FindAllStringSubmatch(doc, -1) {
		add(m[1])
	}
	for _, m := range sttDocBold.FindAllStringSubmatch(doc, -1) {
		if m[1] != "" {
			add(m[1])
		} else {
			add(m[2])
		}
	}
	for _, m := range sttDocHeading.FindAllStringSubmatch(doc, -1) {
		if sttGenericHeadings[strings.ToLower(strings.TrimSpace(m[1]))] {
			continue
		}
		// Headings name a real thing ("STT 配置"), and the space between the
		// English name and the Chinese noun is part of the name.
		addTerm(m[1], true)
	}
	for _, token := range livenotes.LiveNoteDocIdentifier.FindAllString(doc, -1) {
		if livenotes.LiveNoteIsTermLike(token) {
			add(token)
		}
	}
	return out
}

// sttLooksLikeTerm accepts an identifier or a short Chinese name, and rejects
// sentence fragments. allowSpaces is on for headings, where "STT 配置" is a
// name, and off elsewhere, where a space means prose.
func sttLooksLikeTerm(s string, allowSpaces bool) bool {
	if s == "" {
		return false
	}
	n := utf8.RuneCountInString(s)
	if n < 2 || n > sttEnhanceTermMaxRunes {
		return false
	}
	if strings.ContainsAny(s, "，。；：！？、（）()[]{}<>《》") {
		return false
	}
	if !allowSpaces && strings.ContainsAny(s, " \t") && !strings.ContainsAny(s, "_-./") {
		// A space usually means a phrase; identifiers with separators are fine.
		return false
	}
	hasLetter := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			hasLetter = true
			continue
		}
		if allowSpaces && r == ' ' {
			continue
		}
		if strings.ContainsRune("_-./:+·", r) {
			continue
		}
		return false
	}
	return hasLetter
}
