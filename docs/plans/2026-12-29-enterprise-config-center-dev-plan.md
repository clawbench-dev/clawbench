# 企业配置中心与启动配置同步 · 开发实施文档

日期：2026-12-29
配套设计文档：[2026-12-29-enterprise-config-center-design.md](2026-12-29-enterprise-config-center-design.md)
端到端测试用例：[2026-12-29-enterprise-config-center-e2e.md](2026-12-29-enterprise-config-center-e2e.md)

本文写「具体改哪些文件、怎么改、按什么顺序做」。只涉及两个仓库：`clawbench`（员工端）和 `clawbench-fleet`（机队，含配置中心角色）。

---

## 0. 分工与总顺序

| 仓库 | 要做什么 |
|---|---|
| `clawbench-fleet` | 新增独立的「企业配置中心」模块（配置存储/发布/回滚、公开拉取接口、用户级配置、管理界面）；设置里加三个字段；纳管节点时注入启动参数；把旧的「统一配置下发」企业项和市场注入迁走 |
| `clawbench` | 启动参数 `--config-center`、启动拉取（从未同步过时失败拒绝启动，已同步过则沿用本地配置继续启动）、合并写入（本机字段保护）、设置页「立即同步」接口与界面、登录后拉用户配置；复用现有 OIDC 登录，不实现 OIDC/LDAP |

实施顺序建议：**机队配置中心模块 → ClawBench 启动拉取 → 机队设置与注入 + 旧功能迁移 → ClawBench 手动同步界面 → 用户级配置**。

OIDC 由外部独立服务提供，两个仓库都**不实现** OIDC 服务端，也不实现 LDAP 转发；机队只负责把 OIDC 参数存起来、随配置下发。

---

## 1. 机队侧（clawbench-fleet）

### 1.1 新增独立包 `internal/configcenter`

按项目惯例新功能开新包，不往 `internal/fleet` 里堆，也不引用租户表。

新增文件：

- `internal/domain/configcenter.go`
  - `ConfigCenterBootstrap { Version int; UpdatedAt string; Config map[string]any }`
  - `ConfigCenterVersion { Version int; PublishedAt, PublishedBy, Note string; Config map[string]any }`
  - `UserConfig { Identity string; Config map[string]any; UpdatedAt string }`
- `internal/store/configcenter.go`（建表放在现有迁移流程里，沿用 store 的建表方式）
  - `config_center_draft(id INTEGER PRIMARY KEY CHECK(id=1), config_json TEXT, updated_at TEXT)`
  - `config_center_versions(id INTEGER PRIMARY KEY AUTOINCREMENT, version INTEGER UNIQUE, config_json TEXT, published_at TEXT, published_by TEXT, note TEXT)`
  - `config_center_user_configs(identity TEXT PRIMARY KEY, config_json TEXT, updated_at TEXT)`
  - 方法：`LoadConfigCenterDraft` / `SaveConfigCenterDraft` / `InsertConfigCenterVersion` / `LatestConfigCenterVersion` / `ListConfigCenterVersions` / `LoadUserConfig` / `SaveUserConfig` / `DeleteUserConfig`
- `internal/configcenter/service.go`
  - `Service` 持有 `*store.Store`；不依赖 `fleet.Service`。
  - 方法：`Draft()` / `SaveDraft(cfg)` / `Publish(actor, note)`（版本号自增） / `Current()` / `Versions()` / `Rollback(version, actor)`（复制旧版本内容为新版本发布） / `UserConfig(identity)` / `SetUserConfig(identity, cfg)`。
- `internal/configcenter/validate.go`
  - 禁止的键：`port`、`host`、`password`、`tls.cert_dir`、`port_forward` 整段、`config_center` 整段、`auth.enterprise.identity` 整段（与 ClawBench 的保护清单保持一致，见 2.1）。
  - 键名格式校验沿用现有 `configKeyRe` 的思路；值必须是可解析的 YAML/JSON 结构（允许对象、数组、标量）。
  - 额外做「已知顶层键」白名单校验（`auth`、`markets`、`tts`、`stt`、`helper_model`、`summarize`、`chat`、`mcp` 等），防止写错键导致所有节点启动失败。白名单放 `validate.go` 一处，新增配置项时同步更新。
  - 配置以**嵌套对象**存储（`map[string]any`），不用旧的「点号扁平键值」形式——因为市场源是数组，扁平键值表达不了。

