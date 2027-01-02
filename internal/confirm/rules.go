//nolint:goconst // JSON response field names are domain strings, not config constants
package confirm

import (
	"net/http"
	"path"
	"strconv"
	"strings"
)

// Rule 描述一类「执行前必须让用户点一下」的需确认动作。
//
// 判断只按 HTTP 方法与路径，不看请求体：弹不弹必须与「谁来调、调的是哪个
// 工具」无关，否则换个调用方（网页、脚本、另一个工具）就绕过去了。
type Rule struct {
	// Method 是精确匹配的方法，或 "*" 表示任意方法。
	Method string
	// Path 是精确路径（"/api/tasks"），或尾部带 "/" 的子树前缀（"/api/tasks/"）。
	// 子树前缀按路径段边界匹配："/api/tasks/" 不匹配 "/api/tasks"，
	// 也不匹配 "/api/tasks-extra"。
	Path string
	// Suffix 可选：路径还要以它结尾才算命中（如 "/run"）。用来在同一前缀下
	// 只拦某一个子动作：POST /api/workflows/{id}/run 要确认，同一前缀下的
	// 改名、自动排版、生成名字不弹。为空表示不限制结尾。
	Suffix string
	// Title 是弹窗标题（人话动作名），如「删除任务」。
	Title string
	// Describe 可选：从请求里补充对象信息，返回给用户的结果追加在 Detail 后面，
	// 例如「「每日备份」」。返回空串表示不补充。它只能读请求、不能有副作用。
	Describe func(*http.Request) string
}

