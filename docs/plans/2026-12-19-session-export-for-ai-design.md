# 历史对话：把「读会话」换成「导出会话」（设计文档）

日期：2026-12-19
状态：待实施
关联：`internal/mcpserver/tools_search.go`、`internal/mcpserver/registry.go`、`internal/handler/rag_api.go`、`internal/handler/handler.go`、`internal/service/session_share_payload.go`、`internal/service/chat.go`、`internal/service/tool_calls.go`、`internal/api/openapi.yaml`

## 一句话

删掉「把整段会话塞进上下文」的 `get_session`，换成一个 `export_session`：把某个会话按「正文 + 工具调用输入输出」完整写成一个纯文本文件，落到当前项目的 `.clawbench/exports/` 下，让 AI 自己用 `read` / `grep` / `glob` 去翻。现有五个对话类工具里只改这一个，另给 `search_sessions` 放行空查询。

## 先对齐叫法

| 说法 | 在这套系统里指什么 |
|---|---|
| **会话 / session** | `chat_sessions` 一行，有字符串 id（如 `a3f…`） |
| **消息 / message** | `chat_history` 一行，有全局唯一整数 id（就是搜索返回的 `message_id`） |
| **内容块** | `chat_history.content` 里存的 JSON `{"blocks":[…]}`。存的是**精简版**：工具块只有名字和状态，输入输出被 `model.ContentBlock.MarshalJSON`（`internal/model/chat.go:442`）剥掉了，思考块只有 `think_id` |
| **侧表** | `chat_tool_calls`（工具调用：输入、输出、状态、耗时）与 `chat_thinking`（思考全文）。只按 `message_id` + id 取得到 |
| **内置 MCP 服务** | 设置里的那条 `clawbench` 虚拟服务，AI 通过它拿到这批工具 |

## 现状与问题

对话类工具（`internal/mcpserver/tools_search.go`）共六个：`search_conversations`、`search_sessions`、`get_message`、`get_session`、`list_projects`、`query_usage`。

`get_session` 的毛病：

1. 后端 `/api/rag/session`（`internal/handler/rag_api.go:287`）**一次返回整个会话的所有消息**，MCP 层再用 `limit` 从**尾部**砍（`tools_search.go:358-363`）。长会话的后半段根本读不到，而且 `truncated: true` 不告诉 AI 下一次该从哪儿继续。
2. 每条消息的 `Content` **不截断、原样给**。一个长会话直接吃满上下文。
3. 返回的是一坨 JSON 消息，没有「第几条」的概念，AI 说不了「我要第 30 条往后」。
4. 内容块是精简版，**看不到工具调用到底跑了什么、返回了什么**。
5. 后端 `/api/rag/session` 的项目校验用 `service.GetSessionProjectPath`（`rag_api.go:281`，**不含归档**），而 `search_sessions` 能搜到归档会话——搜到了再读就是 403。

结论：在对话数据上照抄一个 `read` 并不划算（要新加行号、游标、分页接口和 openapi 字段，还得解决「AI 不记得序号」）；把会话导出一个文件，AI 本来就有的 `read` / `grep` 立刻能用，一行分页代码都不用写。

## 工具清单（改完的样子）

| 工具 | 动词 | 状态 |
|---|---|---|
| `search_conversations` | 找片段（不知道在哪个会话时） | 不变 |
| `search_sessions` | 找会话；**空查询改为按时间浏览最近会话** | 小改 |
| `get_message` | 看某条消息全文（搜索结果截断到 1200 字） | 不变 |
| `list_projects` | 解析用户说的项目 | 不变 |
| `query_usage` | 用量 | 不变 |
| `export_session` | **新增**：导出整段会话到文件，返回路径 | 新增 |
| ~~`get_session`~~ | | **删除** |

`tools_search_test.go:89` 的名单断言要同步；`registry.go:191` 的 `toolMetas` 要删 `get_session` 一行、加 `export_session` 一行（`Label`「导出历史会话」、`Group: GroupSearch`、`ReadOnly: true`）。工具总数仍是 65，一进一出，数量断言不用改（`registry_test.go:77`、`toolswitches_test.go:102` 都钉着 65）。

`get_message` 的返回里不含工具输入输出（内容块本身就是精简版）。本次不改 `get_message`，在它的描述里补一句：要看工具调用细节用 `export_session`。

## 一、`export_session`

### 1.1 参数与返回

```
session_id  必填，搜索给出的 session_id
```

