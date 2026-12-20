package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"clawbench/internal/store"

	"clawbench/internal/quickaccess"
	"clawbench/internal/service"
	"clawbench/internal/speech"
	"clawbench/internal/summarize"
	"clawbench/internal/ttsjob"

	"github.com/stretchr/testify/assert"
)

// mockSummarizer is a test double for summarize.Summarizer.
type mockSummarizer struct {
	result       string
	err          error
	called       bool
	lastText     string
	lastLanguage string
}

func (m *mockSummarizer) Summarize(ctx context.Context, text string, language string) (string, error) {
	m.called = true
	m.lastText = text
	m.lastLanguage = language
	if m.err != nil {
		return "", m.err
	}
	if m.result != "" {
		return m.result, nil
	}
	return "summary of: " + text, nil
}

// mockSpeechProvider is a test double for speech.SpeechProvider.
type mockSpeechProvider struct {
	synthesizeErr    error
	synthesizeCalled bool
	lastSynthText    string
	lastSynthLang    string
	// synthesizeBlock, if non-nil, is closed before Synthesize returns.
	// Set before starting the job to keep the goroutine alive until the
	// stream endpoint has connected (avoids race where the goroutine
	// finishes and unregisters the job before TTSStream can look it up).
	synthesizeBlock chan struct{}
	// partialAudio, if set, is written to outputPath BEFORE synthesizeErr is
	// returned — the shape of a real truncated synthesis: a half-spoken file on
	// disk together with a failure.
	partialAudio []byte
}

func (m *mockSpeechProvider) Synthesize(ctx context.Context, text string, outputPath string, language string) error {
	m.synthesizeCalled = true
	m.lastSynthText = text
	m.lastSynthLang = language
	if m.synthesizeErr != nil {
		if len(m.partialAudio) > 0 {
			if err := os.MkdirAll(filepath.Dir(outputPath), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(outputPath, m.partialAudio, 0o644); err != nil {
				return err
			}
		}
		return m.synthesizeErr
	}
	// Create a dummy audio file at outputPath
	if err := os.MkdirAll(filepath.Dir(outputPath), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(outputPath, []byte("fake audio data"), 0o644); err != nil {
		return err
	}
	// Block until the test releases us (if configured)
	if m.synthesizeBlock != nil {
		select {
		case <-m.synthesizeBlock:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// setupTTSTest sets up a test environment with mock provider and summarizer.
// Returns the test env and a teardown function.
func setupTTSTest(t *testing.T, mockProvider speech.SpeechProvider, mockSum *mockSummarizer) (*testEnv, func()) {
	t.Helper()

	// Use the shared test environment (inits DB, project dir, etc.)
	env, envTeardown := setupTestEnv(t)

	// Save and replace the global speech provider and summarizer
	origProvider := GetSpeechProvider()
	origSummarizer := GetSummarizer()
	SetSpeechProvider(mockProvider)
	SetSummarizer(mockSum)

	teardown := func() {
		SetSpeechProvider(origProvider)
		SetSummarizer(origSummarizer)
		envTeardown()
	}

	return env, teardown
}

// --- TTSGenerate: method validation ---

func TestTTSGenerate_MethodNotAllowed(t *testing.T) {
	mockProvider := &mockSpeechProvider{}
	mockSum := &mockSummarizer{}
	_, teardown := setupTTSTest(t, mockProvider, mockSum)
	defer teardown()

	req := httptest.NewRequest(http.MethodGet, "/api/tts/generate", http.NoBody)
	req = withProjectCookie(req, t.TempDir())
	w := httptest.NewRecorder()

	TTSGenerate(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	assert.False(t, mockSum.called)
}

// --- TTSGenerate: empty text ---

func TestTTSGenerate_EmptyText(t *testing.T) {
	mockProvider := &mockSpeechProvider{}
	mockSum := &mockSummarizer{}
	env, teardown := setupTTSTest(t, mockProvider, mockSum)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]string{"text": ""})
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()

	TTSGenerate(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.False(t, mockSum.called)
}

// --- TTSGenerate: text too long ---

func TestTTSGenerate_TextTooLong(t *testing.T) {
	// Temporarily set MaxTextRunes to enforce a limit
	origMaxTextRunes := summarize.MaxTextRunes
	summarize.MaxTextRunes = 100
	defer func() { summarize.MaxTextRunes = origMaxTextRunes }()

	mockProvider := &mockSpeechProvider{}
	mockSum := &mockSummarizer{}
	env, teardown := setupTTSTest(t, mockProvider, mockSum)
	defer teardown()

	longText := strings.Repeat("x", 101)
	req := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]string{"text": longText})
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()

	TTSGenerate(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.False(t, mockSum.called)
}

// --- TTSGenerate: successful generation returns jobId ---

func TestTTSGenerate_Success(t *testing.T) {
	mockProvider := &mockSpeechProvider{}
	mockSum := &mockSummarizer{result: "这是核心结论"}
	env, teardown := setupTTSTest(t, mockProvider, mockSum)
	defer teardown()

	text := "这是一段较长的AI回复内容，需要被总结为语音。包含了详细的分析和代码示例，需要提取核心要点。"
	req := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]string{"text": text})
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()

	TTSGenerate(w, req)
	assert.Equal(t, http.StatusOK, w.Code)

	// Response should be JSON with jobId
	var resp map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &resp)
	assert.NoError(t, err)
	assert.Contains(t, resp, "jobId")
	assert.NotEmpty(t, resp["jobId"])

	// Wait for the background goroutine to complete
	hash := sha256.Sum256([]byte(text))
	cacheKey := hex.EncodeToString(hash[:])[:summarize.CacheKeyHexLen]
	job, ok := ttsjob.GetTTSJob(cacheKey)
	if ok {
		select {
		case <-job.Done:
		case <-time.After(5 * time.Second):
			t.Fatal("TTS job did not complete in time")
		}
	}

	// Verify the mock was called
	assert.True(t, mockSum.called)
	assert.True(t, mockProvider.synthesizeCalled)
}

// --- TTSGenerate: summarize failure falls back to SimpleSummarizer ---

func TestTTSGenerate_SummarizeFailure(t *testing.T) {
	mockProvider := &mockSpeechProvider{}
	mockSum := &mockSummarizer{err: context.DeadlineExceeded}
	env, teardown := setupTTSTest(t, mockProvider, mockSum)
	defer teardown()

	// Long enough that a cap would bite: a failed condensation must read the
	// WHOLE reply, not a fragment (a tail-keeping cap made playback start in the
	// middle of the answer).
	head := "开头这一句必须被读出来。"
	tail := "结尾这一句也不能被丢掉。"
	text := head + strings.Repeat("中间是完整的一段发言内容。", 100) + tail
	req := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]any{"text": text, "messageId": 777})
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()

	TTSGenerate(w, req)
	assert.Equal(t, http.StatusOK, w.Code)

	// Wait for the background goroutine to complete
	hash := sha256.Sum256([]byte(text))
	cacheKey := hex.EncodeToString(hash[:])[:summarize.CacheKeyHexLen]
	job, ok := ttsjob.GetTTSJob(cacheKey)
	if ok {
		select {
		case <-job.Done:
		case <-time.After(5 * time.Second):
			t.Fatal("TTS job did not complete in time")
		}
	}

	assert.True(t, mockSum.called)
	assert.True(t, mockProvider.synthesizeCalled, "synthesize should be called with the full text when the LLM summarizer fails")
	assert.Equal(t, text, mockProvider.lastSynthText,
		"a failed condensation must speak the whole text, head and tail included")

	// The raw text is not a summary: caching it would pin a transient model
	// failure to this message, so every later read would replay the long
	// version instead of retrying the model.
	_, cached := quickaccess.GetTTSSummaryByMessageID(777)
	assert.False(t, cached, "a degraded fallback must not be stored as the message summary")
}

