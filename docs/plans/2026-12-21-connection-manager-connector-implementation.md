# 连接管理与内网连接器：实施计划

日期：2026-12-21
状态：设计阶段；依赖 `2026-12-21-connection-manager-connector-design.md` 的待确认项
本文件是实施顺序、边界、验证与验收清单，不代表已经开始改造生产代码。

## 1. 实施目标与先决条件

目标是在不破坏现有 SSH/h2 隧道、`ForwardedPort` 与 MCP 工具契约的前提下，引入“网络 → 设备 → 服务”的连接管理，并支持服务端、多个原生客户端设备、独立连接器作为可选发起端/目标端。用户可要求 AI 操作当前设备或任意其他已登记且获授权的设备；操作必须落到明确的设备 ID、目标服务和受支持能力，不提供任意命令或任意 host:port 通道。下载页由服务端直接访问。

### 1.1 开工前用户决策

先完成设计文档 §12 的选择：

- 首批 OS/CPU 架构及发布/下载来源；
- 首版要先走通 SSH 终端、HTTP 页面、任意 TCP 本地映射中的哪一种或哪几种；这会决定数据面与哪些原生设备必须参与；
- 多个客户端设备的稳定身份、重装/多连接归并规则，以及设备权限是否按用户/项目隔离；
- 连接器扫描的首版范围；
- 自签名服务端如何建立信任。

这些不是实现细节：它们会改变下载页面、数据库作用域、认证协议与原生端改动范围。信息不齐时只允许继续细化方案，不允许用默认假设落实现有协议。

### 1.2 先复用现有资产，但不强行复用错误语义

需先读：

- `docs/spec/infra/proxy.md` 与 `docs/spec/infra/ssh-tunnel.md`；
- `internal/portregistry/`、`internal/model/port_forward.go`、`internal/handler/proxy_api.go`；
- `internal/tunnel/` 与 h2 control/stream handler；
- `internal/plugin/browser/broker.go`、`internal/lanscan/broker.go` 的在线客户端委派和关闭流程；
- 服务端静态前端托管/嵌入方式、`internal/api/openapi.yaml`；
- 既有确认闸门、项目作用域、认证中间件和密钥存储。

不要把“连接器出口”直接塞进 `ForwardedPort.Direction`，也不要让一个传入 host/port 的通用接口成为绕开目标 ACL 的入口。旧映射和新连接可共用 UI 语言，但内部资源/数据面应由设计验证后决定是否共表。

## 2. 总体阶段

实施按依赖顺序拆为 8 个阶段。每阶段完成其单测/包级构建后再进行下一阶段；跨桌面/安卓/鸿蒙的工作不要同时由多个 agent 修改相同桥接层。

### 阶段 0：一期实现基线（已收敛）

一期首个数据面是“指定设备对已登记 SSH 服务做 TCP 连通性测试”，不是 SSH 终端或命令执行。采用 §12.1 的实例全局设备身份 + 项目范围服务记录；Linux x86_64 是连接器首发平台；Web 只是控制面，不注册为可执行设备。旧端口映射与旧 MCP 保持原样。

阶段 0 必须在代码前定出 API/schema/设备代次/配对与 TLS pin 协议，并补全此文档的真实实现步骤；不得把现有任意在线客户端代扫当成指定设备调度。


明确：

- 连接器到服务端的传输（优先比较现有 h2 / WebSocket / 新增独立控制流，不预设）；
- 单条 TCP stream 的双向承载和取消方式；
- connector 认证、token rotation/revocation；
- 请求 ID、重放保护、连接器重连代次；
- 目标 ACL 的权威位置和双侧校验；
- TLS/自签名服务端信任；
- 全局/每连接器并发、速率、空闲与总时限；
- 多项目隔离和审计字段；
- HTTP 专用代理是否在 MVP，还是仅提供 TCP/SSH 消费端。

交付检查：协议状态机图、错误码清单、配对流程序列图、目标授权流程图、风险与限制表。协议不能使用未定义的任意 JSON `host`/`port` 命令。

### 阶段 1：连接器发行与下载页面骨架

#### 页面