返回值（给模型看的）：

```json
{
  "path": "/home/me/proj/.clawbench/exports/a3f2c1.txt",
  "message_count": 184,
  "byte_size": 3120445
}
```

**内容不进上下文**，只有路径与规模。描述里写明：文件就在当前项目目录下，用 `read` 分页读、用 `grep` 找关键词、每条消息都有 `message_id` 可以搜。

### 1.2 文件格式

纯文本，按时间正序（与对话顺序一致）。每条消息一个头，每条工具调用一个块：

```
================================================================
[message_id=47912] 12/184  user  2026-11-20 14:03:11
================================================================

帮我把设置页那个按钮改成纯图标

----------------------------------------------------------------
[message_id=47913] 13/184  assistant  2026-11-20 14:03:40
----------------------------------------------------------------

改动如下……

---- tool: bash  (done · 1240ms · id=tc_9f3) ----
INPUT:
{"command":"grep -rn 'icon' web/src/components/settings"}
OUTPUT:
web/src/components/settings/AgentDrawer.vue:12: …
```

规则：

- **头里一定有 `message_id`**：搜索给的 `message_id` 和文件里的是同一个号，AI 用 `grep 47912` 就能跳过去。
- **工具调用块**的输入输出取自 `chat_tool_calls`（按 `message_id` + 工具 id）。输出**不截断**——截掉就永久丢了，`get_message` 也补不回来。
- **不导出思考过程**（`chat_thinking` 不读）。已定：量大、且对「当时发生了什么」没有增量信息。
- **不导出**：`preview`、`streaming`、`indexed`、内部排序号等字段。
- **附件**（`chat_history.files`）：在消息头下加一行 `FILES: path1, path2`（只列路径，不带内容）。
- **群聊消息**：群成员消息的 `role` 全是 `assistant`，说话人在 `chat_history.agent_id`（`internal/model/chat.go:195`）。导出时解析成成员名字塞进消息头（`[message_id=…] 13/184  assistant(张三)`），解析不到就照抄原 id。不解析的话整份文件分不清是谁在说话。
- **正在生成中的消息**：不导出（`GetMessagesBySessionID` 已经 `streaming = 0` 过滤）。文件头写一行 `SESSION <id> · <标题> · <项目> · 导出时间 · N 条消息`。
- 内容块里是历史脏数据（ACP 通知包裹等）时，照 `internal/chatcontent` 的既有口径降级为纯文本；认不出的块原样保留 JSON，**不要静默丢**。

### 1.3 落盘位置与清理

| 项 | 定 |
|---|---|
| 目录 | `<当前项目>/.clawbench/exports/`（目录 0700，文件 0600） |
| 文件名 | `<session_id>.txt`（同会话重导直接覆盖，天然幂等） |
| 写入方式 | 先写 `.tmp` 再 `rename`，避免 AI 读到半个文件 |
| 清理 | 每次导出后，该目录里只保留**最近 20 个**（按 mtime），多的删掉最旧的 |

为什么不用 `/tmp`：内置智能体的文件工具有「只能在工作目录内」的开关（`internal/agentcore/tools/tools.go:207` `Env.resolve`），开了之后 `/tmp` 下的文件**读不到**；外部 CLI 读工作目录外的文件要逐次弹权限确认。`.clawbench/` 已是既有约定（`uploads` / `generated` / `notes` / `share-in`），`.gitignore:72` 已忽略，目录选择器也过滤它（`internal/handler/dir_search_test.go:282`），不会污染用户看到的文件树。

### 1.4 跨项目

目标目录永远是**当前项目**（cookie 里的 `clawbench_project`）——内置智能体的工作目录就是当前项目，写到别处就读不到。

权限沿用现有口径：会话属于当前项目 → 放行；属于别的项目 → 只有本机 AI 令牌（`middleware.IsAITokenRequest`）放行（与 `search_conversations` 的 `project="all"` 同一条规则，`rag_api.go:111`）。浏览器请求仍按项目严格校验。

所以 `export_session` **不接 `project` 参数**，也不走 `gwFor`（`tools_search.go:105` 那个清 cookie 的包装）——cookie 必须留着，它是目标目录和权限的依据。

## 二、`search_sessions` 放行空查询

现在 `search_sessions` 空 `query` 直接报错（`tools_search.go:410`），而后端空 `q` 就是「按时间浏览最近会话」模式（`rag_api.go:548` 走 `rag.RecentSessions`），前端搜索框一直在用。放开后 AI 在「想不起关键词」时能按时间翻会话列表。

