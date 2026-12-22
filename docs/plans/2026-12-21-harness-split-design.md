# Harness 与智能体拆分（设计）

日期：2026-12-21
状态：待实施
关联：`internal/model/refresh.go`、`internal/model/agent.go`、`internal/ai/agent_capability.go`、`internal/agentstore/store.go`、`internal/dbschema/schema.go`、`internal/db/data_migrations.go`、`internal/handler/agent.go`、`internal/handler/agent_install.go`、`internal/service/agent_switch_backend.go`、`internal/appagents/appagents.go`、`web/src/components/settings/SettingsAgentsIndex.vue`、`web/src/components/settings/SettingsAgentDetail.vue`、`web/src/components/WelcomeOverlay.vue`

## 一句话

把 **Harness**（原先口头说的「AI 后端」）从 `agents` 表里拆出来，成为自己的一行数据、自己的设置页、自己的扫描与安装；智能体只剩人格与偏好，用一个引用指向它跑在哪个 Harness 上。扫描不再顺手建智能体；Harness 页提供「创建智能体」，智能体页提供「创建智能体」向导。

## 先对齐叫法

> 术语统一：从这份文档起，「AI 后端」一律叫 **Harness**。用户可见文案（中英文）与本次新建的标识符都用 Harness；**代码里已有的 `BackendSpec` / `BackendRegistry` / `/api/backends` 不改名**，它们指的是「厂商目录」（见下一行），跟 Harness 实例不是一回事。

| 说法 | 在这套系统里指什么 |
|---|---|
| **Harness** | 这台机器上一个可运行的 AI 实例。一行 `harnesses`：属于哪个厂商（或自定义）、ACP 启动命令、有没有扫到、模型列表、能力探测结果。**扫描一个厂商只有一行**；另外还有手动添加的（`custom-acp`，与厂商无关） |
| **厂商（vendor）** | 注册表里的 `BackendSpec.Backend`（claude / codebuddy / kimi / custom-acp …）。26 个，写死在代码里，是「ClawBench 知道怎么装、怎么连」的目录 |
| **厂商目录** | `GET /api/backends`，注册表的静态清单（含安装命令）。不是实例，保持不变 |
| **扫描** | 探 PATH 看哪些厂商的 CLI 装在这台机器上，落成/更新 `harnesses` 行。**不再写 `agents` 表** |
| **智能体** | 人格与偏好：名字、头像、专长、系统提示词、技能/连接器/知识库勾选、工具授权、自动批准、项目作用域、默认与否、模型来源（凭据） |
| **模型来源** | 凭据从哪来：智能体侧登录 / 自定义模型提供商 / 官方 Token。**按用户决定，留在智能体上**（`agents.provider_id`） |
| **能力快照** | ACP 握手/探测出来的模型列表、模式、思考档位、斜杠命令、各种能力位。**挂在 Harness 实例上**（详见决策 4） |

**一个要记住的撞名**：厂商里本来就有一个叫 **DeepSeek Harness**（`dsh`）。它以后显示在 Harness 列表里时，就是「一个叫 DeepSeek Harness 的 Harness」。用户可见处把两者区分开：厂商名照写产品名（DeepSeek Harness），列表标题写「Harness」而不是「Harness 列表」这类会叠加的说法；页面标题用「Harness」、行内说明写厂商名。这一点在 5.1 的文案里落实。

## 决策清单

