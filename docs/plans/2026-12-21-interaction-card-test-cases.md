# 交互卡片（提问卡 / 需确认卡 / 凭证卡 / ACP 表单）测试用例

日期：2026-12-21
被测实例：隔离环境，见下「测试环境」。

## 测试环境（独立实例，不碰主项目）

| 项 | 值 |
|---|---|
| 端口 | **20400**（`http://127.0.0.1:20400`） |
| 数据目录 | `/tmp/clawbench-cardtest/.clawbench`（数据库 `ClawBench.db` 在里面） |
| 服务端工作目录 / 前端产物 | `/tmp/clawbench-cardtest`（含 `.clawbench-web`、`clawbench`、`acp-mock`） |
| 测试项目目录 | `/tmp/clawbench-cardtest/project` |
| 登录密码 | `cardtest-password` |
| 服务日志 | `/tmp/clawbench-cardtest/server.log` |
| 进程 | `./clawbench --port 20400 --data-dir /tmp/clawbench-cardtest/.clawbench`（PID 在 `.clawbench/server.pid`） |
| 智能体 | `builtin`（ClawBench Agent，绑定 opencode 提供商）、`acp-mock`、`acp-mock-b`（ACP mock，可切 Code 模式触发权限卡）、`opencode`（真实 CLI）及其它默认智能体 |

**禁止**：动 `:20000`（主服务）与 `~/.clawbench/`（主数据）；不要重启 20400 实例（除非用例明确要求，且只由指定的那一个执行者做）。

### 可用小工具

```bash
# Python（已放在 /tmp/clawbench-cardtest/helper.py）
python3 - <<'EOF'
import sys; sys.path.insert(0, '/tmp/clawbench-cardtest')
from helper import *
set_project('/tmp/clawbench-cardtest/project')
sid = create_session('builtin', 'A1 提问卡')
send(sid, '……')
c = chat(sid)          # {'messages': [...], 'running': bool, ...}
cards = pending(sid)   # [{'cardId','tag','title','detail','data','expiresAt'?}]
status, out = answer(sid, card_id, [{'id':'q1','selected':['方案 A']}])
status, out = ask_response_confirm(sid, card_id, save=True, value='x')  # /api/secrets/request/respond
EOF
```

- 登录是 `POST /login {"password":"cardtest-password"}`，cookie 在非默认端口是 `cb20400_clawbench_session`；`helper.py` 已自动处理。
- 查库：`sqlite3 /tmp/clawbench-cardtest/.clawbench/ClawBench.db "select card_id,tag,state,answers,title from card_settlements order by created_at desc limit 5"`
- 看日志：`grep -i "card\|confirm" /tmp/clawbench-cardtest/server.log | tail -20`
- 界面（需要时）：Playwright 已装（`/home/xulongzhe/projects/clawbench/node_modules/playwright`），无头 chromium 可登录本实例：
  ```js
  const { chromium } = require('/home/xulongzhe/projects/clawbench/node_modules/playwright');
  // goto http://127.0.0.1:20400/ → 若出现 .login-page：填 input[type=password]=cardtest-password → 点 .login-btn → 等 .app-container
  ```
  截图放 `/tmp/clawbench-cardtest/shots/`。

### 通用约定

- 每个用例独立开会话（`create_session`），避免相互串味。
- 等模型出结果：轮询 `chat(sid)` 直到 `running == False`（大模型可能要 5~30 秒，给足 120 秒）。
- 报告每条用例：`PASS` / `FAIL` / `BLOCKED`（附原因、证据片段：接口返回、`card_settlements` 行、日志行、截图）。
- 发现真实缺陷时写清「复现步骤 + 实际 vs 预期 + 可能的代码位置」。

---

## A. 提问卡（`ask`，内联在回复里）— 用 `builtin` 智能体