改动很小：`tools_search.go:410` 那两行校验去掉；空 `q` 时把 `sort`、`archived`、`session_type` 一起传下去（`recent` 模式支持）。参数说明改成「留空 = 按时间列出最近会话」。

## 三、后端实现

### 3.1 新接口

`POST /api/rag/session-export`，请求体 `{"session_id": "…"}`，响应：

```json
{"path":"/…/.clawbench/exports/a3f2c1.txt","message_count":184,"byte_size":3120445}
```

放 `internal/handler/rag_api.go`（与 `/api/rag/session` 同族），`register` 加一行（`internal/handler/handler.go:615` 附近），并同步 `internal/api/openapi.yaml`（`openapi_drift_test.go` 会双向校验路径）。

### 3.2 渲染逻辑放新包

新建 `internal/sessionexport`：

```go
// Render 把一个会话的正文块与侧表内容拼成导出文本。
func Render(msgs []model.ChatMessage, opt Options) string
```

- 只做「拼文本」，不碰数据库、不碰 HTTP，方便单测（喂构造好的消息即可）。
- 内容块解析走 `json.RawMessage`（认识的类型按字段渲染、不认识的类型原样抄进去）；**不要**经 `model.ContentBlock` 反序列化后再序列化回去——精简版 MarshalJSON 会把输入输出重新剥掉（这条坑 `internal/service/session_share_payload.go:24-32` 已经写过一次）。纯文本降级用 `chatcontent.ExtractPlainText`。
- 工具调用明细用本包自己的 `ToolCall` 类型，不引 `internal/service`（handler 负责把两边接上）。

handler 负责：鉴权 → 取数据（`service.GetMessagesBySessionID` + `service.GetToolCallsByMessageIDs`）→ 调 `Render` → 落盘 → 清理旧文件 → 回 JSON。

**归档会话在本次范围内，而且必须能用**：用户核心看的就是归档会话，导出是对归档会话最常用的动作之一，所以项目校验走带归档的版本（`GetSessionProjectPathIncludeArchived` / `GetSessionFullInfoAny`）。

### 3.3 顺手修掉归档会话的 403

等待导出的会话可能已归档（`search_sessions` 搜得到）。项目校验换成 `service.GetSessionProjectPathIncludeArchived`。`/api/rag/session` 上同样的坑（`rag_api.go:281`）随该端点一起处理（见 3.4）。

### 3.4 `get_session` 退役后 `/api/rag/session` 怎么办

已核对：这个端点**只有** `get_session` 一个调用方（前端不调、`web/src` 无引用、`e2e/` 无引用）。推荐一并删掉：`ServeRAGSession`、路由行、`rag_api_test.go` 里那几段、`openapi.yaml` 里的条目。若担心宿主应用（`hosted-apps-dev` 之外）在用它，就留着并在注释里标「无调用方」——两种都行，实施时按当时的判断挑一种，**不要留着两份都动一半**。

## 四、要改的文件

| 文件 | 改什么 |
|---|---|
| `internal/mcpserver/tools_search.go` | 删 `getSession` 及其类型；加 `exportSession`（参数、结果裁剪）；`searchSessions` 去掉空 query 拒绝、空 query 时传 sort/archived/session_type；`getMessage` 描述补一句 |
| `internal/mcpserver/registry.go` | `toolMetas` 换一行（`get_session` → `export_session`） |
| `internal/sessionexport/export.go`（新） | 渲染纯文本 + 单测 |
| `internal/handler/rag_api.go` | 新增 `ServeRAGSessionExport`（鉴权、取数、落盘、清理）；删 `ServeRAGSession`（若选 3.4 删除） |
| `internal/handler/handler.go` | 路由加一行（删一行） |
| `internal/api/openapi.yaml` | 加 `/api/rag/session-export`；删 `/api/rag/session`（若删端点） |
| `internal/mcpserver/tools_search_test.go` | 工具名单、`export_session` 的假接口用例、`search_sessions` 空 query 用例 |
| `internal/handler/rag_api_test.go` | 新端点鉴权/归档/落盘/清理用例；删旧端点的用例 |

## 五、测试要点

