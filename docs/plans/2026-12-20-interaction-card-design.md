# 交互并入卡片体系设计（提问卡 + 需确认卡）

日期：2026-12-20
状态：设计稿 v3（已对照 12-20 后续两笔提交补齐，见文末「对照后续提交」）；五期均已实施，见文末「实施记录」
关联：`docs/plans/2026-12-19-tool-render-plugin-design.md`（卡片与工具渲染的统一渲染模块）、`docs/plans/2026-09-19-ask-question-native-markdown-design.md`（将被本设计取代）
参考：同级项目 `../deepseek-harness` 的 `packages/interaction/user-questions`（答案形状、skipped 语义、pending/迟到回复、子智能体不许问）

## 一句话

**卡片是「声明 + 实例」两件东西；「能不能作答、答案去哪」成为卡片声明的一部分，不再每张卡各写一套。** 提问卡和需确认卡都变成内置卡片类型（`ask` / `confirm`），不再伪装成 `AskUserQuestion` / `PermissionApproval` 两个假工具调用；所有作答共用一个入口、一份状态、一条持久化记录；确认卡多加一种呈现方式：**会话内的弹出层（`dialog`）**。

## 今天的问题

> 关于 `文件:行`：本稿写于实现之前，**没写明「现在是 …」的行号一律是写稿时（基线 `af637e4ba`）的位置**。本分支落地后卡片相关实现大改，不少被引用的函数与文件已经删掉或改写（`ConvertAskQuestionBlocks`、`PermissionApproval` 假工具块、`internal/service/card_decisions.go`、`cardIDMessageRE`、`isInteractiveToolName` 白名单、`chatRenderers/question` 家族……），点过去看不到原来的代码是预期。要核对现状按符号名 grep。

下表就是改造前的样子：

| | 提问卡 | 权限请求卡 | MCP 工具确认 |
|---|---|---|---|
| 怎么产生 | 系统提示教模型写 `<clawbench-ask-question>` 标签 → 定稿时 `ConvertAskQuestionBlocks`（`internal/ai/block_helpers.go:130`）合成一个 `tool_use`（名字 `AskUserQuestion`） | ACP 客户端在权限回调里凭空发一个 `tool_use`（名字 `PermissionApproval`，`internal/ai/acp_client.go:886`） | `confirm.Guard` 中间件拦下回调请求 → 广播 WS `mcp_tool_confirm`（`internal/confirm/broker.go:27`） |
| 渲染 | `web/src/chatRenderers/question`（字符串 HTML + DOM 状态机） | `web/src/chatRenderers/permission`（字符串 HTML） | 全局弹窗 `McpToolConfirmDialog.vue`（一次一张，`App.vue:652`） |
| 答完去哪 | 拼成一段 Markdown 当用户消息发出去（`renderToolDetail.ts` 的 `submitAskView`） | `POST /api/ai/permission/respond` | `POST /api/mcp/confirm` |
| 状态存哪 | 浏览器内存（`askQuestionState.ts`） | ACP 连接的 `pendingPermission` map | `confirm.Broker.pending` map |
| 记录 | 无（答完就是消息） | 块上 `done`/`output` | **完全没有** |
| 通知 / 归属 | 无归属问题（就是消息） | `permission_pending` 事件、会话盾牌、IM 推送 | **没有会话归属**、没有通知、不能从历史回看 |

同一个「等人答一下」的能力被写了三份：三套产生方式、三套渲染、三个回答接口、三份状态存储、三种记录。缺的都是同一件事——**答案本身是个带身份、可持久化、可多处同步的结构化对象**。

## 新模型

### 卡片是「声明 + 实例」

- **声明（Spec）**：一种卡片类型是什么（`cardkit.Spec`），新增三件事：
  - `authored`：谁能造它——`model`（模型写 `cb-card` 围栏，缺省）或 `platform`（只有平台能植入，围栏里写这个 tag 不认、原样留成代码块）。
  - `answerable`：这张卡会向用户要答案（块保持 `open` 直到作答/过期/取消）。
  - `channel`：答案默认走哪条结算通道（见下）。
  - 现有字段（`tag` / `attributes` / `presentation` / `fallback` / `title` / `entry` / `capabilities` …）一条不动。
- **实例**：会话内容里的一块 `card` block（`type:"card"`），字段沿用现有的 `id / name / input / text / done`，新增：
  - `presentation`（可选，覆盖声明里的呈现方式——同一种卡由平台植入时可以改呈现）；
  - `state`：`open | settled | expired | cancelled`（可作答卡才有）；
  - `channel`：`record | message | waiter`（作答卡才有）；
  - `expires_at`：毫秒时间戳（可选，没有就不过期，由回合结束/取消收场）。

**块是唯一的卡片载体**：模型写的卡、平台植入的卡都是 `card` block。区别只在 `name`（选哪个声明）、`presentation`（画在哪）和 `channel`（答案去哪）。

### 三种呈现方式（`presentation`）

| 值 | 长什么样 | 今天谁用 |
|---|---|---|
| `inline` | 内联在消息流里，总是摊开 | 提问卡、定时任务卡、应用卡片 |
| `expand` | 一行胶囊，点开在抽屉 | 卡片声明也能选（现有） |
| **`dialog`（新增）** | **不在消息流里；由所属会话的聊天面板画成弹出层**（一次显示最早的一张未结卡，其它排队；带遮罩、可由平台画关闭） | 需确认卡、阻塞式提问（ACP elicitation）、凭证卡（`secret`） |

`dialog` 卡在**结清后**于消息流里留一行紧凑记录（复用 `expand` 的胶囊形状）：图标 + 标题 + 结果（「已允许」「已拒绝」「已回答」「已过期」「已取消」），点开能看到当时的标题/详情/问答。同时把结算结果写进块的 `text` 兜底文案（分享页 / 模块缺失时也能读出结果）。

**这条只对真的有 `card` 块的卡成立。** 块只有两个来源：模型写的 `cb-card` 围栏（`internal/ai/block_helpers.go:173`）与 ACP 表单提问的 `card` 流事件（`internal/ai/acp_elicitation.go:169`）。**需确认卡与凭证卡是平台在 `cardreq` 里登记出来的，从头到尾不产生 `card` 块**，所以它们结清后在消息流里没有那一行记录——状态只留在 `card_settlements` 表里。设计早期承诺的「AI 问过什么、我怎么答的永远查得到」，目前只对 `ask` 卡（模型写的 inline 卡 + elicitation 的 dialog 卡）成立。

`presentation` 由声明给默认，**实例可覆盖**：同一个 `ask` 卡，模型写在正文里是 `inline`，平台植入的阻塞表单是 `dialog`。

### 答案：一种形状，三条结算通道

**答案形状统一**（对齐 deepseek-harness）：

```jsonc
{ "answers": [ { "id": "q1", "selected": ["方案 A"], "custom": "补充说明" } ] }
```

- `id` 是题目身份（提问卡每题一个稳定 id，缺省由平台补 `q1..`；确认卡固定 `decision`）。
- `selected` 是选中的值：**提问卡是选项的 `label`**（模型要读的就是它）；**确认卡是选项的 `id`**（不透明令牌，原样交回调用方，`label` 只是给人看的）。
- `custom` 可选：提问卡允许自由填写；确认卡不允许。
- 空 `selected` 且无 `custom` = **明确跳过这题**（「没问这一题就继续，别再问一遍，也别当成许可」——这句话写进工具/提示词与校验说明）。

**三条通道**（`channel`，由生产者盖在实例上，缺省取声明）：

