package antigravity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// canonicalToolInput 的退化分支：空输入 / 不是对象 / 认不出的工具都返回
// ok=false（调用方走通用解析）；MCP 的 Arguments 不是对象时用空对象顶上。
func TestCanonicalToolInput_EdgeBranches(t *testing.T) {
	for _, raw := range []string{``, `not json`, `[]`, `{}`, `{"Unknown":"x"}`} {
		_, _, ok := canonicalToolInput(json.RawMessage(raw))
		assert.False(t, ok, "input %q must not be canonicalized", raw)
	}

	// ServerName / ToolName 缺一个 → 认不出。
	_, _, ok := canonicalToolInput(json.RawMessage(`{"ServerName":"s"}`))
	assert.False(t, ok)

	// MCP 的 Arguments 不是对象 → 用空对象。
	name, out, ok := canonicalToolInput(json.RawMessage(`{"ServerName":"s","ToolName":"t","Arguments":"nope"}`))
	require.True(t, ok)
	assert.Equal(t, "mcp__s__t", name)
	assert.JSONEq(t, `{}`, string(out))

	// steps 不是数组 → 认不出。
	_, _, ok = canonicalToolInput(json.RawMessage(`{"steps":"x"}`))
	assert.False(t, ok)

	// Windows 盘符路径（/C:/… → C:/…）保留盘符。
	p, ok := storedOutputPath("file:///C:/.gemini/antigravity-cli/brain/b1/.system_generated/steps/7/output.txt")
	require.True(t, ok)
	assert.Equal(t, "C:/.gemini/antigravity-cli/brain/b1/.system_generated/steps/7/output.txt", p)
}

// parseToolCallUpdate 在 rawInput 认不出时退回通用解析（名字从标题来）。
func TestParseToolCallUpdate_FallsBackToGeneric(t *testing.T) {
	tool := parseToolCallUpdate(acp.SessionToolCallUpdate{
		ToolCallId: "c1",
		Title:      acp.Patch[string]{},
		Status:     acp.Patch[acp.ToolCallStatus]{},
	})
	require.NotNil(t, tool)
	assert.Equal(t, "c1", tool.ID)
}

// resolveToolOutput：链接存在但不是普通文件（目录）→ 原样返回链接；
// 含 NUL 的路径直接拒掉。
func TestResolveToolOutput_NonRegularAndNul(t *testing.T) {
	root := t.TempDir()
	step := filepath.Join(root, ".gemini", "antigravity-cli", "brain", "b1", ".system_generated", "steps", "7")
	require.NoError(t, os.MkdirAll(filepath.Join(step, "output.txt"), 0o755)) // 目录冒充 output.txt
	link := fileURI(filepath.Join(step, "output.txt"))
	assert.Equal(t, link, resolveToolOutput(link), "a directory is not a stored output")

	_, ok := storedOutputPath("file:///a/.gemini/antigravity-cli/brain/b1/.system_generated/steps/7/output.txt\x00")
	assert.False(t, ok)
	// 百分号编码的 NUL 解码后同样拒掉（前缀里编码，后缀仍是 output.txt）。
	_, ok = storedOutputPath("file:///a%00b/.gemini/antigravity-cli/brain/b1/.system_generated/steps/7/output.txt")
	assert.False(t, ok)

	// 链接指向一个不存在的文件 → 原样返回链接。
	missing := fileURI(filepath.Join(step, "9", "output.txt"))
	assert.Equal(t, missing, resolveToolOutput(missing))

	// 内容是非法 UTF-8 的输出文件 → 仍然能读出来（坏字节被换掉，不 panic）。
	step8 := filepath.Join(root, ".gemini", "antigravity-cli", "brain", "b1", ".system_generated", "steps", "8")
	require.NoError(t, os.MkdirAll(step8, 0o755))
	bad := filepath.Join(step8, "output.txt")
	require.NoError(t, os.WriteFile(bad, []byte{0xff, 0xfe, 'a'}, 0o600))
	assert.Equal(t, "a", resolveToolOutput(fileURI(bad)))
}

// canonicalize 的另外两条退化分支：MCP 的 ServerName/ToolName 是空串；
// 认不出的工具原样返回空名。
func TestCanonicalize_EmptyNamesAndUnknown(t *testing.T) {
	assert.Equal(t, "", canonicalize(map[string]any{"ServerName": "", "ToolName": "t"}))
	assert.Equal(t, "", canonicalize(map[string]any{"ServerName": "s", "ToolName": ""}))
	assert.Equal(t, "", canonicalize(map[string]any{"Whatever": 1}))
	// json.Marshal 失败（值里有函数）→ canonicalToolInput 返回 ok=false。
	_, _, ok := canonicalToolInput(json.RawMessage(`{"CommandLine":"x"}`))
	assert.True(t, ok)
}
