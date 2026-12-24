package mcpserver

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDelegateToolFilter(t *testing.T) {
	for _, tc := range []struct {
		name, session, response string
		status                  int
		want                    bool
	}{
		{"lead", "lead", `{"lead":true}`, 200, true},
		{"member", "member", `{"lead":false}`, 200, false},
		{"no-session", "", `{"lead":true}`, 200, false},
		{"failed", "lead", `{"error":"unavailable"}`, 500, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			main := &taskFakeMain{route: func(_, _ string, _ map[string]any) (int, string) {
				return tc.status, tc.response
			}}
			gw, _ := newTestGateway(t, main.handler())
			gw.sessionID = tc.session
			enabled := map[string]bool{"delegate_task": true, "delegate_status": true, "delegate_stop": true, "delegate_approve": true, "delegate_session": true, "list_agents": true}
			filterDelegateTools(context.Background(), gw, enabled)
			for _, name := range []string{"delegate_task", "delegate_status", "delegate_stop", "delegate_approve", "delegate_session"} {
				require.Equal(t, tc.want, enabled[name])
			}
			require.True(t, enabled["list_agents"])
			if tc.session != "" {
				require.Equal(t, "/api/delegate/context", main.last(t).Path)
			}
		})
	}
}

func TestDelegateToolCalls(t *testing.T) {
	main := &taskFakeMain{route: func(_, _ string, _ map[string]any) (int, string) {
		return 200, `{"ok":true}`
	}}
	cs := newTaskToolClient(t, main)
	id := "16cbe320-8e70-4abc-8c5a-cc5d7f426abc"
	for _, tc := range []struct {
		name, path string
		args       map[string]any
	}{
		{"delegate_task", "/api/delegate/tasks", map[string]any{"tasks": []map[string]any{{"member": "worker", "kind": "execute", "task": "work"}}}},
		{"delegate_status", "/api/delegate/sessions/?taskId=" + id, map[string]any{"task_id": id}},
		{"delegate_stop", "/api/delegate/tasks/" + id + "/stop", map[string]any{"task_id": id}},
		{"delegate_approve", "/api/delegate/approvals/" + id, map[string]any{"approval_id": id, "decision": "ask_user"}},
	} {
		text, isErr := callTaskTool(t, cs, tc.name, tc.args)
		require.False(t, isErr, text)
		require.Equal(t, tc.path, main.last(t).Path)
	}
}

func TestDelegateToolErrors(t *testing.T) {
	main := &taskFakeMain{route: func(_, _ string, _ map[string]any) (int, string) {
		return 400, `{"error":"refused by the platform"}`
	}}
	cs := newTaskToolClient(t, main)
	id := "16cbe320-8e70-4abc-8c5a-cc5d7f426abc"
	for name, args := range map[string]map[string]any{
		"delegate_session": {"action": "create", "role": "Writer"},
		"delegate_task":    {"tasks": []map[string]any{{"member": "worker", "kind": "execute", "task": "work"}}},
		"delegate_status":  {},
		"delegate_stop":    {"task_id": id},
		"delegate_approve": {"approval_id": id, "decision": "approve"},
	} {
		text, isErr := callTaskTool(t, cs, name, args)
		require.True(t, isErr, name)
		require.Contains(t, text, "refused by the platform", name)
	}
	// An id that is not one must not become part of a request path.
	for name, args := range map[string]map[string]any{
		"delegate_session": {"action": "delete", "session_id": id},
		"delegate_stop":    {"task_id": "../groups"},
		"delegate_approve": {"approval_id": "../groups", "decision": "approve"},
	} {
		text, isErr := callTaskTool(t, cs, name, args)
		require.True(t, isErr, name)
		require.Contains(t, text, "无效", name)
	}
}
