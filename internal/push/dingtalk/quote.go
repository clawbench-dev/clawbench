package dingtalk

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"clawbench/internal/push/common"
)

// Reading a quoted message ("回复某条消息"), aligned with the official Qoder
// DingTalk channel (im/channel.mjs: parseQuote / quotedCardContent).
//
// DingTalk puts the reply payload on the callback's text object, which the Go
// SDK's BotCallbackDataModel does not declare:
//
//	{"text":{"content":"这个再改一下","isReplyMsg":true,
//	        "repliedMsg":{"senderId":"…","msgType":"interactiveCard",
//	                      "content":{…} /* sometimes a JSON string */}}}
//
// The quoted body is therefore read from the raw frame (see onChatBotFrame) and
// rendered into the prompt as context that is explicitly NOT instructions:
//
//	[引用消息，仅作上下文]
//	<quoted body>
//	引用附件：3, 4（按本条消息附件顺序编号）
//
//	[用户消息]
//	<what the user typed>
//
// A message carrying a quote never runs a slash command — the command would
// belong to the quoted text, not to the user (Qoder's commandEligible rule).

// inboundTextModel is the callback's "text" object, extended with the reply
// fields the SDK drops. IsReplyMsg is a *bool so an absent flag stays
// distinguishable from an explicit false.
type inboundTextModel struct {
	Content    string          `json:"content"`
	IsReplyMsg *bool           `json:"isReplyMsg"`
	RepliedMsg json.RawMessage `json:"repliedMsg"`
}

// inboundQuote is the readable context a reply message carries with it.
type inboundQuote struct {
	// text is the quoted body: card text, quoted text, or the localized marker
	// for a quote whose body is not reachable. Empty when there is nothing to
	// show (a pure-attachment quote).
	text string
	// media are the attachments the quoted message carries, in its own order.
	// Their downloadCodes are ordinary bot download codes, so they go through
	// the same download path as this message's files.
	media []mediaRef
	// note is the 「引用附件：…」 line naming where the quoted attachments ended
	// up in the merged list. Filled by mergeQuoteMedia at receive time, because
	// the indices must match the list the user's attachments are numbered in.
	note string
}

// isReply reports whether the callback's text object carries a quote at all.
func (t *inboundTextModel) isReply() bool {
	if t == nil {
		return false
	}
	return (t.IsReplyMsg != nil && *t.IsReplyMsg) || jsonHasValue(t.RepliedMsg)
}

// jsonHasValue reports whether a raw JSON field carries an object worth reading.
func jsonHasValue(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	return trimmed != "" && trimmed != "null"
}

// repliedMessage is the quoted message as DingTalk sends it. msgType keeps the
// sender's capitalisation ("interactiveCard"), so it is matched lowercased.
type repliedMessage struct {
	MsgType string          `json:"msgType"`
	Content json.RawMessage `json:"content"`
}

// parseQuote renders the quoted message. It never fails the caller: an
// unreadable payload becomes the localized marker, so the text the user typed
// still reaches the session. (Qoder discards the whole message here; dropping a
// user's message because a *quoted* payload was unparseable is the worse
// trade — the attachment-loss case is already reported by the download path.)
func parseQuote(tm *inboundTextModel) *inboundQuote {
	if !tm.isReply() {
		return nil
	}
	q := &inboundQuote{}
	var replied repliedMessage
	if err := json.Unmarshal(tm.RepliedMsg, &replied); err != nil {
		q.text = common.T("PushQuoteUnavailable")
		return q
	}
	kind := strings.ToLower(strings.TrimSpace(replied.MsgType))
	content := decodeQuoteContent(replied.Content)
	switch kind {
	case "interactivecard":
		q.text = quotedCardText(content)
	case msgTypePicture, msgTypeFile:
		q.media = quotedMedia(kind, content)
	case strings.ToLower(msgTypeRichText):
		text, refs := quotedRichText(content)
		q.text, q.media = text, refs
	case "text", "":
		q.text = quotedPlainText(content)
	default:
		q.text = common.T("PushQuoteUnavailable")
	}
	return q
}

// decodeQuoteContent normalizes a quoted content payload: DingTalk sends either
// the object itself or that object as a JSON string.
func decodeQuoteContent(raw json.RawMessage) any {
	if !jsonHasValue(raw) {
		return nil
	}
	var direct any
	if err := json.Unmarshal(raw, &direct); err != nil {
		return nil
	}
	if s, ok := direct.(string); ok {
		var inner any
		if err := json.Unmarshal([]byte(s), &inner); err != nil {
			// A plain text quote arrives exactly like this: the content IS the text.
			return map[string]any{"text": s}
		}
		return inner
	}
	return direct
}

