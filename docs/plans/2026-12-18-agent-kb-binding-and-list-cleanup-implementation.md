# 智能体知识库绑定与名单清理（实施手册）

日期：2026-12-18
**设计来源（唯一事实来源，不要推翻其决策）：** `docs/plans/2026-12-18-agent-kb-binding-and-list-cleanup-design.md`

**Goal：** 每个智能体多一份「知识库勾选清单」（形状与 MCP / 技能完全一样），MCP 子进程启动命令带上智能体身份，主进程在知识库接口层按名单拦越权；顺带清掉三类名单里指向「已不存在对象」的垃圾条目。

**Tech Stack：** Go 1.26（`modernc.org/sqlite`，无 cgo）、Vue 3 + TypeScript、vitest。**零新增依赖。**

---

## 0. 开工前必读

### 0.1 硬约束（踩了会出真事）

| 约束 | 为什么 |
|---|---|
| **不改 `clawbench` 内置服务在服务列表里的名字** | 用户在外部智能体里看到的服务名就是它，改名会让同名自定义服务失去覆盖关系（`internal/mcpserver/builtin.go:22` 有注释） |
| **身份头只能与令牌一起校验** | 浏览器也能发请求头。单独认身份头 = 任何人可冒充任意智能体 |
| **`model/refresh.go` 的 SELECT 与 `agentstore.LoadAgentsFromDB` 是两条独立读路径** | 漏一处 = 重启后绑定丢失 |
| **清理按「存在」判，不按「能勾的候选」判** | 技能有一类「该智能体原生」的技能不在候选列表里但确实存在（`internal/skill/types.go:31` 的 `SourceOwnNative`），按候选判会误删 |
| **`versionServers` 与 `ResolveMCPServers` 的过滤规则必须一致** | 不一致 = 策略变了哈希不变 = 会话不重连（`internal/model/mcp.go:550` 有注释钉住） |
| **跑测试前先看有没有并发** | `ps -eo pid,ppid,etime,cmd \| grep -E "vitest\|go test\|npm run build" \| grep -v grep`。绝不并行 `npm run build` 与全量 vitest |

### 0.2 已实测的锚点

- `--mcp-server` 分派在 `cmd/server/main.go:929`（`hasFlag("--mcp-server")`）
- `--data-dir` 的读法在 `cmd/server/main.go:884`（`for i, arg := range os.Args[1:]` 手动扫）
- `BuiltinServer()` 在 `internal/mcpserver/builtin.go:42`，**当前无参数**
- `RegisterBuiltinServer` 在 `internal/model/mcp.go:89`，回调签名 `func() (MCPServer, bool)`
- `ResolveMCPServers` 在 `internal/model/mcp.go:409`，`versionServers` 在 `:553`
- `Gateway.do` 在 `internal/mcpserver/gateway.go:256`，设令牌头在 `:278`
- `NewGateway` 在 `internal/mcpserver/gateway.go:64`，`Run` 在 `internal/mcpserver/server.go:19`
- `IsMCPTokenRequest` / `ClassifyMCPToken` 在 `internal/middleware/mcp_token.go:51` / `:60`
- `kbRequireCollectionAccess` 在 `internal/plugin/kb/kb.go:200`，**18 个调用点**（所有集合访问的唯一卡口）
- `kb.DeleteCollection` 在 `internal/kb/kb.go:606`；删项目连带删库在 `internal/service/project_delete.go:138`
- `mcp.servers` 写入后发布快照在 `internal/handler/settings.go:2086`；市场装 MCP 在 `internal/market/install_mcp.go:107`
- 前端抽屉三件套：`AgentCapabilityDrawer.vue` / `CapabilityFilterBar.vue` / `CapabilityRow.vue`，过滤逻辑 `web/src/composables/useCapabilityFilter.ts`
- 智能体详情页能力分组在 `web/src/components/settings/SettingsAgentDetail.vue:981`（`mcp_policy` 行）/`:992`（`skills_policy` 行），抽屉打开逻辑在 `:544`
- 前端补丁函数 `patchAgentField` 在 `web/src/composables/useSettingsConfig.ts:1041`
- 应用身份头的先例：`X-ClawBench-App-ID`，`internal/handler/apps.go:135`

