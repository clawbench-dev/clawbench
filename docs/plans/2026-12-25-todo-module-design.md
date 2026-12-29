# 待办模块（Todo）设计

日期：2026-12-25
状态：设计已定稿，待实现
交互原型：`docs/plans/2026-12-25-todo-module-prototype.html`（原始文件在 `.clawbench/generated/todo-module-prototype.html`）

## 1. 一句话

给「以后要处理的事」一个正经去处：一个独立的功能插件——自己的表、自己的接口、一组内置 MCP 工具（`list_todos` / `add_todo` / `update_todo` / `delete_todo`）、左侧栏一个页签。记忆继续只装一句话；装不下的待办写进待办模块，模型在对话里记、在对话里勾掉。

## 2. 为什么单独做，不挂在记忆上

| 方案 | 为什么不行 |
|---|---|
| 塞进记忆 | 记忆有 80 字硬上限（`internal/model/config.go` 的 `MaxMemoryContentRunes`），且每轮提示词都要注入，条数有限；没有状态（做没做完）、没有列表、不能勾掉 |
| 塞进定时任务 | 定时任务是「到点自动跑 AI」，跟「记一条以后要处理的事」不是一回事 |
| 托管应用 `todo-app` | 那是 `hosted-apps-dev/todo-app` 的示例应用，装在应用中心里，不是平台自带功能，也没有内置 MCP 工具 |

待办是**平台自带的功能插件**：`internal/plugin/todo/` + `web/src/plugins/todo/`，`id = todo`，跟通知中心、知识库同一套插件机制（见 `docs/plugin-dev/`）。

## 3. 决策汇总

| 维度 | 决策 |
|---|---|
| 插件 id / 配置段 | `todo`；`config.yaml` 段名 `todo`，字段只有 `todo.enabled` |
| 总开关 | **有**。`todo.enabled` 默认 `true`；关掉 → 页签消失、`/api/todos*` 全部返回 409 `TodoDisabled`、已存数据保留不删 |
| 作用域 | **按项目分开**（`todos.project_id`）；面板里可切「全部项目」 |
| 字段 | 标题 + 说明 + 状态（未完成 / 已完成）+ **可选截止日期**（只到日，`YYYY-MM-DD`）；不做优先级 |
| 到期提醒 | 截止日期到了（本地日期 ≥ `due_date`）发一条通知：worker 往已有 `notifications` 表写一行（`kind=app`、`event_type=todo_due`），复用现有 `app_notification` 广播 → 应用内弹窗卡片 + 浏览器/系统通知 + IM 推送。不新增 kind、不新增 WS 事件。每个截止日期只提醒一次（`event_id = todo_due:<id>:<due_date>` 去重），改了截止日期重新算 |
| 状态 | `open`（未完成）/ `done`（已完成）。删除是 DELETE，没有回收站 |
| 左栏页签 | `web/src/plugins/todo/`，`order: 52`（定时任务 50 之后、工作流 55 之前），图标 lucide `ListTodo` |
| 角标 | 页签上显示**当前项目**未完成条数（`badge.count`） |
| MCP 工具 | 单独一组 `todo`：`list_todos`（只读）/ `add_todo` / `update_todo` / `delete_todo`（需确认） |
| 确认规则 | 只有 `DELETE /api/todos/` 需要确认；新增/修改可逆，不弹（跟端口映射、定时任务同口径） |
| 搜索 | 面板筛选行一个搜索框（`GET /api/todos?q=…`），匹配标题与说明、不区分大小写；搜索时两个状态一起搜，命中字眼高亮 |
| 拖拽/引用到对话 | 照定时任务（`TaskListPage.vue`）同一套：条目可拖进右侧对话区（宽屏 `draggable`，写 `QUOTE_DRAG_MIME` 的 `QuoteData`），行上另有引用按钮（走 `useQuoteQuestion().openComposer`）；quote 的 `language: 'todo'`、`locators: { todo: <id> }`，点卡片能跳回待办页签 |
| 新建/编辑 | 用 `BottomSheet`：窄屏底部抽屉，宽屏自动是居中模态框（组件自带，无需特判） |
| 与记忆的分界 | `memory_write` 说明与夜间整理提示词各加一句：内容多、要分步、以后才处理的 → 用 `add_todo` 记，不要压进记忆 |
| 每轮提示词 | **不注入**待办清单（避免跟记忆抢提示词）。模型要用时自己调 `list_todos` |