| # | 决策 | 理由 |
|---|---|---|
| 1 | 新建 `harnesses` 表，一行一个 Harness，有自己的 id | 扫描出来的用厂商 id，手动添加的用 `custom-acp-<hex>`；厂商 id 不能再当唯一主键 |
| 2 | 厂商 id 留在 `vendor` 列；手动添加的 id 自己生成 | 扫描来的行 vendor = 厂商（注册表按 vendor 查规格）；手动添加的 vendor = `custom-acp`（与厂商目录无关）。**扫描一个厂商只建一行**，不会出现同厂商两行 |
| 3 | `agents.backend` 改名 `harness_id`，存实例 id | 智能体「跑在哪个 Harness 上」就是一个引用；切换 Harness = 改这个字段 |
| 4 | **模型列表、能力快照、ACP 探测位、ACP 命令**从 `agents` 搬到 `harnesses` | 这些是「这个 Harness 能干什么」，不是「这个人是谁」。同一实例下的两个智能体本就该看到同一份能力；探一次全实例共用，也省掉重复探测 |
| 5 | **模型来源（`provider_id`）留在智能体** | 用户选择。同一 Harness 下两个智能体可以用不同账号/Key，私有配置目录继续按智能体分（`{data}/providers/agents/<agentID>` 不动） |
| 6 | 智能体的「默认用哪个模型 / 模式 / 思考档位」（`preferred_*`、`thinking_effort`）留在智能体 | 这是它的偏好，不是 Harness 事实 |
| 7 | 扫描结果落库：`harnesses.detected`（0/1） | 现在「装没装」是拿「有没有对应智能体行」倒推的（`SettingsAgentsIndex.vue:238`）。拆开后必须有字段自己说 |
| 8 | 扫描只增不删：新扫到的厂商建一行默认实例（id 就用厂商 id，如 `claude`）；扫不到的把 `detected` 置 0，行保留 | 保住用户在这行上的配置（自定义命令、探测结果），和现在「智能体行不因 CLI 卸载消失」一致 |
| 9 | 扫描**不再创建智能体**，也不再「找回误删的智能体」。**唯一例外是内置厂商**（`BackendSpec.Builtin`，即进程内的 ClawBench Agent）：它不依赖任何 CLI，是产品自己的智能体，`/btw`、自我提升、AI 听记三条后台路径都按 id 找它，所以每次启动都确保它存在（删了下次启动会回来，和拆分前一致；关掉它的开关是「停用」而不是「删除」） | 用户要求。删了就是删了。内置那条是产品自带能力，不是扫描扫出来的
| 10 | 自定义 ACP 变成一种 Harness：`vendor = custom-acp`，每个实例带自己的 `acp_command` | 现在它是「智能体上挂一条命令」，拆开后它本来就是「一个 Harness」。实例 id 取 `custom-acp-<hex>` |
| 11 | 运行时 `Agent` 结构体上由 Harness 派生的字段（`Backend`、`Models`、`ThinkingEffortLevels`、`AcpCommand`、各种能力位…）**保留为内存派生值**，加载时从所属 Harness 行拷进来 | 代码里读 `agent.Models` 155 处、读 `agent.Backend` 81 处。保留这些字段意味着那些读取点一行不用改，改动集中在存储层 + 加载路径（`applyBackendDerived` 顺手做） |
| 12 | 安装（`POST /api/backends/{vendor}/install`）与扫码登录（`/api/backends/{vendor}/login/qr`）**留在原路径**，参数是厂商 id | 装的是这台机器上的厂商 CLI，跟哪个实例无关。前端调用点不用改 |
| 13 | 新接口前缀 `/api/harnesses`（实例的增删改查、扫描、刷新模型） | 与厂商目录 `/api/backends` 分清：一个是「能装什么」，一个是「这台机器上有什么」 |
| 14 | Harness 实例允许用户改名、删除；删除时若仍有智能体引用，拒绝并说明被谁引用 | 同删除智能体的守卫思路（`CannotDeleteDefaultAgent` 那一套） |
| 15 | 应用提供的智能体（`internal/appagents`）不再拷 `backend/acp_command/models/provider_id`，改为拷默认智能体的 `harness_id` + `provider_id` | 拷一份能力快照是旧结构的产物；现在引一个 id 就够了 |
| 16 | YAML 智能体（`config/agents/*.yaml`）继续读，`backend` 字段写厂商名：加载时找该厂商的默认实例，没有就建一个，再引用 | 不破坏已有的 YAML 写法；落库时转成引用 |
| 17 | 老数据一次性转换放在 `internal/db/data_migrations.go` 的具名迁移里，搬完就删列（`dropRetiredColumns`） | 项目规矩：不留读路径兼容分支 |
| 18 | 创建智能体向导做 3 步：选 Harness → 起名（名字/专长/头像）→ 高级项（可整步跳过） | 用户选择 |
| 19 | 智能体详情页保留「跑在哪个 Harness」（换 Harness 抽屉改成选实例）和「模型来源」；**能力位抽屉、模型刷新、ACP 命令搬到 Harness 详情** | 这些是 Harness 的东西 |

## 一、数据模型

### 1.1 新表 `harnesses`（DDL 在 `internal/dbschema/schema.go`）

