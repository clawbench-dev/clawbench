# SSH 终端 P3 实施文档（经设备出口连内网）

日期：2026-12-21
状态：实施中
设计来源：`docs/plans/2026-12-21-ssh-terminal-anywhere-design.md`（§3.2 via 出口、§10 已确认项 5 条）
P1/P2 实施记录：`docs/plans/2026-12-21-ssh-terminal-p1-implementation.md`、`-p2-implementation.md`

> 实施记录：写到哪、改了什么、还剩什么。

## 前置

`feat/connection-manager-mvp` 已合进 main（`44b716837`），`internal/deviceaccess`
（设备身份 / 命令通道 / 字节流）现在可用。P3 依赖的 `/api/connections/stream`、
`OpenStream`、`stream_open/ready/data/close` 都在。

## 设计文档 §10 定的 5 条（照做）

1. `via` = connection-manager 的稳定设备 id；`ssh_connections` 加 `via` 列。
2. 数据面复用 deviceaccess 的字节流，不新造协议。
3. `via` 非空时必须有一条**已登记且启用**的 `device_services` 服务（属于该设备 + 当前项目），
   服务端按那条服务的 host/port 开流；设备不接受裸 host:port。
4. 出口设备离线 → 明确报「出口不在线」，不试直连、不静默降级。
5. 依赖 `deviceaccess`（已合进 main）。

## 落地

| 文件 | 改动 |
| --- | --- |
| `internal/sshclient/sshclient.go` | 抽出 `handshake()`；新增 `DialConn(conn net.Conn, addr, cfg)` —— 在**已有连接**上握手（设备流用） |
| `internal/terminal/deviceconn.go`（新） | `deviceStreamConn`：把 deviceaccess 的 stream 适配成 `net.Conn`（Read 带 deadline、Write 推 frame、Close 关流） |
| `internal/terminal/egress.go`（新） | `dialViaDevice`：校验设备在线 / tcp_stream 能力 → `OpenStream` → `DialConn`；错误分类 `ErrEgressOffline` / `ErrEgressUnsupported` / `ErrEgressRefused` |
| `internal/terminal/ssh.go` | `SSHTarget` 加 `Via` / `ViaServiceID`；新错误码 `ssh_egress_offline` / `ssh_egress_refused` / `ssh_egress_unsupported`；`classifySSHError` 接上 |
| `internal/terminal/session.go` | `NewSSHSession` 在 `Via != ""` 时走 `dialViaDevice` |
| `internal/dbschema/schema.go` | `ssh_connections` 加 `via`、`via_service_id` 两列 |
| `internal/db/schema_init.go` | 两列的列探针 + ALTER（老库） |
| `internal/sshconn/sshconn.go` | `Connection` 加 `Via` / `ViaServiceID`；List/Get/Create/Update 带上；`Validate` 要求两者同时给 |
| `internal/plugin/terminal/ssh_connections.go` | 请求体加 via 字段（create/update 透传；PATCH 省略时回退当前值） |
| `internal/plugin/terminal/ssh_connections_helpers.go` | `validateVia`：服务必须属于该设备 + 当前项目 + 启用 |
| `internal/plugin/terminal/ssh_connect.go` | `serveSavedConnect` 先 `validateVia` 再拨；错误码 → msgKey |
| `internal/i18n/locales/active.*.yaml` | 3 条出口错误文案 |
| `internal/api/openapi.yaml` | via/via_service_id 字段 + 出口错误码说明 |
| `web/src/components/settings/SshConnectionsSetting.vue` | 表单加「出口（可选）」设备下拉 + 该设备上的服务下拉 |
| `web/src/i18n/locales/{zh,en}.ts` | 出口相关 7 条文案 |

## 进度

- [x] 设计文档 §10 的 5 条确认项
- [x] `sshclient.DialConn`（在已有 conn 上握手）
- [x] `deviceStreamConn` 适配器 + 测试（分块读取 / EOF / 读超时 / 关闭后写失败）
- [x] `dialViaDevice` + 出口错误分类
- [x] `ssh_connections.via` / `via_service_id` 两列 + 迁移
- [x] sshconn CRUD 带 via + Validate
- [x] handler 校验（设备在线 / tcp_stream / 服务归属）与错误码
- [x] openapi + i18n
- [x] 前端设置页 via 选择
- [x] 测试（走设备的 SSH 端到端 / 离线 / 无 tcp_stream / 服务未登记 / 服务属别的设备 / via 持久化 / 直连不受影响）
- [ ] `npm run build` 与 `./build.sh --restart`
- [ ] 端到端验证（假设备 + 真 SSH 服务器已在单测覆盖；真机可再验）

## 不做（P3）

- 不做跳板机（`ssh -J`）
- 不做端口转发（现有端口映射承担）
- 不新造 ACL：复用 `device_services` 的登记与 `device_id` 授权
- 不把设备流做成通用本地映射（那是连接管理自己的 `/api/connections/stream`）
