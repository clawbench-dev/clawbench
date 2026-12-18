# 智能体知识库绑定与名单清理（设计文档）

日期：2026-12-18
状态：待实施
关联：`internal/model/mcp.go`、`internal/model/agent.go`、`internal/agentstore/store.go`、`internal/handler/agent.go`、`internal/mcpserver/builtin.go`、`internal/plugin/kb/kb.go`、`internal/kb/`、`internal/dbschema/schema.go`、`internal/db/schema_init.go`、`web/src/components/settings/AgentMCPDrawer.vue`、`web/src/components/settings/AgentSkillsDrawer.vue`、`docs/spec/features/knowledge-base.md`、`docs/spec/features/mcp.md`

## 一句话

给每个智能体加一份「知识库勾选清单」，形状与 MCP / 技能完全一样（`picked` / `unpicked` 两份名单），并且在 MCP 子进程的启动命令里带上智能体身份，让主进程能在接口层按这份名单拦住越权访问；顺带把 MCP / 技能 / 知识库三类名单里指向「已经不存在的东西」的垃圾条目清掉。

## 先对齐叫法

| 说法 | 在这套系统里指什么 |
|---|---|
| **知识库** | 一个 collection（`kb_collections` 一行），有整数 id、名字、归属（全局 / 某个项目） |
| **名单** | 每个智能体存的两份字符串数组：显式勾上的、显式取消的。MCP 叫 `picked` / `unpicked`，技能叫 `skill_allow` / `skill_unpicked` |
| **默认表** | 两份名单都没写时怎么判：ClawBench 自带、应用自带、你主动加的默认勾上；扫描发现的默认不勾 |
| **内置 MCP 服务** | 那条叫 `clawbench` 的虚拟服务，50 个工具，启动命令是本进程的 `--mcp-server` |
| **第三方 MCP 服务** | 你在设置里配的 `mcp.servers` 里的条目（stdio / http / sse） |
| **身份头** | MCP 子进程回调主进程时带的「我是哪个智能体」请求头（本次新增） |

## 为什么不能靠「不给它这个工具」

模型能自己填工具参数。只声明了库 X 的搜索工具，模型照样能传 `collection_ids: [Y]`；`search_knowledge_base` 的 `collection_ids` 就是模型自己填的（`internal/mcpserver/tools_search.go:481`）。所以权限必须在**执行的那一端**判——也就是主进程的 HTTP 接口。

## 为什么身份必须走启动命令，不能走工具参数

模型也能往工具参数里写 `clawbench_agent_id`。内置智能体确实是程序注入的（`internal/agentcore/mcptools/tool.go` 的 `withCallerContext`），但外部 CLI 的模型可以自己写一个别的智能体 id，服务端的中间件会直接信任它（`internal/mcpserver/callerctx.go` 只负责摘键和放 context，不做校验）。它现在用来记记忆来源没问题，**不能当权限依据**。

启动命令是平台生成的，模型改不了。所以：

- **内置服务**：`BuiltinServer()` 生成的命令里加 `--agent-id <id>`
- **第三方服务**：参数里支持 `{{AGENT_ID}}` 占位符，发给某个智能体时替换

## 一、知识库绑定

### 1.1 存储

`agents` 表加一列 `kb_collections TEXT NOT NULL DEFAULT '{"picked":[],"unpicked":[]}'`。

- DDL 加在 `internal/dbschema/schema.go` 的 agents 表（紧跟 `mcp_servers` 那一行）。
- 老库补列：`internal/db/schema_init.go` 按现有 `mcp_servers` / `skill_allow` 的写法加一段 `pragma_table_info` 检查 + `ALTER TABLE`。
- 存的是**库的 id**，不是名字。知识库可以改名（`PATCH /api/kb/collections` 支持），存名字改一次名绑定就断了。

形状与 MCP 完全一致：

```go
type KBCollectionPolicy struct {
    Picked   []int64 `json:"picked,omitempty"`
    Unpicked []int64 `json:"unpicked,omitempty"`
}
```

判断函数与 `model.ServerPicked` 同构：

```
func CollectionPicked(policy KBCollectionPolicy, id int64) bool
  1. 在 Picked 里 → 勾
  2. 在 Unpicked 里 → 不勾
  3. 两边都没有 → 勾（默认表：新加的知识库自动给所有智能体）
```