```sql
CREATE TABLE IF NOT EXISTS harnesses (
  id TEXT PRIMARY KEY,                 -- 实例 id：扫出来的用厂商 id（"claude"），其余 "<vendor>-<8hex>"
  vendor TEXT NOT NULL,                -- 厂商 id，对应 BackendSpec.Backend
  name TEXT NOT NULL,                  -- 显示名，默认 BackendSpec.Name，用户可改
  specialty TEXT NOT NULL DEFAULT '',
  acp_command TEXT NOT NULL DEFAULT '',-- 实例自己的 ACP 启动命令
  detected INTEGER NOT NULL DEFAULT 0, -- 1 = 上次扫描在这台机器上找到了它的 CLI
  sort_order INTEGER NOT NULL DEFAULT 0,
  -- 以下都是从 agents 表搬来的「Harness 事实」列，名字保持不变：
  models TEXT NOT NULL DEFAULT '[]',
  models_auto_detected INTEGER NOT NULL DEFAULT 0,
  thinking_effort_levels TEXT NOT NULL DEFAULT '[]',
  acp_available_modes TEXT NOT NULL DEFAULT '[]',
  acp_thinking_efforts_by_model TEXT NOT NULL DEFAULT '{}',
  acp_available_commands TEXT NOT NULL DEFAULT '[]',
  acp_available_models TEXT NOT NULL DEFAULT '[]',
  acp_config_options TEXT NOT NULL DEFAULT '',
  acp_extra_config_options TEXT NOT NULL DEFAULT '{}',
  acp_initialized INTEGER NOT NULL DEFAULT 0,
  acp_load_session INTEGER NOT NULL DEFAULT 0,
  acp_list_sessions INTEGER NOT NULL DEFAULT 0,
  acp_mcp_http INTEGER NOT NULL DEFAULT 0,
  acp_mcp_sse INTEGER NOT NULL DEFAULT 0,
  acp_delete_session_probed INTEGER NOT NULL DEFAULT 0,
  acp_delete_session_confirmed INTEGER NOT NULL DEFAULT 0,
  acp_fork_session_probed INTEGER NOT NULL DEFAULT 0,
  acp_fork_session_confirmed INTEGER NOT NULL DEFAULT 0,
  created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
  updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_harnesses_vendor ON harnesses(vendor);
```

### 1.2 `agents` 表

- `backend` → 改名 `harness_id`，存 `harnesses.id`。
- 删掉列（都搬去 `harnesses`）：`acp_command`、`models`、`models_auto_detected`、`thinking_effort_levels`、`acp_available_modes`、`acp_thinking_efforts_by_model`、`acp_available_commands`、`acp_available_models`、`acp_config_options`、`acp_extra_config_options`、`acp_initialized`、`acp_mcp_http`、`acp_mcp_sse`、`acp_delete_session_probed`、`acp_delete_session_confirmed`、`acp_fork_session_probed`、`acp_fork_session_confirmed`、`acp_load_session`、`acp_list_sessions`。
- 留下的：`id / name / specialty / sort_order / custom_system_prompt / avatar* / thinking_effort / preferred_mode / preferred_model / preferred_thinking_effort / preferred_config_options / provider_id / mcp_servers / tool_policy / skill_allow / skill_unpicked / kb_collections / skip_project_context / auto_approve / disabled / project_id / source_app / source_key / tool_policy_custom`。
- `internal/db/schema_init.go` 里给 `agents` 补 `acp_*` 列的那几段探针迁移（`acp_load_session` / `acp_list_sessions` / `acp_mcp_http` / `acp_mcp_sse` / `acp_delete_session_*` / `acp_fork_session_*` / `acp_initialized` / `acp_available_*` / `acp_config_options` 等）全部删掉，对应的列写进 `harnesses` 的 DDL；老库的 `agents` 列由 `dropRetiredColumns` 删。

### 1.3 内存里的 `model.Agent`

字段名和 JSON 输出**不变**（前端 `useAgents.ts` 那一大堆字段不用动），只是来源变成加载时从 Harness 行拷过来：

```go
type Agent struct {
    HarnessID string `json:"harnessId"` // 持久化：引用的 harnesses.id
    // 以下是派生值，LoadAgentsIntoMemoryFromDB 时从 Harness 行填，不落库：
    Backend              string       `json:"backend"`       // 厂商 id（原来叫 Backend 的那个）
    AcpCommand           string       `json:"acpCommand,omitempty"`
    Models               []AgentModel `json:"models"`
    ThinkingEffortLevels []string     `json:"thinkingEffortLevels"`
    ACPInitialized       bool         `json:"-"`
    // …acp_* 能力位同样派生
}
```

`applyBackendDerived()` 改成两步：先按 `HarnessID` 找到 `model.GetHarness(id)`，把上面这些拷进来；再按 `Backend`（厂商）查注册表算能力位（现有逻辑原样）。

`SaveAgent` 只写智能体自己的列；Harness 行由 `internal/model/harness.go`（新文件，或新包 `internal/harnessstore`）自己读写。**谁写哪张表只有一处**，不允许 agentstore 顺手更新 Harness 列。

### 1.4 能力注册表

`internal/ai/agent_capability.go` 的 `AgentCapabilityRegistry` 键从「智能体 id」换成「Harness 实例 id」，落库目标从 `agents` 换成 `harnesses`，`LoadFromDB` 的 `FROM agents` 改 `FROM harnesses`。

