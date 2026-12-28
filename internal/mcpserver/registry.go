package mcpserver

import (
	"encoding/json"
	"sort"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// RegisterFunc 是一个工具模块的注册函数：拿到 server 与回调客户端后，
// 自己调用 addTool 注册所负责的工具。
//
// 工具模块各占一个文件（tools_xxx.go），在 init() 里调 register(toolsXxx)。
// 新增模块不需要改本文件，也就不会和并行开发的模块冲突。
type RegisterFunc func(*mcp.Server, *Gateway)

// toolDef 是一条工具定义（已由 SDK 构造好 schema）。
type toolDef struct {
	tool *mcp.Tool
}

// registry 保存全部模块注册函数。只在各模块的 init() 与测试里读写；
// init 完成后就不再变化，无需加锁。
var registry []RegisterFunc

// register 由工具模块的 init() 调用。
func register(f RegisterFunc) {
	registry = append(registry, f)
}

// regEntry 是一条注册记录：工具定义 + 「把它注册到任意 server 上」的闭包。
//
// 存闭包而不是处理器，因为 mcp.AddTool 的处理器是 ToolHandlerFor[In,Out]，
// 每经过一次泛型调用就变成一个与 In/Out 绑定的具体类型，无法统一成
// mcp.ToolHandler；而闭包里已经捕获了具体的 In/Out，重新注册是类型安全的，
// schema 也由 SDK 再算一次（与直接注册完全一致）。
type regEntry struct {
	tool    *mcp.Tool
	install func(*mcp.Server)
}

// 登记表：addTool 每调用一次就追加一条（见 addtool.go）。
//
// 这是拿到「工具名 → 处理器」的唯一途径：SDK 的 mcp.AddTool 强制收
// *mcp.Server，在别的类型上用同名方法截获不到；*mcp.Server 也不导出工具表
// 或处理器。所以工具文件的注册入口改成 addTool，它先记在这里再交给 SDK。
var (
	regMu        sync.Mutex
	registration []regEntry
)

// recordRegistration 记录一次注册；同名以最新一次为准（SDK 的 AddTool 是替换语义）。
func recordRegistration(tool *mcp.Tool, install func(*mcp.Server)) {
	regMu.Lock()
	defer regMu.Unlock()
	for i, e := range registration {
		if e.tool.Name == tool.Name {
			registration[i] = regEntry{tool: tool, install: install}
			return
		}
	}
	registration = append(registration, regEntry{tool: tool, install: install})
}

// registeredEntries 返回登记表副本。
func registeredEntries() []regEntry {
	regMu.Lock()
	defer regMu.Unlock()
	out := make([]regEntry, len(registration))
	copy(out, registration)
	return out
}

// allRegistrations 返回全部注册函数（按注册顺序的副本）。
func allRegistrations() []RegisterFunc {
	out := make([]RegisterFunc, len(registry))
	copy(out, registry)
	return out
}

var (
	catalogOnce sync.Once
	catalogDefs []toolDef
)

// resetCaches 清空全部派生缓存，只给测试用（替换注册表后必须一并清掉）。
func resetCaches() {
	catalogOnce = sync.Once{}
	catalogEntryOnce = sync.Once{}
	catalogDefs, catalog, readOnlyNames = nil, nil, nil
	regMu.Lock()
	registration = nil
	regMu.Unlock()
}

// collectAll 跑一遍全部模块的注册，得到完整的工具定义表（不含任何过滤）。
//
// 模块注册函数拿到的 gw 是 nil：这是**纯登记**，不执行任何工具逻辑，
// 处理器内部只在被调用时才用到 gw。
func collectAll() []toolDef {
	catalogOnce.Do(func() {
		// 先清空登记表：collectAll 可能在被 resetCaches 冲掉缓存后重跑，
		// 而 addTool 是往 registration 里**追加**的，不清就会把每个工具登记两遍。
		regMu.Lock()
		registration = nil
		regMu.Unlock()
		// 在一个临时 Server 上完整注册一次，让每个工具的 addTool 把定义与处理器
		// 记进登记表。
		tmp := mcp.NewServer(&mcp.Implementation{Name: "clawbench-catalog", Version: "0"}, nil)
		for _, f := range allRegistrations() {
			f(tmp, nil)
		}
		entries := registeredEntries()
		catalogDefs = make([]toolDef, 0, len(entries))
		// 按名字去重：登记表本身是按名字覆盖的，但测试会在替换注册表时
		// 反复冲缓存，历史上出现过同一工具被记两次。去重放在这里最稳，
		// 上层拿到的目录永远是「一个名字一条」。
		seen := make(map[string]bool, len(entries))
		for _, e := range entries {
			if seen[e.tool.Name] {
				continue
			}
			seen[e.tool.Name] = true
			catalogDefs = append(catalogDefs, toolDef{tool: e.tool})
		}
	})
	return catalogDefs
}

// registerAll 把模块注册到真正的 server 上。
//
// enabled 为 nil 表示不过滤（全部注册）。这是**测试入口**用的语义，生产路径
// 永远传非 nil 的 map：开关加载失败时 Run 直接报错退出，不会以「全开」兜底。
//
// enabled 非 nil 时只注册它点名的工具；**空 map 表示一个都不注册**——用户
// 明确把工具全关掉就要真的全关，不能当成「没配置所以全开」。
func registerAll(srv *mcp.Server, gw *Gateway, enabled map[string]bool) {
	// 先把各模块完整跑一遍。其中的 addTool 会同时做两件事：记登记表，
	// 并按下面的 enabled 决定要不要直接注册到 srv。
	pass := srv
	if enabled != nil {
		pass = mcp.NewServer(&mcp.Implementation{Name: "clawbench-filter", Version: "0"}, nil)
	}
	for _, f := range allRegistrations() {
		f(pass, gw)
	}
	if enabled == nil {
		return
	}
	// 过滤：只把启用的工具重新注册到真正对外服务的 server 上。
	for _, e := range registeredEntries() {
		if !enabled[e.tool.Name] {
			continue
		}
		e.install(srv)
	}
}

// toolMeta 是工具的静态元数据（代码内维护，与开关无关）。
type toolMeta struct {
	Label        string
	Group        string
	ReadOnly     bool
	NeedsConfirm bool
}

// 分组按「属于产品的哪个功能区」划分，一组只装同一件事的工具，不再混装。
// 改动后必须同步三处，否则工具会静默落进前端「其他」兜底组：前端
// `GROUP_ORDER`（McpToolsDialog.vue）、两份 i18n 的 `mcpToolGroup`、
// `McpToolsDialog.test.ts` 里钉住「后端 Groups() == 前端 GROUP_ORDER」的测试。
//
// 分组键必须是英文 key：前端用它查 i18n 文案，也用它做分组匹配；返回中文
// 会让前端全部落到「其他」兜底组。
//
// 几条有意的边界：
//   - 知识库读写同组（kb）。按「会不会改数据」拆成两组，用户为了建一个库要
//     在两组之间来回找；危险与否由 NeedsConfirm 那一列单独标记，读屏和前端
//     文案都看它。
//   - 记忆（memory）单独一组，不跟技能（skill）合并：一个是自我提升存的长期
//     事实，一个是按需加载的技能文档，改的存储和入口都不是同一处。
//   - 凭证（secret）单独一组，不塞进「配置」：它们是交给第三方 CLI 使用的
//     钥匙，读写都涉及密钥，跟改偏好/改开关不是一类动作。
//   - 桥接器与映射探测（device）单独一组，不塞进端口映射（proxy）：映射表本身
//     归端口映射那组；这一组只管「有哪些桥接器」「让某台桥接器扫它的网段」
//     「测某条映射的目标通不通」。
//   - 用量与花费（usage）自成一类：它统计的是调用花费，既不是检索也不是任务。
//   - 模型提供商清单（list_model_providers）归专家组：它唯一的用途就是给
//     update_agent 的 provider_id 查 id。
const (
	GroupHistory  = "history"  // 对话记录：搜会话、项目清单、导出
	GroupKB       = "kb"       // 知识库：检索 + 写入
	GroupUsage    = "usage"    // 用量与花费
	GroupTask     = "task"     // 定时任务（含事件任务要先查的仓库绑定）
	GroupTodo     = "todo"     // 待办：列出 / 新建 / 修改 / 删除
	GroupWorkflow = "workflow" // 工作流：流程的读写与检查
	GroupDelegate = "delegate" // 委派
	GroupAgent    = "agent"    // 专家（含模型提供商清单）
	GroupSkill    = "skill"    // 技能：来源、同步与写入
	GroupMemory   = "memory"   // 自我提升记忆
	GroupMCP      = "mcp"      // MCP 服务、按专家的 MCP 策略、内置工具开关
	GroupProfile  = "profile"  // 用户的身份与偏好
	GroupSecret   = "secret"   // 凭证：交给第三方 CLI 使用的钥匙
	GroupDevice   = "device"   // 桥接器（设备）清单、扫它所在网段、按映射测目标
	GroupProxy    = "proxy"    // 端口映射
	GroupBrowser  = "browser"  // 浏览器自动化（驱动客户端左栏的「浏览器」页签）
)

// Groups 返回分组顺序，也是设置页弹窗里的展示顺序。
func Groups() []string {
	return []string{
		GroupHistory, GroupKB, GroupUsage, GroupTask, GroupTodo, GroupWorkflow, GroupDelegate, GroupAgent, GroupSkill,
		GroupMemory, GroupMCP, GroupProfile, GroupSecret, GroupDevice, GroupProxy,
		GroupBrowser,
	}
}

// toolMetas 是工具的静态分类表：中文标签、分组、是否只读、是否危险。
//
// 名字必须与 tools_*.go 里 AddTool 的 Name 一致；两者由测试钉住
// （缺一条元数据或多一条不存在的工具都会红），所以新增工具的人必须在这里补一行。
//
// 只读：list_* / get_* / search_* / query_usage，以及 export_session（只往
// .clawbench/exports/ 写一个自动清理的文本文件，不改任何用户数据、不弹确认框）。
// 危险：删除类 + 改配置。危险的工具即便被勾选启用，执行时仍由
// internal/confirm 强制弹窗——开关只决定「暴不暴露」，不放宽这一步。
var toolMetas = map[string]toolMeta{
	// ---- 对话记录：翻旧会话、看项目清单、导出 ----
	"search_conversations": {Label: "搜索历史对话", Group: GroupHistory, ReadOnly: true},
	"search_sessions":      {Label: "按会话搜索对话", Group: GroupHistory, ReadOnly: true},
	"list_projects":        {Label: "列出项目", Group: GroupHistory, ReadOnly: true},
	"get_message":          {Label: "读取历史消息", Group: GroupHistory, ReadOnly: true},
	"export_session":       {Label: "导出历史会话", Group: GroupHistory, ReadOnly: true},

	// ---- 知识库：检索、清单与写入全在一组（写入仍需确认，见 NeedsConfirm） ----
	"search_knowledge_base": {Label: "搜索知识库", Group: GroupKB, ReadOnly: true},
	"list_kb_collections":   {Label: "列出知识库合集", Group: GroupKB, ReadOnly: true},
	"list_kb_documents":     {Label: "列出知识库文档", Group: GroupKB, ReadOnly: true},
	// 知识库写操作：改的是用户的资料，一律危险，执行前弹窗由 internal/confirm 强制。
	"create_kb_collection":  {Label: "新建知识库", Group: GroupKB, NeedsConfirm: true},
	"delete_kb_collection":  {Label: "删除知识库", Group: GroupKB, NeedsConfirm: true},
	"add_kb_document":       {Label: "往知识库加文件", Group: GroupKB, NeedsConfirm: true},
	"delete_kb_document":    {Label: "删除知识库文件", Group: GroupKB, NeedsConfirm: true},
	"reindex_kb_collection": {Label: "重建知识库索引", Group: GroupKB, NeedsConfirm: true},

	// ---- 用量与花费：只统计花费，不属于检索也不属于任务 ----
	"query_usage": {Label: "查询用量与花费", Group: GroupUsage, ReadOnly: true},

	// ---- 定时任务 + 事件任务要先查的仓库绑定 ----
	"list_tasks":           {Label: "列出定时任务", Group: GroupTask, ReadOnly: true},
	"get_task":             {Label: "查看定时任务", Group: GroupTask, ReadOnly: true},
	"list_task_executions": {Label: "查看任务执行记录", Group: GroupTask, ReadOnly: true},
	// 仓库绑定只服务事件触发任务（没绑定就不会触发），所以归在任务组。
	"get_forge_binding": {Label: "查看仓库绑定", Group: GroupTask, ReadOnly: true},
	"create_task":       {Label: "新建定时任务", Group: GroupTask},
	"update_task":       {Label: "修改定时任务", Group: GroupTask},
	"delete_task":       {Label: "删除定时任务", Group: GroupTask, NeedsConfirm: true},

	// ---- 待办（独立插件 todo）：记「以后要处理的事」，记忆装不下的长内容 ----
	"list_todos":  {Label: "列出待办", Group: GroupTodo, ReadOnly: true},
	"add_todo":    {Label: "新建待办", Group: GroupTodo},
	"update_todo": {Label: "修改待办", Group: GroupTodo},
	"delete_todo": {Label: "删除待办", Group: GroupTodo, NeedsConfirm: true},

	// ---- 专家：含模型提供商清单（唯一用途是给 update_agent 的 provider_id 查 id） ----
	// ---- 工作流：流程的读写与检查 ----
	"list_workflows":       {Label: "列出工作流", Group: GroupWorkflow, ReadOnly: true},
	"get_workflow":         {Label: "查看工作流", Group: GroupWorkflow, ReadOnly: true},
	"check_workflow":       {Label: "检查工作流", Group: GroupWorkflow, ReadOnly: true},
	"create_workflow":      {Label: "新建工作流", Group: GroupWorkflow},
	"update_workflow":      {Label: "修改工作流", Group: GroupWorkflow},
	"delete_workflow":      {Label: "删除工作流", Group: GroupWorkflow, NeedsConfirm: true},
	"delegate_task":        {Label: "委派任务", Group: GroupDelegate},
	"delegate_session":     {Label: "编排成员会话", Group: GroupDelegate},
	"delegate_status":      {Label: "查询委派状态", Group: GroupDelegate, ReadOnly: true},
	"delegate_stop":        {Label: "停止委派任务", Group: GroupDelegate},
	"delegate_approve":     {Label: "处理委派审批", Group: GroupDelegate},
	"list_agents":          {Label: "列出专家", Group: GroupAgent, ReadOnly: true},
	"get_agent":            {Label: "查看专家", Group: GroupAgent, ReadOnly: true},
	"create_agent":         {Label: "新建专家", Group: GroupAgent},
	"update_agent":         {Label: "修改专家设置", Group: GroupAgent, NeedsConfirm: true},
	"delete_agent":         {Label: "删除专家", Group: GroupAgent, NeedsConfirm: true},
	"self_test_agent":      {Label: "专家自检", Group: GroupAgent},
	"deep_self_test_agent": {Label: "专家深度自检", Group: GroupAgent},
	"set_default_agent":    {Label: "设置默认专家", Group: GroupAgent, NeedsConfirm: true},
	"refresh_agent_models": {Label: "刷新专家模型", Group: GroupAgent},
	"list_model_providers": {Label: "列出模型提供商", Group: GroupAgent, ReadOnly: true},

	// ---- 技能：来源、同步与写入 ----
	//
	// There is deliberately NO `list_skills` tool here. It returned every
	// discovered skill with its absolute path, for every agent — which made the
	// per-agent skill whitelist meaningless: an agent could read the whole
	// catalog (including skills nobody ticked for it) and then open any of
	// them by path. The built-in agent has skill_list/skill_read instead, which
	// honor the whitelist. Settings > Skills and GET /api/skills stay as the
	// human-facing listing.
	"update_skill_dirs":  {Label: "修改技能目录", Group: GroupSkill, NeedsConfirm: true},
	"update_skill_repos": {Label: "修改技能仓库", Group: GroupSkill, NeedsConfirm: true},
	"refresh_skills":     {Label: "同步或重扫技能", Group: GroupSkill},
	// skill_write 与内置专家自带的那个是同一个工具（主进程 /api/skills/write
	// 跑的就是 internal/agentcore/tools.SkillWriteTool），所以规则一致：只写
	// 托管技能、old_string 唯一匹配、写后仍是合法技能；新建受 allow_create_skill 控制。
	"skill_write": {Label: "写入或修改技能", Group: GroupSkill, NeedsConfirm: true},

	// ---- 记忆（自我提升）：长期事实，跟技能不是一回事，单独一组 ----
	"memory_list":  {Label: "列出记忆", Group: GroupMemory, ReadOnly: true},
	"memory_write": {Label: "写入或删除记忆", Group: GroupMemory, NeedsConfirm: true},

	// ---- MCP 服务：服务清单、按专家的 MCP 策略、内置工具开关 ----
	"list_mcp_servers":        {Label: "列出 MCP 服务", Group: GroupMCP, ReadOnly: true},
	"update_mcp_servers":      {Label: "修改 MCP 服务列表", Group: GroupMCP, NeedsConfirm: true},
	"get_agent_mcp_policy":    {Label: "查看专家的 MCP 策略", Group: GroupMCP, ReadOnly: true},
	"update_agent_mcp_policy": {Label: "修改专家的 MCP 策略", Group: GroupMCP, NeedsConfirm: true},
	"list_mcp_tools":          {Label: "列出内置工具开关", Group: GroupMCP, ReadOnly: true},
	"update_mcp_tools":        {Label: "修改内置工具开关", Group: GroupMCP, NeedsConfirm: true},

	// ---- 身份与偏好：用户自己是谁、希望怎么被称呼 ----
	"get_user_profile":    {Label: "查看身份与偏好", Group: GroupProfile, ReadOnly: true},
	"update_user_profile": {Label: "修改身份与偏好", Group: GroupProfile, NeedsConfirm: true},

	// ---- 凭证（给第三方 CLI 的 MCP 工具）：读写都碰密钥，单独一组 ----
	"secret_list":    {Label: "列出凭证（名称与用途）", Group: GroupSecret, ReadOnly: true},
	"secret_http":    {Label: "用凭证发 HTTP 请求", Group: GroupSecret, NeedsConfirm: true},
	"secret_run":     {Label: "用凭证执行命令", Group: GroupSecret, NeedsConfirm: true},
	"secret_request": {Label: "向用户索要凭证", Group: GroupSecret},

	// ---- 桥接器与映射探测：桥接器清单、扫它所在网段、按映射测目标 ----
	//
	// 与端口映射分开：建/改/删/启停映射都在端口映射那组（forwarded_ports 一张
	// 表），这组只读桥接器清单、触发某台设备扫描、对一条已有映射做探测。
	"list_devices":        {Label: "列出桥接器", Group: GroupDevice, ReadOnly: true},
	"scan_device_network": {Label: "扫描桥接器所在网络", Group: GroupDevice, NeedsConfirm: true},
	"test_mapping":        {Label: "测试映射目标", Group: GroupDevice},

	// ---- 端口映射（读写设置里「端口映射」那张表） ----
	//
	// 只有 list 与 scan_server_ports 标只读。删除与扫局域网是危险动作，由
	// internal/confirm 的规则清单强制弹窗（只拦带 MCP 令牌的调用）；新增 /
	// 修改 / 启停不弹（可逆）。
	"list_port_mappings":       {Label: "列出端口映射", Group: GroupProxy, ReadOnly: true},
	"add_port_mapping":         {Label: "新增端口映射", Group: GroupProxy},
	"update_port_mapping":      {Label: "修改端口映射", Group: GroupProxy},
	"delete_port_mapping":      {Label: "删除端口映射", Group: GroupProxy, NeedsConfirm: true},
	"set_port_mapping_enabled": {Label: "启用或停用端口映射", Group: GroupProxy},
	"scan_server_ports":        {Label: "扫描服务端本机端口", Group: GroupProxy, ReadOnly: true},
	"scan_lan_devices":         {Label: "扫描局域网设备", Group: GroupProxy, NeedsConfirm: true},

	// ---- 浏览器（驱动桌面客户端左栏的「浏览器」页签） ----
	// 只读 = 不改页面：snapshot / screenshot / find / clients / tabs / cookies /
	// network_requests / network_request。其余都会动页面（导航、点击、输入、
	// 按键、滚动、悬浮、下拉框、等、答弹窗），不标只读——「只选只读」这个
	// 按钮的意义就在于让用户能只开那几个不会改东西的工具。browser_find 不改
	// 页面（只是找到元素并给个编号），但它会让页面多一个标记属性，仍按只读
	// 处理：它不导航也不点击。
	"browser_clients":    {Label: "列出能跑浏览器的客户端", Group: GroupBrowser, ReadOnly: true},
	"browser_use_client": {Label: "选定浏览器用哪个客户端", Group: GroupBrowser},
	"browser_navigate":   {Label: "在浏览器里打开网址", Group: GroupBrowser},
	"browser_back":       {Label: "浏览器后退一页", Group: GroupBrowser},
	"browser_snapshot":   {Label: "查看浏览器当前页面", Group: GroupBrowser, ReadOnly: true},
	"browser_screenshot": {Label: "截取浏览器画面", Group: GroupBrowser, ReadOnly: true},
	"browser_click":      {Label: "点击浏览器里的元素", Group: GroupBrowser},
	"browser_type":       {Label: "在浏览器里填写文字", Group: GroupBrowser},
	"browser_press":      {Label: "在浏览器里按键", Group: GroupBrowser},
	"browser_scroll":     {Label: "滚动浏览器页面", Group: GroupBrowser},
	"browser_hover":      {Label: "在浏览器里悬浮到元素上", Group: GroupBrowser},
	"browser_select":     {Label: "在浏览器里选下拉框", Group: GroupBrowser},
	"browser_find":       {Label: "按文字在浏览器里找元素", Group: GroupBrowser, ReadOnly: true},
	"browser_wait":       {Label: "等浏览器页面出现变化", Group: GroupBrowser},
	"browser_dialog":     {Label: "回答浏览器的弹窗", Group: GroupBrowser},
	"browser_tabs":       {Label: "列出浏览器标签", Group: GroupBrowser, ReadOnly: true},
	"browser_tab":        {Label: "切换浏览器标签", Group: GroupBrowser},
	"browser_new_tab":    {Label: "新开浏览器标签", Group: GroupBrowser},
	"browser_close_tab":  {Label: "关闭浏览器标签", Group: GroupBrowser},
	// 在页面里跑模型给的脚本。非只读：它能改页面、能用站点的登录态发请求，
	// 「只留只读」不该把它放出去。不加 NeedsConfirm：默认靠工具开关控制
	// （用户在设置里不勾它就不暴露），没有单开接口路径。
	"browser_evaluate": {Label: "在浏览器里执行脚本", Group: GroupBrowser},
	// 下面三个只有桌面端能做（HttpOnly Cookie、网络请求状态码与响应体，
	// browser_evaluate 都拿不到）。都标只读：它们不改页面、不发请求。
	// 注意 browser_cookies 交出的 HttpOnly 会话 Cookie 与 evaluate 同级敏感
	// ——evaluate 被排除在「只选只读」外是因为它能改页面 / 用登录态发请求，
	// 而 cookies 只是读、不写也不发，所以留在只读里；想更保守就别勾它。
	"browser_cookies":          {Label: "读取浏览器当前站点的 Cookie", Group: GroupBrowser, ReadOnly: true},
	"browser_network_requests": {Label: "列出浏览器页面发出的网络请求", Group: GroupBrowser, ReadOnly: true},
	"browser_network_request":  {Label: "查看一条网络请求的详情", Group: GroupBrowser, ReadOnly: true},
}

// ToolInfo 是 GET/PUT /api/mcp/tools 里描述一个工具的形状。
type ToolInfo struct {
	Name         string `json:"name"`
	Label        string `json:"label"`
	Group        string `json:"group"`
	Description  string `json:"description"`
	ReadOnly     bool   `json:"readOnly"`
	NeedsConfirm bool   `json:"needsConfirm"`
	// Bytes 是这个工具定义（名称 + 描述 + 输入 schema）序列化后的字节数，
	// 用于让用户直观看到「勾选它要占多少上下文」。
	Bytes   int  `json:"bytes"`
	Enabled bool `json:"enabled"`
}

// catalogEntry 是 Catalog 的原始数据：某个工具的全部静态信息（enabled 由调用方决定）。
type catalogEntry struct {
	Name         string
	Label        string
	Group        string
	Description  string
	ReadOnly     bool
	NeedsConfirm bool
	Bytes        int
}

// 目录与默认启用集合在进程内只算一次。
var (
	catalogEntryOnce sync.Once
	catalog          []catalogEntry
	readOnlyNames    []string
)

// toolNames 返回全部业务工具名（不含临时验证用的 ping）。
func toolNames() []string {
	entries := catalogEntries()
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name)
	}
	return names
}

