// Package chatcontent 收拢「消息正文」的纯函数：内容块解析、纯文本提取、
// 思考块瘦身，以及会话索引里那一行预览。
//
// 它们既被运行期用到（service 写消息时算预览、瘦身思考块），也被启动期的
// 数据库迁移用到（internal/db 把老消息转成现在的形状），所以住在两者都能
// 引用的独立包里——实现只有一份，迁移与运行期不会算出两种结果。
package chatcontent

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"clawbench/internal/grouprouting"
	"clawbench/internal/model"
	"clawbench/internal/summarize"
)

// 消息正文 JSON 的键名与块类型。
const (
	// BlocksKey is the JSON key holding the content-block array.
	BlocksKey = "blocks"
	// ContentKey is the JSON key for the "content" field (ACP wrappers).
	ContentKey = "content"
	// TypeKey is the JSON key for a block's type.
	TypeKey = "type"
	// TextKey is the JSON key for a block's text.
	TextKey = "text"
	// ThinkingType is the content block type for thinking (reasoning) text.
	ThinkingType = "thinking"
)

// PreviewMaxRunes caps the one-line preview shown by the conversation index.
//
// Deliberately shorter than model.ResponsePreviewMaxRunes: the index row is a
// one-line scannable preview and the frontend truncates to 100 code points for
// display anyway — this just bounds what crosses the wire.
const PreviewMaxRunes = 200

// ParseBlocks unmarshals message content into its ContentBlock array.
func ParseBlocks(content string) ([]model.ContentBlock, error) {
	var parsed struct {
		Blocks []model.ContentBlock `json:"blocks"`
	}
	if err := json.Unmarshal([]byte(content), &parsed); err != nil {
		return nil, err
	}
	return parsed.Blocks, nil
}

// TruncateRunes caps text at maxRunes, appending an ellipsis when anything was
// cut. Operates on runes so multi-byte characters are never split.
func TruncateRunes(text string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(text) <= maxRunes {
		return text
	}
	return string([]rune(text)[:maxRunes]) + "…"
}

// Preview derives the one-line preview shown by the conversation index (the
// left rail / drawer) from a message's content.
//
// The preview is the assistant's conclusion, capped at PreviewMaxRunes. Group
// sessions apply the same protocol policy as the chat renderer, so a private
// mention never leaks into the index.
func Preview(content string, isGroup bool) string {
	if content == "" {
		return ""
	}
	if blocks, err := ParseBlocks(content); err == nil && len(blocks) > 0 {
		return TruncateRunes(ApplyProtocolPolicy(isGroup, summarize.ExtractLastAnswerFromBlocks(blocks)), PreviewMaxRunes)
	}
	// Plain-text assistant content (no block JSON) — use it as-is.
	return TruncateRunes(ExtractPlainText(content), PreviewMaxRunes)
}

// ApplyProtocolPolicy strips protocol tags according to the session kind. This
// is the single place the policy lives; every extractor routes through it.
func ApplyProtocolPolicy(isGroup bool, text string) string {
	if isGroup {
		return grouprouting.StripProtocolTags(text)
	}
	// Single chat: strip ONLY the auto-cruise completion signal. A single chat is
	// not parsed for mention tags (doing so re-opened regression 58879, where a
	// reply DISCUSSING the syntax was truncated), but the self-closing,
	// content-free <clawbench-goal-satisfied/> is emitted by single-chat cruise
	// and must not reach the summary / preview / TTS / RAG text. The frontend
	// strips it for the bubble; this is the backend boundary for every text that
	// leaves the device.
	return grouprouting.StripGoalSatisfied(text)
}

// ThinkingText is the thinking text extracted from one block of a message.
type ThinkingText struct {
	ThinkID string
	Text    string
}

