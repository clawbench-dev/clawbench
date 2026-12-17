package mcpserver

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// 调用方标识的回归测试：内置智能体每次调 MCP 工具都会把当前对话与智能体
// 编号塞进参数（internal/agentcore/mcptools/tool.go 的 withCallerContext）。
// 内置工具的参数 schema 默认 additionalProperties: false，所以这两个键会让
// **每一次**调用都在校验阶段被拒（49 个工具全部失效）。这组测试钉住：带上
// 这两个键照样能调，而且工具能从 context 里拿到它们。

type callerProbeArgs struct {
	Value string `json:"value,omitempty"`
}

func connectCallerProbe(t *testing.T) *mcp.ClientSession {
	t.Helper()
	srv := newServer(&mcp.Implementation{Name: "probe", Version: "0"})
	mcp.AddTool(srv, &mcp.Tool{Name: "probe", Description: "probe"},
		func(ctx context.Context, _ *mcp.CallToolRequest, in callerProbeArgs) (*mcp.CallToolResult, any, error) {
			info := callerFromContext(ctx)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{
				Text: info.sessionID + "|" + info.agentID + "|" + in.Value,
			}}}, nil, nil
		})
	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	go func() { _ = srv.Run(ctx, st) }()
	client := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "0"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func probeText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	require.False(t, res.IsError, "tool must not fail: %v", res.Content)
	require.NotEmpty(t, res.Content)
	tc, ok := res.Content[0].(*mcp.TextContent)
	require.True(t, ok)
	return tc.Text
}

// TestCallerKeysAreStrippedNotRejected 是这次修复的核心：两个隐藏键不再让
// 参数校验失败，值还进了 context。
func TestCallerKeysAreStrippedNotRejected(t *testing.T) {
	cs := connectCallerProbe(t)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "probe",
		Arguments: map[string]any{
			"value":                "kept",
			"clawbench_session_id": "sess-1",
			"clawbench_agent_id":   "ag-2",
		},
	})
	require.NoError(t, err)
	require.Equal(t, "sess-1|ag-2|kept", probeText(t, res), "调用方标识要进 context，业务参数不能丢")
}

// TestCallerKeysAbsentStillWork：不带这两个键（外部 CLI、后台回合）照常工作。
func TestCallerKeysAbsentStillWork(t *testing.T) {
	cs := connectCallerProbe(t)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "probe",
		Arguments: map[string]any{"value": "plain"},
	})
	require.NoError(t, err)
	require.Equal(t, "||plain", probeText(t, res))
}

// TestCallerKeysOnlyStillWork：只带一个键也能调（空会话或空智能体是正常情况）。
func TestCallerKeysOnlyStillWork(t *testing.T) {
	cs := connectCallerProbe(t)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "probe",
		Arguments: map[string]any{"clawbench_session_id": "sess-9"},
	})
	require.NoError(t, err)
	require.Equal(t, "sess-9||", probeText(t, res))
}

func TestStripCallerKeys(t *testing.T) {
	t.Run("两个键都摘掉", func(t *testing.T) {
		out, info := stripCallerKeys(json.RawMessage(`{"a":1,"clawbench_session_id":"s","clawbench_agent_id":"g"}`))
		require.Equal(t, "s", info.sessionID)
		require.Equal(t, "g", info.agentID)
		var m map[string]any
		require.NoError(t, json.Unmarshal(out, &m))
		require.Equal(t, map[string]any{"a": float64(1)}, m)
	})
	t.Run("没有这两个键时原样返回", func(t *testing.T) {
		raw := json.RawMessage(`{"a":1}`)
		out, info := stripCallerKeys(raw)
		require.Equal(t, string(raw), string(out))
		require.Empty(t, info.sessionID)
	})
	t.Run("空参数原样返回", func(t *testing.T) {
		out, info := stripCallerKeys(nil)
		require.Nil(t, out)
		require.Empty(t, info.sessionID)
	})
	t.Run("非法 JSON 原样返回", func(t *testing.T) {
		raw := json.RawMessage(`{oops`)
		out, info := stripCallerKeys(raw)
		require.Equal(t, string(raw), string(out))
		require.Empty(t, info.sessionID)
	})
	t.Run("非字符串值当作空", func(t *testing.T) {
		out, info := stripCallerKeys(json.RawMessage(`{"clawbench_session_id":123,"a":1}`))
		require.Empty(t, info.sessionID)
		var m map[string]any
		require.NoError(t, json.Unmarshal(out, &m))
		require.NotContains(t, m, "clawbench_session_id", "无论值是什么都要摘掉，否则校验照样失败")
	})
}