- 探针（`agent_auto_probe.go`、`ProbeACPState`、`refreshViaACPProbe`）写注册表时传 `agent.HarnessID`。
- 连接池 `ACPConnManager` 的 `GetConnByAgentID` / `GetCachedStateByAgentID` 等按智能体 id 找连接的函数不动（连接还是按会话、按智能体起的）；它们读注册表时改用 `conn.agent.HarnessID`。
- 两个同 Harness 的智能体共享一份能力快照：一个探过，另一个的模型/模式列表立刻就有。这是好事，也是「Harness」这个概念的应有之义。

## 二、启动期一次性迁移

落在 `internal/db/data_migrations.go` 的具名迁移（名字固定，发布后不改）：

`migHarnessSplit`

1. 建 `harnesses`（DDL 已在 `dbschema`，走正常建表）。
2. 按 `agents.backend` 分组，每组建一个实例：
   - 普通厂商：实例 id = 厂商 id（`claude`、`codebuddy`…），`vendor` = 同一值，`name` = 该组第一行的 `name`（或 `BackendSpec.Name`）。
   - `custom-acp`：**每个智能体单独一个实例**，`id` = 该智能体的 id（命令各不相同，合并不了对），`vendor = custom-acp`。
   - 该组的 `models` / `acp_*` 取哪一行的值：**优先默认智能体那一行；否则取 `acp_initialized = 1` 且 `models` 非空的第一行；再否则取 `sort_order` 最小的第一行**。规则写进迁移函数注释。
3. `UPDATE agents SET harness_id = <实例 id>`（按组内每行自己的 `acp_command` 判归属，custom-acp 一一对应）。
4. `harnesses.detected` 先全部置 1（它们都曾经有智能体在跑）；下一次启动的扫描会纠正成真实值。
5. 把搬走的列从 `agents` 删掉（登记进 `retiredColumns`）。
6. 迁移是幂等的：先探 `agents` 里还有没有 `harness_id` 列，没有（或 `harnesses` 已有行且 `agents.harness_id` 已存在）就跳过。
7. 拷贝列时**必须按 `pragma_table_info` 探到的列来读**，不能写死列名：`acp_load_session` / `acp_list_sessions` 从来不在 `agents` 的 DDL 里（是 `internal/db/schema_init.go:2354` 用 `ALTER TABLE` 补的），极老的库可能没有；新表 `harnesses` 的 DDL 把这两列正式写进去。这两列的探针迁移（`schema_init.go` 里那几段）也要一起搬去 `harnesses`。

`config.yaml` 不动（`default_agent` 还是智能体 id）。`cfgwrite` / `cfgmigrate` 无改动。

## 三、Harness 对象与扫描

新增 `internal/model/harness.go`：

```go
type Harness struct {
    ID          string
    Vendor      string
    Name        string
    Specialty   string
    AcpCommand  string
    Detected    bool
    SortOrder   int
    // 模型与能力快照（同 1.1）
    Models []AgentModel
    ModelsAutoDetected bool
    ThinkingEffortLevels []string
    // acp_* …
}

func GetHarness(id string) *Harness
func ListHarnesses() []*Harness
func ListHarnessesByVendor(vendor string) []*Harness
func AddHarness(h *Harness)
func UpdateHarness(id string, fn func(*Harness)) *Harness
func DeleteHarness(id string) error
func LoadHarnessesIntoMemoryFromDB(db dbutil.Reader) error
```

`RefreshAgents` 拆成两件事（仍是一个入口，免得启动顺序出问题）：

1. **扫描 Harness**（原 `detectAndInsertAgents` 的 CLI 探测部分）：每个注册厂商探一次 PATH；`detected` 写回每个同厂商实例；**只在该厂商还没有任何实例时**才新建一行默认实例（`id = vendor`）。不再碰 `agents` 表。
2. **模型发现**（原 `discoverAndPersistModels`）：目标从「agents 行」改成「`harnesses` 行」，写入按 `vendor` 匹配的实例（`WHERE vendor = ?` 并沿用 `models_auto_detected` 的归属规则）。
3. `syncThinkingEffortLevels` 写 `harnesses`。
4. YAML 智能体：`LoadYamlAgents` 按决策 16 规则先确保实例存在。
5. 最后一次性 `LoadHarnessesIntoMemoryFromDB` + `LoadAgentsIntoMemoryFromDB`。

`RefreshResult` 里 `InsertedAgents` 换成 `InsertedHarnesses`，`ModelRefreshedBackends` 不变（它本来就是按厂商命名的）。

### Harness 实例的增删改