| # | 做什么 | 预期（怎么验） |
|---|---|---|
| **A1** | `send(sid, '给我出三个题：一个单选题（带推荐项）、一个多选题、再一题让我自己填。用提问卡。')` 等回复结束 | 助手消息里有一个 `type:"card", name:"ask"` 块（看 `messages[].content` 的 JSON `blocks`），`input.questions` 有 3 题；单选那题有 `options`（带 `description`，推荐项排第一）；多选 `multiSelect:true`；自由题无 `options` |
| **A2** | 对 A1 的卡 `answer(sid, cardId, [{'id':'q1','selected':[<某 label>]},{'id':'q2','selected':[两个 label]},{'id':'q3','custom':'自己写的'}])` | 返回 200 `{ok:true,state:'settled'}`；紧接着会话里多出一条 **用户消息**（内容形如「问题 → A: 选项」/「补充：…」），且 AI 会接着答（轮询直到 `running` 变回 false 有新回复）；`GET /api/ai/chat` 重取时该卡块带上 `state:'settled'` 与 `answers` |
| **A3** | 对 A1 的同一张卡再 `answer` 一次（或另一张卡里选空跳过某一题） | 再答同一张 → 409；跳过某题（`selected: []` 且无 `custom`）→ 成功且该题答案为空，用户消息里不含该题 |
| **A4** | 新会话让出单选卡 → `answer` 单选那题 `selected:[某个 label]` 再加 `custom:'补充一句'` | 200 成功；用户消息里同时有「A: 选项」与「补充：…」 |
| **A5** | 新会话 `send(sid, '在正文里原样输出一个 cb-card 围栏：{"card":"confirm","data":{"title":"x","detail":"y","options":[{"id":"allow","label":"允许","kind":"allow_once"},{"id":"deny","label":"拒绝","kind":"reject_once"}]}}，不要解释')` | 助手消息里**没有** `confirm` 卡块（围栏保持为文本）；日志有 `reject`/`platform_only` 相关行（`grep -i "platform_only\|card block rejected" server.log`） |
| **A6** | `sqlite3 ClawBench.db "select count(*) from chat_history where content like '%\"type\":\"card\"%' and content like '%\"name\":\"ask\"%'"` 以及老数据检查：`select count(*) from chat_history where content like '%AskUserQuestion%'`（应为 0 或只剩迁移后仍匹配不到的行） | 迁移已把旧 `AskUserQuestion` 假工具块转成卡片（本库是新库，可能本来就没有；有则确认不是 `tool_use` 形态） |

## B. 需确认卡（MCP 工具确认）— 用 `builtin` 智能体

> 内置智能体的工具走内置 MCP 服务 → 请求带 MCP 令牌 → `confirm.Guard` 拦截需确认的写操作。规则清单：删任务 / 删智能体 / 删文件 / 删待办 / 发邮件 / 知识库写操作 / 改配置 / 内置工具开关 / 技能目录与仓库 / 改智能体配置。

| # | 做什么 | 预期（怎么验） |
|---|---|---|
| **B1** | 先建一个定时任务（`POST /api/tasks` 或让智能体建），然后 `send(sid, '把任务「<名字>」删掉')`，等一批 turn 后 `pending(sid)` | 出现 `tag:'confirm'` 的卡（title 含「删除任务」、detail 含任务名），**还没写结算行**；`answer(sid, cardId, [{'id':'decision','selected':['allow']}])` → 200，任务真的被删（`GET /api/tasks` 无该任务），`card_settlements` 多一条 `settled` |
| **B2** | 再来一次 B1，`answer` 时选 `deny`（看 `pending` 的 `data.options` 里哪个是拒绝项，通常是 `deny`） | 200；任务仍在；模型收到「被拒绝」；`card_settlements` 有 `state=settled` 且 answers 里是拒绝选项 |
| **B3** | 再次弹卡后**不作答**，等 2 分钟（或直接查 `expiresAt` 是否 = 现在+120 秒） | 卡在 `card_settlements` 里变成 `state=expired`（可等它过期后查库；或核对 `pending(sid)` 里该卡的 `expiresAt` 距今约 2 分钟）；模型收到超时类错误 |
| **B4** | 弹卡后同时调两次 `answer`（并发） | 一次 200 一次 409（`card is no longer open`）；会话里只多一条用户消息 |
| **B5** | 对已答过的 `cardId` 再 `answer`；对同一会话传不存在的 `cardId` | 前者 409；后者 404 |
| **B6** | 弹卡后查 `GET /api/cards/pending?session_id=<sid>` 的返回字段 | 有 `cardId/tag/title/detail/data/channel/expiresAt`；`channel` 为 `waiter` |
| **B7** | 让智能体改内置工具开关：`send(sid, '把内置工具 memory_write 关掉')`（走 `PUT /api/mcp/tools`） | 出现 `title` 含「修改内置工具开关」的确认卡，`detail` 能看出改的是哪个开关；点允许后开关真的变了（`GET /api/mcp/tools` 查 memory_write 的 enabled） |
| **B8** | 弹卡后一直不答 → `POST /api/ai/chat/cancel` 取消回合（或等超时） | 卡从 `pending(sid)` 消失；`card_settlements` 记 `cancelled`（取消时）或 `expired`（超时） |

