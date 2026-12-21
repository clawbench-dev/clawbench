# 多客户端浏览器：AI 自己选设备 / 让用户选设备

日期：2026-12-21
状态：已实现（用户确认：让用户选设备走「模型自己写 ask 卡片」；设备名这期就用真主机名 / 机型）
关联：`docs/plans/2026-12-17-client-browser-design.md`、`internal/plugin/browser/`（broker.go / routes.go）、`internal/mcpserver/tools_browser.go`、`internal/mcpserver/registry.go`、`web/src/composables/useBrowserPanel.ts`、`internal/ws/manager.go`

## 一、先把理解钉死

要改的还是同一个东西：**客户端左栏那个「浏览器」页签**，AI 通过内置 MCP 的 `browser_*` 工具驱动它。变的只有一条：

- 现在：浏览器**只能有一个主人**（`Broker.owner`，一个 `client_id`）。后来者认领就接管，前任收到「已被另一台设备接管」，之后所有命令都只发给这一个人。
- 要改成：**多台设备可以同时开着浏览器页签**（各自保留，谁也不抢谁），AI 能看清有哪些台、自己挑一台，或者把选择权交给用户。

**和内置智能体的 bash/文件工具没关系**：那些操作的是服务端本机；浏览器始终只在客户端跑，服务端仍然只做中转（认领、转发、交结果），这条不变。

## 二、同族实现对照：哪些能照抄、哪些能省

| 环节 | 现在的实现 | 这次怎么办 |
|---|---|---|
| 命令下发 | `ws.Manager.SendToClientEphemeral`（定向、不缓冲） | 照用，只是目标从「唯一主人」变成「选中的那台」 |
| 结果回传 | 客户端 POST `/api/browser/result` | 不动 |
| 串行队列 | `Broker.inFlight` 全局一条 | 改成**按客户端**串行（两台设备可以各跑各的，同一台仍串行） |
| 认领 | `POST /api/browser/claim` + 接管通知 | 改成**加入名单**，不再接管；`ws.OnClientDisconnected → Release` 照用 |
| 客户端身份 | 只有 `client_id`（localStorage 里的 UUID） | 认领时**顺带上报一个人类看得懂的名字**（可选字段，老壳不传也能用） |
| 「让用户选」的交互 | `confirm` / `secretrequest` 用 `cardreq` 植入阻塞卡片；模型自己写 `ask` 卡片是既有习惯 | 见 §五.5，两种做法二选一 |

能省掉的：不需要新通道、不需要新配置项、不需要改 WS 协议、不需要动原生桥（一期）。

## 三、用户与 AI 看到的样子

### 用户看到的样子

- 多台设备各自打开浏览器页签：**都能认领成功**，不再互相「被接管」。
- 某台设备收到 AI 命令时，和现在一样显示「AI 正在操作」（已有）。
- 被选中/没被选中没有常驻提示（多一台设备常驻「我不是目标」是个要用户自己解释的状态）；只有当 AI 的命令落到某台设备上时它才动起来——和现在一致。
- 「已被另一台设备接管」这条提示删掉（没有接管了）。
- AI 需要用户拍板时，聊天里出现一张提问卡片，选项就是当前可用的设备名，用户点一个即可。

### 设备怎么叫

现在只有 `client_id`（UUID），人看不懂。一期做法：

- 认领时客户端多报两个**可选**字段：`platform`（electron / android / harmonyos / web）和 `label`（客户端自己拼的显示名）。
- `label` 不需要改原生桥就能拼：`getNativeHostPlatform()`（已有）+ `navigator.userAgent` 里的系统名，例如
  - `桌面端 · Windows`
  - `桌面端 · macOS`
  - `安卓 · Android`
  - `浏览器 · Linux`
- 服务端兜底：没传 `label` 时用 `client_id` 前 8 位。
- 两台设备名字撞了（同一台机器开两个浏览器窗口、或两台同型号安卓机）：服务端在列表里自动补短尾号去重（`桌面端 · Windows (3f9a)`）。
- 真正的设备名（主机名 / 手机型号）要新增原生桥成员，属于二期（可选成员、不升协议号）。

### AI 看到的样子

新增 3 个工具（`registry.go` 里归 `browser` 组）：

