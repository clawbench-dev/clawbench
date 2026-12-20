# 工具正文的数据来源 + 卡片属性的取值范围（设计）

日期：2026-12-20
状态：已实现（后端 + 前端 + 文档），定向测试与类型检查通过。
补充（实现时定下的两点细节）：① 平台交互卡（AskUserQuestion / PermissionApproval）不走加载器——它们的 `input` 按契约内联在块上、结果由本地结算，`ContentBlocks` 的触发会跳过它们；② 渲染声明是异步到的，「哪些工具是 `inline`」在声明落地前看不出来，所以声明加载完成后触发会再跑一次（`loadRendererDecls().then`），否则应用声明的内联工具在首次渲染时会漏掉加载。

关联：`internal/model/chat.go`、`internal/service/session_executor.go`、`internal/ws/stream_hub.go`、`internal/handler/session_sync.go`、`internal/db/schema_init.go`、`internal/cardkit/cardkit.go`、`internal/apphost/manifest.go`、`internal/ai/block_helpers.go`、`web/src/composables/useToolCallDetail.ts`（新）、`web/src/components/chat/ContentBlocks.vue`、`web/src/composables/useToolDetailDrawer.ts`、`web/src/components/chat/FileDiffsDrawer.vue`、`web/src/components/chat/ChatPanelContent.vue`。

## 一句话

**把「块怎么序列化」从隐式变显式（精简是落库/发帧的人显式选的），并给前端立唯一的工具明细来源；把卡片属性 `number` 从「正整数」改成「整数 + 可选 min/max」。**

## 两个现象的根因

### 一、内联工具卡先显示「这次调用没有输出」，下一条消息才出内容

- 流式帧 `tool_use` / `tool_result` 不带工具的 input/output（`internal/ws/stream_hub.go:547/588`）——这个取舍是对的（大输出不该每帧发给每个观看端）。
- 回合结束的 `final_blocks`（`internal/service/run_turn.go:437`）注释写着「只有落库那份精简」，但它发的是 `[]model.ContentBlock`，一 JSON 化就走了 `model.ContentBlock.MarshalJSON`（`internal/model/chat.go:442`）里那条**自动精简**规则：`tool_use` 块的 `input`/`output` 被剥掉。**同一个隐式规则既管写数据库，又管发给浏览器**，所以「说好完整」的东西被悄悄改了形，而且以后加任何字段都会在两处同时生效。
- 前端**没有任何一家负责把工具的 input/output 补上**：`ContentBlocks.vue:746` 的 `fetchToolCallInputForAutoExpand` 只在组件挂载时跑、且以「缺 input」为条件；抽屉有自己的一套（`useToolDetailDrawer.ts:254`）；文件变更抽屉有第三套（`FileDiffsDrawer.vue:169`）。设计稿与给应用作者的文档（`hosted-apps-dev/docs/tool-renderers.md:94/119`）承诺「`ctx.item.output` 可能晚到，宿主在数据落地后会重挂你一次」——但**加载者是谁、什么时候加载**没有定义。`inline` 是后来加的呈现方式，配套的取数没一起建。结果：流式期间永远空，要等发下一条消息让消息列表重建、恰好重新挂载，才碰巧补拉出来。

### 二、`cb-card` 该变卡片却仍是代码块

- 块原文是 `{"card":"todo-stats","data":{"done":0,"total":1}}`，内容合法；但 `number` 属性的校验是 `n > 0`（`internal/cardkit/cardkit.go:509`），`done: 0` 被判 `bad_attribute`。类型说明本身就把两种语义塞进一个词：`AttrNumber is a positive integer (ids, counts)`（`cardkit.go:47`）——编号和计数混成一种，声明语言表达不了「非负整数」。
- 校验不过就「不转卡片、原文留正文」（既定规矩，保留），前端对 `cb-card` 不做任何处理 → 就是一个普通代码块。
- 放大它的三件事：校验规则在 `cardkit` 与清单预览校验 `apphost/manifest.go:1123` **各写一份**；校验失败**完全静默**（不写日志）；示例生成对数字固定写 `1`，示例与测试都没有 `0` 的用例。

