# 聊天渲染模块设计（卡片 + 工具调用 + MCP 收束成一个体系）

日期：2026-12-19
状态：设计稿 v9（**四步已全部实现并构建通过**；v9 是卡片不再套平台外壳）。演进：v3 把卡片、工具调用、MCP 工具收进一个渲染模块体系；v4 把卡片内容换成 **JSON 围栏块**（参考同级项目 `deepseek-harness` 的 `action-card`）、定下「应用不能绑内置工具」（只写成 `canDeclare` 一条策略）、定下清单维持 `cards[]` + `toolRenderers[]` 两段；v5 把内置任务卡（`<scheduled-task>`）也换成同一个 JSON 块、成为内置 `card:scheduled-task`，并**撤回**「前端隐藏有效围栏」（见「前端不隐藏围栏」）；v6 定下历史消息一律不管——不做迁移、不留旧标签解析、不做任何向后兼容（见「老消息：一律不管」）；v7 补上交付面：托管应用的**功能文档**（`docs/spec` + `hosted-apps-dev/docs` + `AGENTS.md` + 清单字段表）要同步改/新增，**示例应用 `todo-app`** 要跟着改（含两个新模块，一个 inline 一个 expand，把两种呈现方式都演示到）；**v8 定下两件**：`inline` 没有收起状态（卡片宿主原来的折叠删掉了）、「工具调用默认展开」那一档暂不做（见文末「本轮定下的」第 8、9 条）。 **v9**：卡片（`card:*`）改由模块画整张卡，平台不再套标题条与外框（见「本轮定下的」第 10 条）。
关联：`web/src/components/chat/CardHost.vue`、`web/src/components/chat/ContentBlocks.vue`、`web/src/components/chat/ToolDetailDrawer.vue`、`web/src/utils/renderToolDetail.ts`、`web/src/utils/icons.ts`、`web/src/utils/toolNames.ts`、`web/src/utils/chatBlocks.ts`、`web/src/utils/cardSpecs.ts`、`web/src/utils/cardModule.ts`、`web/src/composables/useToolDetailDrawer.ts`、`internal/cardkit/cardkit.go`、`internal/ai/block_helpers.go`、`internal/apphost/manifest.go`、`internal/handler/apps_cards.go`、`docs/spec/features/hosted-apps.md`
参考：`../deepseek-harness` 的 `packages/interaction/action-cards/README.md`（Card rules）与 `src/fence.ts`（围栏扫描）。它的 `packages/client/ui-action-cards/README.md`（前端隐藏围栏）**不采用**，理由见「前端不隐藏围栏」。

## 一句话

**一份「渲染模块」契约，绑到三种内容上（卡片 / 工具调用 / MCP 工具），由声明里的呈现方式决定它怎么出现在消息流里：要么直接内联，要么先是一行胶囊、点开才展开。卡片的内容由模型写一个 JSON 围栏块给出。**

## 现在有三套，互不相通

| | 卡片块（`type === 'card'`） | 工具调用（`type === 'tool_use'`） | MCP 工具 |
|---|---|---|---|
| 谁声明 | 应用清单 `cards[]` | 没有声明，名字硬编码在 TS 里 | 无 |
| 怎么出内容 | 模型写 XML 标签 `<todo id="3" />` → `cardkit` 解析成卡片块（`block_helpers.go:207` `ConvertCardBlocks`） | 后端流事件直接给 | 同工具调用 |
| 渲染入口 | `CardHost.vue` 加载应用的 JS 模块 `mount(el, ctx)`（`cardModule.ts`） | `renderToolDetail.ts` 的 40 多个 `renderXxx` 函数返回 HTML 字符串，`v-html` 塞进 `ToolDetailDrawer.vue` | 没有 → `renderJsonFallback` 一坨 JSON（`renderToolDetail.ts:1670`） |
| 外形 | 标题条 + 正文，**内联**在消息里 | 一行**胶囊**，点了开**抽屉**（BottomSheet） | 同左 |
| 特例 | — | `AskUserQuestion` / `PermissionApproval` 走另一条：**内联卡片**（`ContentBlocks.vue:317` 的 `chat-inline-card` + `:841` 的 `isUnifiedCardTool`） | — |
| 图标 / 名字 / 摘要 | 卡片自己的 `icon` / `title` | `icons.ts:22`、`toolNames.ts:57`、`chatBlocks.ts:141`（后端另有一份 `tool_meta.go:66`） | 原样显示裸名 |

**三套里只有卡片是「可声明、可换模块」的**；工具调用换不了渲染，MCP 工具干脆没有渲染。而这三种东西在界面上是同一个位置上的同一种东西——一条模型干活的记录。所以收束的口径是：

> **一套绑定 → 一个渲染模块 → 两种呈现方式。** 工具调用由平台画外壳（图标、名字、摘要、状态、耗时），模块画正文；**卡片整张由模块自己画，平台不套壳**（v9）。

## 统一模型

### 三样东西都是一个「渲染模块」

模块的形态只有一种，就是卡片已经在用的那个（`cardModule.ts` 的 `MountableModule`）：

```ts
export interface RenderModule {
  /** 把正文画进 el，返回清理函数。宿主负责：外壳、状态、兜底。 */
  mount(el: HTMLElement, ctx: RenderCtx): void | (() => void)
}
```

**为什么把 `mount` 定为唯一入口**（而不是 v2 设想的「返回 HTML 字符串」）：卡片模块本来就是 `mount`，工具渲染链是 HTML 字符串 → `v-html`。两边都要活，就选已有的那一种：**内置工具的字符串渲染器用一个 5 行的适配器包成 `mount`**（`el.innerHTML = renderXxx(...)`，然后在 `el` 上挂委托点击），行为逐字节不变；外部模块直接写 `mount`，想做交互自己做，不用平台再发明一套 `onAction` 回调。

### 绑定（binding）：模块绑到什么东西上

三种绑定，写法和解析规则各不相同，但进同一个注册表、走同一条解析函数：

| 绑定写法 | 绑到什么 | 谁可以声明 |
|---|---|---|
| `card:<tag>` | 模型写的卡片（今天的 `cards[]`） | 应用（`cards[]`；`tag` 必须是这个应用自己声明的）；或内置表（今天只有 `card:scheduled-task`） |
| `tool:<server>/<tool>`、`tool:<server>/*` | 某个 MCP 服务下的工具 | 应用（`toolRenderers[]`；`server` 必须在这个应用的 `mcp[]` 里） |
| `tool:<内置工具名>` | 平台自带工具（`Bash`、`Edit`、`AskUserQuestion`…） | 只有内置渲染表 |

内置表能声明 `card:<tag>` 不是为 `scheduled-task` 开的后门，而是同一条规矩的两面：**谁能声明一条绑定，只看 `canDeclare(source, binding)` 那两条规则**（`card:` 的 tag 是不是他声明的；`tool:` 的 server 是不是他清单里的）。内置表不是应用、没有清单，但它的卡片规格（`scheduled-task`）就是它「声明的」，规则照样对得上。

### 谁可以声明：一条策略，不是结构限制

这一轮定下的是「**应用今天不能绑内置工具**（`tool:Bash`、`tool:Edit` …）」，但实现时不许把这件事做进语法或类型里：

- `tool:Bash` 是一条**合法**的绑定字符串，解析器、注册表、宿主都照常认它；优先级表里那行「内置表」也不是为内置独占的——只是今天只有内置表声明了内置工具的绑定。
- 拒绝发生在**声明期的一道检查**上：`canDeclare(source, binding) error`，清单校验（`manifest.go`）与注册表入口（`apphost/registry.go`）各调一次。今天它的规则是两条：`card:` 的 `tag ∈ 该应用的 cards[]`；`tool:` 的 `server ∈ 该应用的 mcp[]`。内置工具名不在任何应用的 `mcp[]` 里，所以被拒——**理由是这条规则，不是另写了一句 `if isBuiltinTool(name) return err`**。`source == "builtin"` 那一支认的是内置表自己的声明（内置工具的 `tool:` 绑定、内置卡片规格的 `card:` 绑定，见「内置任务卡：一起换」）。
- 将来要放开（让用户允许某个应用覆盖内置工具的渲染），改的只有这一个函数，加上一个用户开关字段；绑定语法、注册表、解析优先级、宿主组件一行都不用动。所以写法、类型、注册表 API 都不许为「今天用不了」收窄。

### 呈现方式（presentation）：由声明决定，不由模块决定

**这是这次要说的第二种东西**：同一个工具可以画成两种样子，选哪一种写在**声明里**（清单条目 / 内置表条目），模块本身不知道自己是哪种。

