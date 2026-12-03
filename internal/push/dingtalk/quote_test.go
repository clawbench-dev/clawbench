package dingtalk

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/push/common"
)

// decodeText parses a callback's "text" object the way the raw frame handler does.
func decodeText(t *testing.T, raw string) *inboundTextModel {
	t.Helper()
	var wrapped struct {
		Text inboundTextModel `json:"text"`
	}
	if err := json.Unmarshal([]byte(raw), &wrapped); err != nil {
		t.Fatalf("decode text: %v", err)
	}
	return &wrapped.Text
}

func TestParseQuoteReadsQuotedText(t *testing.T) {
	cases := []struct {
		name string
		text string
		want string
	}{
		{
			name: "object content",
			text: `{"text":{"content":"再看这个","isReplyMsg":true,
				"repliedMsg":{"msgType":"text","content":{"text":"原文在这里"}}}}`,
			want: "原文在这里",
		},
		{
			// DingTalk also sends the quoted content as an escaped JSON string.
			name: "stringified content",
			text: `{"text":{"content":"继续","isReplyMsg":true,
				"repliedMsg":{"msgType":"text","content":"{\"text\":\"被转义的原文\"}"}}}`,
			want: "被转义的原文",
		},
		{
			// A plain (non-JSON) string IS the text.
			name: "bare string content",
			text: `{"text":{"content":"继续","isReplyMsg":true,
				"repliedMsg":{"msgType":"text","content":"就一句话"}}}`,
			want: "就一句话",
		},
		{
			name: "unparseable payload degrades to the marker",
			text: `{"text":{"content":"继续","isReplyMsg":true,"repliedMsg":"不是对象"}}`,
			want: common.T("PushQuoteUnavailable"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q := parseQuote(decodeText(t, tc.text))
			if q == nil {
				t.Fatal("a reply must be recognised as a quote")
			}
			if q.text != tc.want {
				t.Errorf("quote text = %q, want %q", q.text, tc.want)
			}
		})
	}
}

func TestParseQuoteReadsCardBody(t *testing.T) {
	cases := []struct {
		name string
		// cardContent is the quoted card's content object body.
		body string
		want string
	}{
		{
			name: "text nodes joined in document order",
			body: `"content":{"text":"[交互卡片消息]","cardContent":{"elementType":"CONTAINER","children":[
				{"elementType":"TEXT","value":"第一段"},
				{"elementType":"CONTAINER","children":[{"elementType":"TEXT","value":"第二段"}]}]}}`,
			want: "第一段\n第二段",
		},
		{
			// The placeholder DingTalk puts in `text` says nothing, so an
			// unreachable tree must fall through to the unavailable marker.
			name: "placeholder preview with no tree",
			body: `"content":{"text":"[交互卡片消息]"}`,
			want: common.T("PushQuoteCardUnavailable"),
		},
		{
			name: "real preview when the tree is empty",
			body: `"content":{"text":"这是一段真实摘要","cardContent":{}}`,
			want: "这是一段真实摘要",
		},
		{
			name: "card is media-free",
			body: `"content":{"cardContent":{"elementType":"TEXT","value":"只有正文"}}`,
			want: "只有正文",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q := parseQuote(decodeText(t,
				`{"text":{"content":"按这个改","isReplyMsg":true,`+`"repliedMsg":{"msgType":"interactiveCard",`+tc.body+`}}}`))
			if q == nil {
				t.Fatal("quote not parsed")
			}
			if q.text != tc.want {
				t.Errorf("card text = %q, want %q", q.text, tc.want)
			}
			if len(q.media) != 0 {
				t.Errorf("a quoted card carries no download codes, got %v", q.media)
			}
		})
	}
}

// A quoted card tree is external data: an oversized or over-deep one is dropped
// whole rather than delivered partially, so a hostile payload cannot make the
// bot spend unbounded memory or stuff an unbounded string into the prompt.
func TestQuotedCardNodesRespectCaps(t *testing.T) {
	wide := make([]any, 0, quoteCardMaxNodes+8)
	for i := 0; i < quoteCardMaxNodes+8; i++ {
		wide = append(wide, map[string]any{"elementType": "TEXT", "value": "x"})
	}
	if got := quotedCardNodes(wide); got != "" {
		t.Errorf("an oversized tree must be dropped, got %d runes", len(got))
	}

	deep := any(map[string]any{"elementType": "TEXT", "value": "叶子"})
	for i := 0; i < quoteCardMaxDepth+2; i++ {
		deep = map[string]any{"elementType": "CONTAINER", "children": []any{deep}}
	}
	if got := quotedCardNodes(deep); got != "" {
		t.Errorf("an over-deep tree must be dropped, got %q", got)
	}

	within := make([]any, 0, 8)
	for i := 0; i < 8; i++ {
		within = append(within, map[string]any{"elementType": "TEXT", "value": "行"})
	}
	if got := quotedCardNodes(within); !strings.Contains(got, "行") {
		t.Errorf("a normal tree must yield its text, got %q", got)
	}
}

func TestParseQuoteIgnoresNonReplyMessages(t *testing.T) {
	if q := parseQuote(decodeText(t, `{"text":{"content":"普通消息"}}`)); q != nil {
		t.Errorf("an ordinary message must not produce a quote, got %+v", q)
	}
	if q := parseQuote(decodeText(t, `{"text":{"content":"x","repliedMsg":null}}`)); q != nil {
		t.Errorf("a null repliedMsg is not a quote, got %+v", q)
	}
}