---

## 1. 任务总览

```
阶段 1 存储与模型
  T1 model.KBCollectionPolicy + CollectionPicked
  T2 agents 表加列 + 老库补列
  T3 agentstore 读写（4 处）+ model/refresh.go 的 SELECT

阶段 2 接口
  T4 PATCH /api/agents 收 kb_collections
  T5 GET /api/agents/{id}/kb-collections（照 skills 接口的形状）

阶段 3 身份与鉴权（最高风险）
  T6 内置服务启动命令带 --agent-id（改回调签名，波及 4 处调用）
  T7 子进程解析 --agent-id + Gateway 发身份头
  T8 middleware.MCPAgentID + kb 接口按名单过滤
  T9 第三方服务的 {{AGENT_ID}} 占位符

阶段 4 名单清理
  T10 internal/policylist 包
  T11 删除时立刻清（库 / MCP / 技能）
  T12 加载时兜底

阶段 5 界面
  T13 AgentKBDrawer.vue + 入口 + i18n
  T14 新库自动生效的提示文案

阶段 6 文档与验证
  T15 openapi.yaml + docs/spec
  T16 端到端验证
```

**依赖：** T2→T1；T3→T1+T2；T4/T5→T1；T6→（无）；T7→T6；T8→T5+T7；T9 可与 T6-T8 并行（不同文件）；T11→T10；T13→T4+T5；T15→T4+T5+T8。

**可并行：** T10/T11/T12（清理）与 T6/T7/T8（身份）完全独立，不同文件；T13/T14（前端）在 T5 冻结响应形状后可与 T8 并行。

---

## 2. 逐任务

### T1 — `model.KBCollectionPolicy`

新文件 `internal/model/kbpolicy.go`：

```go
type KBCollectionPolicy struct {
    Picked   []int64 `json:"picked,omitempty"`
    Unpicked []int64 `json:"unpicked,omitempty"`
}
```

- `Normalized()`：去重、去 0 与负数、排序（排序是硬要求——哈希和测试都要确定性）。
- `CollectionPicked(policy KBCollectionPolicy, id int64) bool`：在 Picked → true；在 Unpicked → false；两边都没有 → **true**（默认表）。
- `Agent.KBCollections` 字段加在 `internal/model/agent.go`（照 `MCPServers` 的位置和 json tag 风格）。

测试 `internal/model/kbpolicy_test.go`：三个分支 + 空名单默认勾 + 规范化去重排序。

### T2 — 加列

- `internal/dbschema/schema.go:542` 那几行旁边加：
  ```sql
  kb_collections TEXT NOT NULL DEFAULT '{"picked":[],"unpicked":[]}',  -- per-agent KB checklist (ids)
  ```
- `internal/db/schema_init.go:2637` 那段（`pragma_table_info('agents')` + `ALTER TABLE`）照抄一份，列名 `kb_collections`。

### T3 — 读写

按 MCP / 技能那几处逐个照抄，**一共 5 处，漏一处就丢数据**：

1. `internal/agentstore/store.go:80` `LoadAgentsFromDB` — SELECT 列表 + scan + `json.Unmarshal` 解析
2. `internal/agentstore/store.go:401` `encodeAgentJSONColumns` — 序列化（nil → `"[]"`，同技能的处理）
3. `internal/agentstore/store.go:808` `agentPolicySetClauses` — `patch.KBCollections != nil` 时 `addSet("kb_collections", ...)`
4. `internal/agentstore/store.go:271` `UpdateAppAgentFields` — 应用同步按清单覆盖
5. `internal/model/refresh.go:735` — **另一条独立的 SELECT**，容易漏
6. `internal/agentstore/store.go:661` `AgentPatch` 加字段；`:1158` 复制智能体时深拷贝

### T4 — `PATCH /api/agents`

`internal/handler/agent.go:1381` 那段（`mcp_servers` 分支）旁边加 `kb_collections` 分支，解析函数照 `:2874` 的 `decodeMCPChecklist` 写一个 `decodeKBChecklist`（两份 int64 数组，其余字段 400）。