## 本轮定下的决定

### 决定 1：`ContentBlock` 序列化忠实输出；精简是显式的

- 删掉 `model.ContentBlock.MarshalJSON` 的自动精简分支：块按自己的标签序列化（完整）。
- 新增 `model.SlimBlocks([]ContentBlock) []any`——**唯一**的「落库/发帧精简形状」生成器：`tool_use` 块（交互类 `AskUserQuestion` / `PermissionApproval` 除外，它们要内联 `input` 且不写明细表）剥掉 `input`/`output`，其余块原样；形状与今天完全一致（`SlimBlock` 的字段集逐项照抄，不留 `"input":null` 这类多出来的键）。
- 所有**落库**与 **`final_blocks` 帧**显式调它：`session_executor.go`（`flushStreamingLocked`、`buildContentJSON` 的每个分支）、`handler/session_sync.go`（ACP 重放落库）、`db/schema_init.go`（旧数据迁移改写）、`ws/stream_hub.go`（`final_blocks` payload）。
- `final_blocks` **保持精简**（定死并写进 `ai.interface.go` 的注释）：工具块的 `input`/`output` 不随帧走，重内容一律来自明细接口。理由：一轮几十次工具调用、大输出（Read/Grep 结果）全塞进一个 WS 帧会让它暴涨；侧表 + 懒取的取舍是整套架构已经选定的。思考块文本照旧完整发（前端流式展示在用）。
- 顺手更新引用了「MarshalJSON 自动精简」的注释：`service/session_share_payload.go`、`sessionexport/export.go`、`docs/spec/core/ai-backend.md` 里那句「含 MarshalJSON 的 slim/interactive 内联结构」。

### 决定 2：前端唯一的工具明细来源 `useToolCallDetail.ts`

新文件 `web/src/composables/useToolCallDetail.ts`，模块级响应式缓存，键 `${msgId}:${toolId}`（与 `shareMode.shareDataKey` 同形）：

```ts
type ToolCallDetailState = 'loading' | 'ready' | 'missing' | 'failed'
interface ToolCallDetail {
  state; name; input?: Record<string, unknown>; output: string;
  status: string; done?: boolean; durationMs?: number; summary?: string
}
```

- `getToolCallDetail(msgId, toolId)`：读缓存（响应式）。
- `ensureToolCallDetail({ msgId, toolId, sessionId?, force? })`：
  - **分享页**先看 `getShareToolCall`（快照内联了明细，永不发网络请求），命中就写 `ready`；
  - 缓存已 `ready` 且 `!force` → 直接返回；同键在飞 → 返回同一个 promise（**去重**）；
  - 否则 `GET /api/ai/chat/tool-call`，URL 与现有三处逐字一致（含可选 `session_id`）；
  - **404 自己重试**（最多 3 次、间隔 800ms，await 在同一个 promise 里；重试期间保持 `loading`），耗尽才是 `missing`；非 404 失败与网络异常是 `failed`（`appLog.w` 一行）；
  - `force` 会开新的一轮（内部 `seq` 递增，旧响应落地时发现被取代就丢弃），旧的 in-flight 不会被复用。
- `resetToolCallDetails()`：测试与登出清理用。
- 加载器只存「接口说了什么」；`done` / `status` 与实时块的单调合并（`markDone` / `applyStatus`）留在消费方。

**谁触发加载（平台定，不靠挂载碰巧）**：

