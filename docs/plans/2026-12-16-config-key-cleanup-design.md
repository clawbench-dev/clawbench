# 配置项旧名清洗方案（升级时一次洗净）

日期：2026-12-16

## 目标

代码里不再有任何「旧配置项名字」的兼容分支；升级时由启动流程一次性把 `config.yaml` 洗干净到当前目标写法。之后读配置的代码只认一种名字，写配置的代码只写一种名字。

## 现状（已核对代码）

兼容逻辑分散在两条路上，缺一个统一的「升级时清洗」动作：

- **读路径**（加载时在内存里搬旧值）：`chat.user_nickname`、扁平 `stt.*`、`ai_summary`、`self_improve.provider_id/.model`、`tls.cert_file`、`rag.ollama_*`、`skills.dir`、`helper_model.api/format` 兜底、`webdav.username` 强制覆盖、`dingtalk/feishu.enabled` 从 `push_mode` 推导、`port_forward.enabled` 恒为 true、forge 主机名规范化。
- **写路径**（用户保存设置时才删旧键）：`internal/cfgwrite/cfgwrite.go:139-159` 六个清理函数。
- **只收不用**（白名单/结构体里留着，只为老客户端不报 400）：`session.archive_retention_*`、`rag.retention_days`、`tts.tts_model`、`tts.format`、`tls.enabled`、`tls.key_file`。
- **值归一**：`summarize.tts_backend` 的旧 agent 值、`port_forward.transport: both`、未知的 `helper_model.tasks` 场景名、`meeting.language` / `usage_meter.cycle_mode` 非法值。

**关键缺口**：启动时没有任何地方回写 `config.yaml`（`cmd/server/main.go` 里没有一处 `cfgwrite` 调用）。所以升级后只要用户不打开设置页保存一次，磁盘上仍是旧键；而 `rag.ollama_*`、`skills.dir`、`tls.*`、`tts.tts_model/format`、`webdav.username`、`dingtalk/feishu.enabled`、`port_forward.enabled` 连清理函数都没有，会永久留着。

## 设计

### 1. 版本标记

`config.yaml` 顶层加一个整数字段 `config_version`（当前值 `2`）。含义：这个文件已经按当前版规则清洗过。

- 没有这个键 → 视作版本 0，启动时跑一次清洗，清洗后写回并置 `config_version: 2`。
- 已有 `config_version: 2` → 跳过清洗，不再做任何旧名判断。
- 以后再有改名，版本号加一，加一段新清洗。

> 对应数据库那边已有的 `schema_migrations` 台账（`internal/db/schema_init.go:173`），是同一个思路。

**已定**：记号放 `config.yaml` 顶层（跟配置一起走，不会出现配置和记号不同步）。

**版本 1**（2026-12-16 首次上线）：旧名搬迁 + 废弃键删除 —— `chat.user_nickname`→`user.nickname`、扁平 `stt.*`→按引擎段、`ai_summary`→`helper_model`、`self_improve.provider_id/.model`→`helper_model.tasks.self_improve`、`tls.cert_file`→`cert_dir`、`rag.ollama_*`→`base_url/model`、`skills.dir`→`dirs`、`summarize.tts_backend` 旧 agent 值；删除 `tls.enabled/key_file`、`tts.tts_model/format`、`session.archive_retention_*`、`rag.retention_days`、`helper_model.api/format/tasks_cleared`、`webdav.username`、`dingtalk/feishu.enabled`、`port_forward.enabled`、`port_forward.transport: both`→`h2`、未知的 `helper_model.tasks` 场景名、forge 主机名规范化。

**版本 2**（2026-12-16 追加）：清掉「整块都不认识」的残渣 —— 删除 `summarize` 下的旧端点键（`api`/`model`/`backend`/`tts_api`/`tts_model`，空的 `summarize` 整段删除）、`appearance` 的旧壁纸键（`panel_opacity`/`wallpaper_enabled`/`wallpaper_file`/`wallpaper_mode`/`local.selected`/`bing.enabled`/`bing.mkt`）、`rag.enabled`、废弃整段 `proxy`/`ssh`/`frp`/`notification`/`log_dir`、以及 `skills.enabled`。