| 动作 | 规则 |
|---|---|
| 扫描新建 | 只有「该厂商一个实例都没有且 CLI 在」才建，id = 厂商 id |
| 用户手动添加实例 | 必须选一个厂商；`vendor` 取该厂商；`id = <vendor>-<8hex>`；`name` 必填唯一；ACP 命令默认取 `BackendSpec.AcpCommand`，自定义 ACP 必须填 |
| 改名 | 只改 `name` / `specialty` / `sort_order` |
| 改 ACP 命令 | 只允许改**没有注册表规格**的实例（`vendor = custom-acp`），与现在 `AcpCommandManagedByDiscovery` 的规则一致；改了要清空该实例的能力快照与 `acp_initialized`（和切换 Harness 时清状态同源） |
| 删除 | 被任何智能体引用时拒绝（`HarnessInUse`，带引用者名字）；删除时 `Forget(harnessID)` 清能力注册表 |

## 四、HTTP 接口

新接口（都写进 `internal/api/openapi.yaml`）：

| 方法 + 路径 | 说明 |
|---|---|
| `GET /api/harnesses` | 实例列表 + 每个的 `vendor`、`detected`、能力快照、`agentCount`（被几个智能体引用）、`defaultAgentId`、`installCmd`、`canRefreshModels`、模型来源能力（`modelSources`） |
| `POST /api/harnesses` | 新建实例：`{vendor, name, acp_command?}` |
| `PATCH /api/harnesses` | 改实例：`{id, name?, specialty?, acp_command?, sort_order?}` |
| `DELETE /api/harnesses` | 删实例：`{id}`，被引用时 409 |
| `POST /api/harnesses/rescan` | 扫描（原 `/api/agents/rescan` 的后端部分），返回实例列表 |
| `POST /api/harnesses/{id}/refresh-models` | 原 `/api/agents/{id}/refresh-models` 搬过来（刷的是 Harness 的能力快照） |
| `PUT /api/harnesses/reorder` | 拖拽排序 |

保留不动：

- `GET /api/backends`（厂商目录：安装命令、官方 Token 能力、部署选项）—— `WelcomeOverlay`、`ProviderSetting`、`SwitchBackendDrawer` 在用。
- `POST /api/backends/{vendor}/install`、`/api/backends/{vendor}/login/qr` —— 装/登录的是厂商 CLI，参数是厂商 id。

`/api/agents` 的变化：

- `GET /api/agents` 返回的每个智能体仍然带 `backend`（厂商，派生）+ 新增 `harnessId`。
- `POST /api/agents`：保留 `{name, acp_command}`（自定义 ACP）这条 —— 它现在等价于「建一个 custom-acp Harness 实例 + 建一个引用它的智能体」，服务端两步做；新增 `{harness_id, name}` 形状给向导用（向导第三步的高级项由前端依次 PATCH 完成）。
- `POST /api/agents/rescan` **删除**；`POST /api/agents/{id}/refresh-models` 删除（搬去 Harness）。
- `PATCH /api/agents`：不再接受 `acp_command`（那是 Harness 的事）；`harness_id` 仍通过换 Harness 那条路（`/api/agents/{id}/switch-backend` 参数改为 `harness_id`）。

`internal/api/openapi.yaml` 与 `RegisterRoutes` 同步改，`openapi_drift_test.go` 会盯着。

## 五、界面

### 5.1 新增设置分类「Harness」（`harnesses`）

- 位置：`settingsGroups.ts` 的 `aiChat` 分组，排在「智能体」**上面**（`['identity', 'harnesses', 'agents', 'skills', 'mcp']`）。先看有哪些 Harness，再挑智能体跑在哪个上。
- 自定义页（`SettingsCategory.vue` 的 `specialPage` 表加一项，组件 `SettingsHarnessesIndex.vue`），分类文案 `settings.categories.harnesses: 'Harness'`（英文同为 `Harness`）。
- 列表卡片：每个 Harness 一行 —— 图标、名字、厂商名（DeepSeek Harness 这个厂商名照写产品名）、状态（已扫描到 / 未找到 CLI）、「N 个智能体在用」、行尾「创建智能体」按钮。
- 文案注意撞名：页面/卡片标题用「Harness」，不在行内再写「Harness 列表」之类会与产品名叠加的说法；行内说明用厂商名。
- 底部操作行：「扫描」（原智能体页的 rescan 搬过来）、「添加 Harness」（选厂商 + 起名 + 自定义 ACP 命令）。
- 「可安装」卡片（原来在智能体页）搬到这一页，`AgentInstallDialog` 跟着搬。
- 实例详情抽屉（沿用设置页的抽屉外壳，宽抽屉）：
  - 名称 / 专长 / ACP 命令（无规格的实例可改）
  - 模型列表与「刷新模型」（原智能体详情里的能力区搬来）
  - 能力位抽屉（`AgentCapabilityDrawer` / `AgentCapabilityTable` 原样复用，传实例 id）
  - 「N 个智能体在用」+ 各自名字（点进去跳 `agents:<id>`）
  - 删除（被引用时置灰并说明）

