package service

import (
	"encoding/json"
	"log/slog"
	"strings"
	"sync"

	"clawbench/internal/ai"
	"clawbench/internal/push"
	"clawbench/internal/push/common"
)

// A tag is an instruction to the server, not part of the answer. The executor
// streams raw assistant text, so the wrapper would otherwise appear in the
// live Web bubble and the DingTalk card while the finalized answer has it
// stripped. Filter the stream with a small state machine that tolerates a tag
// split across deltas. The two sinks have different contracts:
//
//   - Web: drop the <clawbench-deliver-result> wrapper but KEEP the
//     <clawbench-ask-question> tag — the frontend parses it to render the live
//     ask card.
//   - IM card: drop both; the question is delivered as a DingTalk card, and
//     its JSON payload must never be shown.
//
// Any suffix that could still become a tag is held back until the next delta
// or the turn flush.
type tagFilterMode int

const (
	tagFilterText tagFilterMode = iota
	tagFilterDeliverHeader
	tagFilterDeliverBody
	tagFilterAskHeader
	tagFilterAskBody
)

type deliveryTagStreamFilter struct {
	buf  string
	mode tagFilterMode
	// dropAsk selects the IM contract: the ask-question span is JSON for the
	// card and must not be shown. The Web sink keeps it verbatim because the
	// frontend parses that tag to render the live card.
	dropAsk bool
}

type tagFilterMap struct {
	sync.Mutex
	bySession map[string]*deliveryTagStreamFilter
}

var deliveryTagFilters = tagFilterMap{bySession: make(map[string]*deliveryTagStreamFilter)}
var imTagFilters = tagFilterMap{bySession: make(map[string]*deliveryTagStreamFilter)}

func filterFor(m *tagFilterMap, sessionID string, dropAsk bool) *deliveryTagStreamFilter {
	m.Lock()
	defer m.Unlock()
	f := m.bySession[sessionID]
	if f == nil {
		f = &deliveryTagStreamFilter{dropAsk: dropAsk}
		m.bySession[sessionID] = f
	}
	return f
}

func deliveryTagFilterFor(sessionID string) *deliveryTagStreamFilter {
	return filterFor(&deliveryTagFilters, sessionID, false)
}

func imTagFilterFor(sessionID string) *deliveryTagStreamFilter {
	return filterFor(&imTagFilters, sessionID, true)
}

func resetDeliveryTagFilter(sessionID string) {
	for _, m := range []*tagFilterMap{&deliveryTagFilters, &imTagFilters} {
		m.Lock()
		delete(m.bySession, sessionID)
		m.Unlock()
	}
}

const (
	deliveryTagOpenPrefix  = "<clawbench-deliver-result"
	deliveryTagClosePrefix = "</clawbench-deliver-result>"
	askTagOpenPrefix       = "<clawbench-ask-question"
	askTagClosePrefix      = "</clawbench-ask-question>"
)

var tagPrefixes = []string{
	deliveryTagOpenPrefix, deliveryTagClosePrefix,
	askTagOpenPrefix, askTagClosePrefix,
}

// tagPrefixSuffixLen is how many trailing bytes of s could still become the
// start of a tag once more text arrives. Holding them back keeps a split tag
// from leaking as ordinary text.
func tagPrefixSuffixLen(s string) int {
	max := 0
	for _, p := range tagPrefixes {
		if len(p) > max {
			max = len(p)
		}
	}
	start := len(s)
	if start > max {
		start = max
	}
	for n := start; n > 0; n-- {
		suffix := s[len(s)-n:]
		for _, p := range tagPrefixes {
			if strings.HasPrefix(p, suffix) {
				return n
			}
		}
	}
	return 0
}

// tagSuffixLen is the same hold-back rule for one specific closing marker,
// used inside a delivery body where only its own close tag matters.
func tagSuffixLen(s, prefix string) int {
	start := len(s)
	if start > len(prefix) {
		start = len(prefix)
	}
	for n := start; n > 0; n-- {
		if strings.HasPrefix(prefix, s[len(s)-n:]) {
			return n
		}
	}
	return 0
}

// tagPartialPrefix reports whether s is a proper prefix of any known tag, i.e.
// the next delta may complete it.
func tagPartialPrefix(s string) bool {
	for _, p := range tagPrefixes {
		if len(s) < len(p) && strings.HasPrefix(p, s) {
			return true
		}
	}
	return false
}