## 4. 数据模型

新表 `todos`，DDL 常量 `dbschema.TodosDDL` 加在 `internal/dbschema/schema.go`，由 `internal/db` 的建表流程自动执行（`CREATE TABLE IF NOT EXISTS`，老库升级直接建表，不需要数据迁移）。

```sql
CREATE TABLE IF NOT EXISTS todos (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id        INTEGER NOT NULL DEFAULT 0,   -- 0 = 无项目（全局哨兵，跟其它表一致）
    title             TEXT NOT NULL,
    detail            TEXT NOT NULL DEFAULT '',
    status            TEXT NOT NULL DEFAULT 'open', -- open | done
    due_date          TEXT NOT NULL DEFAULT '',     -- 可选截止日期 YYYY-MM-DD；空 = 没设
    source_session_id TEXT NOT NULL DEFAULT '',     -- 哪条会话让它记下来的（可空）
    source_message_id INTEGER NOT NULL DEFAULT 0,
    source_agent_id   TEXT NOT NULL DEFAULT '',
    created_at        TEXT NOT NULL,
    updated_at        TEXT NOT NULL,
    done_at           TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_todos_project_status
    ON todos(project_id, status, created_at DESC, id DESC);
```

- 时间字段用 RFC3339 字符串，跟 `notifications` 等表一致。
- `due_date` 是**日期**（`YYYY-MM-DD`，服务器本地时区解释），不是时间戳。面板默认仍按 `created_at DESC, id DESC` 排（不按截止日重排）。到期提醒见 §5.3。
- `project_id` 来自项目注册表（`store.ProjectIDByPath` / `RequireProject`），不是路径字符串。
- 来源三列只做展示（面板上点一下跳到对应会话），不做外键、会话删了不影响待办。

## 5. 后端：`internal/plugin/todo/`

目录照通知中心抄：`plugin.go`、`routes.go`、`todos.go`（存储 + 校验）、`jsonkeys.go`、`*_test.go`；`internal/plugin/all/all.go` 加一行 `todo.Register()`。

`plugin.go`：

```go
plugins.Register(&plugins.Plugin{
    ID:           "todo",
    Section:      "todo",
    Enabled:      func() bool { return model.ConfigInstance.Todo.Enabled },
    DefaultOn:    true,
    APIPrefixes:  []string{"/api/todos/"},
    MountRoutes:  MountTodoRoutes,
    ConfigFields: config.Fields("todo"),
    // 不需要 OnDisable / SwitchEffect：关掉只是停接口，没有后台资源要停
})
```

路由（`routes.go`）：

```go
func MountTodoRoutes(m plugins.Mount) {
    m.Auth("/api/todos", ServeTodos)     // GET 列表 / POST 新建
    m.Auth("/api/todos/", ServeTodoByID) // GET 单条 / PATCH 改 / DELETE 删
}
```

### 5.1 接口形状（`internal/api/openapi.yaml` 必须同步）

**`GET /api/todos`**

