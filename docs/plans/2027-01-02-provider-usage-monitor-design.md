# 用量监控重构：按模型提供商接口查询（设计稿）

日期：2027-01-02
状态：初版已实现（界面、命令式监控源、内置适配器、通知与缓存）
原型：`.clawbench/generated/provider-usage-monitor-prototype.html`
截图：`.clawbench/generated/img_usage_monitor_proto2.png`、`.clawbench/generated/img_usage_monitor_drawer2.png`

实现说明（2027-01-02）：
- 后端：`internal/providerusage`（`usage_monitors` 表、命令执行、内置适配器、缓存、WS 推送 `usage_monitor_update`、阈值通知），接口挂在 stats 插件 `/api/usage/monitors*`。
- 前端：数据统计页签的「用量监控」、顶部胶囊浮层、设置 → 用量监控、手机资源面板入口均已换成多监控源界面。
- 旧用量提醒与旧 token 账本统计已全部删除：`internal/service/usage_meter*`、`internal/usagestats`、`/api/usage/stats`、`/api/usage/meter`、`usage_meter` 配置段（迁移版本 6 清洗）、`query_usage` MCP 工具、旧前端面板与 composable、git 统计里的「生产效率」区块一并移除。

## 背景

现在的用量监控分两块：

- 「数据统计 → 用量统计」：聚合本机 `chat_metadata` 账本里的 token / credit / 费用。
- 「用量监控」胶囊与设置：同一条账本按周期 + 额度算线性基准线，越线/用尽提醒。

问题：账本只统计**经过 ClawBench 的调用**，用户在 Claude Code、Codex、CodeBuddy 等 CLI 里直接用的额度看不到；而各家订阅套餐真正的限额是按 5 小时 / 一周 / 一个月窗口算的，本地 token 相加也换算不出「还剩多少」。

用户要求：不再基于本机 token 统计，改为查询模型提供商对应的用量接口，按 5 小时、一周、一个月展示；**可以同时配置多个用量监控源，并且能切换查看**。

## 决策表

| 维度 | 决策 |
|---|---|
| 数据来源 | 各模型提供商自己的用量接口，不读本机 token 账本 |
| 窗口 | 固定展示 5 小时 / 一周 / 一个月；服务商没提供的显示「不提供」+ 原因，不当成 0% |
| 监控源数量 | 可同时配置多个；同一家提供商也可以配多个账号（靠显示名区分） |
| 切换 | 用量监控页、顶部浮层、设置列表共用同一组切换条和同一个「当前选中」状态 |
| 凭据 | 自动读本机 CLI 登录文件，或手动填 API Key；令牌只在服务端使用，不下发前端 |
| 刷新 | 服务端缓存约 60 秒 + 手动刷新；有变化走现有 WebSocket 推送 |
| 失败隔离 | 一个源失败不影响其他源；保留上次结果并标「已过期」+ 原因 |
| 提醒 | 每个监控源可配「用到 80% 提醒一次、用尽再提醒一次」，走现有通知中心；只提醒不拦截 |
| 移动端 | 切换条横向滑动，三个窗口纵向排列；入口沿用资源面板末尾 |
| 旧账本统计 / 旧预算提醒 | **待确认**（见文末） |
| 首批适配提供商 | **待确认**（建议 Claude Code / Codex / CodeBuddy / OpenCode Go / Kimi / GLM / MiniMax） |

## 统一抽象

每家一个适配器（adapter），只负责把该家的返回翻译成统一结构：

```text
UsageMonitor（监控源，存配置）
  id / provider / displayName / credentialRef
  enabled / notifyThreshold（默认 80）/ notifyExhausted（默认开）

UsageSnapshot（一次查询结果，内存缓存 + 可选落库）
  monitorId / plan / fetchedAt / stale / error
  windows[]  // 固定三类：session_5h / week / month，可缺
  extras[]   // 模型专属窗口、余额、加油包等
  balances[]

UsageWindow
  kind: session_5h | week | month | custom
  label / scope（账号级 / 某模型）
  usedPercent: 0..100
  used / limit / remaining（有就给）
  unit: percent | credits | tokens | usd | cny | requests
  resetsAt: RFC3339
  status: ok | warning | exhausted | unlimited | unknown
```

关于百分比和数量（credit / 金额 / 次数）：

- `usedPercent` 和 `used/limit/remaining` 都可以有，也都可以缺；**能同时拿到就两个都展示**。
- 只有数量没有百分比时，用 `used / limit × 100` 算出百分比画环；只有百分比没有数量时只显示百分比，**不编造 credit 数量**。
- `unit` 标明数量单位：`credits`（积分）、`usd` / `cny`（金额）、`tokens`、`requests`（次数）。同一家的不同窗口可以是不同单位，各自带各自的 `unit`。
- 不属于某个窗口的余额（如额外积分包、账户余额）放 `balances[]`，结构和窗口的数量部分一致：`label / used / limit / remaining / unit`。