- 从当前服务端可访问的普通 URL 托管页面；浏览器无客户端桥也可用；
- 页面内容由静态模板 + 服务端安全的发行清单/配对状态组成；
- 下载只根据平台清单映射到受控文件，不直接拼请求文件路径；
- 显示版本、架构、文件大小、SHA256、发行时间；缺失平台给明确不可用状态；
- 公开页面不显示 pairing token、用户内网名、目标地址或任何私有连接器信息；
- 已登录向导通过短时服务端状态获取配对上下文，不把凭据长期放进 URL；
- 文件下载使用附件响应、内容类型、缓存策略和权限策略明确；发行包更新与服务端升级的兼容策略写清。

#### 连接器发行物

- Go 实现独立程序，按已批准的平台交叉编译；
- 禁止 cgo；确认目标平台系统调用和纯 Go TLS/网络依赖符合项目规则；
- 单文件或便携压缩包，不默认写系统目录/注册为服务；
- 支持 `pair`、`run`、`status`、`unpair` 等经设计确认的少量子命令；不要先造复杂命令面；
- 配置文件权限收紧，仅存服务端地址、connector ID、长期凭据密文/必要凭据；不能输出 credential；
- 明确 stdout/stderr 日志脱敏；退出码稳定；SIGINT/SIGTERM 关连接并清理流；
- 每平台生成 SHA256 清单；若无法签名，下载页明确说明，不冒称已签名。

### 阶段 2：服务端资源、存储和鉴权

新增独立存储包，按 AGENTS 规则：存储/建表/迁移归 `internal/db`、`internal/dbschema` 和相应 store 包，不放 `internal/service`，除非确实涉及 `runTurn` / `SessionExecutor` / WS 会话运行时。

- 网络；
- 统一设备身份（server、native client、connector），设备与网络的归属、能力和在线代次；
- connector identity、状态和 revocation generation；
- 配对 token 的哈希和过期时间；
- 目标服务/设备授权；
- AI 发起设备、目标设备、目标服务、操作者与审计记录。

### 阶段 2.1：MCP 设备与服务工具

扩充现有 `proxy` MCP 能力时，保留现有七个工具及语义：它们仍管理旧的全局端口映射，`scan_lan_devices` 仍是旧扫描入口；不能把旧映射悄悄改成设备专属，也不能让旧扫描继续随机挑设备却伪装成指定设备操作。

新工具先按职责设计，不把所有动作塞进一个含糊的 `manage_connection`：

- 发现：列网络、列设备、按设备列出服务；
- 扫描：必须传 `device_id`，由被指定设备执行；AI 调用须确认，每次只能扫该设备允许的自身网卡范围；
- 服务管理：按 `device_id` 登记/修改/删除服务；删除须确认；登记来源可以是手动输入或用户点选的扫描结果；
- 连接动作：明确传入 `source_device_id`、`target_device_id`、`service_id`，按首个真实消费端拆成测试/建立访问工具；不能接受模型直接给任意 host/port 绕过服务登记；
- 设备配对/撤销：若最终纳入 MCP，必须绑定作用域并有确认；不能只因模型有 MCP 工具就默认可授予设备身份或扩展 ACL。

设备 ID 必须是稳定 ID，而不是显示名、WebSocket `client_id` 或端口映射的 `local_port`。工具描述和结果应回显实际发起设备、目标设备、服务、执行能力与失败原因。除非明确做成会话上下文默认并在结果中回显，否则 `source_device_id` 不得省略；不能把“当前聊天所在客户端”当成目标授权。

所有新工具的服务端 handler 每次按用户/项目 scope、设备 ACL、服务 ACL、能力和在线代次校验。list 工具返回的内容不构成后续操作许可。MCP 工具目录、输入 schema、工具分组/开关、确认标记和实际 HTTP/API 权限要一致；危险操作与扫描必须在确认中间件覆盖，而不是只写在模型可见的 Description 里。

测试至少覆盖：多台同名客户端区分、设备离线、指定设备不支持能力、越项目访问拒绝、猜测/伪造 ID 拒绝、服务未登记拒绝、旧工具语义不变、确认漏配测试。工具命名和最终分组在阶段 0 协议设计时定稿；新增 MCP 入口不代表新数据面功能已实现。