- `ContentBlocks.vue`：`inline` 呈现的工具块出现在消息里时（挂载 + 块签名变化 watch）`ensure`；块由「未完成」转为完成的那一刻再 `force` 一次（缓存里若是半截输出，结束时刷新；同一块只触发一次 force）。
- 抽屉（`useToolDetailDrawer`）：打开时 `ensure`（按需）；`onToolResult` / `onToolUpdate` 轮询 / 重试按钮 / `TaskExecDetail` 的 msgId 变更用 `force`。同时 watch 当前键的缓存条目：别的消费方拉回来的更新，抽屉立刻跟上。
- `FileDiffsDrawer`：`ensure`（替换自己手拼的接口地址）。
- 删掉 `ContentBlocks.vue` 的 `fetchToolCallInputForAutoExpand` 与 `fetchedAutoExpandBlocks`、抽屉里 404 重试循环（`shouldRetryToolFetch`）与 `resolveEffectiveMsgId`。
- **合并规则**（`ContentBlocks.toolRenderItem` / `inlineToolFallbackHtml` / 实时块 watcher）：`input = 条目?.input ?? block.input`、`output = 条目?.output ?? block.output`、`done = block.done || 条目?.done`、`status = block.status || 条目?.status`。块被 `final_blocks` / `db_load` 整体替换成精简块时，渲染不回退（详情在缓存里）。

### 决定 3：卡片属性 `number` = 整数 + 可选 `min` / `max`

- `cardkit.Attr` 与清单 `CardAttribute` 各加 `Min *int` / `Max *int`（JSON 键 `min` / `max`，可选）。`number` 接受任何 JSON 整数（字符串、小数、null、布尔照旧拒绝）；声明了 `min`/`max` 就按边界校验。`min`/`max` 只能写在 `number` 属性上，`min > max` 是声明期错误。
- **校验只有一份实现**：`cardkit` 导出 `ValidateAttrValue(a Attr, raw json.RawMessage) error`（带人能读的原因：`must be an integer` / `must be at least N` / `must be at most N` / `must be a string`），`validateData` 与 `apphost.validateDemoValue` 都调它；`validateData` 把失败一律映成既有原因码 `bad_attribute` / `missing_attribute`。
- **示例必须合法**：`FormatExample` 取 `clamp(1, min, max)` 作为示例整数；新增测试钉住「每个声明的 `FormatExample` 都能被 `Extract` 解析」。
- 现有声明显式写边界：`todo-app` 的 `id` 写 `"min": 1`、`total`/`done` 写 `"min": 0`；内置 `scheduled-task` 的 `id` 写 `Min: 1`（`mcpserver/tools_task.go` 的兜底规格同步）。
- **校验失败要出声**：`ai.ConvertCardBlocks` 对每个 `Parsed == false` 的匹配打一条 `slog.Warn`（tag + reason）；原文继续留在正文（对的行为，不动）。一轮里 `buildResult` 与 `Finalize` 各过一次 `postProcessBlocks`，可能各打一条，接受。
- 已知边界：已经落库的那条消息里围栏已是普通文本（转块只在回合结束做一次），修完只对新消息生效——不回填、不写迁移。

## 文件级改动清单