### 窗口识别规则

- 不按 `primary/secondary` 槽位认窗口：Codex 的槽位会换，GLM 用 `unit` 码（3=5h、6=周），必须看 `limit_window_seconds` / `window.duration` / `unit`。
- 同一家可能返回多个同周期窗口（Claude 的 `seven_day_opus`、Codex 的 `additional_rate_limits`），账号级主窗口进 `windows`，其余进 `extras`。
- 没有的窗口保持 `null`，界面显示「不提供」，原因由适配器写。
- 百分比口径统一为「已用 %」；MiniMax 的 `remains_percent` 已是已用百分比，旧的 `remains` 是剩余，适配器负责换算并写测试。
- 认证失败、接口结构变了、缺少字段都算错误，不把失败渲染成 0%。

### 适配器清单（调研结果）

| 来源 | 接口 | 窗口来源 | 凭据 |
|---|---|---|---|
| Claude Code | `GET https://api.anthropic.com/api/oauth/usage`，Bearer + `anthropic-beta: oauth-2025-04-20` | `five_hour` / `seven_day` / `limits[]` | `~/.claude/.credentials.json`（macOS 钥匙串）；`setup-token` 缺 `user:profile` 权限会 403 |
| Codex | `GET https://chatgpt.com/backend-api/codex/usage`（也兼容 `/backend-api/wham/usage`），Bearer + `ChatGPT-Account-Id` | `rate_limit.primary_window/secondary_window`，按 `limit_window_seconds` 归 5h/周；`additional_rate_limits` 进 extras | `~/.codex/auth.json` |
| CodeBuddy | 官方 CLI 的 ACP `quota/status`（另有 `quota/status_update` 通知）；HTTP 兜底 `POST codebuddy.cn/billing/meter/get-user-resource-summary` | `pools[].meters[]`，`window` + `resetsAt` | `CodeBuddyExtension/.../Tencent-Cloud.coding-copilot.info`（`CODEBUDDY_CLI_AUTH_FILE`） |
| OpenCode Go | `GET https://opencode.ai/zen/go/v1/usage` | `usage.rolling/weekly/monthly` | `~/.local/share/opencode/auth.json` 的 `opencode-go.key` 或 `OPENCODE_GO_API_KEY` |
| Kimi Code | `GET https://api.kimi.com/coding/v1/usages` | `usage`（周/套餐）+ `limits[]` 的 `window` | `~/.kimi/credentials/kimi-code.json` |
| MiniMax | `GET https://api.minimax.io/backend/account/token_plan/remains_percent`（国内 `api.minimax.cn`） | `model_remains[general]` 的 5h + 周字段；HTTP 200 也要看 `base_resp.status_code` | M Plan API Key |
| GLM / 智谱 | `GET {api.z.ai \| open.bigmodel.cn}/api/monitor/usage/quota/limit`，Bearer | `TOKENS_LIMIT` 的 `unit=3`（5h）/ `unit=6`（周）；`TIME_LIMIT` 是月 MCP 次数 | Coding Plan API Key |
| Qoder | 官方 CLI SDK `getUsageInfo()`（daemon） | `userQuota` / `addOnQuota` / `orgResourcePackage` | Qoder CLI 登录态 |
| Copilot | `GET https://api.github.com/copilot_internal/user` | 只有月度 `quota_snapshots`，5h/周无主动接口 | GitHub 令牌 |
| 余额型 | DeepSeek `/user/balance`；OpenRouter `/api/v1/key`（`usage_daily/weekly/monthly`）；OpenAI/Anthropic 管理 API | 余额 / 金额用量 | 各自 API Key |

## 接口设计（草案）

- `GET /api/usage/monitors`：监控源列表 + 各自最新快照摘要（不含令牌）
- `POST /api/usage/monitors`：新增（provider、显示名、凭据引用或 API Key、提醒设置）
- `PATCH /api/usage/monitors/{id}`：改显示名 / 启用 / 提醒设置 / 换 Key
- `DELETE /api/usage/monitors/{id}`
- `POST /api/usage/monitors/{id}/refresh`：手动刷新
- `GET /api/usage/monitors/{id}/snapshot`：完整窗口数据
- WS 事件 `usage_monitor_update`：快照变化或出错时推送（复用现有广播通道）

存储：新建表 `usage_monitors`（id、provider、display_name、credential_kind、credential_ref/密文、enabled、notify_threshold、notify_exhausted、created_at、updated_at）。快照先放内存缓存（60 秒），是否落历史表待定。