实施要求：

- schema 带唯一约束、外键/清理策略、索引和启动迁移测试；
- 项目/用户 scope 在每个读写路径检查，不能仅靠前端过滤；
- secret 不回显、不明文落库；配对 token 原子消费；重复消费必须失败；
- revoke 与新连接请求的竞争有确定语义；
- connector 离线超时判定与 UI 状态阈值集中；
- 服务端 graceful shutdown 唤醒全部 broker 等待，不把连接器请求挂到 HTTP drain 超时之后；
- handler 只做鉴权、参数检查和调用新包，不直接接 DB；OpenAPI 路径/字段从真实 handler 代码同步。

### 阶段 3：连接器 broker 和双向数据面

该阶段只有在阶段 0 协议图确认后动手。

#### 控制面

- connector 认证后注册为一种设备，原生客户端也必须映射到稳定设备身份；客户端连接 ID 不直接充当设备 ID；
- 服务端按用户明确选定且获授权的设备调度，不能默认“发给当前在线的任意客户端”；
- 每个请求携带 request ID、发起设备 ID、目标设备/服务 ID 与连接器代次；旧代次响应不能满足新请求；
- connector 断线、超时、撤销和服务端退出均使等待请求立即完成；
- 每个 connector 的请求/流数量有上限，拒绝过载并提供稳定错误。

#### 数据面

- 建立双向 TCP 流；支持半关闭语义或明确关闭行为；
- connector 侧只凭服务端授权目标 ID 查目标，不能信任来包中的原始任意地址；
- 创建目标连接时执行严格地址检查，考虑 DNS 重解析、IPv4-mapped IPv6、loopback、link-local、multicast、云元数据地址和域名解析竞态；
- 客户端可取消；取消要传播到 connector 的 dial 和两端流；
- 设置拨号超时、空闲超时、总连接上限、读写缓冲上限；
- 记录连接元数据，不记录 TCP 内容；
- 网络错误分类能区分连接器离线、目标拒绝、目标超时、授权拒绝、数据面超限。

测试先用 loopback 伪目标与假 connector broker；不打公网，不需要真实内网。必须覆盖 shutdown 与并发竞争。

### 阶段 4：绿色版连接器实现

- 从清单读取服务端 URL 和一次性配对码；不可把长期凭据通过命令行参数记录在进程列表；如果配对码必须参数接收，需确认进程列表泄露风险，优先交互式输入/标准输入；
- 配对后使用服务端签发的 connector credential；安全存储能力按平台核实，最小可行方案是本地配置文件权限 + 服务端可撤销，清晰告知该文件需保密；
- 建立连接、心跳、重连退避、凭据失效停止、优雅退出；
- `status` 不打印 credential；`unpair` 本地删除凭据并提示服务端 revoke 仍需线上操作（若服务端无在线撤销动作）；
- 可选用户自配开机启动，不由首次配对静默启用；系统集成命令必须单独确认并记录，优先留到 MVP 之后；
- `scan` 只列 connector NIC CIDR；CIDR 参数若提供必须和本机接口网段精确匹配；
- 先在一个主平台完成真实端到端，再扩展剩余平台；每个平台做 CI 构建与连接/断线/升级测试。

### 阶段 5：目标管理 API、MCP 与扫描

- API 管网络、设备、服务及授权连接状态；每个 endpoint scope 验证并写入 OpenAPI；
- 新 MCP 提供设备/网络发现、指定设备服务列表、指定设备扫描、服务登记管理和授权连接动作；具体工具名与数据面一起定稿；
- 既有七个端口映射 MCP 工具保持旧语义，作为兼容能力，不改为设备级工具；
- 列出网卡/扫描任务时从指定设备获取信息；不能复用“当前浏览器所在网卡”或随机挑一个在线客户端的旧假设；
- 扫描任务需由用户主动发起，AI 触发必须确认；目标范围来自指定设备本机接口，服务端再次核验 subnet token/接口快照，不允许模型任填任意 CIDR；
- 扫描结果不自动保存；用户逐项勾选后才创建服务记录；
- 扫描上限、超时、取消和并发按全局/设备双层执行；重复扫描拒绝或合并；
- 结果回传绑定设备 ID、任务 ID、服务端 nonce 和代次，迟到/重复回传拒绝。

