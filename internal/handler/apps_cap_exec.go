//nolint:goconst // JSON response field names are domain strings, not config constants
package handler

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"clawbench/internal/appagents"
	"clawbench/internal/apphost"
	"clawbench/internal/model"
	"clawbench/internal/plugin/workflow"
	"clawbench/internal/service"
)

// 能力执行器：每项能力只有这一份实现，两条入口共用（见 apps_capability.go）。
//
// 这里只做"能力做什么"；"谁可以调、从哪条路进来、项目从哪来"都在入口完成。

// requireCallProject 返回这次调用作用的项目；没有打开项目时写 400 并返回 false。
//
// 代发用用户选的项目，带后台调用用令牌绑定的项目——这在 appCall 装配时就已
// 决定，执行器只认 c.ProjectPath。
func requireCallProject(c *appCall) (string, bool) {
	if strings.TrimSpace(c.ProjectPath) == "" {
		writeJSON(c.Response, 400, map[string]string{strReqError: errNoProjectSelected})
		return "", false
	}
	return c.ProjectPath, true
}

// execAppSelf 返回"我是谁"。
func execAppSelf(c *appCall) error {
	var workspace any
	if c.Manifest.Kind == apphost.KindHosted {
		workspace = c.Workspace
	}
	writeJSON(c.Response, 200, map[string]any{
		"appId":        c.AppID,
		"appName":      c.Manifest.Name,
		"kind":         c.Manifest.Kind,
		"projectPath":  c.ProjectPath,
		"capabilities": c.Manifest.Capabilities,
		// 纯前端没有目录，如实回答"没有"，而不是给一个空字符串让人以为
		// 是"暂时没内容"。
		"workspace": workspace,
		// 这个应用自己的专家。页面据此渲染专家卡片，不用把名字写死；
		// 只给摘要，不给提示词。停用的不出现。
		"agents": appagents.SummariesFor(c.Manifest),
		// 这个应用自带的流程（只读）：页面可以列出来、点开去运行。
		"workflows": workflow.SummariesFor(c.Manifest),
	})
	return nil
}

// execFileRead 读项目里的一个文件。
//
// 越界判断用 apphost.ResolveExistingPath：词法检查挡不住符号链接，项目里放一个
// 指向 /etc/passwd 的链接就能被读出去。
func execFileRead(c *appCall) error {
	var p struct {
		Path string `json:"path"`
	}
	if !decodeCapabilityPayload(c, &p) {
		return nil
	}
	projectPath, ok := requireCallProject(c)
	if !ok {
		return nil
	}
	p.Path = strings.TrimSpace(p.Path)
	if p.Path == "" {
		writeLocalizedErrorf(c.Response, c.Request, 400, "MissingPath")
		return nil
	}
	abs, err := apphost.ResolveExistingPath(projectPath, p.Path)
	if err != nil {
		writeJSON(c.Response, 403, map[string]string{strReqError: "path escapes the project"})
		return nil //nolint:nilerr // the failure is already written as the response
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		// 统一说 "cannot read file" 曾经让调用方无法判断是"没这个文件"还是
		// "权限不对"：应用只能把这句话原样转给用户，用户在界面上看到
		// `platform returned 404: {"error":"cannot read file"}`，既不知道是哪个
		// 文件，也不知道该改什么。所以这里按 cause 分开报，并带上路径。
		switch {
		case errors.Is(err, fs.ErrNotExist):
			writeLocalizedErrorf(c.Response, c.Request, http.StatusNotFound, "FileNotFound", map[string]any{i18nParamPath: p.Path})
		case errors.Is(err, fs.ErrPermission):
			writeLocalizedErrorf(c.Response, c.Request, http.StatusForbidden, "AccessDenied")
		default:
			writeLocalizedErrorf(c.Response, c.Request, http.StatusInternalServerError, "ReadFailed", map[string]any{"Error": err.Error()})
		}
		return nil
	}
	// 截断是必要的：读是"给页面看一眼"，不是"下载"。
	const maxRead = 256 << 10
	truncated := false
	if len(data) > maxRead {
		data = data[:maxRead]
		truncated = true
	}
	writeJSON(c.Response, 200, map[string]any{
		"path":      p.Path,
		"content":   string(data),
		"truncated": truncated,
	})
	return nil
}

// execFileList 列项目里的一层目录。
func execFileList(c *appCall) error {
	var p struct {
		Path  string `json:"path"`
		Limit int    `json:"limit"`
	}
	if !decodeCapabilityPayload(c, &p) {
		return nil
	}
	projectPath, ok := requireCallProject(c)
	if !ok {
		return nil
	}
	serveProjectFileList(c.Response, projectPath, p.Path, p.Limit)
	return nil
}