| 参数 | 说明 |
|---|---|
| `project` | 项目**路径**（跟通知中心同一口径）；缺省 = 全部项目；未知项目返回空列表不报错 |
| `status` | `open` / `done` / `all`（默认 `all` 或 `open`，前端传） |
| `q` | 可选：搜索词，匹配 `title` 或 `detail`（不区分大小写，`LIKE '%q%'`，转义 `%` `_` `\`）；传了 `q` 就忽略 `status`，两个状态一起搜 |

响应：

```json
{
  "items": [
    {
      "id": 12, "projectId": 3, "projectPath": "/home/x/proj", "projectName": "proj",
      "title": "把构建脚本的旧产物清掉", "detail": "…",
      "status": "open", "dueDate": "2026-12-28",
      "sourceSessionId": "s_abc", "sourceMessageId": 345, "sourceAgentId": "a1",
      "createdAt": "2026-12-25T10:00:00Z", "updatedAt": "…", "doneAt": ""
    }
  ],
  "openCount": 3
}
```

`openCount` 是**当前项目**的未完成条数（页签角标用；`project` 缺省时也返回全部项目的合计）。列表按 `created_at DESC, id DESC` 排。

**`POST /api/todos`** — 新建。项目取请求的项目 cookie（`httpx.RequireProject`）。Body：`{"title": "…", "detail": "…", "dueDate": "2026-12-28"}`（`title` 必填，≤ 200 字；`detail` 可空，≤ 4000 字；`dueDate` 可空，必须是 `YYYY-MM-DD` 或空串，格式不对 400）。返回 `{"ok": true, "todo": {…}}`。

**`PATCH /api/todos/{id}`** — 改标题/说明/状态/截止日期。Body：`{"title"?, "detail"?, "status"?: "open"|"done", "dueDate"?: "2026-12-28"|""}`；`done → open` 时清空 `done_at`；`dueDate` 传空串表示清掉截止日期（要区分「没传」和「传了空串」，用指针字段）。返回 `{"ok": true, "todo": {…}}`。

**`DELETE /api/todos/{id}`** — 删除。返回 `{"ok": true}`。

**`GET /api/todos/{id}`** — 单条（MCP 侧确认后读取、面板刷新用）。

错误：非法 id → 400；不存在 → 404；功能关闭 → 插件门控统一返回 409 `TodoDisabled`（中英语言表都要加，`docs/plugin-dev/03-contract.md` §4）。

### 5.2 配置
- `internal/model/config.go`：加 `TodoConfig { Enabled bool }`，`Config.Todo TodoConfig \`yaml:"todo"\``。
- `internal/plugin/config/todo.go`：`Feature{ID: "todo", Fields: {"todo.enabled": true}, Defaults: 缺键→true, Apply: 写 cfg.Todo.Enabled}`；**在 `internal/plugin/config/config.go` 的 `all` 切片里加 `Todo`**（漏加的表现是设置页保存被 400 拒绝）。
- 新增键不升 `ConfigVersion`；重生成快照：`GEN_CONFIG_SNAPSHOT=1 go test ./internal/cfgmigrate/ -run TestConfigKeysSnapshot_Generator`。
- `docs/user-guide/configuration.md`：「六个总开关」那句改成七个，补 `todo.enabled`。

### 5.3 到期提醒（后台 worker → 现有通知机制）

**不新搞一套通知机制**：worker 只往已有的 `notifications` 表写一条、走已有的 `app_notification` 广播路径。应用内弹窗、浏览器/系统通知、IM 推送、通知中心列表全部是现成的那一套，前端只多两行文案，不加新 kind、不加新 WS 事件、不改 `App.vue` / `useGlobalEvents.ts`。

**后台 worker**（`internal/plugin/todo/reminder.go`）：插件 `Start` 起一个 goroutine，每 60 秒（`time.NewTicker`）查一次；`Stop` 时用 channel 退出（幂等）。启动后立刻先查一次（服务停着的那天错过的到期，开机补提醒一次）。

每次 tick 做的事：查 `status='open' AND due_date != '' AND due_date <= <服务器本地今天 YYYY-MM-DD>` 的待办；对每条调 `service.StoreNotification`：

```go
service.StoreNotification(service.NotificationRecord{
    EventID:   fmt.Sprintf("todo_due:%d:%s", t.ID, t.DueDate), // 去重键：一条待办的一个截止日期只提醒一次
    Kind:      service.NotificationKindApp, // 复用已有 kind，不新增
    EventType: "todo_due",                  // 细分类型，界面显示成「待办到期」
    Title:     "待办到期：" + t.Title,       // 写完就不变（跟 usage 一样：记录当时告诉用户的话）
    Body:      t.Detail,                    // 可为空
    ProjectID: t.ProjectID,
    SubjectID: strconv.FormatInt(t.ID, 10),
})
```