| 通道 | 谁在等 | 答案的归宿 |
|---|---|---|
| `record` | 没人 | 只记录；模型下一轮开头收到一条回执（沿用 `card_decisions` 的 `TakeCardNotices` 机制） |
| `message` | 没人 | 服务端把答案组装成一条**用户消息**送进会话（走普通发送路径：空闲开新一轮、忙则排队）；这是提问卡缺省 |
| `waiter` | 一个进程内的等待者 | 唤醒等待者：MCP 确认放行/拒绝、ACP 权限选项、ACP 表单答案。**只有服务端能造 `waiter` 卡**（`authored: platform`） |

### 状态机

```
         作答/结算            过期
open ─────────────► settled   ────► expired
   │
   └── 回合结束/取消/服务退出 ──► cancelled
```

- **先答者胜**：结算是一次原子认领（登记表里 `Settle` 成功才算数），第二次提交 409（`already_settled`），不重复触发。
- 过期由登记表的计时器触发；**回合结束由 `CancelByOwner(owner)` 收场**（等待者收到取消结果）：卡片在
  `Open` 时记下「开它的那一回合」（`cardreq.SetOwnerLookup` 注入的回调查当前回合 id，见
  `internal/service/session_runtime.go` 的 `CurrentTurnID`），回合收尾时只取消**自己的**卡——
  并行群聊里先结束的成员不会误杀兄弟成员正在等的卡，而**回合结束后才到的卡（无 owner，例如后台任务
  的权限请求）不会被任何回合收掉**，按作答 / 自行过期 / ACP 连接死亡收场。
- 每次状态迁移：写结算表 + 发 `card_update` WS 事件（`{session_id, card_id, state, answers}`）+ 更新会话「有待处理卡」标记。

## 内置卡声明

全部进 `internal/cardkit` 的 `builtinSpecs`（`app: "builtin"`），与 `scheduled-task` 并列：`scheduled-task`、`ask`、`confirm`、`secret`（`internal/cardkit/cardkit.go:202`）。前端那边**只有两张进内置模块表 `web/src/utils/builtinCards.ts`**——`scheduled-task` 与 `ask`，它们的 `card` 块是 `inline` 呈现、由 `CardHost` 挂组件；`confirm` 与 `secret` 不在这张表里，它们是 `dialog` 呈现，由 `CardDialogOverlay.vue` 直接挂 `ConfirmCard.vue` / `SecretCard.vue`（见「`dialog` 呈现：会话内弹出层」）。

### `ask`（提问卡）

- 声明：`authored: model`（但平台植入的阻塞表单也用它，实例覆盖 `presentation: dialog` + `channel: waiter`）、`answerable: true`、`channel: message`、`presentation: inline`、图标、标题「提问」、兜底文案「等待你的回答」。
- 数据（模型写的 `cb-card` 内容）：

```jsonc
{
  "card": "ask",
  "data": {
    "questions": [
      {
        "id": "q1",
        "header": "方案选择",
        "question": "你更倾向哪种实现方式？",
        "multiSelect": false,
        "options": [
          { "label": "方案 A", "description": "快但不够安全" },
          { "label": "方案 B", "description": "安全但慢" }
        ]
      }
    ]
  }
}
```

- 严格校验（**校验不过 = 不转卡片，围栏原文留在正文**，沿用现有规矩）：
  - `questions` 非空数组；每题 `question` 为非空字符串；`options` 可有可无（可以只是自由作答）；`multiSelect` 默认 false；`header` 可选；
  - `id` 可选，缺省补 `q1..`；重复报错；
  - 未声明的键一律拒绝（沿用「严格」）。
- 属性声明借**新属性类型 `json`**（`cardkit.AttrJSON`）：`questions` 声明为必填 `json`，具体形状由该 tag 的内置校验器检查（见「cardkit 改动」）。
- 提示词：由 `cardkit` 从声明生成示例（`FormatExample`），不再手写格式；进 `commonRulesTemplate`（`internal/model/agent.go:911`）那段「用户交互」小节，**整段替换掉 `<clawbench-ask-question>` 标签教学**（那里有 100 多行）。

### `confirm`（需确认卡）

- 声明：`authored: platform`（**模型写 `cb-card` 写 `confirm` 不认**——防止模型自己画一张「要不要删」的卡然后自己接着删）、`answerable: true`、`channel: waiter`、`presentation: dialog`、图标盾牌 `ShieldAlert`、标题「需确认」、兜底文案「需要你确认」。
- 数据（平台构造）：

```jsonc
{
  "card": "confirm",
  "data": {
    "title": "删除任务",
    "detail": "任务「每日备份」每天 18:00",
    "options": [
      { "id": "allow",  "label": "允许",   "kind": "allow_once" },
      { "id": "deny",   "label": "拒绝",   "kind": "reject_once" }
    ]
  }
}
```

- 校验：`title` 必填；`detail` 可空；`options` 至少两个、`id` 唯一且非空、`label` 非空；`kind` 取 ACP 的 `allow_once | allow_always | reject_once | reject_always`（只用于画按钮配色，业务不看它）。
- 一张确认卡 = **一道题** `id: "decision"`，答案 `selected: [选项 id]` 恰好一个。
- 两个生产者都映射到这一张卡：
  - **ACP 权限**：`toolName`/`toolInput` 写进 `detail`（复用 `permissionDetail` 的排版），ACP 的 `PermissionOption.OptionId` 当 `id`、`name` 当 `label`、`kind` 原样；
  - **MCP 工具确认**：`title`/`detail` 来自 `confirm.Rule.Title` 与 `Describe`，选项固定 `allow`/`deny`（`allow_once`/`reject_once`）。
- 命名中性：内部标识符 `confirm` / `needsConfirm`，**不再出现「dangerous / 危险」**（规则表 `dangerousRules` → `confirmRules`，`registry.toolMetas` 的 `Dangerous` → `NeedsConfirm`，`/api/mcp/tools` 字段同步改，设置页徽标「危险」→「需确认」，文档同改）。

### `secret`（凭证卡）

- 声明（`internal/cardkit/cardkit.go:273`）：`tag: "secret"`、`authored: platform`（模型写 `cb-card` 写 `secret` 不认，理由同 `confirm`——不能让模型伪造一张「平台要你的密码」）、`presentation: dialog`、图标 `key`、标题「需要填写凭证」、兜底文案「需要你填写凭证」。**`answerable` 故意是 `false`**（原因见下「作答入口」）。
- 数据三个字段：`name` 与 `reason` **必填非空**，`description` **可选**（不写或写空串都收，落进凭证库就是一个空用途，不算错——与 `internal/secrettools/secrettools.go:643` 的 `requestTool` 只强制 `name`+`reason` 一致）；未声明的键一律拒绝（`validateSecretPayload`，现在是 `internal/cardkit/interactive.go:282`）：

```jsonc
{ "card": "secret", "data": { "name": "OPENAI_API_KEY", "description": "调用模型用的 OpenAI 凭证", "reason": "下一步要调用 OpenAI 接口" } }
```

- 生产者是 `internal/secretrequest`（`secret_request` MCP 工具）：登记进 `cardreq` 时 `tag=secret`、`channel=waiter`、`expires_at = now + 2 分钟`（`Timeout`），标题由 i18n 给出、`detail` 取 `reason`（`internal/secretrequest/broker.go:164`）。**它和确认卡一样没有 `card` 块**，弹层从 `GET /api/cards/pending` 的快照里看到它。
- 弹层里画的是 `SecretCard.vue`：打码输入框（`type=password` + 眼睛按钮）、凭证名 / 用途 / 请求理由三行、倒计时；倒计时归零只让按钮失效，真正的过期以服务端 `card_update` 为准。
- **作答走 `POST /api/secrets/request/respond`（`{id, save, value}`），不是 `/api/cards/answer`**：值只经 `secretstore.Create` 落地（`internal/handler/secret_actions.go:153`）；交给 `cardreq` 的答案只有一个不含值的令牌（`decision=saved` / `declined`，`internal/secretrequest/broker.go:233`），所以值不会出现在 `card_settlements`、`card_update` 广播、`card_pending` 事件、日志或模型上下文里。通用答题入口必须把它挡在门外：`ServeCardAnswer` 因 `Spec.Answerable == false` 直接回 400 并点名让它去 `/api/secrets/request/respond`（`internal/handler/cards.go:206`）——放它进来就会把卡结清成「已保存」，而值根本没进凭证库。
- 会话归属与确认卡同一套（下节那三条来源）：归不到就 409 拒绝、不弹卡（`internal/handler/secret_actions.go:90`）。

