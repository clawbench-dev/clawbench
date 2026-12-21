# SSH 终端 P1 实施文档（服务端当 SSH 客户端 + 终端能开 SSH 标签）

日期：2026-12-21
状态：实施中
设计来源：`docs/plans/2026-12-21-ssh-terminal-anywhere-design.md`（§3 后端抽象、§9 P1）
相关：`docs/plans/2026-12-21-device-serial-stream-design.md`（共用同一个终端后端抽象）

> 这份是**实施记录**：写到哪、改了什么、还剩什么。上下文被压缩后从这里接着做。
> 设计理由看上面那份设计文档，这里只记落地决定与进度。

## 已确认的前提

- 消费端是 **Web 终端面板**（`web/src/components/terminal/`）。
- SSH 连接记录将来是**安装实例全局**（P2 才建表，P1 不保存）。
- 串口（serial）是另一份设计、另一个阶段，**不在本次范围**。

## 落地决定（与设计文档不同的地方，都在这）

1. **凭据不进 URL**。设计文档原写「`/api/terminal/ws` 加参数区分本地 / SSH」。改成：
   先 `POST /api/terminal/ssh/connect`（body 带主机/端口/用户名/认证/密码或私钥），
   服务端**当场拨号**并把建好的会话登记进 Manager，返回 `sessionId`；
   前端拿这个 id 去连现有的 `/api/terminal/ws?session=<id>`（**走的就是既有的「重连到已有会话」路径**）。
   好处：密码不进 URL 与访问日志；连接失败（密码错、连不上、指纹变了）能在 HTTP 响应里直接报，对话框当场显示；
   `HandleWebSocket` 一行都不用改。
2. **WS 加 `kind=ssh` 仅用于「会话已不存在」时拒绝回落成本地 shell**：
   重连时 sessionId 查不到，现在的逻辑是「新建一个本地 PTY」。SSH 标签绝不能这样（会静默变成服务端本机 shell）。
   带 `kind=ssh` 且找不到会话 → 回 `error` 帧 `ssh_session_ended`（前端不自动重连）。
3. **后端抽象做成真接口**（`backend`），本地 PTY 也走它。`Session.ptmx` / `Session.cmd` 两个字段删除，
   测试改用 `localPTY()` / `localCmd()` 取值（同包测试，改 4 处）。
4. **SSH 客户端放 `internal/sshclient`**，只依赖 `golang.org/x/crypto/ssh`（go.mod 已有，现用于 `internal/ssh/server.go` 的服务端）。
   `internal/terminal` 引用它构造 SSH 后端。
5. **错误分类**（进 `internal/i18n/locales/active.*.yaml`，前端按 `errcode` 显示）：
   `ssh_unreachable`（连不上/超时）、`ssh_auth_failed`（用户名密码错）、
   `ssh_key_invalid`（私钥格式/口令）、`ssh_host_key_changed`（指纹变了）、`ssh_handshake_failed`、`ssh_session_ended`。
6. **主机指纹 TOFU 在 P1 先不做**（没有连接表就没处存指纹）。P1 用「不校验主机密钥」的占位回调，
   但**必须**在代码注释里写明这是 P1 的临时口径、P2 接上 `host_key` 字段后换成校验回调。
   上线前的最后一个动作是把它换掉——不允许在 P2 之外发版。

## 改哪些文件

| 文件 | 改动 |
| --- | --- |
| `internal/sshclient/sshclient.go`（新） | `Config`、`Dial`、`Shell`（Read/Write/Resize/Close/Kill/Wait） |
| `internal/sshclient/sshclient_test.go`（新） | 起一个内存 SSH 服务器（x/crypto/ssh 的 ServerConn），验证握手/认证失败/PTY 尺寸/退出码 |
| `internal/terminal/backend.go`（新） | `backend` 接口 + `localBackend` |
| `internal/terminal/ssh.go`（新） | `sshBackend`（包 `sshclient.Shell`）、`SSHTarget`、错误分类 |
| `internal/terminal/session.go` | `Session` 改用 `backend`；`NewSession` / 新增 `NewSSHSession`；Close/Wait/Input/Resize/Cwd 走接口 |
| `internal/terminal/manager.go` | `StartSSHSession(projectPath, target, cols, rows) (sessionID, error)` |
| `internal/plugin/terminal/terminal.go` + `routes.go` | `POST /api/terminal/ssh/connect` |
| `internal/api/openapi.yaml` | 新路径 + `kind` 查询参数 |
| `internal/i18n/locales/active.zh.yaml` / `active.en.yaml` | 6 个错误文案 |
| `web/src/components/terminal/SshConnectDialog.vue`（新） | 对话框（主机/端口/用户名/认证/密码或私钥） |
| `web/src/components/terminal/TerminalPanelContent.vue` | `+` 弹菜单（本地终端 / SSH 连接…）、SSH 标签、工具栏按 kind 禁用 |
| `web/src/composables/useTerminalTabs.ts` | `TerminalTab.kind`、`createTab` 收 `seed.kind` |
| `web/src/utils/terminalProjectTabs.ts` | `SavedTerminalTab.kind`（可选，兼容旧记录） |
| `web/src/utils/terminalSessionUtils.ts` | `NO_RECONNECT_CODES` 加 `ssh_session_ended` |
| `web/src/i18n/locales/zh.ts` / `en.ts` | 新文案 |