已有客户端局域网扫描继续服务旧端口映射入口；新设备扫描必须指定设备并将结果归属该设备，不可复用无归属的全局 callback 槽或全局“最近扫描结果”。

### 阶段 6：连接管理 UI 与下载向导

优先用项目已有共享组件和 token。改 CSS 前读 `docs/spec/client/design-guide.md`；保留纯图标动作按钮约定，语义放 aria-label/title。

#### 主面板重排

- 名称调整为“连接管理”/“连接与访问”；旧入口、Dock ID、深链和测试需兼容检查；
- 顶部简述“选择目标所在网络和可达出口”；公网不出现为默认前提；
- 主面板按“网络 → 设备 → 服务”展示；native client 与 connector 是并列设备种类；
- 每条连接显示发起设备、目标设备/服务和真实状态；
- 新建连接可选择任意已登记且获授权的发起设备与目标设备，不把“当前设备”写死为唯一出口；
- 旧正向/反向术语收进高级详情（必要时提供“查看技术参数”）；
- 新建连接采用路径选择向导，生成服务端所需映射而非让普通用户选 direction；
- 服务端传输设置与目标连接设置分层，避免把 SSH/h2 传输误解成目标设备连接方向；
- 连接器断线提示具体指出受影响网络/目标数量；不误报为所有本地映射掉线；
- Web 端显示“当前浏览器不能直接连接任意 TCP”能力提示，不能让普通 Web 被误认为可用 TCP 代理。

#### 下载页

- 公网页面静态部分可无登录访问；配对与管理部分受登录和短时凭据保护；
- 页面不能对每个 OS 都显示可点击下载，除非发行清单包含匹配资产；
- 配对信息由服务端生成，不在静态 HTML 里固定演示 token；
- 下载按钮、复制配对命令、平台选择做可访问性和移动端测试；
- 页面上明确“免安装”不等于绕过系统安全提示；
- 所有状态需兼顾明暗主题和屏幕宽度。

#### i18n

- 新 UI 字符串全部进入 `web/src/i18n/locales/zh.ts` 与 `en.ts`；
- 后端可见错误进入 `internal/i18n/locales/active.*.yaml`；
- 检查 key parity，不在模板中新增散落硬编码产品文案。

### 阶段 7：首个消费端集成

阶段 0 确认 MVP 消费端后执行。不能同时宣称“网页可浏览 HTTP”“任意 TCP”“SSH 终端”都支持，除非逐个实现和测试。

可能方案：

- SSH 终端：服务端终端/SSH client 通过受限 connector stream 到目标 22；需要与现有 terminal session 生命周期集成，先读终端规格并确保断线/resize/cancel/重连语义；
- HTTP/HTTPS：显式 HTTP 代理或受限 URL 打开流程，测试 Cookie、重定向、Host、WebSocket、请求体上限和 CSRF；不能给全站做任意 URL SSRF 代理；
- 本地端口映射：原生桌面/安卓/鸿蒙可能需要新数据面连接器路径；纯浏览器不支持任意 TCP。需确认是否真的属于首版。

每种用户动作必须走相应目标 ACL、网络 scope 和审计，不可从旧映射列表的静态 URL 直接绕过。

## 3. 测试与验收计划

### 3.1 Go 单元测试

- 配对 token：过期、重放、并发双消费、scope 错误、撤销；
- credential：不回显、不落明文日志、generation rotation；
- connector broker：无在线、断线、超时、迟到结果、重复结果、关闭唤醒所有请求；
- 数据面：双向字节、半关闭、cancel、目标 dial 错误、资源上限、授权拒绝；
- 目标校验：IPv4/IPv6、DNS 重绑定二次检查、localhost/link-local/metadata 拒绝或按明示规则处理；
- scope：不同项目/用户不可读写、不可调度设备；AI 当前设备与其他设备目标路径都须经过授权；
- 多设备：同一账号多台原生客户端同时在线、设备身份不串线、指定设备调度、设备离线时的明确错误；
- 下载服务：白名单 asset、路径穿越、缺失架构、哈希/响应头；
- graceful shutdown：无未结束 goroutine、等待请求立刻返回。

