# 智能体运行框架：自动建默认专家 + 删掉框架排序（设计）

## 目标

1. 每出现一个新的**智能体运行框架**，就自动给它建一个默认专家，并在用户发起的那次操作之后
   用 toast 告诉用户（不写通知中心、不做页面说明条）。
2. 用户删掉这个默认专家之后**不补回**：只在框架「出生那一刻」建，不是每次扫描都检查。
3. 顺带删掉智能体运行框架列表的排序功能：拖拽手柄、`PUT /api/harnesses/reorder`、
   `harnesses.sort_order` 列、内存排序函数、接口字段与文档。
   （专家列表自己的 `agents.sort_order` 不动——那是另一条功能。）

## 为什么可以删框架排序

框架排序原本唯一的非展示用途是 `ensureBuiltinAgents` 里
`SELECT id FROM harnesses WHERE vendor = ? ORDER BY sort_order ASC, id ASC LIMIT 1`，
用来挑「该厂商的默认框架」。一个厂商只有扫描建的一行框架，改成 `ORDER BY id ASC`
就是确定性的。其余用途全是列表展示顺序。默认专家自动建出来之后，用户也不需要靠排序
把常用框架挪到上面。

## 一、自动建默认专家

### 在哪里建（只认「新建框架」这个动作）

| 路径 | 是否建 | 说明 |
|---|---|---|
| 扫描发现新 CLI 厂商（`model.syncOrInsertHarness` 插入了一行框架） | 建 | 内置厂商除外（见下） |
| 安装 CLI 后的自动重扫（`handler.rescanAfterInstall` → `RefreshAgents`） | 建 | 走的是同一条扫描路径 |
| 手动添加框架（`POST /api/harnesses`） | 建 | 存完框架行之后同事务性地建 |
| 启动扫描（`RefreshAgents(SkipDiscovery: true)`） | 只对新建框架建 | 已有框架不动，用户删掉的默认专家不补回 |
| 内置厂商（`BackendSpec.Builtin`）的框架 | **不建** | 它已经有 `ensureBuiltinAgents` 建的 `builtin` 专家，那就是它的默认专家 |
| 切换后端时新建的框架（`service.switchTarget`） | **不建** | 切换的那个专家本来就在这个框架上 |
| YAML 专家顺带建的框架（`model.ensureHarnessForVendor`） | **不建** | YAML 专家自己就是那个框架上的专家 |

### 默认专家长什么样

- id：`agent-<8hex>`（沿用 `newAgentCopyID` 的形状；model 包内自己生成，crypto/rand）。
- 名字：取框架的显示名；若与现有专家重名（`agents.name` 唯一）或被用户昵称占用，就加
  ` 2`、` 3`… 后缀（与 `UniqueHarnessName` 同一套规则）。
- `harness_id` = 新框架 id；`sort_order` = 当前最大 +1（落在专家列表末尾）。
- 其余列全部用 DDL 默认值（没有系统提示词、没有工具授权——和向导建出来的默认专家一致）。

### 代码落点

- `internal/model/refresh.go`
  - 新增 `createDefaultAgentForHarness(db, h *Harness) (*Agent, error)`，内含取名与
    `saveAgentToDB`。`syncOrInsertHarness` 插入框架成功后调用它（跳过 `spec.Builtin`）。
  - `RefreshResult` 新增 `CreatedDefaultAgents []string`（agent id），扫描路径填它；
    `InsertedAgents` 的含义保持原样（YAML + 内置）。
  - `ensureBuiltinAgents` 的 `ORDER BY sort_order ASC, id ASC` → `ORDER BY id ASC`。
- `internal/handler/harnesses.go`
  - `serveHarnessesCreate`：`AddHarness` 之后调 `model.CreateDefaultAgentForHarness(h)`
    （导出成一个 model 函数，handler 复用同一实现），成功后 `model.AddAgent(created)`，
    响应加 `agent` 字段。
  - `serveHarnessesRescan`：把 `RefreshHarnesses` 的 `CreatedDefaultAgents` 解析成
    `[{id, name}]` 放进响应 `createdAgents`；非空时广播 `agents_updated`（专家列表变了）。
- `internal/agentstore/harness.go`：`RefreshHarnesses` 已经返回 `*model.RefreshResult`，不用改。
- `internal/handler/agent_install.go`：`rescanAfterInstall` 改为返回
  `(*model.RefreshResult, bool)`（或加一个出参），安装响应加 `createdAgents`。

### 接口变化（同步 `internal/api/openapi.yaml`）

- `POST /api/harnesses` 响应：`{ harness, agent }`（`agent` 是刚建的默认专家）。
- `POST /api/harnesses/rescan` 响应：`{ harnesses, createdAgents: [{id, name}] }`。
- `POST /api/backends/{id}/install` 响应：加 `createdAgents: [{id, name}]`。

