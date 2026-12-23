# 应用清单 `manifest.json`

一个应用就是一个目录：

```
{数据目录}/apps/<id>/
  manifest.json     ← 必须有
  icon.svg          ← 可选
  其他文件…
```

目录名必须和清单里的 `id` 完全一样。`id` 只能用小写字母、数字、连字符，1~64 个字符，不能以连字符开头或结尾。

## 字段

| 字段 | 必填 | 说明 |
|---|---|---|
| `id` | 是 | 唯一标识，同时是目录名 |
| `name` | 是 | 左栏和应用中心里显示的名字 |
| `kind` | 否 | **可省略**：由有没有 `command` 推导。写了要与之一致，不一致按错处理（已弃用） |
| `description` | 否 | 一句话说明 |
| `version` | 否 | 版本号，如 `1.0.2`。只用于展示，**平台不比较它**：装同名应用就是整个覆盖，不看谁新谁旧 |
| `author` | 否 | 作者/发布者，自由文本（名字、组织名、仓库地址都行）。只用于展示，不代表任何权限 |
| `icon` | 否 | 图标文件，相对应用目录，见下面 |
| `capabilities` | 否 | 允许使用的平台能力，见下面 |
| `mcp` | 否 | 这个应用提供的 MCP 服务，见下面 |
| `cards` | 否 | 聊天里能渲染的卡片，**列表**（一个应用可声明多张）。字段与卡片块格式见 [聊天卡片](cards.md)；`demo.attributes` 里写的是 JSON 值 |
| `toolRenderers` | 否 | 给自己的 MCP 工具声明聊天渲染，**列表**（一条绑一次渲染）。字段与模块契约见 [工具渲染](tool-renderers.md) |
| `hidden` | 否 | `true` 表示不进左栏。卡片专用应用用它：只负责渲染卡片，没有可打开的页签。**必须同时声明 `cards`**，否则应用没有任何入口 |
| `outbound` | 否 | 允许访问的外部服务，见下面。声明了它就必须同时声明 `net.fetch` 能力 |

要一个后端时再加（加了这些，这个应用就是"带后台"的应用）：

| 字段 | 必填 | 说明 |
|---|---|---|
| `command` | 是 | 启动命令，第一个是可执行文件，其余是参数 |
| `workingDir` | 否 | 工作目录，相对应用目录；默认就是应用目录 |
| `env` | 否 | 额外环境变量 |
| `healthPath` | 否 | 健康检查路径，比如 `/healthz`；返回 2xx 才算启动成功 |
| `restartOnFailure` | 否 | 进程异常退出（非零退出码或被杀）时自动重启。带后台的应用默认开，写 `false` 才关；连续最多重启 3 次，跑满一分钟后再崩算新一轮。应用详情页也能开关 |

没有后端时还可以写 `entry`，指定入口页，默认 `index.html`；**不能写 `command`
和 `healthPath`**——没有进程时写这些会被当成"误会了形态"报错。

## 外部服务（`outbound`）

应用要调第三方接口时，把地址写在清单里，**代码里只出现名字**。

```json
"capabilities": ["net.fetch"],
"outbound": {
  "weather": { "url": "https://api.example.com/v1/", "methods": ["GET"], "headers": ["Authorization"] },
  "github":  { "url": "https://api.github.com/", "methods": ["GET"], "headers": ["Authorization"] }
}
```

```js
const r = await clawbench.outbound('weather', { path: 'now', query: { city: 'beijing' } })
```

| 字段 | 说明 |
|---|---|
| `url` | 地址**前缀**，必须以 `/` 结尾。应用只能在它后面追加片段 |
| `methods` | 允许的方法，默认只有 `GET` |
| `headers` | 允许页面自带的请求头名，默认一个都没有 |

可以写任意多条，名字随便起；但**目标地址不能重复**（同一个地址挂两个名字，改一处
漏一处）。

**装的时候会校验**：地址不能指向本机或内网（否则应用能借平台去碰你的路由器、
公司内网、云厂商元数据），不能内嵌账号密码，不能带查询串。

**凭证由你自己带**（比如 `Authorization`），平台不保存、不注入。这也意味着：写在
页面里的 key 是公开的，只适合"每个用户填自己的 key"，不适合"我一份 key 给大家用"。