## 进度

- [x] 设计文档已定稿（`2026-12-21-ssh-terminal-anywhere-design.md`）
- [x] 交互 demo（`.clawbench/generated/terminal-ssh-serial-demo.html`）
- [x] 实施文档（本文件）
- [x] `internal/sshclient` + 测试（`go test ./internal/sshclient/` 绿：密码/私钥/不可达/非 SSH 端口/PTY 尺寸/退出码）
- [x] `internal/terminal` 后端抽象重构（`backend` 接口 + `localBackend`；`Session.ptmx`/`cmd` 删除，测试改走 `localPTY()`/`localCmd()`；`go test ./internal/terminal/` 全绿）
- [x] `internal/terminal` SSH 会话（`NewSSHSession`、`sshBackend`、`Manager.StartSSHSession`、`HandleWebSocketKind` 的 `kind=ssh` 保护；`internal/terminal/ssh_test.go`）
- [x] `POST /api/terminal/ssh/connect`（`internal/plugin/terminal/ssh_connect.go`）+ openapi（378/476，文档计数已同步）+ i18n `TerminalSSH*` 7 条
- [x] 前端：菜单 + 对话框 + SSH 标签 + 工具栏门控 + i18n（`SshConnectDialog.vue`、`TerminalPanelContent.vue`、`useTerminalTabs.ts`、`terminalProjectTabs.ts`）
- [x] 前端测试（`SshConnectDialog.test.ts` 11 条、`sshTabWiring.test.ts` 13 条、`useTerminalTabsKind.test.ts` 7 条；终端相关 20 文件 355 用例全绿）
- [x] `npm run build` 与 `./build.sh --restart`（服务已重启，新接口已上线：未登录 401）
- [x] 端到端验证：连一台真实 SSH 机器 — 见下「端到端验证结果」

### 后端已实现的接口形状（前端照这个接）

`POST /api/terminal/ssh/connect`，body：

```json
{"host":"192.168.1.20","port":22,"user":"dev","auth":"password","password":"...","cols":100,"rows":30}
```

`auth` 为 `password` 或 `key`（后者用 `private_key` 字段，PEM 文本）。
成功 `200 {ok:true, sessionId, kind:"ssh"}`；拨号失败 `200 {ok:false, errcode, msgKey, error}`。
`errcode` ∈ `ssh_unreachable` / `ssh_auth_failed` / `ssh_key_invalid` /
`ssh_handshake_failed` / `ssh_session_ended` / `ssh_session_failed` / `session_limit`。
缺主机/用户名/凭据 → 400；未登录 → 401；终端关闭 → 503。

随后连 `ws(s)://<host>/api/terminal/ws?session=<sessionId>&kind=ssh`（`buildWsUrl` 负责拼 `session`，
`kind` 要自己拼）。会话不在时会收到 `error` 帧 `errcode: ssh_session_ended` 并关闭——
**不要自动重连**（已加进 `NO_RECONNECT_CODES`）。

`terminal.Session.Kind()` 返回 `local`/`ssh`；`Session.Cwd()` 对 SSH 返回空串，
`Session.IsForegroundShell()` 对 SSH 永远 false（所以命令历史不会记 SSH 的输入）。
前端侧已有的「打开当前目录」按钮和拖放上传都以 `cwdProbeSupported` 门控，
SSH 标签上要**单独**再禁用一次（服务器能力位是全局的，不是按标签的）。

## 端到端验证结果（2026-12-21）

用临时数据目录 + 独立端口 20555 起了一个测试实例（不碰 20000），对着**本机真实的 sshd（127.0.0.1:22）**走了一遍：

1. `POST /login` 用自动生成的密码登录 → 拿到会话 cookie；
2. 带项目 cookie 调 `POST /api/terminal/ssh/connect`（`auth: "key"`，私钥文本放请求体）：
   - 公钥**不在** `~/.ssh/authorized_keys` 时 → `{ok:false, errcode:"ssh_auth_failed", msgKey:"TerminalSSHAuthFailed"}`（分类正确）；
   - 临时把公钥加进去后 → `{ok:true, kind:"ssh", sessionId:"…"}`，登录成功；
3. 连 `ws://…/api/terminal/ws?session=<id>&kind=ssh`：收到 `replay`（真实的 Ubuntu 登录横幅）与 `status`；
4. 按前端契约发 `replay_done` → `resize` → `input: "echo DONE-$((6*7))\r"` → 终端收到 `DONE-42` 与回显的新提示符。

**踩到的一个坑（不是 bug，是测试客户端漏了一步）**：`Connect()` 在有 replay 数据时会把 `suppressOutput` 置 true，
要等前端发 `replay_done`（`useTerminalTabs.ts:230` 在 `onReplay` 后 50ms 发）才清掉。
自己写脚本连 WS 时若忘了发 `replay_done`，会表现为「连上了但后面什么都没输出」。真实前端不会有这个问题。

验证后已还原：`~/.ssh/authorized_keys` 恢复原样（空文件）、测试实例已停、临时调试程序已删。

## 已知不做（P1）

- 不保存连接（无表、无凭据存储）→ P2
- 主机指纹校验（TOFU）→ P2
- 经设备出口（内网目标，`via`）→ P3
- 串口 → 另一份设计
- 跳板机 / SFTP / `-L` `-R` 转发（现有端口映射承担）