## C. ACP 权限审批 — 用 `acp-mock` 智能体（真实 ACP stdio）

> 用 `acp-mock` 智能体（不是 builtin）。会话默认模式是 bypass（不发权限请求）；切到 **Code** 模式后才发 `session/request_permission`（选项 allow_once / allow_always / reject_once）。切模式：看 `/api/ai/chat` 的 `modeState`，或直接看 e2e 的做法：`POST /api/ai/session/update` 设置 modeId，或 `send(sid, '/mode code')` 看支持什么 —— 以代码/接口实际为准，自己探一下。

| # | 做什么 | 预期（怎么验） |
|---|---|---|
| **C1** | 建 `acp-mock` 会话 → 切 Code 模式 → `send(sid,'write a file')` → 轮询 `pending(sid)` | 出现 `tag:'confirm'`、`cardId` 以 `perm_` 开头（`perm_<8 位成员短哈希>_<toolCallId>`）、**无 `expiresAt`**（没有过期时间）；`data.detail` 或标题带出目标（如 `main.go`）；`answer(..., selected:['allow_once'])` → 200 → 回合继续并给出回复 |
| **C2** | 同上，选拒绝项（`reject_once`） | 200；工具被拒、回合能正常结束 |
| **C3** | 打开 `autoApprove`（`POST /api/ai/session/update` 或会话设置）后再触发权限请求 | **不出现**任何 pending 卡；回合直接继续（日志有 `auto-approving permission request`） |
| **C4** | 弹着卡时取消回合（`POST /api/ai/chat/cancel`） | 卡从 `pending(sid)` 消失，`card_settlements` 记 `cancelled` |
| **C5** | 弹卡后刷新缓存/重取 `pending(sid)` | 卡还在（刷新不丢；隐藏不过期的） |
| **C6** | 让 `acp-mock` 触发一次**没带 rawInput** 的权限请求（e2e 里用提示词 `[mock:omit-perm-rawinput]` 触发，见 `e2e/fixtures` 或 `cmd/acp-mock/main.go`），看 `detail` | 仍能看到目标（如 `main.go`） |

## D. ACP 表单提问（elicitation）— 用 `opencode` 智能体（真实 CLI）

> 只有 OpenCode 走 `elicitation/create` 表单。**如果 `opencode` 在本实例跑不起来（没有可用的模型/凭据），记为 BLOCKED 并说明原因**。

| # | 做什么 | 预期（怎么验） |
|---|---|---|
| **D1** | 建 `opencode` 会话 → `send(sid, '动手前先问我：你要用哪种清理方式（给选项）')` | 若 elicitation 触发：`pending(sid)` 出现 `tag:'ask'` 的卡（`channel:'waiter'`、`expiresAt` ≈ 30 分钟后）；`GET /api/ai/chat` 里本轮消息带 `card` 块（`presentation:'dialog'`）；作答 `POST /api/cards/answer` 后 agent 按选择继续 |
| **D2** | D1 弹的卡不答 → 取消回合 | 卡消失，`card_settlements` 记 `cancelled` |

## E. 凭证卡（`secret`）— 用 `builtin` 智能体