// Quoted media joins this message's own attachments, and the annotation must
// name the positions in the MERGED list — that is the numbering the user reads.
func TestMergeQuoteMediaNumbersTheMergedList(t *testing.T) {
	base := []mediaRef{{code: "a", filename: "a.png"}}
	quoted := []mediaRef{{code: "b", filename: "b.pdf"}, {code: "c", filename: "c.png"}}

	merged, note := mergeQuoteMedia(base, quoted)
	if len(merged) != 3 || merged[0].code != "a" || merged[2].code != "c" {
		t.Fatalf("merged list wrong: %+v", merged)
	}
	if !strings.Contains(note, "2, 3") {
		t.Errorf("note must number the quoted items in the merged list, got %q", note)
	}

	// A code repeated inside the quote (or identical to this message's own
	// attachment) keeps one entry and still reports its position.
	merged, note = mergeQuoteMedia(base, []mediaRef{{code: "a", filename: "a.png"}, {code: "a", filename: "a.png"}})
	if len(merged) != 1 {
		t.Errorf("duplicate codes must not be fetched twice, got %+v", merged)
	}
	if !strings.Contains(note, "1") {
		t.Errorf("the reused entry still needs its index, got %q", note)
	}

	if merged, note := mergeQuoteMedia(base, nil); len(merged) != 1 || note != "" {
		t.Errorf("no quoted media must leave the list untouched, got %+v / %q", merged, note)
	}
}

func TestWrapQuoteEnvelope(t *testing.T) {
	both := wrapQuoteEnvelope("把第二段改掉", "原文正文", "引用附件：2")
	if !strings.HasPrefix(both, common.T("PushQuoteEnvelope", map[string]any{common.TemplateContent: "原文正文\n引用附件：2"})) {
		t.Errorf("quote block malformed: %q", both)
	}
	if !strings.Contains(both, common.T("PushQuoteUserMessageTag")+"\n把第二段改掉") {
		t.Errorf("user block missing: %q", both)
	}

	// Nothing of the user's own: the quote block alone.
	onlyQuote := wrapQuoteEnvelope("", "原文正文", "")
	if strings.Contains(onlyQuote, common.T("PushQuoteUserMessageTag")) {
		t.Errorf("an empty message must not add an empty user block: %q", onlyQuote)
	}

	// No context at all (a quote with no readable body and no media): the text
	// is delivered unwrapped.
	if got := wrapQuoteEnvelope("就这样", "", ""); got != "就这样" {
		t.Errorf("no context must leave the message alone, got %q", got)
	}
}

// A quoted slash word is the user pointing at a message, not a command (Qoder's
// commandEligible rule). The "@短ID" prefix still routes.
func TestClassifyInboundQuotedMessageIsNeverACommand(t *testing.T) {
	route := classifyInbound("/stop", "sticky-session", true)
	if route.Kind != common.RouteToSession || route.Message != "/stop" {
		t.Errorf("a quoted command must be delivered as text, got %+v", route)
	}
	if plain := classifyInbound("/stop", "sticky-session", false); plain.Kind != common.RouteStopSession {
		t.Errorf("an unquoted /stop must still work, got %+v", plain)
	}
	if target := classifyInbound("@a1b2c3d4 /stop", "", true); target.Kind != common.RouteToSession ||
		target.ShortID != "a1b2c3d4" || target.Message != "/stop" {
		t.Errorf("the @ target prefix must survive a quote, got %+v", target)
	}
	if noTarget := classifyInbound("看看这个", "", true); noTarget.Kind != common.RouteNoTarget {
		t.Errorf("a quoted message with no target still needs one, got %+v", noTarget)
	}
}

// End to end: a reply to an AI card reaches the session as the labelled
// envelope, with the card's own text inside it.
func TestInboundQuotedCardReachesSessionWithContext(t *testing.T) {
	origDB, origMessenger := db, sessionMessenger
	defer func() { db, sessionMessenger = origDB, origMessenger }()

	db = &mockDB{lastSessionID: "sess-1"}
	var got string
	sessionMessenger = &mockSessionMessenger{
		allSessions: []common.SessionInfo{{ID: "sess-1", Title: "被引用的会话"}},
		SendMessageFn: func(_, msg string, _ []model.FileEntry) error {
			got = msg
			return nil
		},
	}

	raw := `{"conversationType":"1","senderStaffId":"staff1","senderId":"staff1",
		"msgId":"m1","msgtype":"text","sessionWebhook":"https://example.invalid/webhook",
		"text":{"content":"这个再改短一点","isReplyMsg":true,
			"repliedMsg":{"msgType":"interactiveCard",
				"content":{"text":"[交互卡片消息]","cardContent":{"children":[
					{"elementType":"TEXT","value":"原来的长回答第一行"},
					{"elementType":"TEXT","value":"原来的长回答第二行"}]}}}}}`
	data, textModel, err := decodeInboundFrame([]byte(raw))
	if err != nil {
		t.Fatalf("decode frame: %v", err)
	}
	if data.Text.Content != "这个再改短一点" {
		t.Errorf("the SDK model must still carry the user's text, got %q", data.Text.Content)
	}
	if !textModel.isReply() {
		t.Fatal("the raw decode must see the reply flag the SDK model drops")
	}

	mgr := &Manager{}
	if _, err := mgr.inbound(context.Background(), data, textModel); err != nil {
		t.Fatalf("inbound: %v", err)
	}
	if !strings.Contains(got, "原来的长回答第一行\n原来的长回答第二行") {
		t.Errorf("the quoted card body must reach the session, got %q", got)
	}
	if !strings.Contains(got, common.T("PushQuoteEnvelope", map[string]any{common.TemplateContent: "原来的长回答第一行\n原来的长回答第二行"})) {
		t.Errorf("the quote must be labelled as context, got %q", got)
	}
	if !strings.Contains(got, common.T("PushQuoteUserMessageTag")+"\n这个再改短一点") {
		t.Errorf("the user's own text must stay a separate block, got %q", got)
	}
}