### 2. 清洗动作

新包 `internal/cfgmigrate`（不塞进 `model` 或 `cfgwrite`，按 AGENTS.md「新功能默认开新包」）。入口一个函数：

```
func Clean(raw map[string]any) (changed bool)
```

只对「读出来的原始 YAML map」动手，做三类事：

1. **搬旧名**：`chat.user_nickname` → `user.nickname`；扁平 `stt.*` → `stt.vllm/doubao/alibaba.*`；`ai_summary` → `helper_model`；`self_improve.provider_id/.model` → `helper_model.tasks.self_improve`；`tls.cert_file` → `tls.cert_dir`；`rag.ollama_base_url/model` → `rag.base_url/model`；`skills.dir` → `skills.dirs`。
2. **删废弃键**：上面所有搬完的旧键 + `session.archive_retention_enabled/days`、`rag.retention_days`、`tts.tts_model`、`tts.format`、`tls.enabled`、`tls.key_file`、`helper_model.tasks_cleared`、`helper_model.api/format`（`provider_id` 为空时）、`webdav.username`（强制回 `clawbench`）、`port_forward.enabled`（恒 true）、`dingtalk.enabled` / `feishu.enabled`（从 `push_mode` 推导后删）。
3. **值归一**：`summarize.tts_backend` 的旧 agent 值 → `simple`；`port_forward.transport: both` → `h2`；`helper_model.tasks` 里不认识的场景名删掉；`meeting.language` / `usage_meter.cycle_mode` 非法值 → 默认。

搬旧名时的「新值优先」规则沿用现有代码：新旧都在就用新值，旧键删掉。

### 3. 启动流程接在哪

在 `cmd/server/main.go` 的配置加载段之后、`ApplyDefaults` 之前（现在 `MigrateLegacySTT` 那几行的位置），替换成：

```
if !cfgmigrate.IsClean(rawConfigMap) {
    if cfgmigrate.Clean(rawConfigMap) { 写回 config.yaml（带 config_version: 当前版本） }
    // 再 yaml.Marshal 一遍给类型化解析，读到的就是新名字
}
```

写回走 `cfgwrite` 现有的原子写（临时文件 + rename、0600、备份 `.bak`），新增一个 `cfgwrite.WriteRaw(raw)`，不合并、整文件写。

**已定**：清洗失败不阻塞启动——记一条 `slog.Warn`，继续用内存里的配置跑（和现在迁移失败的行为一致）。

### 4. 删掉哪些兼容代码

清洗落地后，读路径的兼容分支全部删掉，只留清洗包：

- `internal/model/stt_migrate.go` 的 `MigrateLegacySTT` / `DropLegacySTTKeys`（`legacySTTValues` 整块）
- `internal/model/helper_model_migrate.go` 的 `MigrateLegacyHelperModel` / `DropLegacyHelperModelKey` / `DropLegacyHelperModelEndpoint`
- `internal/model/selfimprove_model_migrate.go` 的 `MigrateLegacySelfImproveModel` / `DropLegacySelfImproveModelKeys` / `DropUnknownHelperModelTasks`
- `cmd/server/main.go:1002-1056` 的 `legacyUserNickname` 与三个 `MigrateLegacy*` 调用
- `internal/model/defaults.go` 里 `tls.cert_file`、`rag.ollama_*`、`skills.LegacyDir`、`dingtalk/feishu.enabled`、`port_forward.Enabled`、forge 主机名规范化
- `internal/model/config.go` 里 `TLS.Enabled/CertFile/KeyFile`、`RAG.OllamaBaseURL/OllamaModel/RetentionDays`、`Session.ArchiveRetention*`、`TTS.TTSModel/Format`、`Skills.LegacyDir`、`HelperModel.API/Format`
- `internal/model/ai_summary.go:46-49` 的 api/format 兜底
- `internal/plugin/config/webdav.go:164, 224` 的 username 强制覆盖
- `internal/handler/settings.go` 的废弃键白名单条目与 `tts.tts_model/format` 的读回
- `internal/handler/config_test_connectivity.go:249` 的老形状分支
- `internal/cfgwrite/cfgwrite.go:139-217` 的六个清理函数（搬进清洗包）
- `internal/model/port_forward.go` 的 `TransportBoth`