// confirmRules 是需确认动作清单，**唯一事实源**。
//
// 五类：删除、启动会话与运行工作流、发邮件、改配置、扫描内网。新增类别的工具
// （如 delete_agent、delete_doc）都必须在这里加一条；只加工具不在这里登记，
// 等于这个动作不弹窗就能执行。
//
// 与设计文档 docs/plans/2026-03-xx 的约定一致：建任务、改任务、归档邮件、
// 切分支这类可逆动作不弹——弹多了人会麻，麻了就闭眼点。
var confirmRules = []Rule{
	// —— 删除 ——
	{Method: http.MethodDelete, Path: "/api/tasks/", Title: "删除任务"},
	{Method: http.MethodDelete, Path: "/api/workflows/", Title: "删除工作流"},
	// 专家没有按 id 的 DELETE：删除走 DELETE /api/agents，对象 id 在 JSON 请求体里。
	{Method: http.MethodDelete, Path: "/api/agents", Title: "删除专家"},
	// 文件删除接口是 POST（handler/file_ops.go 的 ServeFileDelete 强制 POST），
	// 不是 DELETE——登记成 DELETE 这条规则从来没生效过。
	{Method: http.MethodPost, Path: "/api/file/delete", Title: "删除文件"},
	// 待办是托管应用，删除走应用代理路径；不加这条，delete_todo 就能不弹窗删掉。
	{Method: http.MethodDelete, Path: "/api/apps/todo-app/api/todos/", Title: "删除待办"},
	// 待办模块（平台自带插件，不是托管应用）：删除要弹。
	{Method: http.MethodDelete, Path: "/api/todos/", Title: "删除待办"},
	// 清空已完成待办：一次删掉多条，同样不可恢复，AI 调用必须确认。
	{Method: http.MethodPost, Path: "/api/todos/", Suffix: "/clear-done", Title: "清空已完成待办"},

	// —— 启动会话：AI 开一条新会话并立刻跑起来，是替用户发起对话 ——
	// 新建会话本身（浏览器点「+」）不带 MCP 令牌，确认闸只拦 MCP 工具的调用。
	{Method: http.MethodPost, Path: "/api/ai/sessions", Title: "启动单聊会话", Describe: describeStartChat},
	// 运行工作流：只拦 POST /api/workflows/{id}/run；同一前缀下的改名、自动
	// 排版、生成名字不弹（Suffix 精确到子动作）。
	{Method: http.MethodPost, Path: "/api/workflows/", Suffix: "/run", Title: "运行工作流", Describe: describeWorkflowRun},

	// —— 发邮件：往外部世界送东西，判断错收不回来 ——
	{Method: http.MethodPost, Path: "/api/mail/send", Title: "发送邮件"},

	// —— 端口映射 ——
	//
	// 新增 / 修改 / 启停是用户随时能再改回来的小事，不弹（弹多了人会麻）。
	// 删除要弹：它抹掉的是用户自己起的名字、填的目标主机。
	{Method: http.MethodDelete, Path: "/api/proxy/ports", Title: "删除端口映射"},
	// 扫局域网也弹：这一下等于让 AI 去摸用户的内网（哪些设备开着哪些端口）。
	// 卡片上写清扫哪个网段、由谁去扫（服务端自己还是某台在线客户端）。
	{Method: http.MethodPost, Path: "/api/proxy/lan-scan", Title: "扫描局域网设备"},

	// —— 桥接器与扫描 ——
	// 撤销独立桥接器会移除用户登记/授权信息，扫描会摸桥接器所在内网，AI 调用
	// 必须由用户确认。映射的新增/修改/测试走 /api/proxy/ports 与
	// /api/connections/test，属于可逆或只读动作，不在此弹窗。
	{Method: http.MethodPost, Path: "/api/connections/scan", Title: "扫描设备所在网络"},
	{Method: http.MethodDelete, Path: "/api/connections/devices", Title: "撤销设备"},

	// —— 改知识库：改的是用户的资料 ——
	//
	// 知识库接口只有 GET 是纯读。其余都算危险：建库、删库、加文件、删文件、
	// 移动、重建索引。MCP 写工具走的正是这些路径，不登记就等于「专家可以
	// 悄悄删掉你的知识库」。检索（POST /api/kb/search）不弹——它是只读的，
	// 弹了会把每次提问都变成确认题。
	{Method: http.MethodPost, Path: "/api/kb/collections", Title: "新建知识库"},
	{Method: http.MethodPatch, Path: "/api/kb/collections", Title: "修改知识库"},
	{Method: http.MethodDelete, Path: "/api/kb/collections", Title: "删除知识库"},
	{Method: http.MethodPost, Path: "/api/kb/documents", Title: "往知识库添加文件"},
	{Method: http.MethodPatch, Path: "/api/kb/documents", Title: "修改知识库文件"},
	{Method: http.MethodDelete, Path: "/api/kb/documents", Title: "删除知识库文件"},
	{Method: http.MethodPost, Path: "/api/kb/documents/upload", Title: "上传文件到知识库"},
	{Method: http.MethodPost, Path: "/api/kb/documents/import", Title: "导入文件夹到知识库"},
	{Method: http.MethodPost, Path: "/api/kb/documents/url", Title: "从链接添加知识库文件"},
	{Method: http.MethodPost, Path: "/api/kb/documents/move", Title: "移动知识库文件"},
	{Method: http.MethodPost, Path: "/api/kb/documents/reindex", Title: "重建知识库文件索引"},
	{Method: http.MethodPost, Path: "/api/kb/documents/refresh", Title: "用原文件更新知识库文件"},
	{Method: http.MethodPost, Path: "/api/kb/reindex", Title: "重建知识库索引"},

	// —— 改配置：PATCH /api/config 能同时改密码、TLS、端口、密钥 ——
	//
	// MCP 侧改服务列表现在只发 mcp.servers 一段，但同一条路由也能改别的，
	// 所以这里拦的是整个配置写入；详情会列出具体改的是哪一段（见 detail.go）。
	{Method: http.MethodPatch, Path: "/api/config", Title: "修改配置"},

	// 自我提升的记忆：写入/删除会改每一轮提示词里注入的记忆，AI 调用前要确认。
	{Method: http.MethodPost, Path: "/api/self-improve/memory", Title: "写入记忆"},
	{Method: http.MethodDelete, Path: "/api/self-improve/memory/", Title: "删除记忆"},

	// 内置工具开关与项目技能来源走自己的端点，不在 /api/config 上；不登记
	// 就等于这些写入不弹窗。全局技能来源仍走 PATCH /api/config，已被上面拦住。
	{Method: http.MethodPut, Path: "/api/mcp/tools", Title: "修改内置工具开关", Describe: describeMCPToolSwitches},
	{Method: http.MethodPut, Path: "/api/skills/project-dirs", Title: "修改项目技能目录", Describe: describeProjectSkillDirs},
	{Method: http.MethodPut, Path: "/api/skills/project-repos", Title: "修改项目技能仓库", Describe: describeProjectSkillRepos},
	// 内置 MCP 的 skill_write：新建或改一条托管技能。AI 调它之前要用户点一下。
	{Method: http.MethodPost, Path: "/api/skills/write", Title: "写入技能", Describe: describeSkillWrite},

	// 专家的 MCP 服务列表一改，下一次会话就可能启动新的子进程，等于用户把
	// 机器交给模型去配置。创建专家不在内（那是显式动作，参数在界面上
	// 一目了然）；只拦「改已有专家的配置」。
	{Method: http.MethodPatch, Path: "/api/agents", Title: "修改专家配置"},
	{Method: http.MethodPatch, Path: "/api/agents/", Title: "修改专家配置"},
	// 智能体运行框架的配置：工具预算（轮数 / 工具调用 / 子任务 / 并发 / 命令
	// 超时）写在框架上、同一框架下所有专家共用，改它等于放开所有人的上限。
	// update_agent 的 tool_budgets 只发这一条路由，不登记就是「AI 一次静默调用
	// 就能把并发和超时放开」。
	{Method: http.MethodPatch, Path: "/api/harnesses", Title: "修改智能体运行框架配置"},
}

