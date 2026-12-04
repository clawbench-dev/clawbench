package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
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

// AskStreamResult 是流式问答的最终结果。
type AskStreamResult struct {
	// Text 是完整答案（不是最后一段增量）。
	Text string
	// Truncated 表示模型在输出上限处被截断。
	Truncated bool
	// FinishReason 是提供方的结束原因（如 stop / length / end_turn）。
	FinishReason string
}

// AskStream 是 Ask 的流式版本：每收到一段文本调用一次 onDelta，返回完整结果。
//
// 需要 ai.ask 能力。取消用 ctx：它同时中止平台侧的模型请求。注意它**忽略**
// Client.HTTP 的总超时（流式回答不该被一个固定时长截断），但保留 Transport、
// 代理等设置。
func (c *Client) AskStream(ctx context.Context, prompt string, onDelta func(string)) (AskStreamResult, error) {
	var result AskStreamResult
	if c == nil {
		return result, errors.New("app: nil client")
	}
	if c.BaseURL == "" {
		return result, errors.New("app: platform base URL is empty")
	}

	raw, err := json.Marshal(map[string]any{"prompt": prompt, "stream": true})
	if err != nil {
		return result, fmt.Errorf("app: encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/api/apps/_ask", bytes.NewReader(raw))
	if err != nil {
		return result, fmt.Errorf("app: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if c.Token != "" {
		req.Header.Set(HeaderToken, c.Token)
	}
	if c.Project != "" {
		req.Header.Set(HeaderProject, c.Project)
	}

	base := c.httpClient()
	client := *base
	client.Timeout = 0
	resp, err := client.Do(req)
	if err != nil {
		return result, fmt.Errorf("app: ask stream: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return result, decodeError(resp.StatusCode, body)
	}

	// 上游忽略 stream:true、直接回整段 JSON：合法降级，整段当一个增量。
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type"))), "text/event-stream") {
		var out AskResult
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			return result, fmt.Errorf("app: decode ask stream: %w", err)
		}
		result.Text = out.Text
		if onDelta != nil && out.Text != "" {
			onDelta(out.Text)
		}
		return result, nil
	}

	err = scanSSE(resp.Body, func(event string, data []byte) error {
		switch event {
		case "delta":
			var p struct {
				Text string `json:"text"`
			}
			if err := json.Unmarshal(data, &p); err != nil {
				return fmt.Errorf("app: decode ask delta: %w", err)
			}
			if p.Text == "" {
				return nil
			}
			result.Text += p.Text
			if onDelta != nil {
				onDelta(p.Text)
			}
		case "done":
			var p struct {
				Text         string `json:"text"`
				Truncated    bool   `json:"truncated"`
				FinishReason string `json:"finishReason"`
			}
			if err := json.Unmarshal(data, &p); err != nil {
				return fmt.Errorf("app: decode ask done: %w", err)
			}
			if p.Text != "" {
				result.Text = p.Text
			}
			result.Truncated = p.Truncated
			result.FinishReason = p.FinishReason
		case "error":
			var p struct {
				Error  string `json:"error"`
				Status int    `json:"status"`
			}
			if err := json.Unmarshal(data, &p); err != nil {
				return fmt.Errorf("app: decode ask error: %w", err)
			}
			status := p.Status
			if status == 0 {
				status = http.StatusBadGateway
			}
			return &Error{Status: status, Message: p.Error}
		}
		return nil
	})
	if err != nil {
		return result, err
	}
	return result, nil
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

// SelfInfo 是"我是谁"。
type SelfInfo struct {
	AppID   string   `json:"appId"`
	AppName string   `json:"appName"`
	Kind    string   `json:"kind"`
	// ProjectPath 是这次请求所属的项目目录。
	ProjectPath  string   `json:"projectPath"`
	Capabilities []string `json:"capabilities"`
	// Workspace 是应用的私有目录；纯前端应用为 nil。
	Workspace *string `json:"workspace"`
}

// Self 问平台"我是谁、在哪个项目、有哪些能力"（需要 app.self 能力）。
func (c *Client) Self(ctx context.Context) (SelfInfo, error) {
	var out SelfInfo
	err := c.post(ctx, "/api/apps/_self", payload(map[string]any{}), &out)
	return out, err
}

// FileContent 是读到的一个文件。
type FileContent struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	// Truncated 表示文件超过 256KB，Content 只是前面一段。
	Truncated bool `json:"truncated"`
}

// ReadFile 读项目里的一个文件（需要 file.read 能力）。
//
// path 相对项目根目录；越界（含通过符号链接越界）会被拒绝。最多返回 256KB。
func (c *Client) ReadFile(ctx context.Context, path string) (FileContent, error) {
	var out FileContent
	err := c.post(ctx, "/api/apps/_read", payload(map[string]string{"path": path}), &out)
	return out, err
}

// DirEntry 是目录里的一项。
type DirEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	// Type 是文件类型：file / dir / symlink 等。
	Type  string `json:"type"`
	Size  int64  `json:"size"`
	Mtime int64  `json:"mtime"`
}