| 工具名 | 只读 | 参数 | 做什么 |
|---|---|---|---|
| `browser_clients` | ✅ | — | 列出当前可用的客户端：编号（短 id）、名字、平台、页签是否已开、哪台是「本次会话选中的」。连一台都没有就明确说「没有在线的客户端」 |
| `browser_use_client` | | `client`（短 id 或名字，二者都认） | 把本次会话的目标定为这台设备。目标没开页签时，服务端会给**那一台**发 `browser_open_tab` 并等它认领（沿用现有 8 秒逻辑） |
| `browser_ask_client` | | `reason?`（一句话说明为什么要选） | （备选方案，见 §五.5）弹一张提问卡让用户选，阻塞等答案，返回选中的那台并同时设为本次会话的目标 |

原有 17 个工具**签名不变**，行为变成「发给本次会话选中的那台」；参数错误/没人可选时的报错文本里**直接带上可用设备清单**，模型不必先多调一次 `browser_clients`。

## 四、硬规矩（每条都写清违反后果）

1. **只有一台可用设备时不问用户，直接用。** 只有一台还弹卡片是在打扰人。
2. **多台设备且本次会话还没选过时，工具不猜。** 报 409 + 列出设备，让模型先 `browser_use_client` 或去问用户。
   - 违反后果：AI 在用户看不见的那台设备上点按钮（可能是另一台电脑上已登录的银行页面）。
3. **选中的那台断线 / 关页签，不自动换台。** 报错说清「选中的设备 X 已离线，现在可用的是 A、B」，由模型决定重选。
   - 违反后果：命令悄悄跑到另一台设备上执行，AI 还以为自己在原来的页面里（`ref` 编号全部对不上）。
4. **`browser_use_client` 只接受真实存在且在线（或能叫起来）的客户端**，不能写死一个 id 直接塞。
5. **`/api/browser/exec` 仍然只认 MCP 令牌**，`claim/release/result` 仍然登录态。选设备这一步不引入新的信任边界。
6. **选定只记在服务端内存里**（按会话），服务重启后清空；模型重新选一次即可，不落库。

## 五、真难点（每条：现象 + 备选 + 代价 + 一期选哪个）

### 5.1 设备显示名从哪来

- 现象：现在客户端在服务端眼里就是一串 UUID。
- 备选 A：认领时客户端报 `platform` + `label`（自拼）——不动原生桥，老壳不传也能用。
- 备选 B：新增桌面桥成员拿主机名、安卓桥成员拿机型——名字最好，但要多改两端壳（`clawbenchNative.ts` 是契约文件，加可选成员不升协议号，但两端要发新版才生效）。
- 备选 C：服务端按 `client_id` 前 8 位显示——零改动，但用户分不清「3f9a」是哪台。
- **用户拍板：这期就做 B**（真主机名 / 机型），C 仍然做兜底（老壳不报名字时）。
  落地：桥接口新增可选同步成员 `getDeviceName()`；桌面端 `os.hostname()`（`native:get-device-name`，`sendSync`）；
  安卓端 `Build.MANUFACTURER + Build.MODEL`（去重前缀）。

### 5.2 「选中的设备」记在哪

- 备选 A：**按会话**记（`X-ClawBench-Session-ID`，内置智能体从工具参数带、外部 CLI 从 `--session-id` 带，已有）。同一段对话里选一次，后面所有调用自动沿用；换个对话重新选。
- 备选 B：全局只记一个「当前设备」，所有会话共用。
- 备选 C：每个工具都加 `client` 参数，不记任何状态。
- 代价：A 在「第三方 CLI 没带会话头」时归不到会话——那时退回 B（全局最近一次）。
- C 的问题是 17 个工具的描述各长一截，每轮都进上下文，而且模型每步都要重复带同一个参数，错一次就发到别处。
- **一期选 A（缺会话头时退回 B）**。另外 `exec` 请求体支持显式 `client_id` 作临时覆盖，给「先问用户再指定」的模型用，不写进工具签名。

### 5.3 串行队列怎么改

- 现象：现在全局 `inFlight` 一条命令在飞，是为了「两个会话同时点同一个页面说不清是谁点的」。
- 改成**按客户端**串行（`inFlight` 变成 map）：同一台设备仍串行，不同设备互不阻塞。
- **一期选这个**。全局串行也能跑，但两台设备互相干等，纯浪费。

### 5.4 没人开着页签时请谁开

