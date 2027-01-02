package antigravity

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strings"

	acp "github.com/coder/acp-go-sdk"

	"clawbench/internal/ai"
)

// ---------------------------------------------------------------------------
// Antigravity tool frames → canonical tool names and input fields
// ---------------------------------------------------------------------------
//
// agy names its arguments in PascalCase (Path, Target, CommandLine, …) and puts
// a label, not the tool name, in the title: "File a.txt", "MCP Tool small", or
// for a shell command the command itself. The generic mapper therefore produced
// blank diffs, and called the command `Write-Output hi` a file write.
//
// Shapes below were captured from agy 1.6.7. The tool is recognized by its
// argument names rather than the frame's `name`, so the same mapping also reads
// records stored before it existed, which kept the arguments but not that name.

// canonicalToolInput implements ai.ACPBehavior.CanonicalToolInput.
func canonicalToolInput(raw json.RawMessage) (string, json.RawMessage, bool) {
	var in map[string]any
	if json.Unmarshal(raw, &in) != nil || len(in) == 0 {
		return "", nil, false
	}
	name := canonicalize(in)
	if name == "" {
		return "", nil, false
	}
	if args, ok := in["Arguments"]; ok && strings.HasPrefix(name, "mcp__") {
		// The server and tool are in the name now; show the call's own arguments.
		in, _ = args.(map[string]any)
		if in == nil {
			in = map[string]any{}
		}
	}
	out, err := json.Marshal(in)
	if err != nil {
		return "", nil, false
	}
	return name, out, true
}

// canonicalize renames in's fields in place and returns the canonical tool
// name, or "" (fields untouched) for a tool that needs no mapping.
//
//nolint:gocyclo // one flat case per agy tool; splitting the table would hide which argument sets are distinguished
func canonicalize(in map[string]any) string {
	has := func(key string) bool { _, ok := in[key]; return ok }
	switch {
	case has("CommandLine"):
		rename(in, "CommandLine", "command")
		rename(in, "Cwd", "workdir")
		rename(in, "IsDaemon", "run_in_background")
		return "Bash"
	case has("ServerName") && has("ToolName"):
		server, _ := in["ServerName"].(string)
		tool, _ := in["ToolName"].(string)
		if server == "" || tool == "" {
			return ""
		}
		return "mcp__" + server + "__" + tool
	case has("Path") && (has("Target") || has("Replacement") || has("Edits")):
		rename(in, "Path", "file_path")
		canonicalizeEdit(in)
		for _, edit := range objects(in["Edits"]) {
			canonicalizeEdit(edit)
		}
		rename(in, "Edits", "edits")
		return "Edit"
	case has("Path") && has("Content"):
		rename(in, "Path", "file_path")
		rename(in, "Content", "content")
		rename(in, "Append", "append")
		rename(in, "Overwrite", "overwrite")
		return "Write"
	case has("Path"):
		rename(in, "Path", "file_path")
		start, hasStart := in["StartLine"].(float64)
		if end, ok := in["EndLine"].(float64); ok && hasStart && end >= start {
			delete(in, "EndLine")
			in["limit"] = end - start + 1
		}
		rename(in, "StartLine", "offset")
		return "Read"
	case has("steps"):
		return canonicalizeSteps(in)
	case has("TypeName") && has("Prompt"):
		rename(in, "TypeName", "subagent_type")
		rename(in, "Prompt", "prompt")
		rename(in, "Role", "description")
		rename(in, "Model", "model")
		return "Agent"
	case has("query"):
		// agy has no local search tool: `query` only occurs on search_web.
		return "WebSearch"
	}
	return ""
}

func canonicalizeSteps(in map[string]any) string {
	if _, ok := in["steps"].([]any); !ok {
		return ""
	}
	for _, step := range objects(in["steps"]) {
		rename(step, "title", "content")
		if step["status"] == "done" {
			step["status"] = "completed"
		}
	}
	rename(in, "steps", "todos")
	return "TodoWrite"
}