### 前端提示（只做操作后的 toast）

- `web/src/composables/useHarnesses.ts`
  - `rescanHarnesses()` 返回 `createdAgents` 的名字列表（`string[]`）。
  - `createHarness()` 返回 `{ harness, agent }`。
- `web/src/components/settings/SettingsHarnessesIndex.vue`
  - `handleRescan`：`createdAgents` 非空时 toast「已为「X」创建默认专家」；否则沿用
    「扫描完成」。
  - `handleAdd`：toast 里带上默认专家名（如「智能体运行框架已添加，并创建了默认专家「X」」）。
- `web/src/components/AgentInstallDialog.vue`：成功状态下，若 `result.createdAgents` 非空，
  多一行「已创建默认专家：X」。
- i18n：`zh.ts` / `en.ts` 各加两条（扫描后创建 / 安装后创建），复用 `harnessAddSuccess`。

## 二、删掉框架排序

| 位置 | 改动 |
|---|---|
| `internal/dbschema/schema.go` `HarnessesDDL` | 删 `sort_order` 列 |
| `internal/db/schema_init.go` `retiredColumns` | 加 `{"harnesses", "sort_order"}`，老库启动时自动 DROP |
| `internal/db/harness_split_migrate.go` | `harnessRow.sortOrder` 与 `insertHarnessFor` 里的 `sort_order` 一起去掉（迁移只搬能力快照，不再写排序列） |
| `internal/model/harness.go` | 删 `Harness.SortOrder`、`SortHarnessesByOrder`、`sort` import；`LoadHarnessesIntoMemoryFromDB` 不再选/扫该列，按 `id` 排（SQL 本来 `ORDER BY id`）；`SaveHarness` 不再写该列 |
| `internal/handler/harnesses.go` | 删 `harnessJSON.SortOrder`、PATCH 的 `sort_order`、`serveHarnessesReorder`、`/reorder` 路由分支、`nextHarnessSortOrder`、`var _ = sort.Strings`（连带 `sort` import） |
| `internal/model/refresh.go` | `ensureBuiltinAgents` 的排序改 `ORDER BY id ASC`（见上） |
| `web/src/composables/useHarnesses.ts` | 删 `HarnessRecord.sortOrder`、`patchHarness` 的 `sortOrder`、`reorderHarnesses`、`apiPut` import |
| `web/src/components/settings/SettingsHarnessesIndex.vue` | 删 `VueDraggable`、拖拽手柄、`GripVertical` import、`sortedHarnesses` / `localHarnesses` / `onDragEnd` / `watch`；列表直接 `v-for="h in harnesses"`；删对应 CSS（drag-handle） |
| `web/src/i18n/locales/{zh,en}.ts` | 删 `harnessDragHandle`（`agentReorderFailed` 仍被专家页用，保留） |
| 测试 | 删 `TestHarnessesReorder_PersistsOrder`；`harness_test.go` 里 `SortOrder` 字段去掉（`TestHarness_SeveralInstancesPerVendor` 断言 id 序）；前端 4 个测试文件去掉 `reorderHarnesses` mock / `sortOrder` 字段 / `harnessDragHandle` 文案 |
| `internal/api/openapi.yaml` | `harnesses` 响应描述删 `sortOrder`；PATCH 删 `sort_order`；子操作描述删 `/api/harnesses/reorder` |
| 文档 | `docs/spec/database.md` harnesses 表删 `sort_order` 行；`docs/spec/infra/config-and-discovery.md`、`docs/user-guide/settings.md`、`docs/spec/features/setup-wizard.md` 改「扫描只建框架」为「新建框架时自动建默认专家」；`docs/spec/client/frontend-architecture.md` 无涉及 |

## 三、影响与代价（先说清楚）

- 框架列表永远至少有一个专家（自动建的那个），所以**删框架前必须先删掉它上面的专家**——
  原来的守卫（`agentCount > 0` 拒绝 409）本来就这样，现在每个框架默认就有一个专家，删除
  路径会多一步。这是「不补回」的代价，已接受。
- 老库里已经存在的框架**不会**补建默认专家（只认新建）。
- 已经升级过的老库：`harnesses.sort_order` 由 `dropRetiredColumns` 删除，无需数据迁移。

## 四、验证

- `go build ./...`、`go test ./internal/model/ ./internal/handler/ ./internal/db/ ./internal/agentstore/`
- `npx vitest run web/src/components/settings/__tests__/SettingsHarnessesIndex.test.ts` 等 4 个
- `npm run build`（纯前端改动后必须构建）
- 新测试：扫描新建框架 → 自动建默认专家（名字去重、内置厂商不建、已有框架不补建）；
  手动添加框架 → 响应带 `agent`；rescan 响应带 `createdAgents`；老库 `sort_order` 列被删。