| 呈现方式 | 消息流里看到什么 | 正文在哪 | 今天的对应物 |
|---|---|---|---|
| `inline`（内联） | 整张卡 / 标题条 + 正文，直接跟在消息流里 | 那条下面，**总是摊开（没有收起状态）** | 卡片块（整张卡由模块画）、`AskUserQuestion` 卡、`PermissionApproval` 卡 |
| `expand`（胶囊 + 展开） | 只有一行胶囊（图标 + 名字 + 摘要 + 状态 + 耗时） | 点开后在抽屉（`ToolDetailDrawer`）里 | 今天所有普通工具调用 |

默认值按绑定类型给，写不写都能跑：`card:*` 默认 `inline`，`tool:*` 默认 `expand`。（`cards[]` 里想让它缩成胶囊也行：写 `"presentation": "expand"`。）

**`inline` 没有收起状态**（v8 定下）：卡片宿主原来的「默认展开 + 点一下收起」那套折叠去掉了——卡片与内联工具卡一样，总是摊开，条头不再有箭头、也不是按钮。折叠即卸载那套「几十张卡不点开就不加载模块」的好处随之没了，代价是几十张卡就是几十个模块同时挂着（所以模块别在顶层做重活，`hosted-apps.md` 的「性能」那节按这个写了）。

**卡片是例外：整张卡由模块画，平台不套壳**（v9 定下，改前卡片套了两层）。之前 `CardHost` 在模块外面还画了一层 `.tool-detail.chat-inline-card` 的标题条 + 边框，而卡片模块自己又画了边框和标题行 → 同一张卡画了两遍（截图里最明显的是内置 `scheduled-task` 卡：平台一条「定时任务」标题条 + 外框，里面 `TaskChatCard` 自己的 `.stask-header` + 边框）。现在 `CardHost` 只给一个裸挂载点（`card-host-mount`）+ 失败/加载的文字，不再有标题条、不再有外框；示例 `card.js` 与内置 `TaskChatCard.vue` 各自带自己的边框与标题行。

**平台和模块的分工**：

- **工具调用**：**平台画外壳**（图标、显示名、摘要、状态勾/叉/转圈、耗时、来源徽标、点击胶囊的交互），**模块只画正文**。同一种状态在三种内容上长得一模一样，不会因为某个模块没画勾就少一个状态。
- **卡片**：**模块画整张卡**（边框、底色、标题行、正文），平台只给挂载点。卡片模块本来就自带这些，再套一层就是两遍。

工具那条是为了不问「为什么这个工具的状态图标跟别的工具不一样」，也避免模块重新实现状态逻辑（工具调用背后没有卡片记录，状态属于那次调用本身）。模块抛错 / 没加载到 / 没导出 `mount`：工具的外壳还在、正文退回 JSON 兜底；卡片在挂载点里显示块里存的 `text`（`fallback` 的渲染结果）。

### 模块拿到的上下文

```ts
export interface RenderCtx {
  /** 谁带来的模块：'builtin' 或应用 id。 */
  source: string
  app: string
  appKind: 'hosted' | 'frontend' | ''
  binding: string               // 'card:scheduled-task' | 'tool:acme/deploy' | 'tool:Bash'
  /** 被渲染的东西，三种绑定统一成这一个形状。 */
  item: {
    kind: 'card' | 'tool'
    name: string                // 标签名，或工具的线上名（原样，不改大小写）
    title: string               // 平台已解析好的显示名
    summary: string             // 平台已解析好的摘要（见「覆盖顺序」）
    data: Record<string, unknown>  // 卡片 = 标签属性；工具 = 入参对象
    // 以下只有 tool 绑定有：
    output?: string
    status?: string             // '' | 'error' | 'interrupted'
    done?: boolean
    durationMs?: number
    toolCallId?: string
  }
  theme: 'dark' | 'light'
  locale: string
  uiScale: number
  /** 与卡片同一套：能力白名单按声明校验，没声明就抛。 */
  capabilities: CardCapabilities
  /** 与卡片同一套外壳桥：readCard / request / invoke / open / isVisible / onVisible /
   *  act / dataChanged / onDataChange / onTheme。见 CardHost.vue 的 buildContext。 */
  host: CardHostBridge
  /** 现有的卡片模块继续读得到 ctx.card（= {action, title, brief, details}），
   *  它是 item 的一个投影。新模块用 item。 */
  card?: CardModuleCompat
}
```

**数据变了怎么通知模块**：宿主**重挂**模块（先调清理函数再 `mount`），跟今天卡片在卡片清单 / 主题 / 语言变化时的做法一致（`CardHost.vue` 的 `watch` 段）。工具的 `output` 是懒取的（`useToolDetailDrawer` 的 `fetchToolCallDetail`），取回来那一刻宿主会重挂一次；模块不用订阅。**只在这一条块的数据真的变了才重挂**，不是每次渲染都挂。

## 清单怎么声明

两段，都进同一个注册表：

```jsonc
{
  "id": "acme-app",
  "mcp": [{ "name": "acme", "transport": "http", "url": "https://acme.internal/mcp" }],
  "cards": [
    { "tag": "scheduled-task", "title": "定时任务", "prompt": "…", "promptScope": "always",
      "entry": "card.js", "presentation": "inline" }
  ],
  "toolRenderers": [
    { "server": "acme", "tools": ["deploy"], "entry": "deploy-tool.js", "presentation": "expand" },
    { "server": "acme", "tools": ["status"], "entry": "status-tool.js", "presentation": "inline" }
  ]
}
```

- **`cards[]` 保持原样**，只多一个可选的 `presentation`（默认 `inline`）。已有的卡片规则（`tag` 唯一、`attributes` 白名单、`prompt`、`dataSource`、`readPath`、`demo`）一条不动。
- **`toolRenderers[]` 是新增的一段**：`server` 必填且必须在这个应用的 `mcp[]` 里；`tools` 留空或 `["*"]` 表示该服务器下所有工具；`entry` 相对应用目录，默认 `tool.js`；`presentation` 缺省 `expand`。
- **清单说「绑到谁、怎么呈现」，模块说「正文长什么样」**。模块里不再有匹配字段，不用因为改匹配条件去改 JS。
- 校验照现有那套（未知字段直接报错）：**同一个 server 下 `*` 和点名不能并存**、同一个 `(server, tool)` 不许两条声明同时命中、`entry` 不许绝对路径也不许 `..` 跳出应用目录——**最后这条是顺手补的**：现有卡片的 `entry` 没做越界检查（`install.go:219` 只校验压缩包条目名，没管清单字段），卡片的 `entry` 一起补上。

**定下：维持两段**（`cards[]` + `toolRenderers[]`），不并成一段 `renderers[]`。两段只是清单写法上分着，进的是同一个注册表、走同一条解析（都化成 `card:<tag>` / `tool:…` 的绑定）。合成一段要改所有已有应用，而且卡片那套 `tag` / `attributes` / `prompt` / `promptScope` 与工具那套 `server` / `tools` 没有交集，硬并会让一半字段变成「这条你填不了」。

## 卡片的内容：JSON 围栏块（v4 新增）

今天模型写的是一段平台自造语法的 XML 标签：`<todo id="3" />`（`cardkit.go:296–303` 的 `tagRE` / `attrRE`）。换成一个**带语言的围栏代码块，内容是恰好一个 JSON 对象**。形状参考同级项目 `deepseek-harness` 的 `action-card`（见文首「参考」）；围栏扫描规则逐条照它抄。

### 长这样

````markdown
```cb-card
{"card":"todo","data":{"id":3}}
```
````

| 字段 | 必填 | 是什么 |
|---|---|---|
| `card` | 是 | 卡片在清单里声明的 `tag`（也就是绑定里的 `card:<tag>`）。不认识 ⇒ 不变成卡片，围栏原文留下 |
| `data` | 否（缺省 `{}`） | 卡片数据，按清单的 `attributes` 逐项校验：必填、类型、**没声明的键拒绝**（沿用今天的严格，理由也沿用：`id` 写成 `taskId` 的模型 payload 只会画出一张空卡） |

**内置任务卡用的就是同一个块**，只是它的规格由平台给（不由应用清单给）：

````markdown
```cb-card
{"card":"scheduled-task","data":{"id":42}}
```
````

它今天那种 `<scheduled-task id="42" />` 标签**一起换掉**，见下面「内置任务卡：一起换」。

**刻意不照搬 dsh 的 `title` / `brief`**：dsh 的卡片是通用的、没有清单，标题和说明只能由模型给；我们的清单里已经有 `title` 和 `fallback` 模板（`renderFallback` 拿 `data` 填 `{{id}}`），再让模型写一份就成了两个来源，必然打架。`details` 叫 `data`，因为前端卡片模块拿到的一直是 `ctx.data`（`CardHost.vue` 的 `buildContext`）。

**围栏语言叫 `cb-card`**：与 `/cb-task` 的 `cb-` 前缀同一套；不用 `card`（太通用，聊天里任何一种卡片示例都可能撞），也不叫 `action-card`（会让人以为跟 dsh 互通，其实是两套字段）。

### 围栏怎么算（照 `deepseek-harness` 的 `fence.ts` 抄）

