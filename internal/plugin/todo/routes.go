package todo

import "clawbench/internal/plugins"

// MountTodoRoutes 挂载待办模块的 HTTP 接口。
func MountTodoRoutes(m plugins.Mount) {
	m.Auth("/api/todos", ServeTodos)
	m.Auth("/api/todos/", ServeTodoByID)
}