`internal/handler/agent.go:1628` 的 `UpdateAgent` 闭包里把新字段拷进发布的智能体对象——**切片也要拷**（理由同 MCP：调用方复用那个对象，读者不能共享底层数组）。

### T5 — `GET /api/agents/{id}/kb-collections`

照 `internal/handler/agent_skills.go:60` `ServeAgentSkills` 的形状：

```json
{
  "collections": [
    {"id": 1, "name": "产品手册", "scope": "global", "description": "", "doc_count": 12, "selected": true}
  ],
  "project_path": "/path/to/project"
}
```

- 列当前项目可见的库：`kb.ListCollections(projectID)`（`internal/kb/kb.go:854`），`projectID` 来自 cookie（照 `internal/plugin/kb/kb.go:35` 的 `kbProjectID`）。
- `selected` 服务端算（`CollectionPicked`），前端不算。
- 路由登记：`internal/handler/agent.go:93` 附近那个子路由分派里加一个分支（`ServeAgentSkills` 就是这么挂的）。

### T6 — 内置服务启动命令带身份（**最高风险，改回调签名**）

`RegisterBuiltinServer` 的回调签名改成 `func(agentID string) (MCPServer, bool)`，波及 4 处：

| 文件 | 改什么 |
|---|---|
| `internal/model/mcp.go:89` | 签名 + `builtinServerProvider` 变量类型 |
| `internal/model/mcp.go:431` | `ResolveMCPServers` 里调用处传 `agentID` |
| `internal/model/mcp.go:576` | `versionServers` 里调用处传 `agent.ID`（该函数拿到的是 `*Agent`，用 `agent.ID`） |
| `internal/mcpserver/builtin.go:14` | `init()` 里的注册改成透传 |
| `internal/model/mcp_test.go:406`、`internal/ai/acp_mcp_inject_test.go:135` | 测试里的注册桩改成新签名 |

`BuiltinServer(agentID string)` 的 `Args` 变成：

```go
Args: []string{"--mcp-server", "--data-dir", model.DataDir, "--agent-id", agentID}
```

**agentID 为空时不要加这两个参数**（后台回合、测试直接构造的请求没有身份，加了会传个空值过去）。

⚠️ 命令里多了一串参数会进 `MCPPolicyVersion` 的哈希（`versionServers` → `stableServersJSON`）。同一个智能体的哈希稳定，不会每轮抖动——但**跑 `go test ./internal/model/ -run TestMCPPolicyVersion` 确认一遍**，那条测试就是钉这个的。

### T7 — 子进程解析身份 + 发身份头

- `cmd/server/main.go:884` 那段手动扫参数的循环里多认一个 `--agent-id`（照 `--data-dir` 的写法，读下一个元素）。注意 `--mcp-server` 分派在 `:929`，参数扫描要在它之前。
- `internal/mcpserver/server.go:19` `Run(ctx, dataDir, agentID)`；`NewGateway(baseURL, dataDir, agentID)`（`gateway.go:64`）。
- `Gateway` 加字段 `agentID string`；`do()`（`:256`）在设令牌头那行（`:278`）旁边：
  ```go
  if g.agentID != "" {
      req.Header.Set(middleware.AgentIDHeader, g.agentID)
  }
  ```
  **空值不发**（老配置、第三方服务没写占位符都是这种）。
- 头名常量放 `internal/middleware/mcp_token.go`：`AgentIDHeader = "X-ClawBench-Agent-ID"`。

### T8 — 主进程校验并使用

- `internal/middleware/mcp_token.go` 加：
  ```go
  // MCPAgentID 返回这次 MCP 回调声称的智能体身份。
  // 只有令牌校验通过时才认——单独认这个头等于让浏览器冒充任意智能体。
  func MCPAgentID(r *http.Request) (string, bool)
  ```
  实现：`ClassifyMCPToken(r) != MCPAuthValid` → `("", false)`；否则取头，非空才返回 true。