- **开启**：行首最多 3 个空格，可选跟一个列表项标记（`- `、`+ `、`* `、`1. `、`1) `），然后至少 3 个反引号或波浪号，后面是 info string；反引号围栏的 info string 里不许再有反引号。
- **语言匹配**：取 info string 第一个词的字母/数字/`_`/`-`，小写后等于 `cb-card`（大小写不敏感，跟 marked 分发围栏的方式一致）。
- **关闭**：同一字符、不短于开启的那串、缩进不超过（开启缩进 + 列表项标记宽）+ 3 个空格的一行、后面只许空白。**没关闭就一直算到文末**。
- **内容行**去掉开启处的缩进（列表项内还要减掉标记宽度）。
- **不算卡片围栏**：引用块（`>`）里的、缩进 4 个空格以上的（那是缩进代码块）、以及另一种围栏**里面**的围栏。
- 内容必须原样 `json.Unmarshal` 成一个对象：前后多出文字、是数组、是标量——都不算。

### 与 dsh 不一样的两条（写清为什么）

1. **dsh 一个回合只收第一个有效块**（它一个回合只显示一张卡）；**我们每个有效块都收**——ClawBench 的卡片是就地插在回答里的（`ConvertCardBlocks` 把文本按卡片切开），一条回复本来就可能有多张卡（`todo` + `todo-stats` 同现），今天就是这样。
2. **dsh 对 `details` 校验不过的块照样收**（显示成「不可用」，只剩 Not now）；**我们不收**——渲染模块是应用自己的代码，数据不全它只能画个空壳；而这个项目已经为「悄悄丢掉模型内容」付过一次代价（`cardkit.go:9–15` 的注释），所以校验不过 = 不转卡片、原文留在那里让人看得见。

### 校验不过怎么办（沿用今天那条规矩）

- `card` 没声明 / 内容不是一个对象 / `data` 里有没声明的键或类型不对 ⇒ **不转成卡片块**，围栏原样留在文本里给用户看（`block_helpers.go:236` 今天对不可解析标签就是这条）。
- 原因码沿用 `bad_attribute` / `missing_attribute`（`cardkit.go:290`）。
- 字段类型仍是 `string` / `number`（正整数），与今天一样；JSON 自带的布尔、对象、数组先不收——要加只是在 `AttrType` 枚举里加一个值，不牵动别处。

### 前端不隐藏围栏（**修正 v4**）

v4 抄 dsh 写过一条「有效且已声明的 `cb-card` 围栏在前端渲染成空」。**那是错的，撤回**。理由是两边的卡片落地方式不同：

- dsh 的卡片块**留在回答正文里**（它的 Session projection 只是读出来，不改写文本），所以浏览器必须把那个块藏掉，否则卡片下面还摊着一坨 JSON。
- 我们这边 `ConvertCardBlocks` 是**把围栏从文本里切走**、换成 `card` 块（`block_helpers.go:207`）。**已定稿的消息里根本不存在有效围栏**——它只可能在三种地方还在正文里：
  1. **流式期间**（回合还没结束，后端还没切）；
  2. **被取消的回合**：`postProcessBlocks(blocks, allowCards)` 的 `allowCards = result.CancelReason == ""`（`session_executor.go:2211`，注释写明「取消的回合产不出可用答案，它的标签不该变成用户能点的卡片」）；
  3. **子智能体的文本块**（`ParentToolCallID != ""`，`block_helpers.go:236` 明确跳过，免得模型的子任务产出卡片）。

这三种情况里藏掉围栏**都是静默丢内容**——流式期间会凭空空一块，取消的回合会少一段字，子智能体去说明卡片格式时自己的示例也消失。所以规则只有一句：**前端什么都不做，`cb-card` 就是个普通代码块**（流式期间显示成代码块，跟今天原始标签文本闪一下等价；定稿后被卡片替换）。

**连带删掉 v4 的那份共享语料**（`testdata/card_fence_corpus.json`）：没有前端判定镜像，就不需要成对语料；围栏扫描照旧用 Go 表驱动测试钉住（用例照 `fence.ts` 的抄）。

**行为变化写清**：被取消的回合里，任务卡今天会因为前端正则仍然把它画成卡；换格式后那一回合的围栏留在正文 → 显示为代码块。这是有意接受的变化，跟后端「取消的回合不出卡片」那条既有规则对齐。

### 历史数据与清单的连带

- **已落库的 `card` 块不受影响**：块形状不变（`{type:"card", id, name, input, text}`，`name` = `tag`、`input` = `data`、`text` = `fallback` 渲染结果）。旧消息里残留的标签（`<todo id="3" />`、`<scheduled-task id="42" />`）**不迁移、不反解析**，换格式后它们只是一段文字（见「老消息：一律不管」）。
- **不保留旧标签的解析分支**：这是未发布格式的一次直改（AGENTS.md 的规矩），两套解析并存等于两套校验、两套错误码。代价写清：已有应用清单里的 `prompt` 还写着旧标签 → 模型照着写 → 不再出卡片（原文可见，不是静默消失）。
- **连带要改的字符串（漏一个就静默失效）**：

| 地方 | 今天写的 | 改成 |
|---|---|---|
| `hosted-apps-dev/todo-app/manifest.json` 两张卡的 `prompt`（`:61`、`:76`） | `<todo id="todo-id" />` / `<todo-stats total="3" done="1" />` | JSON 围栏示例 |
| `internal/mcpserver/tools_task.go:245`（工具描述）与 `:283`（`RequiredReplyTag`） | `<scheduled-task id="…" />` | JSON 围栏示例 |
| `web/src/components/settings/AppDetailSetting.vue:176` | `&lt;{{ c.tag }} /&gt;` | 显示 JSON 围栏示例（`AppDetailSetting.test.ts:335` 跟着改） |
| `hosted-apps-dev/docs/` 与 `docs/spec/features/hosted-apps.md` 的卡片一节 | 标签写法 | JSON 写法 |
| `internal/ai/block_helpers.go:219` 的预筛 `strings.Contains(b.Text, "<")` | — | 预筛改成「含围栏起手且含 `cb-card`」，免得每块文本都去扫 |
| 应用的 `prompt` 字段 | 应用作者手写、含标签示例 | 平台仍不代写；但 `cardkit` 出一个 `FormatExample(spec)` 生成规范的 JSON 围栏示例，详情页与文档都用它，少一个人手写出错 |
| `hosted-apps-dev/docs/cards.md`（`:77`、`:175`） | `<todo id="编号" />` | JSON 围栏示例 |
| 前端任务卡那一条链 | `streamPerf.ts` 正则 + `contentBlocks.ts` 的键索引 + `ContentBlocks.vue:497` 分支 + `useChatRender.ts:368` | 全删/改写（清单见「内置任务卡：一起换」） |
| 后端任务卡规格 | 没有规格（前端硬编码） | 内置 `card:scheduled-task` 规格（`internal/cardkit` 的内置部分）+ `_renderers` 清单里一条 `source: "builtin"` |

- **清单 `demo.attributes` 跟着换成 JSON 值**：它代表「模型会写的那份 payload」，今天只能全写字符串（`CardDemo.Attributes map[string]string`，`manifest.go:274`），预览组件还得按 `type` 猜回数字（`CardDemoPreview.vue` 里那句「和聊天里一致：number 类型的属性在 ctx.data 里是数字」）。换成 JSON 后 `id` 直接写 `3`。**字段名不改**（`attributes` 仍是它），只是值放开成 JSON 值——少一次迁移。

### 内置任务卡：一起换

v4 留作待定的那一条定了：**`<scheduled-task id="42" />` 换成同一个 JSON 块，成为内置的 `card:scheduled-task` 卡片。**

今天它的样子（三处各干一段）：模型写标签（`internal/mcpserver/tools_task.go:245` 的提示词、`:283` 的 `RequiredReplyTag`）；块**不转卡片块**，一直留在文本里；前端用一条自己的正则（`web/src/utils/streamPerf.ts:40` 的 `SCHEDULED_TASK_RE`）从文本里抠出任务 id、批量取数据、用 `TaskChatCard.vue` 画（`ContentBlocks.vue:497` 那条 `block.type === 'text' && hasScheduledTasks(bi)` 分支）。也就是说它是**第四套**——既不走卡片清单，也不走 `cardkit`。

**换成同一格式之后：**

| 它是什么 | 归到哪 |
|---|---|
| 规格（tag / 属性 / 标题 / 图标 / 数据来源） | **内置卡片规格**，不进任何应用清单，也不进 `cardkit` 的「已装应用」那份表 —— `canDeclare` 里只有 `builtin` 能声明 `card:scheduled-task` |
| 绑定 | `card:scheduled-task` |
| 呈现方式 | **inline**（跟今天一样是内嵌卡片） |
| 渲染 | `TaskChatCard.vue` 原样不动，包成一个内置渲染模块（见下「内置渲染模块」表里新的一行） |
| 数据 | 卡片数据只有 `{id}`；详情由平台按 id 取 —— 复用已有的 `dataSource: "task"` 语义（`cardkit.Spec.DataSource`，`apps_cards.go:50` 的 `card.read` 已经会读 `scheduled-task`）。内置规格不走应用的 `capability` 校验 |
| 提示词 | `tools_task.go:245` 与 `:283` 改成 JSON 围栏示例；`/cb-task` 那条命令的说明照同一份格式写 |