// --- TTSGenerate: synthesize failure returns error via SSE stream ---

func TestTTSGenerate_SynthesizeFailure(t *testing.T) {
	mockProvider := &mockSpeechProvider{synthesizeErr: context.DeadlineExceeded}
	mockSum := &mockSummarizer{result: "总结文本"}
	env, teardown := setupTTSTest(t, mockProvider, mockSum)
	defer teardown()

	text := "测试语音合成失败的场景。"
	req := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]string{"text": text})
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()

	TTSGenerate(w, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &resp)
	assert.NoError(t, err)
	assert.Contains(t, resp, "jobId")

	// Wait for job to complete
	hash := sha256.Sum256([]byte(text))
	cacheKey := hex.EncodeToString(hash[:])[:summarize.CacheKeyHexLen]
	job, ok := ttsjob.GetTTSJob(cacheKey)
	if ok {
		select {
		case <-job.Done:
		case <-time.After(5 * time.Second):
			t.Fatal("TTS job did not complete in time")
		}
	}

	assert.True(t, mockSum.called)
	assert.True(t, mockProvider.synthesizeCalled)
}

// waitTTSJobDone blocks until the job for cacheKey has finished (or the test
// would otherwise race the background goroutine).
func waitTTSJobDone(t *testing.T, cacheKey string) {
	t.Helper()
	job, ok := ttsjob.GetTTSJob(cacheKey)
	if !ok {
		return
	}
	select {
	case <-job.Done:
	case <-time.After(5 * time.Second):
		t.Fatal("TTS job did not complete in time")
	}
}

// A truncated synthesis leaves a half-spoken file next to a failure. That file
// must not survive: the cache treats any non-empty file as a finished reading,
// so it would be served as a success on every later click and never retried.
func TestTTSGenerate_TruncatedAudioIsDiscarded(t *testing.T) {
	mockProvider := &mockSpeechProvider{
		synthesizeErr: errors.New("edge-tts: segment 1/1: truncated: 3000 bytes of audio for 900 runes"),
		partialAudio:  []byte("half a sentence"),
	}
	mockSum := &mockSummarizer{result: "总结文本"}
	env, teardown := setupTTSTest(t, mockProvider, mockSum)
	defer teardown()

	text := "这段文本合成到一半就断了。"
	hash := sha256.Sum256([]byte(text))
	cacheKey := hex.EncodeToString(hash[:])[:summarize.CacheKeyHexLen]
	absAudioPath := filepath.Join(env.ProjectDir, ".clawbench", "generated", "tts", cacheKey+".mp3")

	req := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]string{"text": text})
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()
	TTSGenerate(w, req)
	assert.Equal(t, http.StatusOK, w.Code)

	waitTTSJobDone(t, cacheKey)
	_, statErr := os.Stat(absAudioPath)
	assert.True(t, os.IsNotExist(statErr), "the half-spoken file must be removed, not cached")

	// Clicking again must synthesize again, not replay the fragment.
	mockProvider.synthesizeErr = nil
	mockProvider.partialAudio = nil
	req2 := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]string{"text": text})
	req2 = withProjectCookie(req2, env.ProjectDir)
	w2 := httptest.NewRecorder()
	TTSGenerate(w2, req2)
	var resp2 map[string]any
	assert.NoError(t, json.Unmarshal(w2.Body.Bytes(), &resp2))
	assert.NotContains(t, resp2, "cached", "a discarded fragment must not count as a cache hit")
	assert.Contains(t, resp2, "jobId")

	// Let this second job finish before the test returns. It writes the audio
	// file in the background, and t.TempDir's cleanup then races with that
	// write — on a slow runner the removal fails with "directory not empty",
	// which is a cleanup failure, not a failed assertion.
	waitTTSJobDone(t, cacheKey)
}

// Same for the streaming path (Edge TTS): the player must be told it failed,
// and the file written so far must be gone.
func TestTTSGenerate_StreamingTruncationIsDiscarded(t *testing.T) {
	mockProvider := &mockStreamingSpeechProvider{
		streamErr:    errors.New("edge-tts: segment 2/3: truncated: service spoke 40 of 300 runes"),
		partialAudio: []byte("half a sentence"),
	}
	mockSum := &mockSummarizer{result: "总结文本"}
	env, teardown := setupTTSTest(t, mockProvider, mockSum)
	defer teardown()

	text := "这段流式文本合成到一半就断了。"
	hash := sha256.Sum256([]byte(text))
	cacheKey := hex.EncodeToString(hash[:])[:summarize.CacheKeyHexLen]
	absAudioPath := filepath.Join(env.ProjectDir, ".clawbench", "generated", "tts", cacheKey+".mp3")

	req := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]string{"text": text})
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()
	TTSGenerate(w, req)
	assert.Equal(t, http.StatusOK, w.Code)

	waitTTSJobDone(t, cacheKey)
	assert.True(t, mockProvider.streamCalled)
	_, statErr := os.Stat(absAudioPath)
	assert.True(t, os.IsNotExist(statErr), "the half-spoken file must be removed, not cached")
}

// --- TTSGenerate: cache hit returns JSON directly ---

func TestTTSGenerate_CacheHit(t *testing.T) {
	mockProvider := &mockSpeechProvider{}
	mockSum := &mockSummarizer{}
	env, teardown := setupTTSTest(t, mockProvider, mockSum)
	defer teardown()

	text := "这段文本会被缓存。"
	hash := sha256.Sum256([]byte(text))
	cacheKey := hex.EncodeToString(hash[:])[:summarize.CacheKeyHexLen]
	relAudioPath := filepath.Join(".clawbench", "generated", "tts", cacheKey+".mp3")
	absAudioPath := filepath.Join(env.ProjectDir, relAudioPath)

	// Pre-create the cached file
	if err := os.MkdirAll(filepath.Dir(absAudioPath), 0o755); err != nil {
		t.Fatalf("failed to create cache dir: %v", err)
	}
	if err := os.WriteFile(absAudioPath, []byte("cached audio"), 0o644); err != nil {
		t.Fatalf("failed to write cache file: %v", err)
	}

	req := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]string{"text": text})
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()

	TTSGenerate(w, req)
	assert.Equal(t, http.StatusOK, w.Code)

	// Cache hit returns JSON directly (not SSE)
	var resp map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &resp)
	assert.NoError(t, err)
	assert.Equal(t, true, resp["cached"])
	assert.Equal(t, relAudioPath, resp["audioPath"])

	// Provider should NOT be called on cache hit
	assert.False(t, mockSum.called)
	assert.False(t, mockProvider.synthesizeCalled)
}