### 1.2 HTTP 接口

新增 `internal/httpapi/configcenter_handlers.go`，在 `internal/httpapi/server.go` 的 `routes()` 注册：

**公开接口（不套 `s.protected`，与现有 `/market/...` 一样）**

| 方法 | 路径 | 行为 |
|---|---|---|
| GET | `/api/config-center/bootstrap` | 返回最新已发布版本 `{version, updated_at, config}`；没发布过返回 404 |
| GET | `/api/config-center/users/{identity}/config` | 返回该用户配置；没有专属配置返回 `{config:{}}`（或 404，ClawBench 两种都当「无配置」） |

**管理接口（套 `s.protected`）**

| 方法 | 路径 | 行为 |
|---|---|---|
| GET | `/api/config-center/admin/draft` | 读草稿 |
| PUT | `/api/config-center/admin/draft` | 存草稿（校验） |
| POST | `/api/config-center/admin/publish` | 发布新版本，写审计 `configcenter.publish` |
| GET | `/api/config-center/admin/versions` | 版本列表 |
| POST | `/api/config-center/admin/versions/{version}/rollback` | 回滚（以旧内容发新版本） |
| GET | `/api/config-center/admin/users` | 用户配置列表 |
| PUT | `/api/config-center/admin/users/{identity}` | 保存某用户配置 |
| DELETE | `/api/config-center/admin/users/{identity}` | 删除某用户配置（回落到默认） |

同时提供 `GET /api/config-center/admin/meta` 返回本机是否开启配置中心、对外地址，供前端显示。

### 1.3 设置字段

`internal/domain/domain.go` 的 `Settings` 增加：

```go
HostConfigCenter        bool   `json:"host_config_center"`
ConfigCenterPublicURL   string `json:"config_center_public_url"`
TenantConfigCenterURL   string `json:"tenant_config_center_url"`
```

- `internal/fleet/service.go` 的设置校验里补规则：
  - `HostConfigCenter=true` 时 `ConfigCenterPublicURL` 必填、必须是 http/https 且主机不能是 `127.0.0.1`/`localhost`/`::1`。
  - `TenantConfigCenterURL` 非空时同样校验格式，不能是回环地址。
  - 若 `HostConfigCenter=true` 且 `TenantConfigCenterURL` 为空，下发时用 `ConfigCenterPublicURL`。
- `internal/httpapi/misc_handlers.go` 的 `handleGetSettings` 里补充配置中心状态（是否开启、当前发布版本号），供设置页显示。
- 设置页：`web/src/views/settings/groups.ts` 新增一个分组（或并入现有分组），加这三个字段的界面与校验提示；`state.ts` 保存逻辑按现有 `fields` 机制接上。

### 1.4 纳管节点注入启动参数

`internal/fleet/service.go`：

- `unitContent(t)` 的 `ExecStart` 在现有参数后追加 `--config-center <地址>`（地址取 `TenantConfigCenterURL`，为空则取 `ConfigCenterPublicURL`（仅本机开启配置中心时）；都为空则不加，保持现状）。
- 设置里改了配置中心地址后，需要把已有纳管节点的 systemd 单元重写并重启：复用现有「批量任务」机制加一个动作（类似 `ApplyTenantConfigAsync`），重写 `unitContent` 并重启运行中的节点。
- 纳管老实例（`adopt.go`）：纳管时若已配置地址，也重写一次单元并重启，让老实例带上参数。
- 测试：`internal/fleet/unit_test.go` 补单元内容含/不含 `--config-center` 的断言；`adopt_test.go` 补纳管后参数注入。

### 1.5 旧功能迁移