// SlimThinking parses content JSON, extracts thinking block text into
// ThinkingText entries, and rewrites the content with slim thinking blocks
// ({type:"thinking", think_id, done} — text removed).
//
// think_id handling:
//   - Block without think_id: a fresh ID is generated and the text extracted.
//   - Block with think_id (already slimmed, or pre-assigned by the periodic
//     flush in the session executor): the ID is reused and any text still
//     present is extracted so the final text (after MergeConsecutiveThinkingBlocks
//     concatenation) overwrites the periodic-flush rows.
//
// Thinking blocks without text are slimmed too (think_id assigned, no record);
// if nothing changed, returns content unchanged with empty records.
func SlimThinking(content string) (string, []ThinkingText, error) {
	var wrapper map[string]any
	if err := json.Unmarshal([]byte(content), &wrapper); err != nil {
		return content, nil, err
	}
	blocksRaw, ok := wrapper[BlocksKey].([]any)
	if !ok {
		return content, nil, nil
	}
	var records []ThinkingText
	changed := false
	for i := range blocksRaw {
		block, ok := blocksRaw[i].(map[string]any)
		if !ok || block[TypeKey] != ThinkingType {
			continue
		}
		text, _ := block["text"].(string)
		thinkID, hasID := block["think_id"].(string)
		if !hasID || thinkID == "" {
			thinkID = model.GenerateThinkingID()
			block["think_id"] = thinkID
			changed = true
		}
		delete(block, "text")
		// Extract text whenever present — even for a pre-existing think_id — so
		// the final (possibly merged) text overwrites periodic-flush rows.
		if text != "" {
			records = append(records, ThinkingText{ThinkID: thinkID, Text: text})
			changed = true
		}
		// A slim marker must never claim to be in-progress. The frontend renders
		// `{think_id, done:false}` with no text as a perpetual spinner ("输出中")
		// that never emits anything — the text was just moved to chat_thinking,
		// so nothing will ever arrive to finish it. Every caller of this function
		// is a terminal path (Finalize, orphan cleanup, the forced shutdown
		// flush, and the steer split's "before" half), where no thinking block
		// can still be running, so the flag is both safe and truthful here.
		// Leaving it false is what produced ~181k stale `done:false` markers in
		// production, each of which rendered as a headless spinner once the
		// frontend adopted the DB row on a session switch.
		if done, _ := block["done"].(bool); !done {
			block["done"] = true
			changed = true
		}
		// The in_progress flag is a STREAMING-ROW-only signal (see
		// ContentBlock.InProgress): it tells the frontend "this block still has
		// deltas coming, lazy-load the prefix instead of showing a finished
		// chip". On a terminal path the block is over by definition, so the flag
		// must be cleared — leaving it set would make a finalized reply look
		// like it is still streaming.
		if inProgress, _ := block["in_progress"].(bool); inProgress {
			delete(block, "in_progress")
			changed = true
		}
	}
	if !changed {
		return content, nil, nil
	}
	slim, err := json.Marshal(wrapper)
	if err != nil {
		return content, nil, err
	}
	return string(slim), records, nil
}

// ExtractPlainText extracts plain text from message content, handling every
// storage format the system has produced. Content is stored in several shapes
// depending on the source (normal chat vs ACP session sync/replay) and on
// historical bugs that embedded raw JSON into text fields, so this function
// must not assume a single format.
//
// Recognized shapes:
//   - Plain text (e.g. "hello world") → returned unchanged.
//   - Block-format JSON ({"blocks":[{"type":"text","text":"..."}]}) → text of
//     all text blocks joined with "\n\n". The frontend extractPlainText joins
//     with a space for single-line previews — both valid for their contexts.
//   - Nested dirty data: a text block whose text field is itself a JSON string
//     (e.g. an ACP notification JSON or a content array serialized into text).
//     Recursively unwraps until real text is found.
//   - Bare content-array JSON ([{"type":"text","text":"..."}]).
//   - ACP notification wrapper ({"content":{"text":"hi","type":"text"},...,
//     "sessionUpdate":"user_message_chunk"}).
//
// Returns the original content unchanged for plain text or unrecognized JSON;
// returns "" for recognized wrappers (blocks/array/ACP notification) that
// carry no extractable text, so callers can distinguish "no content" from
// "not a wrapper" — matching the frontend extractPlainText semantics.
func ExtractPlainText(content string) string {
	if content == "" {
		return content
	}
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return content
	}
	// Fast path: not JSON at all → plain text.
	if !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
		return content
	}

	var raw any
	if json.Unmarshal([]byte(trimmed), &raw) != nil {
		return content
	}
	text := extractTextFromValue(raw, 0)
	if strings.TrimSpace(text) != "" {
		return text
	}
	if isKnownContentWrapper(raw) {
		return ""
	}
	return content
}