**删掉的东西**（换格式后它们只是第二套解析）：`streamPerf.ts` 的 `SCHEDULED_TASK_RE` / `extractScheduledTaskIds` / `stripScheduledTaskTags`；`contentBlocks.ts` 的 `buildTaskKeyIndex` / `hasScheduledTasks` / `scheduledTaskKeys`；`ContentBlocks.vue` 的 `block.type === 'text' && hasScheduledTasks(bi)` 分支与内容里 `hasScheduledTasks` 那处「这个文本块是不是任务卡」的判定（`:1214`，它要改成问注册表：这条文本里没有卡片块，问题自然消失）；`useChatRender.ts` 的 `extractScheduledTasks`（`:368`）改写成**扫 `card` 块**收任务 id 再批量取。 `fetchBatchTaskData` 保留——数据还是那批数据，只是触发点从「文本里的标签」变成「卡片块的 id」。

**保留的东西**：`internal/summarize/strip_markdown.go` 里那个剥 `<scheduled-task>` 的正则**不删**。它不是解析分支，是摘要侧的过滤：不做迁移（见下节）之后，老消息里那个标签会长期留在正文里，摘要不能把它当正文送给 AI 总结。

### 老消息：一律不管，不做任何兼容（v6 定下）

**不迁移，也不留旧解析分支。** `chat_history` 里已经落库的老消息里 `<scheduled-task id="42" />` 与 `<todo id="3" />` 都保持原样，换格式后：

- 后端不再把它们转成卡片块（`cardkit` 只认 `cb-card` 围栏）；
- 前端也不认它们（任务卡那条正则链已删，`<todo>` 那种残留标签本来就不被解析）；
- 渲染时它们走 markdown → 消毒层：未知标签被剥掉，只剩周围的文字。**这是有意接受的代价**——模型那句「任务已创建」的文字还在，卡片图没有了，要看详情去任务页点。

依据是 AGENTS.md 那条：未发布的功能直接改，不做向后兼容。也不新增任何 `internal/db` 迁移、不碰 `dataMigrations` 清单。

## 解析与优先级

工具名在线上有三种形态（`internal/ai/acp_mcp_probe_integration_test.go:744–754`）：

- `mcp__<server>__<tool>` —— claude / hermes / opencode 等；
- `<tool> (<server> MCP Server)` —— Qoder；
- 裸工具名 —— 有些后端。

一个 `parseToolName(name)` 把两种带服务器的写法都解析成 `{server, tool}`，大小写不敏感。然后：

| 块 | 试的顺序 | 都没有 |
|---|---|---|
| `card` 块，`name` = 卡片 tag | 应用声明的 `card:<tag>` → 内置的 `card:scheduled-task` | 卡片兜底文本（今天的 `fallbackText`） |
| `tool_use`，能解析出 `(server, tool)` | ① 应用 `tool:<server>/<tool>` ② 应用 `tool:<server>/*` | 默认渲染（胶囊 → 抽屉里的 JSON） |
| `tool_use`，裸名 | ① 内置表 `tool:<name>` ② 应用 `tool:<裸工具名>`（只认点名的，**不按 server 通配**） | 默认渲染 |
| `tool_use`，内置工具名（无服务器） | 内置表 `tool:<name>` | 默认渲染 |

三条不串台的规矩：

1. **解析出服务器之后，内置表不参与**。否则一个 MCP 服务暴露一个叫 `Bash` 的工具（`mcp__acme__Bash`）会被内置 Bash 的终端渲染抢走。
2. **裸名不按 server 通配套规则**：服务器未知，拿「acme 的所有工具」的规则去套裸名 `deploy` 是乱猜。
3. 查表用 `Map` / `Object.hasOwn`，不用普通对象——名字来自 agent，`constructor` / `__proto__` 会命中原型（`toolNames.ts:100–108` 就是踩过这个坑）。

## 内置渲染模块（把今天的 40 多个渲染函数搬进同一个体系）

**目录**：`web/src/chatRenderers/<家族id>/index.ts`，一个**工具家族**一个目录（`Edit` / `MultiEdit` 共用一份）。**发现**用 `import.meta.glob('@/chatRenderers/*/index.ts', { eager: true })`——建目录即被发现，删功能就是删目录（与 `dockPluginRuntime.ts:148`、`settingsFieldMap.ts:1128` 同一条规矩）。`eager: true` 是必须的：渲染是同步调用。

每个目录导出一个声明：`{ bindings: ['tool:Edit', 'tool:MultiEdit'], presentation: 'expand', icon, category, title, summary, mount }`。`mount` 默认由适配器从现有字符串渲染器包出来。

| 目录 | 收进去的渲染函数 | 呈现方式 | 顺带收进去的图标 / 名字 / 摘要 |
|---|---|---|---|
| `fileEdit` | `renderEditDiff`、`filePathHeader`、`renderNotebookEdit` | expand | Edit / Write / MultiEdit / NotebookEdit |
| `bash` | `renderBashTerminal` + `renderTerminalOutput` | expand | Bash / PowerShell / Git |
| `fileRead` | `renderReadPreview` / `renderWritePreview` / `renderLSView` | expand | Read / Write / LS |
| `fileSearch` | `renderGrepSearch` / `renderGlobPattern` | expand | Grep / Glob |
| `web` | `renderWebSearch` / `renderWebFetch` | expand | WebSearch / WebFetch |
| `agent` | `renderAgentCall` / `renderWaitCall` / `renderSendMessage` / `renderTeamTool` / `renderComputerUse` / `renderCodexAgentActivity` | expand | Agent / Task / wait / SendMessage / TeamCreate / TeamDelete / ComputerUse |
| `task` | `renderTaskTool` | expand | TaskCreate / Update / List / Get / Stop / Output |
| `plan` | `renderModeSwitch` / `renderWorktreeSwitch` | expand | Enter/ExitPlanMode、Enter/LeaveWorktree |
| `skill` | `renderSkillCall` / `renderSkillManage` / `renderSaveMemory` / `renderDeepThink` / `renderLSP` / `renderImageGen` | expand | Skill / SkillManage / save_memory / DeepThink / LSP / ImageGen |
| `question` | `renderAskUserQuestion`（+ 提问卡交互） | **inline** | AskUserQuestion |
| `permission` | `renderPermissionApproval` | **inline** | PermissionApproval |
| `misc` | `renderMonitor` / `renderTodoWrite` / `renderTodoRead` / `renderStructuredOutput` / `renderChatReply` | expand | Monitor / TodoWrite / TodoRead / StructuredOutput / WeChatReply / WeComReply |
| `image` | `renderViewImage` + `renderViewImageOutput` | expand | ViewImage |
| `scheduledTask`（**内置卡片**，不是工具） | 不重写：`TaskChatCard.vue` 原样，`mount` 用 Vue 的 `render(h(TaskChatCard, …), el)` 把它挂进正文挂载点（现有组件 → `mount` 的适配，跟「字符串渲染器 → `mount`」同一种包法） | **inline** | `card:scheduled-task`：icon `clock`、title/兜底文案取自运行中已有的 i18n 键（`chat.contentBlocks.scheduledTaskCreated`），数据按 `dataSource: "task"` 批量取 |

**不搬的**（它们不是某个工具的事）：`highlightCode` / `escapeHtml` / `diff.ts` / `annotateToolHtml` / `verifyFilePaths` / `fileOpenButtonHtml` / `copyWithFlash`，以及提问卡那 300 行 DOM 状态机（`renderToolDetail.ts:2226–2994`）——状态机归渲染层公用，提问卡模块调它。状态机靠 `data-ask-key` 等属性从 `v-html` 里找元素，所以**那些属性名要写进模块的契约注释并用测试钉住，渲染出来的 HTML 一个属性都不许变**。

`ContentBlocks.vue` 里按名字判断的三个函数（`isAskQuestion` `:771`、`isPermissionApproval` `:783`、`isUnifiedCardTool` `:841`）改成问注册表：`presentationOf(binding) === 'inline'`。`isAskQuestion` 有别的用途（`:1154` / `:1199` / `:1213` 把多张提问卡并成一张、`chatBlocks.ts:147` 的摘要），保留，但改成查解析结果，不再是独立的名字比对。

**图标**：必须是项目图标白名单（`icons.ts` 里已 import 的 lucide 组件）或现有的少量名字（卡片的 `clock`）；认不出落回 `FALLBACK_TOOL_ICON`。不新增手绘 SVG。