// execFileWrite 写当前项目里的一个文件。
//
// 路径按项目根解析，不允许越界；父目录必须已经存在（平台不替应用建目录）。
// 写入是原子的：先写同目录的临时文件再 rename，避免写到一半崩溃留下半个文件。
//
// 符号链接要单独防：`filepath.EvalSymlinks` 对"还不存在的目标"会返回
// IsNotExist，若只看目标本身，项目里放一个 `link -> /etc` 再写 `link/passwd`
// 就会写到项目外。所以校验的是**父目录**的真实路径；目标本身若是链接也拒绝。
func execFileWrite(c *appCall) error {
	var p struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if !decodeCapabilityPayload(c, &p) {
		return nil
	}
	projectPath, ok := requireCallProject(c)
	if !ok {
		return nil
	}
	p.Path = strings.TrimSpace(p.Path)
	if p.Path == "" {
		writeLocalizedErrorf(c.Response, c.Request, http.StatusBadRequest, "MissingPath")
		return nil
	}
	abs, err := resolveAppWritePath(projectPath, p.Path)
	if err != nil {
		writeJSON(c.Response, http.StatusForbidden, map[string]string{strReqError: err.Error()})
		//nolint:nilerr // 错误已经写进 HTTP 响应，能力调用不再向平台冒泡
		return nil
	}
	if err := writeFileAtomic(abs, p.Content); err != nil {
		switch {
		case errors.Is(err, fs.ErrNotExist):
			writeLocalizedErrorf(c.Response, c.Request, http.StatusBadRequest, "MissingPath", map[string]any{i18nParamPath: p.Path})
		case errors.Is(err, fs.ErrPermission):
			writeLocalizedErrorf(c.Response, c.Request, http.StatusForbidden, "AccessDenied")
		default:
			writeJSON(c.Response, http.StatusInternalServerError, map[string]string{strReqError: err.Error()})
		}
		return nil
	}
	writeJSON(c.Response, http.StatusOK, map[string]any{"ok": true, "path": p.Path})
	return nil
}

// resolveAppWritePath 把项目内的相对路径解析成可写的绝对路径。
func resolveAppWritePath(projectPath, rel string) (string, error) {
	abs, err := apphost.ResolveWorkspacePath(projectPath, rel)
	if err != nil {
		return "", err
	}
	realRoot, err := filepath.EvalSymlinks(projectPath)
	if err != nil {
		return "", fmt.Errorf("project root is not accessible")
	}
	parent := filepath.Dir(abs)
	realParent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("parent directory does not exist")
		}
		return "", err
	}
	relParent, err := filepath.Rel(realRoot, realParent)
	if err != nil || relParent == ".." || strings.HasPrefix(relParent, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path escapes the project")
	}
	if info, err := os.Lstat(abs); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("refusing to write through a symlink")
		}
		if info.IsDir() {
			return "", fmt.Errorf("path is a directory")
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}
	return abs, nil
}

// writeFileAtomic 写临时文件再改名，避免半截内容。
func writeFileAtomic(abs, content string) error {
	dir := filepath.Dir(abs)
	tmp, err := os.CreateTemp(dir, ".clawbench-app-write-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, abs); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// execAIAsk 问 AI 一句话；请求体里 stream=true 时走流式。
func execAIAsk(c *appCall) error {
	var p struct {
		Prompt string `json:"prompt"`
		Stream bool   `json:"stream"`
	}
	if !decodeCapabilityPayload(c, &p) {
		return nil
	}
	p.Prompt = strings.TrimSpace(p.Prompt)
	if p.Prompt == "" {
		writeLocalizedErrorf(c.Response, c.Request, 400, "MissingPrompt")
		return nil
	}
	if len(p.Prompt) > appAskMaxPrompt {
		writeLocalizedErrorf(c.Response, c.Request, 413, "FileTooLargeOrInvalid")
		return nil
	}
	if p.Stream {
		serveAskStream(c.Response, c.Request, p.Prompt)
		return nil
	}
	serveAskOnce(c, p.Prompt)
	return nil
}

// serveAskOnce 是一次性问答的响应写出：调模型、映射错误、回 {text, sessionCreated}。
func serveAskOnce(c *appCall, prompt string) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), appAskTimeout)
	defer cancel()
	text, err := askOnce(ctx, prompt)
	if err != nil {
		// 与代发共用同一套错误映射：同一件事在两处必须给同一个状态码，否则
		// 界面上一个说"去设置里选模型"、一个说"服务器错误"。
		writeAskError(c.Response, c.Request, err)
		return
	}
	writeJSON(c.Response, http.StatusOK, map[string]any{
		liveNoteTextKey: text,
		// 显式告诉调用方这次调用没有产生会话记录。应用界面上应该把这句话显示
		// 出来，否则用户会以为自己的对话历史被污染了。
		"sessionCreated": false,
	})
}

// execNotify 往通知中心写一条。
func execNotify(c *appCall) error {
	var p appNotifyRequest
	if !decodeCapabilityPayload(c, &p) {
		return nil
	}
	return storeAppNotification(c, p)
}

// execShare 给 workspace 里的文件生成免登录链接。
func execShare(c *appCall) error {
	var p struct {
		Path string `json:"path"`
	}
	if !decodeCapabilityPayload(c, &p) {
		return nil
	}
	return shareWorkspaceFile(c, strings.TrimSpace(p.Path))
}

