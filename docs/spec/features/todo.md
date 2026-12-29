# 待办（Todo）

平台自带的待办模块：左侧栏一个页签，列表只看当前项目（外加全局待办）；每条卡片上有作用域胶囊可在「项目级 / 全局级」之间切换；有独立的总开关 `todo.enabled`、四个内置 MCP 工具，到期有通知提醒。设计文档见 [`docs/plans/2026-12-25-todo-module-design.md`](../../plans/2026-12-25-todo-module-design.md)。

## 为什么单独做

记忆只装一句话（80 字硬上限，且每轮提示词都要注入），装不下的待办写进这里；定时任务是「到点自动跑 AI」，跟「记一条以后要处理的事」不是一回事。`hosted-apps-dev/todo-app` 是应用中心的示例应用，不是平台自带功能。

## 数据与接口

表 `todos`（见 [数据库表结构](../database.md#todos待办)）；HTTP 接口 `/api/todos`（GET 列表 / POST 新建）与 `/api/todos/{id}`（GET / PATCH / DELETE），规格在 `internal/api/openapi.yaml`。

- 作用域（`project_id`）：`project` = 只属于当前项目，`global` = 落库 `project_id = 0`，所有项目都看得到。`GET /api/todos?project=` 传项目路径时返回「该项目的 + 全局的」，缺省 = 全部项目，未知项目返回空列表。`PATCH {"scope":"global"}` / `{"scope":"project"}` 切换（`project` 归到当前请求的项目）；非法值 400。全局待办任何项目都能读、改、删。
- `status`：`open` / `done`；`q`：搜索标题或说明（不区分大小写，`%`/`_`/`\` 转义），传了 `q` 就忽略 `status`。
- `dueDate` 可选，只到日（`YYYY-MM-DD`，服务器本地时区）；`PATCH` 传空串表示清掉截止日期。
- `status` 只接受 `open` / `done`，其它值 400（不静默改成 `open`）。
- 单条读写（`GET` / `PATCH` / `DELETE /api/todos/{id}`）必须带项目 cookie（缺 cookie 403 `NoProjectSelected`），且待办属于该项目（否则 403 `AccessDenied`）；从没登记过的项目或不存在 404 `TodoNotFound`（读路径不建项目行）。
- 响应带 `openCount`（未完成条数，含全局待办；`project` 缺省时是全部项目合计，页签角标另按当前项目查一次）。

## 总开关

`todo.enabled`（默认 `true`）：关掉 → 页签消失、`/api/todos*` 返回 409 `TodoDisabled`、到期提醒 worker 停下；已存数据保留。

## 到期提醒

后台 worker（`internal/plugin/todo/reminder.go`）每 60 秒扫一次 `status='open' AND due_date <= 今天` 的待办，往已有的 `notifications` 表写一条（`kind=app`、`event_type=todo_due`、`event_id=todo_due:<id>:<due_date>`）。**复用现有 app_notification 通知机制**：不新增 kind、不新增 WS 事件；应用内完成卡片、浏览器/系统通知、IM 推送、通知中心列表都是现成的。`event_id` UNIQUE 保证同一截止日期只提醒一次；改了截止日期会重新提醒；已完成的不提醒。

## 内置 MCP 工具

分组 `todo`：`list_todos`（只读）、`add_todo`、`update_todo`、`delete_todo`（需确认，弹窗显示待办标题）。工具只转发到 `/api/todos`，规则留在服务端一处。`memory_write` 的说明与夜间整理提示词都写明：内容多、要分步、以后才处理的用待办记，不要压进记忆。

## 前端

- 左栏页签 `web/src/plugins/todo/`（`order: 52`，图标 `ListTodo`，角标是当前项目未完成数）。
- 面板 `web/src/components/todo/TodoPanel.vue`：**没有项目筛选**（列表只按当前项目取，切项目自动重拉）、搜索框（命中高亮，搜索时状态分段禁用）、未完成/已完成分段；卡片上下两块：**内容区**（勾选圈 + 标题行 + 说明，截止日期做成带日历图标的胶囊放在标题行右端，过期红 / 今天黄 / 已完成灰）→ 1px 通栏细线 → **工具区**（左：`ScopeBadge` 作用域胶囊，点一下在项目级 / 全局级之间切换并立即保存 + 弱化的创建日期；右：引用到对话 / 编辑 / 删除三个图标按钮）。说明收起时一行省略号纯文本预览、点标题展开后按 **Markdown 渲染**。
- 角标（当前项目未完成数）由插件的 `startBackground` 维护：启动拉一次、切项目重拉、功能关掉/页签被藏时由 `useDockLifecycle` 停掉。
- 新建/编辑走现成的 `BottomSheet`（窄屏底部抽屉、宽屏自动居中模态框），表单底部有「归属」作用域胶囊（复用 `ScopeBadge`）：新建默认项目级、可直接切全局级；编辑预填当前作用域，随保存一起提交。`POST /api/todos` 同样接受 `scope`（缺省 `project`，`global` 落 `project_id=0`，非法值 400）。
- 拖进右侧对话区或点引用按钮都能引用到对话：payload 与定时任务同一套（`language: 'todo'`、`locators: { todo: <id> }`），引用卡「跳转到来源」回待办页签并展开该条。
- 通知中心里 kind 仍是 `app`，`event_type=todo_due` 显示为「待办到期」。
