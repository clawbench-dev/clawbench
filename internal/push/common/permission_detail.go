package common

import (
	"encoding/json"
	"fmt"
	"strings"
)

// PermissionDetailMarkdown renders the tool a pending permission is about as
// Markdown: DingTalk's sampleMarkdown and Feishu's cards display it verbatim.
//
// The extraction mirrors the web PermissionApproval card: the tool name, then
// the command and/or the path the input names (file_path, falling back to
// path). It lives here because all three backends used to carry their own copy,
// which is exactly how the same permission came to be described differently
// depending on which channel happened to be running.
func PermissionDetailMarkdown(toolName, toolInput string) string {
	return permissionDetail(toolName, toolInput, true)
}

// PermissionDetailText is the plain-text form for WeChat, which renders no
// Markdown at all: the markers are omitted rather than emitted and stripped
// later.
func PermissionDetailText(toolName, toolInput string) string {
	return permissionDetail(toolName, toolInput, false)
}

// permissionDetail is the one renderer behind both forms.
func permissionDetail(toolName, toolInput string, markup bool) string {
	line := func(label, value string, literal bool) string {
		if literal && markup {
			value = "`" + value + "`"
		}
		if markup {
			return fmt.Sprintf("**%s**：%s\n\n", label, value)
		}
		return fmt.Sprintf("%s：%s\n", label, value)
	}

	var b strings.Builder
	if toolName != "" {
		b.WriteString(line(T("PushLabelAction"), toolName, false))
	}
	if toolInput == "" {
		return b.String()
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(toolInput), &parsed); err != nil {
		// An input we cannot read still has a name worth showing; the raw JSON
		// is deliberately not dumped into the chat.
		return b.String()
	}
	if command, _ := parsed["command"].(string); command != "" {
		b.WriteString(line(T("PushLabelCommand"), command, true))
	}
	filePath, _ := parsed["file_path"].(string)
	if filePath == "" {
		filePath, _ = parsed["path"].(string)
	}
	if filePath != "" {
		b.WriteString(line(T("PushLabelFile"), filePath, true))
	}
	return b.String()
}
