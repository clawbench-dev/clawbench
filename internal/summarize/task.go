package summarize

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"clawbench/internal/model"
)

// blockTypeText is the ContentBlock type identifier for text blocks.
const blockTypeText = "text"

// blockTypeCard is a card block. Its Text is the readable fallback stored with
// the card, so previews, TTS and push treat it as prose: a reply that is only
// "task created" plus a card must not produce an empty preview.
const blockTypeCard = "card"

// blockTypeThinking is the ContentBlock type identifier for extended-thinking
// (reasoning) blocks returned by the Anthropic Messages API.
const blockTypeThinking = "thinking"

// taskSummarizePrompt is the system prompt for task execution summarization.
// It preserves Markdown formatting and condenses the output to ~30% length.
const taskSummarizePrompt = `你是一个精简总结助手。请对以下 AI 助手的输出进行精简总结，要求：
1. 保留 Markdown 格式（标题、列表、代码块、加粗等）
2. 保留关键代码片段（但删减冗余的重复代码）
3. 保留核心结论和操作结果
4. 删减详细的推理过程、中间步骤、冗长的解释
5. 保留重要的错误信息和警告
6. 目标长度不超过原文的 30%
7. 使用与原文相同的语言输出`

// TaskSummarizer generates Markdown-preserving summaries for task executions.
// Unlike the TTS summarization pipeline (summarizePipeline), it does NOT strip markdown
// from input or output — the summary retains formatting for readability.
type TaskSummarizer struct {
	// When using an API backend (OpenAI/Anthropic) via pipeline:
	pipeline *summarizePipeline
}

// NewTaskSummarizerFromPipeline creates a TaskSummarizer that delegates to a
// pre-configured summarizePipeline (with PreserveMarkdown=true and task-specific prompt).
func NewTaskSummarizerFromPipeline(p summarizePipeline) *TaskSummarizer {
	return &TaskSummarizer{
		pipeline: &p,
	}
}

// Summarize generates a Markdown-preserving summary of the text.
// Short text (< ShortTextThreshold) returns an empty string, indicating no
// summarization is needed — the caller should display the original content.
// The language parameter is currently unused; the prompt instructs the AI
// to match the source language.
func (t *TaskSummarizer) Summarize(ctx context.Context, text string, language string) (string, error) {
	// Short text bypass
	if utf8.RuneCountInString(text) < ShortTextThreshold {
		return "", nil
	}

	// Delegate to pipeline
	if t.pipeline != nil {
		return t.pipeline.Summarize(ctx, text, language)
	}

	return "", fmt.Errorf("task summarizer has no pipeline configured")
}

// ExtractTextFromBlocks extracts plain text from ContentBlock array.
// Only text-type blocks are included; tool_use, thinking, etc. are skipped.
// Text blocks are joined with double newlines.
func ExtractTextFromBlocks(blocks []model.ContentBlock) string {
	var buf strings.Builder
	for _, b := range blocks {
		if b.Type == blockTypeText && b.Text != "" {
			if buf.Len() > 0 {
				buf.WriteString("\n\n")
			}
			buf.WriteString(b.Text)
		}
	}
	return buf.String()
}

// ExtractLastAnswerFromBlocks extracts text from blocks after the last tool_use block.
// This captures the AI's final answer rather than intermediate reasoning or tool-call commentary.
// If no text exists after the last tool_use, falls back to the LAST non-blank text
// block: the final prose before a terminal tool call (e.g. AskUserQuestion) is the
// answer. It is NOT the longest block — an earlier stretch of intermediate
// reasoning is often far longer, and picking it made the summary show that
// reasoning instead of the conclusion (message 65835: 16135-char thinking beat
// the 2637-char answer).
// Returns empty string if no suitable text is found.
//
// This is a PURE text extractor: it does NOT strip group-chat protocol tags.
// Stripping is a session-level policy (only group timelines carry the tags, and
// only their readers must not see a private note), so it lives at the caller
// boundary — see service.AssistantConclusion. Stripping here unconditionally
// truncated ordinary single-chat replies that merely DISCUSS the tag syntax
// (an unclosed literal `<clawbench-mention` in prose dropped the whole tail).
func ExtractLastAnswerFromBlocks(blocks []model.ContentBlock) string {
	lastToolIdx := -1
	for i, b := range blocks {
		if b.Type == "tool_use" {
			lastToolIdx = i
		}
	}
	// Find first text block after the last tool_use (only if tool_use exists).
	// Whitespace-only blocks are skipped: a lone " " between two tool calls is
	// not an answer, and returning it would produce a blank summary.
	if lastToolIdx >= 0 {
		for i := lastToolIdx + 1; i < len(blocks); i++ {
			if text := answerText(blocks[i]); text != "" {
				return text
			}
		}
		// No text after last tool_use — the AI answered and then called a
		// terminal tool (e.g. AskUserQuestion) with nothing trailing. The
		// answer is the LAST text block BEFORE that tool, not the longest one:
		// long intermediate reasoning routinely dwarfs the conclusion.
		for i := lastToolIdx - 1; i >= 0; i-- {
			if text := answerText(blocks[i]); text != "" {
				return text
			}
		}
		return ""
	}
	// No tool_use at all: the reply is prose from start to finish. Keep the
	// longest text block (a short intro followed by the real answer is the
	// common shape; the last block may be a one-line sign-off).
	var bestText string
	for _, b := range blocks {
		if text := answerText(b); text != "" && utf8.RuneCountInString(text) > utf8.RuneCountInString(bestText) {
			bestText = text
		}
	}
	return bestText
}

// answerText returns the readable text of a block, or "" for blocks that are
// not part of the answer (thinking, tool calls, warnings).
func answerText(b model.ContentBlock) string {
	if b.Type == blockTypeText || b.Type == blockTypeCard {
		return strings.TrimSpace(b.Text)
	}
	return ""
}