// quotedPlainText reads the body of a quoted text message.
func quotedPlainText(content any) string {
	switch v := content.(type) {
	case string:
		return strings.TrimSpace(v)
	case map[string]any:
		for _, key := range []string{"text", "content"} {
			if s, ok := v[key].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return common.T("PushQuoteUnavailable")
}

// quotedMedia returns the attachments of a quoted picture/file message. A
// quoted message whose file cannot be downloaded is reported by the normal
// download-failure path, so a missing code here is only a silent empty quote.
func quotedMedia(kind string, content any) []mediaRef {
	code, filename, ok := extractMedia(kind, content)
	if !ok {
		return nil
	}
	return []mediaRef{{code: code, filename: filename}}
}

// quotedRichText returns the text and pictures of a quoted richText message.
func quotedRichText(content any) (string, []mediaRef) {
	text, codes, ok := parseRichText(content)
	if !ok {
		return "", nil
	}
	refs := make([]mediaRef, 0, len(codes))
	for _, code := range codes {
		refs = append(refs, mediaRef{code: code, filename: "image.png"})
	}
	return text, refs
}

// quoteCardCaps bound the traversal of a quoted card's content tree. A card is
// external data with no fixed shape, so an unbounded walk is both a memory and
// a prompt-size hazard. Qoder uses the same three caps, and — like Qoder — a
// breach discards the whole tree rather than delivering a partial one.
const (
	quoteCardMaxNodes = 512
	quoteCardMaxDepth = 16
	quoteCardMaxBytes = 128 * 1024
)

// quoteCardPlaceholders are the stand-in texts DingTalk substitutes when a card
// has no readable body. Quoting one of those says nothing, so it must not
// become the card's "content".
var quoteCardPlaceholders = regexp.MustCompile(
	`(?i)^(?:\[交互卡片消息\]|\[interactivecard消息\]|\[interactive card message\])$`)

// quotedCardText turns a quoted AI/interactive card into readable text.
func quotedCardText(content any) string {
	preview := ""
	if m, ok := content.(map[string]any); ok {
		if s, ok := m["text"].(string); ok {
			preview = strings.TrimSpace(s)
		}
		if body := quotedCardNodes(m["cardContent"]); body != "" {
			return body
		}
	}
	if preview != "" && !quoteCardPlaceholders.MatchString(preview) {
		return preview
	}
	return common.T("PushQuoteCardUnavailable")
}

// cardNode is one pending entry of the quoted-card walk.
type cardNode struct {
	value any
	depth int
}

// quotedCardNodes walks a DingTalk card content tree (children plus TEXT leaves
// carrying `value`) and joins the leaf texts. It is iterative so a deeply
// nested card cannot overflow the stack.
func quotedCardNodes(root any) string {
	pending := []cardNode{{value: root}}
	var parts []string
	nodes, bytes := 0, 0
	for len(pending) > 0 {
		n := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		nodes++
		if nodes > quoteCardMaxNodes || n.depth > quoteCardMaxDepth {
			return ""
		}
		switch v := n.value.(type) {
		case map[string]any:
			if text, ok := v["value"].(string); ok && strings.EqualFold(stringOf(v["elementType"]), "TEXT") {
				bytes += len(text)
				if partsLen := len(parts); partsLen > 0 {
					bytes++ // the newline that will join them
				}
				if bytes > quoteCardMaxBytes {
					return ""
				}
				parts = append(parts, text)
			}
			if children, ok := v["children"].([]any); ok {
				if !pushChildren(&pending, children, n.depth, nodes) {
					return ""
				}
			}
		case []any:
			if !pushChildren(&pending, v, n.depth, nodes) {
				return ""
			}
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

// pushChildren queues a node's children in document order (the walk pops from
// the end, so they go on reversed). It reports false when the queue would
// exceed the node budget — an oversized tree is dropped, not truncated.
func pushChildren(pending *[]cardNode, children []any, depth, nodes int) bool {
	if len(children) > quoteCardMaxNodes-nodes-len(*pending) {
		return false
	}
	for i := len(children) - 1; i >= 0; i-- {
		*pending = append(*pending, cardNode{value: children[i], depth: depth + 1})
	}
	return true
}

// stringOf renders a JSON scalar for comparison without panicking on a card
// that puts a number or object where a type name should be.
func stringOf(v any) string {
	s, _ := v.(string)
	return s
}

// mergeQuoteMedia appends the quoted message's attachments to this message's
// own list, deduplicated by download code, and returns the list together with
// the 1-based indices the quoted items ended up at. Those indices are what the
// user sees referenced, so they must be the merged positions.
func mergeQuoteMedia(base []mediaRef, quoted []mediaRef) ([]mediaRef, string) {
	if len(quoted) == 0 {
		return base, ""
	}
	seen := make(map[string]bool, len(base)+len(quoted))
	for _, ref := range base {
		seen[ref.code] = true
	}
	merged := base
	var indices []string
	for _, ref := range quoted {
		if !seen[ref.code] {
			seen[ref.code] = true
			merged = append(merged, ref)
		}
		idx := 0
		for i, existing := range merged {
			if existing.code == ref.code {
				idx = i + 1
				break
			}
		}
		if idx == 0 {
			continue
		}
		label := strconv.Itoa(idx)
		if !containsString(indices, label) {
			indices = append(indices, label)
		}
	}
	if len(indices) == 0 {
		return merged, ""
	}
	return merged, common.T("PushQuoteAttachments",
		map[string]any{common.TemplateIndices: strings.Join(indices, ", ")})
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// wrapQuoteEnvelope composes the prompt text: the quoted context first, then
// what the user actually typed. The two blocks are labelled so the model cannot
// mistake the quoted text for an instruction from the current speaker.
func wrapQuoteEnvelope(message, quoteText, attachmentNote string) string {
	context := strings.TrimSpace(quoteText)
	if attachmentNote != "" {
		if context != "" {
			context += "\n"
		}
		context += attachmentNote
	}
	if context == "" {
		return message
	}
	blocks := []string{common.T("PushQuoteEnvelope", map[string]any{common.TemplateContent: context})}
	if strings.TrimSpace(message) != "" {
		blocks = append(blocks, common.T("PushQuoteUserMessageTag")+"\n"+message)
	}
	return strings.Join(blocks, "\n\n")
}
