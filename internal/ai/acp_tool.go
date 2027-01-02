package ai

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	acp "github.com/coder/acp-go-sdk"
)

// ---------------------------------------------------------------------------
// ACP tool call routing — dispatches to per-agent parsing functions
// ---------------------------------------------------------------------------

// parseACPToolCall dispatches ACP ToolCall parsing to the backend's registered
// behavior hook, falling back to the generic mapper.
//
// The fallback is the intended path, not a leftover: a backend that speaks
// plain ACP (cursor, dsh, grok, …) declares nothing and works through the
// generic parser. Only a backend with a private wire shape registers its own.
func parseACPToolCall(backend string, tc acp.SessionUpdateToolCall) *ToolCall {
	if b := acpBehavior(backend); b != nil && b.ParseToolCall != nil {
		return b.ParseToolCall(tc)
	}
	return parseGenericACPToolCall(tc, backend)
}

// parseACPToolCallUpdate dispatches ACP ToolCallUpdate parsing to the backend's
// registered behavior hook, falling back to the generic mapper.
func parseACPToolCallUpdate(backend string, tcu acp.SessionToolCallUpdate) *ToolCall {
	if b := acpBehavior(backend); b != nil && b.ParseToolCallUpdate != nil {
		return b.ParseToolCallUpdate(tcu)
	}
	return parseGenericACPToolCallUpdate(tcu, backend)
}

// PresentStoredToolCall adapts a stored tool call to the renderers' canonical
// fields. Records keep the shape the parser produced when they were written, so
// a backend that gained a mapping later would otherwise show its history blank.
// name is the STORED name: the transcript renders by it, so it stays as is.
// Records already in canonical form pass through unchanged.
func PresentStoredToolCall(backend, name string, input json.RawMessage, output string) (json.RawMessage, string) {
	b := acpBehavior(backend)
	if b == nil {
		return input, output
	}
	// An MCP call's input is the server's own vocabulary, not the agent's.
	if b.CanonicalToolInput != nil && !strings.HasPrefix(name, "mcp__") {
		if canonical, mapped, ok := b.CanonicalToolInput(input); ok {
			input = mapped
			if name == "Edit" && canonical == "Write" {
				input = writeInputAsEdit(mapped)
			}
		}
	}
	if b.ResolveToolOutput != nil {
		output = b.ResolveToolOutput(output)
	}
	if strings.TrimSpace(output) == "{}" {
		output = "" // see setACPToolOutput
	}
	return input, output
}

// writeInputAsEdit lets the diff view show a file write stored under the name
// Edit: all of its content is added text.
func writeInputAsEdit(input json.RawMessage) json.RawMessage {
	var m map[string]any
	if json.Unmarshal(input, &m) != nil {
		return input
	}
	m["new_string"] = m["content"]
	delete(m, "content")
	out, err := json.Marshal(m)
	if err != nil {
		return input
	}
	return out
}

// ---------------------------------------------------------------------------
// _meta extraction utilities
// ---------------------------------------------------------------------------

// extractMetaToolName extracts the tool name from a nested _meta namespace.
// Used by Claude ACP: _meta.claudeCode.toolName → "Edit"
func extractMetaToolName(meta map[string]any) string {
	if meta == nil {
		return ""
	}
	ns, ok := meta["claudeCode"]
	if !ok {
		return ""
	}
	m, ok := ns.(map[string]any)
	if !ok {
		return ""
	}
	name, _ := m["toolName"].(string)
	return name
}

// extractMetaToolNameFlat extracts the tool name from a top-level _meta key.
// Used by CodeBuddy ACP: _meta["codebuddy.ai/toolName"] → "Bash"
func extractMetaToolNameFlat(meta map[string]any) string {
	if meta == nil {
		return ""
	}
	name, _ := meta["codebuddy.ai/toolName"].(string)
	return name
}

// ---------------------------------------------------------------------------
// Shared input resolution for ACP ToolCall events
// ---------------------------------------------------------------------------