// --- TTSGenerate: invalid JSON body ---

func TestTTSGenerate_InvalidJSON(t *testing.T) {
	mockProvider := &mockSpeechProvider{}
	mockSum := &mockSummarizer{}
	env, teardown := setupTTSTest(t, mockProvider, mockSum)
	defer teardown()

	req := httptest.NewRequest(http.MethodPost, "/api/tts/generate", strings.NewReader(`{invalid json}`))
	req.Header.Set("Content-Type", "application/json")
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()

	TTSGenerate(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.False(t, mockSum.called)
}

// --- TTSGenerate: streaming provider success ---

func TestTTSGenerate_StreamingSuccess(t *testing.T) {
	mockProvider := &mockStreamingSpeechProvider{}
	mockSum := &mockSummarizer{result: "这是核心结论"}
	env, teardown := setupTTSTest(t, &mockProvider.mockSpeechProvider, mockSum)
	defer teardown()

	// Replace the provider with the streaming mock so the type assertion succeeds
	SetSpeechProvider(mockProvider)

	text := "这是一段较长的AI回复内容，需要被总结为语音。包含了详细的分析和代码示例，需要提取核心要点。"
	req := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]string{"text": text})
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()

	TTSGenerate(w, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &resp)
	assert.NoError(t, err)
	assert.Contains(t, resp, "jobId")
	assert.Equal(t, true, resp["streaming"], "streaming provider should return streaming: true")

	// Wait for the background goroutine to complete
	hash := sha256.Sum256([]byte(text))
	cacheKey := hex.EncodeToString(hash[:])[:summarize.CacheKeyHexLen]
	job, ok := ttsjob.GetTTSJob(cacheKey)
	if ok {
		select {
		case <-job.Done:
		case <-time.After(5 * time.Second):
			t.Fatal("TTS job did not complete in time")
		}
	}

	assert.True(t, mockSum.called)
	assert.True(t, mockProvider.streamCalled, "streaming provider should call SynthesizeStream")
	assert.False(t, mockProvider.synthesizeCalled, "non-streaming Synthesize should not be called")
}

// --- TTSGenerate: streaming provider with summarize failure ---

func TestTTSGenerate_StreamingSummarizeFailure(t *testing.T) {
	mockProvider := &mockStreamingSpeechProvider{}
	mockSum := &mockSummarizer{err: context.DeadlineExceeded}
	env, teardown := setupTTSTest(t, &mockProvider.mockSpeechProvider, mockSum)
	defer teardown()

	// Replace the provider with the streaming mock
	SetSpeechProvider(mockProvider)

	text := "这是一段需要总结的长文本内容，但由于摘要失败会直接报错。内容足够长以触发摘要流程。"
	req := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]string{"text": text})
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()

	TTSGenerate(w, req)
	assert.Equal(t, http.StatusOK, w.Code)

	// Wait for the background goroutine to complete
	hash := sha256.Sum256([]byte(text))
	cacheKey := hex.EncodeToString(hash[:])[:summarize.CacheKeyHexLen]
	job, ok := ttsjob.GetTTSJob(cacheKey)
	if ok {
		select {
		case <-job.Done:
		case <-time.After(5 * time.Second):
			t.Fatal("TTS job did not complete in time")
		}
	}

	// Summarizer was called, failed, but fallback simple summarizer should work
	// and SynthesizeStream should still be called with the fallback summary
	assert.True(t, mockSum.called)
	assert.True(t, mockProvider.streamCalled, "streaming SynthesizeStream should be called with fallback summary when LLM summarizer fails")
}

// --- TTSGenerate: streaming synthesize failure ---

func TestTTSGenerate_StreamingSynthesizeFailure(t *testing.T) {
	mockProvider := &mockStreamingSpeechProvider{
		streamErr: context.DeadlineExceeded,
	}
	mockSum := &mockSummarizer{result: "流式总结文本"}
	env, teardown := setupTTSTest(t, &mockProvider.mockSpeechProvider, mockSum)
	defer teardown()

	SetSpeechProvider(mockProvider)

	text := "测试流式语音合成失败的场景。"
	req := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]string{"text": text})
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()

	TTSGenerate(w, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &resp)
	assert.NoError(t, err)
	assert.Equal(t, true, resp["streaming"])

	// Wait for job to complete
	hash := sha256.Sum256([]byte(text))
	cacheKey := hex.EncodeToString(hash[:])[:summarize.CacheKeyHexLen]
	job, ok := ttsjob.GetTTSJob(cacheKey)
	if ok {
		select {
		case <-job.Done:
		case <-time.After(5 * time.Second):
			t.Fatal("streaming TTS job did not complete in time")
		}
	}

	assert.True(t, mockSum.called)
	assert.True(t, mockProvider.streamCalled)
}

// --- TTSGenerate: cache key is deterministic ---

// The cache key must be stable for identical inputs (so repeated playback hits
// the cache) and must vary with everything that changes the audio: the text,
// the group-chat speaker (whose name is spoken as a prefix) and the provider's
// synthesis configuration (voice / model / rate).
func TestTTSCacheKey_Deterministic(t *testing.T) {
	text := "同样的文本应该产生同样的缓存键"
	k1, _ := ttsCacheKeyAndPrefix(text, "", "zh", "edge|zh-CN-XiaoxiaoNeural|+0%")
	k2, _ := ttsCacheKeyAndPrefix(text, "", "zh", "edge|zh-CN-XiaoxiaoNeural|+0%")

	assert.Equal(t, k1, k2, "identical inputs must produce an identical cache key")
	assert.Len(t, k1, summarize.CacheKeyHexLen)
}

func TestTTSCacheKey_VariesWithProviderIdentity(t *testing.T) {
	text := "同一句话"

	xiaoxiao, _ := ttsCacheKeyAndPrefix(text, "", "zh", "edge|zh-CN-XiaoxiaoNeural|+0%")
	yunxi, _ := ttsCacheKeyAndPrefix(text, "", "zh", "edge|zh-CN-YunxiNeural|+0%")
	openai, _ := ttsCacheKeyAndPrefix(text, "", "zh", "openai|https://api.openai.com/v1|gpt-4o-mini-tts|alloy")
	noIdentity, _ := ttsCacheKeyAndPrefix(text, "", "zh", "")

	assert.NotEqual(t, xiaoxiao, yunxi, "changing the voice must invalidate the cached audio")
	assert.NotEqual(t, xiaoxiao, openai, "changing the engine must invalidate the cached audio")
	assert.NotEqual(t, xiaoxiao, noIdentity, "a provider with no identity must not collide with one that has one")
}