后端放在新包 `internal/providerusage`（每家一个 adapter + 凭据解析 + 聚合刷新），不放进 `internal/service`。HTTP 接口挂到 stats 插件的路由或新插件路由，需同步 `internal/api/openapi.yaml`。

## 扩展方式：命令式监控源（已定方向）

用户提出用「注册一条命令」来扩展：服务端定时跑这条命令，命令把最新用量以统一 JSON 打到标准输出。这比做一套插件清单 + 声明式模板简单得多，建议就按这个做。

- **一条监控源 = 一个显示名 + 一条命令 + 刷新间隔**（默认 60 秒）+ 可选的超时时间（默认 10 秒）。
- 命令用什么语言、什么方式实现都不管：可以是 shell、Python、Node、Go 小程序，也可以是直接调某个 CLI。
- 内置的几家（Claude Code / Codex / CodeBuddy 等）也用同一个契约实现（可以内置成随包带的命令或核心函数），保证「内置」和「自定义」只有一套解析和展示逻辑。
- 设置页「添加监控源」里增加「自定义命令」入口：填名称、命令、刷新间隔，有「试运行」按钮，直接显示解析后的三个窗口或原始报错。

### 命令的输出格式

标准输出必须是 JSON，字段尽量少：

```json
{
  "plan": "Claude Max",
  "account": "个人",
  "windows": {
    "5h": { "usedPercent": 38, "used": 420, "limit": 1000, "remaining": 580, "unit": "credits", "resetsAt": "2026-01-02T10:00:00Z" },
    "week": { "usedPercent": 71, "resetsAt": "2026-01-06T08:00:00Z" },
    "month": null
  },
  "extras": [
    { "label": "Opus 周窗口", "usedPercent": 82, "resetsAt": "2026-01-06T08:00:00Z" }
  ],
  "balances": [
    { "label": "加油包", "used": 120, "limit": 500, "remaining": 380, "unit": "credits" }
  ]
}
```

字段规则：

- `usedPercent` 可以省略；给了 `used` 和 `limit` 时平台自动算百分比。反过来只给百分比也可以，但**不能**把百分比当成 credit 数量展示。
- 有数量时尽量带 `unit`（如 `credits` / `usd` / `cny` / `tokens` / `requests`）；不写时默认按百分比处理。
- 没提供的窗口写 `null` 或不写，界面显示「不提供」，不能写 0 冒充。
- 百分比统一是「已用 %」（0–100）。
- 命令退出码非 0、超时、输出不是合法 JSON、字段类型不对，都算这个源失败：显示标准错误里的原因，保留上次成功结果并标「已过期」，不影响其他监控源。

### 凭据与运行约束

- 命令需要的密钥由监控源配置里一个可选的「密钥」字段提供，通过环境变量传给子进程（例如 `CLAWBENCH_USAGE_KEY`），不走命令行参数，避免出现在进程列表里。
- 每条命令单独子进程运行，只给这一个监控源的密钥；超时杀进程树；标准输出有大小上限（如 64KB）；标准错误截断后作为错误原因显示。
- 命令是用户自己写的本机命令，等同用户在本机执行脚本；默认不替用户创建任何命令，新增时必须用户主动填写并保存。界面上要写清「这条命令会由服务端定时执行」。
- 命令不能修改平台配置或数据库，只负责输出 JSON；平台只负责定时调度、解析、缓存和展示。

### 为什么不做第一版里的模板 / 插件市场

- 声明式 HTTP 模板看起来不用写代码，但每家接口的认证、字段路径、窗口换算都不一样，模板迟早要长出条件分支，复杂度并不低。
- 命令式一条约定就能覆盖所有情况：简单接口写几行 shell，复杂接口用脚本处理，用户也能自己调试。
- 后续若真需要，可以在命令式之上再加「常用模板生成命令」或市场分发，不影响现在的契约。

## 界面（已出原型）

### 1. 用量监控页（Dock 页签）

- 顶部标题 + 更新时间 + 刷新按钮。
- **切换条**：横向排列已启用的监控源，每个带提供商标识、名称、状态圆点（取该源最紧的窗口：正常绿 / ≥80% 橙 / 用尽红）。
- 当前源信息条：图标、名称、套餐、状态、账号与凭据来源；右侧「管理监控源」。
- 三个窗口卡片并排（窄屏纵向）：
  - 5 小时 / 一周 / 一个月；
  - 环形进度 + 已用百分比 + 重置倒计时；
  - 数量型窗口（credit / 金额 / 次数）在百分比下方同时显示「已用 / 上限 + 单位」，如「420 / 1,000 credits」，有剩余时补「剩 580」；
  - 只有数量没有百分比时用数量算出进度环；只有百分比时只显示百分比，不编造数量；
  - 不提供的窗口用虚线卡片写「不提供」和原因。