// isKnownContentWrapper reports whether the decoded JSON is a content wrapper
// owned by this system: a blocks array, a bare content array, an ACP
// notification, or a standalone content block.
func isKnownContentWrapper(v any) bool {
	switch val := v.(type) {
	case []any:
		return true
	case map[string]any:
		_, hasBlocks := val[BlocksKey]
		_, hasSessionUpdate := val["sessionUpdate"]
		_, hasText := val[TextKey]
		return hasBlocks || hasSessionUpdate || hasText
	default:
		return false
	}
}

// maxUnwrapDepth caps recursive unwrapping of nested JSON serializations.
// Real dirty data is ≤2–3 levels deep; the cap degrades pathologically nested
// JSON gracefully instead of recursing unboundedly.
const maxUnwrapDepth = 8

// extractTextFromValue recursively walks decoded JSON and pulls out the first
// meaningful text it can find, unwrapping known wrapper shapes:
//
//   - a JSON object with a "blocks" array (block-format content);
//   - a JSON object with "content" + "sessionUpdate" (an ACP notification that
//     was accidentally stored as text — historical dirty data);
//   - a JSON object with a "text" key (content-block text, possibly itself a
//     nested JSON string);
//   - a JSON array whose elements are text blocks / strings.
//
// This mirrors the block semantics of the rest of the system: only "text"
// content is meaningful for user-facing plain text; thinking/tool_use blocks
// are skipped.
//
//nolint:gocognit,gocyclo // recursive JSON unwrap enumerates wrapper shapes by design
func extractTextFromValue(v any, depth int) string {
	if depth > maxUnwrapDepth {
		return ""
	}
	switch val := v.(type) {
	case string:
		// A string may itself be an embedded JSON serialization (historical
		// dirty data). Unwrap it (propagating depth so the cap actually caps);
		// otherwise return as-is.
		trimmed := strings.TrimSpace(val)
		if trimmed != "" && (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) {
			var inner any
			if json.Unmarshal([]byte(trimmed), &inner) == nil {
				if nested := extractTextFromValue(inner, depth+1); strings.TrimSpace(nested) != "" {
					return nested
				}
			}
		}
		return val
	case map[string]any:
		// 1. {"blocks":[...]} — standard block content.
		if blocks, ok := val[BlocksKey]; ok {
			if arr, isArr := blocks.([]any); isArr {
				return joinExtractedTexts(extractTextsFromArray(arr, depth))
			}
		}
		// 2. ACP notification wrapper: {"content":{"text":"hi","type":"text"},...}.
		//    Historical bug stored the whole ACP notification JSON as text.
		if _, isAcp := val["sessionUpdate"]; isAcp {
			if contentVal, ok := val[ContentKey]; ok {
				if s := extractTextFromValue(contentVal, depth+1); s != "" {
					return s
				}
			}
		}
		// 3. {"text":"..."} — a content block serialized by itself, or a text
		//    field inside a wrapper that wasn't matched above.
		if textVal, ok := val[TextKey]; ok {
			if s := extractTextFromValue(textVal, depth+1); s != "" {
				return s
			}
		}
		// 4. {"type":"text","text":"..."} maps already handled by #3; other
		//    object shapes (e.g. metadata) yield nothing.
		return ""
	case []any:
		return joinExtractedTexts(extractTextsFromArray(val, depth))
	default:
		return ""
	}
}

// extractTextsFromArray extracts text from each element of a JSON array,
// honoring the same "text only" semantics as block rendering. Each element may
// be a content block ({"type":"text","text":"..."}), a plain string, or a
// nested wrapper.
func extractTextsFromArray(arr []any, depth int) []string {
	var texts []string
	for _, el := range arr {
		switch elem := el.(type) {
		case map[string]any:
			typ, _ := elem[TypeKey].(string)
			if typ != "" && typ != "text" {
				// thinking/tool_use/warning blocks don't carry user text.
				continue
			}
			if s := extractTextFromValue(elem, depth+1); s != "" {
				texts = append(texts, s)
			}
		case string:
			if s := extractTextFromValue(elem, depth+1); s != "" {
				texts = append(texts, s)
			}
		default:
			if s := extractTextFromValue(el, depth+1); s != "" {
				texts = append(texts, s)
			}
		}
	}
	return texts
}

// joinExtractedTexts joins multiple extracted texts with the same separator the
// rest of the system uses for multi-block content.
func joinExtractedTexts(texts []string) string {
	return strings.Join(texts, "\n\n")
}