## cardkit 改动（后端）

| 改什么 | 在哪 | 说明 |
|---|---|---|
| `AttrJSON` 新属性类型 | `internal/cardkit/cardkit.go` | 只校验「存在 + 非空」，不校验内部形状；内部形状由该 tag 的内置校验器管 |
| `Spec` 加 `Authored` / `Answerable` / `Channel` | 同上 | `Authored` 缺省 `model`；`Channel` 为空 = 不是作答卡 |
| 内置 `ask` / `confirm` 声明 + 两个严格校验器 | 同上（`builtinSpecs`） | 校验器按 tag 注册，`Extract` 对内置卡调用；应用卡仍按 `attributes` 校验 |
| `Extract` 认 `Authored` | 同上 | 围栏里的 `card` 名字指向 `platform` 专属 tag → 不算卡片（`Parsed=false`），原文保留 |
| `FormatExample` 支持 `json` 属性 | 同上 | 示例里 `json` 属性用占位对象 `{"…":"…"}` 或该 tag 的定制示例；`ask` 的示例来自它的校验器（保证可读且能被自己接受） |
| 应用清单/cards[] 不新增字段 | `internal/apphost/manifest.go` | `answerable`/`authored` 只在内置表与 `cardkit.Spec` 上，暂不外露给应用（见「不做的事」） |

## 块与持久化

### 块字段

`internal/model/chat.go` 的 `ContentBlock` 新增（`omitempty`，只有 card 块用到）：

```go
CardPresentation string `json:"presentation,omitempty"` // 覆盖声明的呈现方式
CardState        string `json:"state,omitempty"`        // open | settled | expired | cancelled
CardChannel      string `json:"channel,omitempty"`      // record | message | waiter
CardExpiresAt    int64  `json:"expires_at,omitempty"`   // 毫秒
CardAnswers      []CardAnswer `json:"answers,omitempty"` // 读历史时从结算表回填
```

`CardAnswer` 就是 `{id, selected, custom}`。

### 结算表（替换 `card_decisions`）

新表 `card_settlements`（`internal/db/schema_init.go`；未发布功能直接改，不留旧表）：

```
id, session_id, card_id, tag,
kind     -- 'answer' | 'action'
state    -- settled | expired | cancelled（action 行记 settled）
verb     -- answer | dismiss | complete | reopen
answers  -- JSON（answer 行）
title    -- 用于回执/推送显示
data     -- 现有 card_decisions 的 payload
notified_at, created_at
UNIQUE(session_id, card_id)
```

- `kind='answer'`：**只插不改**（`INSERT … ON CONFLICT DO NOTHING` 成功才算认领），先答者胜。
- `kind='action'`：沿用今天 `card_decisions` 的 upsert（`dismiss`/`complete`/`reopen`，后一次覆盖前一次，`notified_at` 重置）。
- `TakeCardNotices` 不变，读这张表里 `notified_at IS NULL` 的行；answer 行也按同一格式给回执（`record` 通道靠它；`message` 通道答案本身就是消息，不需要回执；`waiter` 通道由等待者拿到结果）。

### 读历史时的回填

历史加载（聊天历史接口的块装配、分享页装配）批量查本会话的 `card_settlements`，按 `card_id` 把 `state`/`answers` 填回块（同一套做法见 `chat_tool_calls` 的回填）。**块本身在库里不改写**——状态是侧表权威，写块会跟流式落库互相踩。

### 待答登记表（新包 `internal/cardreq`）

一个进程级登记表，管「正在等人的卡」：

- `Open(req)`：分配 `card_id`（`card-req-<uuid>`）、登记等待者、起过期计时器、通知「新卡出现」。
- `Settle(cardID, answers)`：原子认领；写 `card_settlements`；发 `card_update`；调用等待者的回调（按 `channel`）。
- `Expire(cardID)` / `CancelByOwner(owner)`：结算为 `expired` / `cancelled`，唤醒等待者告知取消。
  owner 是登记卡片时正在跑的回合（`OpenRequest` 之外由 `SetOwnerLookup` 钩子补上，`cardreq` 不认识
  `internal/service`）；owner 为空的卡不归任何回合，`CancelByOwner("")` 什么也不做。
- `PendingBySession(sessionID)`：给会话列表「盾牌」用，按登记序（`entry.seq`）返回——弹层显示「最早等的
  那张」。`Pending(sessionID, cardID)` 给作答入口用。
- 依赖方向：`cardreq` 只依赖 `model` / `ws`（发事件）与一个注册进来的「把卡插进正在跑的回合」钩子；`confirm` / `ai` / `service` / `handler` 都能引它，不引 `service`（沿用 `internal/archguard` 的约束）。

## 呈现与前端

### 宿主与内置模块

- 内置 `ask` / `confirm` 都是**内置卡片模块**（像 `scheduled-task` 包 `TaskChatCard.vue` 那样挂 `mount(el, ctx)`），实现是两个 Vue 组件：`AskCard.vue`、`ConfirmCard.vue`。
- `CardContext` 补上卡片状态与新动作（`web/src/utils/cardModule.ts`）：

```ts
ctx.card = {
  state: 'open' | 'settled' | 'expired' | 'cancelled' | '',
  answers?: CardAnswer[],
  expiresAt?: number,
  channel?: 'record' | 'message' | 'waiter' | '',
}
ctx.host.answer(answers: CardAnswer[]): Promise<void>   // POST /api/cards/answer
```

- `act(verb, payload)` 仍留给内容卡的动作（`dismiss`/`complete`）；`answer` 是新方法，两条分开（语义不同：一个记录动作，一个结算作答）。
- `CardHost.vue` 挂模组时把 `state`/`expiresAt`/`answers` 传进去；收到 `card_update` 或宿主数据更新就重挂（跟现有 `taskEntry`/`renderersEpoch` 一样）。

### `dialog` 呈现：会话内弹出层

- 新增 `web/src/components/chat/CardDialogOverlay.vue`，挂在聊天面板层（`ChatPanelContent.vue` 里，不在 `ContentBlocks.vue` 里）：
  - 待答卡片**不从会话内容里筛**，读的是 `cardreq` 登记表的快照：`GET /api/cards/pending?session_id=`（`internal/handler/cards.go:88`）返回该会话还挂着的卡（`cardId` / `tag` / `title` / `detail` / `channel` / `expiresAt` / `data`），前端存进 `web/src/composables/useCardPending.ts` 的按会话快照。事件只说「有变化」——`card_pending` / `card_resolved` 触发重拉（`useChatSession.ts:1589`），`card_update` 把那张卡从快照里拿掉（`App.vue` 的 `card_update` 监听）。这样页面刷新、中途切会话都还能看到正在等的那张卡，也不依赖事件的到达顺序或补发。弹层只认 `confirm` / `ask` / `secret` 三种 tag，按登记顺序取最前一张显示，其余排队；
  - 平台画弹层外壳（共享的 `ModalDialog`，一次只弹一张，底部「稍后」按钮 = 收起），**卡片模块画正文**（`ConfirmCard.vue` / `SecretCard.vue` / `AskCard.vue` 的正文部分，含标题、详情、选项按钮、倒计时）；
  - 到期由服务端把卡结清成 `expired`，`card_update` 到了把它从快照里拿掉，弹层自动收起或切到下一张。
  - **关闭弹层不等于拒绝**：关掉只是本地收起这一屏（面板右下角留一枚「N 张待处理」胶囊，点一下再打开；换会话或换卡自动恢复），会话列表盾牌仍在。要结束只有作废（超时/取消）或作答。
