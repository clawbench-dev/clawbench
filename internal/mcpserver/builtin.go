package mcpserver

import (
	"log/slog"
	"os"

	"clawbench/internal/model"
)

// 在包初始化时把内置服务的构造函数注册进 model：model 不能 import
// mcpserver（会成环），用回调绕开。init() 先于 main、也先于任何
// ResolveMCPServers 调用，时序是安全的。
func init() {
	model.RegisterBuiltinServer(func() (model.MCPServer, bool) {
		s, ok, _ := BuiltinServer()
		return s, ok
	})
}

// BuiltinServerName 是内置工具服务在 MCP 服务列表里的名字。
//
// 不带包内其他前缀直接叫 clawbench：用户在 Codebuddy 等外部智能体里看到的
// 服务名就是它，改名字会让用户的同名自定义服务失去覆盖关系。
const BuiltinServerName = "clawbench"

// BuiltinServerForTest 只给测试用：非 nil 时代替 BuiltinServer 的
// 「读开关 + 取可执行文件」这段，让单测能确定性地控制内置服务挂不挂。
// 生产路径恒为 nil。
var BuiltinServerForTest func() (model.MCPServer, bool, string)

// BuiltinServer 返回内置工具服务的配置。
//
// 它是可选服务列表里的一条虚拟服务：用户在智能体的 MCP 策略里勾上它
// （selected 的 names 含 clawbench，或策略为 all）时，ResolveMCPServers
// 通过本函数生成实际配置。它本身不做策略判断——那是 ResolveMCPServers 的事。
//
// 返回 ok=false 时，reason 非空表示「本来想挂但没挂上」，应转达给模型
// （让模型能说「内置工具没挂上，原因是 X」）；reason 为空表示「本就不该挂」，
// 不需要解释。
//
// 条目只在内存里，绝不写回数据库或 MCP 配置。
func BuiltinServer() (model.MCPServer, bool, string) {
	const name = BuiltinServerName
	// 同名判断看**全局快照**而不是过滤后的列表：selected 模式下过滤后的列表
	// 只含被勾选的服务，看不到用户配的同名 clawbench，会误判成「没有」而重复挂。
	for _, s := range model.MCPServersSnapshot() {
		if s.Name == name {
			return model.MCPServer{}, false, ""
		}
	}

	if BuiltinServerForTest != nil {
		return BuiltinServerForTest()
	}

	enabled, err := LoadEnabled(model.DataDir)
	if err != nil {
		slog.Warn("builtin: 读取 MCP 工具开关失败，本轮不挂内置工具服务", "err", err)
		return model.MCPServer{}, false, "内置工具服务未挂载：读取工具开关失败（" + err.Error() + "）"
	}
	if len(enabled) == 0 {
		// 用户把工具全关了，这是有意的，不必解释。
		return model.MCPServer{}, false, ""
	}

	exe, err := os.Executable()
	if err != nil || exe == "" {
		slog.Warn("builtin: 找不到当前可执行文件，本轮不挂内置工具服务", "err", err)
		return model.MCPServer{}, false, "内置工具服务未挂载：找不到当前可执行文件"
	}

	return model.MCPServer{
		Name:      name,
		Transport: model.MCPTransportStdio,
		Command:   exe,
		Args:      []string{"--mcp-server", "--data-dir", model.DataDir},
		// 桌面壳（Electron）通常在自身环境里带 ELECTRON_RUN_AS_NODE=1；子进程
		// 继承后会以 Node 模式启动，握手永远不通。MCPServer.Env 是 map，客户端
		// 用 os.Environ() + 追加的方式拼环境（后写的覆盖先写的），所以在这里把
		// 它显式置为空串即可覆盖。Electron 只在「变量存在且非空」时才进 Node
		// 模式（实测：=1 进 Node，= 空串不当 Node），所以置空是有效的，且不会
		// 清掉用户其它环境变量。
		Env: map[string]string{"ELECTRON_RUN_AS_NODE": ""},
	}, true, ""
}