### 3.2 前端测试

- 三种目标路径选项与字段变化正确；
- 选择 connector 时路径摘要和目标网络一致；
- connector 离线、目标拒绝、服务端通道断开分别显示；
- 浏览器不支持任意 TCP 时禁用/解释相关动作；
- 扫描只由所选执行端发起，回调不会串单；
- 点选扫描结果只预填，保存后才创建目标；
- 下载页公开态不泄漏用户/网络/配对信息；登录配对态过期时可恢复，不暴露长期凭据；
- responsive、键盘、aria-label、暗色主题；
- MCP：新增设备发现、设备服务列表、指定设备扫描与连接操作工具的 schema/实际调用一致；旧七个工具仍按全局映射语义工作；
- MCP：没有权限的 device/service ID、指定设备离线、能力不足、目标未登记时都明确拒绝；工具目录上的确认标记与服务端确认闸门一致；
- MCP 列表结果不能代替执行时鉴权；工具定义、工具开关/分组、确认标记、API/OpenAPI 和 handler 行为相互一致；

### 3.3 集成/E2E

本地按单个受影响 spec 跑，不跑无关全量：

1. 同一账号两台原生客户端与一个连接器同时在线，分别拥有稳定设备身份；指定设备发起到目标服务的 TCP echo 成功，未授权组合失败；
2. 用户要求 AI 从当前设备或另一台设备访问目标时，MCP 调用带明确的发起/目标设备 ID，权限检查与审计正确；
3. connector 网络端目标不可达时 UI 报正确一段；
4. connector 断开后现有活动连接取消、重新上线恢复新连接；
5. revoke 后尝试重连拒绝；
6. 两 connector 两个隔离网络，A 访问 B 目标失败；
7. 浏览器独立打开下载页，下载清单和返回连接管理导航正常；
8. 连接器扫描局域网只允许其 NIC 所属 CIDR，用户选中后才入库；
9. 旧 port-forward SSH 与 h2 客户端回归，既有 API 契约不变。

真实 OS/HAP/桌面客户端端到端如当前机器无法构建，则报告未验证平台，不以纯逻辑测试代替。

### 3.4 资源与工作区规则

- 先检查并发构建/测试，按 AGENTS 成本规则做包级验证；
- 新 Go 代码构建后用新二进制验证，不能拿旧 `clawbench`；
- 前端改完必须 `npm run build`；如果要更新 embed 或可分发二进制，再按项目流程走 `build.sh`；
- 用户工作区已有其它未提交改动，编辑和暂存都只碰本功能文件；不 stash/pop；不提交未经用户明确要求；
- 未跟踪的 `de_ws_hold.pid` 和其它已有改动必须原样保留，不把它们当本次产物清理；
- 设计/实施阶段结束不自动启动真实服务、不更改端口转发全局配置。

## 4. 文档同步

实施完成时按实际实现更新：

- `docs/spec/infra/proxy.md`：连接概念、映射兼容、扫描位置；
- `docs/spec/infra/ssh-tunnel.md`：connector 的安全边界和数据面；
- `docs/spec/client/desktop-client.md`、Android 与 Harmony 客户端规格（只在确实新增客户端消费能力时）；
- `docs/spec/api/` / `internal/api/openapi.yaml`；
- `docs/spec/database.md`（确认表最终结构后）；
- `docs/spec/README.md` 与 `docs/spec/.index.md` 索引摘要；
- 用户文档：下载页、配对、撤销、运行要求和故障定位。

不得先把尚未实现的行为写进规格并称为现状；计划文档是方案，规格文档只记已落地契约。

## 7. 当前实现进度（隔离工作树）

当前分支：`feat/connection-manager-mvp`，工作树：`/tmp/clawbench-connection-mvp`。主工作树未改动，未提交。

