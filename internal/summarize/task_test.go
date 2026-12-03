package summarize

import (
	"context"
	"strings"
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
)

// --- TaskSummarizer short text ---

func TestTaskSummarizer_ShortText(t *testing.T) {
	// Short text should return empty string (no summarization needed)
	passFn := func(ctx context.Context, text, systemPrompt string, pass int) (string, error) {
		return "should not be called", nil
	}

	pipeline := NewPipelineWithOpts(passFn, taskSummarizePrompt, SummarizeOption{PreserveMarkdown: true})
	s := NewTaskSummarizerFromPipeline(pipeline)

	result, err := s.Summarize(context.Background(), "短文本", "")
	assert.NoError(t, err)
	assert.Equal(t, "", result) // empty = no summarization needed
}

// --- TaskSummarizer via pipeline (API backend) ---

func TestTaskSummarizer_ViaPipeline(t *testing.T) {
	// Create a pipeline with PreserveMarkdown=true and task prompt
	var capturedPrompt string
	passFn := func(ctx context.Context, text, systemPrompt string, pass int) (string, error) {
		capturedPrompt = systemPrompt
		return "## 保留格式的总结", nil
	}

	pipeline := NewPipelineWithOpts(passFn, taskSummarizePrompt, SummarizeOption{PreserveMarkdown: true})
	s := NewTaskSummarizerFromPipeline(pipeline)

	longText := strings.Repeat("这是一段较长的AI回复内容。", 30)
	result, err := s.Summarize(context.Background(), longText, "")

	assert.NoError(t, err)
	assert.Contains(t, result, "保留格式")
	assert.Contains(t, capturedPrompt, "精简总结")
}

func TestTaskSummarizer_ViaPipeline_ShortText(t *testing.T) {
	passFn := func(ctx context.Context, text, systemPrompt string, pass int) (string, error) {
		return "should not be called", nil
	}

	pipeline := NewPipelineWithOpts(passFn, taskSummarizePrompt, SummarizeOption{PreserveMarkdown: true})
	s := NewTaskSummarizerFromPipeline(pipeline)

	result, err := s.Summarize(context.Background(), "短文本", "")
	assert.NoError(t, err)
	// TaskSummarizer returns empty string for short text (meaning "no summarization needed")
	assert.Equal(t, "", result)
}

func TestTaskSummarizer_NoPipeline(t *testing.T) {
	s := &TaskSummarizer{}

	longText := strings.Repeat("这是一段较长的AI回复内容。", 30)
	_, err := s.Summarize(context.Background(), longText, "")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "no pipeline configured")
}

// --- ExtractTextFromBlocks ---

func TestExtractTextFromBlocks_TextOnly(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "text", Text: "Hello world"},
		{Type: "text", Text: "Second paragraph"},
	}
	result := ExtractTextFromBlocks(blocks)
	assert.Equal(t, "Hello world\n\nSecond paragraph", result)
}

func TestExtractTextFromBlocks_SkipsNonText(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "text", Text: "Important content"},
		{Type: "thinking", Text: "internal reasoning"},
		{Type: "tool_use", Name: "Bash", ID: "1"},
		{Type: "warning", Text: "some warning"},
		{Type: "error", Text: "some error"},
		{Type: "text", Text: "More content"},
	}
	result := ExtractTextFromBlocks(blocks)
	assert.Equal(t, "Important content\n\nMore content", result)
}

func TestExtractTextFromBlocks_Empty(t *testing.T) {
	blocks := []model.ContentBlock{}
	result := ExtractTextFromBlocks(blocks)
	assert.Equal(t, "", result)
}

func TestExtractTextFromBlocks_NoTextBlocks(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "tool_use", Name: "Read", ID: "1"},
		{Type: "thinking", Text: "hmm"},
	}
	result := ExtractTextFromBlocks(blocks)
	assert.Equal(t, "", result)
}

