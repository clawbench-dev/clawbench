package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

// 记忆工具的测试：走真实 SDK server + 假主进程，钉住「写什么、发去哪、
// 什么该被拒」。

// memoryHost 是 /api/self-improve/memory 的假主进程。
type memoryHost struct {
	global   []map[string]any
	project  []map[string]any
	posted   []map[string]any
	deletes  []string
	lastBody map[string]any
}

func newMemoryToolServer(t *testing.T, host *memoryHost) *mcp.ClientSession {
	t.Helper()
	gw, _ := newTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/self-improve/memory" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"global":  host.global,
				"project": host.project,
			})
		case r.URL.Path == "/api/self-improve/memory" && r.Method == http.MethodPost:
			var body map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			host.posted = append(host.posted, body)
			host.lastBody = body
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "mem-20261217-abcd", "subject": body["subject"], "content": body["content"],
			})
		case strings.HasPrefix(r.URL.Path, "/api/self-improve/memory/") && r.Method == http.MethodDelete:
			host.deletes = append(host.deletes, r.URL.RequestURI())
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"no route"}`))
		}
	})
	// 用带调用方标识中间件的 server，与生产一致（Run 里就是这么建的）。
	srv := newServer(&mcp.Implementation{Name: "clawbench", Version: "test"})
	toolsMemory(srv, gw)
	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	go func() { _ = srv.Run(ctx, st) }()
	client := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "0"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func liveMemoryRow(id, subject, content string) map[string]any {
	return map[string]any{
		"id": id, "kind": "fact", "subject": subject, "content": content,
		"confirmed_count": 2, "status": "applied",
	}
}

func TestMemoryListFiltersDeletedEntries(t *testing.T) {
	host := &memoryHost{
		global: []map[string]any{
			liveMemoryRow("g1", "主服务端口", "20000 是主服务端口"),
			{
				"id": "g2", "kind": "fact", "subject": "旧的", "content": "x", "status": "deleted",
				"archived_at": "2026-12-17T00:00:00Z",
			},
		},
		project: []map[string]any{
			liveMemoryRow("p1", "产物目录", "产物必须叫 .clawbench-web/"),
			{
				"id": "p2", "kind": "fact", "subject": "被合并的", "content": "y", "status": "applied",
				"merged_into": "p1",
			},
		},
	}
	cs := newMemoryToolServer(t, host)

	out := callOK(t, cs, "memory_list", nil)
	global := out["global"].([]any)
	project := out["project"].([]any)
	require.Len(t, global, 1, "已删除的条目不该给模型看")
	require.Equal(t, "g1", global[0].(map[string]any)["id"])
	require.Len(t, project, 1, "被合并的条目不该给模型看")
	require.Equal(t, "p1", project[0].(map[string]any)["id"])
}

// 写入：内置智能体带的对话编号自动成为记忆的来源；业务字段原样发出。
func TestMemoryWriteAddUsesCallerSessionAsSource(t *testing.T) {
	host := &memoryHost{}
	cs := newMemoryToolServer(t, host)

	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "memory_write",
		Arguments: map[string]any{
			"action":  "add",
			"kind":    "preference",
			"subject": "测试命令",
			"content": "单包测试用 go test ./internal/xxx/",
			"quote":   "就用 go test 单包跑",
			// 内置智能体注入的隐藏参数（会被中间件摘掉）
			"clawbench_session_id": "sess-1",
			"clawbench_agent_id":   "ag-2",
		},
	})
	require.NoError(t, err)
	require.False(t, res.IsError, "写入不该失败: %v", res.Content)
	out := decodeForTest(t, res)
	require.True(t, out["ok"].(bool))
	require.Equal(t, "mem-20261217-abcd", out["id"])

	require.Len(t, host.posted, 1)
	sent := host.posted[0]
	require.Equal(t, "project", sent["scope"], "作用域固定为当前项目，模型不能挑 global")
	require.Equal(t, "preference", sent["kind"])
	require.Equal(t, "测试命令", sent["subject"])
	require.Equal(t, "单包测试用 go test ./internal/xxx/", sent["content"])
	require.Equal(t, "就用 go test 单包跑", sent["quote"])
	require.Equal(t, "sess-1", sent["session_id"], "对话编号从调用方标识里来")
	require.NotContains(t, sent, "clawbench_session_id", "隐藏参数不能原样转发给主进程")
}

// 没带对话编号时（外部 CLI），必须由模型自己给用户原话作为出处。
func TestMemoryWriteAddRequiresASource(t *testing.T) {
	host := &memoryHost{}
	cs := newMemoryToolServer(t, host)

	msg := callErr(t, cs, "memory_write", map[string]any{
		"action": "add", "subject": "t", "content": "一句话",
	})
	require.Contains(t, msg, "quote")
	require.Empty(t, host.posted, "缺来源不能发请求")
}

// 限长：一句话超过 80 字本地就挡，省一次往返。
func TestMemoryWriteAddRefusesOverlong(t *testing.T) {
	host := &memoryHost{}
	cs := newMemoryToolServer(t, host)

	msg := callErr(t, cs, "memory_write", map[string]any{
		"action": "add", "subject": "t", "quote": "q",
		"content": strings.Repeat("字", model.MaxMemoryContentRunes+1),
	})
	require.Contains(t, msg, "80")
	require.Empty(t, host.posted)

	msg = callErr(t, cs, "memory_write", map[string]any{
		"action": "add", "content": "x", "quote": "q",
	})
	require.Contains(t, msg, "subject")
}

// 归档：走 DELETE，并声明是 AI 删的（面板上据此标「AI 删除的」）。
func TestMemoryWriteArchiveDeclaresAIDeleter(t *testing.T) {
	host := &memoryHost{}
	cs := newMemoryToolServer(t, host)

	out := callOK(t, cs, "memory_write", map[string]any{
		"action": "archive", "id": "mem-1", "reason": "过时了",
	})
	require.True(t, out["ok"].(bool))
	require.Len(t, host.deletes, 1)
	require.Contains(t, host.deletes[0], "/api/self-improve/memory/mem-1")
	require.Contains(t, host.deletes[0], "deleted_by=ai")
	require.Contains(t, host.deletes[0], "reason=")
}

func TestMemoryWriteArchiveRequiresID(t *testing.T) {
	host := &memoryHost{}
	cs := newMemoryToolServer(t, host)
	msg := callErr(t, cs, "memory_write", map[string]any{"action": "archive"})
	require.Contains(t, msg, "id")
	require.Empty(t, host.deletes)
}

func TestMemoryWriteUnknownAction(t *testing.T) {
	host := &memoryHost{}
	cs := newMemoryToolServer(t, host)
	msg := callErr(t, cs, "memory_write", map[string]any{"action": "delete"})
	require.Contains(t, msg, "unknown action")
}

// list 已经从 memory_write 里拿掉了：查看记忆统一走 memory_list，两个入口
// 说同一件事只会让模型挑错。这条反向断言钉住它不许回来。
func TestMemoryWriteHasNoListAction(t *testing.T) {
	host := &memoryHost{}
	cs := newMemoryToolServer(t, host)
	msg := callErr(t, cs, "memory_write", map[string]any{"action": "list"})
	require.Contains(t, msg, "unknown action")
	require.Contains(t, msg, "memory_list", "拒绝的话要指对地方")
}

// 主进程的拒绝要原样转达：模型据此知道是太长、满员还是含敏感内容。
func TestMemoryWriteRelaysServerRefusal(t *testing.T) {
	gw, _ := newTestGateway(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"这条记忆里含有敏感内容（api-key），已拒绝"}`))
	})
	srv := newServer(&mcp.Implementation{Name: "clawbench", Version: "test"})
	toolsMemory(srv, gw)
	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	go func() { _ = srv.Run(ctx, st) }()
	client := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "0"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })

	msg := callErr(t, cs, "memory_write", map[string]any{
		"action": "add", "subject": "t", "content": "x", "quote": "q",
	})
	require.Contains(t, msg, "敏感内容")
}