**已定**：新建一个知识库，默认给所有智能体。因为「两边都没有 → 勾」，所以新建的库不在任何人的取消名单里，自动对所有智能体生效——与技能 / MCP 的规则一致。**后果要写进界面文案**：一个当初只被允许看某几个库的智能体，也会自动获得以后新建的库。抽屉里加一句说明。

三种状态用两份名单表达：

| 用户要的 | 名单长相 |
|---|---|
| 全都要 | 两份都空 |
| 只要某几个 | 勾上的那几个进 `picked`，其余进 `unpicked` |
| 一个都不要 | 所有现存库进 `unpicked` |

### 1.2 读写路径

| 位置 | 改什么 |
|---|---|
| `internal/agentstore/store.go:80` `LoadAgentsFromDB` | SELECT 加列、scan、解析 JSON |
| `internal/agentstore/store.go:401` `encodeAgentJSONColumns` | 序列化 + normalize |
| `internal/agentstore/store.go:808` `agentPolicySetClauses` | 补丁写入（`KBCollections != nil` 时 `addSet`） |
| `internal/agentstore/store.go:271` `UpdateAppAgentFields` | 应用同步时按清单覆盖（与 skill / mcp 同列） |
| `internal/agentstore/store.go:661` `AgentPatch` | 加 `KBCollections *model.KBCollectionPolicy` |
| `internal/agentstore/store.go:1158` 复制智能体 | 深拷贝新字段 |
| `internal/model/refresh.go:735` | SELECT 列表加列（这条是另一处读智能体的 SQL，容易漏） |
| `internal/handler/agent.go:1381` | PATCH 解析 `kb_collections`（照 `decodeMCPChecklist` 写一个 `decodeKBChecklist`） |
| `internal/handler/agent.go:1628` `UpdateAgent` 闭包 | 把新字段拷进发布的智能体对象（切片也要拷，理由同 MCP） |

⚠️ **`model/refresh.go` 里那份 SELECT 必须一起改**，它和 `agentstore.LoadAgentsFromDB` 是两条独立的读路径，漏一处表现为「重启后绑定丢失」。

### 1.3 接口

`PATCH /api/agents` 接受 `kb_collections: {picked:[1,2], unpicked:[3]}`。

新接口 `GET /api/agents/{id}/kb-collections`（照 `GET /api/agents/{id}/skills` 的形状）：返回当前所有可见的知识库 + 各自的勾选状态，供抽屉渲染。

- 形状：`{collections: [{id, name, scope, description, doc_count, selected}], project_path}`。
- 只列当前项目可见的库（`kb.ListCollections(projectID)`，与知识库面板同一口径）。
- `selected` 由服务端算（`CollectionPicked`），前端不算——与技能接口一致。

同步 `internal/api/openapi.yaml`（新增这个路径 + `kb_collections` 字段说明）。

### 1.4 界面

新组件 `web/src/components/settings/AgentKBDrawer.vue`，直接复用三个现成零件：

- `AgentCapabilityDrawer`（抽屉外壳）
- `CapabilityFilterBar`（过滤按钮 + 搜索 + 全选）
- `CapabilityRow`（一行一个勾选框）
- 过滤逻辑 `useCapabilityFilter.ts`（MCP / 技能 / 全局技能页三处已共用）

过滤按钮按知识库自己的分类：全部 / 全局库 / 当前项目库。搜索按库名 + 说明。

入口加在 `web/src/components/settings/SettingsAgentDetail.vue` 的能力分组里（`mcp_policy` / `skills_policy` 那两行之后），key 用 `kb_policy`，`handleEditToggle` 里加一个分支打开抽屉。

文案（`web/src/i18n/locales/zh.ts` / `en.ts`，键名照 `agentCapabilitySkillsDesc` 的风格）：标题「知识库」、说明「勾选这个智能体能访问哪些知识库」、以及新库自动生效那句提示。

前端类型：`web/src/composables/useAgents.ts` 的 `AgentRecord` 加 `kbCollections?: { picked?: number[]; unpicked?: number[] }`。

### 1.5 权限落地：身份怎么传到主进程

三步，缺一不可。

**① 启动命令带身份**

