# internal/service 解耦方案

日期：2026-12-18

## 目标

`internal/service` 回到「只放会话运行时」。目前承担了邮件、听记、通知、壁纸、filewatch、drawio 安装等十几种互不相干的活，146 个生产文件、62910 行；其中真正与会话运行时有关的只有 22 个文件。本方案给出搬迁顺序、每个模块的目标包、挡住搬迁的具体符号，以及每一步的验证方式。

不做什么：不改任何行为、不改任何 HTTP 接口、不拆 `session_runtime.go`、不动 `stores/app.ts` 的单一 store 结构。

## 现状（数字都是量出来的，2026-12-18）

**规模**

| 项 | 值 |
|---|---|
| `internal/service` 生产文件 | 146 个 / 62910 行 |
| `internal/service` 测试 | 118643 行（186 个 `package service` + 68 个 `package service_test`） |
| 命中会话运行态锚点的文件 | 22 个 |
| 未命中（应该搬走）的文件 | 124 个 |
| service 扇入 / 扇出 | 13 / 37 |
| `internal/handler` 扇出 | 50（全场最大） |
| service 里的 SQL 调用点 | 1835 处，散在 38 个文件 |
| 直连 `internal/store` 的文件 | 70 个 |
| 包级可变全局状态 | 15 个（都是各模块自己的锁，跟着文件走） |

**已经在用的解耦手法**

`internal/service/mail_aliases.go` 这种别名转发文件，这个项目已经用了 4 次（`mailstore` / `agentstore` / `quickaccess` / `usagestats`，5 个文件共 247 行）：

```go
type MailAccount = mailstore.MailAccount
var CreateMailAccount = mailstore.CreateMailAccount
```

**效果是调用方一行都不用改**：handler 里有 379 个 `service.XXX` 调用点、插件里还有几百个，全靠别名顶着。本方案所有搬迁都用这个手法，所以下面的成本表里「外部调用点」只作参考，不代表要改。

**依赖方向已经有了守卫**（`internal/archguard/layering_test.go`）：service 不许引 handler / plugin / api / middleware；插件之间不许互相引；handler 不许新增对 store 的直接依赖。两个白名单（handler 直连 store 14 条、跨插件 3 条）只能减不能加。

**缺的一条守卫**：没有任何东西阻止「新功能又往 service 里塞一个文件」。AGENTS.md 写了规矩，但没有钉子，这就是这个包被塞满的原因。

## 判断标准：什么留下，什么搬走

留在 `internal/service` 的唯一理由是**它要读写「某个会话此刻在不在跑」这份运行时状态**。判据是可数的，就是这 9 个符号：

`SessionExecutor`、`runTurn`、`TryClaimSessionRun`、`FinishClaimedSessionRun`、`IsSessionRunning`、`SetSessionRunning`、`LaunchSessionExecution`、`activeStreams`、`EmitSessionEventWSOnly`

引用其中任何一个的文件属于运行时；其余都可以搬走。这份锚点表就是批次 0 的守卫判据，也是以后新文件能不能进 service 的判据。

**口径是「真的引用」不是「提到」**：守卫用 Go 语法树数标识符，所以注释里写一句 `See SessionExecutor` 不算数。按这个口径，`stream_coalescer.go` 和 `thinking.go` 虽然在注释里点了 SessionExecutor、也确实是给执行器跑的，但没有任何一处真的引用锚点，它们按「冻结例外」留在名单里，不算运行时文件。

## 三条铁律

**1. 别名转发，调用方零改动。**
每搬一个包，在 service 里留一个 `<name>_aliases.go`：类型用 `type A = pkg.A`，函数和变量用 `var F = pkg.F`，私有辅助（测试在用）用 `var f = pkg.F`。搬完 `go build` 就过，handler 和插件一个字不用动。

**2. 新包不许反向依赖 service。**
service 会 import 新包（别名文件），新包再 import service 就是循环依赖。现有 13 个直接 import service 的包冻结在白名单里，只减不增（`cmd/server` 是装配根，不在此列）：

`internal/appagents`、`internal/forgepoll`、`internal/handler`、`internal/plugin/browser`、`internal/plugin/forge`、`internal/plugin/live`、`internal/plugin/mail`、`internal/plugin/notifications`、`internal/plugin/selfimprove`、`internal/plugin/share`、`internal/plugin/stats`、`internal/plugin/tasks`、`internal/plugin/terminal`

**搬迁目标包只要不在这份名单里就安全。** `internal/forgepoll` 是活的反例：它已经在 import service，所以 forge 那批抽不走（见第五节「不搬的部分」）。

**3. 测试要么跟着包走，要么改成外部测试包。**
service 的测试有 186 个是 `package service`（能摸私有符号）。搬到新包后：

- 只用自己模块私有符号的 → 直接改成新包的内部测试 `package drawio`，跟着搬（批次 1 的七个全是这种情况）。
- 需要 service 脚手架（`InitInMemoryDB` 之类）的 → 改成 `package xxx_test` 外部测试包。**不能**在包内测试里 import service，那会直接报 import cycle。

## 批次 0：先把闸门装上（改动最小，先做）

在 `internal/archguard/` 加两条规则：

**规则 4 — service 的依赖者只减不增。** 扫描生产代码，import 了 `clawbench/internal/service` 的包必须在上面那 13 个的白名单里。

**规则 5 — 新文件必须真的碰会话运行时。** 拿上面 9 个锚点扫 `internal/service/*.go`（不含测试），没命中任何一个的文件必须在冻结名单里。名单写成 golden 文件 `internal/archguard/testdata/service_nonruntime_files.txt`，并沿用 `TestAllowlistsOnlyShrink` 的写法：