- `StoreNotification` 里已有的 `broadcastAppNotification` 会自动做剩下的：`INSERT OR IGNORE` 命中重复 `event_id` 时返回 false（不重复弹）→ 真的插进去了才 `StoreNotifiableEvent` + `BroadcastEvent` 推 `app_notification` 事件 + `pushMessageToIM`。前端已有的 `app_notification` 分支弹完成卡片（`App.vue` 的 `handleCompletionEvent`）和浏览器通知（`useGlobalEvents.ts` 的 `showEventBrowserNotification`），点击卡片切到通知中心——**都是现有行为，不改**。
- 不做「每天重复提醒」：过了截止日没做也不会天天弹（只提醒一次）。改了 `due_date` 就是一个新 `event_id`，会重新提醒。
- 功能关着（`todo.enabled=false`）时 worker 也随插件 Stop 停下；`GET /api/todos` 门控 409 不影响已写入的通知历史。

**通知中心里怎么显示**（kind 仍是 `app`，零新增）：
1. `web/src/utils/notificationKinds.ts` 的 `app` 条目的 `eventLabels` 从 `{}` 加一条 `{ todo_due: 'notifications.event.todoDue' }`（`zh.ts`/`en.ts` 加「待办到期」/「Todo due」）；未知 eventType 本来就会退回原样显示 `todo_due`，加了才是中文 chip。
2. 图标仍是 `app` 的 `Boxes`（不单开图标）；行标题就是 worker 写的「待办到期：…」，点一行仍是现有的「切到通知中心」行为（`app` kind 的 `open` 返回 false）。

**测试**：worker 测试（到期才提醒、同一截止日期只一次、改日期重提醒、已完成不提醒、功能关停 worker 退出）；`notificationDeliveryMatrix.test.ts` 不用改（还是 `app_notification` 那条）；`notificationKinds.test.ts` 会检查 `notifications.event.todoDue` 的中英文案存在。

## 6. 内置 MCP 工具（`internal/mcpserver/`）

新文件 `tools_todo.go`（`init()` 里 `register(toolsTodo)`），只做参数转发到上面四个接口，规则留在服务端一处（照 `tools_memory.go` / `tools_task.go` 的写法）。

| 工具 | 元数据（`registry.go`） | 行为 |
|---|---|---|
| `list_todos` | `{Label: "列出待办", Group: GroupTodo, ReadOnly: true}` | `GET /api/todos?status=…&q=…`（当前项目；`all=true` 才看全部项目） |
| `add_todo` | `{Label: "新建待办", Group: GroupTodo}` | `POST /api/todos`，参数 `title` / `detail` / `due_date` |
| `update_todo` | `{Label: "修改待办", Group: GroupTodo}` | `PATCH /api/todos/{id}`，参数 `id` + `title` / `detail` / `status` / `due_date` |
| `delete_todo` | `{Label: "删除待办", Group: GroupTodo, NeedsConfirm: true}` | `DELETE /api/todos/{id}` |

- 新增分组 `GroupTodo = "todo"`，`Groups()` 里排在 `GroupTask` 之后。
- **确认规则**（`internal/confirm/rules.go`）：`{Method: DELETE, Path: "/api/todos/", Title: "删除待办", Describe: describeTodoDelete}`，`Describe` 查库把标题拼进弹窗（照 `describeTask`）。注意已有的 `DELETE /api/apps/todo-app/api/todos/` 是托管应用的，别删混。`internal/confirm/rules_test.go` 补断言。
- 工具描述里写明：**内容多、要分步、以后才处理的用待办记**，不要塞进记忆（`memory_write` 的说明同步改一句，`internal/selfimprove/learner.go` 的提示词「分界」那段加一句：待办 → `add_todo`）。
- 同步改四处（见 `mcp-tool-catalog` 技能）：`registry.go` 元数据、`registry_test.go` 的 `TestCatalogGroupMembership` 加 `GroupTodo` 组员、`toolswitches_test.go` 总数 85 → 89、前端 `McpToolsDialog.vue` 的 `GROUP_ORDER` + `useMcpTools.ts` 的 `McpToolGroup` 类型 + `zh.ts`/`en.ts` 的 `mcpToolGroup.todo`。
- `docs/spec/features/mcp.md` 补一句工具数（85→89）与待办组。

内置专家走自己的 clawbench MCP 服务，四个工具**天然对内置专家可见**，不需要另写 `agentcore/tools` 版本。

## 7. 前端：`web/src/plugins/todo/` + 面板

### 7.1 插件声明

