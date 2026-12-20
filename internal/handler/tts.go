//nolint:goconst // JSON response field names are domain strings, not config constants
package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"clawbench/internal/i18n"
	"clawbench/internal/model"
	"clawbench/internal/push/common"
	"clawbench/internal/quickaccess"
	"clawbench/internal/service"
	"clawbench/internal/speech"
	"clawbench/internal/summarize"
	"clawbench/internal/ttsjob"
)

const (
	// ttsMaxBodyBytes limits the request body size for TTS endpoint (1MB).
	ttsMaxBodyBytes = 1 << 20

	// ttsSummarizeTimeout is the timeout for the summarization step.
	ttsSummarizeTimeout = 60 * time.Second

	// ttsSynthesizeTimeout is a hard ceiling on the whole synthesis step.
	//
	// It is NOT the per-request budget: streaming synthesis sends one request
	// per segment (see speech.EdgeTTSProvider) and each of those is bounded on
	// its own, so a hang fails fast there. This only has to be generous enough
	// that reading a long reply in full — minutes of audio, one segment after
	// another — is not cut off halfway.
	ttsSynthesizeTimeout = 10 * time.Minute
)

// speechProvider is the global speech provider instance.
// Access is protected by speechProviderMu for hot-reload safety.
var (
	speechProvider   speech.SpeechProvider = speech.NewEdgeTTSProvider()
	speechProviderMu sync.RWMutex
)

// SetSpeechProvider replaces the global speech provider.
// Goroutine-safe: concurrent Synthesize calls are protected by RWMutex.
func SetSpeechProvider(p speech.SpeechProvider) {
	speechProviderMu.Lock()
	speechProvider = p
	speechProviderMu.Unlock()
}

// GetSpeechProvider returns the current speech provider.
// Goroutine-safe for concurrent reads.
func GetSpeechProvider() speech.SpeechProvider {
	speechProviderMu.RLock()
	p := speechProvider
	speechProviderMu.RUnlock()
	return p
}

// summarizer is the global text summarizer instance.
// Access is protected by summarizerMu for hot-reload safety.
var (
	summarizer   summarize.Summarizer = summarize.NewSimple()
	summarizerMu sync.RWMutex
)

// SetSummarizer replaces the global text summarizer.
// Goroutine-safe for concurrent access.
func SetSummarizer(s summarize.Summarizer) {
	summarizerMu.Lock()
	summarizer = s
	summarizerMu.Unlock()
}

// GetSummarizer returns the current text summarizer.
func GetSummarizer() summarize.Summarizer {
	summarizerMu.RLock()
	s := summarizer
	summarizerMu.RUnlock()
	return s
}

// ttsGenerateRequest is the request body for POST /api/tts/generate.
type ttsGenerateRequest struct {
	Text      string `json:"text"`
	Language  string `json:"language"`  // language code, e.g. "zh", "en"; defaults to "zh" if empty
	MessageID int64  `json:"messageId"` // chat_history.id for TTS summary caching
	// SpeakerName is the group-chat speaker's display name. When set, the spoken
	// audio is prefixed with "<name>说：" / "<name> says: " so a listener can tell
	// concurrent speakers apart. The prefix is applied ONLY at synthesis time —
	// it is deliberately kept out of the summary and the cached summary row, so
	// it never participates in summarization ("不参与摘要").
	SpeakerName string `json:"speakerName"`
	// SummarizeOnly returns the spoken text without synthesizing audio.
	//
	// The Android client can read with the phone's own speech engine, which
	// still needs the same condensed text (a full reply takes minutes to read
	// aloud). Without this flag that client would have to pay for a cloud
	// synthesis whose audio it never plays.
	SummarizeOnly bool `json:"summarizeOnly"`
	// SkipSummary 直接朗读 text，不做 AI 摘要（只用非 AI 的保守清理）。
	//
	// 这是「输出过程中朗读」模式的唯一服务端改动：回复还在流式输出，前端已经把
	// 干净的小段切出来送过来，等一次模型摘要就等于把「边输出边读」的意义抵消掉。
	// 清理仍然由 summarize.NewSimple 做（围栏代码块、表格、公式、链接照样剥掉），
	// 所以「跳过摘要」不等于「把 Markdown 念出来」。
	//
	// 与 SummarizeOnly 无关：那是「只返回文本不合成音频」（手机系统朗读）。
	SkipSummary bool `json:"skipSummary"`
}