- 出现了名单外的非运行时文件 → 红，提示「新功能请开新包，写进 service 的理由是什么」；
- 名单里有个文件已经不存在了、或者它现在真的引用了锚点 → 红，提示「删掉这一行」（名单只能缩小）。

`*_aliases.go` 是例外，不进名单：它存在的意义就是把实现搬出去之后保住老名字，正好和「往 service 里加东西」相反。

为什么用 golden 文件而不是代码里的 map：一百多条写在 Go 源码里没人看得下去；这条规则和 `cfgwrite` 那边的 `config_keys.txt` 快照是同一个套路。**故意不提供 `-update` 重新生成**——能加行的开关，就是这条规则要防的那件事。

这一批单独提交，不依赖后面任何一批。

## 批次 1：七个零依赖的叶子模块

这七个模块量出来**对 service 其他文件的符号依赖是 0**，测试也不需要 service 的脚手架（只有两个用导出的 `store.SetDBForTest`）。搬起来没有设计工作，纯机械操作。

| 模块 | 生产文件 | 行数 | 测试行数 | 外部调用点 | 目标包 |
|---|---|---|---|---|---|
| drawio 安装 | `drawio.go` | 527 | 462 | `handler/drawio.go` 7 | 新建 `internal/drawio` |
| 文件监听 | `filewatch.go` | 610 | 1668 | `handler/file_watch.go` 3、`main.go` 2 | 新建 `internal/filewatch` |
| 上传清理 worker | `upload_cleanup.go` | 467 | 551 | `main.go` 3 | 新建 `internal/uploadcleanup` |
| 指标推送 | `metrics_pusher.go` | 213 | 326 | `main.go` 2 | 新建 `internal/metricspusher` |
| TTS 任务登记表 | `tts_runtime.go` | 212 | 356 | `handler/tts.go` 10、`tts_audio_ws.go` 4 | 新建 `internal/ttsjob` |
| 必应壁纸 | `bing_wallpaper.go` | 405 | 832 | `main.go` 4、`theme_gallery.go` 2 | 并入已有的 `internal/wallpaper`（同包，去掉 `wallpaper.` 前缀） |
| 终端命令历史 | `terminal_history.go` | 243 | 288 | `handler/terminal.go` 6 | 并入已有的 `internal/terminal` |

合计 **2677 行生产代码 + 4483 行测试**。搬完 service 剩下 139 个原始文件（加上 7 个别名文件共 146 个，行数从 62910 降到 60358）。

注意两点：

- `bing_wallpaper.go` 的持久化回调 `SetPersistBingStateFn` 是注入式依赖的正确范例——它现在由 `cmd/server/main.go` 装配，搬到 `internal/wallpaper` 后形状不变，直接照抄。
- `tts_runtime.go` 的 `TTSEvent` / `TTSJob` 类型只被它自己用，但 handler 里有 `service.TTSJob` 这类写法，别名文件里要加上类型别名。

顺带在同一批做掉一件小事：`placeholders(n int) string` 这个 3 行的 SQL 占位符函数定义在 `live_notes_artifacts.go:193`，却被 **13 个文件**引用（chat.go、group_store.go、mail_task_trigger.go、share_security.go……）。搬到 `internal/dbutil`，service 里留 `var placeholders = dbutil.Placeholders`（保持私有名不变，13 个调用点不用动）。这是后面两批的前置条件。

## 批次 2：mail（双向缠绕，要先破一个方向）

mail 是内部内聚度最高的一块：8 个生产文件之间互相引用 72 次，**对外只有一个方向、8 个符号**：

| 挡住它的符号 | 定义在 |
|---|---|
| `StoreNotifiableEvent` | `pending_events.go` |
| `NotificationRecord`、`StoreNotification`、`NotificationKindMail` | `notifications.go`、`notification_subjects.go` |
| `pushMessageToIM`（私有） | `im_notify.go` |
| `GlobalScheduler`、`GetTasks` | `scheduler.go` |
| `backgroundText`（私有） | `i18n_background.go` |

注意这是**部分双向**：

- mail → scheduler：`mail_task_trigger.go` 调 `GlobalScheduler.TriggerTaskWithMailContext`、`GetTasks`
- scheduler → mail：`scheduler.go` 反过来调 mail 的私有函数 `validateEmailTask`、`applyMailTemplateVars`

所以「先搬 mail、后搬 scheduler」和「先搬 scheduler、后搬 mail」都走不通。破法是把这两个文件**留在 service 当适配层**，其余 6 个文件搬走：

- 新建 `internal/mailwork`：`mail_accounts.go`、`mail_body.go`、`mail_attach.go`、`mail_sync.go`、`mail_worker.go`、`mail_actions.go`（1700 行 + 3724 行测试）
- 留在 service：`mail_notify.go`（通知）、`mail_task_trigger.go`（任务触发）
- 两个调用点用注入接上（都在 `installDBHooks` 里装配）：`mailwork.SetInboxNotifyHook(notifyNewInboxMail)` 和 `mailwork.SetMailTriggerHook(FireMailTaskTriggers)`。**这是 `SetPersistBingStateFn` 的同一个形状**，不是新发明。
- `backgroundText` 提到 `internal/i18n.BackgroundText`（`service` 里留一个同名的私有包装，其余调用点不动）。
- `mail_body.go` 的 `fetchAndStoreMailBody` 要导出成 `mailwork.FetchAndStoreMailBody`（`mail_task_trigger.go` 的 body gate 调它）。