- 「其它额度」：模型专属窗口（如 Opus 周窗口）、余额等，用横条列表。
- 底部：数据来源接口、刷新频率、「查看全部监控源」。

### 2. 顶部胶囊 + 浮层

- 胶囊显示当前选中源 + 最紧的主窗口（如「Claude Code · 周 71%」）；最紧窗口 ≥80% 时变橙色。
- 浮层顶部是可换行的监控源小标签，点一下直接切换；胶囊文字和下方页面同步。
- 浮层内三行窗口 + 重置倒计时 + 模型窗口告警 + 更新时间 + 「管理监控源」。

### 3. 设置 → 用量监控

- 列表同时展示多个监控源：图标、名称、套餐、账号、凭据来源、三窗口摘要、启用开关、编辑、删除。
- 「添加监控源」打开右侧抽屉：
  - 选提供商（显示是否检测到本机登录）；
  - 选凭据：读取本机登录 / 手动填 API Key；
  - 显示名称（同一家可添加多次）；
  - 提醒开关：80% 提醒 + 用尽提醒。
- 说明：令牌只在服务端使用。

### 4. 手机端

- 切换条横向滑动；当前源信息条；三个窗口纵向排列。
- 入口仍在系统资源面板末尾，点开进入用量监控页。

## 实施拆分

1. 新建 `internal/providerusage`：统一结构 + 窗口识别 + 缓存 + 并发刷新 + 错误隔离；先写 Claude Code / Codex / CodeBuddy 三个适配器与单测（含真实响应样例、缺窗口、认证失败、窗口换槽位）。
2. 监控源存储与凭据解析：`usage_monitors` 表、本机 CLI 登录文件只读解析、API Key 加密保存、固定域名白名单。
3. HTTP 接口 + openapi + 权限校验 + WS 推送事件。
4. 前端 composable（列表、当前选中、刷新、WS 更新）+ 用量监控页 + 顶部胶囊/浮层 + 设置列表/抽屉 + i18n。
5. 手机端适配与入口调整。
6. 旧功能清理：按确认结果删除旧 token 账本统计与旧 `usage_meter` 规则，或保留后端只撤界面。
7. 独立实例端到端验证（真实提供商凭据 / 假接口样例两种）+ 截图逐页检查。

## 风险

- 各家用的是非公开/半公开接口，字段和路径会变：适配器必须「坏字段丢弃、不坏整份」，并在界面保留错误原因，不能静默显示 0%。
- CLI 登录文件的令牌刷新与 CLI 本身可能冲突：默认只读，不主动刷新令牌；令牌过期提示用户重新登录 CLI。
- 同一家多账号需要不同凭据来源（如两个 Claude 配置目录），凭据引用要支持指定目录/文件。
- 国内 / 国际域名（CodeBuddy、MiniMax、Kimi）要固定白名单，不能根据凭据文件里的域名随意发请求。
- 旧账本数据是否保留会影响统计页与通知历史，需在动手前确认。

## 验收

- 能同时配置 ≥3 个监控源，并在页面、顶部浮层、设置之间切换，选中状态一致。
- 每个源正确显示 5h / 周 / 月三类窗口；缺失窗口显示「不提供」与原因；百分比与官方界面一致。
- 一个源断网/未登录/接口报错时，其他源仍正常显示，出错源显示原因并保留上次结果标「已过期」。
- 令牌不出现在任何前端接口响应里。
- 提醒在 80% 与用尽各触发一次，周期重置后重新武装。
- 窄屏下切换条可横滑、窗口纵向排列；独立实例截图检查通过。

## 已拍板

- 数据源改为模型提供商接口，按 5 小时 / 一周 / 一个月展示。
- 同时配置多个用量监控源，支持切换查看。
- 相关界面（用量监控页、顶部胶囊与浮层、设置列表与添加抽屉、手机端）重做。

## 仍待确认

1. 旧的 token 账本统计（数据统计 → 用量统计）与旧预算提醒规则：整块删掉 / 保留 / 后端保留但隐藏？
2. 首批要接的提供商名单（建议先做 Claude Code、Codex、CodeBuddy、OpenCode Go、Kimi、GLM、MiniMax）。
3. 监控源是否允许同一家提供商配多个账号（原型按「允许」设计，需指定不同凭据文件/Key）。
4. 命令式监控源就按上面的契约做（显示名 + 命令 + 刷新间隔 + 可选密钥），是否还需要额外做内置几家之外的可视化配置？