// ttsSynthesizeFunc is the signature for TTS synthesis operations (streaming or non-streaming).
type ttsSynthesizeFunc func(ctx context.Context, summary, absAudioPath, language string) error

// ttsSynthText prepends the group-chat speaker prefix to the summary that will
// be SPOKEN. It is applied here — after summarization and just before synthesis
// — so the prefix is heard but never summarized and never stored: the summary
// returned to the client and the cached tts_summaries row both stay clean
// ("xxx说 不参与摘要"). An empty speakerPrefix (single chats) is a no-op.
func ttsSynthText(speakerPrefix, summary string) string {
	if speakerPrefix == "" {
		return summary
	}
	return speakerPrefix + summary
}

// ttsCacheKeyAndPrefix computes the audio cache key and the spoken speaker
// prefix for a TTS request.
//
// The speaker name is folded into the key so two members who happen to utter
// the SAME words (a common group-chat occurrence: "同意", "好的") do not share
// an audio file — the spoken prefix differs, so the audio must differ too. An
// empty speaker name (single chats) keeps the key identical to the pre-existing
// scheme (sha256 of the text alone).
//
// providerIdentity is the synthesis configuration (engine / voice / model /
// rate) obtained from the provider's CacheIdentity method. It is folded in for
// the same reason: without it, changing the voice would keep serving the audio
// cached under the old voice, which is indistinguishable from a broken setting.
//
// The prefix is built in the SPOKEN language (req.Language), not the request's
// UI locale: the audio is synthesized in that language, so a Chinese sentence
// must not be prefixed with " says: ". It is deliberately kept out of the
// summarizer — it is applied only at synthesis time (see ttsRunJob).
func ttsCacheKeyAndPrefix(text, speakerName, language, providerIdentity string) (cacheKey, speakerPrefix string) {
	hashInput := text
	if speakerName != "" {
		hashInput = speakerName + "\x00" + text
		speakerPrefix = i18n.T(i18n.LocalizerForLocale(language), "TTSSpeakerSaysPrefix", map[string]any{"Name": speakerName})
	}
	if providerIdentity != "" {
		hashInput += "\x00" + providerIdentity
	}
	hash := sha256.Sum256([]byte(hashInput))
	return hex.EncodeToString(hash[:])[:summarize.CacheKeyHexLen], speakerPrefix
}

// ttsProviderCacheIdentity returns the provider's cache identity, or "" for
// providers that do not implement CacheIdentityProvider (no configuration
// beyond the text affects their output).
func ttsProviderCacheIdentity(p speech.SpeechProvider) string {
	if cip, ok := p.(speech.CacheIdentityProvider); ok {
		return cip.CacheIdentity()
	}
	return ""
}

