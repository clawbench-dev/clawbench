# 应用智能体的空状态页（设计）

日期：2026-12-12
状态：方案（待实现）
关联：`internal/apphost/manifest.go`（清单）、`internal/appagents`（智能体摘要）、`internal/handler/apps*.go`（应用接口）、`web/src/components/chat/ChatMessageList.vue`（空状态）、`web/src/components/chat/CardHost.vue`（卡片模块宿主）、`docs/spec/features/hosted-apps.md`

## 一句话

应用可以在清单里给**自己的每一个智能体**指定一个欢迎模块；进入这个智能体的新会话时，平台把聊天首屏的空状态交给它画，画不出来就退回平台默认的那张卡。

## 先对齐叫法

| 说法 | 在这套系统里指什么 |
|---|---|
| **空状态** | 会话里一条消息都没有时，聊天区中间那块内容。现在固定是「头像 + 专长 + 后端 + 模型 + 说点什么」。 |
| **欢迎模块** | 应用目录里的一个 `.js` 文件，导出 `mount(root, ctx)`。平台在空状态区域挂载它。 |
| **模块** | 和聊天卡片同一种东西：不是 iframe，不是 HTML 页面，是一段在平台页面里运行的 JS。 |
| **应用智能体** | 应用清单 `agents[]` 里声明、安装时写成平台真智能体的那些。 |

## 决策清单

| # | 决策 | 理由 |
|---|---|---|
| 1 | 欢迎模块是**每个智能体**的字段，不是应用级的 | 一个应用可以有多个智能体（比如「文案」和「审稿」），它们的开场白和快捷问题本来就不同。共用时两个智能体写同一个文件名即可。 |
| 2 | 解析按 `(应用 id, 智能体 key)` 精确匹配 | 按应用取第一个会把 A 专家的欢迎页显示给 B 专家。 |
| 3 | 只做模块，不做「清单里写标题/描述/建议问题」的结构化版本 | 两套欢迎机制并存，平台要维护两条渲染路径；而且结构化字段做不了「读我最近三条待办」这类内容。 |
| 4 | 模块契约与聊天卡片一致：`export function mount(root, ctx)`，返回卸载函数 | 加载、缓存、主题/语言重挂、能力桥都已经有一套；应用作者也只需要学一种写法。 |
| 5 | 平台只提供外壳，模块填内容区 | 外壳负责宽度、最大高度、溢出滚动、居中；模块不能改聊天区布局，避免一个应用把整块面板撑坏。 |
| 6 | 模块加载失败 / 没有 `mount` / 运行抛错 / 8 秒没挂上 → 退回平台默认欢迎卡 | 首屏不能白着。降级目标是「现有那张卡」，不是一句错误文字。 |
| 7 | 点击建议问题只**填进聊天框**，不直接发送 | 复用现有的 `injectChatInput` 通道；用户可以改、不会在错误会话里误发，语义也和应用页面的 `chat.inject` 一致。 |
| 8 | 群聊、已有消息的会话、只读分享页都不加载 | 群聊的空状态要解释 host / free 两种路由，不能被某个成员的应用覆盖；分享页没有会话可发。 |
| 9 | 入口信息不落库，每次从清单拼进 `/api/apps` 的智能体摘要 | 它是展示配置，重装才变。落库会多一条同步路径，还要处理「清单删了字段但库里有」的旧值。 |
| 10 | 安装时校验模块文件存在 | 缺文件直接装不上。静默退回默认卡会让作者以为生效了。 |
| 11 | 模块按「可信插件」对待，和卡片同一套信任模型 | 它和主界面同页运行，本来就能读页面、调接口；平台给的是正规入口，不是新的权限边界。 |
| 12 | 模块里如果有输入框，**禁止自动聚焦** | 预览 HTML 抢焦点已经踩过一次；空状态是首屏，抢焦点会让用户以为聊天框坏了。 |

## 清单怎么写