已落地并验证：

- **设备资源底座**：`device_networks` / `connection_devices` / `device_services`（服务按项目隔离）、稳定设备 ID、一次性 256-bit Bearer 凭据（仅存 SHA-256）、撤销 generation、心跳时间戳。在线状态以「存在已认证的命令通道」为准（心跳只记录最近联系）。
- **指定设备命令通道**：`/api/connections/device/ws`（Bearer 认证）注册到 broker；命令只发给该设备当前连接代次，重连取代旧连接，旧代次无法回包；撤销设备时立即断开活动通道。
- **一次性配对**：`/api/connections/pairing-codes`（登录态）签发 10 分钟单次码，`/api/connections/pair`（公开，凭码即凭证）换设备身份与凭据，码消费即作废。
- **指定设备探测**：`POST /api/connections/test` 在设备在线时经该设备 WS 派发 `probe`，由设备自己拨目标端口；设备离线时才退回服务端探测并在响应里用 `via` 标明来源。
- **指定设备扫描**：`POST /api/connections/scan` 只向指定设备派发 `scan`，设备用 `lanscan.ValidateCIDR` 校验网段是否属于本机网卡；不改派其他在线客户端。
- **连接器程序（Linux x86_64）**：`cmd/connector`（`pair` / `run` / `status` / `unpair` / `fingerprint`），仅处理 `probe` 与 `scan` 两种命令，凭据存 `~/.clawbench-connector/config.json`（0600，可用 `CLAWBENCH_CONNECTOR_CONFIG` 改路径）；收到 401 或证书指纹不符立即停止重连并提示重新配对。
- **自签名 HTTPS 指纹固定**：`GET /api/config/tls` 新增 `fingerprint`（叶证书 SHA-256，冒号大写）；`connector fingerprint --server https://…` 读取并打印，用户与设置页显示的指纹核对后用 `pair --fingerprint` 固定；之后 HTTP 与 WS 握手都按该指纹校验，不符返回 `errFingerprintMismatch` 并停止重连。未给指纹时按系统根证书正常校验（自签名会被拒绝，不静默信任）。
- **连接器下载页**：`/connector/` 纯 HTML，公开；`/api/connections/connector/release` 只列出真实存在的构建并给出 SHA256（查找固定位置：`{data-dir}/connector/` 或服务端可执行文件同目录），缺失时页面明确说明；下载按平台映射固定文件，不拼路径（表外平台名 / 磁盘没有的文件 / 带 `..` 的路径一律 404）。平台表 `connectorPlatforms`：linux-amd64、linux-arm64、windows-amd64、darwin-amd64、darwin-arm64；`build.sh` 交叉编译这四个平台（`GOOS/GOARCH`、`CGO_ENABLED=0`）。
- **桌面客户端设备身份**：`desktop/src/main/deviceChannel.ts` 以主进程持有凭据并维持 WS 通道，IPC 只暴露配对/状态/解除，凭据不回传渲染层；启动时已配对则自动重连；凭据记录所属服务端，切换服务端只连匹配的那个；HTTPS 只在用户已记住该证书指纹时按该指纹固定校验（`trustedFingerprintFor`），没有记忆就按默认校验。
- **安卓客户端设备身份**：`DeviceChannel.java`（`clawbench_device` 私有偏好存凭据，`pair`/`run`/`status`/`unpair` 走 MainActivity 的 JS 桥），仅处理 `probe` 与 `scan`，复用 `LanScan.scanJson` 扫描本机网段；收到 401 停止重连；只有用户已在登录流程里接受过该服务端证书（`trusted_cert_origins`）才放宽自签名校验。
- **鸿蒙客户端设备身份**：`DeviceChannelService.ets` + `Index.ets` 桥（`devicePair`/`deviceStatus`/`deviceUnpair`/`deviceReconnect` 已加入 bootstrap 方法清单），只连当前激活的服务端。
- **配对接口区分客户端类型**：`POST /api/connections/pair` 接受 `kind: connector | native`，桌面/安卓/鸿蒙配对时声明 `native`；未知值回落为 `connector`。
- **扫描并发闸门**：`deviceaccess.ScanGate` 全局最多 1 轮、每设备最多 1 轮，扫描进行中再次请求返回 409，不再叠加另一轮 256 并发探测。
- **审计**：`device_connection_events` 表 + `deviceaccess.RecordConnectionEvent` / `ListConnectionEvents`（`ListConnectionEventsFor` 可按设备筛选，`PruneConnectionEvents` 365 天保留期，`MaybePruneConnectionEvents` 6 小时节流入口）；探测、扫描、配对、撤销、设备命令通道上下线（`connect` / `disconnect`）各写一行（操作者、设备、服务、结果、一句详情，不含凭据或内容）；`GET /api/connections/events?limit=N[&device_id=]` 返回当前项目 + 实例级记录；面板底部「最近操作」区展示并可按设备筛选。审计表的 `action` CHECK 放宽（加 `connect`/`disconnect`）由 `widenDeviceConnectionEventsCheckIfNeeded` 启动时幂等重建（带数据行数守恒与索引重建）。
- **MCP**：新增 8 个设备/服务工具（`list_networks`、`list_devices`、`list_device_services`、`register_device_service`、`update_device_service`、`delete_device_service`、`scan_device_network`、`test_device_service`）；旧 7 个 `proxy` 工具语义未改。工具总数 80。
- **确认规则**：设备服务登记/删除、撤销设备、设备扫描需确认；只读与测试不弹。
- **界面**：新增“设备与服务”页签（网络 → 设备 → 服务），含本机配对区（仅原生宿主可见）；另有「添加连接器」区（选网络 → 生成一次性配对码 → 显示到期时间与 `clawbench-connector pair --server … --code …` 命令，并链接服务端托管的 `/connector/` 下载页）。浏览器自己不会被当成连接器配对。
- **下载页本地化**：`/connector/` 的文案全部走 `internal/i18n/locales/active.{en,zh}.yaml`（`ConnectionConnectorPage*` 键），按 `X-Locale` / `clawbench-locale` Cookie / `Accept-Language` 输出中文或英文；`<html lang>` 随之切换。页面里的下载清单/宽度提示等脚本字符串也由同一份语言表注入（`CONNECTOR_PAGE_TEXT`），不是写在 JS 里。
- **扫描错误本地化**：`internal/lanscan` 的 error 文本改为英文中性值（不再硬编码中文）；界面文案仍按 msgKey 走语言表（`LanScanNoClient` / `LanScanTimeout` / `LanScanShuttingDown`）。桌面 `lanScan.ts` 的错误改由 `labels.lanScanLabels(locale)` 提供（无 Electron store 时回落英文，单测不依赖 store）；安卓 `LanScan` 的扫描占用提示改走 `lan_scan_busy` 字符串资源（`MainActivity.userLangString`），`resolveScanCidr` 的抛出信息为英文中性值。Go/前端/安卓/桌面的硬编码 CJK 守卫现在全绿。

