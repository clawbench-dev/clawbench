package service

import (
	"encoding/json"
	"strings"
	"sync"

	"clawbench/internal/ai"
	"clawbench/internal/push"
	"clawbench/internal/push/common"
)

// A delivery tag is an instruction to the server, not part of the answer. The
// executor streams raw assistant text, so the wrapper would otherwise appear
// in the DingTalk card while the finalized answer has it stripped. Filter the
// stream with a small state machine that tolerates a tag split across deltas:
// drop the wrapper, keep the inner text, and hold back any suffix that could
// still become a tag when the next delta arrives.
type deliveryTagStreamFilter struct {
	buf   string
	inTag bool
}

const (
	deliveryTagOpenPrefix  = "<clawbench-deliver-result"
	deliveryTagClosePrefix = "</clawbench-deliver-result>"
)

var deliveryTagFilters = struct {
	sync.Mutex
	bySession map[string]*deliveryTagStreamFilter
}{bySession: make(map[string]*deliveryTagStreamFilter)}

func deliveryTagFilterFor(sessionID string) *deliveryTagStreamFilter {
	deliveryTagFilters.Lock()
	defer deliveryTagFilters.Unlock()
	f := deliveryTagFilters.bySession[sessionID]
	if f == nil {
		f = &deliveryTagStreamFilter{}
		deliveryTagFilters.bySession[sessionID] = f
	}
	return f
}

func resetDeliveryTagFilter(sessionID string) {
	deliveryTagFilters.Lock()
	delete(deliveryTagFilters.bySession, sessionID)
	deliveryTagFilters.Unlock()
}

// tagPrefixSuffixLen is how many trailing bytes of s could still become the
// start of a tag once more text arrives. Holding them back keeps a split tag
// from leaking as ordinary text.
func tagPrefixSuffixLen(s string) int {
	max := len(deliveryTagOpenPrefix)
	if len(deliveryTagClosePrefix) > max {
		max = len(deliveryTagClosePrefix)
	}
	start := len(s)
	if start > max {
		start = max
	}
	for n := start; n > 0; n-- {
		suffix := s[len(s)-n:]
		if strings.HasPrefix(deliveryTagOpenPrefix, suffix) || strings.HasPrefix(deliveryTagClosePrefix, suffix) {
			return n
		}
	}
	return 0
}

func (f *deliveryTagStreamFilter) push(text string) string {
	f.buf += text
	var out strings.Builder
	for {
		if f.inTag {
			i := strings.IndexByte(f.buf, '>')
			if i < 0 {
				break
			}
			f.buf = f.buf[i+1:]
			f.inTag = false
			continue
		}
		i := strings.IndexByte(f.buf, '<')
		if i < 0 {
			hold := tagPrefixSuffixLen(f.buf)
			out.WriteString(f.buf[:len(f.buf)-hold])
			f.buf = f.buf[len(f.buf)-hold:]
			break
		}
		out.WriteString(f.buf[:i])
		f.buf = f.buf[i:]
		// A tag may arrive split across deltas, so check both directions:
		// a complete wrapper in buf, or a prefix of one still arriving.
		isTag := strings.HasPrefix(f.buf, deliveryTagOpenPrefix) || strings.HasPrefix(deliveryTagOpenPrefix, f.buf) ||
			strings.HasPrefix(f.buf, deliveryTagClosePrefix) || strings.HasPrefix(deliveryTagClosePrefix, f.buf)
		if isTag {
			f.inTag = true
			continue
		}
		out.WriteByte('<')
		f.buf = f.buf[1:]
	}
	return out.String()
}

func (f *deliveryTagStreamFilter) flush() string {
	out := f.buf
	f.buf, f.inTag = "", false
	return out
}

// flushIMDeliveryTags releases any held-back tail at the end of a turn.
func flushIMDeliveryTags(sessionID string) string {
	deliveryTagFilters.Lock()
	defer deliveryTagFilters.Unlock()
	f := deliveryTagFilters.bySession[sessionID]
	if f == nil {
		return ""
	}
	delete(deliveryTagFilters.bySession, sessionID)
	return f.flush()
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
		// Strip the delivery wrapper before it reaches the card. The inner
		// text is kept: it is the answer the user sees in the finalized row.
		text := deliveryTagFilterFor(sessionID).push(event.Content)
		if text != "" {
			push.ImStreamDelta(sessionID, text)
		}
	case eventTypeContentReset:
		resetDeliveryTagFilter(sessionID)
		push.ImStreamReset(sessionID)
	case eventTypeToolUse:
		if event.Tool != nil && strings.EqualFold(event.Tool.Name, "PermissionApproval") && !event.Tool.Done {
			notifyIMPermission(sessionID, event.Tool)
		}
	case eventTypeToolResult:
		// The ACP client closes the PermissionApproval block with a tool_result
		// whose ID is the permission block id, whoever answered the request.
		if event.Tool != nil && event.Tool.Done && strings.HasPrefix(event.Tool.ID, "perm_") {
			push.PermissionResolved(sessionID, event.Tool.ID)
		}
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