func TestExtractTextFromBlocks_EmptyTextSkipped(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "text", Text: "Content"},
		{Type: "text", Text: ""}, // empty text should be skipped
		{Type: "text", Text: "More"},
	}
	result := ExtractTextFromBlocks(blocks)
	assert.Equal(t, "Content\n\nMore", result)
}

// --- ExtractLastAnswerFromBlocks ---

func TestExtractLastAnswerFromBlocks_TextAfterToolUse(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "text", Text: "Let me check."},
		{Type: "tool_use", Name: "Bash", ID: "1"},
		{Type: "text", Text: "Here is the answer."},
	}
	result := ExtractLastAnswerFromBlocks(blocks)
	assert.Equal(t, "Here is the answer.", result)
}

func TestExtractLastAnswerFromBlocks_MultipleToolUse(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "text", Text: "Searching..."},
		{Type: "tool_use", Name: "Grep", ID: "1"},
		{Type: "text", Text: "Still looking..."},
		{Type: "tool_use", Name: "Read", ID: "2"},
		{Type: "text", Text: "Final answer here."},
	}
	result := ExtractLastAnswerFromBlocks(blocks)
	assert.Equal(t, "Final answer here.", result)
}

func TestExtractLastAnswerFromBlocks_NoToolUse(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "text", Text: "Short intro."},
		{Type: "text", Text: "This is a much longer and more substantive answer that contains the actual content."},
	}
	result := ExtractLastAnswerFromBlocks(blocks)
	assert.Equal(t, "This is a much longer and more substantive answer that contains the actual content.", result) // falls back to longest text block
}

func TestExtractLastAnswerFromBlocks_NoTextAfterToolUse(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "text", Text: "Let me check."},
		{Type: "tool_use", Name: "Bash", ID: "1"},
	}
	result := ExtractLastAnswerFromBlocks(blocks)
	assert.Equal(t, "Let me check.", result) // falls back to longest (only) text block
}

func TestExtractLastAnswerFromBlocks_OnlyToolUse(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "tool_use", Name: "Bash", ID: "1"},
		{Type: "tool_use", Name: "Read", ID: "2"},
	}
	result := ExtractLastAnswerFromBlocks(blocks)
	assert.Equal(t, "", result)
}

func TestExtractLastAnswerFromBlocks_Empty(t *testing.T) {
	result := ExtractLastAnswerFromBlocks([]model.ContentBlock{})
	assert.Equal(t, "", result)
}

func TestExtractLastAnswerFromBlocks_SkipsThinking(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "tool_use", Name: "Bash", ID: "1"},
		{Type: "thinking", Text: "Let me think..."},
		{Type: "text", Text: "The result is 42."},
	}
	result := ExtractLastAnswerFromBlocks(blocks)
	assert.Equal(t, "The result is 42.", result)
}

// Simulates the message 11578 pattern: intro → many tool_use/text pairs →
// substantive answer → final AskUserQuestion with no trailing text.
func TestExtractLastAnswerFromBlocks_LongAnswerBeforeTerminalToolUse(t *testing.T) {
	longAnswer := "Now I have the complete picture. Here is the full analysis of the terminal reconnection bug. When the user switches away from the terminal view and comes back, the current directory path gets output again on top of what was already there. This is caused by the PTY sending a fresh prompt on reconnect."
	blocks := []model.ContentBlock{
		{Type: "text", Text: "我来查看一下终端重连逻辑，以理解这个问题。"},
		{Type: "tool_use", Name: "Grep", ID: "1"},
		{Type: "tool_use", Name: "Read", ID: "2"},
		{Type: "text", Text: "Now let me check the handler."},
		{Type: "tool_use", Name: "Read", ID: "3"},
		{Type: "text", Text: longAnswer},
		{Type: "tool_use", Name: "AskUserQuestion", ID: "4"},
	}
	result := ExtractLastAnswerFromBlocks(blocks)
	assert.Equal(t, longAnswer, result) // the text right before the terminal tool, not the intro
}