### 5.2 智能体页（`SettingsAgentsIndex.vue`）只剩

- 智能体列表（拖拽排序、默认徽标、应用徽标）
- 底部操作行：「创建智能体」（打开向导）
- 删掉：rescan 按钮、可安装卡片、添加自定义 ACP 对话框、`useBackendCatalog` 引用。

### 5.3 创建智能体向导（3 步）

新组件 `CreateAgentWizard.vue`（对话框，步骤条 + 上一步/下一步）：

1. **选 Harness**：列出 `GET /api/harnesses` 的实例（未扫描到的置灰并标「未找到 CLI」）；一个都没有时给「去扫描 / 去安装」的跳转。
2. **起名**：名字（必填，≤64 字）、专长（可选）、头像（可留空，用默认品牌图标）。
3. **高级项**：技能 / 连接器 / 知识库 / 工具授权四项，每项一个摘要行 + 「设置」（复用现有抽屉）；整步可「跳过」。

完成后：`POST /api/agents {harness_id, name, specialty}` → 第三步的选择用现有 PATCH 接口写 → 跳到新智能体的详情页（`agents:<id>`）。

### 5.4 Harness 行上的「创建智能体」

一键：`POST /api/agents {harness_id, name: 默认名（如「Claude」），specialty: 实例专长}`，全部默认值，成功后 toast + 跳到智能体详情页（与现在复制智能体的落点一致）。名字冲突时自动加序号（「Claude 2」）。

### 5.5 智能体详情页（`SettingsAgentDetail.vue`）

- 「Harness」区：改成「跑在哪个 Harness」——显示名字与厂商，换 Harness 抽屉（`SwitchBackendDrawer.vue`）列所有 Harness（未扫描到的置灰）。文案里原来的「更换 AI 后端」→「更换 Harness」。
- 「模型来源」一行保留（凭据留在智能体）。
- 移除：ACP 命令只读行、模型刷新按钮、能力位抽屉入口（都去 Harness 详情）。
- `ThinkingEffortLevels` 等只读展示照旧（值来自派生字段，前端不用改）。

### 5.6 欢迎面板（`WelcomeOverlay.vue`）

**这一页现在整块建立在「装好 Harness = 有了一个智能体」这个假设上**，拆开以后它的第一页基本要重写。逐条看现状：

| 现在做的事 | 依赖的假设 | 拆完以后 |
|---|---|---|
| 用 `GET /api/agents` 的 `backend` 字段算「哪些 Harness 已安装」（`loadBackends`，`detectedBackends`） | 装没装 = agents 表里有没有对应行 | **必须改**：数据源换成 `GET /api/harnesses` 的 `detected` 字段。这是这一页唯一的数据来源改动，也是整个面板的支点 |
| `agentByBackend` 记「这个 Harness 对应的第一个智能体」，点卡片直接 `startChat(agentId)`（`onBackendClick`） | 每个 Harness 必然有一个智能体 | **必须改**：扫描不再建智能体，扫到的 Harness 可能**一个智能体都没有**。卡片点进去现在无路可走。见下面的方案 |
| 卡片状态：已安装 / 可安装 / 未安装；「已安装」= 在 agents 表里出现 | 同上 | 状态改读 `harnesses.detected`；`builtin` 那句「合成一个假的后端条目塞进列表」（`WelcomeOverlay.vue:424`）可以删——`harnesses` 里本来就有 builtin 那一行（`NoCLI: true` 恒为 detected） |
| 卡片右上角徽标「已安装 / 无需安装」 | — | 文案可以留，但「已安装」的判定换源；「无需安装」那条只对 builtin 生效，现在从 `harnesses.detected` 就自然得出 |
| 底部 `rescanAgents()` → `POST /api/agents/rescan` | — | **必须改**：接口搬到 `/api/harnesses/rescan`，然后重读 `/api/harnesses` |
| 「可用 N / 总数 M 个**智能体**」（`readyCount`）、「还没有安装**智能体**」（`noneReady`） | 数的是智能体 | **必须改**：数的是 Harness。文案改成「可用 N / M 个 Harness」「还没有可用的 Harness」 |
| 步骤名 `stepAgents`「安装智能体」、标题 `step1Title`「先装一个智能体」、提示 `step1Hint`「真正干活的是这些智能体」、`desc`「先装一个智能体，再挑一套功能编排」 | 第一页是在挑智能体 | **必须改**：这一页从「装一个智能体」变成「装一个 Harness」。文案改成「安装 Harness」「先装一个 Harness」「ClawBench 是工作台，真正干活的是这些 Harness」 |
| 搜索框 placeholder「搜索智能体」、空态「没有匹配的智能体」 | 同上 | **必须改**：改成「搜索 Harness」「没有匹配的 Harness」 |
| 过滤标签「全部 / 可用 / 可安装」 | 数 Harness | 不用改（它本来就数的是 `backends` 目录，不是 agents） |
| `installSuccess`「安装成功，已自动识别该**智能体**」、`installSuccessNeedsRescan`「…请点重新扫描」 | — | 文案改「已自动识别该 Harness」；重扫按钮的文案已经是「重新扫描」，不用动 |
| 卡片点击 → 打开对话 | 每个 Harness 都有智能体 | 见下面的选择 |