做完之后 service 里剩 mail 的 2 个适配文件，`internal/mailwork` 对外只依赖 `internal/mail`（协议层，叶子包）、`internal/mailstore`（已搬出）、`internal/i18n`、`internal/model`、`internal/store`，一个都不在 service 的依赖者名单里，方向是对的。

## 批次 3：先 share，再 live_notes

**3a. `internal/sharestore`**（4 个文件 1102 行 + 1750 行测试）

`share_security.go`（352）、`share_switch.go`（65）、`file_shares.go`（315）、`session_shares.go`（370）。这四个互相引用，对外零依赖（`placeholders` 在批次 1 已经搬去 `internal/dbutil`，这里自然解开）。

新包名用 `sharestore` 而不是 `share`：`internal/sharecore` 已经存在（密码哈希与令牌，无数据库），`sharestore` 是它的数据库层，和 `mail` / `mailstore` 一路。

**这一步做完，live_notes 的 4 个依赖就没了。**

**3b. `internal/livenotes`**（14 个文件 9581 行 + 23 个测试文件 8490 行）—— 单笔最大收益

它对外只要 4 类东西，其中两类在 3a 之后消失：

| 需要的符号 | 处理 |
|---|---|
| `ShareViewSummaries`、`FormatShareTime`、`ShareViewSummary`、`ShareKindMeeting`、`shareLinkExpiry` | 3a 之后变成 import `internal/sharestore`（`shareLinkExpiry` 现在是 `sharestore.ShareLinkExpiry`） |
| `BuiltinAgentAvailable`、`BuiltinAgentTask`、`RunBuiltinAgentTask`（4 处） | 把 `builtin_task.go` 先搬成 `internal/builtintask`，于是直接 import（见下） |
| `ErrSummaryModelNotConfigured`（`session_auto_title.go:154`） | 在 livenotes 里定义、service 侧改指向它（`errors.Is` 两边都认） |
| `sourceManual`、`sourceAuto`、`i18nNameKey` | 私有常量，在新包里本地定义一份（`deps.go`） |

外部调用点 198 个，其中 `handler/live_notes.go` 90 个、`live_notes_diarize.go` 23 个、`live_notes_reasr.go` 22 个——**全部靠别名顶着，不改**。

注意方向：`internal/plugin/live` 有 90 个调用点，它本来就在 service 的依赖者白名单里，`plugin/live → livenotes` 不成环，安全。

**一个计划外的前置步骤**：原计划把 `BuiltinAgent*` 用注入接上，实际做的时候发现 `builtin_task.go`（290 行）**对外零依赖**——它不引用 service 的任何内部符号（`serviceMessage` 是它自己的）。所以直接把它搬成 `internal/builtintask`，livenotes 直接 import，比注入干净。它自己的两个测试（`builtin_task_e2e_test.go`、`builtin_task_provider_test.go`）跟着走；service 里留 `builtintask_aliases.go` 转发，`btw.go` 和 `selfimprove_learner.go` 不动。

## 批次 4：把 chat.go 里那批「会话元数据读函数」抽到 store

`chat.go` 4206 行，被包内 116 个文件引用，是全场第二。它不是垃圾，是**核心资产**——但一半的体积是纯读函数，13 个跨模块符号都出自这里：

`ExtractPlainText`(9)、`GetSessionFullInfo`(6)、`AddSystemMessage`(6)、`BuildChatRequest`(5)、`GetSessionAgentID`(5)、`GetMessagesBySessionIDRaw`(4)、`GetExternalSessionID`(4)、`GetSessionProjectPath`(4)、`GetSessionBackend`(3)……

做法不是搬走 chat.go，而是**把只读的那批搬进 `internal/store`**：

- `GetSessionFullInfo` / `GetSessionFullInfoAny`（`sessionFullInfo`）、`GetSessionBackend`、`GetSessionProjectPath` / `IncludeArchived` / `Any`、`GetExternalSessionID`、`GetSessionAgentID`、`GetSessionTitle` / `Renamed` / `TitlesBatch`、`GetMessagesBySessionIDRaw` 三个变体 —— 全都是「按 session id 查一行/几行」，没有一处碰运行时状态。
- `internal/store` 已经有 `session_queries.go`（`GetRecentSessions`、`GetSessionTitlesBatchIncludeArchived` 就在里面），是现成的落点，不用开新包。
- 方向也安全：`store` 扇入 22、扇出 2，本来就是 service 依赖的底层。
- `ExtractPlainText` 属于文本工具，去 `internal/textutil`（扇入 6，已是公共文本包）。
- service 里留一行转发即可（`var GetSessionBackend = store.GetSessionBackend`），116 个内部调用点和 379 个外部调用点都不用动。

这一步做完 `chat.go` 大概能瘦 600~800 行，更重要的是**这些读函数的依赖方向固定下来**，以后搬 group、scheduler 才有基础。

## 批次 5：handler（收益最慢，最后做）

`internal/handler` 扇出 50，是全场最大的。但批次 1~4 做完它不碰也没问题。要动就从最便宜的地方开始：`handlerStoreAllowlist` 里那 14 条允许直连 store 的文件，每清一条就少一条已知欠债（清完必须从白名单删掉，`TestAllowlistsOnlyShrink` 会强制）。

**已做**：14 条清到 6 条，做法见文末「进展 / 批次 5」。

改 HTTP 接口字段的话要同步 `internal/api/openapi.yaml`；本方案不涉及接口变更。

## 不搬的部分（明确放弃，别反复试）

**`session` / `chat` / `group`（约 1.9 万行）不拆。** 三块互相引用 45 / 30 / 26 次，硬拆只会得到一个比实现还厚的接口层。批次 4 已经把它们共同依赖的那批读函数固定到 store，那是这类耦合唯一正确的解法。