- 现象：现在请 `clients[0]`（随便第一台）打开页签，因为「多请几台会互相接管」。
- 现在没有接管了，所以：
  - 本次会话已选中某台 → 只请那一台（沿用现有定向逻辑）。
  - 没选过、在线能开浏览器的只有一台 → 请它。
  - 没选过、在线有多台 → **不自动请**，返回 409 + 设备清单，让模型先选/先问用户。
- 备选：请所有在线客户端都开页签——用户所有设备同时弹出一个浏览器页签，太吵，不选。
- **一期按上面三条**。

### 5.5 「让用户选」的两种做法

- 做法 A（推荐）：**模型自己写 `ask` 卡片**。`browser_clients` 的输出直接给出可用选项（名字+短 id），模型按已有的 `ask` 卡片规则写一张提问卡，用户点一个，答案作为用户消息回到下一轮，模型再调 `browser_use_client`。
  - 好处：零新基础设施（`ask` 卡片、提示词、渲染、答案回传全都已有）；用户随时可以顺手补充别的话。
  - 代价：多一个来回（答案落地后是新一轮）。
- 做法 B：`browser_ask_client` 工具由服务端植入阻塞式卡片（照抄 `internal/confirm`：`cardreq.Open` + `ChannelWaiter`，2 分钟超时），答案直接从工具返回值回来。
  - 好处：一步到位，选项一定是真实设备（模型没法乱写）。
  - 代价：要解决「这次调用属于哪个会话」（`confirm.ResolveSession` 那套归因规则，否则卡片没处弹），还要在 `plugin/browser` 里引入 `cardreq` + 归因依赖。
- **用户拍板：走 A**（模型自己写 `ask` 卡片），B 不做。

## 六、安全边界

- 选设备不引入新入口：`exec` 仍只认 MCP 令牌；`claim` 仍登录态。
- 设备名单只暴露**名字、平台、页签是否开着**，不暴露 `client_id` 全串以外的信息（列表里给短 id；完整 id 在 `browser_clients` 里可见，但那是登录后的模型上下文，与现有工具同级）。
- AI 选中一台设备就能操作它的浏览器，和「AI 能操作唯一主人那台」是同一等级的权限——不新开能力，只多了「选哪一台」。
- 仍然全程可见、对话里可随时停、工具开关可关。

## 七、明确不做

- **不按「发消息的那台设备」自动选**：用户可能用手机发消息、浏览器开在桌面上（现有设计里的同一条理由）。
- 不做多窗口/多浏览器实例的同一设备（一台设备仍只有一份浏览器页签）。
- 不做跨设备标签页同步。
- 不做客户端改名 UI（名字自动生成，撞名补尾号）。
- 不落库选定状态（重启清空，模型重选）。

## 八、要动的代码（到文件/函数）

**服务端 `internal/plugin/browser/`**

- `broker.go`（已实现）
  - `owner string` → `claims map[string]bool` + `meta map[string]clientMeta`（`label` / `platform`）+ `selected map[string]string` + `lastSelected`
  - `Claim(clientID, label, platform)`：加入名单，**删掉** `notifyOwnerChanged` 与 `EventOwnerChanged`
  - `Release(clientID)`：只删自己那条 + 收场自己的在飞命令（现有逻辑保留）
  - `inFlight string` → `lanes map[string]*lane`（每台设备一条串行通道）
  - 新增 `Clients() []ClientInfo`（在线 ∩ 有能力的，带 `TabOpen`；撞名补短编号）
  - 新增 `Select(sessionID, ref)` / `Selected(sessionID) string`
  - `Exec(ctx, sessionID, clientID, name, args)`：解析目标（显式 > 会话选中 > 唯一在线）；目标未开页签时定向 `requestOpenTab(目标)`（`askOpenTab`）
  - 错误：新增 `ErrNoClientSelected`、`ErrTargetOffline`、`ErrUnknownClient`、`ErrTabNotOpened`（文本里都带设备清单）
- `routes.go`（已实现）
  - `claimRequest` 加 `label` / `platform`（可选）
  - `serveState` 返回 `{ clients: [...] }`（`owner` 字段直接删掉——未发布功能不留兼容）
  - 新增 `serveClients`（GET `/api/browser/clients`）与 `serveSelect`（POST `/api/browser/select`），只认 MCP 令牌
  - `execRequest` 加 `client_id`（可选）；`serveExec` 用 `middleware.MCPSessionID(r)` 取会话
