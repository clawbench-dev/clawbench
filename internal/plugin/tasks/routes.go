package tasks

import "clawbench/internal/plugins"

// MountTasksRoutes 挂载任务功能的 HTTP 接口。
func MountTasksRoutes(m plugins.Mount) {
	m.Auth("/api/tasks", ServeTasks)
	m.Auth("/api/tasks/", ServeTaskByID)
	// Public webhook receiver: the per-task token in the URL path is the sole
	// credential (same model as share links), so it is mounted unauthenticated
	// and the handler resolves the task from the token alone. There is no
	// project cookie on an external call.
	m.Public("/api/webhook/tasks/", ServeTaskWebhook)
}