**`forge_*`（8 个文件 3265 行）短期搬不走。** `internal/forgepoll` 已经 import service，任何把 forge 抽出去的方案都会成环。要做必须先让 `forgepoll` 不再依赖 service——那是另一件事，单独评估。它对外还有 `project`(11) 和 `scheduler`(7) 两个方向，比 mail 乱。

**`builtin_task.go` / `builtin_history.go` 跟着 live_notes 一起搬？** 不行：它引了 `chat.go` 的 `ExtractPlainText`、`GetMessagesBySessionIDRaw` 和 `session_executor.go` 的 `contentKeyText`、`eventTypeToolUse`、`roleAssistant`、`roleUser`。等批次 4 把这批读函数和常量固定之后再回头看，这一批一律用注入。

**`session_runtime.go` 一个字节都不动。** AGENTS.md 里「会话运行态只有一个归属」是踩坑换来的。

## 前端：App.vue（同一件事的另一半）

`App.vue` 6446 行的构成：

| 部分 | 行数 |
|---|---|
| `<script setup>` | **4828** |
| `<template>` | 847 |
| `<style>` | 769 |

script 里 290 个顶层声明、89 个 `watch` / `onMounted` / `computed`。模板 847 行说明界面拆分本来就不差，**问题全在 script 把壳、布局、导航、抽屉、宿主应用接线全揉在一起**。

按函数族归并，能落成 5 个 composable：

| 新 composable | 收什么 | 大致规模 |
|---|---|---|
| `useHostAppTabs` | `hostApp*` 系列 10 个、`handleHostAppTabClick`、`onHostAppInjectChat` / `OpenChat` / `OpenFile` / `DragDrop` | 约 400 行 |
| `useDockLayout` | dock 23 个：`dockActiveIndex`、`dockIndicatorStyle`、`DOCK_*_DESIGN` 常量、`onLeftPanePointerDown`、分栏比例 | 约 500 行 |
| `useNavigationTabs` | `navigationByProject`、`switchTab`、`hotSwitchProject`、`applyPanelTab`、`currentPanelTab` | 约 350 行 |
| `useDrawers` | 14 个抽屉：`detailsDrawer`、`tocDrawer`、`searchDrawer`、`fileHistoryDrawer` | 约 300 行 |
| `useFileSession` | 20 个 file 相关：`browseFileSession`、`directoryReturn`、`markdownViewMode`、`openFileHistory` | 约 450 行 |

`App.vue` 只留挂载点 + 把这 5 个 composable 接起来。每一步都能靠 `npm run build` + 手动点一遍验证，不用动任何 store。

**`stores/app.ts` 不动**：779 行，并不大。它的问题是 186 个文件直接 import 它，而单一 store 是 AGENTS.md 明确的架构选择——收益低、风险高。

## 验证（每一批都这样跑）

```bash
# 搬文件后
go build ./... && go vet ./internal/service/ ./internal/<新包>/
go test ./internal/<新包>/ ./internal/archguard/
# 最后再跑一次 service 自身的
go test ./internal/service/ -run '<受影响的测试名>'   # 用 -run 收窄
```

注意 AGENTS.md 的硬约束：**不跑全量 vitest、不并行 `npm run build`**（会 OOM 产生假失败）；`internal/service` 全量 `go test` 约 128 秒，一批跑一次可以接受，不要每改一个文件就跑。

每批的验收标准一致：**`go build` 过、新包的测试全绿、archguard 规则全绿**，外加 **`git diff --stat` 里 handler 与插件目录 0 改动**（这是别名转发生效的证据）。

**这条只有一处例外**：可变包级变量没法用别名转发——`var X = pkg.X` 只在初始化时拷贝一次指针，真正的赋值发生在另一个包里，读的一方永远看到旧值。目前只碰到一个：`filewatch.GlobalFileWatcher`（`handler/file_watch.go` 读它、`file_watch_test.go` 把它置 nil）。这种变量让调用方直接引新包，不算破坏铁律 1。

## 风险

1. **循环依赖**是唯一的真实风险，而且它在 `internal/forgepoll` 已经发生过一次。每次动手前先算：`go list -f '{{join .Deps "\n"}}' ./internal/<目标包> | grep internal/service$`，有输出就不能搬。
2. **别名文件会越来越多**（现在 5 个，全做完大概 15 个）。这是搬迁期的成本，讨论过不在本方案里清；真要清理是最后一步「把 379 个调用点改成直接引新包」，那是一条独立的路 —— 别名转发的好处之一就是这条路随时可走、也可永远不走。
3. **搬测试时容易顺手改断言**。测试跟文件一起原封搬，只改 `package` 一行和缺失的限定名；测试变红先当自己搬错了，别调断言。
4. **别名把 `service.Xxx` 变成两处定义**（原名在 service，实现在新包）。搜索只认名字的人会找到两个地方——别名文件里请写清 `// 实现在 internal/mailwork，这里只为调用方零改动`，和现有 `mail_aliases.go` 的注释一个写法。

## 工作量与顺序一览

| 批次 | 内容 | 生产行数 | 测试行数 | 需要新接口 |
|---|---|---|---|---|
| 0 | archguard 两条规则 + golden 名单 | ~120 | — | 否 |
| 1 | 7 个叶子模块 + `placeholders` → dbutil | 2677 | 4483 | 否 |
| 2 | mail 6 文件 → `internal/mailwork` | ~1700 | 4789 | 1 个回调钩子 |
| 3a | share 4 文件 → `internal/sharestore` | 1102 | 1750 | 否 |
| 3b | live_notes 14 文件 → `internal/livenotes` | 9583 | 8490 | 2 个函数变量 |
| 4 | chat.go 读函数 → `internal/store`、`ExtractPlainText` → `internal/textutil` | ~800（迁移，总量不变） | 随行 | 否 |
| 5 | handler 清 14 条白名单 | — | — | 否 |

