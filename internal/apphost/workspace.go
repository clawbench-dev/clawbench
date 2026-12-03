package apphost

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// WorkspaceDirName 是带后台应用私有目录的名字。
const WorkspaceDirName = "workspace"

// Workspace 返回一个应用的私有目录。
//
// **只有带后台的应用有私有目录**。纯前端没有任何落盘位置：它的写操作由访问者
// 的浏览器触发，应用一旦分享出去，等于任何拿到它的人都能往服务器写文件。所以
// 给的是"没有"这个答案，而不是"只读"——只读也得有人去维护那份读权限。
func (s *Supervisor) Workspace(id string) (string, error) {
	m, ok := s.registry.Get(id)
	if !ok {
		return "", fmt.Errorf("app %q not found", id)
	}
	if m.Kind != KindHosted {
		return "", fmt.Errorf("app %q has no workspace: only %q apps have one", id, KindHosted)
	}
	dir := filepath.Join(s.appsDir, id, WorkspaceDirName)
	if err := ensureDir(dir); err != nil {
		return "", err
	}
	return dir, nil
}

// ResolveWorkspacePath 把一个相对路径安全地解析到应用私有目录里。
//
// 返回的路径保证在 workspace 之内。任何越界尝试（".."、绝对路径、盘符）都被
// 拒绝——这里不做"尽力修正"，因为调用方拿到一个被"修正"过的路径以为什么都
// 正常，比起直接报错危险得多。
func ResolveWorkspacePath(workspace, rel string) (string, error) {
	if rel == "" {
		return workspace, nil
	}
	// 前端一律用 "/" 传路径。**反斜杠在 POSIX 上也是越界意图**：Linux 的文件名
	// 里反斜杠是普通字符，`..\x` 会变成一个"名字带反斜杠"的合法文件，而不是
	// 回退两级——但写它的人想的是后者。把它当越界拒绝，比接受一个叫 `..\x` 的
	// 文件更接近调用方的意图，也不会因为换到 Windows 就突然变成真越界。
	if strings.ContainsRune(rel, '\\') {
		return "", fmt.Errorf("path %q must use forward slashes", rel)
	}
	cleaned := filepath.Clean(filepath.FromSlash(rel))
	if filepath.IsAbs(cleaned) {
		return "", fmt.Errorf("path %q must be relative", rel)
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes the workspace", rel)
	}

	abs := filepath.Join(workspace, cleaned)
	// 二次确认：Join+Clean 之后仍在 workspace 之内。
	relToRoot, err := filepath.Rel(workspace, abs)
	if err != nil {
		return "", err
	}
	if relToRoot == ".." || strings.HasPrefix(relToRoot, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes the workspace", rel)
	}
	return abs, nil
}

// ResolveExistingPath 与 ResolveWorkspacePath 相同，但额外拒绝**通过符号链接**
// 越界的路径。
//
// 词法检查挡不住链接：workspace 里放一个指向 `../../..` 的链接，路径本身完全
// 合法，打开之后读到的却是链接目标。应用目录是用户从别处拿来的数据，不能假设
// 里面只有普通文件。
//
// 目标不存在时按"不存在"处理（返回原路径，让调用方去 stat 并给出 404）：
// 这里只负责安全，不替调用方决定文件该不该存在。
func ResolveExistingPath(root, rel string) (string, error) {
	abs, err := ResolveWorkspacePath(root, rel)
	if err != nil {
		return "", err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		// 根目录本身不可解析（还没建出来）：没有可比的真实路径，按原样放行，
		// 后续打开会自然失败。这不是"吞掉错误"——安全检查无从进行，但也没有
		// 可越界的链接目标。
		return abs, nil //nolint:nilerr // see comment: nothing to compare against
	}
	realAbs, err := filepath.EvalSymlinks(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return abs, nil
		}
		return "", err
	}
	relBack, err := filepath.Rel(realRoot, realAbs)
	if err != nil || relBack == ".." || strings.HasPrefix(relBack, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes the workspace through a symlink", rel)
	}
	return abs, nil
}

// CapabilityFileRead 等是平台对外开放的能力名。
//
// 清单里写的是这些字符串。没写的一律不许——**白名单，不是黑名单**：
// 将来加了新能力，老应用自动拿不到。
const (
	CapabilityAppSelf   = "app.self"
	CapabilityFileRead  = "file.read"
	CapabilityFileWrite = "file.write"
	// CapabilityFileList 列项目里的**一层**目录。页面要“选一个文件夹里的文件”
	// 就得先看见目录里有什么；`file.read` 只能按具体路径读，做不到这件事。
	CapabilityFileList = "file.list"
	// CapabilityAIAsk 是一次不带上下文的模型问答：问一句、拿回一段话、
	// 不建会话、不写对话历史。应用最想要的就是这一条。
	CapabilityAIAsk = "ai.ask"
	// CapabilityNotify 往通知中心写一条。只能写，不能读也不能删——读走既有的
	// 通知接口，用户看到的是同一份日志。
	CapabilityNotify = "notify.write"
	// CapabilityShare 给应用 workspace 里的一个文件生成免登录只读链接。
	// 只限它自己的 workspace：给别人项目里的文件建链接等于绕过项目隔离。
	CapabilityShare = "share.link"
	// CapabilityScript 在应用 workspace 里跑一小段脚本（有超时与输出上限）。
	// 只对带后台的应用有效：纯前端没有 workspace，没有可运行的地方。
	CapabilityScript = "script.run"
	// CapabilityChatInject 把一段文字（可带图片）放进聊天输入框（不发送）。
	CapabilityChatInject = "chat.inject"
	// CapabilityFileUpload 把一张图片上传到项目的 `.clawbench/uploads/`，
	// 拿回平台分配的相对路径。路径只能用于 `chat.inject` 的 files。
	CapabilityFileUpload = "file.upload"
	// CapabilityTaskWrite 让应用注册**只跑脚本**的定时任务。
	//
	// 它不能提交 AI 指令：定时任务在没人看着的时候触发，能调 AI 就等于替用户
	// 花钱而他不知道何时花、花了多少。想做 AI 那一步，让用户自己在任务界面里配。
	CapabilityTaskWrite = "task.write"
	// CapabilityCardRead 读一张卡片背后的数据。卡片只带 id 时用它按 id 取数；
	// 平台按当前项目校验，应用拿不到别的项目的记录。
	CapabilityCardRead = "card.read"
)

// KnownCapabilities 是当前认可的全部能力名。
var KnownCapabilities = []string{
	CapabilityAppSelf,
	CapabilityFileRead,
	CapabilityFileWrite,
	CapabilityFileList,
	CapabilityAIAsk,
	CapabilityNotify,
	CapabilityShare,
	CapabilityScript,
	CapabilityChatInject,
	CapabilityFileUpload,
	CapabilityTaskWrite,
	CapabilityCardRead,
}

// IsKnownCapability 报告 name 是不是平台认识的能力。
func IsKnownCapability(name string) bool {
	for _, c := range KnownCapabilities {
		if strings.EqualFold(c, name) {
			return true
		}
	}
	return false
}
