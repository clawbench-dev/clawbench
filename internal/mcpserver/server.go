package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	userguide "clawbench/docs/user-guide"
	"clawbench/internal/version"
)

// Run 以 stdio 传输跑 MCP 服务端，阻塞到 ctx 取消或对端关闭管道。
//
// 注意：stdio 模式下 stdout 就是协议通道，任何日志都必须写 stderr。
// 这里用的 slog 默认 handler 输出到 stderr，不要改成 stdout。
func Run(ctx context.Context, dataDir string) error {
	tf, err := ReadTokenFile(dataDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("找不到 MCP 令牌文件 %s：请先启动 ClawBench 主服务", TokenPath(dataDir))
		}
		return fmt.Errorf("启动 MCP 服务端失败：%w", err)
	}

	// 手册目录：主进程启动时已提取到 {dataDir}/user-guide/<version>/，
	// 子进程只定位、不提取（Extract 会删目录重写，与主进程同时跑会互删）。
	// 定位失败不致命：只有 read_user_guide 会因此报「未提取」，其余工具照常。
	if dir, locErr := userguide.Locate(dataDir, version.Get()); locErr != nil {
		slog.Warn("mcp-server: 用户手册不可用", "err", locErr)
	} else {
		userguide.SetDir(dir)
	}

	// 工具级开关：只注册启用的工具，没启用的对模型完全不存在。
	// 文件不存在时按默认值（只读全开、写与删全关）创建；读失败直接报错，
	// 不悄悄退回默认值。
	enabled, err := LoadEnabled(dataDir)
	if err != nil {
		return fmt.Errorf("读取 MCP 工具开关失败：%w", err)
	}

	gw := NewGateway(tf.BaseURL, dataDir)

	srv := mcp.NewServer(&mcp.Implementation{
		Name:    "clawbench",
		Version: version.Get(),
	}, nil)
	registerAll(srv, gw, enabled)

	slog.Info("mcp-server: 已启动", "base_url", tf.BaseURL, "project", gw.Project(), "tools", len(enabled))
	return srv.Run(ctx, &mcp.StdioTransport{})
}