// push filters one content delta. It drops the wrapper of a
// <clawbench-deliver-result> tag (keeping the delivered text) and drops an
// entire <clawbench-ask-question> span (the question is rendered as an
// interactive card; its JSON payload must never reach the user). Partial tags
// split across deltas are held back until they resolve or the turn flushes.
func (f *deliveryTagStreamFilter) push(text string) string {
	f.buf += text
	var out strings.Builder
	for {
		switch f.mode {
		case tagFilterDeliverHeader:
			i := strings.IndexByte(f.buf, '>')
			if i < 0 {
				return out.String()
			}
			f.buf = f.buf[i+1:]
			f.mode = tagFilterDeliverBody
		case tagFilterDeliverBody:
			i := strings.Index(f.buf, deliveryTagClosePrefix)
			if i < 0 {
				hold := tagSuffixLen(f.buf, deliveryTagClosePrefix)
				out.WriteString(f.buf[:len(f.buf)-hold])
				f.buf = f.buf[len(f.buf)-hold:]
				return out.String()
			}
			out.WriteString(f.buf[:i])
			f.buf = f.buf[i+len(deliveryTagClosePrefix):]
			f.mode = tagFilterText
		case tagFilterAskHeader:
			i := strings.IndexByte(f.buf, '>')
			if i < 0 {
				return out.String()
			}
			f.buf = f.buf[i+1:]
			f.mode = tagFilterAskBody
		case tagFilterAskBody:
			i := strings.Index(f.buf, askTagClosePrefix)
			if i < 0 {
				// Hold the whole body: if the tag never closes, flush()
				// releases it verbatim instead of silently eating the text.
				return out.String()
			}
			f.buf = f.buf[i+len(askTagClosePrefix):]
			f.mode = tagFilterText
		default:
			i := strings.IndexByte(f.buf, '<')
			if i < 0 {
				hold := tagPrefixSuffixLen(f.buf)
				out.WriteString(f.buf[:len(f.buf)-hold])
				f.buf = f.buf[len(f.buf)-hold:]
				return out.String()
			}
			out.WriteString(f.buf[:i])
			f.buf = f.buf[i:]
			switch {
			case strings.HasPrefix(f.buf, askTagOpenPrefix) && f.dropAsk:
				// Keep the full tag in buf: if it never closes, flush() must
				// release it verbatim instead of silently dropping it.
				f.mode = tagFilterAskHeader
			case strings.HasPrefix(f.buf, deliveryTagOpenPrefix):
				f.mode = tagFilterDeliverHeader
			case strings.HasPrefix(f.buf, askTagClosePrefix) && f.dropAsk:
				f.buf = f.buf[len(askTagClosePrefix):]
			case strings.HasPrefix(f.buf, deliveryTagClosePrefix):
				f.buf = f.buf[len(deliveryTagClosePrefix):]
			default:
				if tagPartialPrefix(f.buf) {
					return out.String()
				}
				out.WriteByte('<')
				f.buf = f.buf[1:]
			}
		}
	}
}

func (f *deliveryTagStreamFilter) flush() string {
	out := f.buf
	f.buf, f.mode = "", tagFilterText
	return out
}

// flushTagFilters releases both sinks' held-back tails at the end of a turn.
// The Web tail keeps a partial ask tag (the frontend renders it); the IM tail
// has already dropped it.
func flushTagFilters(sessionID string) (wsTail, imTail string) {
	for _, m := range []*tagFilterMap{&deliveryTagFilters, &imTagFilters} {
		m.Lock()
		f := m.bySession[sessionID]
		delete(m.bySession, sessionID)
		var tail string
		if f != nil {
			tail = f.flush()
		}
		m.Unlock()
		if m == &deliveryTagFilters {
			wsTail = tail
		} else {
			imTail = tail
		}
	}
	return wsTail, imTail
}