- `ContentBlocks.vue` 的 `card` 分支：
  - `inline` → `CardHost` 照旧（提问卡就是这一支）；
  - `expand` → 胶囊 + 抽屉照旧；
  - `dialog` → `open` 时在流里不画，结清后画一行胶囊（图标 + 标题 + 结果标签），点开抽屉看详情与答案（只读）。**这一支只有带 `card` 块的卡走得到**：模型写的 `ask` 卡与 ACP elicitation 的 `ask` 卡有块；确认卡与凭证卡只在 `cardreq` 里登记、没有块，因此它们在流里永远不会出现这一行（见「三种呈现方式」）。

### 删掉的前端专用件

- `web/src/chatRenderers/question/`（含 `state.ts` 那 796 行 DOM 状态机与 `askSubmitShortcutWiring.test.ts`）、`web/src/chatRenderers/permission/`（含 `action.ts` 的点击处理器）——两个工具渲染家族整个删
- `ContentBlocks.vue` 里的：`block.type==='text'` 提问标签分支（`:535`）、`isAskQuestion` / `isPermissionApproval` / `isPermissionResolved` / `permissionResult*` / 合并多张提问卡（`shouldMergeAskCards` 等） / 提问侧表（`blockAskQuestions`）整链 / `needsToolDetail` 里对两个名字的豁免（`:742`）
- `web/src/utils/askQuestionState.ts`（内存答题状态，`useSessionManager.ts:9` 与 `useToolDetailDrawer.ts:6` 的调用一并删）、`renderToolDetail.ts:271` 对 question/state 的重导、`web/src/utils/askQuestion.ts` 与它的 parity 镜像与语料
- 新工具渲染契约里只服务这两张卡的两个字段：`ToolBlockCtx.askKey`、`ToolRenderItem.askKey` / `hasInput`（`renderModuleTypes.ts:40/157/159`，以及 `ContentBlocks` 里 `toolRenderItem` 的 askKey、`toolBodyRender` 的 `ctx.item.hasInput` 分支）
- `web/src/composables/useMcpConfirm.ts`、`McpToolConfirmDialog.vue`、`App.vue` 的 `mcp_tool_confirm` 监听

### 通知（按已定口径）

- 事件：`session_update` 的 `permission_pending` / `permission_resolved` 改名 `card_pending` / `card_resolved`（中性、涵盖确认卡 + 阻塞提问）；数据里带 `card_id` / `card_title` / `card_detail`（不再带 `tool_name`/`tool_input` 两个权限专用字段）。
- 会话列表盾牌：`chat_session.go` 的 `PendingApproval` → `PendingCard`（JSON `pendingCard`；同一枚盾牌，同一 `sessionRowStatus` 的 `pending` 态；悬停文案 `session.statusPending` 也从「等待审批」改成「有卡片等你处理」），数据来源从 `GetPendingApprovalSessionIDs` 换成 `cardreq.PendingSessionIDs`。`useChatSession.ts:1594` 收到 `card_pending`/`card_resolved` 后重拉列表。
- 应用内浮条（`App.vue` 的 `handleCompletionEvent`）：同现有 `permission_pending` 分支；`body` 换成卡片标题（`card_title`）。
- 系统/桌面通知（`useGlobalEvents.ts` 的 `showEventBrowserNotification`）：同一分支，标题「需要你处理」，正文卡片标题。
- 通知中心：`session` 类加事件 `card_pending`（芯片「需要你确认」、盾牌图标、warning 色调），点击跳会话——沿用现有 `RUN_*` 表。
- 断线补发（`pending_events`）：`card_pending` 行沿用不按「已读」压掉的规则，但**过期时间不用卡片的 `expires_at`，而是固定 7 天 TTL**（`pendingEventCardPendingTTL`，`internal/service/pending_events.go:48`）——卡片本身 2 分钟就作废，补发一条早已失效的卡看着没意义，但客户端重放后是照 `card_pending` 去重拉 `GET /api/cards/pending` 的（见上文「会话内弹出层」），落到已失效的卡就是空列表，无害；反过来，事件必须活得比普通完成事件久，离线客户端才学得到「曾经有张卡在等你」。结清时删对应待处理行。
- IM 推送：**只发一条提示**（不能作答）：标题「需要你确认」，正文写会话名 + 卡片标题/详情，末尾一句「请到 ClawBench 应用里确认」；不带回复命令（现有 `permission_pending` 的推送里有 `/reply` 引导，这条去掉）。

## 生产者接线

### ① 模型写的提问卡（非阻塞，`inline`）

- 模型在正文里写 `cb-card` 围栏，`card: "ask"`（格式说明来自 `cardkit` 生成的示例）。
- 定稿时 `ConvertCardBlocks`（现在是 `internal/ai/block_helpers.go:120`）照现路径转成 `card` block：`Name: "ask"`、`Input` 校验后的数据、`Text` 兜底、`Done: true`、`Channel: "message"`（声明缺省）、`State: ""`（非阻塞，不参与状态机）。
- `ConvertAskQuestionBlocks`（`:130`）与 `internal/askquestion` 包删除；`<clawbench-ask-question>` 不再被识别（老消息按既有「老消息一律不管」口径：七转旧标签留在文字里）。
- 系统提示：`commonRulesTemplate`（`internal/model/agent.go:911`）里那一整段标签教学换成一小段——「要给用户选项/确认时，写一个 `cb-card` 围栏，`card` 为 `ask`（示例由 `cardkit` 生成）；不要把卡片当工具调用」；外部智能体的 `acpAskToolGuardTemplate` 保留「不要调 AskUserQuestion」的警告，但把「用标签」改成「写 `ask` 卡片块」。

### ② ACP 权限 → `confirm`（`dialog` + `waiter`）

- `RequestPermission`（现在是 `internal/ai/acp_client.go:765`）不再发 `PermissionApproval` 的 `tool_use`，也**不发 `card` 流事件、不往消息历史里写 `card` 块**：它只在 `cardreq` 登记一张等待者卡（`cardreq.Open`，现在是 `internal/ai/acp_client.go:867`，卡 id 是 `perm_<成员 clawbench 会话的 8 位短哈希>_<toolCallID>`——带成员身份，因为 `toolCallID` 只在单个 agent 进程内唯一，而群聊时间线会话装着多个成员的连接，两个同后端成员都会发 `call_write_perm_1`、裸 `perm_<toolCallID>` 会撞键；见 `internal/ai/acp_permission_card.go` 的 `permissionCardID`）——`confirm`、`presentation: dialog`、`channel: waiter`、无 `expires_at`（随回合取消失效）。前端弹层从 `GET /api/cards/pending` 的快照看到它。`card` 流事件只有 ③ 的 ACP 表单提问一条来源（`internal/ai/acp_elicitation.go:169`）。
- 等待者回调里调 ACP 的 `RequestPermissionResponse`：拿到 `selected[0]` → 用对应 ACP OptionId 应答；卡片被取消/回合结束 → `cancelled` outcome。
- `service.RespondPermission`、`GetPendingApprovalSessionIDs` 的权限计数改为从 `cardreq` 取（`pendingPermission` map 删掉）。
- 自动批准：`autoApprove` 分支仍在 ACP 侧直接应答，不产生卡（或者产生一张已结清的记录卡？**不做**，与今天一样不留卡）。