- `sessionexport.Render`：正文 + 工具输入输出都在；消息头带 `message_id` 与序号；思考过程**不出现**；附件行；群聊说话人；空会话；脏数据不丢块。
- `ServeRAGSessionExport`：非本机会话 403；归档会话 200；文件权限 0600；重复导出覆盖且不增长文件数；超过 20 个时删最旧；跨项目浏览器请求 403、AI 令牌 200。
- `export_session` 工具：把路径原样回给模型、不含内容；`session_id` 为空报错。
- `search_sessions`：空 query 走 `/api/rag/session-search` 且带 `archived`/`sort`/`session_type` 参数。
- `go test ./internal/archguard/` 必须绿（新包不得反向被 `service` 引用）。

## 六、不在本次范围

- **给 `read`/`grep` 加任何对话专用能力**：导出后就是普通文本文件，用现成工具。
- **导出成 JSON / Markdown 多格式**：纯文本一种。多格式除了给 `grep` 增加噪声没有收益。
- **导出思考过程**：已定不做（要做得改渲染层加一段）。
- **`.clawbench/exports/` 的界面入口**（设置里看/清）：先把 AI 这条路跑通，界面要做得另开。
- **给 `get_message` 补工具输入输出**：本次只在描述里指向 `export_session`。

## 七、实施记录（2026-12-19）

- 三处与上文设计略有出入、以实现为准：
  - 返回体与工具结果都**没有** `truncated` 字段（导出不做截断）。
  - `Render` 的入参是 `(msgs []model.ChatMessage, opt Options)`；`Options` 里带 `Speakers`（群聊说话人）与 `ToolCalls`（本地类型，不引 `service`）。
  - 端点校验顺序：先判会话是否存在（404），再判项目归属（403）——不存在的 id 给 404 比给「无权访问」好懂，模型能据此改 id。
- `search_sessions` 的 `query` 改成可选（`omitempty`）：空查询要能整个省略才符合「按时间浏览」的用法。
- 实测中发现并修掉的既有缺陷（与本次功能独立，但会挡住非默认端口上的**所有**内置 MCP 工具）：MCP 子进程只拿到 `--data-dir`、不知道主进程端口，`Gateway` 按 `ProjectCookieName()` 推算项目 cookie 名，端口非 20000 时推出的是裸名 `clawbench_project`，主进程读的是带 `cb<port>_` 前缀的名字 → 一律 403 NoProjectSelected。令牌文件里的 `project_cookie` 字段本就是为此存在的，但一直没人读；现在 `Gateway.do()` 优先用令牌文件里的名字（`internal/mcpserver/gateway.go`），并加了 `TestGatewayUsesProjectCookieNameFromTokenFile`。
- 真机验证（临时数据目录 + 21099 端口 + 真实 `--mcp-server` stdio 会话）：`export_session` 返回路径与规模、导出归档会话成功、`search_sessions` 空参数列出会话、`get_session` 报 unknown tool、导出文件 0600 且内容含工具输入输出与 message_id、跨项目 403、不存在 404、`/api/rag/session` 已 404。
- 复验（2026-12-19 15:54，HEAD + 本次改动的干净快照编译，避免混工作区里其他人未完成的数据库迁移挡住启动）：工具清单 65 个含 `export_session` 不含 `get_session`；`export_session` 导出普通会话 / **归档会话** 都成功（归档是用户的核心场景，必须能用），跨项目会话 403、不存在的 id 404；导出文件 0600、`.clawbench/exports` 目录 0700、头里带 `message_id`、含工具输入输出、不含思考过程；`search_sessions` 不带 query 返回最近会话（含归档那条）、带 query 命中归档会话；`get_message` 正常；`/api/rag/session` 返回 404。
- 追加（同日）：把导出记号写给模型看，两处。
  - 文件头加 `# FORMAT:` 图例（`internal/sessionexport/export.go` 的 `formatLegend`），文件自己解释自己，可靠 `read` 头 ~20 行知道全部记号；测试钉住图例里的几个记号。
  - `export_session` 结果加 `hints`（4 条）：先读图例、`grep '^\[message_id='` / `grep '\[message_id=<id>\]'` 定位消息、`grep '^---- tool: '` 列工具调用（可加工具名收窄）、`INPUT:`/`OUTPUT:` 的含义。两处是同一套记号的两种说法，改格式必须一起改。
  - 真机复验（16:16，运行中的主服务 + 真实 `--mcp-server` 子进程）：导出文件的头 25 行里就有 `# FORMAT:` 图例，`grep -c '^---- tool: '` 得到 1039 个工具块；`export_session` 的工具结果里带 `hints` 四条（含可直接照抄的 grep）。