// objects returns the JSON objects of an array value, skipping anything else.
func objects(v any) []map[string]any {
	items, _ := v.([]any)
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if m, ok := item.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func canonicalizeEdit(edit map[string]any) {
	rename(edit, "Target", "old_string")
	rename(edit, "Replacement", "new_string")
}

func rename(m map[string]any, from, to string) {
	if v, ok := m[from]; ok {
		delete(m, from)
		m[to] = v
	}
}

func parseToolCall(tc acp.SessionUpdateToolCall) *ai.ToolCall {
	if name, input, ok := canonicalToolInput(tc.RawInput); ok {
		return &ai.ToolCall{ID: string(tc.ToolCallId), Name: name, Input: string(input)}
	}
	tool := &ai.ToolCall{
		ID:   string(tc.ToolCallId),
		Name: ai.ExtractToolName(tc.Title, tc.Kind, backendID, string(tc.ToolCallId)),
	}
	ai.ResolveACPToolInput(tc, tool, ai.GenericACPRemaps)
	return tool
}

func parseToolCallUpdate(tcu acp.SessionToolCallUpdate) *ai.ToolCall {
	tool := &ai.ToolCall{ID: string(tcu.ToolCallId)}
	ai.MapToolCallStatus(tcu.Status.Ptr(), tool)
	raw, _ := tcu.RawInput.Value()
	if name, input, ok := canonicalToolInput(raw); ok {
		tool.Name, tool.Input = name, string(input)
	} else {
		ai.MapToolCallInput(tcu, tool, backendID)
		ai.MapToolCallName(tcu, tool, backendID)
	}
	if tool.Done {
		ai.MapToolCallOutput(tcu, tool)
		tool.Output = resolveToolOutput(tool.Output)
	}
	return tool
}

// storedOutputURI matches the file agy writes an oversized MCP result to. The
// frame then carries only this link. The pattern is exact on purpose: the link
// comes from the agent, and nothing but agy's own step output may be read
// through it.
var storedOutputURI = regexp.MustCompile(
	`^file://(/[^\x00-\x1f]*/\.gemini/antigravity[\w-]*/brain/[\w-]+/\.system_generated/steps/\d+/output\.txt)$`)

// storedOutputPath validates the link and turns it into a local path. It decodes
// the URI (agy may percent-encode spaces/non-ASCII) and rejects any ".." segment
// on either slash style, so the link cannot walk out of the step's directory.
func storedOutputPath(output string) (string, bool) {
	m := storedOutputURI.FindStringSubmatch(strings.TrimSpace(output))
	if len(m) != 2 {
		return "", false
	}
	path := m[1]
	if decoded, err := url.PathUnescape(path); err == nil {
		path = decoded
	}
	if strings.ContainsRune(path, '\x00') {
		return "", false
	}
	for _, seg := range strings.FieldsFunc(strings.ReplaceAll(path, "\\", "/"), func(r rune) bool { return r == '/' }) {
		if seg == ".." {
			return "", false
		}
	}
	if len(path) > 2 && path[2] == ':' {
		path = path[1:] // "/C:/…" → "C:/…"
	}
	return path, true
}

// resolveToolOutput implements ai.ACPBehavior.ResolveToolOutput: it replaces a
// link to a stored MCP result with the result. The link is kept when the file is
// gone, so the user still learns where the output went.
func resolveToolOutput(output string) string {
	path, ok := storedOutputPath(output)
	if !ok {
		return output
	}
	f, err := os.Open(path)
	if err != nil {
		return output
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return output
	}
	body, err := io.ReadAll(io.LimitReader(f, ai.MaxToolOutputBytes))
	if err != nil {
		return output
	}
	text := strings.ToValidUTF8(string(body), "")
	if info.Size() > int64(len(body)) {
		text += fmt.Sprintf("\n[truncated: original %d bytes, full output: %s]", info.Size(), path)
	}
	return text
}