// ttsRunJob runs the summarize + synthesize pipeline in a background goroutine.
// It unifies the streaming and non-streaming code paths.
func ttsRunJob(
	ctx context.Context,
	job *ttsjob.TTSJob,
	cacheKey string,
	projectPath, relAudioPath, absAudioPath string,
	req ttsGenerateRequest,
	curSummarizer summarize.Summarizer,
	errSummarizeFailed, errSynthesizeFailed string,
	speakerPrefix string,
	isStreaming bool,
	synthesizeFunc ttsSynthesizeFunc,
) {
	go func() {
		defer ttsjob.UnregisterTTSJob(cacheKey)
		defer ttsjob.CloseTTSJobDone(cacheKey)
		defer job.Cancel()

		// Phase 1: Summarize
		summary, ok := ttsSummarize(ctx, curSummarizer, cacheKey, req.Text, req.Language, req.MessageID, errSummarizeFailed, isStreaming, req.SkipSummary)
		if !ok {
			// The summarize failure already emitted a terminal result event.
			// Close AudioCh so the WS handler's drain loop can exit; otherwise it
			// blocks forever on an unclosed channel (leaking the connection).
			if job.AudioCh != nil {
				close(job.AudioCh)
			}
			return
		}

		// Phase 2: Synthesize
		ttsjob.SendTTSEvent(cacheKey, ttsjob.TTSEvent{Type: "phase", Phase: "synthesizing", Streaming: isStreaming})

		synthesizeCtx, synthesizeCancel := context.WithTimeout(ctx, ttsSynthesizeTimeout)
		err := synthesizeFunc(synthesizeCtx, ttsSynthText(speakerPrefix, summary), absAudioPath, req.Language)
		synthesizeCancel()

		// Never leave broken audio where a success would: a truncated synthesis
		// leaves a half-spoken file, and the TTS cache treats any non-empty file
		// as a finished one. Left in place it would be replayed as a successful
		// reading on every later click and never retried. The providers already
		// remove their own output on error; this is the same guarantee for any
		// provider that forgets.
		if err != nil {
			if rmErr := os.Remove(absAudioPath); rmErr != nil && !os.IsNotExist(rmErr) {
				slog.Warn("tts failed to remove partial audio", slog.String("error", rmErr.Error()), slog.String("path", relAudioPath))
			}
		}

		// Close AudioCh BEFORE sending result event (streaming only) so the WS
		// handler drains all audio chunks before the terminal done/error frame.
		if job.AudioCh != nil {
			close(job.AudioCh)
		}

		if err != nil {
			logMsg := "tts synthesize failed, discarding partial audio"
			if isStreaming {
				logMsg = "tts stream synthesize failed, discarding partial audio"
			}
			slog.Error(logMsg, slog.String("error", err.Error()), slog.String("cache_key", cacheKey), slog.String("path", relAudioPath))
			ttsjob.SendTTSEvent(cacheKey, ttsjob.TTSEvent{
				Type: "result", SynthesizeFailed: true, SynthesizeError: errSynthesizeFailed, Summary: summary, Streaming: isStreaming,
			})
			return
		}

		logMsg := "tts generate completed"
		if isStreaming {
			logMsg = "tts stream generate completed"
		}
		slog.Info(logMsg, slog.String("cache_key", cacheKey), slog.String("path", relAudioPath))
		ttsjob.EvictTTSCache(projectPath, model.TTSMaxCacheFiles)
		ttsjob.SendTTSEvent(cacheKey, ttsjob.TTSEvent{
			Type: "result", AudioPath: relAudioPath, Summary: summary, Streaming: isStreaming,
		})
	}()
}

// ttsAudioExt is the audio file extension of the synthesized output. Every
// engine is asked for MP3 (Edge, OpenAI-compatible, and the three vendor
// engines — see speech.audioSink, which rejects anything else); the extension
// feeds the playback URL, so a mismatch would yield a silent failure.
const ttsAudioExt = ".mp3"

