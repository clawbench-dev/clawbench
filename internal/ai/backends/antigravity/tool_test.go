package antigravity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/ai"
)

// Frames are agy 1.6.7 wire captures, shortened.

func decodeUpdate(t *testing.T, frame string) acp.SessionUpdate {
	t.Helper()
	var u acp.SessionUpdate
	require.NoError(t, json.Unmarshal([]byte(frame), &u))
	return u
}

func TestParseToolCall_CanonicalNameAndInput(t *testing.T) {
	cases := []struct{ name, title, kind, raw, wantName, wantInput string }{
		{
			"edit", "File a.txt", "edit", `{"Path":"E:\\a.txt","Target":"beta","Replacement":"BETA"}`,
			"Edit", `{"file_path":"E:\\a.txt","old_string":"beta","new_string":"BETA"}`,
		},
		{
			"several edits", "File a.txt", "edit",
			`{"Path":"a.txt","Edits":[{"Target":"g","Replacement":"G"},{"Target":"d","Replacement":"D"}]}`,
			"Edit", `{"file_path":"a.txt","edits":[{"old_string":"g","new_string":"G"},{"old_string":"d","new_string":"D"}]}`,
		},
		{
			"write", "File b.txt", "edit", `{"Path":"b.txt","Content":"tail\n","Append":true}`,
			"Write", `{"file_path":"b.txt","content":"tail\n","append":true}`,
		},
		{
			"read range", "File a.txt", "read", `{"Path":"a.txt","StartLine":121,"EndLine":186}`,
			"Read", `{"file_path":"a.txt","offset":121,"limit":66}`,
		},
		{
			// The title of a shell call is the command, which used to be read
			// as a tool name.
			"command named like a tool", "Write-Output hi", "execute", `{"CommandLine":"Write-Output hi","toolSummary":"Print hi"}`,
			"Bash", `{"command":"Write-Output hi","toolSummary":"Print hi"}`,
		},
		{
			"web search", `"go notes" on Web`, "search", `{"query":"go notes"}`,
			"WebSearch", `{"query":"go notes"}`,
		},
		{
			"steps", "Run update_steps", "other", `{"steps":[{"status":"done","title":"A"},{"status":"in_progress","title":"B"}]}`,
			"TodoWrite", `{"todos":[{"status":"completed","content":"A"},{"status":"in_progress","content":"B"}]}`,
		},
		{
			"subagent", "Run invoke_subagent", "other", `{"Model":"inherit","Prompt":"2+2?","Role":"Math","TypeName":"research"}`,
			"Agent", `{"model":"inherit","prompt":"2+2?","description":"Math","subagent_type":"research"}`,
		},
		{
			"mcp", "MCP Tool small", "execute", `{"Arguments":{"q":"x"},"ServerName":"probe","ToolName":"small"}`,
			"mcp__probe__small", `{"q":"x"}`,
		},
		{
			"mcp without arguments", "MCP Tool big", "execute", `{"Arguments":{},"ServerName":"probe","ToolName":"big"}`,
			"mcp__probe__big", `{}`,
		},
		{
			"unmapped tool keeps its own shape", "Run manage_task", "other", `{"Action":"status","TaskId":"t-4"}`,
			"Run manage_task", `{"Action":"status","TaskId":"t-4"}`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			frame, err := json.Marshal(map[string]any{
				"sessionUpdate": "tool_call", "toolCallId": "call_1", "status": "in_progress",
				"title": c.title, "kind": c.kind, "rawInput": json.RawMessage(c.raw),
			})
			require.NoError(t, err)
			tool := parseToolCall(*decodeUpdate(t, string(frame)).ToolCall)
			assert.Equal(t, c.wantName, tool.Name)
			assert.Equal(t, "call_1", tool.ID)
			assert.JSONEq(t, c.wantInput, tool.Input)
		})
	}
}

func TestParseToolCallUpdate_Output(t *testing.T) {
	cases := []struct{ name, frame, wantName, wantStatus, wantOutput string }{
		{
			"successful edit has no text result",
			`{"sessionUpdate":"tool_call_update","toolCallId":"c","status":"completed","kind":"edit","title":"File /E:/a.txt",
			  "rawInput":{"Path":"a.txt","Target":"b","Replacement":"B"},"rawOutput":{},
			  "content":[{"type":"diff","path":"/E:/a.txt","oldText":"b\n","newText":"B\n"}]}`,
			"Edit", "success", "",
		},
		{
			"failed edit says why",
			`{"sessionUpdate":"tool_call_update","toolCallId":"c","status":"failed","kind":"edit","title":"File /E:/a.txt",
			  "rawInput":{"Path":"a.txt","Target":"z","Replacement":"Z"},"rawOutput":"target content not found"}`,
			"Edit", "error", "target content not found",
		},
		{
			"command",
			`{"sessionUpdate":"tool_call_update","toolCallId":"c","status":"completed","kind":"execute","title":"Write-Output hi",
			  "rawInput":{"CommandLine":"Write-Output hi"},"rawOutput":{"output":"hi\r\n","exit_code":0}}`,
			"Bash", "success", "hi\r\n",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tool := parseToolCallUpdate(*decodeUpdate(t, c.frame).ToolCallUpdate)
			assert.True(t, tool.Done)
			assert.Equal(t, c.wantName, tool.Name)
			assert.Equal(t, c.wantStatus, tool.Status)
			assert.Equal(t, c.wantOutput, tool.Output)
		})
	}
}