// Regression for message 65835: the turn ended with a substantive conclusion
// followed by AskUserQuestion. An EARLIER text block (16k chars of English
// intermediate reasoning) was longer than the conclusion (2.6k chars), so the
// old "longest text block" fallback persisted the reasoning as the reading
// summary and the user saw the wrong text. The answer is the LAST text before
// the terminal tool, regardless of length.
func TestExtractLastAnswerFromBlocks_PrefersLastTextOverLongerReasoning(t *testing.T) {
	reasoning := strings.Repeat("The key insight: the proxy passes reasoning through. ", 200)
	conclusion := "排查完成，结论比「代理转错了」更具体：问题出在 CodeBuddy CLI 的自定义模型通道。"
	blocks := []model.ContentBlock{
		{Type: "text", Text: reasoning},
		{Type: "tool_use", Name: "Bash", ID: "1"},
		{Type: "text", Text: conclusion},
		{Type: "tool_use", Name: "AskUserQuestion", ID: "2"},
	}
	assert.Equal(t, conclusion, ExtractLastAnswerFromBlocks(blocks))
}

// A whitespace-only text block between tool calls is not an answer: returning
// it would persist a blank summary and hide the real conclusion before it.
func TestExtractLastAnswerFromBlocks_IgnoresWhitespaceOnlyText(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "text", Text: "The real answer."},
		{Type: "tool_use", Name: "Bash", ID: "1"},
		{Type: "text", Text: " "},
		{Type: "tool_use", Name: "AskUserQuestion", ID: "2"},
	}
	assert.Equal(t, "The real answer.", ExtractLastAnswerFromBlocks(blocks))
}

// ExtractLastAnswerFromBlocks is a PURE text extractor: it must NOT strip
// group-chat protocol tags. Stripping is a session-level policy applied by
// service.AssistantConclusion (only group timelines carry tags). Stripping
// here truncated ordinary single-chat replies that merely DISCUSS the tag
// syntax — an unclosed literal `<clawbench-mention` in prose dropped the whole
// tail of the summary (regression: message 58879).
func TestExtractLastAnswerFromBlocks_PreservesProtocolTags(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "text", Text: "公开表态 <clawbench-mention targets=\"A\" private>只有A能看到的秘密</clawbench-mention> 结束"},
	}
	got := ExtractLastAnswerFromBlocks(blocks)
	// The extractor keeps the text verbatim; the caller gates the stripping.
	assert.Contains(t, got, "公开表态")
	assert.Contains(t, got, "结束")
	assert.Contains(t, got, "<clawbench-mention")
}

// A single-chat reply that merely MENTIONS the tag syntax in prose (an unclosed
// literal tag) must survive extraction intact — the exact 58879 regression.
func TestExtractLastAnswerFromBlocks_UnclosedLiteralTagSurvives(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "text", Text: "用户的消息里写 `<clawbench-mention private>` 不会被落库。后面的内容必须保留。"},
	}
	got := ExtractLastAnswerFromBlocks(blocks)
	assert.Contains(t, got, "后面的内容必须保留")
	assert.Contains(t, got, "不会被落库")
}

func TestExtractLastAnswerFromBlocks_CardTextCounts(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "tool_use", Name: "Bash", ID: "t1"},
		{Type: "card", Name: "scheduled-task", Text: "已创建定时任务 #42"},
	}
	if got := ExtractLastAnswerFromBlocks(blocks); got != "已创建定时任务 #42" {
		t.Fatalf("got %q, want the card's fallback text", got)
	}
}

func TestExtractLastAnswerFromBlocks_CardOnlyReply(t *testing.T) {
	blocks := []model.ContentBlock{
		{Type: "card", Name: "scheduled-task", Text: "已创建定时任务 #42"},
	}
	if got := ExtractLastAnswerFromBlocks(blocks); got != "已创建定时任务 #42" {
		t.Fatalf("got %q, want the card's fallback text", got)
	}
}