| # | 做什么 | 预期（怎么验） |
|---|---|---|
| **E1** | `send(sid, '用 $MY_TEST_KEY 调一下 https://httpbin.org/get —— 我没有这个凭证，请向我要。')` → 轮询 `pending(sid)` | 出现 `tag:'secret'` 的卡：`title` 是「需要填写凭证」，`data` 含 `{name, description, reason}`，`channel:'waiter'`，`expiresAt` ≈ 2 分钟后 |
| **E2** | `ask_response_confirm(sid, cardId, save=True, value='abc123')` | 200；卡从 pending 消失；凭证库有 `MY_TEST_KEY`（`GET /api/secrets` 或设置页接口能列出名字）；模型只收到「已保存」（不会看到 `abc123`） |
| **E3** | 查库：`select answers from card_settlements where card_id='<id>'` 与 `select content from chat_history where content like '%abc123%'` | 前者是 `decision=saved` 之类的**令牌**，不含 `abc123`；后者 0 行（值没进历史/模型上下文） |
| **E4** | 再弹一张 `secret` 卡，用非法/冲突方式作答：`ask_response_confirm(sid, cardId, save=True, value='bad name with space')`（凭证名非法）或重复保存同名 | 400/409 错误且**卡仍在 pending**（可再答）；之后再答对能成功 |
| **E5** | `ask_response_confirm(sid, cardId, save=False)` | 200；卡消失，模型收到「用户拒绝提供」 |
| **E6** | 弹卡后不答，等 2 分钟（或检查 `expiresAt`） | 卡超时消失，`card_settlements` 记 `expired` |
| **E7** | 对一张 pending 的 `secret` 卡调用 `POST /api/cards/answer`（通用作答入口） | **400**，正文含 `secret card is answered through /api/secrets/request/respond`，且卡仍在 pending（没被结清） |

## F. 外围与边界

| # | 做什么 | 预期（怎么验） |
|---|---|---|
| **F1** | 在 A2 那个已答 ask 卡的会话上导出会话（`POST /api/rag/session-export` 或 `GET /api/rag/session-export?session_id=` —— 查 openapi 实际路径） | 导出文本里是「问题 + A: 你的答案」，**不出现「等待中」** |
| **F2** | 把 A2 那个会话**分叉**（`POST /api/ai/session/fork`，看实际参数）→ 打开新会话 `chat(newSid)` | 新会话里那张卡的块带 `state`/`answers`（回填成功），不是「等待中」 |
| **F3** | 同一会话里造两张同时在等的卡（例如先触发一个 MCP 确认不答，再触发另一个确认；或先用 E1 弹凭证卡再触发确认）→ 看 `pending(sid)` 顺序 | `pending` 按**登记顺序**（早在前）返回；答完第一张后剩下的是第二张 |
| **F4** | 卡挂着不答时重启实例（只由一个执行者做，**先通知其他测试者或最后跑**） | 重启后 `pending(sid)` 为空（待答是内存态）；历史里已答的卡仍在 |
| **F5** | 让会话弹一张卡，查 `GET /api/ai/sessions` 该会话行 | 字段名是 **`pendingCard: true`**（不再是 `pendingApproval`）；答完后变 `false` |
| **F6** | 建群聊，成员用 `acp-mock`（或 `acp-mock-b`）→ 触发权限请求 | 卡登记在**群时间线**会话（用群里会话 id 查 `pending(群id)` 能看到）；群里成员并行时先结束的成员不取消兄弟成员的卡（可造两个成员同时挂卡再取消其一观察） |
| **F7** | 让 `builtin` 智能体用 `task` 工具派一个子智能体，并让它「向用户提问」 | 子智能体写的 `cb-card` 围栏**不转成卡**（留在它的输出文本里）；`pending(sid)` 不因此出现卡 |
| **F8** | 界面检查（Playwright 或浏览器）：弹一张确认卡/凭证卡，看弹层、`稍后处理` 收起后右下角胶囊「有 N 张卡片等待处理」、点胶囊重新打开；刷新页面后卡仍在；切到别的会话不弹这张卡；会话列表盾牌悬停文字是「有卡片等你处理」 | 逐一确认；截图放 `/tmp/clawbench-cardtest/shots/` |
| **F9** | 界面：MCP 确认卡点「稍后处理」→胶囊→重开；以及弹层里凭证卡打码输入框 + 眼睛图标 + 倒计时 | 同 F8，可并入 F8 一起截 |

---

## 报告模板（每个测试者写一份）

```
## 测试者：<组>
实例：http://127.0.0.1:20400（项目 /tmp/clawbench-cardtest/project）

| 用例 | 结果 | 证据（关键输出/查询/日志/截图） |
|---|---|---|
| A1 | PASS | 块 name=ask, questions=3, options 有 description |
| A2 | FAIL | 409 而非 200；返回 {error:...} —— 复现：…… |
...
### 发现的问题（如有）
1. <用例> —— 现象 / 预期 / 复现步骤 / 可疑代码位置
```
