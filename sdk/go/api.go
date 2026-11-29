package app

import (
	"context"
	"time"
)

// 这个文件是"平台能力"的类型化封装。
//
// 每个方法对应清单里声明的一项能力；没声明就调用会得到 403（*Error.IsForbidden）。
// 请求体的形状在各接口之间并不统一（有的直接是业务字段，有的包一层 payload），
// 这里把它们抹平——应用作者不该需要记住哪一条是哪种形状。

// AskResult 是一次性问答的结果。
type AskResult struct {
	// Text 是模型的回答。
	Text string `json:"text"`
	// SessionCreated 恒为 false：这条路径不建会话、不写对话历史。
	SessionCreated bool `json:"sessionCreated"`
}

// Ask 让平台替用户问一句，不产生会话记录（需要 ai.ask 能力）。
func (c *Client) Ask(ctx context.Context, prompt string) (AskResult, error) {
	var out AskResult
	err := c.post(ctx, "/api/apps/_ask", map[string]string{"prompt": prompt}, &out)
	return out, err
}

// Notification 是写进通知中心的一条记录。
type Notification struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	// EventID 是去重键：同一个事件重发不会留下两条。留空则每次都算新的一条。
	EventID string `json:"eventId,omitempty"`
	// EventType 是细分类型（如 "deploy_ok"），界面据此显示图标或颜色。
	EventType string `json:"eventType,omitempty"`
}

// Notify 往通知中心写一条记录（需要 notify.write 能力）。
func (c *Client) Notify(ctx context.Context, n Notification) error {
	return c.post(ctx, "/api/apps/_notify", n, nil)
}

// ShareLink 是一个免登录只读链接。
type ShareLink struct {
	Token string `json:"token"`
	// URL 是站内路径（/share/<token>），不是完整域名。
	URL string `json:"url"`
}

// Share 给 workspace 里的一个文件生成只读链接（需要 share.link 能力）。
//
// path 相对于应用的私有目录（workspace），传 ../ 会被平台拒绝。
func (c *Client) Share(ctx context.Context, path string) (ShareLink, error) {
	var out ShareLink
	err := c.post(ctx, "/api/apps/_share", payload(map[string]string{"path": path}), &out)
	return out, err
}

// ScriptResult 是一次脚本执行的结果。
type ScriptResult struct {
	// Outcome 是 "completed" / "failed" / "timedOut" / "canceled" / "unknown"。
	Outcome  string `json:"outcome"`
	ExitCode int    `json:"exitCode"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	// Truncated 表示输出超过上限被截断了。
	Truncated bool `json:"truncated"`
}

// RunScript 在应用的私有目录里跑一小段脚本（需要 script.run 能力）。
//
// **工作目录是起点，不是沙箱**：脚本以服务进程的权限运行，能访问整台机器。不要
// 把不可信输入直接拼进脚本。timeout 为 0 表示用平台默认值。
func (c *Client) RunScript(ctx context.Context, script string, timeout time.Duration) (ScriptResult, error) {
	body := map[string]any{"script": script}
	if timeout > 0 {
		body["timeoutMs"] = int(timeout / time.Millisecond)
	}
	var out ScriptResult
	err := c.post(ctx, "/api/apps/_script", payload(body), &out)
	return out, err
}

// InjectChat 把一段文字放进聊天输入框，**不发送**（需要 chat.inject 能力）。
//
// 发送是用户的动作；平台只负责把文字放到他面前。
func (c *Client) InjectChat(ctx context.Context, text string) error {
	return c.post(ctx, "/api/apps/_chat/inject", payload(map[string]string{"text": text}), nil)
}

// TaskSpec 描述一个由应用创建的定时任务。
//
// 应用只能创建"只跑脚本"的任务：没有 prompt、没有 agent——那是用户的任务，不是
// 应用能替用户决定的事。
type TaskSpec struct {
	Name string `json:"name"`
	// Cron 是标准 5 段 cron 表达式。
	Cron   string `json:"cron"`
	Script string `json:"script"`
	// Timeout 是脚本超时；0 表示用平台默认值。
	Timeout time.Duration `json:"-"`
}

// Task 是平台返回的任务。
type Task struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Cron   string `json:"cronExpr"`
	Script string `json:"script"`
	AppID  string `json:"appId"`
	Status string `json:"status"`
}

// CreateTask 注册一个定时任务（需要 task.write 能力）。
func (c *Client) CreateTask(ctx context.Context, spec TaskSpec) (Task, error) {
	body := map[string]any{
		"name":   spec.Name,
		"cron":   spec.Cron,
		"script": spec.Script,
	}
	if spec.Timeout > 0 {
		body["timeout"] = int(spec.Timeout / time.Second)
	}
	var out struct {
		Task Task `json:"task"`
	}
	if err := c.post(ctx, "/api/apps/_task", payload(body), &out); err != nil {
		return Task{}, err
	}
	return out.Task, nil
}

// ListTasks 列出这个应用创建的任务（需要 task.write 能力）。
func (c *Client) ListTasks(ctx context.Context) ([]Task, error) {
	var out struct {
		Tasks []Task `json:"tasks"`
	}
	if err := c.post(ctx, "/api/apps/_task/list", payload(map[string]any{}), &out); err != nil {
		return nil, err
	}
	return out.Tasks, nil
}

// DeleteTask 删掉一个任务；别人的任务一律按不存在处理（需要 task.write 能力）。
func (c *Client) DeleteTask(ctx context.Context, id int64) error {
	return c.post(ctx, "/api/apps/_task/delete", payload(map[string]int64{"id": id}), nil)
}