// TTSGenerate handles POST /api/tts/generate.
// It validates input, checks cache, and either returns cached audio immediately
// or starts an async TTS job and returns a jobId for SSE streaming.
func TTSGenerate(w http.ResponseWriter, r *http.Request) {
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}

	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	// Limit request body size
	r.Body = http.MaxBytesReader(w, r.Body, int64(ttsMaxBodyBytes))

	var req ttsGenerateRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	if req.Text == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "TextRequired")
		return
	}

	// Default language to "zh" if not provided
	if req.Language == "" {
		req.Language = "zh"
	}

	// When messageId is provided, extract the final conclusion from the message's
	// content blocks instead of using the raw full text from the frontend.
	// This uses ExtractLastAnswerFromBlocks (same logic as chat summary) to
	// capture only the AI's final answer, skipping intermediate step commentary.
	//
	// skipSummary（输出过程中朗读）刻意跳过这一步：流式送来的每一小段是原文，
	// 用数据库里的整篇「最终结论」覆盖它，边输出边读就变成了整篇重读（而且这一轮
	// 在流式期间还没落库，查也查不到）。客户端那边也不带 messageId。
	if !req.SkipSummary {
		ttsApplyConclusion(&req)
	}

	if summarize.MaxTextRunes > 0 && len([]rune(req.Text)) > summarize.MaxTextRunes {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "TextTooLong", map[string]any{"MaxChars": summarize.MaxTextRunes})
		return
	}

	// Snapshot current providers for consistency within this request. Taken
	// BEFORE the cache key so the key reflects the provider that will actually
	// synthesize (and so a concurrent hot-reload cannot split the two).
	curProvider := GetSpeechProvider()
	curSummarizer := GetSummarizer()

	// Compute the cache key and the spoken speaker prefix together (see
	// ttsCacheKeyAndPrefix for why the speaker name and the provider identity
	// are folded into the key).
	cacheKey, speakerPrefix := ttsCacheKeyAndPrefix(req.Text, req.SpeakerName, req.Language, ttsProviderCacheIdentity(curProvider))

	// Summarize-only: the client reads the text itself (Android system TTS).
	// Returns the same condensed text the audio path would have spoken, with
	// the speaker prefix applied, but synthesizes nothing and touches no cache.
	if req.SummarizeOnly {
		ttsSummarizeOnlyResponse(w, r, req, curSummarizer, speakerPrefix)
		return
	}

	// Project-relative path (not server DataDir)
	relAudioPath := filepath.Join(".clawbench", "generated", "tts", cacheKey+ttsAudioExt)

	// Validate the output path (defense-in-depth)
	absAudioPath, ok := validateAndResolvePath(w, r, projectPath, relAudioPath)
	if !ok {
		return
	}

	// Check cache: if audio file already exists, return immediately as JSON
	if info, err := os.Stat(absAudioPath); err == nil && info.Size() > 0 {
		slog.Info(
			"tts cache hit",
			slog.String("cache_key", cacheKey),
			slog.String("path", relAudioPath),
		)
		// Try DB for cached summary
		var summary string
		if req.MessageID > 0 {
			summary, _ = quickaccess.GetTTSSummaryByMessageID(req.MessageID)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"cached":    true,
			"audioPath": relAudioPath,
			"summary":   summary,
		})
		return
	}

	// Cache miss — start async TTS job
	// Detect streaming provider for Edge TTS
	streamingProvider, isStreaming := curProvider.(speech.StreamingSpeechProvider)

	// Pre-compute translations before starting goroutines — T(r, ...) reads from
	// r.Context() which may be canceled after the handler returns.
	errSummarizeFailed := T(r, "SummarizeFailed")
	errSynthesizeFailed := T(r, "SynthesizeFailed")

	if isStreaming {
		ctx, cancel := context.WithCancel(context.Background())
		job := ttsjob.RegisterStreamingTTSJob(cacheKey, cancel)
		ttsRunJob(
			ctx, job, cacheKey, projectPath, relAudioPath, absAudioPath,
			req, curSummarizer, errSummarizeFailed, errSynthesizeFailed, speakerPrefix, true,
			func(sCtx context.Context, summary, outPath, lang string) error {
				return streamingProvider.SynthesizeStream(sCtx, summary, outPath, lang, job.AudioCh)
			},
		)
		writeJSON(w, http.StatusOK, map[string]any{"jobId": cacheKey, "streaming": true})
	} else {
		ctx, cancel := context.WithCancel(context.Background())
		job := ttsjob.RegisterTTSJob(cacheKey, cancel)
		ttsRunJob(
			ctx, job, cacheKey, projectPath, relAudioPath, absAudioPath,
			req, curSummarizer, errSummarizeFailed, errSynthesizeFailed, speakerPrefix, false,
			func(sCtx context.Context, summary, outPath, lang string) error {
				return curProvider.Synthesize(sCtx, summary, outPath, lang)
			},
		)
		writeJSON(w, http.StatusOK, map[string]any{"jobId": cacheKey, "streaming": false})
	}
}

// ttsPreviewTextMaxRunes caps the sample a preview may speak. The endpoint
// exists to let a human hear the voice; a long text is a bug in the caller.
const ttsPreviewTextMaxRunes = 200