func fileURI(path string) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return "file://" + p
}

func TestResolveToolOutput(t *testing.T) {
	root := t.TempDir()
	step := filepath.Join(root, ".gemini", "antigravity-cli", "brain", "5c98191b-ff1f", ".system_generated", "steps", "7")
	require.NoError(t, os.MkdirAll(step, 0o755))
	stored := filepath.Join(step, "output.txt")
	require.NoError(t, os.WriteFile(stored, []byte("line 0\nline 1"), 0o600))

	assert.Equal(t, "line 0\nline 1", resolveToolOutput(fileURI(stored)))

	require.NoError(t, os.WriteFile(stored, []byte(strings.Repeat("x", ai.MaxToolOutputBytes+10)), 0o600))
	long := resolveToolOutput(fileURI(stored))
	assert.Contains(t, long, "[truncated: original 51210 bytes")
	assert.Less(t, len(long), ai.MaxToolOutputBytes+1000)

	// Anything that is not agy's own step output is left alone.
	secret := filepath.Join(root, "secret.txt")
	require.NoError(t, os.WriteFile(secret, []byte("secret"), 0o600))
	for _, out := range []string{
		"plain text",
		"see " + fileURI(stored),
		fileURI(secret),
		fileURI(root) + "/.gemini/antigravity-cli/brain/x/.system_generated/steps/7/../../../../../../secret.txt",
		fileURI(filepath.Join(filepath.Dir(step), "99", "output.txt")),
	} {
		assert.Equal(t, out, resolveToolOutput(out))
	}
}

func TestResolveToolOutput_EncodedAndTraversal(t *testing.T) {
	root := t.TempDir()
	step := filepath.Join(root, "with space", ".gemini", "antigravity-cli", "brain", "5c98191b-ff1f", ".system_generated", "steps", "7")
	require.NoError(t, os.MkdirAll(step, 0o755))
	stored := filepath.Join(step, "output.txt")
	require.NoError(t, os.WriteFile(stored, []byte("spaced body"), 0o600))

	// A percent-encoded URI (space → %20) still resolves to the file.
	encoded := strings.ReplaceAll(fileURI(stored), " ", "%20")
	assert.Equal(t, "spaced body", resolveToolOutput(encoded))

	// A traversal that still ends in the expected suffix must not be opened.
	for _, out := range []string{
		fileURI(root) + "/sub/../with space/.gemini/antigravity-cli/brain/5c98191b-ff1f/.system_generated/steps/7/output.txt",
		fileURI(root) + `/sub\..\with space/.gemini/antigravity-cli/brain/5c98191b-ff1f/.system_generated/steps/7/output.txt`,
		strings.ReplaceAll(fileURI(root)+"/sub/../with space/.gemini/antigravity-cli/brain/5c98191b-ff1f/.system_generated/steps/7/output.txt", " ", "%20"),
	} {
		assert.Equal(t, out, resolveToolOutput(out), "traversal links must be left alone")
	}
}

func TestPresentStoredToolCall(t *testing.T) {
	cases := []struct{ name, stored, input, output, wantInput, wantOutput string }{
		{"edit", "Edit", `{"Path":"a","Target":"b","Replacement":"B"}`, "{}", `{"file_path":"a","old_string":"b","new_string":"B"}`, ""},
		{"write stored as an edit", "Edit", `{"Path":"a","Content":"new"}`, "{}", `{"file_path":"a","new_string":"new"}`, ""},
		{"already canonical", "Write", `{"file_path":"a","content":"new"}`, "", `{"file_path":"a","content":"new"}`, ""},
		{"mcp arguments are not agy's", "mcp__s__t", `{"Path":"a"}`, "ok", `{"Path":"a"}`, "ok"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in, out := ai.PresentStoredToolCall("antigravity", c.stored, json.RawMessage(c.input), c.output)
			assert.JSONEq(t, c.wantInput, string(in))
			assert.Equal(t, c.wantOutput, out)
		})
	}
	in, out := ai.PresentStoredToolCall("claude", "Edit", json.RawMessage(`{"Path":"a","Target":"b"}`), "{}")
	assert.JSONEq(t, `{"Path":"a","Target":"b"}`, string(in), "other backends are untouched")
	assert.Equal(t, "{}", out)
}