已验证（单测 + 真实进程端到端）：

- `go build ./...`、`go test ./internal/deviceaccess ./internal/confirm ./internal/mcpserver ./internal/archguard`；
- `go test ./internal/handler -run 'TestConnection|TestConnector|TestDeviceWS|TestRevokeDevice|TestOpenAPI|TestRegisteredRoutes'`；
- `go test ./internal/db -run 'TestInitDB|TestSchema'`；
- `cd web && npx vue-tsc --noEmit` 与 `npm run build`；
- 前端守卫测试（dock 清单/页签顺序/标题图标/连接面板契约/桌面通道契约/设备配对桥接封装）；
- `go test ./cmd/connector`（指纹固定、配置 0600、探测、未知命令拒绝）；
- 安卓：`./gradlew :app:compileDebugJavaWithJavac` 与 `:app:testDebugUnitTest --tests DeviceChannelTest --tests LanScanTest`（离线）；
- 鸿蒙：`node --test harmony/tests/lan-scan.test.mjs harmony/tests/device-channel.test.mjs`（静态守卫）；
- 桌面：`npx vitest run desktop/src/main/i18nGuard.test.ts desktop/src/main/lanScan.test.ts`；
- `git diff --check`；
- **真实端到端**（临时数据目录 + 独立端口）：创建网络 → 生成一次性配对码 → 真实连接器 `pair` → `run` 建立通道（列表 `online=true`）→ 登记服务 → `test` 返回 `via: "device"` 且可达 → 关掉目标端口后返回 `reachable:false`（由设备上报）→ 越界网段扫描被连接器拒绝 → 连接器自身网段扫描返回候选 → 停连接器后设备离线、扫描 409、`test` 回退服务端并标 `via:"server"` → 撤销设备后通道立即断开、凭据被拒、连接器停止重试 → 下载页/发行清单/下载文件 SHA256 与磁盘一致。

