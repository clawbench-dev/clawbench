package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"clawbench/internal/version"
)

// Run 以 stdio 传输跑 MCP 服务端，阻塞到 ctx 取消或对端关闭管道。
//
// 注意：stdio 模式下 stdout 就是协议通道，任何日志都必须写 stderr。
// 这里用的 slog 默认 handler 输出到 stderr，不要改成 stdout。
//
// agentID 是「这个子进程是给哪个专家用的」，来自启动命令的 --agent-id。
// 空值表示没有身份（测试里直接构造的进程、手跑的子进程），回调主进程时不发
// 身份头，主进程按「不是任何专家」处理。
//
// sessionID 是「这个子进程是给哪个会话用的」，来自启动命令的 --session-id
// （外部 CLI 一个会话一个进程）。空值表示不知道会话：回调主进程时不发会话头，
// 需要会话归属的操作（需确认卡）按「归不到」拒绝，不猜。
func Run(ctx context.Context, dataDir, agentID, sessionID string) error {
	tf, err := ReadTokenFile(dataDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("找不到 MCP 令牌文件 %s：请先启动 ClawBench 主服务", TokenPath(dataDir))
		}
		return fmt.Errorf("启动 MCP 服务端失败：%w", err)
	}

	// 工具级开关：只注册启用的工具，没启用的对模型完全不存在。
	// 文件不存在时按默认值（全部启用）创建；读失败直接报错，
	// 不悄悄退回默认值。
	enabled, err := LoadEnabled(dataDir)
	if err != nil {
		return fmt.Errorf("读取 MCP 工具开关失败：%w", err)
	}

	gw := NewGateway(tf.BaseURL, dataDir, agentID, sessionID)
	filterDelegateTools(ctx, gw, enabled)

	srv := newServer(&mcp.Implementation{
		Name:    "clawbench",
		Version: version.Get(),
	})
	registerAll(srv, gw, enabled)

	slog.Info("mcp-server: 已启动", "base_url", tf.BaseURL, "project", gw.Project(), "tools", len(enabled))
	return srv.Run(ctx, &mcp.StdioTransport{})
}