`web/src/plugins/todo/plugin.ts`：

```ts
export default {
  id: 'todo',
  order: 52,
  titleKey: 'nav.todos',
  descriptionKey: 'settings.dockPlugins.desc.todo',
  group: 'project',
  closable: true,
  feature: 'todo.enabled',
  settingsCategory: 'todo',
  icon: ListTodo,
  settingsPage: { group: 'dockModules', icon: ListTodo, kind: 'flat' },
  badge: () => ({ count: store.state.todoOpenCount }),
  onEnter: () => { void loadTodos() },
  panel: { load: () => import('@/components/todo/TodoPanel.vue') },
} satisfies DockPlugin
```

- `i18n.ts`：`desc` 中英各一句。
- `settings.ts`：只有一行功能状态（`settings.items.featureStatusTodo` + `todoStatusDesc`，`type: 'info', statusFeature: 'todo.enabled'`），开关本身在「功能编排」里。
- 新增 `web/src/composables/useTodos.ts`（列表、`todoOpenCount`、增改删、刷新），照 `useTaskTab` / `useNotifications` 的写法；`store.state.todoOpenCount` 是页签角标来源。
- 重生成 `web/src/testUtils/dockRegistryIds.ts`：`UPDATE_DOCK_REGISTRY=1 npx vitest run web/src/composables/__tests__/dockPluginManifest.test.ts`；`web/src/testUtils/pluginSections.json` 由 `go test ./internal/plugin/all/` 重生成。

### 7.2 面板 `web/src/components/todo/TodoPanel.vue`

```
┌────────────────────────────────────────────────────────┐
│ ☑ 待办                            [刷新] [＋ 新建待办]  │  ← ActionBar（跟通知中心同款 list-header）；新建/编辑走模态框
├────────────────────────────────────────────────────────┤
│ [项目 ▾ 全部项目] [🔍 搜索标题或说明…] [未完成 3 · 已完成 5] │  ← MenuSelect + 搜索框 + 分段筛选
├────────────────────────────────────────────────────────┤
│ ○ 把构建脚本的旧产物清掉            截止 12-28 │  ← 内容区：勾选圈 + 标题行（截止胶囊在标题行右端，过期标红 / 今天标黄）
│    说明文字（多行，默认收起一行，点标题展开） │
├────────────────────────────────────────────────┤  ← 1px 通栏细线（从卡片左边缘到右边缘）
│ [项目] 12-25 创建                [引用][编辑][删除] │  ← 工具区：左作用域胶囊 + 创建日期，右三个图标按钮
└────────────────────────────────────────────────┘
│ ✓ 旧的 cron 表达式要换成 5 段式            （已完成）   │
└────────────────────────────────────────────────────────┘
```