// catalogEntries 返回按分组顺序排好的应用目录。
func catalogEntries() []catalogEntry {
	catalogEntryOnce.Do(func() {
		// 先清空：缓存被测试冲掉后会重跑，而下面是 append，
		// 不清就会把每个工具记两遍（目录里出现重复项）。
		defs := collectAll()
		catalog = make([]catalogEntry, 0, len(defs))
		readOnlyNames = nil
		groupOrder := map[string]int{}
		for i, g := range Groups() {
			groupOrder[g] = i
		}
		for _, d := range defs {
			name := d.tool.Name
			if _, ok := toolMetas[name]; !ok {
				// 有工具没登记元数据：宁可在启动期炸掉，也不要悄悄少一个工具
				// 或让它落进哪个不知道的分组。测试会先一步抓到。
				panic("mcpserver: 工具 " + name + " 缺少元数据（见 toolMetas）")
			}
			meta := toolMetas[name]
			catalog = append(catalog, catalogEntry{
				Name:         name,
				Label:        meta.Label,
				Group:        meta.Group,
				Description:  d.tool.Description,
				ReadOnly:     meta.ReadOnly,
				NeedsConfirm: meta.NeedsConfirm,
				Bytes:        toolDefBytes(d.tool),
			})
		}
		sort.SliceStable(catalog, func(i, j int) bool {
			gi, gj := groupOrder[catalog[i].Group], groupOrder[catalog[j].Group]
			if gi != gj {
				return gi < gj
			}
			return catalog[i].Name < catalog[j].Name
		})
		for _, e := range catalog {
			if e.ReadOnly {
				readOnlyNames = append(readOnlyNames, e.Name)
			}
		}
	})
	return catalog
}

// toolDefBytes 是工具定义序列化后的大小。
func toolDefBytes(t *mcp.Tool) int {
	b, err := json.Marshal(t)
	if err != nil {
		return 0
	}
	return len(b)
}

// Catalog 返回工具清单，enabled 为当前启用集合；enabled 为 nil 表示「全部」。
func Catalog(enabled map[string]bool) []ToolInfo {
	entries := catalogEntries()
	out := make([]ToolInfo, 0, len(entries))
	for _, e := range entries {
		out = append(out, ToolInfo{
			Name:         e.Name,
			Label:        e.Label,
			Group:        e.Group,
			Description:  e.Description,
			ReadOnly:     e.ReadOnly,
			NeedsConfirm: e.NeedsConfirm,
			Bytes:        e.Bytes,
			Enabled:      enabled == nil || enabled[e.Name],
		})
	}
	return out
}