1. **统一配置下发**（`internal/fleet/service.go` 的 `writeTenantConfig` / `configsync.go` / `web/src/views/settings/ConfigGroup.vue`）
   - `writeTenantConfig` 不再调用 `applyTenantConfigEntries`（企业项不再由机队写）。
   - 升级时做一次性迁移：把 `LoadTenantConfig()` 里已保存的条目转成嵌套对象，写入配置中心草稿（仅当草稿为空且本机开启配置中心时），随后清空旧的 `tenant_config` 设置行。
   - 设置页「统一配置」分组下线或改成「去企业配置中心」入口（若本机未开启配置中心则提示去对应机队）。
   - `reservedConfigKeys` 保留用于本机字段写入保护，并补充 `config_center.*`。
2. **市场地址注入**（`internal/fleet/market.go` 的 `applyMarketSources`）
   - 从 `writeTenantConfig` 中移除调用。
   - 改为在配置中心生成 `bootstrap` 响应时合并机队自己托管的三个市场源到 `markets` 里（复用 `MarketSourceURLs`/`MarketSourceTypes`，等价于原逻辑），只有本机开启配置中心时合并。外部节点拉到同一份配置也能看到企业市场。
   - 测试：更新 `internal/fleet/service_test.go`、`cert_test.go`、`market_test.go`、`configsync_test.go` 中关于旧行为的断言。

### 1.6 企业登录参数（只存不发，不做登录）

配置中心管理界面的企业配置里提供「企业登录（OIDC）」表单区块，编辑并下发以下键：

- `auth.enterprise.enabled`、`auth.enterprise.kind`（`oidc`）、`auth.enterprise.default`
- `auth.enterprise.oidc.issuer`、`client_id`、`client_secret`、`scopes`、`redirect_url`、`claim_*`

不写任何 OIDC 服务端代码、不写 LDAP 代码。`redirect_url` 建议默认留空（由 ClawBench 按请求地址自动推导），否则多节点地址不同会与外部 OIDC 服务登记的回调地址不一致；这一点在表单说明里提示。

### 1.7 测试清单（机队）

- `internal/store/configcenter_test.go`：草稿/发布/版本/回滚/用户配置读写。
- `internal/configcenter/validate_test.go`：拒绝本机字段、拒绝未知顶层键、接受合法配置。
- `internal/httpapi/configcenter_handlers_test.go`：公开接口无需登录；发布后 `bootstrap` 返回新版本；管理接口需登录；未发布返回 404。
- `internal/httpapi/integration_configcenter_test.go`：创建租户 → systemd 单元含 `--config-center`；改配置中心地址 → 单元更新。
- 迁移测试：旧 `tenant_config` 迁移进草稿；`writeTenantConfig` 不再写 `markets` 和统一配置项。

---

## 2. ClawBench 侧

### 2.1 新增 `internal/configcenter` 包（纯逻辑，可单测）

- `client.go`
  - `FetchBootstrap(ctx, baseURL string, timeout time.Duration) (Bootstrap, error)`：`GET <base>/api/config-center/bootstrap`，默认 10 秒超时，非 200 或解析失败返回带原因的 error。
  - `FetchUserConfig(ctx, baseURL, identity string) (map[string]any, error)`。
- `merge.go`
  - `ProtectedPaths()`：`port`、`host`、`password`、`tls.cert_dir`、`port_forward`、`config_center`、`auth.enterprise.identity`（整段）。与机队校验清单保持一致，两边各有一份，改时一起改。
  - `Merge(local, remote map[string]any) (merged map[string]any, changed bool, err error)`：
    - 深度合并：对象逐层合并，数组和标量整体替换；远程出现的键覆盖本地同名键。
    - 命中保护路径的键直接跳过。
    - 返回合并结果和是否有变化。
  - `Validate(merged map[string]any) error`：用 `yaml.v3` 的 `KnownFields(true)` 解到 `model.Config`，拒绝未知字段和类型不对的值（防止坏配置让服务起不来）。
  - `ToPatch(remote map[string]any) map[string]any`：转成 `serveConfigPatch` 能吃的 patch（去掉保护路径）。
