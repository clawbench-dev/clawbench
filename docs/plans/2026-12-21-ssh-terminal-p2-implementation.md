# SSH 终端 P2 实施文档（连接保存 + 主机指纹 TOFU + ~/.ssh/config 导入 + 连接管理页）

日期：2026-12-21
状态：实施中
设计来源：`docs/plans/2026-12-21-ssh-terminal-anywhere-design.md`（§4.2 指纹、§6 数据模型、§10 已确认项、§9 P2）
P1 实施记录：`docs/plans/2026-12-21-ssh-terminal-p1-implementation.md`

> 这份是**实施记录**：写到哪、改了什么、还剩什么。上下文被压缩后从这里接着做。

## P2 要做完的四件事

1. **连接保存** —— 新表 `ssh_connections` + `/api/ssh-connections` 接口（列表 / 新建 / 修改 / 删除 / 测试连接）。
   凭据进 `secretstore` 加密存，接口只写不回显。
2. **主机指纹 TOFU** —— 首次连上记指纹，之后不一致就**拒绝并让用户确认**（替换掉 P1 的
   `InsecureIgnoreHostKey` 占位）。
3. **`~/.ssh/config` 导入** —— 读服务端机器上的配置文件，列出来让用户**勾选**导入。
4. **连接管理页** —— 设置里一页「SSH 连接」（`settingsFieldMap.ts` 的 `sshConnections` 分类），
   终端面板的 SSH 对话框顶部加「已保存的连接」下拉。

## 落地决定

1. **表** `ssh_connections` 在 `internal/dbschema`（新常量 `SSHConnectionsDDL`），
   在 `internal/db/schema_init.go` 的 InitDB 里建。**没有 `project_id`**（§6 已确认：安装实例全局）。
2. **凭据**：`secretstore` 名 = `ssh/<connection_id>`。`secretstore` 的名字必须是
   `^[A-Z_][A-Z0-9_]*$`（环境变量规则），用不了 `ssh/xxx` —— 所以用 `SSH_CONN_<id>` 这类大写名。
   建连接时 `secretstore.Create`，改凭据时 `SetValue`，删连接时 `Delete`（已不存在则不报错）。
3. **主机指纹**：`sshclient.Config` 增加 `HostKeyCallback`（已有）与 `HostKey` 回传。
   TOFU 由调用方做：**连接前**从表里取已记的指纹，传一个「比对」回调；
   回调里记下**本次**的主机公钥指纹，连上之后写回表（`host_key` 列）。
   指纹变了 → 回调返回错误 → 归到 `ssh_host_key_changed`，HTTP 响应带上次/本次两个指纹。
4. **指纹的算法**：`ssh.FingerprintSHA256`（形如 `SHA256:开头…`）。
   **存不带前缀的完整 sha256 hex** 也可以，但界面上显示的是 `ssh-keygen -lf` 那一套；
   统一用 `ssh.FingerprintSHA256`，界面直接显示它的输出。
5. **接受新指纹**：指纹变了时不是死路 —— 用户点「接受新指纹」→ 把表里的 `host_key` 改成新的再连。
   这一步**必须显式**（`POST /api/ssh-connections/{id}/trust-new-host-key` 或 connect 时带一个
   `accept_new_host_key: true`），不能自动改写。
6. **"测试连接"** 只做握手 + 认证 + 主页，不建会话、不开标签。它也用 TOFU 回调，但**不改**表里的指纹
   （测试不等于信任）。
7. **`~/.ssh/config` 导入**：`GET /api/ssh-connections/import-preview` 解析并返回条目（不落库）；
   用户勾选后 `POST /api/ssh-connections/import`（body 带勾选的条目）。
   解析要支持 `Host` 块、`HostName`、`Port`、`User`、`IdentityFile`，忽略 `ProxyJump`/`ProxyCommand`/`LocalForward`。
   `Host *` 那条通配块跳过（它只配默认值，不是地址）。
8. **导入时带文件路径的连接**：`identity_file` 存进记录（新列），连接时服务端读该文件。
   这是用户显式勾选的，不是自动读。
9. **前端**：`SshConnectionsSetting.vue`（设置页）、`SshConnectDialog.vue` 加分「已保存的连接」下拉。
   新建连接时在对话框里可以「保存为」把这次连成功的东西存下来。

## 接口形状（事先定好，前端照这个接）

