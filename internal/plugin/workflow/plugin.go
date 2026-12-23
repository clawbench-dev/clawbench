// Package workflow 是「工作流」功能的插件声明。
//
// 它把一张节点图（agent / script）按服务端调度跑成一条可见的会话流，跟群聊
// 并列挂在左栏 dock 页签。执行不在这里——本包只调 internal/service 的会话
// 入口；运行态只有一份，在三张 workflow 表里。
//
// 它挂 /api/workflows 与 /api/workflow-runs（见 routes.go）；定时任务选工作流
// 时，调度器经 service.WorkflowTaskRunner 回调本包（见 hooks.go）。
package workflow

import (
	"clawbench/internal/plugin/config"
	"clawbench/internal/plugins"
)

// init installs the scheduler hook before main starts. Scheduler.Start() runs
// before plugins.RegisterAll(), so registering from Register() would leave a
// window where a due workflow task fires with no runner installed. The hook
// only stores a function; the engine is created lazily when a task fires.
func init() {
	registerSchedulerHook()
}

// Register 把工作流功能登记进注册表。
func Register() {
	plugins.Register(&plugins.Plugin{
		ID:      "workflow",
		Section: "workflow",
		// 工作流目前没有服务端总开关（纯功能页签）；打开即用。
		Enabled:      nil,
		DefaultOn:    true,
		APIPrefixes:  []string{"/api/workflows", "/api/workflow-runs"},
		MountRoutes:  MountWorkflowRoutes,
		ConfigFields: config.Fields("workflow"),
	})
}
