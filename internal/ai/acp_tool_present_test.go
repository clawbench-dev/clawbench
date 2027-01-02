package ai

import (
	"encoding/json"
	"strings"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// PresentStoredToolCall 把库里存的旧工具调用记录翻成渲染器认的规范字段。
// 没有 behavior 的后端原样返回；有 behavior 的按钩子改输入 / 输出；MCP 调用
// 的输入是 MCP 自己的词汇，不能按智能体格式改。
func TestPresentStoredToolCall(t *testing.T) {
	orig := LookupACPBehaviorFn
	t.Cleanup(func() { LookupACPBehaviorFn = orig })

	// 没有 behavior 的后端：原样返回。
	LookupACPBehaviorFn = nil
	in, out := PresentStoredToolCall("plain", "Edit", json.RawMessage(`{"a":1}`), "{}")
	assert.JSONEq(t, `{"a":1}`, string(in))
	assert.Equal(t, "{}", out)

	// 注入一个带全部三个钩子的 behavior。
	LookupACPBehaviorFn = func(backend string) *ACPBehavior {
		if backend != "fake" {
			return nil
		}
		return &ACPBehavior{
			CanonicalToolInput: func(raw json.RawMessage) (string, json.RawMessage, bool) {
				var m map[string]any
				if json.Unmarshal(raw, &m) != nil {
					return "", nil, false
				}
				if _, ok := m["Path"]; ok {
					// 模拟 Antigravity：把 Path/Content 翻成规范字段，Write 认作 Write。
					m["file_path"] = m["Path"]
					delete(m, "Path")
					if c, ok := m["Content"]; ok {
						m["content"] = c
						delete(m, "Content")
					}
					b, _ := json.Marshal(m)
					if _, ok := m["content"]; ok {
						return "Write", b, true
					}
					return "Edit", b, true
				}
				return "", nil, false
			},
			ResolveToolOutput: func(output string) string {
				return strings.ReplaceAll(output, "link", "real")
			},
		}
	}

	// Edit 名 + Write 规范名 → 输入被改写成编辑形状（content → new_string）。
	in, out = PresentStoredToolCall("fake", "Edit", json.RawMessage(`{"Path":"a","Content":"new"}`), "{}")
	assert.JSONEq(t, `{"file_path":"a","new_string":"new"}`, string(in))
	assert.Equal(t, "", out, "空的 {} 输出按无输出处理")

	// Edit 名 + Edit 规范名 → 直接换字段，不再改形状。
	in, _ = PresentStoredToolCall("fake", "Edit", json.RawMessage(`{"Path":"a"}`), "")
	assert.JSONEq(t, `{"file_path":"a"}`, string(in))

	// MCP 调用：输入是 MCP 自己的词汇，不调 CanonicalToolInput；输出照常解析。
	in, out = PresentStoredToolCall("fake", "mcp__s__t", json.RawMessage(`{"Path":"a"}`), "link")
	assert.JSONEq(t, `{"Path":"a"}`, string(in))
	assert.Equal(t, "real", out)

	// 认不出的输入 → 不改。
	in, _ = PresentStoredToolCall("fake", "Edit", json.RawMessage(`{"x":1}`), "")
	assert.JSONEq(t, `{"x":1}`, string(in))
}

// writeInputAsEdit 把 Write 的 content 挪成编辑的 new_string。
func TestWriteInputAsEdit(t *testing.T) {
	got := writeInputAsEdit(json.RawMessage(`{"file_path":"a","content":"hi"}`))
	assert.JSONEq(t, `{"file_path":"a","new_string":"hi"}`, string(got))

	// 不是 JSON 对象 → 原样返回。
	raw := json.RawMessage(`not json`)
	assert.Equal(t, string(raw), string(writeInputAsEdit(raw)))
}

// mapACPToolCall / mapACPToolCallUpdate 的委派路径：有 behavior 的走 behavior 的
// 解析钩子，没有的走通用解析。
func TestParseACPToolCallRouting(t *testing.T) {
	orig := LookupACPBehaviorFn
	t.Cleanup(func() { LookupACPBehaviorFn = orig })

	LookupACPBehaviorFn = func(backend string) *ACPBehavior {
		if backend != "custom" {
			return nil
		}
		return &ACPBehavior{
			ParseToolCall: func(tc acp.SessionUpdateToolCall) *ToolCall {
				return &ToolCall{ID: string(tc.ToolCallId), Name: "CustomCall"}
			},
			ParseToolCallUpdate: func(tcu acp.SessionToolCallUpdate) *ToolCall {
				return &ToolCall{ID: string(tcu.ToolCallId), Name: "CustomUpdate"}
			},
		}
	}

	require.Equal(t, "CustomCall", parseACPToolCall("custom", acp.SessionUpdateToolCall{ToolCallId: "c1"}).Name)
	require.Equal(t, "CustomUpdate", parseACPToolCallUpdate("custom", acp.SessionToolCallUpdate{ToolCallId: "c1"}).Name)

	// 没有 behavior 的后端走通用解析：从标题拿到名字。
	generic := parseACPToolCall("generic", acp.SessionUpdateToolCall{ToolCallId: "c2", Title: "Read", Kind: acp.ToolKindRead})
	require.NotNil(t, generic)
	require.Equal(t, "c2", generic.ID)
}