## 应用带的 MCP 与技能

装一个应用，等于同时装上它声明的 MCP 服务和技能；卸载时一起收回。

### MCP

```json
"mcp": [
  { "name": "search", "transport": "http", "url": "https://mcp.example.com",
    "headers": { "Authorization": "Bearer …" } },
  { "name": "local-tool", "transport": "stdio", "command": "bin/server", "args": ["--flag"] }
]
```

- 只收 `http` 和 `stdio` 两种传输；`sse` 明确不支持。
- `stdio` 的 `command` 是相对应用目录的路径时，平台按应用目录解析。
- `args` 里的 `{{APP_DIR}}` 会替换成应用的绝对目录。MCP 进程的工作目录是**项目**，
  不是应用目录；要运行应用目录里的文件时用它，例如
  `{"command": "go", "args": ["run", "{{APP_DIR}}/mcp/main.go"]}`。
- 平台会给 stdio MCP 进程注入 `CLAWBENCH_APP_DIR`（应用目录）与
  `CLAWBENCH_DATA_DIR`（数据目录）；内部客户端启动时还会带 `CLAWBENCH_PROJECT`
  （当前项目）。应用据此定位自己的文件、令牌与按项目分开的数据。
- 名字在同一个应用里必须唯一；和用户自己配置的服务同名时：普通专家用户的那条优先，应用专家应用的那条优先。
- 这些服务**不写进配置文件**：应用目录是唯一来源，卸载应用就消失。没声明
  `agents` 的应用，它们的服务对所有专家可见，默认勾上（用户可以在某个专家取消）。
- 设置 → MCP 里能看到它们（只读，标注「来自应用」和应用名）。那里只显示名字和
  传输方式；`command` / `url` / `env` 不会发给界面。

### 技能

- 把技能目录放进应用的 `skills/`（每个技能一个目录，里面有 `SKILL.md`），不用在
  清单里声明。
- 应用**没声明 `agents`** 时，技能对所有专家可见，默认勾上（用户可以在某个专家
  取消）；卸载应用时一起消失。
- 应用**声明了 `agents`** 时，技能只属于这些专家：在 `agents[].skills` 里写
  名字，别的专家拿不到。
- 设置页会把来源显示成「应用 · 你的应用名」；专家详情里跟其他技能一样能勾能取消
  （默认勾上），只是应用升级会按清单覆盖用户的改动。
- 和用户自己的技能同名时：普通专家用户的那条优先；应用专家反过来，应用带的那条优先。
- 专家自己带的（内置）技能去不掉，设置页照常列出；它们不经过应用的技能表。
- 现成样例：`todo-app/skills/todo-tasks/`、
  `expert-app/skills/expert-voice/`。

## 应用带的专家

应用可以在清单里定义多个「专家」。装应用时，平台把它们写成真专家：用当前
默认 AI 的后端和模型，用户可以之后换模型、提供商，也可以换 AI 后端。

```json
"agents": [
  {
    "id": "copywriter",
    "name": "文案专家",
    "description": "写标题、卖点和短文案",
    "avatar": "avatars/copywriter.svg",
    "welcome": "welcome.js",
    "prompt": "你是一位中文文案专家……",
    "skills": ["expert-voice"],
    "mcp": ["poster-tools"],
    "tools": { "read": true, "write": false, "exec": false }
  },
  {
    "id": "reviewer",
    "name": "审稿专家",
    "description": "挑毛病、给修改意见",
    "promptFile": "prompts/reviewer.md"
  }
]
```

| 字段 | 必填 | 说明 |
|---|---|---|
| `id` | 是 | 应用内唯一。小写字母、数字、连字符，1~48 个字符。 |
| `name` | 是 | 显示名，全局唯一，≤64 字。 |
| `description` | 否 | 一句话说明，≤512 字。 |
| `avatar` | 否 | 相对应用目录的图片。不写、读不到都退回应用图标。 |
| `welcome` | 否 | 相对应用目录的 JS 模块，画这个专家新会话的空状态。见 [欢迎页](welcome.md)。 |
| `prompt` / `promptFile` | 二选一 | 提示词正文或文件，≤32KB。 |
| `skills` | 否 | `skills/` 下的目录名；只给这个专家用。 |
| `mcp` | 否 | 清单 `mcp[]` 里的服务名；只给这个专家用。 |
| `tools` | 否 | 三个工具开关，见下。不写 = 三个都关。 |