- `internal/plugin/kb/kb.go:200` `kbRequireCollectionAccess` 里加一层：
  ```go
  if agentID, ok := middleware.MCPAgentID(r); ok {
      agent := model.GetAgent(agentID)
      if agent == nil || !model.CollectionPicked(agent.KBCollections, collectionID) {
          writeKBError(w, r, kb.ErrAccessDenied)
          return false
      }
  }
  ```
  **不带身份头的请求保持现状**（只按项目归属校验）——浏览器和旧版子进程不能被拦。
- `ServeKBCollections` 的 GET 分支（`internal/plugin/kb/kb.go:219`）：带身份时按名单过滤列表（模型看不到没勾的库，减少它乱猜 id）。
- `ServeKBSearch`（`:759`）：带身份时，`collection_ids` 为空 → 解析成「勾上的库 ∩ 当前项目可见」；显式传的 id → 同样过 `kbRequireCollectionAccess`。

**写操作自动一起管**：`internal/mcpserver/tools_kb_write.go` 里 5 个写工具全是 `gw.Post("/api/kb/...")` 转发，接口层拦住就都拦住了，**不要在工具层再写一套**。

`create_kb_collection` 不用特殊放行：新建的库不在任何人的名单里，按「两边都没有 → 勾」它对所有智能体自动可见。

### T9 — 第三方服务的 `{{AGENT_ID}}`

- `internal/model/mcp.go:409` `ResolveMCPServers` 返回前，把每条服务的 `Args` 与 `Env` 值里的 `{{AGENT_ID}}` 替换成 `agentID`。
- 先例：`{{APP_DIR}}` 的替换在 `internal/handler/apps.go:102`。
- **替换在解析期，不在存储期**——配置里永远存原文。
- 不写占位符 = 不带身份 = 不做智能体级限制（只按项目归属校验）。**这是有意的**，否则用户现有服务配完全挂。
- 设置页 MCP 列表那一行加一句提示（T14 一起做）。

### T10 — `internal/policylist` 包

新包（按 AGENTS.md 新功能开新包，不塞进 model）：

```go
// Prune 去掉指向「已不存在对象」的条目。
// exists 判的是「现在还存在的东西」，不是「能勾的候选」。
func Prune(names []string, exists func(string) bool) []string
func PruneIDs(ids []int64, exists func(int64) bool) []int64
```

**顺序不能变**：先判存在、再规范化，否则规范化把名字改写了再去查集合就查不到。

测试：`internal/policylist/policylist_test.go` —— 正常项保留、不存在的去掉、空集合、顺序保持。

### T11 — 删除时立刻清

统一入口做成 `agentstore` 上的三个函数（读全部智能体 → 去掉 → 写回）：

| 函数 | 在哪调 |
|---|---|
| `PruneKBCollectionIDs(exists func(int64) bool)` | `internal/plugin/kb/kb.go` 的 DELETE 分支（`kb.DeleteCollection` 之后）+ `internal/service/project_delete.go:138` 之后 |
| `PruneMCPServerNames(exists func(string) bool)` | `internal/handler/settings.go:2086` 附近（`mcp.servers` 写盘之后）+ `internal/market/install_mcp.go:107` |
| `PruneSkillNames(exists func(string) bool)` | 技能没有单一删除入口（目录 / Git / 市场三种删法），统一挂在 `internal/skill/registry.go` 的 `ScanAll()` 之后 |

`exists` 的来源：

- 知识库：`kb.ListCollections(0)` + 每个项目可见的库（`kb.ListCollectionIDs` 按项目 id 查），或者直接一条 `SELECT id FROM kb_collections`
- MCP：`model.MCPServersSnapshot()` 的名字集合 + 应用提供的（`appServerProvider`）+ `BuiltinMCPServerName`
- 技能：`skill.Global().AllForProject("")` 的名字集合（**用 All，不是 CatalogFor 的候选列表**——见 0.1 的「存在 vs 候选」）

### T12 — 加载时兜底

在 `GET /api/agents`、`GET /api/agents/{id}/skills`、新的 `GET /api/agents/{id}/kb-collections` 里，名单有查不到的项就顺手删掉（调 T10 的 `Prune`）。