## 覆盖顺序：两个容易写反的坑

1. **摘要有后端先写的一份**：`block.summary` 由 Go 侧 `ExtractSummary` 算好存库/进流，而前端 `toolCallSummary` 第一句就是 `if (block.summary) return block.summary`（`chatBlocks.ts:143`）。**顺序订正为：声明的 `summary()` → `block.summary` → 内置摘要链。**
2. **显示名同理**：`toolDisplayName` 第一句是 `if (displayName) return displayName`（`icons.ts:146`）。**顺序订正为：声明的 `title()` → `block.display_name` → 内置名字表 → 裸名。**

## 宿主与运行时链路

**一个宿主组件**：把 `CardHost.vue` 改成通用的 `RenderHost.vue`（名字可保留 `CardHost` 以减少改动，但它不再只认卡片）：

- 拿到 `block` → 算 `binding`（卡片块 → `card:<tag>`；工具块 → `resolveToolBinding(name)`）→ 查注册表 → 得到 `{ presentation, module, source }`。
- `inline`：**总是摊开**（没有收起状态，没有折叠按钮；卡片宿主原来的 open/toggle/箭头已删）。**卡片（`card:*`）在这里就是一个裸挂载点**——不套平台标题条、不套外框（v9）；内联工具仍是「平台标题条 + 模块正文」。
- `expand`：一行胶囊；点击 → 打开 `ToolDetailDrawer`，抽屉体就是模块的挂载点。抽屉头（图标、名字、摘要、耗时、状态）仍由 `ToolDetailDrawer.vue` 的 `#header` 画，不改。
- 模块加载走 `loadAppModule(url)`（`cardModule.ts`，URL 为缓存键、失败不缓存），内置模块已经在包里，同步拿到。
- 数据/主题/语言/清单 `epoch` 变化 → 重挂。卸载必须调清理函数，且清理函数抛错不许破坏聊天（`CardHost.vue` 的 `unmountModule` 已经是这个写法）。
- **卡片块的 `readOnly`（分享页）**：沿用今天的做法——没有会话可记、没有接口可读，直接显示兜底文本，不挂模块（`CardHost.vue:4`）。工具块的分享页照旧走 `getShareToolCall`。

**一次渲染的失败路径**：找不到模块 → 兜底；模块 `mount` 抛错 → 清空挂载点、显兜底、`appLog.w` 一行（含 binding 与错误）——**静默失败不行**。兜底 HTML 不缓存，模块修好刷新即好。

**清单接口**：把 `GET /api/apps/_cards` 换成统一的 `GET /api/apps/_renderers`，一次返回两段并成一份清单：

```json
{ "renderers": [
  { "binding": "card:scheduled-task", "app": "todo-app", "presentation": "inline",
    "entry": "card.js", "title": "定时任务", "icon": "clock", "fallback": "…",
    "attributes": [], "dataSource": "task", "readPath": null, "idField": "id",
    "capabilities": ["card.read"], "demo": {}, "version": "1723…" },
  { "binding": "tool:acme/deploy", "app": "acme-app", "presentation": "expand",
    "entry": "deploy-tool.js", "version": "1723…" }
] }
```

后端是唯一生成点：`cardkit.All()`（卡片）与 应用清单的 `toolRenderers[]` 合成这一份。前端 `utils/cardSpecs.ts` 改名 `utils/renderers.ts`，一次加载 + 缓存 + `generation` 计数防旧响应覆盖（`cardSpecs.ts:36–60` 已有这个写法），并暴露 `invalidateRenderers()`，装在装上/卸掉应用之后调。`_cards` 这个路径只有 `cardSpecs.ts` 一个调用者，**直接换掉，不留别名**。

## 后端要改什么

| 改什么 | 在哪 | 注意 |
|---|---|---|
| 清单 `toolRenderers[]` + `presentation` | `internal/apphost/manifest.go` | `server ∈ mcp[]`；`*` 与点名不并存；`entry` 越界拒绝（卡片的 `entry` 一并补校验）；未知字段直接报错 |
| 声明期检查 `canDeclare(source, binding)` | `internal/apphost/manifest.go` + `registry.go` | 只有这一个函数说「谁能绑什么」；今天拒应用绑内置工具，将来放开只改它（见「谁可以声明」） |
| 卡片围栏解析 | `internal/cardkit/cardkit.go` | `Extract` 换成围栏扫描 + JSON 校验；`tagRE` / `attrRE` / `validateAttrs` 删掉；规则照「卡片的内容」那节；多一个 `FormatExample(spec)` 生成规范示例；内置规格（`scheduled-task`）与「已装应用」那份表分开存，别让 `ResetForTest` / `Registry.Reload` 把内置的冲掉 |
| 任务工具提示词 | `internal/mcpserver/tools_task.go:245`、`:283` | 改成 JSON 围栏示例；`RequiredReplyTag` 换成围栏块字符串 |
| **不做**：历史消息迁移 | — | 不新增 `internal/db` 迁移、不碰 `dataMigrations`（见「老消息：一律不管」） |
| `ConvertCardBlocks` 的预筛 | `internal/ai/block_helpers.go:219` | `strings.Contains(b.Text, "<")` → 含围栏起手且含 `cb-card`（否则每块文本都要过一遍扫描） |
| 清单 `demo.attributes` 的类型 | `internal/apphost/manifest.go:274`（`map[string]string`） | 放开成 JSON 值，按该属性声明的类型校验；前端 `CardDemoPreview.vue` 不再按 type 猜回数字 |
| 统一清单 | `internal/cardkit` + `internal/apphost/registry.go` + `internal/handler/apps_renderers.go`（从 `apps_cards.go` 改） | 卡片与工具渲染合并成一个 `[]Spec`，条目带 `binding` |
| 路由 `/api/apps/_renderers` | `internal/handler/apps_capability.go:153` 那张表 | **同步 `internal/api/openapi.yaml`**；`openapi_drift_test.go` 校验路径与鉴权；`capabilities_docs_test.go:204` 提到 `_cards` 的断言跟着改 |
| 应用详情页 | `internal/handler/apps_detail.go` | 详情要多返回工具渲染那几条，供界面展示 |
| 不做的事 | — | 不加 `config.yaml` 字段、不碰配置快照、`ExtractSummary` 一行不动、后端不渲染任何东西 |

## 界面要改什么

1. **应用中心的应用详情页**：在「聊天卡片」旁边再加一节「工具渲染」，每条显示 `server / 工具名 + 呈现方式 + 开关`；卡片的每张也显示它的呈现方式（内联 / 胶囊）。这与现有 `demo` 只读预览、MCP、技能、智能体那几节并列。卡片那一项今天显示的是标签写法（`AppDetailSetting.vue:176` 的 `&lt;{{ c.tag }} /&gt;`），改成 `cardkit.FormatExample(spec)` 生成的 JSON 围栏示例——作者照抄就不会写错格式。
2. **来源可见**：内联块和胶囊上给一个来源标记（跟 `MCPSetting.vue:64` 的「来自应用 X」徽标同一种视觉），展开区顶部一行「此渲染由应用 X 提供」。内置的是平台自带的，不加徽标。
3. **一键关掉**：每条渲染一个开关，关掉 = 不参与解析、退回兜底。开关是**纯界面偏好**，存本地配置（`localConfig`，跟 `compactToolCalls` 同一个地方，`useSettingsConfig.ts:603`），**不进 `config.yaml`**。关掉的那条在详情页仍在（能再打开）。
4. **MCP 设置页**那一行只加一个只读徽标（这个服务下的工具已有渲染），**不在那一页改渲染**——渲染属于应用，不属于服务。
5. **设置里不新增分类。**

## 托管应用文档与示例应用（v7 新增）

功能不只是代码：**托管应用的作者看的是 `hosted-apps-dev/docs/`，AI 和读代码的人看的是 `docs/spec/features/hosted-apps.md`**。这两处今天全写着 `<todo id="…" />` 这种标签写法，换格式后不改就是教人写错。这一节把「要改哪些文档、示例应用怎么改」定下来。

### 文档：要加的与要改的

**新增一份** `hosted-apps-dev/docs/tool-renderers.md`（《给 MCP 工具自定义渲染》，与 `cards.md` 并列）。它回答的是「我应用自带的 MCP 工具，在聊天里怎么长成我想要的样子」，章节照 `cards.md` 的骨架：