尚未完成（不宣称 MVP 已交付）：

1. **数据面**：已有经指定设备到已登记服务的**双向字节流**（`/api/connections/stream`，连接器侧实现拨号与双向泵；没有半关闭；桌面/安卓/鸿蒙设备通道未接 stream 帧）。仍无 SSH 终端、HTTP 代理或通用本地映射。
2. **连接器平台**：`build.sh` 能交叉编译五个平台（linux-amd64 / linux-arm64 / windows-amd64 / darwin-amd64 / darwin-arm64），但「已发布」取决于部署时把文件放进 `{data-dir}/connector/`（未放则下载页如实显示缺失）；自签名证书需要用户手工核对指纹后 `--fingerprint` 固定，尚无图形化的首次信任引导。桌面端对自签名服务端复用窗口里已记住的证书指纹（`trustedFingerprintFor`）做 pin，安卓只在用户接受过该服务端证书时放宽校验；鸿蒙尚未做同样处理（只有系统默认校验）。
3. **安卓与鸿蒙只有静态守卫/单测**：安卓已离线编译并跑过单测（`DeviceChannelTest`、`LanScanTest`），鸿蒙只有 Node 静态守卫（无真机/HAP 构建），未做真机配对验证；服务端 + 真实连接器（Linux）的端到端已验证。
4. 扫描结果在界面里可点选预填服务表单（按设备各自的草稿），也可勾选多个候选项后一次批量登记（新的扫描会清空旧勾选）；没有跨设备的批量扫描。
5. **连接器二进制未随发行打包**：下载页在未放置文件时如实显示“当前服务端没有提供可下载的连接器程序”。
6. 审计覆盖探测/扫描/配对/撤销/设备上下线，可按设备筛选（`?device_id=`），并有 365 天保留期清理（`deviceaccess.PruneConnectionEvents`，服务器 housekeeping 每轮调 `MaybePruneConnectionEvents` 节流 6 小时）。

## 5. 逐阶段验收门槛

- 阶段 0：用户确认关键架构与 scope；
- 阶段 1：真实版本 manifest 与下载路径有测试，页面在纯浏览器工作；
- 阶段 2：ACL 与 secret test 全绿；
- 阶段 3：协议流、资源限制、关闭和撤销测试通过；
- 阶段 4：至少一个真实目标平台可配对/重连/撤销，并报告其它平台构建状态；
- 阶段 5：目标授权、扫描范围、重复回调和结果挑选测试通过；
- 阶段 6：主面板、向导、下载页测试和前端 build 通过；
- 阶段 7：首个真实消费场景 E2E 通过，旧隧道回归通过。

如果任一阶段发现需要改变数据面/权限模型，暂停并更新设计文档；不能在原链路上无限补丁，也不能因为 UI demo 可点就跳过后端安全设计。

## 6. 推荐实施顺序摘要

```text
用户确认关键选择
  → 协议/威胁模型与图
  → 服务端托管下载页 + 发行 manifest
  → connector/network/target 存储和 API
  → 配对与 connector broker
  → 有界双向 TCP 数据面
  → 独立免安装 connector
  → connector 扫描和目标选择
  → 连接管理 UI 重排
  → 选定首个消费端集成
  → E2E / 多平台构建 / specs 同步
```

这个顺序避免先做一个漂亮下载页却没有真实发行物，也避免先在 UI 里把普通映射与 connector 通道混成一个不安全的 host/port 接口。