func TestTTSCacheKey_VariesWithSpeaker(t *testing.T) {
	text := "同意"

	alice, prefixA := ttsCacheKeyAndPrefix(text, "Alice", "zh", "edge|v|+0%")
	bob, prefixB := ttsCacheKeyAndPrefix(text, "Bob", "zh", "edge|v|+0%")
	anon, prefixAnon := ttsCacheKeyAndPrefix(text, "", "zh", "edge|v|+0%")

	assert.NotEqual(t, alice, bob, "two speakers saying the same words need distinct audio")
	assert.NotEqual(t, alice, anon)
	assert.NotEmpty(t, prefixA)
	assert.NotEmpty(t, prefixB)
	assert.Empty(t, prefixAnon, "a single-chat request has no speaker prefix")
}

// The speaker prefix is spoken, so it must be built in the language being
// synthesized, not the UI locale.
func TestTTSCacheKey_SpeakerPrefixUsesSpokenLanguage(t *testing.T) {
	_, zhPrefix := ttsCacheKeyAndPrefix("hi", "Alice", "zh", "")
	_, enPrefix := ttsCacheKeyAndPrefix("hi", "Alice", "en", "")

	assert.Contains(t, zhPrefix, "说", "a Chinese synthesis must use the Chinese prefix")
	assert.Contains(t, enPrefix, "says", "an English synthesis must use the English prefix")
}

func TestTTSProviderCacheIdentity(t *testing.T) {
	// Providers that implement CacheIdentityProvider report their config.
	edge := &speech.EdgeTTSProvider{Voice: "zh-CN-XiaoxiaoNeural", Rate: "+0%"}
	assert.Equal(t, "edge|zh-CN-XiaoxiaoNeural|+0%", ttsProviderCacheIdentity(edge))

	openai := &speech.OpenAITTSProvider{BaseURL: "https://api.openai.com/v1", Model: "gpt-4o-mini-tts", Voice: "alloy", APIKey: "sk-secret"}
	identity := ttsProviderCacheIdentity(openai)
	assert.Contains(t, identity, "gpt-4o-mini-tts")
	assert.Contains(t, identity, "alloy")
	assert.NotContains(t, identity, "sk-secret", "the API key must not enter the cache identity")

	// A provider without the method yields no identity rather than panicking.
	assert.Empty(t, ttsProviderCacheIdentity(mockSpeechProviderWithoutIdentity{}))
}

// mockSpeechProviderWithoutIdentity implements only SpeechProvider, to cover
// the CacheIdentityProvider type-assertion miss.
type mockSpeechProviderWithoutIdentity struct{}

func (mockSpeechProviderWithoutIdentity) Synthesize(context.Context, string, string, string) error {
	return nil
}

// --- SetSpeechProvider and SetSummarizer ---

func TestSetSpeechProvider(t *testing.T) {
	origProvider := GetSpeechProvider()
	defer SetSpeechProvider(origProvider)

	mock := &mockSpeechProvider{}
	SetSpeechProvider(mock)

	// Verify the global was replaced
	assert.Equal(t, GetSpeechProvider(), mock)
}

func TestSetSummarizer(t *testing.T) {
	origSum := GetSummarizer()
	defer SetSummarizer(origSum)

	mock := &mockSummarizer{}
	SetSummarizer(mock)

	// Verify the global was replaced
	assert.Equal(t, GetSummarizer(), mock)
}

// --- ensure mockSummarizer satisfies Summarizer interface ---
var _ summarize.Summarizer = (*mockSummarizer)(nil)

// mockStreamingSpeechProvider extends mockSpeechProvider with streaming support.
type mockStreamingSpeechProvider struct {
	mockSpeechProvider
	streamCalled   bool
	lastStreamText string
	lastStreamLang string
	streamErr      error
	streamBlock    chan struct{}
	// partialAudio is written before streamErr is returned, so a test can prove
	// that a half-spoken stream is discarded rather than left as a cache hit.
	partialAudio []byte
}

func (m *mockStreamingSpeechProvider) SynthesizeStream(ctx context.Context, text string, outputPath string, language string, chunkCh chan<- []byte) error {
	m.streamCalled = true
	m.lastStreamText = text
	m.lastStreamLang = language
	if m.streamErr != nil {
		if len(m.partialAudio) > 0 {
			if err := os.MkdirAll(filepath.Dir(outputPath), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(outputPath, m.partialAudio, 0o644); err != nil {
				return err
			}
		}
		return m.streamErr
	}
	if err := os.MkdirAll(filepath.Dir(outputPath), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(outputPath, []byte("fake streaming audio data"), 0o644); err != nil {
		return err
	}
	select {
	case chunkCh <- []byte("fake chunk"):
	case <-ctx.Done():
		return ctx.Err()
	}
	if m.streamBlock != nil {
		select {
		case <-m.streamBlock:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// --- ensure mockSpeechProvider satisfies SpeechProvider interface ---
var _ speech.SpeechProvider = (*mockSpeechProvider)(nil)

// --- ensure mockStreamingSpeechProvider satisfies StreamingSpeechProvider interface ---
var _ speech.StreamingSpeechProvider = (*mockStreamingSpeechProvider)(nil)

// --- GetSpeechProvider / SetSpeechProvider concurrent access ---

func TestGetSpeechProvider_ConcurrentAccess(t *testing.T) {
	origProvider := GetSpeechProvider()
	defer SetSpeechProvider(origProvider)

	altProvider := &mockSpeechProvider{}
	done := make(chan struct{})

	// Concurrent setter goroutine
	go func() {
		defer func() { done <- struct{}{} }()
		for range 100 {
			SetSpeechProvider(altProvider)
			SetSpeechProvider(origProvider)
		}
	}()

	// Concurrent reader goroutine
	go func() {
		defer func() { done <- struct{}{} }()
		for range 100 {
			_ = GetSpeechProvider()
		}
	}()

	// Wait for both goroutines (no data race = test passes under -race)
	<-done
	<-done
}

// --- GetSummarizer / SetSummarizer concurrent access ---

func TestGetSummarizer_ConcurrentAccess(t *testing.T) {
	origSum := GetSummarizer()
	defer SetSummarizer(origSum)

	altSum := &mockSummarizer{}
	done := make(chan struct{})

	// Concurrent setter goroutine
	go func() {
		defer func() { done <- struct{}{} }()
		for range 100 {
			SetSummarizer(altSum)
			SetSummarizer(origSum)
		}
	}()

	// Concurrent reader goroutine
	go func() {
		defer func() { done <- struct{}{} }()
		for range 100 {
			_ = GetSummarizer()
		}
	}()

	// Wait for both goroutines (no data race = test passes under -race)
	<-done
	<-done
}

// --- TTSGenerate: language propagation ---

func TestTTSGenerate_LanguageDefaultToZh(t *testing.T) {
	mockProvider := &mockSpeechProvider{}
	mockSum := &mockSummarizer{result: "核心结论"}
	env, teardown := setupTTSTest(t, mockProvider, mockSum)
	defer teardown()

	// Send request WITHOUT language field
	text := "这是一段较长的AI回复内容，需要被总结为语音。包含了详细的分析和代码示例，需要提取核心要点。"
	req := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]string{"text": text})
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()

	TTSGenerate(w, req)
	assert.Equal(t, http.StatusOK, w.Code)

	// Wait for job to complete
	hash := sha256.Sum256([]byte(text))
	cacheKey := hex.EncodeToString(hash[:])[:summarize.CacheKeyHexLen]
	if job, ok := ttsjob.GetTTSJob(cacheKey); ok {
		select {
		case <-job.Done:
		case <-time.After(5 * time.Second):
			t.Fatal("TTS job did not complete in time")
		}
	}

	// Language should default to "zh"
	assert.Equal(t, "zh", mockSum.lastLanguage)
	assert.Equal(t, "zh", mockProvider.lastSynthLang)
}

func TestTTSGenerate_LanguageEn(t *testing.T) {
	mockProvider := &mockSpeechProvider{}
	mockSum := &mockSummarizer{result: "Core conclusion"}
	env, teardown := setupTTSTest(t, mockProvider, mockSum)
	defer teardown()

	// Send request WITH language="en"
	text := "This is a long AI response that contains detailed analysis and code examples, requiring core point extraction."
	req := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]string{"text": text, "language": "en"})
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()

	TTSGenerate(w, req)
	assert.Equal(t, http.StatusOK, w.Code)

	// Wait for job to complete
	hash := sha256.Sum256([]byte(text))
	cacheKey := hex.EncodeToString(hash[:])[:summarize.CacheKeyHexLen]
	if job, ok := ttsjob.GetTTSJob(cacheKey); ok {
		select {
		case <-job.Done:
		case <-time.After(5 * time.Second):
			t.Fatal("TTS job did not complete in time")
		}
	}

	assert.Equal(t, "en", mockSum.lastLanguage)
	assert.Equal(t, "en", mockProvider.lastSynthLang)
}

func TestTTSGenerate_LanguageJa(t *testing.T) {
	mockProvider := &mockSpeechProvider{}
	mockSum := &mockSummarizer{result: "核心の結論"}
	env, teardown := setupTTSTest(t, mockProvider, mockSum)
	defer teardown()

	text := "これは長いAIの応答内容であり、音声に要約する必要があります。詳細な分析とコード例が含まれています。"
	req := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]string{"text": text, "language": "ja"})
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()

	TTSGenerate(w, req)
	assert.Equal(t, http.StatusOK, w.Code)

	// Wait for job to complete
	hash := sha256.Sum256([]byte(text))
	cacheKey := hex.EncodeToString(hash[:])[:summarize.CacheKeyHexLen]
	if job, ok := ttsjob.GetTTSJob(cacheKey); ok {
		select {
		case <-job.Done:
		case <-time.After(5 * time.Second):
			t.Fatal("TTS job did not complete in time")
		}
	}

	assert.Equal(t, "ja", mockSum.lastLanguage)
	assert.Equal(t, "ja", mockProvider.lastSynthLang)
}