### 5. 不动的东西

- **HTTP 接口形状**：`/api/config` 的字段名不变。**已定**：老客户端 PATCH 废弃键直接 400（白名单条目、结构体字段一并删掉，不为了老客户端保留）。
- **前端 localStorage 旧键**（`useSettingsConfig.ts` 的 `migrateLegacyKeys`/`legacyKeys`、`panelState.ts` 的 `LEGACY_GLOBAL_KEYS`）：不是 config.yaml，另排期。
- **桌面/Android 的旧键**（`embeddedServerPort`、`session_cookie`、`skip_version_mismatch`）：另排期。

### 6. 这个体系覆盖不到、仍需保留的兼容

`config_version` 清洗只管 **config.yaml 里的配置项名字**。下面几类不是配置项名字，清洗碰不到，仍然需要各自的兼容逻辑：

- **数据库里已有的旧数据**：老行、老 JSON 字段（如 `context_state` 的形状、会话配置项的旧键）。数据库有自己的 `schema_migrations` 台账，与 `config_version` 是两套。
- **已经写进历史的聊天内容**：老消息里仍是旧的 `<ask-question>` 标签、旧的工具事件文案——重写历史消息风险太大，解析端保留旧格式识别。
- **活着的客户端**：已安装的桌面壳 / Android 壳从服务端加载前端，旧壳配新服务端是一个真实存在的窗口（`internal/version/client_protocol.txt` 那套协议号就是管这个的），旧端点的别名仍要留。
- **外部工具与外部集成**：第三方 CLI/ACP 后端自己的字段差异（如 CodeBuddy 的 `--mcp-config`）、外部系统发进来的数据（webhook、邮件、分享链接、导出文件）。
- **降级**：新版本写出的 `config_version: <当前版本>` 和清洗后的新键，老版本二进制不认识会静默忽略——也就是「降级会丢设置」。这是选择「只认一种名字」的代价，需默认接受（不支持降级）。
- **不是兼容的默认值兜底**：缺字段时填默认值、零值判断这类属于健壮性，不是旧名兼容，保留。

## 已拍板的三件事

1. **老客户端 PATCH 废弃键**：直接 400。
2. **`config_version` 放哪**：`config.yaml` 顶层。
3. **清洗失败的策略**：记 warn、继续启动。

## 复核后还能再优化的点（2026-12-16）

按「能不能更省事」分了七类，动手时一起处理：

**A. 没人读的字段，不需要「搬」，只需要「删」**
`tls.enabled`、`tls.key_file`、`tts.tts_model`、`tts.format`、`session.archive_retention_enabled/days`、`rag.retention_days` —— 全代码没有任何消费者，只占着结构体字段、两处白名单、GET 响应回显（`settings.go:651/1799-1800`）、PATCH 赋值（`3785-3788`）、`validTTSFormats` 校验（`2998`）、前端 `serverDefaults` 的 `'tts.format': ''`（`useSettingsConfig.ts:901`）和没人用的 i18n `ttsModel`。这些可以立刻删字段+删白名单+删校验；旧 config.yaml 里的键由清洗「删」一遍即可，不需要值迁移。

**B. 同一份旧键清单写了两遍**
`stt_migrate.go:64` 的 `legacySTTKeys`（删）与 `257-271` 的 `newLegacySTTValues`（读）是两份手写清单，加一个旧键要改两处，漏改的表现是「读到了删不掉」或「删掉了没搬」。清洗包里应只写一份表，读/删都从它派生。`settings.go:69` 的 `hotReloadFields` 与 `1364` 的 `PatchableConfigPaths` 也重复登记了同一批废弃键。