**工具开关**对应内置专家的三个权限位：`read`（读文件）、`write`（写文件）、
`exec`（执行命令）。`exec` 包含 `write` 和 `read`，`write` 包含 `read`。

- **内置专家**：三个开关真正生效。
- **外部 CLI**（CodeBuddy、Claude Code 等）：工具是 CLI 自己带的，平台既给不了
  也收不回，这三个开关**静默忽略**——不提示、不报错。
- 装完之后，用户可以在专家详情页**自由改**这三个开关；应用升级只在用户没改过
  时跟随清单。

**`skills` / `mcp` 是初始勾选**：应用专家跟普通专家用同一张能力清单——
清单里点名的技能 / 服务勾上，应用目录里没点名的取消；清单之外的资源（ClawBench
自带、用户自己配的服务和主动加的技能）按默认表，跟普通专家一样。用户可以在
专家详情页改这两张清单，下次应用同步（安装 / 升级 / 列表刷新）按清单覆盖。
和用户的东西同名时：普通专家用户的那条优先，应用专家应用的那条优先。

一个应用最多 20 个专家。专家重名、技能目录不存在、MCP 名字不在 `mcp[]` 里、
`prompt` 和 `promptFile` 同时写或都不写、`welcome` 指向的文件不存在，都会让安装失败。

页面怎么用：`app.self` 会返回这个应用的 `agents` 摘要（`id` / `agentId` /
`name` / `description` / `avatar` / `welcome`），页面据此渲染专家卡片；点击时调
`clawbench.openChat({ agent: id, text })`，宿主会打开这个专家的聊天，把
`text` 放进输入框（不自动发送）。完整样例见 [`expert-app/`](../expert-app)。

## 应用带的工作流

应用可以在清单里定义工作流（流程）。装应用时，平台把它们写成真流程（`workflows`
表）：在流程列表里能看到、能运行，但**只读**——它们属于应用，用户要改就复制一份。

```json
"workflows": [
  {
    "id": "weekly-report",
    "name": "周报整理",
    "description": "每周五把这一周的提交和待办整理成周报",
    "file": "workflows/weekly-report.json"
  }
]
```

| 字段 | 必填 | 说明 |
|---|---|---|
| `id` | 是 | 应用内唯一。小写字母、数字、连字符，1~48 个字符。 |
| `name` | 是 | 流程显示名，≤64 字。 |
| `description` | 否 | 一句话说明，≤512 字。 |
| `file` / `graph` | 二选一 | 图 JSON 的文件（相对应用目录，≤256KB），或直接写内联对象。 |

图 JSON 和工作流编辑器保存的格式完全一致（`{"version":1,"nodes":[...],"edges":[...]}`）：
节点类型只有 `agent` 和 `script`，节点要 `id`、`type`、`name`，智能体节点要
`agentId` 和 `prompt`，脚本节点要 `script`；连线 `from` / `to` 指向节点 `id`。
字段名写错、边指向不存在的节点这类结构错误会让**安装失败**（升级时只记告警，
不会把已经换好的目录退回去）。

平台流程 id 是 `app.<应用 id>.<工作流 id>`，所以清单里的流程要引用本应用自带的
智能体时，`agentId` 直接写 `app.<应用 id>.<智能体 id>`。图里可以给坐标，也可以
全都不写（编辑器会按层次摆开）。一个应用最多 20 条工作流。

装完之后：流程列表里它们带「来自应用」角标；点开是只读画布，能检查、能运行；
改名、改图、删除都被拒绝（403），要改先复制一份（复制出来的是普通流程）。
卸载应用时一起收回，已经跑过的运行记录保留。应用升级时按清单覆盖。

页面怎么用：`app.self` 会返回这个应用的 `workflows` 摘要（`id` / `workflowId` /
`name` / `description`），页面据此渲染入口；点击时调 `clawbench.openWorkflow(id)`
（清单 id 或 `workflowId` 都行），宿主会切到流程页签并打开它的画布（只读）。

## 校验是严格的