这一层比 T11 重要（T11 总有漏的入口：直接改 `config.yaml` 删服务、手动删技能目录都不走接口）；T11 也要有是因为 T12 只在有人打开界面时才生效。

### T13 — 界面

`web/src/components/settings/AgentKBDrawer.vue`，照 `AgentMCPDrawer.vue`（322 行）的结构写，复用：

- `AgentCapabilityDrawer`（外壳）
- `CapabilityFilterBar`（过滤 + 搜索 + 全选）
- `CapabilityRow`（一行一个勾选框）
- `useCapabilityFilter`（过滤逻辑）

过滤分类：`all` / `global`（全局库）/ `project`（当前项目库）。搜索匹配库名 + 说明。

数据来自 T5 的接口；勾选变更走 `patchAgentField(agent.id, 'kb_collections', {picked, unpicked})`（`useSettingsConfig.ts:1041` 已支持对象值）。

入口：`SettingsAgentDetail.vue:981` 那两行之后加一行 `kb_policy`，`:544` 的 `handleEditToggle` 加分支，`:186` 那两行旁边挂抽屉组件。

类型：`web/src/composables/useAgents.ts` 的 `AgentRecord` 加 `kbCollections?: { picked?: number[]; unpicked?: number[] }`。

文案（`zh.ts` / `en.ts`，键名照 `agentCapabilitySkillsDesc` / `skillsAgentSection` 的风格）：标题「知识库」、说明「勾选这个智能体能访问哪些知识库」。

### T14 — 两句提示文案

1. 抽屉里（T13 一起写）：**新加的知识库会自动给所有智能体**。因为「两边都没有 → 勾」，一个当初只被允许看某几个库的智能体也会自动获得以后新建的库。用户必须知道这一点。
2. MCP 设置页那一行（T9 一起）：第三方服务参数里写 `{{AGENT_ID}}` 才会带身份，不写就不做智能体级限制。

### T15 — 文档

- `internal/api/openapi.yaml`：新增 `GET /api/agents/{id}/kb-collections`（照 `:10095` 的 `/api/agents/{id}/skills` 写）；`PATCH /api/agents` 的说明（`:9649` 那段）加上 `kb_collections`。**字段名从 handler 代码里抄，不凭路由名望文生义**。
- `docs/spec/features/knowledge-base.md`：加一节「按智能体绑定」。
- `docs/spec/features/mcp.md`：加身份头与 `{{AGENT_ID}}` 的说明。
- `docs/spec/README.md` 若有索引条目，补一条。

### T16 — 验证

```bash
go test ./internal/model/ -run 'TestMCPPolicyVersion|TestResolveMCPServers'
go test ./internal/agentstore/
go test ./internal/plugin/kb/
go test ./internal/middleware/ -run TestIsMCPTokenRequest
go test ./internal/mcpserver/ -run TestBuiltinMCPServer
go test ./internal/archguard/
npx vitest run web/src/components/settings/__tests__/AgentKBDrawer.test.ts
./build.sh
```

端到端手测（用 `/tmp` 数据目录 + 非 20000 端口，**绝不杀 20000 及其后代**）：

1. 建两个库 A / B，建一个智能体，取消勾 B → 它的 `search_knowledge_base` 搜 B 被拒、搜 A 正常
2. 在它里面让模型调 `delete_kb_collection` 删 B → 被拒
3. 删掉 A → 该智能体名单里的 A 自动消失（T11）
4. 重启服务 → 绑定还在（验证 T3 的第 5 处没漏）
5. 浏览器正常打开知识库面板 → 不受影响（验证不带身份头的请求没被误拦）

---

## 3. 收尾检查

- [ ] `go test ./internal/archguard/` 绿（新包不能引不该引的）
- [ ] `internal/model/mcp_test.go` 的 `TestMCPPolicyVersion_*` 全绿
- [ ] 每个新行为都有单测（T1 的判定、T8 的拦截、T10 的清理）
- [ ] openapi.yaml 与 handler 一致
- [ ] `./build.sh` 通过（前端产物进 `.clawbench-web/`）