```
GET    /api/ssh-connections              → { items: [ {id,name,host,port,username,auth,has_secret,host_key_fingerprint,last_connected_at,created_at} ] }
POST   /api/ssh-connections              body {name,host,port,username,auth,password?|private_key?,identity_file?}
                                          → { ok:true, connection } | 400
PATCH  /api/ssh-connections/{id}         body {name?,host?,port?,username?,password?|private_key?}
                                          → { ok:true, connection }
DELETE /api/ssh-connections/{id}         → { ok:true }
POST   /api/ssh-connections/{id}/test    → { ok, errcode, msgKey, host_key_fingerprint? }
POST   /api/ssh-connections/{id}/trust-new-host-key  → 把 host_key 改成本次看到的 → { ok:true }
GET    /api/ssh-connections/import-preview → { items: [ {line,host,hostname,port,user,identity_file} ], truncated? }
POST   /api/ssh-connections/import        body { items:[ ...same shape... ] } → { imported: N, skipped: M }
```

`connect`（P1 的 `POST /api/terminal/ssh/connect`）要能接受 `connection_id`（用保存的连接），
或者直接给 host/port/user/凭据（不保存的临时连接）。

## 进度

- [x] 设计文档 4 个待确认项已定并写进 `2026-12-21-ssh-terminal-anywhere-design.md` §10
- [x] 本实施文档
- [x] `internal/dbschema` 的 `ssh_connections` DDL + `internal/db` 建表
- [x] 新包 `internal/sshconn`（存储 + 校验 + secretstore 联动）
- [x] `internal/sshclient` 的 TOFU 支持（HostKeyCallback 已有；加指纹回传）
- [x] `/api/ssh-connections` 全套接口 + openapi
- [x] `internal/sshconfig`（解析 `~/.ssh/config`）+ 导入接口
- [x] `POST /api/terminal/ssh/connect` 支持 `connection_id`
- [x] 前端设置页 `SshConnectionsSetting.vue`
- [x] 前端 `SshConnectDialog.vue` 加「已保存的连接」下拉
- [x] 测试（Go + 前端）
- [x] `npm run build` 与 `./build.sh --restart`（服务已重启，P2 接口上线）
- [x] 端到端验证（见下「P2 端到端验证结果」）

## P2 端到端验证结果（2026-12-21）

临时数据目录 + 独立端口 20666 起了一个实例（不碰 20000），对着本机真实 sshd 走全面：

1. 登录 → `GET /api/ssh-connections` → `{items: []}`；
2. `POST /api/ssh-connections` 建一条（`auth: key` + `identity_file` 指向服务端上的私钥文件）→ 201；
3. `POST /api/ssh-connections/{id}/test`（authorized_keys 为空时）→ `ssh_auth_failed` +
   `seen_host_key`/`recorded_host_key`（**测试不记指纹**）；
4. 临时把公钥加进 authorized_keys 后 `POST /api/terminal/ssh/connect {connection_id}` →
   `{ok:true, sessionId, connection_id, host_key}`——**首次连接把指纹记进 `host_key`**，
   `last_connected_at` 同步更新；
5. 把库里的 `host_key` 改成假值再连 → `ssh_host_key_changed`（带 recorded/seen 两个指纹），
   连接被拒、记录里的指纹**没被自动改写**；
6. 带 `accept_new_host_key: true` + `accept_host_key_fingerprint: <seen>` 重连 → `{ok:true}`，
   记录里的 `host_key` 更新成新值；
7. `GET /api/ssh-connections/import-preview` 读到本机 `~/.ssh/config`（github.com 那两条），
   `POST /api/ssh-connections/import` 勾一条 → `{imported:1}` 落库；再导入同名 → `{imported:0, skipped:1}`（不覆盖）；
8. 带凭据的连接 `DELETE` → 200，`secrets` 表里 `SSH_CONN_<ID>` 消失（**凭据一并删除**）。

验证后已还原：`~/.ssh/authorized_keys` 恢复原样（空文件）、`~/.ssh/config` 没动、测试实例已停、临时目录已删。

## 不做（P2）

- 不做私钥口令（§10-3 已定：带口令的私钥直接报错）
- 不做 `via` 设备出口（P3）
- 不做 `ProxyJump` / `ProxyCommand` / 端口转发（§11）
- 不做自动扫描 `~/.ssh/config`（要用户点「导入」）
