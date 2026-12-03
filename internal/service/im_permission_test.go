package service

import (
	"testing"

	"clawbench/internal/ai"
)

func TestParseIMPermissionInput(t *testing.T) {
	// Shape emitted by internal/ai/acp_client.go (RequestPermission).
	input := `{"session_id":"abc","toolCallId":"tc-1","permissionId":"perm_tc-1",` +
		`"toolName":"Bash","toolInput":"{\"command\":\"ls\"}",` +
		`"options":[{"optionId":"allow","name":"Allow once","kind":"allow_once"},` +
		`{"optionId":"reject","name":"Reject","kind":"reject_once"}]}`
	req, ok := parseIMPermissionInput(input)
	if !ok {
		t.Fatal("expected parse ok")
	}
	if req.PermissionID != "perm_tc-1" || req.ToolName != "Bash" {
		t.Errorf("req = %+v", req)
	}
	if len(req.Options) != 2 {
		t.Fatalf("options = %d, want 2", len(req.Options))
	}
	if req.Options[0].OptionID != "allow" || req.Options[0].Kind != "allow_once" {
		t.Errorf("option 0 = %+v", req.Options[0])
	}
	if req.ToolInput != `{"command":"ls"}` {
		t.Errorf("tool input = %q", req.ToolInput)
	}
}

func TestParseIMPermissionInput_Rejects(t *testing.T) {
	if _, ok := parseIMPermissionInput(""); ok {
		t.Error("empty input accepted")
	}
	if _, ok := parseIMPermissionInput("not json"); ok {
		t.Error("malformed input accepted")
	}
	if _, ok := parseIMPermissionInput(`{"toolName":"Bash"}`); ok {
		t.Error("missing permissionId accepted")
	}
}

func TestIMStreamEventHook_MemberSpeechSkipped(t *testing.T) {
	// Group-member frames carry MemberName; they must never reach IM routing
	// (no armed card exists for member rows, and permissions there belong to
	// a group, not one IM subscriber). The hook only needs to not panic and
	// to leave the un-started push dispatcher untouched.
	imStreamEventHook("member-row", ai.StreamEvent{
		Type: "content", Content: "x", MemberName: "Alice",
	})
	imStreamEventHook("member-row", ai.StreamEvent{
		Type: "tool_result", Tool: &ai.ToolCall{ID: "perm_tc-1", Done: true}, MemberName: "Alice",
	})
	// Single-chat shapes with no armed channel: still inert, must not panic.
	imStreamEventHook("s1", ai.StreamEvent{Type: "content", Content: "hello"})
	imStreamEventHook("s1", ai.StreamEvent{Type: "content_reset"})
	imStreamEventHook("s1", ai.StreamEvent{
		Type: "tool_use",
		Tool: &ai.ToolCall{
			Name:  "PermissionApproval",
			ID:    "perm_tc-1",
			Input: `{"permissionId":"perm_tc-1","toolName":"Bash","options":[]}`,
		},
	})
	imStreamEventHook("s1", ai.StreamEvent{
		Type: "tool_result", Tool: &ai.ToolCall{ID: "perm_tc-1", Done: true},
	})
}
