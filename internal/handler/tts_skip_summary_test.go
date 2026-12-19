package handler

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"clawbench/internal/store"
	"clawbench/internal/summarize"
	"clawbench/internal/ttsjob"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 「输出过程中朗读」模式：回复还在流式输出，前端按句切段送过来，每段都带着
// skipSummary。服务端必须**不调通用辅助模型**，只用非 AI 清理（StripMarkdown）——
// 否则等一次模型摘要就把「边输出边读」的意义抵消掉了。
func TestTTSGenerate_SkipSummary_DoesNotCallSummarizer(t *testing.T) {
	mockProvider := &mockSpeechProvider{}
	mockSum := &mockSummarizer{result: "这是摘要，不该被用到"}
	env, teardown := setupTTSTest(t, mockProvider, mockSum)
	defer teardown()

	text := "这一段是流式切出来的正文，还没等整篇写完就要读。"
	req := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]any{
		"text":        text,
		"skipSummary": true,
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()

	TTSGenerate(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	waitForTTSJob(t, text)

	assert.False(t, mockSum.called, "skipSummary 下绝不能调用通用辅助模型")
	assert.True(t, mockProvider.synthesizeCalled)
	assert.Equal(t, text, mockProvider.lastSynthText, "念的应该是清理后的原文，不是摘要")
}

// 清理仍然生效：代码块 / 表格 / 公式照样不念（「跳过摘要」不等于「把 Markdown 念出来」）。
func TestTTSGenerate_SkipSummary_StillStripsUnreadable(t *testing.T) {
	mockProvider := &mockSpeechProvider{}
	mockSum := &mockSummarizer{}
	env, teardown := setupTTSTest(t, mockProvider, mockSum)
	defer teardown()

	text := "先说结论。\n```go\nfunc main() {}\n```\n然后是公式 $$x^2$$ 和结论。"
	req := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]any{
		"text":        text,
		"skipSummary": true,
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()

	TTSGenerate(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	waitForTTSJob(t, text)

	assert.False(t, mockSum.called)
	assert.NotContains(t, mockProvider.lastSynthText, "func main()", "代码块不该被念出来")
	assert.NotContains(t, mockProvider.lastSynthText, "$$", "公式不该被念出来")
	assert.Contains(t, mockProvider.lastSynthText, "先说结论")
}

// 一段全是标记（清理后什么都不剩）时不能合成一段空音频，也不能假装成功。
func TestTTSGenerate_SkipSummary_AllMarkupReportsFailure(t *testing.T) {
	mockProvider := &mockSpeechProvider{}
	mockSum := &mockSummarizer{}
	env, teardown := setupTTSTest(t, mockProvider, mockSum)
	defer teardown()

	text := "```\ncode only\n```"
	req := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]any{
		"text":        text,
		"skipSummary": true,
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()

	TTSGenerate(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	waitForTTSJob(t, text)

	assert.False(t, mockSum.called)
	assert.False(t, mockProvider.synthesizeCalled, "没有可念的文字就不该合成音频")
}

// skipSummary 是「不摘要」，不是「不清理」：SummarizeOnly（手机系统朗读）那条
// 路径不受影响，仍走通用辅助模型 —— 两条开关语义不同，不能互相串。
func TestTTSGenerate_SkipSummary_DoesNotAffectSummarizeOnly(t *testing.T) {
	mockProvider := &mockSpeechProvider{}
	mockSum := &mockSummarizer{result: "手机要念的摘要"}
	env, teardown := setupTTSTest(t, mockProvider, mockSum)
	defer teardown()

	req := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]any{
		"text":          "一段需要被摘要的长回复内容。",
		"summarizeOnly": true,
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()

	TTSGenerate(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "手机要念的摘要", resp["summary"])
	assert.True(t, mockSum.called, "summarizeOnly 仍然要走摘要")
	assert.False(t, mockProvider.synthesizeCalled)
}

// waitForTTSJob 等缓存键对应的 TTS 任务跑完（缓存键与合成文本一一对应）。
func waitForTTSJob(t *testing.T, text string) {
	t.Helper()
	hash := sha256.Sum256([]byte(text))
	cacheKey := hex.EncodeToString(hash[:])[:summarize.CacheKeyHexLen]
	if job, ok := ttsjob.GetTTSJob(cacheKey); ok {
		select {
		case <-job.Done:
		case <-time.After(5 * time.Second):
			t.Fatal("TTS job did not complete in time")
		}
	}
}

// skipSummary 下即使带了 messageId，也不能用数据库里的整篇「最终结论」覆盖这一小段
// —— 那会让边输出边读退化成整篇重读（而且流式期间这轮还没落库）。
func TestTTSGenerate_SkipSummary_IgnoresMessageIDConclusion(t *testing.T) {
	mockProvider := &mockSpeechProvider{}
	mockSum := &mockSummarizer{result: "摘要"}
	env, teardown := setupTTSTest(t, mockProvider, mockSum)
	defer teardown()

	content := `{"blocks":[{"type":"text","text":"数据库里的整篇结论。"}]}`
	result, err := store.UnsafeDBForTest().Exec(
		"INSERT INTO chat_history (project_id, role, content, session_id, backend, streaming) VALUES (?, 'assistant', ?, 'sess-skip-summary', 'claude', 0)",
		env.ProjectDir, content,
	)
	require.NoError(t, err)
	msgID, _ := result.LastInsertId()

	segment := "这一段是流式切出来的正文。"
	req := newRequest(t, http.MethodPost, "/api/tts/generate", map[string]any{
		"text":        segment,
		"messageId":   msgID,
		"skipSummary": true,
	})
	req = withProjectCookie(req, env.ProjectDir)
	w := httptest.NewRecorder()

	TTSGenerate(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	waitForTTSJob(t, segment)

	assert.Equal(t, segment, mockProvider.lastSynthText, "念的必须是这一小段，不是整篇结论")
	assert.False(t, mockSum.called)
}