// ttsPreviewTimeout bounds one preview synthesis. It is deliberately shorter
// than the playback job's budget: the user is staring at a "testing" button.
const ttsPreviewTimeout = 30 * time.Second

// TTSPreview handles POST /api/tts/preview.
//
// Synthesizes a short sample with the CURRENT provider and returns its path so
// the settings page can play it. Deliberately skips summarization: the point is
// to hear the voice, not a condensation of the sample.
func TTSPreview(w http.ResponseWriter, r *http.Request) {
	projectPath, ok := requireProject(w, r)
	if !ok {
		return
	}
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)

	var req struct {
		Text     string `json:"text"`
		Language string `json:"language"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Text == "" {
		req.Text = T(r, "TTSPreviewDefaultSample")
	}
	if req.Language == "" {
		req.Language = "zh"
	}
	if len([]rune(req.Text)) > ttsPreviewTextMaxRunes {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "TextTooLong", map[string]any{"MaxChars": ttsPreviewTextMaxRunes})
		return
	}

	provider := GetSpeechProvider()
	// Fold the provider identity into the file name: switching the voice must
	// not replay the previous voice's sample, which looks like a broken test.
	sum := sha256.Sum256([]byte("preview\x00" + req.Text + "\x00" + req.Language + "\x00" + ttsProviderCacheIdentity(provider)))
	relPath := filepath.Join(".clawbench", "generated", "tts-preview",
		hex.EncodeToString(sum[:])[:summarize.CacheKeyHexLen]+ttsAudioExt)
	absPath, ok := validateAndResolvePath(w, r, projectPath, relPath)
	if !ok {
		return
	}
	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		slog.Error("tts preview mkdir failed", slog.String("error", err.Error()))
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "SynthesizeFailed")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), ttsPreviewTimeout)
	defer cancel()
	if err := provider.Synthesize(ctx, req.Text, absPath, req.Language); err != nil {
		slog.Warn("tts preview failed", slog.String("error", err.Error()))
		writeLocalizedErrorf(w, r, http.StatusBadGateway, "SynthesizeFailed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"audioPath": relPath})
}

// ttsApplyConclusion replaces the request text with the message's final answer
// when a messageId is present, so intermediate step commentary is not read.
func ttsApplyConclusion(req *ttsGenerateRequest) {
	if req.MessageID <= 0 {
		return
	}
	conclusion := ttsExtractConclusion(req.MessageID)
	if conclusion == "" {
		return
	}
	slog.Info(
		"tts using conclusion from message blocks",
		slog.Int64("message_id", req.MessageID),
		slog.Int("original_len", len([]rune(req.Text))),
		slog.Int("conclusion_len", len([]rune(conclusion))),
	)
	req.Text = conclusion
}

// ttsSummarizeOnlyResponse writes the condensed text without synthesizing it.
// Split out of TTSGenerate to keep that handler's branch count down; the
// response shape (summary + speakText) is the contract the Android client
// reads, and speakText is what must actually be spoken (prefix included).
func ttsSummarizeOnlyResponse(w http.ResponseWriter, r *http.Request, req ttsGenerateRequest, curSummarizer summarize.Summarizer, speakerPrefix string) {
	summary, err := ttsComputeSummary(r.Context(), curSummarizer, req.Text, req.Language, req.MessageID, nil)
	if err != nil {
		slog.Error("tts summarize-only failed", slog.String("error", err.Error()))
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "SummarizeFailed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"summary":   summary,
		"speakText": ttsSynthText(speakerPrefix, summary),
	})
}

// ttsSummarize performs the summarize phase for TTS generation.
// Returns (summary, true) on success, or ("", false) if summarization failed
// and a result event has already been sent.
//
// skipSummary 为真时不做任何摘要，只用非 AI 的保守清理（StripMarkdown）——
// 「输出过程中朗读」模式送来的每一小段都是流式切出来的，等模型摘要等于把边
// 输出边读的意义抵消掉。这条路径不读也不写摘要缓存：它读的是原文，缓存下来
// 会让之后整篇朗读命中一个「原文片段」的摘要。
func ttsSummarize(ctx context.Context, curSummarizer summarize.Summarizer, cacheKey, text, language string, messageID int64, errSummarizeFailed string, streaming bool, skipSummary bool) (string, bool) {
	if skipSummary {
		cleaned := summarize.StripMarkdown(text)
		if cleaned == "" {
			// 这一段全是标记（代码/表格/公式），清理后什么都不剩：不合成一段空音频，
			// 也不报错——按「失败」走同一条 result 事件，前端跳过这一段继续下一段。
			ttsjob.SendTTSEvent(cacheKey, ttsjob.TTSEvent{
				Type:             "result",
				SynthesizeFailed: true,
				SynthesizeError:  errSummarizeFailed,
				Streaming:        streaming,
			})
			return "", false
		}
		return cleaned, true
	}
	summary, err := ttsComputeSummary(ctx, curSummarizer, text, language, messageID, func() {
		ttsjob.SendTTSEvent(cacheKey, ttsjob.TTSEvent{Type: "phase", Phase: "summarizing", Streaming: streaming})
	})
	if err != nil {
		ttsjob.SendTTSEvent(cacheKey, ttsjob.TTSEvent{
			Type:             "result",
			SynthesizeFailed: true,
			SynthesizeError:  errSummarizeFailed,
			Streaming:        streaming,
		})
		return "", false
	}
	return summary, true
}

// ttsComputeSummary produces the text that will be spoken.
//
// onStart runs only when a model call is actually about to happen — a cached
// summary returns immediately and must not re-emit the "summarizing" phase
// (callers pass nil when there is no event stream to feed).
//
// On model failure it falls back to reading the whole reply, cleaned of
// markdown. A cap here is what once made playback start in the middle of a
// long answer: the listener cannot tell a fragment from a complete reading.
func ttsComputeSummary(ctx context.Context, curSummarizer summarize.Summarizer, text, language string, messageID int64, onStart func()) (string, error) {
	if messageID > 0 {
		if cachedSummary, found := quickaccess.GetTTSSummaryByMessageID(messageID); found && cachedSummary != "" {
			slog.Info(
				"tts summary cache hit, skipping summarization",
				slog.Int64("message_id", messageID),
			)
			return cachedSummary, nil
		}
	}

	if onStart != nil {
		onStart()
	}

	summarizeCtx, summarizeCancel := context.WithTimeout(ctx, ttsSummarizeTimeout)
	summary, err := curSummarizer.Summarize(summarizeCtx, text, language)
	summarizeCancel()
	degraded := false
	if err != nil {
		slog.Warn(
			"tts summarize failed, reading the full text instead",
			slog.String("error", err.Error()),
			slog.Int("text_len", len([]rune(text))),
		)
		fallbackSummary, fallbackErr := summarize.NewSimple().Summarize(context.Background(), text, language)
		if fallbackErr != nil || fallbackSummary == "" {
			return "", err
		}
		summary = fallbackSummary
		degraded = true
	}

	slog.Info(
		"tts summarize completed",
		slog.Int("original_len", len([]rune(text))),
		slog.Int("summary_len", len([]rune(summary))),
	)

	// Cache only a real condensation. The fallback is the raw text, not a
	// summary: caching it would pin a transient model failure to that message
	// forever, so every later read would replay the long version instead of
	// retrying the model.
	if messageID > 0 && !degraded {
		if err := quickaccess.SaveTTSSummaryByMessageID(messageID, summary); err != nil {
			slog.Warn(
				"tts failed to cache summary to DB",
				slog.String("error", err.Error()),
			)
		}
	}

	return summary, nil
}

// ttsExtractConclusion loads a message by ID, parses its content blocks,
// and extracts the final conclusion text suitable for TTS.
// It uses ExtractLastAnswerFromBlocks to get the AI's final answer (skipping
// intermediate step commentary), then appends the question card so TTS can read
// the question and its options to the user.
// Returns empty string if the message cannot be loaded or has no speakable text.
func ttsExtractConclusion(messageID int64) string {
	msg, err := service.GetMessageByID(messageID)
	if err != nil || msg == nil {
		return ""
	}

	var content struct {
		Blocks []model.ContentBlock `json:"blocks"`
	}
	if err := json.Unmarshal([]byte(msg.Content), &content); err != nil || len(content.Blocks) == 0 {
		return ""
	}

	blocks := content.Blocks

	// Extract the final answer using the same logic as chat summary.
	// Group-chat protocol tags are stripped only for group sessions (the only
	// place they can carry a private note); a single chat's prose is read
	// verbatim, so a reply that merely DISCUSSES the tag syntax is not truncated.
	// The frontend already strips for the group case, but this path OVERRIDES
	// the frontend text with the DB content when a messageId is present, so the
	// policy must be applied here too.
	//
	// The result is also taken with the card tags stripped: a tag-form card lives
	// INSIDE a text block, so AssistantConclusion hands it back verbatim and the
	// raw markup would be spoken before the readable version appended below.
	// Stripping keeps an unparseable span's inner text, so nothing the parser
	// could not read silently disappears from the audio.
	conclusion := stripLegacyAskQuestionTags(service.AssistantConclusion(msg.SessionID, blocks))

	// Append the ask card (questions + options) so TTS reads them out. Reading
	// and wording both live in push/common (backed by internal/cardtext): the
	// card is a `card` block with name "ask".
	if spoken := common.AskQuestionSpoken(blocks); spoken != "" {
		if conclusion != "" {
			return conclusion + "\n" + spoken
		}
		return spoken
	}

	return conclusion
}

// legacyAskQuestionSpanRE matches a retired <clawbench-ask-question> span that
// old messages still carry as text. It is NOT read as a card any more — this
// only keeps the raw tag from being spoken aloud; the inner text stays.
var legacyAskQuestionSpanRE = regexp.MustCompile(`(?s)<clawbench-ask-question\b[^>]*>(.*?)</clawbench-ask-question\s*>`)

func stripLegacyAskQuestionTags(text string) string {
	if !strings.Contains(text, "<clawbench-ask-question") {
		return text
	}
	return legacyAskQuestionSpanRE.ReplaceAllString(text, "$1")
}

// TTSStream handles GET /api/tts/stream/{jobId}.
// It streams SSE events for a TTS job using typed event format,
// compatible with browser EventSource API.
func TTSStream(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}

	_, ok := requireProject(w, r)
	if !ok {
		return
	}

	// Extract jobId from URL path: /api/tts/stream/{jobId}
	jobID := strings.TrimPrefix(r.URL.Path, "/api/tts/stream/")
	if jobID == "" {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "JobIdRequired")
		return
	}

	job, ok := ttsjob.GetTTSJob(jobID)
	if !ok {
		writeLocalizedErrorf(w, r, http.StatusNotFound, "JobNotFound")
		return
	}

	// Set SSE headers
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	flusher, canFlush := w.(http.Flusher)

	// Send cached events that may have already been produced before we connected.
	// Read from channel until it's empty, then enter the live streaming loop.
	for {
		select {
		case event, ok := <-job.StreamCh:
			if !ok {
				// Channel closed — job finished
				return
			}
			writeTTSSSE(w, event, canFlush, flusher)
			// If this is a result event, we're done
			if event.Type == "result" {
				return
			}
		default:
			// No cached events — enter live streaming
			goto liveStream
		}
	}

liveStream:
	for {
		select {
		case event, ok := <-job.StreamCh:
			if !ok {
				// Channel closed — job finished
				return
			}
			writeTTSSSE(w, event, canFlush, flusher)
			if event.Type == "result" {
				return
			}
		case <-r.Context().Done():
			slog.Info(
				"tts sse client disconnected, cancelling job",
				slog.String("job_id", jobID),
			)
			ttsjob.CancelTTSJob(jobID)
			return
		}
	}
}

// writeTTSSSE writes a single TTS event as a typed SSE message and flushes.
func writeTTSSSE(w http.ResponseWriter, event ttsjob.TTSEvent, canFlush bool, flusher http.Flusher) {
	data, _ := json.Marshal(event)
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.Type, data)
	if canFlush {
		flusher.Flush()
	}
}