// --- TTSStream: SSE streaming via EventSource-compatible format ---

func TestTTSStream_Success(t *testing.T) {
	block := make(chan struct{})
	mockProvider := &mockSpeechProvider{synthesizeBlock: block}
	mockSum := &mockSummarizer{result: "这是核心结论"}
	env, teardown := setupTTSTest(t, mockProvider, mockSum)
	defer teardown()

	text := "这是用于测试SSE流的文本内容，包含足够的文字以触发摘要流程。"
	req := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]string{"text": text})
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()

	TTSGenerate(w, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var genResp map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &genResp)
	jobID, _ := genResp["jobId"].(string)

	// Wait for the summarizing phase to be sent (ensures the goroutine is running)
	hash := sha256.Sum256([]byte(text))
	cacheKey := hex.EncodeToString(hash[:])[:summarize.CacheKeyHexLen]
	job, ok := ttsjob.GetTTSJob(cacheKey)
	if !ok {
		t.Fatal("TTS job not found after TTSGenerate returned")
	}

	// Connect to the stream endpoint while the job is still alive.
	//
	// This must be synchronized, not merely ordered: releasing the mock lets the
	// job goroutine run to completion, and its deferred UnregisterTTSJob removes
	// the job from the registry. If that lands before TTSStream's own lookup,
	// the handler answers 404 (JobNotFound) instead of streaming — which is
	// exactly the flake this test used to hit under load (reproduced with
	// -count=100; macOS CI failed on it). So: run the handler in a goroutine,
	// wait until it has written its first event (proof it resolved the job and
	// is draining), and only then release the mock.
	streamReq := httptest.NewRequest(http.MethodGet, "/api/tts/stream/"+jobID, http.NoBody)
	streamReq = withProjectCookie(streamReq, env.ProjectDir)
	streamW := newFirstWriteRecorder()

	streamDone := make(chan struct{})
	go func() {
		TTSStream(streamW, streamReq)
		close(streamDone)
	}()

	select {
	case <-streamW.firstWrite:
		// Handler resolved the job and emitted its first SSE event.
	case <-time.After(5 * time.Second):
		t.Fatal("TTSStream did not emit any event within 5s")
	}

	// Now the handler holds the job; let synthesis finish.
	close(block)

	// Wait for the job to complete so events are fully flushed.
	select {
	case <-job.Done:
	case <-time.After(5 * time.Second):
		t.Fatal("TTS job did not complete in time")
	}
	select {
	case <-streamDone:
	case <-time.After(5 * time.Second):
		t.Fatal("TTSStream did not return after the job finished")
	}

	body := streamW.Body.String()
	assert.Contains(t, body, "event: phase")
	assert.Contains(t, body, "summarizing")
	assert.Contains(t, body, "synthesizing")
	assert.Contains(t, body, "event: result")
}

// firstWriteRecorder is an httptest.ResponseRecorder that closes firstWrite on
// its first Write. Tests use it to synchronize with a streaming handler that
// blocks after emitting its first event: the signal proves the handler is
// running and has already produced output, without a sleep.
type firstWriteRecorder struct {
	*httptest.ResponseRecorder
	firstWrite chan struct{}
	once       sync.Once
}

func newFirstWriteRecorder() *firstWriteRecorder {
	return &firstWriteRecorder{
		ResponseRecorder: httptest.NewRecorder(),
		firstWrite:       make(chan struct{}),
	}
}

func (w *firstWriteRecorder) Write(b []byte) (int, error) {
	n, err := w.ResponseRecorder.Write(b)
	w.once.Do(func() { close(w.firstWrite) })
	return n, err
}

// Flush implements http.Flusher so the streaming handler takes its flush path.
func (w *firstWriteRecorder) Flush() {
	w.ResponseRecorder.Flush()
}

