package codex

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/require"

	"clawbench/internal/ai"
	"clawbench/internal/ai/backends"
	"clawbench/internal/model"
)

func TestCodexAdvertisesTerminalOutputDelta(t *testing.T) {
	behavior := backends.LookupACPBehavior("codex")
	require.NotNil(t, behavior)
	require.NotNil(t, behavior.ClientCapabilitiesMeta)
	// The codex-acp adapter gets the extension...
	codexAgent := &model.Agent{Backend: "codex", AcpCommand: "npx -y @agentclientprotocol/codex-acp@latest"}
	meta := behavior.ClientCapabilitiesMeta(codexAgent)
	require.JSONEq(t, `true`, string(meta["terminal_output_delta"]))
	// ...but an adapter that does not declare it (here: a different command
	// configured under the codex backend) must not receive the key.
	thirdParty := &model.Agent{Backend: "codex", AcpCommand: "npx -y some-other-acp-adapter"}
	require.Nil(t, behavior.ClientCapabilitiesMeta(thirdParty))
}

// A record that has not been synced yet carries no AcpCommand; the backend
// spec's command is the built-in codex-acp adapter, so the extension still
// applies.
func TestCodexTerminalOutputDeltaFallsBackToSpecCommand(t *testing.T) {
	behavior := backends.LookupACPBehavior("codex")
	require.NotNil(t, behavior)
	meta := behavior.ClientCapabilitiesMeta(&model.Agent{Backend: "codex"})
	require.JSONEq(t, `true`, string(meta["terminal_output_delta"]))
	require.Nil(t, behavior.ClientCapabilitiesMeta(nil))
}

// Two sessions on one pooled connection can emit the same toolCallId
// (codex's short call_00_* ids repeat across threads). The merger must keep
// their output apart: a delta in session B must never land in session A's
// result. The old implementation keyed outputs/finished by toolCallId alone
// and only cleared on user_message_chunk, so interleaved deltas crossed over.
func TestSessionToolOutputMergerIsolatesInterleavedSessions(t *testing.T) {
	merge := newSessionToolOutputMerger()
	tcu := func(id, data, status string) acp.SessionUpdate {
		wire := `{"sessionUpdate":"tool_call_update","toolCallId":"` + id + `"`
		if data != "" {
			wire += `,"_meta":{"terminal_output_delta":{"data":"` + data + `"}}`
		}
		if status != "" {
			wire += `,"status":"` + status + `"`
		}
		return wireUpdate(t, wire+"}")
	}
	// Interleave: both sessions use the same toolCallId "call_00_shared".
	merge.Apply("sess-a", tcu("call_00_shared", "alpha-", ""))
	merge.Apply("sess-b", tcu("call_00_shared", "beta-", ""))
	merge.Apply("sess-a", tcu("call_00_shared", "end", ""))
	merge.Apply("sess-b", tcu("call_00_shared", "end", ""))
	aEnd := merge.Apply("sess-a", tcu("call_00_shared", "", "completed"))
	bEnd := merge.Apply("sess-b", tcu("call_00_shared", "", "completed"))
	require.Equal(t, "alpha-end", ParseACPToolCallUpdate(*aEnd.ToolCallUpdate).Output)
	require.Equal(t, "beta-end", ParseACPToolCallUpdate(*bEnd.ToolCallUpdate).Output)
}

// StartTurn drops one session's leftovers without touching another session's.
func TestSessionToolOutputMergerStartTurnIsPerSession(t *testing.T) {
	merge := newSessionToolOutputMerger()
	chunk := func(data string) acp.SessionUpdate {
		return wireUpdate(t, `{"sessionUpdate":"tool_call_update","toolCallId":"same","_meta":{"terminal_output_delta":{"data":"`+data+`"}}}`)
	}
	end := wireUpdate(t, `{"sessionUpdate":"tool_call_update","toolCallId":"same","status":"completed"}`)
	merge.Apply("sess-a", chunk("a-part"))
	merge.Apply("sess-b", chunk("b-part"))
	// A starts a new turn: its stale partial must not leak into the result.
	merge.StartTurn("sess-a")
	gotA := merge.Apply("sess-a", end)
	require.Empty(t, ParseACPToolCallUpdate(*gotA.ToolCallUpdate).Output)
	gotB := merge.Apply("sess-b", end)
	require.Equal(t, "b-part", ParseACPToolCallUpdate(*gotB.ToolCallUpdate).Output)
}

func wireUpdate(t *testing.T, wire string) acp.SessionUpdate {
	t.Helper()
	var u acp.SessionUpdate
	require.NoError(t, json.Unmarshal([]byte(wire), &u))
	return u
}

func TestCodexToolOutputThroughDebouncer(t *testing.T) {
	ch := make(chan ai.StreamEvent, 32)
	conn := ai.NewACPConnForTest(&model.Agent{ID: "demo", Backend: "codex"}, "test")
	deb := ai.NewToolCallDebouncerForTest(ch, conn)
	for _, frame := range []string{
		`{"sessionUpdate":"tool_call","kind":"execute","title":"echo hi","toolCallId":"a","status":"in_progress"}`,
		`{"sessionUpdate":"tool_call","kind":"read","title":"Read file","toolCallId":"b","status":"in_progress","locations":[{"path":"notes.md"}]}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"a","_meta":{"terminal_output_delta":{"terminal_id":"a","data":"one\r\n"}}}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"b","_meta":{"terminal_output_delta":{"terminal_id":"b","data":"first "}}}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"a","_meta":{"terminal_output_delta":{"terminal_id":"a","data":"one\r\n"}}}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"b","_meta":{"terminal_output_delta":{"terminal_id":"b","data":"line\n"}}}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"b","rawOutput":{"exit_code":0},"content":null,"status":"completed"}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"a","_meta":{"terminal_exit":{"terminal_id":"a","exit_code":1}},"status":"failed"}`,
	} {
		ai.MapACPSessionUpdateWithConnForTest(t.Context(), wireUpdate(t, frame), ch, conn, deb)
	}
	var blocks []model.ContentBlock
	for len(ch) > 0 {
		ai.AccumulateBlock(&blocks, <-ch)
	}
	require.Len(t, blocks, 2)
	require.Equal(t, "one\r\none\r\n", blocks[0].Output)
	require.Equal(t, "error", blocks[0].Status)
	require.Equal(t, "first line\n", blocks[1].Output)
	require.Equal(t, "success", blocks[1].Status)
	require.Equal(t, "notes.md", blocks[1].Input["file_path"])
	require.True(t, blocks[0].Done && blocks[1].Done)
}

