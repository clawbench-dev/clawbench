# 设备串口 / 字节流数据面 实施文档（P0–P3）

日期：2026-12-22
状态：实施中（P0/P1/P3 已落地，P2 安卓编译通过、无真机）
设计来源：`docs/plans/2026-12-21-device-serial-stream-design.md`（§3 数据面、§4 串口协议、§5 消费端、§9 已确认项）

> 实施记录：写到哪、改了什么、还剩什么。

## 设计文档 §9 的 3 个待确认项（已定，写回设计文档）

1. **审计不新开表**，复用已有的 `device_connection_events`（动作仍叫 `stream`，detail 写 `serial open` 之类）。
2. **`device_services` 改 `spec` JSON + `spec_key`**，`host`/`port` 只留作旧行读兼容；老库在 `schema_init` 里
   一次性重建表并回填（`migrateDeviceServicesToSpec`）。
3. **终端后端抽象与 SSH 共用**：`internal/terminal` 的 `backend` 接口是 P1 抽的，串口再加
   `deviceSerialBackend`，不另起接口。

另两条按文档倾向直接定：额度制背压（初始 256KB）、流上限每设备 4 / 全局 64。

## P0 — 字节流打通

| 改动 | 文件 |
| --- | --- |
| 流帧加 `protocol` / `params`（open）、`bytes`（credit） | `internal/deviceaccess/stream.go` |
| 额度制背压：`sendCredit`/`recvCredit`、`ApplyStreamCredit`、`GrantStreamCredit`、overflow | `internal/deviceaccess/stream.go` |
| 流上限改成每设备 4 / 全局 64 | `internal/deviceaccess/stream.go` |
| 设备 WS 转发 `protocol`/`params`/`bytes`，接 `stream_credit` | `internal/handler/connection_device_ws.go` |
| 连接器侧额度门控（`waitForCredit`）+ 消费后回 credit | `cmd/connector/stream.go`、`serial.go` |

## P1 — 串口协议（服务端 + 连接器）

| 改动 | 文件 |
| --- | --- |
| `ServiceSpec`（ssh/serial 两种 JSON 形状）+ `SpecKey`/`Validate`/`normalise`/`OpenParams` | `internal/deviceaccess/servicespec.go`（新） |
| `device_services` DDL：`protocol IN ('ssh','serial')`、`spec`、`spec_key`、`UNIQUE(project_id,device_id,spec_key)` | `internal/dbschema/schema.go` |
| 老库迁移（重建表 + 从 host/port 回填 spec） | `internal/db/schema_init.go` |
| `RegisterService`/`UpdateDeviceService`/`List`/`Get` 走 spec；串口注册要 `serial` 能力位 | `internal/deviceaccess/store.go` |
| 能力位闭合列表加 `serial` | `internal/deviceaccess/store.go` |
| 连接器串口执行器（`go.bug.st/serial`，独占、`serial_*` 错误分类） | `cmd/connector/serial.go`（新） |
| 连接器配对授予 `serial`；原生客户端可在配对请求里声明 `serial` | `internal/handler/connection_scan.go` |

## P2 — 安卓串口

| 改动 | 文件 |
| --- | --- |
| `usb-serial-for-android` 依赖 + `android.hardware.usb.host` 声明 | `android/app/build.gradle`、`AndroidManifest.xml` |
| `SerialStream`：按 USB 三元组定位芯片、打开、`serial_*` 错误码 | `android/.../SerialStream.java`（新） |
| `DeviceChannel` 流帧支持（stream_open/data/close/credit，串口泵 + 额度门控） | `android/.../DeviceChannel.java` |
| 通道关闭/断开时释放串口 | `android/.../DeviceChannel.java` |
| 配对时声明 `serial` 能力位 | `android/.../DeviceChannel.java` |

## P3 — 界面

| 改动 | 文件 |
| --- | --- |
| 连接管理面板：服务表单加协议选择（ssh/serial）+ 串口路径/波特率 | `web/src/components/connections/ConnectionsPanelContent.vue` |
| 终端「+」菜单加「串口…」；`SerialConnectDialog` 选设备+串口服务 | `web/src/components/terminal/SerialConnectDialog.vue`（新）、`TerminalPanelContent.vue` |
| `TerminalTab.kind` 加 `serial`；`getWsUrl` 传 `kind=serial`；无本地 PTY 的门控 | `useTerminalTabs.ts`、`TerminalPanelContent.vue` |
| 后端 `/api/terminal/serial/connect` + 会话 `StartSerialSession` + `deviceSerialBackend` | `internal/plugin/terminal/serial_connect.go`、`internal/terminal/serial.go`、`manager.go` |
| openapi（services 的 spec/serial、`/api/terminal/serial/connect`）、计数 398/504 | `internal/api/openapi.yaml`、`docs/spec/*` |
| i18n（中英） | `web/src/i18n/locales/*.ts`、`internal/i18n/locales/active.*.yaml` |

## 测试

- `internal/deviceaccess/servicespec_test.go`：两种 spec 形状往返、默认值、USB key、校验、OpenParams。
- `internal/deviceaccess/stream_test.go`：额度初始/溢出、credit 恢复、接收额度上限、credit 帧、全局上限。
- `internal/terminal/serial_test.go`：串口后端经设备流读、写回 stream_data、resize 空操作、设备关闭即 EOF/Wait 返回、错误分类。
- `internal/plugin/terminal/serial_connect_test.go`：串口会话打开、设备离线、设备无 serial 能力、ssh 服务不能当串口开。
- 前端：现有 40 个测试文件 257 条全绿（含 i18n literalKeys 与 sshTabWiring 守卫）。

## 验证

- `go build ./...`、`go vet -tags integration ./...` 通过
- `golangci-lint --new-from-rev=HEAD` 我的改动 **0 issues**（仅剩别人 `internal/service/cruise.go` 的 1 条）
- `go test ./internal/deviceaccess/ ./internal/plugin/terminal/ ./internal/handler/ -run 'Connection|Device|Serial|SSH|Service'`：
  除 `TestTunnelControl_*` 3 条（**在 HEAD 上同样失败**，与本次无关，已用临时 worktree 对照确认）外全绿
- `npm run typecheck` 通过；前端 40 文件 257 用例全绿
- 安卓 `./gradlew :app:compileDebugJavaWithJavac` 通过（usb-serial-for-android 已拉到）

## 剩余

- P2 安卓串口无真机验证（编译通过、无真机 USB 串口）。
- 桌面/鸿蒙设备通道仍未接 stream 帧（设计 §7：首版不声明 `serial`）。
- 连接器侧 `flow=rtscts` 尚未真正启用（go.bug.st/serial 的 Mode 没有 flow 字段；当前按 none 运行）。