### ③ ACP 表单 elicitation → `ask`（`dialog` + `waiter`）

- `internal/ai/acp_elicitation.go` 把 JSON-Schema 表单转成 `ask` 卡的 `questions`（沿用现有转换，把 `key`/`value` 放进题与选项的 `id`/`value` 语义），发 `card` 流事件：`presentation: dialog`、`channel: waiter`、`expires_at: now+30min`（保留 `elicitationAnswerTimeout`）。
- 答案 `{answers}` 转回 elicitation 的 `content`（按题 key 取值）；超时/取消 → 结算为 `expired`/`cancelled`，应答 `accept(empty)` / `cancel` 同今天。
- 不再发 `AskUserQuestion` 假工具块，也不再需要 `elicitationId` 塞进 input。

### ④ MCP 工具确认 → `confirm`（`dialog` + `waiter`）

- `internal/confirm` 保留规则表与 `Guard`（闸在中间件，删不掉也绕不过），但 `Broker.Request` 改为：
  - 取会话归属（见下节）；构造 `confirm` 卡数据（`title` = `Rule.Title`，`detail` = `Describe`，`options` = 允许/拒绝）；
  - 在 `cardreq` 登记等待者（`expires_at = now+2min`，保留 `confirm.Timeout`）。**卡不进消息历史**：确认卡没有 `card` 块，`cardreq` 只登记待答状态并触发通知（open 钩子挂的是 `EmitCardPending`，`internal/service/card_notifications.go:40`），前端弹层靠 `GET /api/cards/pending` 拉到它——原来那套「往正在跑的回合里追加 `card` 块、前端从块里筛」没有做，也不需要：弹层不读块。
  - 用户答「允许」→ 等待者返回 nil（请求放行）；拒绝/过期/取消 → 返回对应错误（403 / 409 同今天）。
- 归不到会话就 **409 拒绝**（见下节），不弹卡、不猜。这一步不用「退回旧的全局事件」：全局事件已被删（`mcp_tool_confirm` 那条链整个拿掉）。
- 删除 `mcp_tool_confirm` 事件、`/api/mcp/confirm`、前端队列与弹窗。

## 会话归属（MCP 确认必经）

确认卡要出现在「它所属的那个会话」，回调请求必须能说出自己属于哪个会话。三条来源（优先级从上到下）：

1. **网关请求头**（内置智能体）：内置智能体的工具调用本来就带 `clawbench_session_id`（`internal/agentcore/mcptools/tool.go:234` 的隐藏参数），`mcpserver` 的中间件已把它摘进 context（`internal/mcpserver/callerctx.go:44`）。让 `Gateway.do()` 在发回调请求时，只要 context 里有调用方会话，就加一个 `X-ClawBench-Session-ID` 头；`confirm.Guard` 从请求头读。**只信令牌校验通过后的头**（与 `X-ClawBench-Agent-ID` 同一个信任级别）。
2. **子进程启动参数**（外部 CLI）：`mcpServersForSession()`（`internal/ai/acp_mcp_inject.go:25`）给内置服务补 `--session-id`；`BuiltinServer(agentID)` 的 args（`internal/mcpserver/builtin.go:97`）带上它，`Gateway` 回调时作为同一个头发出。**动手前先实测**主流 CLI 是否按 session 各自拉起 MCP 子进程（复用一个进程的话这个参数只对第一个会话对）；不对的 CLI 落第 3 条。
3. **唯一在跑**：以上都没有时，若该 `agent_id` 当前只有一个在跑的会话，就归给它；请求没带 `agent_id` 时退一步看整个主进程——也只有恰好一个在跑的会话时才算（`internal/confirm/attribution.go:53`）。多个在跑则放弃归属。
4. 归不到 → **409 拒绝，不猜**（`internal/confirm/middleware.go:59`）：不弹卡、不放行，直接回 409（`statusNotConfirmed`，`internal/confirm/middleware.go:19`），把原因文本 `ErrUnattributed`（「无法确定这次操作属于哪个会话，已取消；请重试」，`internal/confirm/broker.go:39`）交给模型，另打一条带原因的 warn 日志。**为什么是 fail closed 而不是全局兜底**：会话归因猜错就是一张确认卡弹进了别人的会话（`internal/confirm/attribution.go:21`），比不弹更糟；而 409 + 原因文本让模型知道「没确认成、可以重试」，既不会静默放行（那等于闸没了），也不会让它误以为自己没权限。凭证请求（`secret_request`）走同一条归因与拒绝口径（`internal/handler/secret_actions.go:90`）。

## 回答入口：`POST /api/cards/answer`

```
POST /api/cards/answer
{ "sessionId": "...", "cardId": "...", "answers": [ {"id":"q1","selected":["方案 A"]} ] }
```

- 鉴权：浏览器登录态（与 `/api/cards/act` 同）；校验会话属于当前项目（同 `ServeCardAct`）。
- 校验：按卡片 `name`（`ask` / `confirm`）跑对应校验器；`confirm` 必须恰好选一个选项。**凭证卡（`secret`）不接受这个入口**：它的声明故意是 `answerable: false`，这里回 400 并点名让它去 `POST /api/secrets/request/respond`（见「`secret`（凭证卡）」）。
- 结算：`cardreq.Settle`（waiter 卡）/ 直接写结算表（`inline` 提问卡没有占位等待者，要能对**历史里的提问卡**作答——找块、校验、插入结算行，然后按 `message` 通道发消息）。
  - 已结算 → 409；已过期/已取消 → 409（带状态）；卡片不存在 → 404。
- 成功后返回 `{ok: true, state: "settled"}`，并发 `card_update`。
- **删除的旧端点**：`/api/ai/permission/respond`、`/api/ai/elicitation/respond`、`/api/mcp/confirm`。`internal/api/openapi.yaml` 同步删旧加新：三个新卡片端点是 `/api/cards/act`（`:908`）、`/api/cards/pending`（`:948`）、`/api/cards/answer`（`:993`）；写稿时记的 `:1848`、`:3778`、`:3804` 是那三个被删端点当时的位置，删掉后行号已失效。

### `message` 通道：服务端组装用户消息

- 拿卡片数据（题目 + 选项）与答案拼一段用户消息（沿用今天 `submitAskView` 的文字格式；服务端用 i18n 生成，与前端旧文案同一份词条）。
- 走会话的普通发送入口（空闲开新一轮、忙则入队；`message` 通道的「忙时」语义明确：入队）。
- 这一串在服务端做，所有客户端（含 MCP/移动端）行为一致，不再依赖哪个浏览器点了按钮。

## 测试与验收