1. **清单**：`"toolRenderers": [{ "server", "tools", "entry", "presentation" }]`（给一个两三条的完整例子）。
2. **两种呈现方式**：`expand`（一行胶囊，点开在抽屉里看正文，缺省）/ `inline`（标题条 + 正文直接跟在消息里，**没有收起状态**）。**写清「平台画外壳，模块只画正文」**：图标、名字、摘要、状态、耗时、来源徽标都是平台的。
3. **模块**：和卡片同一个 `mount(el, ctx)`；`ctx.item` 的形状（`kind` / `name` / `title` / `summary` / `data` / `output` / `status` / `done` / `durationMs` / `toolCallId`），外加 `ctx.capabilities` / `ctx.host` 与卡片同一套。
4. **谁可以声明**：`server` 必须在你自己的 `mcp[]` 里；`tools` 留空/`["*"]` = 该服务下所有工具；同一个 server 下 `*` 与点名不能并存；**你改不了内置工具（`Bash` 那种）的渲染**——今天这条规则由平台检查，将来放开只改平台那一处。
5. **失败怎么办**：模块没导出 `mount`、加载失败、挂载抛错 → 正文退回平台兜底（JSON），外壳和来源徽标还在；来源行会指明是谁的渲染。
6. **调试**：`/api/apps/_renderers` 里看有没有你那条（带 `binding` 与 `presentation`）；改了模块文件不用改版本号，清单变化时前端会重新加载。

**`hosted-apps-dev/docs/cards.md` 要改的**（这是被改最多的一份，现在 211 行里卡片写法无处不在）：

| 位置 | 改成 |
|---|---|
| 第 3 行开头的「模型在回答里写一个标签」 | 「模型在回答里写一个 **`cb-card` 围栏块**」 |
| 一、清单的例子（`:33`、`:41`、`:77`、`:175`） | 里头的 `<my-card title="…" />` / `<todo id="编号" />` 全换成 JSON 围栏示例 |
| `attributes` 那句「标签允许带的属性」 | 「`data` 允许带的字段」；补一句 **`data` 是 JSON 值**（数字就是数字，不像以前全靠字符串） |
| 新增一条字段 | `presentation`（`inline` 默认 / `expand`） |
| `demo` 那段（`:62`） | `demo.attributes` 的值也成 JSON 值（`{ "id": 1 }`），不再全写字符串 |
| 新增一节「换一种存在方式：胶囊」 | 卡片也能写成 `"presentation": "expand"`，变成一行胶囊、点开才看正文 |
| 七、最小骨架那个清单（`:168–176`） | 同上换格式 |
| 八、调试的 `/api/apps/_cards`（`:209`） | `/api/apps/_renderers`，「模型有没有输出标签」→「模型有没有输出 `cb-card` 块」 |

**`hosted-apps-dev/docs/manifest.md` 的字段表**：今天连 `cards` 都没有——只在 `hidden` 那行顺带提了一句（`:27`）。作者照这份表写清单，**永远发现不了卡片和工具渲染这两个字段**。这次把 `cards` 与 `toolRenderers` 两行一起补上（都写「列表，见对应文档」），顺带补一句 `demo.attributes` 是 JSON 值。

**`hosted-apps-dev/docs/README.md`**：文档目录（`:44`）在「给聊天加一张卡片」后面插一条「给 MCP 工具自定义渲染」，**后面的序号顺延**（welcome 8、faq 9）；「完整示例」那段 `todo-app` 的描述加上「工具渲染」。

**`hosted-apps-dev/AGENTS.md`**：不新开编号节——**把工具渲染写进第七节「卡片」**，因为对写应用的人来说它是同一件事（同页模块、同样的规矩）。加两行要点（`toolRenderers` 字段、两种呈现方式、`server` 只能是你自己的）+ 一句指路到 `docs/tool-renderers.md`。这样第五节的「见第七节」与第七节标题都不动，**不用给整份文档重新编号**。`docs/AGENTS.md`（概览）若提到卡片这也补一句。

**`hosted-apps-dev/docs/faq.md`**：加一条「我的 MCP 工具在聊天里还是一坨 JSON」——要 `toolRenderers` + 一个 `mount` 模块，并指回 `cards.md` / `tool-renderers.md`。

**`docs/spec/features/hosted-apps.md`**（内部规格，677 行）：

| 位置 | 改成 |
|---|---|
| `:76` 两形态共用字段那行 | 加 `toolRenderers` |
| `:78` 「校验是严格的」那句 | 加 `toolRenderers` 的校验（`server ∈ mcp[]`、`*` 与点名不并存、`entry` 越界拒绝） |
| `:102` 的 `/api/apps/_cards` | `/api/apps/_renderers`，并写清它是**卡片与工具渲染清单的唯一入口** |
| `:235–285` 卡片一节 | 改写成 JSON 围栏块（含 `cb-card` 这个语言名与围栏规则的前四条）、`presentation`、`cards[]` 字段表里的 `demo.attributes` 取值 |
| 新增一节「工具渲染（`toolRenderers`）」 | 清单、绑定（`tool:<server>/<tool>`、`tool:<server>/*`）、`canDeclare` 那条策略、两种呈现方式、来源徽标、开关 |
| `:332–333` 生命周期第 2–3 步 | 「模型输出 `cb-card` 围栏块」→「`cardkit` 扫围栏 → `ConvertCardBlocks` 切块」 |
| `:336–339` 信任与失败 | 补「外部模块只能绑声明过的卡片标签与自己的 MCP 工具」 |
| `:239` 「`todo-app` 是这套声明机制唯一的活样本」 | 加一句：它同时也是**工具渲染**的活样本 |
| `docs/spec/README.md:30` | 托管应用那一行的摘要里补 `toolRenderers` / `_renderers` |

**不新增任何能力**：渲染模块用的是卡片那同一套 `capabilities` / `host` 桥，所以 **`manifest.md`、`AGENTS.md`、`faq.md`、`hosted-apps.md` 四份文档里的能力表一行都不用动**（它们由 `internal/apphost/capabilities_docs_test.go` 对着 `capabilities.go` 逐行核）。这条是白拿的好处，写在这里是为了提醒实现时**不要**顺手加个 `render.read` 之类的能力——那会让五份文档的能力表一起红。

**唯一要改的守卫测试**：`capabilities_docs_test.go` 的 `TestTokenRouteParagraphDoesNotClaimCards`（`:200–215`）钉着「`/api/apps/_self` 那一段不许把 `_cards` 写进去」。路由改名后**这条断言按新名字 `_renderers` 改**（测试名、注释、`apps_paths_test.go:41` 的那条一起改）——它是「这份端点清单是封闭的」的守卫，改名不是删它的理由。

### 示例应用 `todo-app` 怎么改

它是这套机制的**活样本**（`hosted-apps.md:239` 就这么写），换格式与新增工具渲染都要它先跑通。改法逐文件：

| 文件 | 改什么 |
|---|---|
| `manifest.json` `cards[0].prompt`（`:61`） | `<todo id="todo-id" />` → 围栏示例（可带 `{{id}}` 之类说明用文字讲，别写进 JSON 里） |
| `manifest.json` `cards[1].prompt`（`:76`） | `<todo-stats total="3" done="1" />` → 围栏示例 |
| `manifest.json` `cards[1].attributes`（`:68–70`） | `total` / `done` 从 `type: "string"` 改成 `"number"`——`data` 现在是 JSON 值，还声明成 string 会被校验拒掉 |
| `manifest.json` 两张卡的 `demo.attributes`（`:52`、`:73`） | `{ "id": "1" }` → `{ "id": 1 }`；`{ "total": "8", "done": "5" }` → `{ "total": 8, "done": 5 }` |
| `manifest.json` 新增 `toolRenderers` | 两条，把两种呈现方式都演到：`{ "server": "todo", "tools": ["list_todos"], "entry": "tool-list.js", "presentation": "inline" }`（列清单直接摊在消息里）与 `{ "server": "todo", "tools": ["create_todo"], "entry": "tool-create.js", "presentation": "expand" }`（一行胶囊，点开看新建结果） |
| 新文件 `tool-list.js`、`tool-create.js` | 各自的 `mount(el, ctx)`，画 `ctx.item.input` / `ctx.item.output`（`list_todos` 的输出是 `{todos:[…]}`，正好画成一个列表；`create_todo` 画新建出来那条）。**它们就是 `docs/tool-renderers.md` 里两份示例的出处**，文档与样例抄同一份代码，别各写一份 |
| `mcp/main.go` `readCardPrompt`（`:419`） | **函数不用改**——它把清单里的 `prompt` 原样返回，改的是清单那段字符串 |
| `mcp/main.go` `listTodos` 里的 `card_prompt`（`:580`） | 手拼的 `<todo-stats total=… done=… />` 改成 `fmt.Sprintf` 拼一个围栏块（JSON 用 `json.Marshal` 生成，别手拼字符串——数字/转义都要对） |
| `mcp/main.go` `:704` 的 `keyDescription` 与 `:580` 那句说明 | 「把卡片标签原样输出」→「把卡片块原样输出」 |
| `skills/todo-tasks/SKILL.md:13` | `<todo id="…" />` → 围栏块 |
| `manifest.json:37` 管家提示词 | 「把那段标签原样输出」→「把那段卡片块原样输出」（措辞，不是格式） |
| `README.md` | 表格里「聊天卡片」那行换成围栏写法；**加一行「工具渲染」**（`list_todos` 内联摊开、`create_todo` 胶囊）——这张表是别人挑样例时照着看的目录 |