- `merge_test.go`、`validate_test.go`：保护路径不被覆盖、深层合并保留 `auth.enterprise.identity`、未知键报错、数组整体替换。

### 2.2 配置结构与启动参数

- `internal/model/config.go`
  - 新增 `ConfigCenterConfig { URL string yaml:"url"; LastSyncAt string yaml:"last_sync_at"; LastVersion int yaml:"last_version"; LastError string yaml:"last_error" }`，挂到 `Config` 的 `config_center` 字段。
  - 在配置字段说明/保护清单里把 `config_center` 标为本机字段。
- `cmd/server/main.go`
  - 解析 `--config-center <地址>`（与现有 `--port` 等同样的手动循环解析），帮助文本里加一行。
  - 启动顺序（在现有「读 config.yaml → cfgmigrate 清理」之后、`ApplyDefaults`/`ConfigInstance` 之前插入）：
    1. 取地址：命令行参数 > 本地 `config_center.url`。
    2. 地址非空：调用 `configcenter.FetchBootstrap`；失败（网络错误/超时/非 200/解析失败）打印原因到 stderr，`os.Exit(1)`。
    3. 合并到 `rawConfigMap`：`Merge` + 校验；把 `config_center.url`、`last_sync_at`、`last_version` 写入本机字段。
    4. 重新 marshal，解成 `model.Config`，继续原有 `ApplyDefaults` / `pluginconfig.ApplyDefaults` / `model.ConfigInstance = cfg`。
    5. 有变化时用 `cfgwrite.WriteRaw` 写回（带文件锁，见 2.3）。
  - 不在后台起定时任务。
- 注意：拉取必须在任何读取配置的业务初始化之前；现有 `bootmigrate` 和文件锁之后、配置解析处即可。

### 2.3 跨进程文件锁

`internal/cfgwrite/cfgwrite.go`：

- 在 `Patch` / `WriteRaw` 里，除现有的进程内 `Mu` 外，再加一把文件锁 `<configDir>/.config.lock`（`flock`），拿锁后再读-改-写、释放。
- 机队 `writeTenantConfig` 写同一个文件时也使用同一把锁文件（`internal/fleet/service.go` 或抽个 helper），避免机队改端口/密码与 ClawBench 写配置并发时丢字段。
- 测试：`cfgwrite_test.go` 补锁文件创建/释放、并发写不丢键。

### 2.4 手动同步接口与热更新

- `internal/handler/config_center.go`（新文件）
  - `GET /api/config-center`：返回 `{url, last_sync_at, last_version, last_error}`（读 `ConfigInstance.ConfigCenter`）。
  - `POST /api/config-center`：
    1. 地址为空返回 400（提示未配置配置中心）。
    2. 加 `configMutex`，调 `FetchBootstrap`；失败返回 502/400 并带原因，不改本地。
    3. `Merge` + `Validate`；无变化返回 `{changed:false}`。
    4. 写盘（`writeConfigYAML(patch)`，patch 只含远程非保护键 + `config_center.last_*`）。
    5. 应用内存并热更新：复用 `serveConfigPatch` 的同一套逻辑（见下）。
    6. 返回 `{changed:true, version, last_sync_at}`。
- **重构 `internal/handler/settings.go`**：把 `serveConfigPatch` 中「`applyConfigPatch` → `PublishMCPSnapshot` → `PublishCompactionSnapshot` → `writeConfigYAML` → `applyHotReloadGlobals` → 失败回滚」抽成内部函数（如 `applyAndPersistPatch(patch map[string]any) error`），`serveConfigPatch` 和 `sync` 都调它，避免两套逻辑漂移。
- 路由注册在 `internal/handler/handler.go` 的 `RegisterRoutes`，鉴权按现有设置类接口套登录中间件。
- 同步更新 `internal/api/openapi.yaml`（路径、方法、鉴权与 handler 一致；`openapi_drift_test.go` 会校验）。