- **cardkit**：`ask` / `confirm` 的严格校验表驱动（缺 `question`、空 `options`、重复 id、未知键、`platform` 专属卡被围栏引用不认、未闭合围栏原文保留）；`AttrJSON` 存在性校验。
- **答案校验**：`ask`（单选/多选/自定义/跳过；缺题、多选单选混、未知选项 label、重复题 id 全部拒）；`confirm`（非选项 id 拒、多个选拒、空选拒）。
- **一次生效**：同一 `cardId` 并发两次 `Settle`，只有一个成功，另一个 409；等待者回调只调一次。
- **状态迁移**：过期（计时器）、回合取消、服务退出各自把状态写成 `expired`/`cancelled` 并唤醒等待者；`card_update` 事件每次都发。
- **历史回填**：答过的卡读历史带 `state`/`answers`；答案不写回块内容（断言库里的块原文没变，只有侧表有行）。
- **`message` 通道**：答完会话里多一条用户消息（空闲开新一轮；忙时入队），内容与旧 `submitAskView` 的文本逐字一致（拿旧测试的期望文本做黄金）。
- **确认卡**（用 `cmd/acp-mock` 的权限模式 + 一条走 `confirm.Guard` 的 MCP 调用）：卡出现在所属会话面板的弹层里、不在流里；允许/拒绝/过期/关掉重开；会话盾牌亮/灭；IM 只发提示不含回复命令。
- **归属**：三种来源各一条；归不到时 409 拒绝、不弹卡也**不写结算记录**（响应文本带原因，模型据此重试）；内置智能体走头、外部 CLI 走 `--session-id`（mock）。
- **通知**：`card_pending` / `card_resolved` 事件、浮条、系统通知、通知中心芯片、`pending_events` 的 `card_pending` 行按固定 7 天 TTL 过期（`pendingEventCardPendingTTL`，不看卡片的 `expires_at`，见上文「通知（按已定口径）」）。
- **迁移**：老消息里的 `AskUserQuestion` / `PermissionApproval` 假工具块启动时转成 `ask` / `confirm` 卡（见下）；转完再跑一遍幂等。
- **守卫**：`renderGolden` 里 question/permission 的黄金条目随家族删除；`archguard` 确认新包依赖方向；`openapi` 漂移测试。
- **E2E**：提问卡作答（内联、答完变只读、历史可回看）；确认卡（弹层、拒答、过期、不在当前会话时的浮条跳转）；分享页卡片只读兜底含结果。

## 数据转换（启动时一次性，按项目口径）

未发布功能直接改，不做读路径兼容；落盘旧数据只做启动时一次性转换（收口在 `internal/db` 的迁移清单）：

1. `chat_history.content` 里 `type:"tool_use", name:"AskUserQuestion"` → `type:"card", name:"ask", input:{questions:…}`（把旧 input 里的 questions 直接放进 `data.questions`；`id` 补 `q1..`；`state: settled`，答案不可知就空着；`text` 用兜底文案）。
2. 同上的 `name:"PermissionApproval"` → `type:"card", name:"confirm", input:{title:…, detail:…, options:…}`（`toolName`/`toolInput` 拼进 `detail`；`options` 映 `{id: optionId, label: name, kind}`；`state: settled`（有 output 的）/ `cancelled`（没有的））。
3. `card_decisions` 表 → `card_settlements`（`kind='action'`，字段照搬），旧表删。
4. `pending_events` 里带 `permission_pending` 的旧行清掉（引用的审批请求早随重启没了）。
5. `card_decisions` 或旧卡块引用：其它无。

迁移写在 `internal/db` 的 schema/数据迁移处，按惯例登记在清单里并配迁移测试（幂等）。

## 分期落地

**第 1 期：卡片地基**
- `cardkit`：`AttrJSON`、`Authored`/`Answerable`/`Channel`、内置 `ask`/`confirm` 声明与校验器、`FormatExample` 支持。
- 块字段 + `card_settlements` 表 + `internal/cardreq` 登记表 + `POST /api/cards/answer` + `card_update` 事件。
- 验收：新单测全绿；`card_decisions` 的行为（dismiss/complete/reopen）在新表上等价。

**第 2 期：提问卡并入**
- 内置 `ask` + `AskCard.vue` 模块；`commonRulesTemplate` 换提示词；`ConvertAskQuestionBlocks` / `internal/askquestion` / 前端提问链删除；`message` 通道服务端组装。
- 验收：模型写 `ask` 卡 → 内联卡片 → 答完发消息 → 刷新后只读带答案；旧标签不再出卡（原文保留）。

**第 3 期：需确认卡（ACP）**
- 内置 `confirm` + `ConfirmCard.vue` + `CardDialogOverlay.vue`（会话面板内弹层，不在流里）；ACP 权限、ACP elicitation 两个生产者的替换；`PermissionApproval` / `AskUserQuestion` 假工具块删除。
- 验收：ACP 权限卡在所属会话面板弹出、允许/拒答/取消/回合结束；elicitation 变 `dialog` 的 `ask` 卡、结清后在流里留一行记录（**只有带 `card` 块的卡走得到这一步**：模型写的 `ask` 卡与 elicitation 的 `ask` 卡；权限卡从头到尾没有块，结清只留 `card_settlements` 一行，见「三种呈现方式」）。

**第 4 期：MCP 确认 + 通知 + 归属**
- `confirm.Broker` 改用 `cardreq`；会话归属（头 / `--session-id` / 唯一在跑 / 归不到就 409）；`card_pending` 事件体系、会话盾牌、浮条、系统通知、通知中心、IM 提示；删 `mcp_tool_confirm` 前端链。
- 验收：见上「测试」的确认卡与通知条目。

**第 5 期：外围与清理**
- `push/common` 的提问与权限渲染改读卡块；`summarize/strip_markdown.go`、`handler/tts.go`、群聊的提问探测（`group_orchestrator.go` 的 `memberAskedQuestion`，原来探的是 `AskUserQuestion` 工具块）、`builtin_history.go` 的卡片重建、`sessionexport`/`session_share_payload` 的 interactive-tools 特例，全部改读 `card` 块或删除（细节见文末「对照后续提交」）。
- `model.SlimBlocks` 的 `isInteractiveToolName`（`internal/model/chat.go:462`）与 `ai/interface.go` 里 `final_blocks` 的注释：卡片不再是 `tool_use`，这个白名单删掉。
- 命名中性化（`Dangerous` → `NeedsConfirm`、规则表改名、文档）；启动迁移；`docs/spec` 同步（`README.md`、`core/chat-flow.md`、`core/ai-backend.md`、`features/hosted-apps.md`、`features/mcp.md`、`features/push-notifications.md`、`features/completion-popup.md`、`client/design-guide.md` 的盾牌条目）。

## 风险

| 风险 | 为什么危险 | 怎么防 |
|---|---|---|
| 外部 CLI 不按会话拉 MCP 子进程 | `--session-id` 传给后续会话是错的会话 → 确认卡弹在别的会话里 | 第 4 期先实测；只认「子进程启动时会话」或「唯一在跑」；拿不准就 409 拒绝，不猜 |
| 旧数据里的假工具块变 JSON 兜底 | 历史里的提问/权限卡变成一坨 JSON | 启动迁移转成 `ask`/`confirm` 卡（已列转换清单） |
| `message` 通道搬到服务端后文案漂移 | 模型读到的答案文字变了，历史对话「看着不一样」 | 黄金测试钉住旧 `submitAskView` 的文本逐字一致 |
| dialog 弹层被当成「关掉 = 拒绝」 | 用户关一下弹层就把操作取消了 | 关闭只收起（盾牌还在、可重开）；结束只有作答/过期/取消三条路；文档写清 |
| 模型写 `confirm` 卡片自问自答 | 绕过确认闸 | `authored: platform`：围栏里的 `confirm` 不认，原文保留 |
| 回合中途插卡与流式落库打架 | 块被写两次/丢失 | 没有往回合里插卡这回事：确认卡与凭证卡只在 `cardreq` 里登记、不进消息历史（弹层读 `GET /api/cards/pending`），不存在与流式落库抢同一份块的问题 |
| `card_pending` 改名漏一处 | 通知/盾牌一边亮一边不亮 | 改名清单列全（`ws/protocol.go`、`notifications.go`、`pending_events.go`、`chat_session.go`、`useGlobalEvents`、`useChatSession`、`notificationKinds`、i18n）；`permission_pending` 的旧待处理行启动清掉 |
| 确认卡无会话归属时静默失败 | 用户不知道 AI 在等他 → 2 分钟后被拒 | 归不到就 409 + 原因文本交给模型（`ErrUnattributed`），不静默放行、也不猜一个会话把卡弹到别人那儿；warn 日志记下为什么归不到 |
| 确认卡与凭证卡结清后在消息流里没有那一行记录 | 设计早期承诺「AI 问过什么、我怎么答的永远查得到」只对 `ask` 卡成立（见「三种呈现方式」） | 接受：这两张卡没有 `card` 块，状态只留 `card_settlements` 表；要回看只能查表 / 查共享快照里的卡片结果，本轮不做补写块 |