// imStreamEventHook mirrors the client-visible stream events of a turn onto
// the active IM channel: content deltas feed the DingTalk AI card, a
// PermissionApproval tool_use opens an approval card, and its tool_result
// locks the card when the request ended by any path (web UI, cancel).
//
// Called from the coalescer's sink, so content deltas arrive merged (~50ms)
// rather than per token. MemberName is the sub-agent / Agent-Team attribution
// of a turn (see ai/acp_events.go), not a DingTalk group member: a turn owned by
// a sub-agent has no armed card of its own, so its text is skipped here. Group
// turns run on separate member-row sessions (see internal/service/dingtalk_groups.go)
// and never reach this hook with the group session's id either — the group card
// closes with its summary instead of streamed deltas.
func imStreamEventHook(sessionID string, event ai.StreamEvent) {
	if event.MemberName != "" {
		return
	}
	switch event.Type {
	case "content":
		// The IM card has its own filter: it drops the ask-question JSON span
		// (the DingTalk question card carries it) while the Web sink keeps the
		// tag for the frontend renderer.
		if text := imTagFilterFor(sessionID).push(event.Content); text != "" {
			push.ImStreamDelta(sessionID, text)
		}
	case eventTypeContentReset:
		push.ImStreamReset(sessionID)
	case eventTypeToolUse:
		if event.Tool != nil && strings.EqualFold(event.Tool.Name, "PermissionApproval") && !event.Tool.Done {
			// The card send is a network call and this hook runs on the
			// executor's single event-loop goroutine: blocking here would stall
			// every WS delta and the agent's event consumption behind a slow
			// card API. Copy the fields the goroutine needs (the event's Tool
			// pointer is owned by the loop) and run it off-loop.
			tool := *event.Tool
			go func() {
				defer recoverIMHook("permission card")
				notifyIMPermission(sessionID, &tool)
			}()
		}
	case eventTypeToolResult:
		// The ACP client closes the PermissionApproval block with a tool_result
		// whose ID is the permission block id, whoever answered the request.
		if event.Tool != nil && event.Tool.Done && strings.HasPrefix(event.Tool.ID, "perm_") {
			id := event.Tool.ID
			go func() {
				defer recoverIMHook("permission resolved")
				push.PermissionResolved(sessionID, id)
			}()
		}
	}
}

// recoverIMHook keeps a panic in an off-loop IM notification from killing the
// whole server: these are best-effort side effects, never the turn itself.
func recoverIMHook(what string) {
	if r := recover(); r != nil {
		slog.Error("im: notification hook panicked", "what", what, "panic", r)
	}
}

// imPermissionEventInput mirrors the PermissionApproval tool_use input JSON
// emitted by the ACP client (see internal/ai/acp_client.go).
type imPermissionEventInput struct {
	PermissionID string `json:"permissionId"`
	ToolName     string `json:"toolName"`
	ToolInput    string `json:"toolInput"`
	Options      []struct {
		OptionID string `json:"optionId"`
		Name     string `json:"name"`
		Kind     string `json:"kind"`
	} `json:"options"`
}

// notifyIMPermission forwards one pending permission to the IM channel as an
// interactive approval card. Channels without card support (and unconfigured
// DingTalk) return false and the existing text notification stands.
func notifyIMPermission(sessionID string, tool *ai.ToolCall) {
	// Short-circuit before the title lookup: unsupported channels (and a
	// server with no IM channel running) must not pay a DB read per event.
	if !push.PermissionSupported() {
		return
	}
	req, ok := parseIMPermissionInput(tool.Input)
	if !ok {
		return
	}
	title, _ := GetSessionTitle(sessionID)
	push.PermissionRequest(sessionID, title, req)
}

// parseIMPermissionInput decodes the PermissionApproval tool_use input into
// the cross-boundary request struct. ok is false for malformed payloads and
// for events missing the permission id (nothing to respond to later).
func parseIMPermissionInput(input string) (common.PermissionRequest, bool) {
	if input == "" {
		return common.PermissionRequest{}, false
	}
	var in imPermissionEventInput
	if err := json.Unmarshal([]byte(input), &in); err != nil {
		return common.PermissionRequest{}, false
	}
	if in.PermissionID == "" {
		return common.PermissionRequest{}, false
	}
	req := common.PermissionRequest{
		PermissionID: in.PermissionID,
		ToolName:     in.ToolName,
		ToolInput:    in.ToolInput,
	}
	for _, o := range in.Options {
		req.Options = append(req.Options, common.PermissionOption{
			OptionID: o.OptionID,
			Name:     o.Name,
			Kind:     o.Kind,
		})
	}
	return req, true
}