// resolveACPToolInput populates tool.Input using the standard fallback chain:
//  1. RawInput → normalizeToolInput with the given remaps
//  2. Content → extractInputFromContent
//  3. Execute-kind title → {"command": title}
//  4. Locations + title → extractInputFromLocationsAndTitle
//
// Per-agent functions only need to set the tool name and choose remaps;
// this function handles the input extraction uniformly.
func resolveACPToolInput(tc acp.SessionUpdateToolCall, tool *ToolCall, remaps map[string]string) {
	if tc.RawInput != nil {
		if inputBytes, err := json.Marshal(tc.RawInput); err == nil {
			normalized, normErr := normalizeToolInput(inputBytes, remaps)
			if normErr == nil {
				tool.Input = string(normalized)
			} else {
				tool.Input = string(inputBytes)
			}
		}
		return
	}

	if len(tc.Content) > 0 {
		input := extractInputFromContent(tc)
		if input != nil {
			if inputBytes, err := json.Marshal(input); err == nil {
				tool.Input = string(inputBytes)
			}
		}
		return
	}

	// Fallback: for execute-kind tools with no input, use title as command
	if tool.Input == "" && tc.Kind == acp.ToolKindExecute && tc.Title != "" {
		input := map[string]any{"command": tc.Title}
		if inputBytes, err := json.Marshal(input); err == nil {
			tool.Input = string(inputBytes)
		}
	}

	// Fallback: extract input from locations and title
	if tool.Input == "" {
		if input := extractInputFromLocationsAndTitle(tc.Locations, tc.Title, tc.Kind, string(tc.ToolCallId)); input != nil {
			if inputBytes, err := json.Marshal(input); err == nil {
				tool.Input = string(inputBytes)
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Generic ACP fallback — works for any agent without specific extraction logic
// ---------------------------------------------------------------------------

// parseGenericACPToolCall creates a ToolCall from an ACP ToolCall using generic
// extraction logic (title/kind/toolCallId prefix for name, RawInput for input,
// Content/Locations/Title fallbacks for input inference).
// Does not attempt _meta extraction — per-agent functions handle their own _meta formats.
func parseGenericACPToolCall(tc acp.SessionUpdateToolCall, backendID string) *ToolCall {
	tool := &ToolCall{
		Name: extractToolName(tc.Title, tc.Kind, backendID, string(tc.ToolCallId)),
		ID:   string(tc.ToolCallId),
		Done: false,
	}

	resolveACPToolInput(tc, tool, acpRemapsForBackend(backendID))
	return tool
}

// parseGenericACPToolCallUpdate creates a ToolCall from an ACP ToolCallUpdate
// using generic extraction logic.
func parseGenericACPToolCallUpdate(tcu acp.SessionToolCallUpdate, backendID string) *ToolCall {
	tool := &ToolCall{
		ID: string(tcu.ToolCallId),
	}

	mapToolCallStatus(tcu.Status.Ptr(), tool)
	mapToolCallInput(tcu, tool, backendID)
	mapToolCallName(tcu, tool, backendID)
	if tool.Done {
		mapToolCallOutput(tcu, tool)
	}

	return tool
}

// ---------------------------------------------------------------------------
// Shared acpRemapsForBackend and mapACP* wrappers
// ---------------------------------------------------------------------------

// acpRemapsForBackend returns the ACP input remapping map for the given backendID.
// Uses LookupACPRemapsFn (wired to backends.LookupACPRemaps) when available,
// which handles backend-specific remaps and generic fallback internally.
// Falls back to GenericACPRemaps only when the backends package is not loaded
// (e.g., isolated test runs) — the same table the registry would have returned.
func acpRemapsForBackend(backendID string) map[string]string {
	if LookupACPRemapsFn != nil {
		return LookupACPRemapsFn(backendID)
	}
	return GenericACPRemaps
}

// mapACPToolCall creates a StreamEvent from the first frame for a tool.
// Delegates to parseACPToolCall for per-agent routing.
func mapACPToolCall(tc acp.SessionUpdateToolCall, backendID string, conn *ACPConn) StreamEvent {
	tool := parseACPToolCall(backendID, tc)
	// A tool can already be complete in its first frame (e.g. Codex image
	// views). Keep tool_use so it creates a card even without any prior frame.
	mapToolCallStatus(&tc.Status, tool)
	if tool.Done {
		setACPToolOutput(tool, tc.RawOutput, tc.Content)
	}
	meta := MetaAny(tc.Meta)
	if isCompactionToolFrame(meta, tc.Title) {
		tool.Name = CompactionToolName
	}
	attr := frameAttribution(backendID, conn, meta)
	attachParentToolCallIDToTool(tool, attr)
	member, color := "", ""
	if attr != nil {
		member, color = attr.MemberName, attr.MemberColor
	}
	return StreamEvent{Type: "tool_use", Tool: tool, MemberName: member, MemberColor: color}
}

// mapACPToolCallUpdate creates a StreamEvent from an ACP ToolCallUpdate.
// Delegates to parseACPToolCallUpdate for per-agent routing.
func mapACPToolCallUpdate(tcu acp.SessionToolCallUpdate, backendID string, conn *ACPConn) StreamEvent {
	tool := parseACPToolCallUpdate(backendID, tcu)
	updateMeta := PatchMetaAny(tcu.Meta)
	updateTitle, _ := tcu.Title.Value()
	if isCompactionToolFrame(updateMeta, updateTitle) {
		tool.Name = CompactionToolName
	}
	attr := frameAttribution(backendID, conn, updateMeta)
	attachParentToolCallIDToTool(tool, attr)

	eventType := "tool_use"
	if tool.Done {
		eventType = "tool_result"
	}

	tcuContent, _ := tcu.Content.Value()
	slog.Debug("acp: tool_call_update", "tool_call_id", tool.ID, "done", tool.Done, "event_type", eventType, "has_output", tool.Output != "",
		"status", fmt.Sprintf("%v", tcu.Status.Ptr()), "content_count", len(tcuContent), "title", tcu.Title.Ptr(),
		"raw_input", fmt.Sprintf("%v", tcu.RawInput.Ptr()))

	member, color := "", ""
	if attr != nil {
		member, color = attr.MemberName, attr.MemberColor
	}
	return StreamEvent{Type: eventType, Tool: tool, MemberName: member, MemberColor: color}
}

// attachParentToolCallIDToTool stamps the sub-agent parent link (if any) onto a
// parsed tool call. Shared by the start/update mappers so the debouncer path
// (which also routes through mapACPToolCallUpdate) carries the link too.
//
// The link comes from the backend's frame-attribution hook: a backend whose
// members carry no parentToolCallId resolves one from its own join key there.
//
// A link pointing at the tool's OWN id is dropped. Agent Team members resolve
// their link through the name → spawn-call join, whose only join key is the
// member name — and the spawning Agent card carries that same name. So the card
// stamps ITSELF as its own parent (measured on real data: both members of a team
// had parent_tool_call_id == their own id). The frontend renders a block under
// its parent and skips it in the flat loop, so such a card — and every member
// block grouped beneath it — disappeared from the transcript entirely.
func attachParentToolCallIDToTool(tool *ToolCall, attr *FrameAttribution) {
	if tool == nil || attr == nil {
		return
	}
	if attr.ParentToolCallID != "" && attr.ParentToolCallID != tool.ID {
		tool.ParentToolCallID = attr.ParentToolCallID
	}
}