func TestTTSStream_JobNotFound(t *testing.T) {
	_, teardown := setupTTSTest(t, &mockSpeechProvider{}, &mockSummarizer{})
	defer teardown()

	req := httptest.NewRequest(http.MethodGet, "/api/tts/stream/nonexistent", http.NoBody)
	req = withProjectCookie(req, t.TempDir())
	w := httptest.NewRecorder()

	TTSStream(w, req)
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestTTSStream_MissingJobID(t *testing.T) {
	_, teardown := setupTTSTest(t, &mockSpeechProvider{}, &mockSummarizer{})
	defer teardown()

	req := httptest.NewRequest(http.MethodGet, "/api/tts/stream/", http.NoBody)
	req = withProjectCookie(req, t.TempDir())
	w := httptest.NewRecorder()

	TTSStream(w, req)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// --- TTSGenerate: MessageID-based summary lookup ---

func TestTTSGenerate_WithMessageID_CachedAudio(t *testing.T) {
	mockProvider := &mockSpeechProvider{}
	mockSum := &mockSummarizer{result: "核心总结"}
	env, teardown := setupTTSTest(t, mockProvider, mockSum)
	defer teardown()

	text := "这是一段较长的AI回复内容，需要被总结为语音。包含了详细的分析和代码示例，需要提取核心要点。"

	// First request: generate and cache audio (with messageId for SaveTTSSummaryByMessageID)
	req1 := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]any{"text": text, "messageId": 100})
	req1 = withProjectCookie(req1, env.ProjectDir)
	w1 := httptest.NewRecorder()
	TTSGenerate(w1, req1)
	assert.Equal(t, http.StatusOK, w1.Code)

	// Wait for TTS job to complete so audio is cached and SaveTTSSummaryByMessageID is called
	hash := sha256.Sum256([]byte(text))
	cacheKey := hex.EncodeToString(hash[:])[:summarize.CacheKeyHexLen]
	job, ok := ttsjob.GetTTSJob(cacheKey)
	if ok {
		select {
		case <-job.Done:
		case <-time.After(5 * time.Second):
			t.Fatal("TTS job did not complete in time")
		}
	}

	// Verify the summary was saved by the goroutine (covers SaveTTSSummaryByMessageID)
	savedSummary, found := quickaccess.GetTTSSummaryByMessageID(100)
	assert.True(t, found, "TTS summary should be saved for message ID 100")
	assert.Equal(t, "核心总结", savedSummary)

	// Second request with same text + messageId: should hit audio cache
	// and look up summary by message ID instead of cache key
	req2 := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]any{"text": text, "messageId": 100})
	req2 = withProjectCookie(req2, env.ProjectDir)
	w2 := httptest.NewRecorder()
	TTSGenerate(w2, req2)
	assert.Equal(t, http.StatusOK, w2.Code)

	var resp map[string]any
	err := json.Unmarshal(w2.Body.Bytes(), &resp)
	assert.NoError(t, err)
	assert.Equal(t, true, resp["cached"])
}

func TestTTSGenerate_WithMessageID_SummaryCacheHit(t *testing.T) {
	mockProvider := &mockSpeechProvider{}
	mockSum := &mockSummarizer{result: "核心总结"}
	env, teardown := setupTTSTest(t, mockProvider, mockSum)
	defer teardown()

	// Pre-save a TTS summary for message ID 200
	err := quickaccess.SaveTTSSummaryByMessageID(200, "预设的TTS总结")
	assert.NoError(t, err)

	text := "这是一段较长的AI回复内容，需要被总结为语音。包含了详细的分析和代码示例，需要提取核心要点。"
	req := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]any{"text": text, "messageId": 200})
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()

	TTSGenerate(w, req)
	assert.Equal(t, http.StatusOK, w.Code)

	// Wait for TTS job to complete
	hash := sha256.Sum256([]byte(text))
	cacheKey := hex.EncodeToString(hash[:])[:summarize.CacheKeyHexLen]
	job, ok := ttsjob.GetTTSJob(cacheKey)
	if ok {
		select {
		case <-job.Done:
		case <-time.After(5 * time.Second):
			t.Fatal("TTS job did not complete in time")
		}
	}

	// The mock summarizer should NOT have been called since we had a cached summary
	assert.False(t, mockSum.called)
}

func TestTTSGenerate_WithZeroMessageID_SkipsMessageIDLookup(t *testing.T) {
	mockProvider := &mockSpeechProvider{}
	mockSum := &mockSummarizer{result: "总结"}
	env, teardown := setupTTSTest(t, mockProvider, mockSum)
	defer teardown()

	text := "这是一段较长的AI回复内容，需要被总结为语音。包含了详细的分析和代码示例，需要提取核心要点。"
	// messageId = 0 means no message-based lookup
	req := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]any{"text": text, "messageId": 0})
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()

	TTSGenerate(w, req)
	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	err := json.Unmarshal(w.Body.Bytes(), &resp)
	assert.NoError(t, err)
	assert.Contains(t, resp, "jobId")

	// Wait for completion
	hash := sha256.Sum256([]byte(text))
	cacheKey := hex.EncodeToString(hash[:])[:summarize.CacheKeyHexLen]
	job, ok := ttsjob.GetTTSJob(cacheKey)
	if ok {
		select {
		case <-job.Done:
		case <-time.After(5 * time.Second):
			t.Fatal("TTS job did not complete in time")
		}
	}

	// Summarizer should have been called (no cache hit for messageId=0)
	assert.True(t, mockSum.called)
}

func TestTTSGenerate_SaveTTSSummaryByMessageID_DBError(t *testing.T) {
	mockProvider := &mockSpeechProvider{}
	mockSum := &mockSummarizer{result: "核心总结"}
	env, teardown := setupTTSTest(t, mockProvider, mockSum)
	defer teardown()

	// Drop the tts_summaries table to force SaveTTSSummaryByMessageID to fail
	_, _ = store.UnsafeDBForTest().Exec("DROP TABLE tts_summaries")

	text := "这是一段较长的AI回复内容，需要被总结为语音。包含了详细的分析和代码示例，需要提取核心要点。"
	req := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]any{"text": text, "messageId": 300})
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()

	TTSGenerate(w, req)
	assert.Equal(t, http.StatusOK, w.Code)

	// Wait for the TTS job to complete (should still succeed despite DB error)
	hash := sha256.Sum256([]byte(text))
	cacheKey := hex.EncodeToString(hash[:])[:summarize.CacheKeyHexLen]
	job, ok := ttsjob.GetTTSJob(cacheKey)
	if ok {
		select {
		case <-job.Done:
		case <-time.After(5 * time.Second):
			t.Fatal("TTS job did not complete in time")
		}
	}

	// Verify the job completed successfully despite the DB save error
	assert.True(t, mockSum.called)
}

// --- ttsExtractConclusion: extracts final answer from message blocks ---

func TestTTSExtractConclusion_LastAnswerAfterToolUse(t *testing.T) {
	_, teardown := setupTTSTest(t, &mockSpeechProvider{}, &mockSummarizer{})
	defer teardown()

	// Insert a message with: text(intro) → tool_use → text(conclusion)
	content := `{"blocks":[{"type":"text","text":"Let me check the code."},{"type":"tool_use","name":"Read","id":"1","input":{"file_path":"/foo.go"}},{"type":"text","text":"The fix is to add a null check on line 42."}]}`
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES ('/test', 'assistant', ?, 'sess-tts-1', 'claude', 0)",
		content,
	)
	assert.NoError(t, err)
	msgID, _ := result.LastInsertId()

	conclusion := ttsExtractConclusion(msgID)
	assert.Equal(t, "The fix is to add a null check on line 42.", conclusion)
}