**卡片点进去怎么办** —— 扫描不再建智能体，所以「扫到但还没建智能体」会成为新用户的常态。我倾向的做法：

- 已扫到且**已有智能体**的 Harness：卡片保留「打开对话」，点进去和现在一样（取引用它的第一个智能体）。
- 已扫到但**没有智能体**的 Harness：卡片主操作变成「创建智能体」，点了直接建一个全默认值的（就是 Harness 页那个一键创建，同一个接口 `POST /api/agents {harness_id, name}`），建完就进对话。不弹向导——欢迎面板是第一次上手，不该在这里塞一个 3 步表单。
- 未扫到且可安装的 Harness：不变，走安装对话框。

这样欢迎面板的语义变成：「装一个 Harness → （一键）创建一个智能体 → 进对话」，正好是拆分后想要的顺序。

**另外两处跟着欢迎面板一起动的地方**：
- `WelcomeOverlay.test.ts` 里 `/api/agents` 的 mock 要换成 `/api/harnesses`，并且要加一条「扫到但零智能体」的用例（现在的测试全假定「装了就有智能体」）。
- 聊天页无智能体空态（`ChatMessageList.vue:33` 的 `noAgentsTitle` / `noAgentsDesc` / `noAgentsAction`）的按钮就是 `openWelcome` —— 它重新打开这个面板。文案「配置智能体」可以留，但面板第一页的内容得是上面这套，否则用户点进来看到的是「安装 Harness」而不是「怎么弄出一个智能体」。这条链路要一起看。

### 5.7 其它界面

- 聊天页无智能体空态（`chat.messageList.noAgentsAction`「配置智能体」）：它的按钮是重新打开欢迎面板，所以 5.6 的改动就是它的改动。
- `AgentAboutDrawer.vue` 等文案里说「重新扫描会覆盖 acp_command」的说明改为指向 Harness。
- 设置搜索：新分类进 `settingsFieldMap.ts` 的 `categoryItems`（`harnesses: []` 占位）与 `SETTINGS_GROUPS`，`SettingsIndex.test.ts` 会校验两个方向。

### 5.8 用户可见文案的术语替换（中英两份一起改）

本次拆分落地时，顺手把已有的「AI 后端」用户可见文案统一成 Harness。清单（`web/src/i18n/locales/zh.ts` / `en.ts` 一一对应）：

| key | 中文 现 → 改 | 英文 现 → 改 |
|---|---|---|
| `dimBackend` | AI 后端 → Harness | AI backend → Harness |
| `chat.reason.backend_exit` | AI 后端异常退出 → Harness 异常退出 | AI backend exited abnormally → Harness exited abnormally |
| `settings.items.agentSwitchBackend` | 更换 AI 后端 → 更换 Harness | Change AI backend → Change Harness |
| `settings.items.agentSwitchBackendTitle` | 更换 AI 后端 → 更换 Harness | 同上 |
| `settings.items.agentSwitchBackendNoBackends` | 没有可用的 AI 后端。 → 没有可用的 Harness。 | No AI backend is available. → No Harness is available. |
| `settings.items.agentCapabilitiesDesc` | 查看这个 AI 后端支持哪些会话与传输能力 → 查看这个 Harness 支持哪些会话与传输能力 | …this AI backend… → …this Harness… |
| `settings.items.agentCapabilitiesTitle` | AI 后端能力位 → Harness 能力位 | AI backend capabilities → Harness capabilities |
| `settings.items.agentSectionBackend` | AI 后端 → Harness | AI backend → Harness |
| `welcomeInfo.*`（5.6 表里那些） | 智能体 → Harness（按 5.6 逐条改） | 同 5.6 |

**不跟着改的**（保留原样，别顺手替换）：