- 复用：`ActionBar`、`MenuSelect`（项目筛选，带「全部项目」+ 文件夹图标两行）、`PanelSkeleton` 首屏、`BottomSheet`（新建/编辑表单，窄屏抽屉宽屏自动变模态框）；不另写一套。
- 新建/编辑：用现成的 **`BottomSheet`** 组件（`web/src/components/common/BottomSheet.vue`）——窄屏是底部抽屉、宽屏自动变成居中模态框，不用自己写遮罩/定位/关闭逻辑；里面是标题、说明、可选截止日期（带「清除」）；新建与编辑共用同一个，标题随状态切换（「新建待办」/「编辑待办」）。
- 卡片编排（2026-12-28 重排，示意见 `docs/plans/2026-12-28-todo-card-layout-demo.html`）：整卡纵向一列——**内容区**（勾选圈 + 标题行 + 说明）→ 一条 1px `--border-color` **通栏细线** → **工具区**（左：作用域胶囊 + 创建日期；右：引用 / 编辑 / 删除）。细线从卡片左边缘到右边缘，不留在内容区里（不然勾选圈那一列隔不到）。截止日期做成带日历图标的小胶囊放标题行右端；创建日期弱化为 11px 灰字「MM-DD 创建」放工具区左端（跨年带年份，悬停看完整时间）。
- 截止日期的显示：`MM-DD`（跨年带年份）；未完成且已过期标红、今天到期标黄，已完成的不标色。到期时另有通知（见 §5.3），面板本身不弹。
- 搜索：筛选行一个带放大镜图标的圆角输入框（占位「搜索标题或说明…」，有内容时右侧出现清除 ×）；输入即搜（前端 200ms 防抖，服务端 `q` 参数），匹配标题与说明、不区分大小写，命中字眼用 `<mark>` 高亮；搜索时「未完成/已完成」分段变灰不可点，两个状态一起显示（已完成的仍是删除线样式），旁边一句「搜索时显示全部状态」；无结果时提示「没有找到包含「xx」的待办」。
- 拖拽/引用到对话（照 `TaskListPage.vue` 的 `onTaskDragStart` / `quoteTask` 抄）：
  - 条目行 `:draggable="isWideScreen"`，`@dragstart` 里 `startQuoteDrag(e, todoDragPayload(t))`（失败就 `e.preventDefault()`），`@dragend="cleanupDragGhost()"`；落点是现有的对话列，`App.vue` 已有 `readQuoteDragData` 分支，不用改。
  - 行上（hover 出现，触屏常显）一个引用按钮：`quoteQuestion.openComposer({ quote: payload, label: payload.filePath })`。
  - payload：`{ text: '', filePath: 标题, language: 'todo', startLine: 0, endLine: 0, sourceKind: 'selection', locators: { todo: String(id) } }`；新增 `todoDragPayload` 放在 `web/src/utils/quoteDrag.ts` 里（跟 `taskDragPayload` 并排）。
  - 引用类型表：`QuoteDisplayType` 加 `'todo'`、`TYPE_MARKER_LANGUAGE` 加 `'todo': 'todo'`、`resolveQuoteType` 加 `if (locatorOf(q, 'todo')) return 'todo'`；`quoteSourceMeta.ts` 的 `QUOTE_TYPE_ICON`（`ListTodo`）与 `QUOTE_TYPE_LABEL_KEY`（`quoteBar.typeTodo`）各加一条；`zh.ts` 加「待办」、`en.ts` 加「Todo」。
  - 跳转：`quoteJump.ts` 注册 `todo` 跳转（`ctx.todosEnabled()` 关着 → `notifyDisabled()`；否则 `dispatch('clawbench-open-todo', { todoId })`）；`QuoteJumperContext` 加 `todosEnabled`，`ChatPanelContent.vue` 注入（`useFeatureFlags().todosEnabled` 要加 `todo.enabled`）；待办页签在 `plugin.ts` 的 `deeplinks` 里监听 `clawbench-open-todo`（切到待办页签并展开该条）。
  - 后端 `internal/model/attachment_prompt.go` 的 `locatorKeyOrder` 加 `"todo"`（紧跟 `"task"`），这样提示词里渲染成 `(todo: 12)`；`attachment_prompt_test.go` 照 `mail` 那条补一个断言。
- 勾选/取消勾选直接调 `PATCH status`；删除前 `confirm` 弹一次（网页真人操作，跟其它列表一致）。
- 来源是会话的条目带一个「打开会话」入口（有 `sourceSessionId` 时显示；源会话已不存在时置灰）。
- 空状态：未完成一条都没有时显示一句提示（「对话里让 AI 记一条，或点右上角新建」）。
- 全部项目视图每条显示项目名/路径小字。

### 7.3 i18n

`web/src/i18n/locales/zh.ts` / `en.ts`：`nav.todos`、`todo.*` 文案、`settings.items.featureStatusTodo` / `todoStatusDesc`、`mcpToolGroup.todo`；`web/src/plugins/todo/i18n.ts` 的 `desc`。

## 8. 实施拆分