批次 0 和 1 可以立刻做，都不需要任何设计决定。批次 2 之后每一批都要先跑一次上面那条 `go list` 算方向。

## 进展

### 已完成（2026-12-18）

**批次 0** — `internal/archguard/service_scope_test.go`

| 规则 | 判据 | 冻结清单 |
|---|---|---|
| 4 | 直接 import `internal/service` 的包必须在白名单里 | `serviceImporterAllowlist`，13 条，`TestServiceImporterAllowlistOnlyShrinks` 钉住只减不增 |
| 5 | `internal/service/*.go` 必须引用运行时锚点（`*_aliases.go` 除外） | `testdata/service_nonruntime_files.txt`，114 条（批次 3a 后 110 条） |

锚点表 `serviceRuntimeAnchors` 共 9 个，守卫自测会检查每个锚点都还有文件在用（防止名单烂掉）。守卫自己的回归测试 `TestServiceScopeGuardCatchesKnownShapes` 覆盖四种形状：新文件不碰运行时、只在注释里提到锚点、新包 import service、名单里残留已删文件。

**批次 1** — 七个模块搬到新家

| 新位置 | 来源 | 生产行 | 测试行 | 编号 |
|---|---|---|---|---|
| `internal/drawio/` | `service/drawio.go` | 527 | 462 | 9 |
| `internal/filewatch/` | `service/filewatch.go` | 610 | 1668 | 6 + 1 个可变全局 |
| `internal/uploadcleanup/` | `service/upload_cleanup.go` | 467 | 551 | 5 |
| `internal/metricspusher/` | `service/metrics_pusher.go` | 213 | 326 | 4 |
| `internal/ttsjob/` | `service/tts_runtime.go` | 212 | 356 | 10 |
| `internal/wallpaper/`（合并） | `service/bing_wallpaper.go` | 405 | 832 | 6 |
| `internal/terminal/`（合并） | `service/terminal_history.go` | 243 | 288 | 6 |

外加 `placeholders` → `internal/dbutil.Placeholders`，service 里留 `var placeholders = dbutil.Placeholders`，13 个调用点未动。

service 留下 7 个别名文件（`drawio_aliases.go`、`filewatch_aliases.go`、`upload_cleanup_aliases.go`、`metrics_aliases.go`、`tts_aliases.go`、`bing_wallpaper_aliases.go`、`terminal_history_aliases.go`），共 127 行。

**唯一动了调用方的两处**：`handler/file_watch.go` 和 `handler/file_watch_test.go` 改用 `filewatch.` 前缀（原因见上文可变包级变量那条）。

**验证**：`go build ./...`、`go vet ./internal/... ./cmd/...` 全过；`go test` 通过 `internal/drawio`、`internal/filewatch`（9s）、`internal/ttsjob`、`internal/uploadcleanup`、`internal/metricspusher`、`internal/wallpaper`（5.5s）、`internal/terminal`（64s）、`internal/archguard`、`internal/service`（222s）、`internal/handler -run 'FileWatch|Drawio|TTS|Theme|Bing'`、`internal/plugin/terminal`。

**统计**：`internal/service` 146 个生产文件 / 60358 行，其中 20 个引用运行时锚点、12 个别名文件、114 个冻结例外。

**批次 3a** — share 搬进 `internal/sharestore`

| 新位置 | 来源 | 生产行 | 测试行 |
|---|---|---|---|
| `internal/sharestore/security.go` | `service/share_security.go` | 352 | — |
| `internal/sharestore/switch.go` | `service/share_switch.go` | 65 | — |
| `internal/sharestore/file_shares.go` | `service/file_shares.go` | 315 | — |
| `internal/sharestore/session_shares.go` | `service/session_shares.go` | 370 | — |

测试 1750 行跟着走，但有一处必须拆开：`share_security_test.go` 和 `share_ttl_test.go` 里混着三条**会议**分享测试（`TestUpdateShareSecurity_FileSessionMeeting`、`TestMeetingShare_ExplicitExpirySurvivesPublishToggle`、`TestMeetingShare_ExpiresAfterTTL`），它们要往 `live_notes` 表里写行、调 `StartLiveNote` / `SetMeetingShareEnabled` / `ListMeetingRecords`——那是留在 service 的运行时数据。这三条拆到 `internal/service/share_meeting_test.go`，连同它们用的 `setupShareTTLDB` / `withShareTTL` 两个辅助的 service 侧副本；其余测试进 `internal/sharestore/`。

`session_share_payload.go`（661 行）**留在 service**：它读 chat_history、群成员、工具调用、thinking 块，全是会话数据。所以拆的只是「分享的存取与开关」，不是「分享快照怎么拼」。

两个符号顺手改了名（原来只在包内用）：
- `shareLinkExpiry()` → `sharestore.ShareLinkExpiry()`（`live_notes.go:823` 要调它，必须导出）
- `migrateSessionSharesToIDOnly()` → `sharestore.MigrateSessionSharesToIDOnly()`（`db_hooks.go` 的迁移钩子要它）

service 里留 `share_aliases.go`（13 个文件了，这一个 70 行），30 个导出符号全部转发，外部调用方零改动：`handler`、`plugin/share`、`plugin/live` 的 49 个调用点一个字没改。