- **未知字段直接报错**。手写清单拼错一个字段名，如果静默忽略，你会以为它生效了。
- **`kind` 与 `command` 不一致**（写了 `frontend` 又有 `command`，或写了 `hosted` 没有 `command`）：算错。
- **没有后端却写了 `command` / `healthPath`**：算错。
- **`hidden` 了却没声明 `cards`**：算错——隐藏起来又没有卡片，这个应用在界面上就没有任何入口了。
- **`APP_PORT` / `APP_WORKSPACE` 不能写在 `env` 里**：这两个由平台注入。写死一个假端口，症状是「起来了但打不通」。
- **MCP 写了 `sse`、或者同一个应用里名字重复**：都算错。

清单有问题不会让应用消失：应用中心会把它列出来，并显示坏在哪。

## 能力

能力是白名单：**没写的一律拒绝**。新能力加进来时，老应用自动拿不到。

| 能力 | 能做什么 | 页面代发 | 应用后端（令牌） | 卡片 |
|---|---|---|---|---|
| `app.self` | 我是谁：当前项目、有哪些能力 | 是 | 是 | 是 |
| `file.read` | 读项目里的文件（最多 256KB） | 是 | 是 | 是 |
| `file.list` | 列项目里的一层目录 | 是 | 是 | 是 |
| `file.write` | 写项目里的文件（相对项目根，父目录必须已存在） | 是 | 是 | 否 |
| `file.upload` | 上传一张图片，拿回相对路径（multipart，不是 JSON） | 否（走 `/_upload` 表单） | 是（表单上传） | 否 |
| `ai.ask` | 问一句 AI，**不建会话、不写对话历史** | 是 | 是 | 是 |
| `notify.write` | 往通知中心写一条 | 是 | 是 | 是 |
| `share.link` | 给自己的文件生成免登录链接 | 否 | 是 | 否 |
| `script.run` | 在自己的目录里跑一小段命令 | 否 | 是 | 否 |
| `chat.inject` | 把文字和图片放进聊天输入框，不发送 | 是 | 是 | 否 |
| `task.write` | 注册定时任务（只能跑脚本） | 是（会因没有目录被拒） | 是 | 否 |
| `card.read` | 读一张卡片背后的数据 | 是 | 否（用 `readPath`） | 是 |
| `net.fetch` | 按清单声明的地址访问外部服务 | 是 | 是 | 是 |

这张表就是平台的能力表；名字写错时应用装不上，错误里会列出全部可选值。
「页面代发」一列专指 `/invoke` 的 JSON 代发；只有 `file.upload` 例外，它页面
也能用，但走 `/_upload` 的 multipart 表单——往代发口发它会被当场拒掉，因为
那条路上根本没有文件。

页面能用不等于后端能用：带后台应用调平台接口只接受**应用令牌**，浏览器登录态
请走页面代发。`card.read` 则相反，带后台应用读卡片数据用清单里的 `readPath`
（平台代理到你自己的后端），不经过能力表，所以它的「后端」一列是否。

**明确不开放**：终端、SSH 隧道、邮件、群聊编排。这些要么等于把机器交出去，要么握着别人的凭据，要么状态机太复杂。

## 自定义图标

```json
{
  "id": "hello",
  "name": "你好",
  "icon": "icon.svg"
}
```

- 支持 `svg / png / jpg / jpeg / webp / gif`
- 单文件不超过 64KB
- 路径相对应用目录，不能跑出去
- 读不到、格式不认、太大：只退回默认图标，**不影响应用可用**

图标在左栏里的尺寸和普通图标一致，不用自己留边距。

## 完整例子

带后台：

```json
{
  "id": "summarizer",
  "name": "一句话总结",
  "description": "把一段文字压缩成一句话",
  "icon": "icon.svg",
  "command": ["go", "run", "main.go"],
  "healthPath": "/healthz",
  "capabilities": ["ai.ask"],
  "mcp": [
    { "name": "search", "transport": "http", "url": "https://mcp.example.com" }
  ]
}
```

纯前端：

```json
{
  "id": "hello",
  "name": "你好",
  "description": "点一下，问 AI 一句话",
  "capabilities": ["ai.ask"]
}
```

## 接下来

- [后端（自己的 HTTP 服务）](backend-go.md)
- [页面（前端 SDK）](frontend.md)
- [打包与安装](package-and-install.md)