// Match 判断 method + path 是否命中需确认动作清单。
//
// 返回命中的规则；未命中返回 false。
func Match(method, reqPath string) (Rule, bool) {
	// 路径统一走 path.Clean，避免 "/api/tasks//1"、"/api/tasks/./1" 这类
	// 等价写法绕过前缀判断；末尾斜杠单独保留（http.ServeMux 自己也会清理）。
	cleaned := path.Clean(reqPath)
	if reqPath != "/" && strings.HasSuffix(reqPath, "/") {
		cleaned += "/"
	}
	for _, rule := range confirmRules {
		if rule.Method != "*" && !strings.EqualFold(rule.Method, method) {
			continue
		}
		if rule.Path == "" {
			continue
		}
		if strings.HasSuffix(rule.Path, "/") {
			// 子树：必须在前缀下面，且前缀本身不算（"/api/tasks/" ≠ "/api/tasks"）。
			if strings.HasPrefix(cleaned, rule.Path) && cleaned != rule.Path {
				if rule.Suffix != "" && !strings.HasSuffix(strings.TrimSuffix(cleaned, "/"), rule.Suffix) {
					continue
				}
				return rule, true
			}
			continue
		}
		if cleaned == rule.Path && rule.Suffix == "" {
			return rule, true
		}
	}
	return Rule{}, false
}

// Rules 返回清单副本，供测试与文档核对。
func Rules() []Rule {
	out := make([]Rule, len(confirmRules))
	copy(out, confirmRules)
	return out
}

// shortID 把路径里最后一段取出来当对象提示；不是数字 id 时返回空串。
func shortID(reqPath string) string {
	parts := strings.Split(strings.Trim(reqPath, "/"), "/")
	last := parts[len(parts)-1]
	if _, err := strconv.ParseInt(last, 10, 64); err != nil {
		return ""
	}
	return last
}