**验证**：`go build ./...`、`go vet ./internal/... ./cmd/...` 全过；`go test` 通过 `internal/sharestore`、`internal/archguard`、`internal/dbutil`、`internal/service`（234s，全量）、`internal/plugin/share`、`internal/handler -run 'Share|FileShare|SessionShare'`。lint 只剩原有的 5 条（都在没动过的文件里）。

**统计**：`internal/service` 143 个生产文件 / 59327 行 = 20 个运行时 + 13 个别名 + 110 个冻结例外。

**批次 2** — mail 搬进 `internal/mailwork`

| 新位置 | 来源 | 生产行 |
|---|---|---|
| `internal/mailwork/accounts.go` | `service/mail_accounts.go` | 89 |
| `internal/mailwork/actions.go` | `service/mail_actions.go` | 460 |
| `internal/mailwork/attach.go` | `service/mail_attach.go` | 249 |
| `internal/mailwork/body.go` | `service/mail_body.go` | 328 |
| `internal/mailwork/sync.go` | `service/mail_sync.go` | 438 |
| `internal/mailwork/worker.go` | `service/mail_worker.go` | 164 |
| `internal/mailwork/hooks.go`（新） | — | 45 |

1799 行生产 + 3724 行测试。留在 service 的仍是 `mail_notify.go`（通知）和 `mail_task_trigger.go`（任务触发）——它们要调通知中心、IM 推送和调度器，那是运行时。

三个新增的接缝：

- `mailwork/hooks.go`：`SetInboxNotifyHook` / `SetMailTriggerHook` 两个注入点，在 `service/installDBHooks()` 里装配（那个 init 已经在做同一类事情：把 service 的能力交给不能 import service 的包）。
- `internal/i18n/background.go`：`BackgroundText` 从 service 的私有函数提上来，`service/i18n_background.go` 变成一行转发，所有调用点不动。
- `mailwork.FetchAndStoreMailBody` 导出（`mail_task_trigger.go` 的 body gate 要它）。

测试的处理比 share 更费手脚，三件事：

1. **七个测试文件整体跟走**（`mail_test.go` 连同它的 `fakeMailClient`、`setupMailDB`、`seedFolder`、`seedMessages`）。夹具改成自建内存库（`dbschema.MailDDL` + `MailTaskTriggerDDL`），不再依赖 `service.InitInMemoryDB`。
2. **`mail_notify_test.go` / `mail_task_trigger_test.go` / `mail_trigger_helpers_test.go` 留在 service**——它们测的是通知与任务触发。为此新建 `internal/service/mail_helpers_test.go`：一份精简版的同一套夹具（假客户端 + 建表 + 账号种子），因为 mailwork 的测试夹具跨包不可见。
3. **`TestReadOutgoingAttachmentRejectsDirectoryAndOversize` 搬到 mailwork**：它驱动的是 mailwork 的私有函数 `readOutgoingAttachment`，跟着代码走才对。为让 service 侧测试能替换拨号器，mailwork 加了一个 `SetDialerForTest`（生产代码里的一个显式测试钩子，和 `SetInboxNotifyHook` 同一个文件风格）。

**验证**：`go build ./...`、`go vet ./internal/... ./cmd/...` 全过；`go test` 通过 `internal/mailwork`、`internal/i18n`、`internal/archguard`、`internal/sharestore`、`internal/dbutil`、`internal/service`（222s，全量）、`internal/plugin/mail`、`internal/handler -run 'Mail|mail|Notification'`。lint 只剩原有的 5 条。

**统计**：`internal/service` 138 个生产文件 / 57645 行 = 20 个运行时 + 14 个别名 + 104 个冻结例外。

### 未做

批次 3b（live_notes）、4（chat.go 读函数）、5（handler 白名单）待做。

**下一批 3b 的前提已经就绪**：share 的 4 个依赖解开了（批次 3a），剩下的 `BuiltinAgent*`、`ErrSummaryModelNotConfigured` 用注入即可——和批次 2 的 `hooks.go` 是同一个形状。


**批次 3b** — live_notes 搬进 `internal/livenotes`，外加 `internal/builtintask`

| 新位置 | 来源 | 生产行 |
|---|---|---|
| `internal/livenotes/`（14 个文件） | `service/live_notes*.go` | 9607 |
| `internal/livenotes/deps.go`（新） | — | 18 |
| `internal/builtintask/task.go` | `service/builtin_task.go` | 290 |

**这一批是单笔最大收益：service 从 57645 行降到 48039 行（-9606）。**

搬走的内容：录制、分轨（diarize）、制品状态机、转写/校对/纪要生成、截图、分享相关的查询。

新增的接缝：

- `internal/livenotes/deps.go` 本地定义三个常量（`i18nNameKey`、`sourceManual`、`ErrSummaryModelNotConfigured`）。前两个只在包内用；`ErrSummaryModelNotConfigured` 需要两处认同一个值，所以 service 的 `session_auto_title.go` 改成指向 livenotes 的定义，`errors.Is` 两边都成立。
- `internal/builtintask`：`builtin_task.go` 对外零依赖（`serviceMessage` 是它自己的），直接搬出去比注入干净。`btw.go`、`selfimprove_learner.go` 通过 `builtintask_aliases.go` 不动。
- 四个私有辅助函数导出（跨包调用）：`LiveNoteT`、`LiveNoteDocIdentifier`、`LiveNoteBacktickSpan`、`LiveNoteLooksLikeTerm`、`LiveNoteIsTermLike`。
- `internal/service/livenotes_aliases.go`：164 个导出符号 + 5 个私有名转发。

测试处理（23 个文件 8490 行跟着走）：