```json
"agents": [
  {
    "id": "butler",
    "name": "待办管家",
    "description": "帮你加、查、完成待办",
    "prompt": "……",
    "welcome": "welcome.js"
  },
  {
    "id": "reviewer",
    "name": "复盘助手",
    "description": "每周回顾完成情况",
    "prompt": "……",
    "welcome": "welcome-review.js"
  }
]
```

- `welcome` 是相对应用目录的路径，必须落在应用目录内，必须是存在的文件。
- 不写 `welcome` 的智能体继续用平台默认卡。
- 两个智能体可以指向同一个文件，模块用 `ctx.agent.key` 区分。
- 一个应用最多 20 个智能体，所以最多 20 个欢迎模块；平台不做额外限制。

## 模块契约

```js
export function mount(root, ctx) {
  // root 是平台给的容器，模块只往这里面放节点
  // 返回卸载函数：平台在发第一条消息、切会话、切智能体时调用
  return function unmount() {}
}
```

`ctx` 在卡片上下文的基础上改两处：

| 字段 | 说明 |
|---|---|
| `app` / `kind` | 声明它的应用，`hosted` 或 `frontend` |
| `agent` | `{ id, key, name, description }`：当前这个智能体。`key` 就是清单里的 `id`，`id` 是平台 id（`app.<app>.<key>`） |
| `theme` / `locale` / `uiScale` | 当前主题、语言、界面缩放；变化时平台会重新挂载 |
| `capabilities` | 应用声明的平台能力，和卡片同一套 |
| `host.request(method, path, body?)` | 走平台代理请求应用自己的后端 |
| `host.invoke(capability, payload?)` | 调平台能力（纯前端应用） |
| `host.injectChat(text, files?)` | 把文字（和可选附件路径）填进聊天输入框，用户确认后发送 |
| `host.open({ app, tab?, id? })` | 切到左栏的应用页或某个页签 |
| `host.onTheme(fn)` / `host.onDataChange(fn)` / `host.isVisible()` / `host.onVisible(fn)` | 和卡片一致 |

不提供 `readCard` / `act`：欢迎页没有卡片记录，也没有「用户对这张卡做了什么」需要回执。

## 挂载与降级

**什么时候挂**

- 单聊；
- `messages.length === 0`；
- 当前智能体有 `sourceApp` 和 `sourceKey`；
- 该应用已安装，且清单里这个智能体声明了 `welcome`；
- 不是只读分享页。

**什么时候卸**

- 发出第一条消息；
- 切会话；
- 切换智能体；
- 应用被卸载 / 清单被改（`/api/apps` 重新拉取后解析不到入口）；
- 组件销毁。

**失败怎么办**

| 情况 | 结果 |
|---|---|
| 文件 404 / 动态 import 失败 | 退回默认卡 |
| 模块没有 `mount` | 退回默认卡 |
| `mount` 抛错 | 清掉容器里可能残留的节点，退回默认卡 |
| 8 秒还没挂上 | 退回默认卡（首屏不能一直空着） |
| 模块挂上后自己异步失败 | 模块自己画错误态；平台不管 |

主题、语言、界面缩放变化，以及应用升级换了模块版本，都会重新挂载。重新挂载期间
**旧内容留在屏幕上**，等新模块就绪再替换——不能每拖一格缩放就闪一次默认卡。

## 布局

空状态区域是「剩余高度 + 内容居中」。模块内容可能比一屏高，所以外壳用：

```
外层：overflow-y: auto; display: flex; flex-direction: column;
内层：margin: auto;            /* 内容矮时居中，内容高时从顶部开始且能滚动 */
宽度：min(100%, 560dp)
```

不能直接用 `justify-content: center`：内容超高时 flex 居中会把顶部裁掉，而且滚不到。

## 改哪些地方

**后端**

1. `internal/apphost/manifest.go`
   - `AppAgent` 加 `Welcome string`（`json:"welcome,omitempty"`）。
   - `validateAgentAssets`：路径必须在应用内（复用 `safeAppRelPath`）。
   - `ValidateFiles`：文件必须存在、是普通文件、不超过 256KB。