- `BackendSpec` / `BackendRegistry` / `BackendPlugin` / `backend` 字段 / `/api/backends` / `agent.Backend` —— 代码里既有的「厂商」概念。
- 厂商名 **DeepSeek Harness**（`dsh`）。
- `docs/spec/` 与 `docs/user-guide/` 里出现「AI 后端」的地方**跟这次拆分一起改**（见第六节文档清单），历史方案文档（`docs/plans/` 里 2026-12-21 之前的、`docs/dev/docs_audit_*`）不改，那是当时的记录。
- `internal/apphost/manifest.go:202` 的注释随代码改动顺手改，不是用户可见文案。

## 六、测试

- `internal/model/harness_test.go`：实例增删改、按 vendor 查、删除被引用拒绝。
- `internal/model/refresh_test.go`（扩 `discovery_db_test.go`）：扫描建实例且**不建智能体**；已有实例不被覆盖；`detected` 随 CLI 消失归 0；模型发现写到实例行。
- `internal/db/harness_migrate_test.go`：老库（多智能体共享一个厂商、两个 custom-acp 智能体、混合能力状态）迁移后实例数、引用关系、列已删除、幂等重跑。
- `internal/ai/agent_capability_test.go`：注册表按 Harness id 存取、`LoadFromDB` 读 `harnesses`、两个智能体共享一份快照。
- `internal/handler/agent_test.go` 等：`/api/harnesses` 全流程；`POST /api/agents` 的 `harness_id` 形状；rescan 不产生智能体。
- 前端：`SettingsAgentsIndex.test.ts`（去掉 rescan/安装相关断言）、新增 `SettingsHarnessesIndex.test.ts`、`CreateAgentWizard.test.ts`、`SettingsCategory.test.ts`（新分类）、`SwitchBackendDrawer.test.ts`（选实例）、`WelcomeOverlay.test.ts`（数据源换成 `/api/harnesses`，补「扫到但零智能体 → 创建智能体」用例）。
- i18n 文案改完要跑 i18n 相关测试（`go test ./internal/i18n/`、前端 locale 一致性测试），并确认中英两份同步。
- 文档：`docs/spec/core/ai-backend.md`（标题与正文的「AI 后端」改 Harness，文件名可保留）、`docs/spec/core/chat-flow.md`、`docs/spec/database.md`（`agents` / `harnesses` 列说明）、`docs/spec/features/setup-wizard.md`、`docs/spec/features/model-providers.md`、`docs/user-guide/settings.md`、`docs/user-guide/stats.md`、`docs/user-guide/chat.md`、`docs/user-guide/FAQ.md`、`docs/spec/README.md`、`docs/spec/.index.md`，再跑 `node scripts/gen-settings-index.mjs` 重生成设置总览。

## 七、这次不做

- 不改模型来源（凭据）的归属 —— 留在智能体（用户决定）。
- 不改 `GET /api/backends` 厂商目录的形状，不动安装/扫码登录路径。
- 不把「厂商」做成可配置的目录（仍然是代码里的注册表）。
- 不做「一个智能体同时引用多个 Harness」。
- 不改 `BackendSpec` / `BackendRegistry` / `agent.Backend` 这些既有标识符（它们是厂商概念，见 5.8 的保留清单）。

## 八、已知的取舍，先说清楚

1. **不做同厂商多实例 + 凭据留在智能体**：早期设计曾允许「同一厂商多行」，落地后发现那一行没法跟扫描出来的那行有任何差别——扫描会把该厂商所有行的 `acp_command` 改回规格里的命令，界面也不让改。所以**手动添加的 Harness 只能是自定义 ACP**（一条命令一个实例）；厂商的 AI 由扫描一个厂商一行。凭据（Key）留在智能体，如果以后要「一个实例一套 Key」，那是把 `provider_id` 挪到 Harness 的事，届时再做。
2. **两个智能体共享一份能力快照**：同实例下探一次两边都生效，省重复探测；代价是没法再按智能体分别刷新模型列表（也不应该）。
3. **改动面大**：19 个列搬家、76 处能力注册表引用、155 处 `agent.Models` 读取靠「保留派生字段」不动，但 `agentstore` / `refresh.go` / `agent_capability.go` / 迁移 / 界面 / 接口文档都要改。建议按「存储与迁移 → Harness 对象与扫描 → 接口 → 界面 → 文档与测试」五步走，每步都能编译能跑测试。
4. **Harness 与 DeepSeek Harness 撞名**：厂商里有一个产品就叫 DeepSeek Harness，界面上会看到「一个叫 DeepSeek Harness 的 Harness」。处理办法是页面标题写「Harness」、行内写厂商产品名，不再叠加「Harness 列表」这类说法；如果以后觉得绕，可以给这个厂商加个显示别名（如 DeepSeek），届时只改注册表里的 `Name`。