1. 全部测试文件搬到 `internal/livenotes/`，改 `package livenotes`（`live_notes_diarize_db_test.go` 原本是 `package service_test`，改成包内测试并自带 `setupDiarizeDB`——它原来借用 service 的 `setupDB`，现在自建最小内存库）。
2. `internal/livenotes/fixtures_test.go` 放三份复制夹具：`setupGroupDB`（完整 schema 的私有数据目录）、`resolveCanon`、`withLanguage`、`getTableColumns`——都在 service 的测试里，跨包不可见。
3. `setupGroupDB` 里调 `db.InitDB()` 需要迁移钩子，livenotes 装不了（钩子在 service 的 `db_hooks.go`），用 `db.InstallNoopMigrationHooksForTest()`——这些测试只验 schema，空操作钩子正是对的。
4. `internal/builtintask/helpers_test.go` 复制了 `withAgentMap`；service 也补了一份（`agent_map_helpers_test.go`），因为 `btw_test.go`、`selfimprove_model_test.go` 还在用。
5. `internal/service/i18n_hardcoded_guard_test.go` 的允许清单里 4 个 live_notes 路径改到 `internal/livenotes/`。

**验证**：`go build ./...`、`go vet ./internal/... ./cmd/...` 全过；`go test` 通过 `internal/livenotes`（8s）、`internal/builtintask`、`internal/archguard`、`internal/service`（207s，全量）、`internal/plugin/live`（17s）、`internal/handler`（153s，全量）。lint 只剩原有的 5 条。

**统计**：`internal/service` 125 个生产文件 / 48039 行 = 20 个运行时 + 16 个别名 + 89 个冻结例外。

### 未做

批次 4（chat.go 读函数）、5（handler 白名单）待做。

**下一步 4 的现状**：`chat.go` 4206 行还在原地，那 14 个只读会话查询（`GetSessionFullInfo`、`GetSessionBackend`、`GetSessionProjectPath`、`GetSessionAgentID`、`GetSessionTitle*`、`GetMessagesBySessionIDRaw*`）是 `group` / `scheduler` 那几块以后能搬的基础。它们不碰运行时状态，搬去 `internal/store` 即可，service 留一行转发。

**批次 4** — chat.go 的只读会话查询搬进 `internal/store`

新增 `internal/store/session_reads.go`（约 300 行）+ `session_reads_test.go`（约 190 行）。

搬走的 14 个只读查询：`GetSessionFullInfo` / `GetSessionFullInfoAny`（+ `SessionInfo` 类型）、`GetSessionBackend`、`GetSessionProjectPath`、`GetSessionProjectPathIncludeArchived`、`GetSessionProjectPathAny`、`GetSessionAgentID`、`GetExternalSessionID`、`GetSessionTitle`、`GetSessionTitleRenamed`、`GetSessionTitlesBatch`、`GetMessagesBySessionIDRaw` / `IncludingStreaming` / `After`。

还顺带搬了它们依赖的三个扫描辅助：`ChatMessageColumns`、`ScanChatMessage`、`ScanChatMessageRows`、`UnmarshalFilesJSON`。

三个要注意的点：

- **语义必须逐个对齐**，不是照抄名字：`GetSessionTitle` 在 service 里带 `archived = 0` 过滤，`GetSessionTitleRenamed` 读的是 `title_source`（不是 `title_renamed` 列），`GetExternalSessionID` 有 `ReadDBReady()` 守卫——都原样搬过去。
- **`TitleSourceCustom` 常量**：`GetSessionTitleRenamed` 要用它，所以它在 store 里定义了一份，service 的那个指向它（避免两个包各写一个 `"custom"`）。
- **`GetSessionTitlesBatch` 与已有的 `GetSessionTitlesBatchIncludeArchived`**：前者过滤 archived，后者不过滤，两个并存（语义不同，不是重复）。

service 侧：`chat.go` 里的函数体改成一行转发（或 `var X = store.X`），`SessionInfo` 改成类型别名。**101 个导出符号、18 个包内调用点、外部 15 个文件全部零改动**。

`chat.go` 从 4206 行降到 4055 行——搬走的是「查询逻辑」，转发桩占了几十行，所以行数没怎么少。**这一批的价值不在行数，在于这些查询的依赖方向固定下来了**：store 是底层，group / scheduler 以后要搬的时候可以直接用。

**验证**：`go build ./...`、`go vet ./internal/... ./cmd/...` 全过；`go test` 通过 `internal/store`（91.3% 覆盖，新文件每个函数都测到了 80% 以上）、`internal/archguard`、`internal/service` 全量（219s）；lint 只剩原有 5 条。

**批次 5** — handler 直连 store 的白名单从 14 条清到 6 条

`internal/service/project_aliases.go`（新）把 store 的项目解析与几组只读查询转发出来，
handler 改成调 service，8 个文件从白名单里删掉：

| 清掉的文件 | 原来直连的 store 符号 |
|---|---|
| `handler/handler.go` | `ProjectIDByPath` |
| `handler/chat_session.go` | `ProjectIDByPath` |
| `handler/apps_backend_common.go` | `ProjectIDForPath` |
| `handler/agent_selftest_deep.go` | `SessionTypeChat` |
| `handler/rag_api.go` | `MessageIndexCounts` |
| `handler/message_clusters.go` | `GetClusterCache` / `GetClusterMeta` / `SaveClusterMetaError` |
| `handler/chat.go` | `NormalizeProjectPath` |
| `handler/session_move.go` | `NormalizeProjectPath` / `ProjectIDByPath` |