// FileList 是列目录的结果。
type FileList struct {
	Path  string     `json:"path"`
	Items []DirEntry `json:"items"`
	// Total 是目录里的条目总数；Truncated 表示 Items 只是前面一段。
	Total     int  `json:"total"`
	Truncated bool `json:"truncated"`
}

// ListFiles 列项目里的一层目录（需要 file.list 能力）。dir 为空表示项目根。
func (c *Client) ListFiles(ctx context.Context, dir string) (FileList, error) {
	body := map[string]any{"path": dir}
	var out FileList
	err := c.post(ctx, "/api/apps/_list", payload(body), &out)
	return out, err
}

// ReadCard 读一张只带 id 的卡片背后的数据（需要 card.read 能力）。
//
// 只有纯前端应用用它：带后台应用在清单里写 card.readPath，由平台代理到应用
// 自己的后端。id 必须是当前项目里的记录，别的项目一律按不存在回答。
func (c *Client) ReadCard(ctx context.Context, card, id string) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.post(ctx, "/api/apps/_cards", payload(map[string]string{"card": card, "id": id}), &out)
	return out, err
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
	return c.InjectChatWithFiles(ctx, text, nil)
}

// UploadedImage 是平台分配的一张上传图片。
type UploadedImage struct {
	// Path 是项目内的相对路径（.clawbench/uploads/<哈希>.<扩展名>），
	// 只用于 InjectChatWithFiles。
	Path string `json:"path"`
	// Name 是上传时的原始文件名。
	Name string `json:"name"`
	// Size 是字节数。
	Size int `json:"size"`
	// Deduped 表示同样内容的文件此前已经传过，这次没有重新落盘。
	Deduped bool `json:"deduped"`
}

// UploadImage 把一张图片传给平台（需要 file.upload 能力）。
//
// 平台按内容哈希命名，落到项目的 .clawbench/uploads/（与用户粘贴上传同一个
// 目录），重复内容自动去重。只接受 PNG / JPEG / GIF / WebP，单张上限 2MB。
// 返回的 Path 交给 InjectChatWithFiles 引用。
func (c *Client) UploadImage(ctx context.Context, filename string, data []byte) (UploadedImage, error) {
	var out UploadedImage
	if c == nil || c.BaseURL == "" {
		return out, fmt.Errorf("app: platform base URL is empty")
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("file", filename)
	if err != nil {
		return out, fmt.Errorf("app: build upload: %w", err)
	}
	if _, err = part.Write(data); err != nil {
		return out, fmt.Errorf("app: write upload: %w", err)
	}
	if err = mw.Close(); err != nil {
		return out, fmt.Errorf("app: finish upload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/api/apps/_upload", &buf)
	if err != nil {
		return out, fmt.Errorf("app: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if c.Token != "" {
		req.Header.Set(HeaderToken, c.Token)
	}
	if c.Project != "" {
		req.Header.Set(HeaderProject, c.Project)
	}
	if err := c.do(req, &out); err != nil {
		return out, err
	}
	return out, nil
}

// InjectChatWithFiles 把文字和图片一起放进聊天输入框，**不发送**（需要
// chat.inject 与 file.upload 能力）。files 是 UploadImage 返回的路径。
func (c *Client) InjectChatWithFiles(ctx context.Context, text string, files []string) error {
	type injectFile struct {
		Path string `json:"path"`
	}
	list := make([]injectFile, 0, len(files))
	for _, p := range files {
		if p != "" {
			list = append(list, injectFile{Path: p})
		}
	}
	return c.post(ctx, "/api/apps/_chat/inject", payload(map[string]any{
		"text":  text,
		"files": list,
	}), nil)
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