- `broker_test.go` / `routes_test.go`：见 §九

**MCP 侧**

- `internal/mcpserver/tools_browser.go`：新增 `browser_clients` / `browser_use_client`（+ 备选 `browser_ask_client`）；原有工具描述里补一句「发给本次会话选中的设备，先用 browser_clients 看有哪些」
- `internal/mcpserver/registry.go`：三条元数据（`browser_clients` 标 `ReadOnly`），工具数 17 → 19
- `tools_browser_test.go`：转发与参数用例

**前端**

- `web/src/composables/useBrowserPanel.ts`
  - `claimBrowser()` 上报 `label` / `platform`（`deviceIdentity()` 读桥的 `getDeviceName` + `getNativeHostPlatform()`）
  - `refreshState()` 按新 `state` 形状判断「我在不在名单里」
  - 删掉 `browser_owner_changed` 的「被接管」文案（事件本身也删）
- 原生桥（真设备名）
  - `web/src/utils/clawbenchNative.ts`：新增可选同步成员 `getDeviceName?(): string`
  - `desktop/src/preload/index.ts`：`getDeviceName` → `sendSync('native:get-device-name')`；`desktop/src/main/bridge.ts`：`os.hostname()`
  - `android/app/src/main/java/com/clawbench/app/MainActivity.java`：`getDeviceName()` 返回 `Build.MANUFACTURER + Build.MODEL`（去重前缀）
  - 可选成员 ⇒ 不升协议号；老壳没有它时服务端用短 id 兜底
- `web/src/components/browser/BrowserPanel.vue`：只删接管相关提示与监听
- `useBrowserPanel.test.ts` / `BrowserPanel.test.ts` 跟着改

**文档**

- `internal/api/openapi.yaml`：`claim` 新字段、`state` 新响应形状、`exec` 加 `client_id`（按规矩从 handler 抄字段名）
- `docs/spec/features/client-browser.md`：「谁算浏览器主人」整段改写 + 工具清单加 3 条
- `docs/plans/2026-12-17-client-browser-design.md`：加一节「五期：多客户端」指向本文
- 不改 `testdata/browser-parity.json`（没有新增浏览器界面功能）、不改配置（无新配置项）

## 九、测试清单（按风险点列）

- **认领不再互相接管**：两台设备先后 claim，两台都在 `Clients()` 里；不发 `browser_owner_changed`；`Release` 只删自己。
- **选目标**：`Select` 后 `Exec` 发到选中那台；显式 `client_id` 覆盖会话选中；会话没选过且多台在线 → `ErrNoClientSelected` 且错误文本里含每台设备的短 id 与名字。
- **唯一在线设备**：不选也能直接用。
- **选中设备离线**：`Exec` 报 `ErrTargetOffline` 并列出可用设备；**不**自动换台（断言另一台没收到命令）。
- **按客户端串行**：A 在飞时 B 的命令能立刻发出去；同一台两条命令仍串行。
- **请开页签**：选中了没开页签的那台 → 只给那一台发 `browser_open_tab`；没选过且多台 → 不发。
- **名字**：不传 `label` 用短 id 兜底；撞名自动补尾号（纯函数单测）。
- **路由**：`/api/browser/state` 新形状；`exec` 传 `client_id` 走指定设备；`claim` 带 `label/platform`。
- **MCP**：`browser_clients` 转发 `clients` 命令、`browser_use_client` 转发 `use_client` + `client` 参数；工具目录元数据齐全（`TestCatalogMatchesRegisteredTools` 会红，正好钉住）。
- **前端**：认领上报两个新字段；`refreshState` 新形状；不再处理 `browser_owner_changed`。
- **守卫**：`cmd/server/main_wiring_guard_test.go` 的断线清认领仍然成立（`Release` 名字没变）。

## 十、分期（用户确认后的最终范围）

- **本次（已实现）**：多设备同时认领（删掉接管事件与提示）+ `browser_clients` / `browser_use_client` + 按会话选目标（缺会话头退回全局最近一次）+ 按设备串行 + **原生桥拿真设备名**（桌面 `os.hostname()` / 安卓机型，`getDeviceName` 可选成员，不升协议号）+ 文档 / 测试。让用户选设备走「模型自己写 ask 卡片」。
- **不做**：`browser_ask_client` 阻塞式选设备卡（用户已否掉）。