转发层写在新文件里并按 `_aliases.go` 命名——守卫规则 5 豁免这个后缀（它正是
「把能力搬出去、留住老名字」那类文件），所以**不用往冻结名单里加行**。

剩 6 条不动的理由：`agent.go`（`store.WriteDB()` 传给 `model.RefreshAgents`，是
写路径）、`agent_install.go`（同上）、`session_resume.go` / `session_sync.go`
（事务内的 store 读写）、`project.go`（项目注册表本身）、`skills.go`（技能 markdown 行）。
这六条都是「确实是 store 层的事」，硬抽只会多一层无意义的转发。

**验证**：`go build ./...`、`go vet` 全过；`go test` 通过 `internal/handler` 全量（153s）、
`internal/service` 全量（225s）、`internal/archguard`；lint 只剩原有 5 条。

### 未做

批次 1~5 全部完成。剩下的是文档里「不搬的部分」列出的几块（session/chat/group、
forge、session_runtime），以及更早提过的前端 `App.vue` 拆分。

---

## 收尾：新包覆盖率、死代码、共用测试夹具（2026-12-19）

三件收尾工作，每件都不动生产行为。

### 1. 两个新包的包内测试

Go 的覆盖率按包统计，跨包测试不进 profile。`sharestore` / `builtintask` 的测试留在
`internal/service` 和 `internal/livenotes`，所以两个包自己量出来不到 80%：

| 包 | 改前 | 改后 | 新覆盖的函数 |
|---|---|---|---|
| `internal/sharestore` | 74.8% | 86.4% | `UpdateShareSecurity`、`MigrateSessionSharesToIDOnly` |
| `internal/builtintask` | 72.6% | 87.1% | `BuiltinAgentAvailableErr`、`BuiltinAgentAvailable`、`RunBuiltinAgentTaskStats` |

新增 `internal/sharestore/security_update_test.go`（`UpdateShareSecurity` 的 file /
session / meeting 三种 kind、空 token、未知 token、未知 kind）、
`internal/sharestore/session_shares_migrate_test.go`（重建表：列没了、行丢了、
索引回来了、唯一约束还生效）、`internal/builtintask/task_available_test.go`
（三种不可用原因、provider 限定 model 跳过绑定校验、stats 入口的计数与事件、
`contextWindowFor` 的覆盖与回落，外加一条 `BuiltinAgentID` 常量漂移测试）。

### 2. 删掉 7 个没人调的委托函数

`internal/service/session_reads_aliases.go` 里的 16 个导出里有 7 个全仓零调用
（`GetSessionFullInfoAny`、`GetExternalSessionID`、`GetSessionTitleRenamed`、
`GetSessionTitlesBatch`、`GetMessagesBySessionIDRaw`、`...IncludingStreaming`、
`...After`）——上一轮把调用方都改成直接引 `internal/store` 之后就没人用了。
删完剩 9 个（`SessionInfo` 类型 + 7 个 handler 真在用的查询）。文件从 95 行降到 60 行。

### 3. 新建 `internal/testfixtures`，合并 8 个重复夹具

拆包之后，每个包的测试文件里都抄了一份同样的夹具：

| 夹具 | 原份数 | 现处 |
|---|---|---|
| `withAgentMap` | 3 | `testfixtures.WithAgentMap` |
| `withBuiltinAgent` | 4（3 份同义，handler 那份签名不同留下） | `testfixtures.WithBuiltinAgent` |
| `withLanguage` / `resolveCanon` / `getTableColumns` | 各 2 | `testfixtures.WithLanguage` / `ResolveCanon` / `TableColumns` |
| `setupShareTTLDB` / `withShareTTL` | 各 2 | `testfixtures.ShareTTLDB` / `WithShareTTL` |
| `setupGroupDB` | 2 | `testfixtures.GroupDB`（livenotes 留 4 行包装：它要先装 noop 迁移钩子） |
| `setupMailDB` | 2 | `testfixtures.MailDB` |
| `InitInMemoryDB` | 1，但在 `internal/service/testutil.go` 里（service 的生产文件装着只给测试用的函数） | `testfixtures.InMemoryDB`，`testutil.go` 删除 |

新包 355 行（`testfixtures.go` 230 + `db.go` 125），只被 `_test.go` 引用，已按
`handlertest` 的先例加进 `scripts/check-go-coverage.sh` 的豁免清单。

三处有意的例外：

- `internal/builtintask` 有自己的 `BuiltinAgentID` 常量（`builtintask` 的测试要用
  `testfixtures`，反向 import 会成环），`testfixtures.BuiltinAgentID` 镜像它，
  并在 `internal/builtintask` 补了一条漂移测试钉住两者相等。
- `handler` 的 `withBuiltinAgent` 是另一个夹具（签名不同，验的是模型列表），没动。
- `mailwork` 的 `mailDefaultBodyPrefetch` 常量随夹具一起失去唯一引用，删掉。

**没有合并的**：`fakeMailClient`（service 与 mailwork 各一份，约 200 行）——它的
字段名是包内的（`f.headers` / `f.raw` … 149 处访问），搬出去要改所有调用点，
留作 follow-up。

**验证**：`go build ./...`、`go vet ./...` 全过；`go test` 通过 `internal/service`
（210s）、`internal/handler`（158s）、`internal/livenotes`、`internal/mailwork`、
`internal/sharestore`、`internal/builtintask`、`internal/archguard`、`internal/plugin/...`、
`cmd/...`、`internal/appagents`；`golangci-lint` 在改动包上 0 issue。

**统计**：`internal/service` 107 个生产文件 / 46982 行，冻结名单 85 行。新增
`internal/testfixtures`（2 个文件 / 355 行）。