| 文件 | 改什么 |
|---|---|
| `internal/model/chat.go` | 删 `MarshalJSON` 精简分支；加 `SlimBlocks`（+ 交互类判定）；注释重写：完整默认、精简显式 |
| `internal/model/chat_test.go` | 旧「marshal 自动精简」用例改成「完整输出 + `SlimBlocks` 精简」并钉住形状逐键一致 |
| `internal/service/session_executor.go` | `flushStreamingLocked`、`buildContentJSON` 各分支：落库用 `SlimBlocks`，返回给 `result.Blocks` 的保持完整 |
| `internal/handler/session_sync.go` | 重放落库 content 用 `SlimBlocks` |
| `internal/db/schema_init.go` | 旧数据迁移改写用 `SlimBlocks` |
| `internal/ws/stream_hub.go` | `final_blocks` payload 显式 `SlimBlocks` |
| `internal/ai/interface.go` | `final_blocks` 的 `Blocks` 注释写定：工具块精简、明细按需取 |
| `internal/service/session_share_payload.go`、`internal/sessionexport/export.go`、`docs/spec/core/ai-backend.md` | 改「MarshalJSON 自动精简」的措辞 |
| `internal/cardkit/cardkit.go` | `Attr` 加 `Min/Max`；声明校验（类型/边界/范围关系）；`validateData` 走共享解析；导出 `ValidateAttrValue`；`FormatExample` 取合法整数；更新类型注释 |
| `internal/cardkit/cardkit_test.go` | 0/负数/小数/字符串、边界内/外、`min>max` 声明错误、示例自校验 |
| `internal/apphost/manifest.go` | `CardAttribute` 加 `Min/Max`、`cardSpecOf` 透传、`validateDemoValue` 改调 `cardkit.ValidateAttrValue` |
| `internal/apphost/manifest_test.go` | 报错文案断言随新文案改，补边界用例 |
| `internal/ai/block_helpers.go` | `ConvertCardBlocks` 对未解析匹配打 `slog.Warn`（tag + reason） |
| `internal/ai/card_blocks_test.go` | 被拒的块打日志的用例（捕获 slog） |
| `internal/mcpserver/tools_task.go` | 兜底规格 `id` 加 `Min: 1` |
| `web/src/composables/useToolCallDetail.ts` | **新增**：唯一明细来源（见决定 2） |
| `web/src/composables/__tests__/useToolCallDetail.test.ts` | **新增**：缓存命中 / 去重 / 404 重试成功与耗尽 / 非 404 失败 / force 取代 / 分享快照 / reset |
| `web/src/components/chat/ContentBlocks.vue` | 删 `fetchToolCallInputForAutoExpand` 等；`ensure` 触发（挂载 + 签名 watch + 结束时 force 一次）；`toolRenderItem` / `inlineToolFallbackHtml` 合并条目 |
| `web/src/composables/useToolDetailDrawer.ts` | 拉取改走加载器（去掉自带 404 循环）；`force` 用于重试/结果/轮询；watch 当前键条目；保留 `markDone`/`applyStatus`/`_fetchInFlight` 延迟重试 |
| `web/src/components/chat/ChatPanelContent.vue` | `onToolResult` / `onToolUpdate` 传 `force: true`；实时 watcher 读合并后的 output |
| `web/src/components/chat/FileDiffsDrawer.vue` | 手拼接口换成加载器 |
| `web/src/components/task/TaskExecDetail.vue` | msgId 变更那次重拉传 `force: true` |
| `web/src/utils/chatStreamUtils.ts` | 删 `shouldRetryToolFetch` / `resolveEffectiveMsgId`（含测试） |
| `hosted-apps-dev/todo-app/manifest.json`、`docs/spec/features/hosted-apps.md`、`hosted-apps-dev/docs/cards.md` | `attributes` 写 `min`/`max` 的说明与样例；「正整数」改为「整数 + 可选 min/max」；调试小节加「日志里有 `card block rejected`」 |

## 测试计划

- Go：`go test ./internal/model/ ./internal/cardkit/ ./internal/apphost/ ./internal/ai/ ./internal/ws/ ./internal/handler/ -run '...'`（受影响的定向包）再跑 `./internal/service` 的相关用例。
- 前端：`npx vitest run` 受影响文件（新 composable、`ContentBlocks.test.ts`、`useToolDetailDrawer.test.ts`、`FileDiffsDrawer.test.ts`、`TaskExecDetail.*`、`chatStreamUtils.test.ts`）。
- 构建：`./build.sh --restart` 让界面能立刻验。

## 代价与边界

- 旧消息不回填：那条已经变成代码块的 `todo-stats` 围栏保持原样，新消息生效。
- `final_blocks` 保持精简，所以线上帧大小不变；内联工具的正文在「工具结束」那一刻起由加载器补一份明细（每块一次请求，之后走缓存）。
- 一次校验失败的卡片一轮可能打两条 warn（`buildResult` 与 `Finalize` 各一条），不做去重机制。