## 不做的事

- **不给应用清单加 `answerable` / `authored`**：本轮只有内置 `ask` / `confirm`；应用卡片仍只能做展示 + 动作（dismiss/complete）。将来要开放，是给 `cards[]` 加字段 + 复用同一套 `cardreq`，结构上已就位。
- **不让模型写 `confirm`**（`authored: platform`）；**不让 IM 作答**（IM 只有提示）。
- ~~**不把 `secret_request`（凭证弹窗）并进来**~~ **后续已并入**：凭证请求现在是 `cardreq` 里一张 `secret` 卡（`dialog` 呈现 + `waiter` 通道，2 分钟过期），只弹在所属会话的弹层里并走通知；值仍只经 `/api/secrets/request/respond` 直达凭证库，结清记录里不含值。细节见「`secret`（凭证卡）」。
- **不给确认卡 / 凭证卡补写消息历史里的记录**：它们没有 `card` 块，结清后消息流里没有那一行（见「三种呈现方式」与风险表）。
- **不迁移旧标签** `<clawbench-ask-question>`：按「老消息一律不管」，留在正文里当文字（连同旧 `askQuestion.ts` 镜像一起删）。
- **不改 `scheduled-task` 的生成方式**（继续走 `cb-card` + `ConvertCardBlocks`），它只是共用 `card` 块与状态字段（无状态）。
- 不做「确认卡转成普通对话消息让模型自己判断」——`waiter` 通道的答案只回给等待者。
- 不新增 `config.yaml` 字段（超时值沿用 `confirm.Timeout` 常量与 `elicitationAnswerTimeout`）。

## 本轮确认（v2）

1. **提问卡答完走 `message` 通道**：答案作为一条用户消息发出去（照今天的行为，答完立刻开新一轮）；`record` 通道与 `channel` 字段仍保留给将来的卡。
2. **提问卡留在消息流里内联（`inline`）**：不改到输入框位置；`dialog` 只给需确认卡与阻塞式提问（ACP elicitation）用。

## 对照后续提交的补齐（v3）

本稿写完后，12-20 又落了两笔相关提交：`3d2901882`（工具渲染三块收尾）与 `af637e4ba`（工具明细单一来源 + 卡片属性范围）。设计需要跟着改的地方：

1. **`model.SlimBlocks` 显式精简 + `isInteractiveToolName` 白名单**（`internal/model/chat.go:462`）：卡片搬走后不再有 `AskUserQuestion` / `PermissionApproval` 两个「交互工具」例外——`card` 块本来就不走精简（只有 `tool_use` 才精简），`input` 随块全量持久化与随 `final_blocks` 下发。清理项：删白名单、改 `ai/interface.go` 的 `final_blocks` 注释、改 `session_share_payload.go:611` 与 `sessionexport/export.go:265` 里「交互工具内联 input」的说明。迁移顺序必须先转块再上这套，避免旧数据在中间态丢失 `input`。
2. **新增属性校验入口 `cardkit.ValidateAttrValue` + `Min/Max`**（`internal/cardkit/cardkit.go`）：`AttrJSON` 加进去时要同时被 `validateAttrBounds`（只许 number 带 min/max，json 带 min/max 是声明错误）、`parseAttrValue`（返回值交回 `validateData`）与 `apphost.validateDemoValue`（共用同一个实现）覆盖到；不要再写第 3 份校验。
3. **`FormatExample` 已有「示例必须合法」的约束**（`exampleNumber` 只处理 number；有测试钉住每个声明的示例都能被 `Extract` 接受）：`AttrJSON` 的示例生成要落在这条约束里——`ask` / `confirm` 的示例由各自内置校验器产出，不能被自己的校验拒掉。
4. **卡片被拒现在会打日志**（`ConvertCardBlocks` 对每个 `Parsed=false` 打 `card block rejected; kept as text`，现在是 `internal/ai/block_helpers.go:152`）：新增 `authored: platform` 之后，模型写 `card: "confirm"` 会在每轮打一条 warn，读起来像故障。给 `cardkit` 补一个 `ReasonPlatformOnly` 之类的明确原因码，日志文案区分「模型不能写这张卡」与「模型写错了」。
5. **工具明细加载器 `useToolCallDetail`**（`web/src/composables/useToolCallDetail.ts`，新文件）：`ContentBlocks.vue:740` 的 `needsToolDetail` 仍按名字豁免这两个工具、`toolRenderItem` 用 `hasInput`+`askKey`、`resolvedToolData` 把明细叠到块上——卡片改为 `card` 块后这些名字分支全删（卡片不走这个加载器：它的 `input` 内联在块上）。同时确认 `dialog` 弹层的待确认卡长在正在流式的那条消息里：那条消息的块是实时块（流式帧 `tool_use` 精简，但 `card` 块不在精简范围），`input` 一定带全，不需要等加载器。
6. **前端渲染契约已统一成 `mount`/`mountOutput` + 族声明外壳元数据**（`3d2901882`）：`question` 家族的 DOM 状态机已在 `web/src/chatRenderers/question/state.ts`（796 行）、`permission` 的点击处理器在 `permission/action.ts`；`renderToolDetail.ts` 已瘦到 282 行只剩重导。删除清单按现状更新（见「删掉的前端专用件」）。内置 `ask` / `confirm` 走 `CardHost` 的卡片模块契约（`mount(el, ctx)` + `ctx.capabilities/host` + 新增的 `ctx.host.answer`），不复用 `ToolRenderHost` 的 `ToolRenderCtx`——所以 `askKey` / `hasInput` 这两个字段随删。
7. **历史回放（`internal/service/builtin_history.go`）**：今天的内置智能体历史是靠 `chat_tool_calls` 里的 `AskUserQuestion` 行 `cardAsText` 重建标签文本；卡片改为 `card` 块后，`assistantSegments` 要认 `card` 块——`ask` 卡按 `cb-card` 围栏原样回放（模型才知道自己问过），`confirm` 卡按一行文字回放（「等待确认：<title>，结果：已允许/已拒绝/已过期/已取消」），否则模型的历史里「问过一次」凭空消失、会重复问。
8. **外围读块的地方要一起补**：
   - `internal/sessionexport/export.go`：现在没有 `card` 分支，导出会把 `card` 块原样抄进去；改成把 `ask`/`confirm` 卡渲染成「问 + 答」文本（答案来自回填的 `answers`）。
   - `internal/service/session_share_payload.go`：以 `map[string]any` 装配 + 内联侧表（`chat_tool_calls` / `chat_thinking`），新增 `card_settlements` 的批量内联（把 `state` / `answers` 写进分享快照的卡块，读 `answers` 时按 `card_id` 批量查）。
   - `internal/handler/tts.go` 的 `common.AskQuestionSpoken` 与 `internal/push/common/askquestion.go`：现在解析 `tool_use` 块与文本标签，改为读 `card` 块（`ask` 的 `questions`、`confirm` 的 `title/detail`），不再需要任何标签解析。
   - `internal/summarize/strip_markdown.go`、`task.go` 的「终态是 `AskUserQuestion` 工具调用」假设：改为「终态是一张 `ask` 卡」（卡片在前、说明在后，取前面的文字作结论的既有规则不变）。
   - `internal/ai/acp_elicitation.go` 的 `pendingElicitations` 计数器与 `isStalled` 的豁免、`service/session_runtime.go:1408/1487` 的 `RespondPermission` / `RespondElicitation`、`ai/acp_pool.go` 的 `GetPendingApprovalSessionIDs`：全部改由 `cardreq` 的待答登记表回答（盾牌也要算上确认卡），`service.Respond*` 与两个旧端点删掉。