**C. 每次启动都跑的迁移，改成只跑一次**
`MigrateLegacySTT` / `MigrateLegacyHelperModel` / `MigrateLegacySelfImproveModel` / `DropUnknownHelperModelTasks` / `chat.user_nickname` / `rag.ollama_*` / `skills.LegacyDir` / `tls.cert_file` / `summarize.tts_backend` 旧值 / `webdav.username` 覆盖 / `normalizeForgeCredentialKeys`（`defaults.go:821`）—— 现在每次启动都解析 raw map 判断。有了版本号后只在版本 0 时跑一次。注意：`NormalizeForgeHost` 在**写入**期的规范化不是兼容，是日常逻辑，保留。

**D. 读写两头都做，出现两个真相**
- `dingtalk.enabled` / `feishu.enabled`：加载时从 `push_mode` 推导（`defaults.go:711-713`），PATCH 又允许直接改（`settings.go:4135/4159`）——改完到下次重启会被推回去。清洗后删字段和 PATCH 分支，只留 `push_mode`。
- `port_forward.enabled`：恒 true，白名单还收、`applyConfigPatch` 还钉回 true（`3987`）。
- `webdav.username`：加载和 PATCH 都强制覆盖（`webdav.go:164/224`），字段还在 GET 里返回（`settings.go:1990`）。清洗一次后可直接删字段。

**E. 前端 localStorage 的迁移只搬不删**
`useSettingsConfig.ts:73` 的 `migrateLegacyKeys()` 只写新键不删旧键，`setLocalConfig` 还继续双写旧键（`766-776`），11 个旧键会一直留着。`panelState.ts:664` 的做法才对（写成功才删旧键）。另外 `terminalFontUtils.ts` 的 `loadFontSize`/`applyFontSize` 和 `fileManager.ts` 的 `loadViewMode`/`saveViewMode` 直接读写旧键，但查下来只被测试调用、生产没人用，是死代码，直接删。
`web/index.html:42` 与 `web/share.html:44` 两份几乎一样的主题引导脚本都在读旧 `theme` 键、迁移 `light`/`dark`、删 `clawbench-settings-accentColor`，重复且都只搬不删。
桌面 `localServer.ts:518` 的 `adoptLegacyEmbeddedEntry` 搬完不删旧信号；`EMBEDDED_PORT_KEY` 本身还在写（不是旧键），旧的是 `servers` 里那一行。Android `BrowserSessionCredentials.java:53-57` 回退读 `session_cookie` 但从不删（`MainActivity.java:542/564` 的 `skip_version_mismatch`、`__qr__` 是一次性删的，做法正确）。

**F. 文档/注释还在教人用旧名**
`docs/user-guide/session.md:41`、`TTS.md:51/52/216/235/258`、`FAQ.md:27` 仍写 `ai_summary.*`（该名字已不存在）；`settings.go:1484` 与 `portForwardUtils.ts:64` 的注释说 transport「钉到 both」，代码早钉到 h2；`docs/spec/features/model-providers.md:207` 与 `openapi.yaml:2404` 还在描述 `helper_model.api` 旧回退。`config_reference_test.go:30-49` 的豁免表 10 条全是给旧字段开的口子，字段删掉后应一并瘦身（测试会校验豁免项必须指向真实字段）。

**G. `helper_model.api` / `format` 可彻底收掉**
现在是一条「只在没绑 provider 时才读」的平行路径（`ai_summary.go:46-49`、`defaults.go:475`、`config_test_connectivity.go:249`、`settings.go:4027`、`DropLegacyHelperModelEndpoint`）。可选：清洗时把它转成 `providers` 表一行并绑 `provider_id`（跨 config→DB 迁移，风险略高），之后这几处全删；不转就保留回退。