- `internal/mcpserver/builtin.go:42` 的 `BuiltinServer()` 目前无参数。`model.RegisterBuiltinServer` 注册的回调签名要改成 `func(agentID string) (MCPServer, bool)`，`BuiltinServer(agentID)` 在 `Args` 里加 `--agent-id <agentID>`。
- 调用点：`internal/model/mcp.go:409` `ResolveMCPServers(agentID, caps)` 里 `builtinServerProvider()` 改成 `builtinServerProvider(agentID)`；`versionServers` 里那处（`:575`）同样传。
- ⚠️ `versionServers` 拿到的服务列表参与「策略变了要不要重连」的哈希。命令里多了 `--agent-id`，同一个智能体的哈希不变，没问题；但**别把 agentID 写进哈希以外的路径**——现有测试 `TestMCPPolicyVersion_*` 会钉住这一点。

**② 子进程解析并带上身份头**

- `cmd/server/main.go:929` 的 `--mcp-server` 分支：照 `--data-dir` 的写法（`:884` 那段 `for i, arg := range os.Args[1:]`）多读一个 `--agent-id`。
- `internal/mcpserver/server.go:19` `Run(ctx, dataDir)` 加参数 `agentID`，传给 `NewGateway`。
- `internal/mcpserver/gateway.go:62` `Gateway` 加字段 `agentID`，`do()`（`:256`）在设 `X-ClawBench-MCP-Token` 那行旁边加一个身份头。头名建议 `X-ClawBench-Agent-ID`（与 `internal/handler/apps.go:135` 的 `X-ClawBench-App-ID` 同族）。
- 空值时**不发这个头**（老配置、第三方服务没写占位符都属于这种情况）。

**③ 主进程校验并使用**

- 身份头**必须与令牌一起校验**，不能单独认它——浏览器也能发请求头。现有 `middleware.IsMCPTokenRequest`（`internal/middleware/mcp_token.go:51`）判的是令牌 + 本机 + Origin。在 `internal/middleware` 里加一个 `MCPAgentID(r *http.Request) (string, bool)`：只有 `ClassifyMCPToken(r) == MCPAuthValid` 时才返回头里的值。
- `internal/plugin/kb/kb.go:200` 的 `kbRequireCollectionAccess` 是所有集合访问的唯一卡口（18 个调用点），在那里加一层：**带合法身份头的请求，还要过「这个智能体勾没勾这个库」**。不带身份头的请求（浏览器、旧版子进程）保持现状，只按项目归属校验。
- `ServeKBCollections` 的 GET 分支（`:219`）：带身份时按名单过滤列表，让模型看不到没勾的库（减少它乱猜 id）。
- `ServeKBSearch`（`:759`）：带身份时把 `collection_ids` 空值解析成「这个智能体勾上的库 ∩ 当前项目可见」，并且对显式传进来的 id 做同样的校验（`kb.Search` 已经对「不属于当前项目」的 id 返回 `ErrAccessDenied`，把它扩成「按名单校验」）。

**写操作自动一起管**：`create_kb_collection` / `delete_kb_collection` / `add_kb_document` / `delete_kb_document` / `reindex_kb_collection`（`internal/mcpserver/tools_kb_write.go`）全部只是 `gw.Post("/api/kb/...")` 转发，主进程接口那一层拦住就都拦住了。**不需要在工具层再写一套判断**。

`create_kb_collection` 是例外：新建的库不在任何人的名单里，按「两边都没有 → 勾」它对所有智能体自动可见，所以不需要额外放行。

### 1.6 第三方 MCP 服务的 `{{AGENT_ID}}`

第三方服务的定义是全局共享的一条，不是每个智能体一条。要让它们也知道自己是谁：

- `internal/model/mcp.go:409` `ResolveMCPServers` 返回之前，把每条服务的 `Args` / `Env` 里的 `{{AGENT_ID}}` 替换成传入的 agentID。
- 仓库里已有同类做法：应用自带的 MCP 服务有 `{{APP_DIR}}` 占位符（`internal/handler/apps.go:68`）。
- **不写占位符 = 不带身份 = 不做智能体级限制**（只按原有项目归属校验）。这是有意的：否则用户现有的服务配完就全挂。代价是配漏了会静默失去限制，所以设置页 MCP 列表那一行要提示一句。
- 占位符替换发生在**解析期**，不在存储期——配置里永远存着 `{{AGENT_ID}}` 原文。