2. `internal/appagents/appagents.go`
   - `Summary` 加 `Welcome string`（`json:"welcome,omitempty"`）。**不落库**，只在输出时填。
3. `internal/handler/apps.go` / `apps_detail.go` / `apps_cap_exec.go`
   - 把 `appagents.Summaries(appID)` 换成「摘要 + 清单里的 welcome」的合成结果。三处返回智能体摘要的地方都要改，漏一处就会出现「列表里有、详情页没有」。

**前端**

4. `web/src/composables/useHostApps.ts`
   - `AppInfo.agents[]` 加 `welcome?: string`（两处类型定义）。
5. `web/src/utils/appWelcome.ts`（新）
   - `resolveAgentWelcome(agent, apps)`：按 `sourceApp` + `sourceKey` 精确找到入口，返回 `{ appId, entry, agentKey } | null`。
6. `web/src/components/chat/AppWelcomeHost.vue`（新）
   - 负责加载模块、挂载、卸载、超时、失败降级；布局外壳在这里。
   - 复用 `loadCardModule`（缓存、失败不缓存）。
7. `web/src/components/chat/ChatMessageList.vue`
   - 空状态分支：能解析到欢迎入口时先渲染 `AppWelcomeHost`，它报告「不可用」时再渲染原来的默认卡。
8. `web/src/utils/cardModule.ts`
   - `CardContext` 加可选 `agent` 与 `host.injectChat`（卡片不需要这两个字段，保持可选，避免影响现有模块）。

**样例应用**

9. `hosted-apps-dev/todo-app/manifest.json`
   - `agents[0]` 加 `"welcome": "welcome.js"`。
10. `hosted-apps-dev/todo-app/welcome.js`（新）
    - 品牌行 + 一句话 + 最近 3 条未完成待办（读 `/api/todos`）+ 3 个建议问题 + 「打开待办」。
    - 建议问题点击走 `host.injectChat`；打开应用走 `host.open`。
    - 加载中、没有待办、后端不可用三种状态都要有。

**文档与测试**

11. `docs/spec/features/hosted-apps.md`：智能体一节加 `welcome` 字段与挂载规则。
12. `docs/app-dev/manifest.md` + 新增 `docs/app-dev/welcome.md`：模块怎么写、上下文有哪些、不要做什么。
13. 测试：
    - 清单校验：越界路径、缺文件、超大文件。
    - 摘要：`/api/apps` 带上 welcome，且按智能体精确对应。
    - 前端：多智能体时按 key 精确匹配；模块失败退回默认卡；发第一条消息后卸载。
14. 文档一致性测试 `capabilities_docs_test.go` 不涉及新能力，不需要改。

## 明确不做

- 不做应用级的「全局欢迎页」：空状态永远属于某个智能体。
- 不让模块替换整个聊天面板（输入框、顶栏不在它的范围）。
- 不提供「直接发送」接口：先填进输入框。
- 不复用应用的 `index.html` 当欢迎页：那是整页布局，塞进空状态会溢出、样式打架，还会执行页面自己的脚本。
- 不做欢迎页的点击统计 / 曝光统计：没有这个需求，且会引入新的上报路径。

## 待办应用的欢迎页长什么样

```
┌──────────────────────────────────────┐
│  [图标] 待办管家                       │
│  帮你记、查、完成待办，挑出今天最该做的那件 │
│                                      │
│  最近待办                              │
│  ○ 整理本周发布清单                     │
│  ○ 给设计稿提反馈                       │
│  ✓ 交周报                              │
│                                      │
│  [今天最该做什么？] [帮我加一条待办]      │
│  [这周完成了多少？]                     │
│                                      │
│  打开待办 →                            │
└──────────────────────────────────────┘
```

点待办行 → 填「帮我完成：<标题>」；点建议问题 → 填入对应文字；点「打开待办」→ 切到左栏应用页。