1. **数据库**：`internal/dbschema/schema.go` 加 `TodosDDL`；确认 `internal/db` 的建表清单包含它（跟其它 DDL 常量同一注册点）；`docs/spec/database.md` 表数 67 → 68 并补 `todos` 一行。
2. **配置**：`model.TodoConfig` + `internal/plugin/config/todo.go` + `config.go` 的 `all` 加 `Todo`；重生成 `config_keys.txt`；改 `configuration.md`。
3. **后端插件** `internal/plugin/todo/`：存储/校验/四个路由 + 测试（列表按项目过滤、未知项目空列表、`q` 搜索标题与说明且 `%`/`_` 转义、状态切换、功能关闭 409、标题必填/超长、`dueDate` 格式校验）；`all.go` 加 `todo.Register()`；`all_test.go` 的 id 清单加 `"todo"`。
4. **确认规则**：`internal/confirm/rules.go` 加 `DELETE /api/todos/` + `Describe`（查标题）+ `rules_test.go` 断言。
5. **到期提醒**：`internal/plugin/todo/reminder.go`（ticker + 查到期 + `StoreNotification`，`kind=app`、`event_type=todo_due`、`event_id=todo_due:<id>:<due_date>`）+ 测试（到期才提醒、同一截止日期只一次、改日期重提醒、已完成不提醒、功能关停 worker 退出）；前端只在 `notificationKinds.ts` 的 `app` 条目 `eventLabels` 加 `todo_due` 与中英文案。
6. **MCP**：`tools_todo.go` + `registry.go`（`GroupTodo`、4 条元数据、`Groups()`）+ `registry_test.go` 组员 + `toolswitches_test.go` 总数 85→89 + `tools_todo_test.go`；`tools_memory.go` 说明加一句待办分界；`learner.go` 提示词加一句（`learner_text_test.go` 跟着改）。
7. **前端插件**：`web/src/plugins/todo/{plugin.ts,i18n.ts,settings.ts}`、`useTodos.ts`、`TodoPanel.vue` + 测试；拖拽/引用（`quoteDrag.ts` 的 `todoDragPayload`、`quoteItem.ts` 的类型与 `todo` locator、`quoteSourceMeta.ts`、`quoteJump.ts` + `ChatPanelContent.vue` 注入 `todosEnabled`、`useFeatureFlags.ts` 加 `todo.enabled`、后端 `locatorKeyOrder` 加 `todo` 与测试）；`McpToolsDialog.vue` `GROUP_ORDER`、`useMcpTools.ts` 类型、`zh.ts`/`en.ts` 文案（含 `quoteBar.typeTodo`）；重生成 `dockRegistryIds.ts`、`pluginSections.json`。
8. **文档**：`internal/api/openapi.yaml`（4 个路径 + `TodoDisabled` 说明）、`docs/spec/features/todo.md` 新规格、`docs/spec/README.md` 索引行、`docs/spec/features/mcp.md`、`docs/plugin-dev/README.md` 插件清单表加一行。
9. **验证**：`go build ./...`；`go test ./internal/plugin/todo/ ./internal/plugin/all/ ./internal/plugin/config/ ./internal/mcpserver/ ./internal/confirm/ ./internal/api/ ./internal/archguard/ ./internal/cfgmigrate/ ./internal/service/ -run Notification`；前端 `npx vitest run web/src/plugins/todo web/src/components/todo web/src/components/settings/__tests__/McpToolsDialog.test.ts web/src/composables/__tests__/dockPluginManifest.test.ts web/src/composables/__tests__/notificationDeliveryMatrix.test.ts web/src/utils/__tests__/notificationKinds.test.ts`；`npm run build`；独立实例（独立端口 + 临时数据目录）用 Playwright 走一遍：新建、勾选、删除、切项目、搜索、到期弹卡片与通知中心行、功能编排关掉开关后页签消失且接口 409。
10. **重启**：需要重启主服务才生效——先问用户，不擅自重启。

## 9. 风险