func TestTTSExtractConclusion_NoToolUse_ReturnsLongestText(t *testing.T) {
	_, teardown := setupTTSTest(t, &mockSpeechProvider{}, &mockSummarizer{})
	defer teardown()

	// Message with only text blocks (no tool_use) → longest text block
	content := `{"blocks":[{"type":"text","text":"Short intro."},{"type":"text","text":"This is the main answer with much more detail and explanation about the fix."}]}`
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES ('/test', 'assistant', ?, 'sess-tts-2', 'claude', 0)",
		content,
	)
	assert.NoError(t, err)
	msgID, _ := result.LastInsertId()

	conclusion := ttsExtractConclusion(msgID)
	assert.Equal(t, "This is the main answer with much more detail and explanation about the fix.", conclusion)
}

func TestTTSExtractConclusion_WithAskCard(t *testing.T) {
	_, teardown := setupTTSTest(t, &mockSpeechProvider{}, &mockSummarizer{})
	defer teardown()

	// Message: text(conclusion) → ask card
	content := `{"blocks":[{"type":"text","text":"The fix is done."},{"type":"card","id":"card-1-1","name":"ask","text":"等待你的回答","done":true,"input":{"questions":[{"id":"q1","question":"Which approach?","header":"Approach","options":[{"label":"Option A","description":"Fast"},{"label":"Option B","description":"Safe"}]}]}}]}`
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES ('/test', 'assistant', ?, 'sess-tts-3', 'claude', 0)",
		content,
	)
	assert.NoError(t, err)
	msgID, _ := result.LastInsertId()

	conclusion := ttsExtractConclusion(msgID)
	assert.Contains(t, conclusion, "The fix is done.")
	assert.Contains(t, conclusion, "Which approach?")
	assert.Contains(t, conclusion, "Option A — Fast")
	assert.Contains(t, conclusion, "Option B — Safe")
}

func TestTTSExtractConclusion_OnlyAskCard(t *testing.T) {
	_, teardown := setupTTSTest(t, &mockSpeechProvider{}, &mockSummarizer{})
	defer teardown()

	// Message with only an ask card (no text blocks)
	content := `{"blocks":[{"type":"card","id":"card-1-1","name":"ask","text":"等待你的回答","done":true,"input":{"questions":[{"id":"q1","question":"Proceed?","options":[{"label":"Yes"},{"label":"No"}]}]}}]}`
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES ('/test', 'assistant', ?, 'sess-tts-4', 'claude', 0)",
		content,
	)
	assert.NoError(t, err)
	msgID, _ := result.LastInsertId()

	conclusion := ttsExtractConclusion(msgID)
	assert.Contains(t, conclusion, "Proceed?")
	assert.Contains(t, conclusion, "Yes, No")
}

func TestTTSExtractConclusion_MessageNotFound(t *testing.T) {
	_, teardown := setupTTSTest(t, &mockSpeechProvider{}, &mockSummarizer{})
	defer teardown()

	conclusion := ttsExtractConclusion(999999)
	assert.Equal(t, "", conclusion)
}

func TestTTSExtractConclusion_EmptyBlocks(t *testing.T) {
	_, teardown := setupTTSTest(t, &mockSpeechProvider{}, &mockSummarizer{})
	defer teardown()

	content := `{"blocks":[]}`
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES ('/test', 'assistant', ?, 'sess-tts-5', 'claude', 0)",
		content,
	)
	assert.NoError(t, err)
	msgID, _ := result.LastInsertId()

	conclusion := ttsExtractConclusion(msgID)
	assert.Equal(t, "", conclusion)
}

// --- TTSGenerate: messageId conclusion extraction replaces full text ---

func TestTTSGenerate_WithMessageID_UsesConclusionNotFullText(t *testing.T) {
	mockProvider := &mockSpeechProvider{}
	mockSum := &mockSummarizer{result: "精简结论"}
	env, teardown := setupTTSTest(t, mockProvider, mockSum)
	defer teardown()

	// Insert a message with intro text + tool_use + conclusion text
	content := `{"blocks":[{"type":"text","text":"Let me check the file."},{"type":"tool_use","name":"Read","id":"10","input":{"file_path":"/foo.go"}},{"type":"text","text":"The answer is 42."}]}`
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'assistant', ?, 'sess-tts-conc', 'claude', 0)",
		env.ProjectDir, content,
	)
	assert.NoError(t, err)
	msgID, _ := result.LastInsertId()

	// Send TTS request with full text (as frontend does) + messageId
	fullText := "Let me check the file.\nThe answer is 42."
	req := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]any{"text": fullText, "messageId": msgID, "language": "zh"})
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()

	TTSGenerate(w, req)
	assert.Equal(t, http.StatusOK, w.Code)

	// Wait for job to complete
	// The cache key is computed from the conclusion text (after extraction), not the full text
	conclusionText := "The answer is 42."
	hash := sha256.Sum256([]byte(conclusionText))
	cacheKey := hex.EncodeToString(hash[:])[:summarize.CacheKeyHexLen]
	if job, ok := ttsjob.GetTTSJob(cacheKey); ok {
		select {
		case <-job.Done:
		case <-time.After(5 * time.Second):
			t.Fatal("TTS job did not complete in time")
		}
	}

	// The summarizer should have received the conclusion text, not the full text
	assert.True(t, mockSum.called)
	assert.Equal(t, conclusionText, mockSum.lastText)
}

// ttsExtractConclusion must not read a GROUP timeline's private notes (bcc):
// the frontend strips them, but when messageId is present the handler OVERRIDES
// the frontend text with the DB content — so the policy must be applied here too.
// Only a group session carries the protocol, so the message must live on a group
// timeline for the strip to apply.
func TestTTSExtractConclusion_StripsBcc(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	groupID, _, err := service.CreateGroup(env.ProjectDir, "TTS组", "codebuddy", "codebuddy", "Host")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	content := `{"blocks":[{"type":"text","text":"公开表态 <clawbench-mention targets=\"A\" private>只有A能听到的秘密</clawbench-mention> 结束"}]}`
	msgID, err := service.AddChatMessage(env.ProjectDir, "codebuddy", groupID, "assistant", content, nil, false, "")
	if err != nil {
		t.Fatalf("AddChatMessage: %v", err)
	}

	got := ttsExtractConclusion(msgID)
	if strings.Contains(got, "只有A能听到的秘密") {
		t.Fatalf("the private note must not be spoken: %q", got)
	}
	if strings.Contains(got, "clawbench-mention") {
		t.Fatalf("the tag must not be spoken: %q", got)
	}
	if !strings.Contains(got, "公开表态") {
		t.Fatalf("the public text must survive: %q", got)
	}
}

