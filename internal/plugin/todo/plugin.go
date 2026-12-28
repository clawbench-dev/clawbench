// Package todo 是待办模块的插件声明。
//
// 待办按项目分开（todos.project_id），有自己的总开关 todo.enabled：
// 关掉 → 页签消失、/api/todos* 返回 409 TodoDisabled、到期提醒 worker 停下；
// 已存数据保留。
package todo

import (
	"clawbench/internal/model"
	"clawbench/internal/plugin/config"
	"clawbench/internal/plugins"
)

// Register 把待办功能登记进注册表。
func Register() {
	plugins.Register(&plugins.Plugin{
		ID:           "todo",
		Section:      "todo",
		Enabled:      func() bool { return model.ConfigInstance.Todo.Enabled },
		DefaultOn:    true,
		APIPrefixes:  []string{"/api/todos/"},
		MountRoutes:  MountTodoRoutes,
		ConfigFields: config.Fields("todo"),
		// 到期提醒 worker：起 goroutine 扫到期的待办，往 notifications 表写
		// 一条（复用现有 app_notification 广播路径，不新造通知机制）。
		Start: func(model.Config) { startReminderWorker() },
		Stop:  stopReminderWorker,
	})
}