### 2.5 设置页界面

- 新增 `web/src/components/settings/ConfigCenterSetting.vue`：显示配置中心地址、上次同步时间、版本号、上次错误（如有），一个「立即同步」按钮；点击后调 `POST /api/config-center`，成功/无变化/失败分别 toast。
- 挂到设置页：按 `settings-page-items` 的做法登记到 `settingsFieldMap.ts`、对应分组、i18n 文案、`docs/user-guide/configuration.md` 及守卫测试。
- 不需要在界面里编辑企业配置本身（那在机队配置中心里改）。

### 2.6 登录后用户级配置

- `internal/handler/auth_enterprise.go`：OIDC 回调成功、调用 `persistEnterpriseIdentity(identity)` 之后（约 413 行处）加：
  - 若 `ConfigInstance.ConfigCenter.URL != ""`：按身份键（优先 `employee_id`，其次 `username`，再其次 `email`）调 `configcenter.FetchUserConfig`（短超时，如 3 秒）。
  - 取到后走 `Merge` + `Validate` + 同一套热更新函数应用；**只改内存，不写回 `config.yaml`**（避免把 A 用户的配置持久化给下一个登录的 B 用户）。
  - 失败只记日志，不影响登录成功；下次登录再取。
- 已知边界（写进注释）：ClawBench 目前是单身份快照，按「当前登录身份」覆盖；多用户并存不在本期。

### 2.7 测试清单（ClawBench）

- `internal/configcenter/*_test.go`：拉取超时/非 200/坏 JSON、合并与保护路径、未知键拒绝、patch 生成。
- 启动拉取：把「拉取 + 合并 + 校验」抽成可测函数，用 `httptest` 起假配置中心，验证成功写入、失败返回错误（main 据此退出）、本机字段不被覆盖。
- `internal/handler/config_center_test.go`：status/sync 接口；同步失败不改本地；成功走热更新（断言 `ConfigInstance` 字段变化）；同步后 `config.yaml` 内容正确。
- `internal/handler/auth_enterprise_test.go`：OIDC 回调后按身份拉用户配置并应用；拉取失败不影响登录。
- 前端：`ConfigCenterSetting` 组件测试（按钮调用、成功/失败提示）。
- 联调：起独立机队实例（临时数据目录 + 非 30000 端口）和独立 ClawBench 实例（临时 `--data-dir` + 非 20000 端口），真实走一遍：发布配置 → 启动拉取 → 失败拒绝启动 → 手动同步 → 外部 OIDC 登录后拉用户配置；界面用 Playwright 截图确认。

---

## 3. 联调与发布顺序

1. 机队先上配置中心模块（本机可先不开启，不影响现有租户管理）。
2. ClawBench 上新版本（支持 `--config-center`；不填参数时行为不变）。
3. 在选定的一台机队开启配置中心，填对外地址；发布第一版企业配置（含外部 OIDC 参数、市场、模型、语音等）。
4. 各台机队设置「给纳管节点下发的配置中心地址」指向它，并执行一次「重写单元并重启」使已有节点带上参数；之后新建/纳管节点自动带上。
5. 确认旧「统一配置下发」里的企业项已迁入配置中心，市场注入已切到配置中心响应里。

## 4. 风险与注意

- **两份保护清单要同步**：机队校验侧和 ClawBench 合并侧各自维护保护字段清单，新增本机字段时两处一起改。
- **坏配置会让全员起不来**：机队发布前做键白名单/类型校验；发布后先拿一台试点再推广；保留回滚。
- **并发写 `config.yaml`**：机队和 ClawBench 都改同一文件，必须共用文件锁；机队只写本机字段，ClawBench 只写企业字段。
- **OIDC 回调地址**：多节点域名不同时，`redirect_url` 留空由节点自行推导，外部 OIDC 服务需允许对应回调；否则只能配固定地址（仅适用于单地址反代场景）。
- **无鉴权**：拉取接口按约定不鉴权，配置中心端口只在内网开放或走 HTTPS。