// A SINGLE chat has no group protocol: a reply that merely DISCUSSES the tag
// syntax (an unclosed literal tag in prose) must be spoken verbatim, not
// truncated at the tag. Regression: message 58879's summary was cut 1551 → 1258.
func TestTTSExtractConclusion_SingleChatKeepsLiteralTag(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	sessionID, err := service.CreateSession(env.ProjectDir, "codebuddy", "TTS", "codebuddy", "", "default", "chat")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	content := `{"blocks":[{"type":"text","text":"用户的消息里写 \u003cclawbench-mention private\u003e 不会被落库，后面的内容必须保留"}]}`
	msgID, err := service.AddChatMessage(env.ProjectDir, "codebuddy", sessionID, "assistant", content, nil, false, "")
	if err != nil {
		t.Fatalf("AddChatMessage: %v", err)
	}

	got := ttsExtractConclusion(msgID)
	if !strings.Contains(got, "后面的内容必须保留") {
		t.Fatalf("single-chat tail must be spoken: %q", got)
	}
}

// --- TTS speaker prefix (group chat) ---

// The spoken audio must carry "<name>说：" while the summary (returned to the
// client and stored for cache reuse) stays clean — the prefix must never
// participate in summarization.
func TestTTSGenerate_SpeakerName_PrefixSpokenNotSummarized(t *testing.T) {
	mockProvider := &mockSpeechProvider{}
	mockSum := &mockSummarizer{result: "这是核心结论"}
	env, teardown := setupTTSTest(t, mockProvider, mockSum)
	defer teardown()

	text := "群聊里的一段回复，需要被总结后朗读出来，并带上发言人的名字前缀。"
	req := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]any{
		"text":        text,
		"speakerName": "张三",
		"language":    "zh",
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()

	TTSGenerate(w, req)
	assert.Equal(t, http.StatusOK, w.Code)

	// Speaker name is folded into the cache key.
	hash := sha256.Sum256([]byte("张三\x00" + text))
	cacheKey := hex.EncodeToString(hash[:])[:summarize.CacheKeyHexLen]
	job, ok := ttsjob.GetTTSJob(cacheKey)
	if ok {
		select {
		case <-job.Done:
		case <-time.After(5 * time.Second):
			t.Fatal("TTS job did not complete in time")
		}
	}

	// The prefix is spoken...
	assert.Equal(t, "张三说：这是核心结论", mockProvider.lastSynthText)
	// ...but the summarizer never saw the speaker name (it receives the raw
	// request text, which the frontend sends without any prefix).
	assert.Equal(t, text, mockSum.lastText)
}

// A single chat (no speakerName) must be byte-for-byte unchanged: no prefix and
// the legacy cache key.
func TestTTSGenerate_NoSpeakerName_NoPrefixLegacyCacheKey(t *testing.T) {
	mockProvider := &mockSpeechProvider{}
	mockSum := &mockSummarizer{result: "结论"}
	env, teardown := setupTTSTest(t, mockProvider, mockSum)
	defer teardown()

	text := "单聊的一段回复，不应带任何前缀。"
	req := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]string{"text": text, "language": "zh"})
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()

	TTSGenerate(w, req)
	assert.Equal(t, http.StatusOK, w.Code)

	hash := sha256.Sum256([]byte(text))
	cacheKey := hex.EncodeToString(hash[:])[:summarize.CacheKeyHexLen]
	job, ok := ttsjob.GetTTSJob(cacheKey)
	if ok {
		select {
		case <-job.Done:
		case <-time.After(5 * time.Second):
			t.Fatal("TTS job did not complete in time")
		}
	}

	assert.Equal(t, "结论", mockProvider.lastSynthText)
}

func TestTTSSynthText(t *testing.T) {
	assert.Equal(t, "正文", ttsSynthText("", "正文"), "empty prefix is a no-op")
	assert.Equal(t, "Alice says: 正文", ttsSynthText("Alice says: ", "正文"))
	assert.Equal(t, "张三说：正文", ttsSynthText("张三说：", "正文"))
}

// The prefix follows the SPOKEN language, not the UI locale: an English TTS
// request must say "Alice says: ", never a Chinese prefix.
func TestTTSGenerate_SpeakerName_EnglishPrefix(t *testing.T) {
	mockProvider := &mockSpeechProvider{}
	mockSum := &mockSummarizer{result: "the conclusion"}
	env, teardown := setupTTSTest(t, mockProvider, mockSum)
	defer teardown()

	text := "a group reply to be summarized and spoken with the speaker name."
	req := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]any{
		"text":        text,
		"speakerName": "Alice",
		"language":    "en",
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()

	TTSGenerate(w, req)
	assert.Equal(t, http.StatusOK, w.Code)

	hash := sha256.Sum256([]byte("Alice\x00" + text))
	cacheKey := hex.EncodeToString(hash[:])[:summarize.CacheKeyHexLen]
	job, ok := ttsjob.GetTTSJob(cacheKey)
	if ok {
		select {
		case <-job.Done:
		case <-time.After(5 * time.Second):
			t.Fatal("TTS job did not complete in time")
		}
	}

	assert.Equal(t, "Alice says: the conclusion", mockProvider.lastSynthText)
}

// A card written as a <clawbench-ask-question> tag must be read aloud too. The
// hand-written reader this replaced understood only the tool-block shape, so
// every card in the form the system prompt actually asks for was silent.
// A retired <clawbench-ask-question> tag left in an old message is NOT read as a
// card any more: it stays plain text (and the tag itself is stripped as markup).
func TestTTSExtractConclusion_LegacyTagIsNotACard(t *testing.T) {
	_, teardown := setupTTSTest(t, &mockSpeechProvider{}, &mockSummarizer{})
	defer teardown()

	content := `{"blocks":[{"type":"text","text":"\u003cclawbench-ask-question\u003e\n**Approach**\nWhich approach?\n- Option A — Fast\n\u003c/clawbench-ask-question\u003e"}]}`
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES ('/test', 'assistant', ?, 'sess-tts-tag', 'claude', 0)",
		content,
	)
	assert.NoError(t, err)
	msgID, _ := result.LastInsertId()

	conclusion := ttsExtractConclusion(msgID)
	// The retired tag is not read as a card, and its markup is never spoken.
	assert.NotContains(t, conclusion, "clawbench-ask-question")
	assert.Contains(t, conclusion, "Which approach?")
}

// A sub-agent's card is not the main agent's question and must not be read out.
func TestTTSExtractConclusion_SkipsSubAgentCard(t *testing.T) {
	_, teardown := setupTTSTest(t, &mockSpeechProvider{}, &mockSummarizer{})
	defer teardown()

	content := `{"blocks":[{"type":"text","text":"Here is the answer."},{"type":"card","id":"card-1-1","name":"ask","parent_tool_call_id":"call-1","input":{"questions":[{"id":"q1","question":"Sub question?","options":[{"label":"X"}]}]}}]}`
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES ('/test', 'assistant', ?, 'sess-tts-sub', 'claude', 0)",
		content,
	)
	assert.NoError(t, err)
	msgID, _ := result.LastInsertId()

	conclusion := ttsExtractConclusion(msgID)
	assert.Contains(t, conclusion, "Here is the answer.")
	assert.NotContains(t, conclusion, "Sub question?")
}