## 二、三类名单的清理

### 2.1 现状（已核对代码）

三类名单在后端都只做了「去重 + 去空 + 规范化」，**没有任何一步检查「这个名字现在还存不存在」**：

- MCP：`internal/model/mcp.go:160` `Normalized()` / `:183` `ToChecklist()`
- 技能：`internal/model/skills.go:210` `NormalizeSkillNames`
- 知识库：本次新增，直接照抄上面的写法

所以删一个服务 / 删一个技能 / 删一个库，名单里那一项会永久留着。**因为判定是按候选列表逐条查名单的**（`ServerPicked` / `SkillPicked`），查不到的项永远不会被问到，所以没有任何错误表现——纯垃圾数据。

唯一的真实后果是**同名复活**：删掉服务 A，名单里留着 "A"；以后新建一个也叫 "A" 的服务，所有当初取消过 A 的智能体直接变成「取消新 A」。技能同理（市场卸载后重装同一个技能）。

### 2.2 清理做成一套机制

三类名单结构完全一样（两份字符串名单），清理逻辑也就一样。放一个新包 `internal/policylist`（按 AGENTS.md「新功能默认开新包」，不塞进 model）：

```
// Prune 返回去掉「指向已不存在对象」的条目后的名单。
// keep 是「现在还存在的东西」的集合（不是「能勾的候选」）。
func Prune(names []string, exists func(string) bool) []string
func PruneIDs(ids []int64, exists func(int64) bool) []int64
```

⚠️ 判断依据是**存在**而不是**可选**。两者不一样：技能有一类「该智能体原生」的技能不在候选列表里（它自己会读，平台不注入），但它是存在的——按候选列表判会把这类名字当垃圾清掉。

### 2.3 两个清理点

**① 删除时立刻清**

| 删什么 | 在哪清 |
|---|---|
| 知识库 | `internal/kb/kb.go:606` `DeleteCollection` 的调用方（`internal/plugin/kb/kb.go` 的 DELETE 分支）+ `internal/service/project_delete.go:138` 删项目时连带删库 |
| MCP 服务 | `internal/handler/settings.go:2086` 附近（`mcp.servers` 写入后）+ `internal/market/install_mcp.go:107` |
| 技能 | 技能没有单一删除入口（目录 / Git 仓库 / 市场三种来源删法不同），统一在 `internal/skill/registry.go` 的扫描之后做 |

清理动作本身：读全部智能体 → 去掉不在集合里的项 → 写回。为了不逐个入口写一遍，做成一个函数挂在各自包的入口上，比如 `agentstore.PruneMCPServers(exists func(string) bool)`。

**② 加载时兜底**

打开智能体详情（`GET /api/agents` / `GET /api/agents/{id}/skills` / 新的知识库接口）时，如果名单里有查不到的项就顺手删掉。

这一层比第一层重要，因为第一层总有漏掉的入口（直接改 `config.yaml` 删服务、手动删技能目录都不走接口）。第一层还是要有的原因是第二层只在有人打开界面时才生效。

## 三、明确的边界

这套挡住的是**模型改参数越权**：模型知道有库 Y，但传 `collection_ids: [Y]` 会被拒。

挡不住**智能体自己读文件拼请求**：令牌文件（`{数据目录}/mcp-gateway.json`）是本机可读的，能跑命令的智能体可以自己拼一个带别的 id 的请求。要做到后者得给每个智能体发不同令牌，但令牌还是落在同一个用户能读的文件里，收益不大。这个边界与现有 `clawbench` 令牌的设计一致，本次不变。

## 四、不在本次范围

- **同名复活**的根子是名单存的是名字。MCP / 技能存名字是既成事实（改名会让用户的勾选丢失），不动它。清理能缓解——删掉之后名字立刻被摘掉，就不会留到以后复活。
- **知识库自动注入聊天片段**：查了代码，这个功能已经删掉（`auto_inject` 相关只剩 `internal/cfgmigrate` 里的迁移代码，`internal/service/session_share_payload.go:569` 只剩分享时剥离 `kbRefs` 的兼容）。所以现在能拿到知识库内容的只有 MCP 工具这一条路，没有第二条要管。
- **群聊 / 定时任务**里的智能体身份：它们走的是同一条 MCP 启动路径，自动覆盖，不需要额外处理。