9. **卡片 ID 归属校验要按块查**：写稿时 `internal/service/card_decisions.go:153` 的 `cardIDMessageRE` 只认 `card-<msgID>-<idx>`、对不匹配的 id 直接放行（那个文件与正则已随本分支整份删掉）。现在这一层是 `internal/cardsettle/cardsettle.go:256` 的 `FindCardBlock`（`CardBelongsToSession` 就在 `:290`），按 id 去该会话的消息块里找；`/api/cards/answer` 对**块里的卡**走这一支，`cardreq` 里仍挂着的待答卡（确认卡 / 凭证卡 / 阻塞提问）不查块、认登记表，两支都不命中才 404（`internal/handler/cards.go:173-201`）。
10. **`card_settlements` 与 `card_decisions`：不做兼容，旧行一次性搬迁、死代码删掉**。
    - `/api/cards/decisions`（`internal/handler/cards.go:76`）**没有前端消费者**——`web/src/utils/cardDecisions.ts` 是个 15 行的空壳（`cache` 从不填充、也从不读取），唯一调用它的只有 `invalidateCardDecisions`；该端点只有 handler 测试在调。所以连同 openapi 条目与这个前端文件一起删，不保留响应形状。
    - 旧 `card_decisions` 表的行按既有口径做**启动时一次性转换**进 `card_settlements`（`kind='action'`，字段照搬），旧表删——这是数据搬迁，不是读路径兼容。
    - 给模型的回执（`TakeCardNotices` 读 `notified_at IS NULL` 的行）不是对外契约，格式跟着新表走即可。
    - 同理，`isInteractiveToolName` 白名单、`AskUserQuestion`/`PermissionApproval` 这些「交互工具」特例一个都不保留——未发布的能力直接改。

（未提交的工作区改动 `internal/appagents/*`、`internal/agentstore/store.go`、`internal/handler/apps_install.go`、`BrowserPanel.vue` 与本设计无关。）

## 实施记录

- 工作树：`../clawbench-wt-interaction-card`（分支 `feat/interaction-card`，基线 `af637e4ba`）；主工作区不动，主工作区的未提交改动与本实施无关。
- 方式：按「分期落地」一期一期做，每期做完跑完定向测试再进下一期。

| 期 | 内容 | 状态 |
|---|---|---|
| 1 | 卡片地基：`attr json` / `authored`·`answerable`·`channel` / 内置 `ask`·`confirm` 声明与校验器 / 块字段 / `card_settlements` 表与搬迁 / `cardreq` 登记表 / `POST /api/cards/answer` + `card_update` | 已完成：结算存储落在新包 `internal/cardsettle`（service 只留运行时的 import），旧 `card_decisions` 行于启动迁移搬入新表并删表；`/api/cards/decisions` 与前端的 `cardDecisions.ts` 已删 |
| 2 | 提问卡并入：`ask` 卡模块、提示词替换、`message` 通道、删旧标签链 | 已完成：内置 `ask` 卡（`AskCard.vue` + `builtinCards`），提示词换成 cb-card ask 教学（示例由 `cardkit.FormatExample` 生成），`POST /api/cards/answer` 结算后服务端组装用户消息走普通发送入口（`cardtext.AnswerMessage` + `service.EnqueueCardAnswerMessage`），历史响应由 `cardsettle.AnnotateCardStates` 回填 state/answers，`card_update` 事件驱动前端只读；`internal/askquestion`、`ConvertAskQuestionBlocks`、`utils/askQuestion.ts` 与文本标签渲染链已删（ACP elicitation 的 `AskUserQuestion` 工具块仍留到第 3 期替换） |
| 3 | 需确认卡（ACP）：`confirm` 卡模块、`dialog` 弹层、ACP 权限与 elicitation 替换 | 已完成：ACP 权限请求已改为 `confirm` 卡（`cardreq` 登记 + `waiter` 通道 + 群会话时间线映射 `ai.SetTimelineSessionResolver`；自动批准不发卡；agent 没给拒绝项时补一个拒绝出口）；`cardreq` 增加 `Detail`、`AddOpenHandler`、多事件处理器与单卡 `Cancel`；`service.RespondPermission`、`/api/ai/permission/respond`、WS `permission_respond`、`GetPendingApprovalSessionIDs` 与前端 `chatRenderers/permission` 家族、`PermissionApproval` 相关分支已删。**elicitation 收尾**：ACP 表单提问转成 `ask` 卡（`dialog` 呈现 + `waiter` 通道 + 30 分钟过期）登记进 `cardreq`，用 `card` 流事件把卡片块写进本轮消息（`internal/ai`→`ws`→前端 `ws_card` reducer），答案经 `/api/cards/answer` 结算后换算回 `{属性: 值}` 作为 RPC 结果；`/api/ai/elicitation/respond`（handler + service + openapi）、`web/src/chatRenderers/question` 家族、`web/src/utils/askQuestionState.ts`、`AskUserQuestion` 内联渲染与 `data-ask-key` 全部删除，`SlimBlocks` 的 `AskUserQuestion` 例外一并去掉 |
| 4 | MCP 确认 + 通知 + 归属 | 已完成：`confirm.Broker` 改用 `cardreq`（`confirm` 卡、`dialog` 呈现、`waiter` 通道、2 分钟过期），`confirm.Guard` 按 请求头 `X-ClawBench-Session-ID` > 该智能体唯一在跑的会话 > 主进程唯一在跑的会话 归到会话，归不到就 409 拒绝；网关发会话头（内置智能体走工具参数、外部 CLI 走 `ResolveMCPServersForSession` 的 `--session-id`）；`mcp_tool_confirm` 事件、`/api/mcp/confirm`、前端 `useMcpConfirm` / `McpToolConfirmDialog` 全删；新增 `GET /api/cards/pending` 与前端 `useCardPending` / `ConfirmCard.vue` / `CardDialogOverlay.vue`（会话面板内弹层，关闭不代答、留胶囊可重开）；通知改 `card_pending` / `card_resolved`（App.vue 浮条 + 系统通知 + 通知中心 + 会话盾牌 `cardreq.PendingSessionIDs` + 断线补发，结清时删对应 pending 行）；IM 推送只发提示（卡片标题 + 详情 + 「请到 ClawBench 应用里确认」），不带回复命令 |
| 5 | 外围清理与文档 | 已完成：命名中性化（`Dangerous` → `NeedsConfirm`、`/api/mcp/tools.needsConfirm`、`dangerousRules` → `confirmRules`、设置页徽标「需确认」）、`docs/spec` 与 `docs/user-guide` 同步、`internal/api/openapi.yaml` 增删、Android / 鸿蒙客户端的 `card_pending` 与 `card_title` 对齐。另有：启动迁移 `MigrateInteractiveToolCards` 把老消息里的 `AskUserQuestion` / `PermissionApproval` 假工具块转成 `ask` / `confirm` 卡片块；`sessionexport` 认 `card` 块（问+答 / 事项+结果）；分享快照内联卡片结果并把只读兜底文案换成结果；`SlimBlocks` 里那条交互工具白名单**整条删掉**了——现在只有 `tool_use` 走精简（`input`/`output` 交给 `chat_tool_calls`），`card` 块不精简、全量落库与下发（`internal/model/chat.go:501`）。`/api/ai/elicitation/respond` 已随 elicitation 改造删除（openapi 计数同步为 372 路径 / 470 操作） |