func TestCodexToolOutputVariants(t *testing.T) {
	for _, tt := range []struct {
		name, start, end, want string
	}{
		{"replayed command", "", `"_meta":{"terminal_output_delta":{"data":"result"}}`, "result"},
		{"terminal output", `"_meta":{"terminal_output":{"data":"hello"}}`, `"_meta":{"terminal_exit":{"exit_code":0}}`, "hello"},
		{"MCP progress", `"_meta":{"mcp_output_delta":{"data":"progress"}}`, `"rawOutput":null`, "progress"},
		{"MCP result", `"_meta":{"mcp_output_delta":{"data":"progress"}}`, `"rawOutput":{"result":"final"}`, "final"},
		{"snapshot", `"_meta":{"terminal_output_delta":{"data":"part"}}`, `"content":[{"type":"content","content":{"type":"text","text":"complete"}}],"rawOutput":{"exit_code":0}`, "complete"},
		{"non-output metadata", `"_meta":{"terminal_input":{"data":"input"}}`, `"content":null`, ""},
		{"malformed", `"_meta":{"terminal_output_delta":{"data":42}}`, `"content":[]`, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			merge := newToolOutputMerger()
			const prefix = `{"sessionUpdate":"tool_call_update","toolCallId":"id",`
			if tt.start != "" {
				merge(wireUpdate(t, prefix+tt.start+"}"))
			}
			end := merge(wireUpdate(t, prefix+`"status":"completed",`+tt.end+"}"))
			require.Equal(t, tt.want, ParseACPToolCallUpdate(*end.ToolCallUpdate).Output)
			again := merge(wireUpdate(t, prefix+`"status":"completed"}`))
			require.Empty(t, ParseACPToolCallUpdate(*again.ToolCallUpdate).Output)
		})
	}
}

func TestCodexToolOutputEditAndSingleFrame(t *testing.T) {
	merge := newToolOutputMerger()
	merge(wireUpdate(t, `{"sessionUpdate":"tool_call","toolCallId":"edit","title":"Editing files","kind":"edit","status":"in_progress","content":[{"type":"diff","path":"f.txt","oldText":"old","newText":"new"}]}`))
	end := merge(wireUpdate(t, `{"sessionUpdate":"tool_call_update","toolCallId":"edit","status":"completed"}`))
	require.Equal(t, "f.txt\n- old\n+ new\n", ParseACPToolCallUpdate(*end.ToolCallUpdate).Output)
	call := merge(wireUpdate(t, `{"sessionUpdate":"tool_call","title":"List files","kind":"read","toolCallId":"ls","status":"completed","_meta":{"terminal_output_delta":{"data":"a.txt"}}}`))
	require.JSONEq(t, `"a.txt"`, string(call.ToolCall.RawOutput))
}

func TestCodexToolOutputReplayOmitsRepeatedStatus(t *testing.T) {
	for status, expected := range map[string]string{"completed": "success", "failed": "error"} {
		merge := newToolOutputMerger()
		merge(wireUpdate(t, `{"sessionUpdate":"tool_call","title":"Read file","toolCallId":"r","kind":"read","status":"`+status+`"}`))
		end := merge(wireUpdate(t, `{"sessionUpdate":"tool_call_update","toolCallId":"r","rawOutput":{"exit_code":1},"_meta":{"terminal_output_delta":{"data":"result"}}}`))
		tool := ParseACPToolCallUpdate(*end.ToolCallUpdate)
		require.True(t, tool.Done)
		require.Equal(t, expected, tool.Status)
		require.Equal(t, "result", tool.Output)
	}
}

func TestCodexToolOutputBoundAndIsolation(t *testing.T) {
	merge := newToolOutputMerger()
	data := strings.Repeat("界", ai.MaxToolOutputBytes)
	chunk := wireUpdate(t, `{"sessionUpdate":"tool_call_update","toolCallId":"a","_meta":{"terminal_output_delta":{"data":"`+data+`"}}}`)
	end := wireUpdate(t, `{"sessionUpdate":"tool_call_update","toolCallId":"a","status":"completed"}`)
	merge(chunk)
	merge(chunk)
	require.True(t, newToolOutputMerger()(end).ToolCallUpdate.RawOutput.IsUnset())
	got := ParseACPToolCallUpdate(*merge(end).ToolCallUpdate).Output
	require.LessOrEqual(t, len(got), ai.MaxToolOutputBytes)
	require.True(t, utf8.ValidString(got))
	require.Contains(t, got, "[truncated: original 307200 bytes]")
	require.True(t, end.ToolCallUpdate.RawOutput.IsUnset())
	merge(chunk)
	merge(wireUpdate(t, `{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"next"}}`))
	require.True(t, merge(end).ToolCallUpdate.RawOutput.IsUnset())
}