// memoryGatewayErr 把主进程的 400 / 409 / 404 翻成模型能据此改写的提示：
// 每一句都要指对「为什么被拒、下一步做什么」，而不是一句「请求失败」。
func TestMemoryGatewayErrMessages(t *testing.T) {
	t.Run("400：原话转达", func(t *testing.T) {
		err := memoryGatewayErr(&GatewayError{Status: http.StatusBadRequest, Message: "内容太长"})
		require.Contains(t, err.Error(), "内容太长")
	})

	t.Run("409 SelfImproveDisabled：指向设置页的开关", func(t *testing.T) {
		err := memoryGatewayErr(&GatewayError{Status: http.StatusConflict, Message: "SelfImproveDisabled"})
		require.Contains(t, err.Error(), "turned off")
		require.Contains(t, err.Error(), "Settings")
	})

	t.Run("409 其它：容量满", func(t *testing.T) {
		err := memoryGatewayErr(&GatewayError{Status: http.StatusConflict, Message: "limit reached"})
		require.Contains(t, err.Error(), "memory store refused")
		require.Contains(t, err.Error(), "limit reached")
	})

	t.Run("404：没有这条记忆", func(t *testing.T) {
		err := memoryGatewayErr(&GatewayError{Status: http.StatusNotFound, Message: "MemoryNotFound"})
		require.Contains(t, err.Error(), "no such memory")
	})

	t.Run("包装过的 GatewayError 也要认出来", func(t *testing.T) {
		// errors.As 而非类型断言：否则 fmt.Errorf 包一层就退化成「原样返回」。
		wrapped := fmt.Errorf("wrapped: %w", &GatewayError{Status: http.StatusConflict, Message: "SelfImproveDisabled"})
		err := memoryGatewayErr(wrapped)
		require.Contains(t, err.Error(), "turned off")
	})

	t.Run("其它错误原样返回", func(t *testing.T) {
		base := errors.New("boom")
		require.ErrorIs(t, memoryGatewayErr(base), base)
	})
}