- **工具总数与分组是硬编码断言**：85→89、`TestCatalogGroupMembership`、前端 `GROUP_ORDER`、中英文组名四处必须同步，漏一处测试红。
- **项目 cookie 的作用域名**：MCP 网关发的是 `model.ScopedCookieName("clawbench_project")`（非默认端口带前缀），工具侧不用自己拼（Gateway 已处理）；但 `GET /api/todos` 传的 `project` 是路径，与通知中心同口径。
- **删除确认 Describe 查库**：查不到标题时退回 id，不能因为查询失败挡住弹窗（照 `Describe` 现有约定）。
- **托管应用 `todo-app` 的路径** `/api/apps/todo-app/api/todos/` 与本模块 `/api/todos` 前缀不同，确认规则与 openapi 别写混。
- **表数文档** `docs/spec/database.md` 声称「按全新安装实测」，改完要实际重数，不凭推算。
- **到期提醒去重靠 `notifications.event_id` 的 UNIQUE**：`todo_due:<id>:<due_date>` 拼错或改格式会让同一条重复弹；`StoreNotification` 返回 false 时不广播（已在 `StoreNotification` 里保证，worker 不用自己再判）。
- **提醒只在本地日期到达时才发**，服务端时钟/时区决定「今天」；跨时区部署时提醒时间跟服务器本地时区走（跟定时任务的 cron 同口径）。
- **新增一种引用类型要同时改多处**：`quoteDrag.ts` 的 payload、`quoteItem.ts` 的 `QuoteDisplayType`/`TYPE_MARKER_LANGUAGE`/`resolveQuoteType`、`quoteSourceMeta.ts` 的图标与文案键（`quoteTypeKeys.test.ts` 会查中英两份）、`quoteJump.ts` 的跳转器与 `ChatPanelContent.vue` 的 `QuoteJumperContext`、后端 `locatorKeyOrder`。漏一处表现为卡片徽章不对或「跳转到来源」点了没反应。
- **拖拽只在宽屏**（`isWideScreen` 才 `draggable`，跟任务列表一致）；窄屏用行上的引用按钮。

## 10. 验收

- 左栏出现「待办」页签（定时任务之后、工作流之前），角标是当前项目未完成条数。
- 对话里对 AI 说「帮我记个待办：…」→ `add_todo` 不弹确认直接写入 → 面板里出现该条，带来源会话入口；`list_todos` 能列出；`update_todo` 标记完成；`delete_todo` 弹确认卡并显示标题。
- 记忆里不再出现长待办；`memory_write` 的说明和夜间整理提示词都指向待办。
- 面板切「全部项目」能看到所有项目的待办并带项目名；切回当前项目只剩本项目的。
- 把一条待办拖进右侧对话区 → 输入框上方出现引用卡（类型徽章「待办」+ 标题）；点行上的引用按钮走同一条路（可加批注）；发送后消息里带「[引用待办：…]」；点引用卡「跳转到来源」回到待办页签并展开该条；`todo.enabled` 关着时跳转给提示而不是切页签。
- 搜索框输入「构建」→ 只留下标题或说明含「构建」的条目（两个状态都在），命中处高亮；点 × 清空恢复原视图；`list_todos` 带 `query` 同样生效。
- 到期提醒：一条 `open` 且 `due_date` = 今天（或已过期）的待办 → 通知中心出现一条「待办到期：…」的 `app` kind 行（event chip「待办到期」）；页面开着时右上角弹 5 秒自动消失的完成卡片，页面失焦/关着时出浏览器通知（或系统通知）；同一截止日期不重复弹；改 `due_date` 后重新提醒；标记完成后不再提醒。
- 新建时填截止日期 → 列表显示「截止 MM-DD」；不填则没有这一项；编辑里能改或清掉；过期/今天到期的未完成条目分别标红/标黄；`add_todo` / `update_todo` 的 `due_date` 同样生效，格式不对时 400 并把服务端原话带给模型。
- 「功能编排」里关掉待办 → 页签消失，`GET /api/todos` 返回 409 `TodoDisabled`，重新打开数据还在。

## 11. 已拍板 / 仍待确认

已拍板（2026-12-25 用户选择）：
- 按项目分，面板里能切「全部项目」。
- 加 `todo.enabled` 总开关。
- 不做提醒，只要标题 + 说明 + 状态（2026-12-25 追加：**加一个可选的截止日期**，只到日）。
- 到期要有提醒：通知中心记一条 + 应用内弹窗 + 浏览器通知（2026-12-25 追加；每个截止日期只提醒一次）。
- 条目可拖进对话区、也可点引用按钮引用到对话（2026-12-25 追加，照定时任务那套）。
- 先写设计文档（本文），再出 HTML 交互原型，用户过一遍再动手。

仍待确认：
- 状态只要 `open` / `done` 两态，还是加一个「已放弃」（`dropped`，留着不删但不在未完成里）？
- 页签角标显示当前项目未完成数——还是全部项目合计？