**别误删的一类**：缺字段填默认、零值 vs 显式 false（presence map）、`meeting.language` / `usage_meter.cycle_mode` 对非法值的收敛、`NormalizeForgeHost` 写入期规范化、`validateHelperModelTasks` 拒绝未知场景 —— 这些是健壮性/校验，不是旧名兼容。

## 验证

- 新包 `internal/cfgmigrate` 的单元测试：每种旧名各一条，覆盖「只有旧名」「新旧都有」「只有新名」「都没有」四种情况。
- 写一份「升级前 / 升级后」的 config.yaml 对照测试：喂一份塞满旧键的文件，跑清洗，断言产物只有新名且带当前 `config_version`。
- 删掉读路径兼容后，现有 `stt_migrate_test.go`、`helper_model_migrate_test.go`、`selfimprove_model_migrate_test.go`、`settings_persist_test.go` 的旧键用例迁到清洗包测试。
- 变异验证：临时把清洗包某一条规则注释掉，确认对应测试变红。

---

## 版本号策略与硬约束（2026-12-16 追加，防遗忘）

### 策略（以后每次改配置字段名都照这个顺序）

1. **改字段名 / 删字段前**，先在 `internal/cfgmigrate/cfgmigrate.go` 的 `Clean` 里加一条规则：把旧名搬走，或把废弃键删掉。
2. **把 `ConfigVersion` 加一**，并在它上面的注释里写清这一版洗了什么。
3. **更新快照**：`GEN_CONFIG_SNAPSHOT=1 go test ./internal/cfgmigrate/ -run TestConfigKeysSnapshot_Generator`（生成器会拒绝「键变了但版本号没升」的情况，绕不过去）。
4. **同步文档**：`docs/user-guide/configuration.md` 里 `config_version` 那一行的默认值改成新版本号。

### 硬约束：`internal/cfgmigrate/config_keys_test.go` 的 `TestConfigKeysSnapshot`

快照文件 `internal/cfgmigrate/testdata/config_keys.txt`：第一行 `config_version: N`，后面每行一个 `model.Config` 的 yaml 叶子路径（当前 329 个键）。测试同时钉三件事，任何一条不满足就红：

| 触发条件 | 报错 | 说明 |
|---|---|---|
| 快照里的版本号 ≠ 代码里的 `ConfigVersion` | 「快照版本号 N 与代码里的 ConfigVersion M 不一致」 | 升了号没更新快照 |
| 快照的键集合 ≠ 当前 `model.Config` 的键集合 | 「config.yaml 的字段集合与快照不一致」+ 新增/消失的键列表 | **改了字段名或删了字段** —— 逼你回清洗包加规则并升版本号 |
| `configuration.md` 里写的 `config_version` ≠ `ConfigVersion` | 「文档写的是 N，代码里是 M」 | 升了号忘了改文档 |

生成器 `TestConfigKeysSnapshot_Generator`（平时 skip，只在 `GEN_CONFIG_SNAPSHOT=1` 时跑）额外有一道闸：**有键消失但 `ConfigVersion` 没升时直接失败、不改写快照**，所以删/改字段不能靠重跑生成器绕过版本号（只新增字段不受拦）。

这个测试随 `go test ./...` 一起跑，不需要额外步骤；推送前的 `./scripts/pre-push-checks.sh` 也会跑到它。

### 只加字段时

只新增字段、不动任何旧名字：不会破坏老配置（旧文件里没有这个键，`ApplyDefaults` 会补默认值）。此时直接重跑生成器更新快照即可，**不需要**升 `ConfigVersion`、也不需要加清洗规则（生成器只在「有键消失」时才拦版本号）。主测试会因为快照里缺新键而红，重生成后就绿了。

### 实践口径

凡是动了 `model.Config` 的 yaml 字段（含只加字段），都跑一遍生成器让快照跟上；有键改名或消失时，必须先加清洗规则 + 升版本号 + 改文档默认值，再跑生成器。