// execScript 在 workspace 里跑一小段脚本。
func execScript(c *appCall) error {
	var p struct {
		Script  string `json:"script"`
		Timeout int    `json:"timeoutMs"`
	}
	if !decodeCapabilityPayload(c, &p) {
		return nil
	}
	return runWorkspaceScript(c, p.Script, p.Timeout)
}

// execChatInject 把文字和图片放进聊天输入框。
func execChatInject(c *appCall) error {
	var p struct {
		Text  string          `json:"text"`
		Files []appInjectFile `json:"files"`
	}
	if !decodeCapabilityPayload(c, &p) {
		return nil
	}
	return queueChatInjection(c, p.Text, p.Files)
}

// execFileUpload 读 multipart 里的图片并落盘。
//
// 上传的唯一实现是 serveUploadedImage，两个表单入口都直接调它；能走到这里说明
// 有人把 multipart 能力接到了 JSON 代发路上。那时 Form 必然是空的，报"文件太大
// 或格式不对"会把人指向错误的方向，所以这里明说通道错了。
func execFileUpload(c *appCall) error {
	if c.Form == nil {
		writeJSON(c.Response, http.StatusBadRequest, map[string]string{
			strReqError: "file.upload is multipart only: POST the file to /api/apps/<id>/_upload, not /invoke",
		})
		return nil
	}
	serveUploadedImage(c)
	return nil
}

// execTaskWrite 注册只跑脚本的定时任务。
//
// 只有带后台应用能用：任务的脚本在工作目录为空时什么都不做，纯前端没有
// workspace，放进来只会建出一个每轮空转的任务。
func execTaskWrite(c *appCall) error {
	if c.Manifest.Kind != apphost.KindHosted {
		writeJSON(c.Response, 400, map[string]string{
			strReqError: "frontend apps cannot register tasks: their scripts would have nowhere to run",
		})
		return nil
	}
	var p struct {
		Name    string `json:"name"`
		Cron    string `json:"cron"`
		Script  string `json:"script"`
		Timeout int    `json:"timeout"`
	}
	if !decodeCapabilityPayload(c, &p) {
		return nil
	}
	return createAppTask(c, p.Name, p.Cron, p.Script, p.Timeout)
}

// execCardRead 读一张卡片背后的数据。
func execCardRead(c *appCall) error {
	var p struct {
		Card string `json:"card"`
		ID   string `json:"id"`
	}
	if !decodeCapabilityPayload(c, &p) {
		return nil
	}
	projectPath, ok := requireCallProject(c)
	if !ok {
		return nil
	}
	if strings.TrimSpace(p.Card) == "" || strings.TrimSpace(p.ID) == "" {
		writeJSON(c.Response, 400, map[string]string{strReqError: "card and id are required"})
		return nil
	}
	serveCardRead(c, projectPath, p.Card, p.ID)
	return nil
}

// createAppTask 是 task.write 的唯一实现：只建"跑脚本"的任务，提示词为空。
//
// 应用不能提交 AI 指令：定时任务在没人看着的时候触发，能调 AI 就等于替用户
// 花钱而他不知道何时花、花了多少。想做 AI 那一步，让用户自己在任务界面里配。
func createAppTask(c *appCall, name, cron, script string, timeout int) error {
	name = strings.TrimSpace(name)
	script = strings.TrimSpace(script)
	if name == "" {
		writeJSON(c.Response, 400, map[string]string{strReqError: "name is required"})
		return nil
	}
	if cron == "" {
		writeJSON(c.Response, 400, map[string]string{strReqError: "cron is required"})
		return nil
	}
	if script == "" {
		writeJSON(c.Response, 400, map[string]string{strReqError: "script is required: app-created tasks may only run a script"})
		return nil
	}
	if len(script) > appTaskMaxScript {
		writeJSON(c.Response, 400, map[string]string{strReqError: "script is too long"})
		return nil
	}
	if strings.TrimSpace(c.ProjectPath) == "" {
		writeJSON(c.Response, 400, map[string]string{strReqError: "no project selected"})
		return nil
	}
	if service.GlobalScheduler == nil {
		writeJSON(c.Response, 503, map[string]string{strReqError: "scheduler is not running"})
		return nil
	}
	task := &model.ScheduledTask{
		ProjectPath:   c.ProjectPath,
		Name:          name,
		CronExpr:      cron,
		Script:        script,
		Prompt:        "",
		AgentID:       "",
		ScriptTimeout: timeout,
		AppID:         c.AppID,
		RepeatMode:    "unlimited",
		Status:        "active",
	}
	if err := service.GlobalScheduler.AddTask(task); err != nil {
		writeJSON(c.Response, 400, map[string]string{strReqError: err.Error()})
		return nil //nolint:nilerr // the failure is already written as the response
	}
	writeJSON(c.Response, 200, map[string]any{"task": task})
	return nil
}
