package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"clawbench/internal/model"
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

// sttContextPrompt asks for the "what is this project" blurb. It is written as
// a recognition hint, not as documentation: the output goes to an ASR model,
// which only benefits from domain words and the subject of the conversation.
const sttContextPrompt = `你在为一个语音识别引擎准备上下文提示。请阅读给出的项目说明，输出一段不超过 200 字的纯文本，写清两件事：
1. 这个项目是做什么的（一两句话）；
2. 说话时最可能出现的专有名词、产品名、技术术语（原样列出，不要翻译）。
不要用 Markdown，不要分点，不要客套话，不要编造文档里没有的名字。`

// sttDocHeading matches a markdown heading line.
var sttDocHeading = regexp.MustCompile(`(?m)^#{1,6}\s+(.+?)\s*#*\s*$`)

// sttDocBold matches bold text.
var sttDocBold = regexp.MustCompile(`\*\*([^*\n]{1,60})\*\*|__([^_\n]{1,60})__`)

// sttDocQuote matches CJK quotation marks. Straight quotes are deliberately
// not matched: they wrap ordinary prose far more often than a term.
var sttDocQuote = regexp.MustCompile(`[「『“]([^」』”\n]{1,60})[」』”]`)

// sttDocFence matches a fenced code block, removed before extraction: commands
// and sample code are full of identifiers that are not terms.
var sttDocFence = regexp.MustCompile("(?ms)^```.*?^```")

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
	cfg := model.ConfigInstance.STT
	hotwordMode := strings.ToLower(strings.TrimSpace(cfg.HotwordMode))
	contextMode := strings.ToLower(strings.TrimSpace(cfg.ContextMode))
	if hotwordMode == "" || hotwordMode == "off" {
		hotwordMode = ""
	}
	if contextMode == "" || contextMode == "off" {
		contextMode = ""
	}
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

	if hotwordMode == "manual" {
		hotwords = clampSTTTerms(stt.ParseHotwords(cfg.Hotwords))
	}
	if contextMode == "manual" {
		contextText = clampSTTContext(cfg.ContextText)
	}
	if (hotwordMode != "auto" && contextMode != "auto") || projectPath == "" {
		return clampToLimits(hotwords, contextText, limits)
	}

	name, doc := projectContextDocument(projectPath)
	if doc == "" {
		return clampToLimits(hotwords, contextText, limits)
	}
	entry := sttEnhanceCached(projectPath, name, doc)
	if hotwordMode == "auto" {
		hotwords = entry.Hotwords
	}
	if contextMode == "auto" {
		contextText = entry.Context
	}
	return clampToLimits(hotwords, contextText, limits)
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

// projectContextDocument returns the first project context file that exists,
// with its name (for the cache key) and its text.
func projectContextDocument(projectPath string) (string, string) {
	for _, name := range projectContextFiles {
		if text := readContextFile(projectPath, name); text != "" {
			return name, text
		}
	}
	return "", ""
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
	// Summary is true when Context came from the model. False means it is the
	// document extract: that is what the first session gets, because the summary
	// is computed in the background rather than awaited.
	Summary bool `json:"summary"`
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

// sttSummarizeDoc turns a project document into the context blurb. A package
// variable so tests can run without a model.
var sttSummarizeDoc = func(ctx context.Context, doc string) (string, error) {
	summarizer := summarize.NewAISummarizer(model.ConfigInstance.AISummary)
	if summarizer == nil {
		return "", errNoSummaryModel
	}
	asker, ok := summarizer.(interface {
		DoAskPass(ctx context.Context, systemPrompt, stable, rolling string, maxTokens int) (string, error)
	})
	if !ok {
		return "", errNoSummaryModel
	}
	return asker.DoAskPass(ctx, sttContextPrompt, doc, "", 400)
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
		sttEnhanceSummarizeInBackground(projectPath, fileName, doc, size, modTime, modelKey, e)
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

	sttEnhanceSummarizeInBackground(projectPath, fileName, doc, size, modTime, modelKey, entry)
	return entry
}

// sttSummaryModelKey identifies the summary configuration. The cache is keyed
// on it so configuring a model later invalidates the previous extract without
// the document having to change.
func sttSummaryModelKey() string {
	cfg := model.ConfigInstance.AISummary
	if _, _, _, ok := cfg.SummaryEndpoint(); !ok {
		return ""
	}
	return cfg.Model
}

// sttEnhanceSummarizeInBackground starts at most one summary for a project whose
// cached context is still the document extract.
func sttEnhanceSummarizeInBackground(projectPath, fileName, doc string, size, modTime int64, modelKey string, e sttEnhanceEntry) {
	// No model configured, or already summarized: nothing to do. Without this
	// guard a config with no summary model would start a doomed call on every
	// microphone open.
	if modelKey == "" || e.Summary {
		return
	}
	if e.TriedAt != 0 && time.Since(time.Unix(e.TriedAt, 0)) < sttEnhanceRetryAfter {
		return
	}

	sttEnhanceMu.Lock()
	sttEnhanceLoadLocked()
	if sttEnhanceInFlight[projectPath] {
		sttEnhanceMu.Unlock()
		return
	}
	sttEnhanceInFlight[projectPath] = true
	sttEnhanceMu.Unlock()

	go func() {
		defer func() {
			sttEnhanceMu.Lock()
			delete(sttEnhanceInFlight, projectPath)
			sttEnhanceMu.Unlock()
		}()

		text, err := sttSummarizeDocument(doc)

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
		if err == nil && text != "" {
			cur.Context = text
			cur.Summary = true
		}
		sttEnhanceMap[projectPath] = cur
		sttEnhanceSaveLocked()
	}()
}

// sttSummarizeDocument runs the summary under the time budget.
func sttSummarizeDocument(doc string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), sttEnhanceSummaryTimeout)
	defer cancel()
	text, err := sttSummarizeDoc(ctx, doc)
	if err != nil {
		return "", err
	}
	return clampSTTContext(cleanSTTSummary(text)), nil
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

	for _, m := range liveNoteBacktickSpan.FindAllStringSubmatch(doc, -1) {
		if liveNoteLooksLikeTerm(m[1]) {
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
	for _, token := range liveNoteDocIdentifier.FindAllString(doc, -1) {
		if liveNoteIsTermLike(token) {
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