**最容易漏的一条**：`hosted-apps-dev/examples_test.go` 的 `TestTodoAppBuildsFromTrackedFiles` 是**按 `git ls-files` 的结果**把目录拷出去再编译的。新加的两个模块文件如果没 `git add`，拷贝里就没有它们——`go build` 照样过，但装上样例之后那两条渲染点是空的。**改完要确认新文件已进 git**。

**样例里那两处写着「前端靠这个标签渲染卡片」的注释与说明**（`mcp/main.go:704`、`skills/…/SKILL.md`）也要一起改口径，否则读样例的人学到的还是旧写法。

## 安全边界

一条主线：**模块在页面内执行、无沙箱**——与卡片是同一个信任决定（`cardModule.ts` 的注释已写明：模块是用户装的，模型给的数据仍然只当数据）。这里有两条**收束后必须成立**的限制：

1. **外部模块只能绑自己的东西**：`card:<tag>` 的标签必须在这个应用的 `cards[]` 里；`tool:<server>/…` 的 `server` 必须在这个应用的 `mcp[]` 里。所以它改不了平台自带工具的渲染，也改不了别的应用的卡片。
2. **模块能力仍按 `capabilities` 白名单**：`ctx.capabilities` 与 `ctx.host.request/invoke` 沿用卡片那一套逐条校验（后端在能力入口再判一次，前端这份只是提前报错）。

三道防线：来源可见（徽标 + 来源行）、能关掉（本地开关）、错误可退回且留痕（`appLog.w`）+ 失败不缓存。

## 落地顺序

四步，每一步能单独审，前一步验收不过不进下一步。

**第一步：抽契约 + 搬内置渲染（行为零变化）**

- 建 `utils/renderModule.ts`（契约 + 解析 + 注册表）、`web/src/chatRenderers/*`（13 个工具家族目录 + `scheduledTask` 一个内置卡片目录，共 14 个）。
- `renderToolDetail.ts` 只留公共工具函数与「查表 → 调模块 → 兜底」这段；`CardHost.vue` 改成宿主。
- `ContentBlocks.vue` 的三个按名字判断改成查注册表。
- 验收：**`renderToolDetail.test.ts` 的 488 个用例一个字不改、全绿**；再补一份搬家前后的 HTML 字节比对。

**第二步：卡片内容换 JSON 围栏块 + 内置任务卡（历史消息不管）**

- `cardkit` 的 `Extract` 换成围栏扫描 + JSON 校验；删 `tagRE` / `attrRE` / `validateAttrs`；`FormatExample(spec)`；内置 `card:scheduled-task` 规格。
- 连带字符串那张表的每一行（todo-app 两张卡的 prompt、`tools_task.go`、应用详情页示例、文档、示例工程文档）+ `demo.attributes` 放成 JSON 值。
- 前端：删任务卡正则那一条链（`streamPerf.ts` / `contentBlocks.ts` / `ContentBlocks.vue:497` / `useChatRender.ts:368`），改由 `card` 块 → `card:scheduled-task` 渲染；**markdown 渲染器不做任何 `cb-card` 特殊处理**（它就是代码块，见「前端不隐藏围栏」）。
- **不加迁移**（见「老消息：一律不管」）。
- **文档**：`hosted-apps-dev/docs/cards.md` 全篇换格式、`docs/spec/features/hosted-apps.md` 卡片一节、`manifest.md` 补 `cards` 字段行、`AppDetailSetting.vue` 的示例改由 `FormatExample(spec)` 给。
- 验收：todo-app 的两张卡与任务卡照旧画出来、`todo` 的 `demo` 预览照旧；把 `card` 写错 / `data` 少字段 → 不出卡片、原文可见；围栏写在引用块里 → 不出卡片；**老消息里那两种旧标签不再变成卡片（只剩周围文字）——这条要有测试钉住，别有人「顺手兼容一下」**。

**第三步：清单 + 接口 + 宿主合并**

- `toolRenderers[]`、`presentation`、`canDeclare` 检查；`/api/apps/_renderers`（替换 `_cards`）+ openapi + 文档；`utils/renderers.ts` 替换 `cardSpecs.ts`。
- 卡片块与工具块都由 `RenderHost` 决定 `inline` / `expand`；`expand` 的模块挂进 `ToolDetailDrawer` 的抽屉体。
- **文档**：新增 `hosted-apps-dev/docs/tool-renderers.md`、`docs/README.md` 目录顺延、`AGENTS.md` 第七节加要点、`faq.md` 加一条、规格新增「工具渲染」一节与 `_renderers`、能力面一段、`docs/spec/README.md` 摘要；`capabilities_docs_test.go` 的 `_cards` 断言改 `_renderers`。
- 验收：把一条内置渲染的 `presentation` 临时改成另一种，界面确实换样式；应用声明的那条生效；文档里那三处 `cb-card` / `_renderers` 与代码一致（`capabilities_docs_test.go` 绿）。

**第四步：应用声明的工具渲染 + 来源 + 开关 + 示例应用**

- 应用详情页那一节、来源徽标、本地开关。
- **示例应用 `todo-app`**：清单换格式 + 两条 `toolRenderers` + 两个新模块 `tool-list.js` / `tool-create.js`（**记得 `git add`**）、MCP 的 `card_prompt` 拼围栏、技能与 README 口径。
- 验收：`hosted-apps-dev/` 的 `todo-app` 装上即生效——`list_todos` 内联摊开、`create_todo` 是胶囊；卸掉应用即消失、关掉开关即兜底；`examples_test.go` 从 git 跟踪文件能编过；文档里两份模块示例就是样例里那两个文件。

## 测试

- **搬家黄金比对**：每个内置工具给固定输入/输出，`formatToolInput` / `formatToolOutput` 的产物在搬家前后必须**字节相同**；`renderToolDetail.test.ts` 的 488 个用例一字不改。
- **卡片围栏扫描**（Go 表驱动，用例照 `fence.ts` 抄）：普通围栏、列表项里的围栏、波浪号围栏、info string 带别的东西（`cb-card x`）、大小写、未关闭跑到文末、引用块里的不算、缩进 4 空格的不算、围栏套围栏不算、内容前后多出文字不算、内容不是对象不算、`card` 没声明不算、`data` 多键/少键/类型不对不算。
- **旧标签一律不认（两个都要）**：`<todo id="3" />` 与 `<scheduled-task id="42" />` 都不再变成卡片——`cardkit` 一个测试、前端一个测试各钉住，避免有人「顺手兼容一下」。
- **前端不处理 `cb-card`**：一个测试钉住 markdown 渲染里 `cb-card` 走普通代码块路径（没有「藏掉」的分支）——防有人照 dsh 抄回隐藏逻辑，导致取消的回合 / 子智能体文本里丢内容。
- **清单 `demo.attributes`**：JSON 值的类型校验（声明 `number` 写了字符串被拒）。
- **呈现方式**：同一个绑定换 `presentation` 就换外形（`inline` → 标题条 + 正文；`expand` → 胶囊 + 抽屉）；缺省值按绑定类型给对。
- **名字解析**：三种形态 + 大小写 + `constructor` / `__proto__` 坏名字，各自命中/不命中都有期望。
- **优先级**：`mcp__acme__Bash` 不许命中内置 Bash；裸名 `deploy` 不许被 server 通配规则套中；卡片标签 `card:` 与工具 `tool:` 互不干扰。
- **覆盖顺序**：声明的 `summary()` 压过 `block.summary`；`title()` 压过 `block.display_name`。各一个测试。
- **共享外壳**：`inline` 与 `expand` 两种呈现下，状态/耗时/来源徽标都由平台画，模块没实现也都在（用「模块只返回一个空 div」的夹具断言外壳齐全）；`inline` 没有折叠按钮、点条头不改变正文。
- **错误兜底**：`mount` 抛错 → 兜底且不留半截 DOM；清理函数抛错不破坏聊天；模块加载失败不缓存、下次还试。
- **清单校验**：`server` 不在 `mcp[]` 里被拒；`entry` 跳出应用目录被拒；`*` 与点名并存被拒；同 `(server, tool)` 两条被拒。
- **内置工具绑定**：应用声明 `tool:Bash` 被拒，且断言的是「`canDeclare` 拒的」——不是「解析器不认 `tool:Bash`」；将来放开只改那一处规则。
- **接口**：`/api/apps/_renderers` 的响应形状（卡片 + 工具两条都在、都带 `binding`）；`_cards` 路径确实不再存在（`apps_paths_test.go` 那条断言改向）。
- **契约守卫**：现在那张「`TOOL_ICONS` 每个工具都要有名字」的 parity 测试改成扫描 `web/src/chatRenderers/*`——新加一个内置工具只写渲染不写图标/名字，测试要红。
- **设置页 / 详情页**：开关往返（关 → 存 → 再开还在）、关掉后解析跳过它。
- **文档与样例的守卫**（这几条不做就只是纸面承诺）：`capabilities_docs_test.go` 三张能力表照旧绿（没新增能力）、`_renderers` 那段按新名字改完还绿；扫 `hosted-apps-dev/**/manifest.json` 与 `docs/` 目的地不许再出现 `<\w+ id=` 之类的旧标签示例（一条正则）；`examples_test.go` 从 git 跟踪文件能编过（新模块文件必须已 `git add`）；`hosted-apps-dev/docs/README.md` 目录里的每一项都存在（新文档不是空壳）。

## 风险

| 风险 | 为什么危险 | 怎么防 |
|---|---|---|
| 搬家改动了 HTML 的一两个属性 | 交互靠 `data-*` 从 `v-html` 里找元素，差一个属性**点了没反应、不报错** | 黄金比对 + 488 个用例一字不改 |
| 摘要 / 显示名的覆盖顺序写反 | 声明写了完全不生效，看着像功能没做 | 两个专门测试 |
| 模块只拿到正文，却想画状态 | 模块发现自己拿不到「勾/叉」就自己造一个 → 三种内容长得不一样 | 外壳归平台写进契约；夹具测试 |
| 几十张卡同时挂着模块 | `inline` 没有收起状态，几十张历史卡片就是几十个模块一起挂着 → 卡顿、内存涨 | 模块侧写清「别在顶层做重活、状态别记在顶层」（`cards.md` / `AGENTS.md` / `hosted-apps.md` 的性能一节）；模块在 `onBeforeUnmount` / 切语言 / 换主题时重挂，清理函数必须释放监听 |
| 抽屉是懒取 output 的 | 模块挂载时 `output` 还是 undefined，模块报错 | 宿主在数据回来后重挂；契约里写清 `output` 可能晚到 |
| 应用覆盖内置工具 / 别人的卡片 | 用户以为看到的平台自带样式其实来自应用 | 绑定校验（`server ∈ mcp[]`、`tag ∈ cards[]`）+ 来源徽标 |
| 换了格式但某个生产方的 prompt 忘了改 | 模型照旧写 `<todo id="3" />` → 不出卡片，看着像功能坏了，而且**不报错** | 连带字符串那张表逐项改；示例应用当活样本；加一条测试扫 `hosted-apps-dev/**/manifest.json` 里不许再出现 `<\w+ id=` 的旧标签示例 |
| 模型把围栏写在引用块/缩进代码块里 | 不认——**有意如此**（那些位置是「在展示代码」，不是「在发卡片」） | 语料里有这两个用例，说明写在契约注释里 |
| 前端隐藏判定与后端校验不一致 | 后端不认、前端却藏了 → 用户什么也看不到（静默丢内容） | **不做前端隐藏**（见「前端不隐藏围栏」）+ 一个测试钉住没有隐藏分支 |
| 老消息里的旧标签变成一段残文 | 用户翻旧对话时卡片图不见了 | 有意接受（见「老消息：一律不管」）；没有迁移就没有「迁移把正文改坏」这类风险 |
| 取消的回合里任务卡变代码块 | 今天是前端正则画的，换格式后围栏留在正文 | 有意的行为变化，跟后端「取消的回合不出卡片」一致；写进文档「行为变化」那段 |
| `eager: true` glob 把 40 个渲染函数拉进主包 | 启动体积变大 | 它们本来就在主包里（同一个文件），搬家前后不变；有构建产物对比 |
| 文档还在教旧写法 | 作者照抄 `cards.md` 写出旧标签 → 模型写旧标签 → 不出卡片，没人报错 | 「托管应用文档」那张表逐项改；扫旧标签的正则测试；样例 README 当第二份对照 |
| 样例的新模块没进 git | `examples_test.go` 按 `git ls-files` 拷目录，缺文件时 `go build` 照样过、装上后渲染点是空的 | 交付说明里点名；样例装上后手动验一次两种呈现方式 |
| 顺手加了一个「渲染能力位」 | 五份文档的能力表由 `capabilities_docs_test.go` 逐行核，加了就一起红，且模型侧白名单概念被稀释 | 文档里写明「渲染走卡片同一套 `capabilities` / `host`，不新增能力」；测试照着红 |

## 不做的事

- 不做声明式字段映射（已砍）：渲染只写在模块里。
- **不做任何历史迁移 / 向后兼容**：不新增 `internal/db` 数据迁移，不保留旧标签的解析分支，不把老消息里的 `<scheduled-task>` / `<todo>` 转成卡片块（见「老消息：一律不管」）。
- 不把 `TaskChatCard.vue` 那张平台内置的任务卡**并进「应用声明的卡片」那一层**——它仍然编译在平台里，不依赖应用装没装（`hosted-apps.md:239`）。**但它的内容格式与绑定随这次一起换成 `cb-card` 围栏 + `card:scheduled-task`**（见「内置任务卡：一起换」）——格式统一，归属不变。
- 不动应用的欢迎页模块（`AppWelcomeHost.vue`）：同一个加载器、同一份契约形状，但不在聊天内容里。
- 不按智能体 / 不按项目分渲染（应用全局装，渲染跟着应用走）。
- 不做渲染模块的市场分发（应用市场以后可以带上它）。
- 不重写 `renderToolDetail.ts` 的公共工具函数与提问卡状态机。
- 不改文件变更抽屉的判定（`chatStreamUtils.ts:436`）。

## 本轮定下的（v8）

1. 应用**不能**绑内置工具（`tool:Bash` …），但不把这条写进语法/类型：它只是一道声明期检查 `canDeclare`（见「谁可以声明」），将来要放开只改那一个函数。
2. 清单维持 `cards[]` + `toolRenderers[]` **两段**，不并成一段。
3. 卡片内容换成 JSON 围栏块，语言 `cb-card`，形状 `{"card":"…","data":{…}}`；围栏规则照 `deepseek-harness` 的 `action-card` 抄。
4. **内置任务卡一起换**成本格式，成为内置 `card:scheduled-task`（平台给规格，不属于任何应用；`TaskChatCard.vue` 原样保留）。前端那一条正则链删掉。
5. **前端不隐藏 `cb-card` 围栏**（撤回 v4 的隐藏规则），因此也不再有前后端共享的围栏语料；判定只在 Go 一侧。
6. **历史消息一概不管**：不迁移、不留旧标签解析、不做任何向后兼容（见「老消息：一律不管」）。老消息里的 `<scheduled-task>` / `<todo>` 保持原文，渲染时未知标签被剥掉只剩周围文字——有意接受。
7. **托管应用的功能文档要跟着改，示例应用 `todo-app` 要跟着改**（v7，见「托管应用文档与示例应用」）：新增 `hosted-apps-dev/docs/tool-renderers.md`、`cards.md` / `manifest.md` / `README.md` / `AGENTS.md` / `faq.md` 与 `docs/spec/features/hosted-apps.md` 逐处改；样例里换围栏写法 + 加两条 `toolRenderers` 与两个新模块（一个 inline、一个 expand）。**不新增任何能力**，所以四份文档的能力表一行不动。
8. **`inline` 没有收起状态**（v8，已实现）：卡片宿主原来的「默认展开 + 点一下收起」删掉了——卡片与内联工具卡一样，标题条 + 正文总是摊开，条头没有箭头、也不是按钮。代价是几十张卡就是几十个模块同时挂着，文档里的「性能」那节已改成这个口径。
9. **「工具调用默认展开」这一档暂不做**（v8，用户定的）：原本设想的是——某条工具调用声明成「默认展开」时正文直接摊在消息里，且**不参与「收起工具调用」的分组**，会把连续的工具调用组切成两段（`web/src/utils/toolCallGroups.ts` 的 `buildToolCallGroups` 按连续块扫描，只要那条不满足 `isTool` 就自然断开）。这套逻辑没写代码，只有这个口述；要做时的落点就是这一段。
10. **卡片不套平台外壳**（v9，已实现）：`card:*` 的 `inline` 就是「模块画整张卡，平台只给挂载点 + 失败兜底文本」。`CardHost` 的 `.tool-detail.chat-inline-card` 标题条与外框、`ContentBlocks.vue` 里给 `.card-host` 的那些 accent/边框规则一律删掉；示例 `card.js` 的 `.todo-card` / `.todo-stats` 与内置 `TaskChatCard.vue` 自己带边框与标题行。**工具调用的内联卡（`tool:*`）不变**——平台标题条仍在，因为那条标题条本身就是「这一次工具调用」的行身份（名字 / 来源徽标 / 状态）。

**还留着的小选择**（都不影响结构，实现时按注释里的理由取默认值即可）：围栏语言用 `cb-card`（备选 `clawbench-card`，改就是这一个常量 + 文档）。
