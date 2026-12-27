# 新增提交 review 结果（第二轮）

- 日期：2026-12-27
- 基线：`144ff022f`（上一轮 review 文档提交）→ `main` = `f742a8bc7`
- 范围：2 个新提交，134 文件 +7059/−404 中的新增部分
  - `4630b1552 feat(builtin): 上下文压缩对齐 pi（配置可调 / split turn / 截断恢复 / 摘要用量与重试）` — 29 文件 +1668/−84
  - `f742a8bc7 fix(git): 提交列表下拉懒加载在加载一页后失效` — 2 文件 +37
- 方式：2 个只读子智能体并行，各自在 `/tmp/clawbench-review-*` 独立 worktree 里读代码、跑相关包测试、写临时探针复现。未跑全量 `go test ./...` / 全量 vitest / `npm run build`。

## 结论速览

主干方向对：配置键只新增（`config_keys.txt` 同步、ConfigVersion 仍 5）、快照发布点三处齐、i18n 中英齐、文档计数对、split turn 切点安全、截断拒绝落库属实。但**设置页把「自动压缩上下文」关掉其实还开着**——`Configured()` 拿「值是否非零」当「键是否存在」用，只翻开关时快照是 `{false,0,0}`，判定回退成「没配过 → 默认开」。另有 3 条中等：断流重试漏了 Anthropic 协议、预留吃掉窗口时静默回退 75%、重试期间摘要用量漏计；git 懒加载修复在 load-more 失败时会无限重试，且同模式还有两处列表没修。

| 编号 | 级别 | 位置 | 一句话 |
|---|---|---|---|
| C-S1 | 严重 | `internal/ai/backends/builtin/backend.go:570` + `internal/model/config.go:403` | 只把 `chat.compaction.enabled` 改 false（两个旋钮留 0）时压缩仍开着，开关无效 |
| C-M1 | 中等 | `internal/agentcore/llm/anthropic.go:618` | 断流重试只覆盖 openai/responses 两协议，Anthropic 读流错误没包 `ErrIncomplete` |
| C-M2 | 中等 | `internal/agentcore/compaction/compaction.go:381` | `reserve_tokens` 大于窗口 1/4 时静默回退 75%，与「取较早者」文案不符 |
| C-M3 | 中等 | `internal/ai/backends/builtin/backend.go:739-752` | 摘要重试期间 token 漏计（只留最后一次），与注释「Every attempt spent tokens」不符 |
| C-M4 | 中等 | `web/src/components/git/GitCommitList.vue:923-929` | load-more 失败后哨兵仍在视口 → 立刻重新 arm → 无限重试（错误被 `catch {}` 吞掉） |
| C-M5 | 中等 | `web/src/components/task/TaskHistoryTab.vue:164/280`、`web/src/components/chat/AcpSessionDrawer.vue:320` | 同模式「哨兵只 arm 一次」还有两处没修 |
| C-L1 | 轻微 | `internal/agentcore/run.go:1070` | 「截断且未用满输出上限」用的是请求的 MaxOutputTokens，服务端压小则白压一次（与 pi 同做法） |
| C-L2 | 轻微 | `internal/model/config.go:368-375` | `CompactionSettingsSnapshot()` 注释说「zero value = enabled」，实际 Enabled=false；C-S1 的土壤 |
| C-L3 | 轻微 | `web/src/components/git/GitCommitList.vue:924` | watch 只按 `commits.length` 判列表变了，长度不变内容整体替换时不 re-arm |
| C-L4 | 轻微 | `internal/handler/settings.go:3453-3460` | `chat.compaction.enabled` 没有类型校验（`"yes"` / `123` 都 200 写盘；123 让下次启动 yaml.Unmarshal 失败）；是 PATCH 层既有缺口 |
| C-L5 | 轻微 | `internal/handler/settings_persist_test.go:1020` | round-trip 只断言 ConfigInstance 与 YAML，不校验快照/生效结果，正是 C-S1 的盲区 |

---

## C1 compaction 核心实现（4630b1552）

概述：加开关 + 两个数字（预留空间、保留原文多少），快满时把旧对话压摘要；最新一轮自身超预算时在轮内切分（前半段用 turn-prefix 提示单独总结）；摘要被输出上限截断就拒绝落库保留旧摘要；摘要调用 token 计入本回合账本；摘要断流重试；工具声明体积计入本地估算。

### 已核对确认没问题
- `ApplyDefaults` presence 判定三种情况都对（只写 reserve / 无块 / 显式 false），`defaults_test.go` 四组合有覆盖。
- 快照发布点：启动 `cmd/server/main.go:1117`、PATCH 成功 `settings.go:2127`、PATCH 写盘失败回滚 `settings.go:2163`；其余改 ConfigInstance 的路径不碰 Chat.Compaction，无漏发布。
- 原子快照值拷贝（3 个标量），无并发修改风险。
- 截断判定两协议统一落到 `Event.Kind==KindDone && Truncated`（openai `finish_reason=="length"`；responses `incomplete_details.reason=="max_output_tokens"`）。
- 拒绝落库：`streamSummaryOnce` 截断返回 error → `compactOnce` 直接 `return false`，未写 `r.summary` 也未改 `r.messages`。
- 摘要 token 入账：`run.go:2259` 对每次调用（含失败）`addUsage`，只在 `res.Usage` 非零时加，无二次相加。
- 「断流不再误判 prompt 过长」：`isPromptTooLong` 先判 `errors.Is(err, llm.ErrIncomplete)` 再匹配关键词，删掉了旧 marker `"ended before [done]"`，测试已同步。
- 重试有上限（`summaryStreamAttempts=3`，无 sleep），取消/超时不重试，429/5xx 留给 retryClient 不放大。
- 工具声明计入估算：`buildTools` 末尾算 `ToolSpecsTokens`，`schemaText` 不依赖 map 顺序，有单测；`buildTools` 在 `run()` 开头早于压缩。
- split turn：`FindTurnSplit` 切点不落 tool-result，前半段 `SummarizeTurnPrefix`→`TurnPrefixSummaryPrompt` 与主 prompt 不串用；前缀摘要失败/为空放弃整次压缩；无死循环（4 轮上限 + 无进展即停）。
- `/compact` 后文字：只认第一个 token 是 `compact`，`/compaction`、句中不触发。
- 规范：三键进 `config_keys.txt`、`TestConfigKeysSnapshot` 过；`configuration.md` / `settings-index.md` 已更新且 `gen-settings-index.mjs --check` 报最新；i18n 中英各 6 条；无新依赖。

### 实际跑过的测试
- `go test ./internal/agentcore/... -count=1` → ok
- `go test ./internal/ai/... -count=1` → ok
- `go test ./internal/model/ ./internal/cfgmigrate/ ./internal/handler/ -run 'ChatCompaction|ConfigKeys|HotReloadFields|ChatCompactionEnabled|Compaction' -count=1` → ok
- `npx vitest run web/src/components/settings/__tests__/settingsFieldMap.test.ts` → 113 passed
- 探针 `TestProbe_DisabledWithDefaultKnobs`（已删）→ **FAIL**，复现 C-S1：`{Disabled:false ReserveTokens:0 KeepRecentTokens:0}`

### 未验证
- 未跑 `-race`；未跑全量；未在真实模型端点上验 Anthropic 断流重试与 split-turn 实际行为。

---

## C2 git 懒加载 + compaction 配置接线

### 已核对确认没问题
- `config_keys.txt` 三键与 `model.Config` 反射一致；只新增字段，ConfigVersion 仍 5，文档值一致。
- 五处键名一致（`hotReloadFields`/`PatchableConfigPaths`/`applyConfigPatch`/`serveConfigGet`/`configChat`），`TestPatchablePathsExistInConfig` / `TestHotReloadFieldsArePatchable` 覆盖。
- 前端：`settingsFieldMap.ts:389-392` 三键一致、`disableUnless` 对、`useSettingsConfig.ts:923` 默认 `true/0/0` 与后端「0=用默认」一致、`zh.ts`/`en.ts` 六键成对。
- `settings-index.md` 279 条计数正确（`gen-settings-index.mjs --check` 通过）。
- `observeList` 成对性：`arm()` 先 `disarm()` 再建 observer，不会重复注册；`useInfiniteScroll` 自带 `onBeforeUnmount(disarm)`，双保险；`canLoad` 里 `!loadingMore` 挡住单次滚动重复发请求。
- git 回归测试有效：临时删掉 `watch` 后新用例立刻红（101 → 1 failed），恢复全绿。

### 实际跑过的测试
- `go test ./internal/model/ ./internal/cfgmigrate/ -count=1` → ok
- `go test ./internal/handler/ -run 'Persist|Config|OpenAPI' -count=1` → ok
- `./scripts/vitest-run.sh web/src/components/git/__tests__/GitCommitList.test.ts` → 101 passed
- `./scripts/vitest-run.sh web/src/components/settings/__tests__/settingsFieldMap.test.ts web/src/composables/__tests__/useSettingsConfig.test.ts scripts/gen-settings-index.test.ts` → 227 passed
- 探针（已删）：PATCH `{"chat":{"compaction":{"enabled":false}}}` → 快照 `{false,0,0}`、`Configured()=false`、`compactionSettings().Disabled==false`（C-S1 证据）；`enabled:"yes"`/`123` 均 200 写盘（C-L4 证据）；模拟 load-more 连续失败 4 轮，`load-more` 持续累加（C-M4 证据）。

### 未验证
- 未在真实浏览器里走 git 历史下拉与设置页；未审 compaction 算法本身（另一 agent 负责）。

---

## 二次确认结果（2 个只读子智能体逐条回代码核对）

11 条中 10 条成立，1 条不成立（C-L3），2 条需修正措辞/级别：

| 编号 | 确认 | 说明 |
|---|---|---|
| C-S1 | 成立 | 探针实测 `Disabled=false Reserve=0 Keep=0`；建议加 `EnabledSet bool \`yaml:"-"\`` presence 字段（cfgmigrate 会跳过 `-` 标签，不用升版本号） |
| C-M1 | 成立 | 补：`anthropic.go` 的 `finish` 对「没收到 message_stop 就 EOF」只要已有内容就当成功，比另两个协议更宽，也应对齐（已收到 `stop_reason` 的网关仍算正常） |
| C-M2 | 需修正：降为轻微 | 行为属实且是刻意设计（`compaction_test.go:634` 把 8k→6000 钉成期望）；「文案说取较早者」不准确——用户文档/设置页只说「0=默认 16384，-1=不留预留（只按 75% 触发）」，「取较早者」只在内部设计文档里。保留行为，改文案 |
| C-M3 | 成立 | 探针实测 3 次尝试各 100/50 返回 `{100,50}`，应为 300/150；`PromptTotal` 取最大不能相加，身份字段取最后一次非空 |
| C-M4 | 成立 | 探针模拟连续 4 轮失败 → `load-more` emit 5 次；`useGitHistoryView` 的 `!resp.ok return` 与 `catch {}` 都吞错、`hasMore` 保持 true；`GitCommitList` 只有整页 `error` prop，没有 loadMore 失败态 |
| C-M5 | 成立 | `TaskHistoryTab` 只在三处 arm，`loadMoreExecutions` 追加后无 re-arm；`AcpSessionDrawer` 哨兵节点不换、ref 只赋一次；其余三处（MailList / SessionSearchDrawer / SettingsAgentSessions）已确认没问题 |
| C-L1 | 成立（与 pi 同做法，属刻意设计） | 每回合最多触发一次（`lengthRecoveryAttempted`）；只在注释补一句 |
| C-L2 | 成立 | 注释说「zero value = enabled」实际 `Enabled=false`，正是 C-S1 的土壤 |
| C-L3 | **不成立** | watch 对 getter 返回的数组逐元素比较，长度不变不触发；而实际「整体替换」的路径（切分支/换仓库/刷新）都会经过 `hasMore=false` 或 `commits=[]`，长度或 hasMore 必变。可选优化：依赖改 `props.commits` 引用更稳 |
| C-L4 | 成立（既有缺口） | 探针实测 `enabled:"yes"`/`123`、`auto_rename_enabled:"yes"` 均 200 写盘；`123` 让下次启动 `yaml.Unmarshal` 失败 `os.Exit(1)`；`reserve_tokens:"abc"` 因类型断言失败也放行 |
| C-L5 | 成立 | `TestPersist_ChatCompaction` 只断言 YAML 与 ConfigInstance，不看快照/生效结果；`edge_test.go:886` 只测带非零旋钮的组合 |

---

## 修复结果（2 个并行子智能体按文件分组，1 处我补的接线）

### 已修

| 编号 | 修复内容 |
|---|---|
| C-S1 | `CompactionConfig` 加 `EnabledSet bool \`yaml:"-" json:"-"\``；`Configured()` 认它；`defaults.go:245` 无条件置 `EnabledSet=true`；`settings.go` 的 `applyConfigPatch` 收到 `enabled` 时置 `EnabledSet=true`；确认 `cfgmigrate` 跳过 `-` 标签（`TestConfigKeysSnapshot` 绿） |
| C-M1 | `anthropic.go:622` 读流错误包 `ErrIncomplete`；`anStreamState` 新增 `sawStop`，`finish()` 只有「既无 message_stop 也无 stop_reason」才发 `ErrIncomplete` |
| C-M3 | `streamSummary` 新增 `foldSummaryUsage`，逐次累加计数器（`PromptTotal` 取最大，身份字段取最后非空）；成功路径也返回累加值 |
| C-L4 | `validatePatchValues`：`enabled` 非 bool → 400；两个旋钮非 number → 400 |
| C-M2 | 文案：`configuration.md:160` 与设计文档补「预留超过窗口 1/4 时退回 75%」；`compaction.go` 注释注明已写进用户文档 |
| C-L1 | `run.go:1070` 补注释（按请求值判，与 pi 同做法） |
| C-L2 | `CompactionSettingsSnapshot` 注释改成「零值 = 从未发布，由调用方按默认开启处理」 |
| C-M4 | `useGitHistoryView` 新增 `loadMoreError` / `retryLoadMore`，`!resp.ok` 与 `catch` 都置错；`GitCommitList` 加 `loadMoreError` prop + 底部失败条与重试按钮，watch 带 `loadMoreError` 守卫；`GitHistoryContent` 与 `GitHistoryDrawer` 都接上；新 key `git.history.loadMoreError` |
| C-M5a | `useTaskHistory` 新增 `loadMoreError` / `retryLoadMoreExecutions`；`TaskHistoryTab` 新增 watch（`allExecutions.length/hasMore/loadingMore/loadMoreError`）重新 arm，失败时 teardown；底部失败条 + 重试；新 key `task.exec.loadMoreFailed`；5 个既有测试的 mock 补字段 |
| C-M5b | `AcpSessionDrawer` 的 watch 合并 `[sentinelRef, acpSessions.length, nextCursor, acpSessionsLoading]`；loading 期间不 arm，失败/空页不 re-arm |
| C-L3 | 不成立，未改行为；顺手把 watch 依赖从 `props.commits.length` 改成 `props.commits` 引用（更稳） |
| C-L5 | 补测试：`TestPersist_ChatCompactionExplicitFalseOnly`、`TestPersist_ChatCompactionRejectsWrongTypes`、`edge_test.go` 补 `EnabledSet` 组合与零值未发布 |

### 额外补的

- `GitHistoryDrawer.vue` 也渲染 `GitCommitList`，原本没传 `loadMoreError` / `@retry-load-more`（新 prop 默认 `''` 会让那个宿主在失败后仍会 re-arm）。补了 prop 与事件接线，跑 `GitHistoryDrawer.component.test.ts` / `GitHistoryDrawer.test.ts` / `GitCommitList.test.ts` 138 用例通过。

### 修复后复跑

- `go test ./internal/model/ ./internal/cfgmigrate/ ./internal/agentcore/llm/ ./internal/agentcore/compaction/ -count=1` → ok
- `go test ./internal/agentcore/ -run 'Truncat|Compact|Usage' -count=1` → ok
- `go test ./internal/ai/backends/builtin/ -count=1` → ok
- `go test ./internal/handler/ -run 'Persist_ChatCompaction|Patch' -count=1` → ok
- `./scripts/vitest-run.sh` git / task / acp 相关 15 个文件 374 用例 → 全过
- `./scripts/vitest-run.sh web/src/i18n/__tests__/supportedLocales.test.ts web/src/i18n/__tests__/literalKeys.test.ts` → 通过
- `gofmt -l`（改动文件）→ 无输出；`go vet` 四个包 → 无告警

### 未跑 / 已知既有问题

- 未跑全量 `go test ./...`、全量 vitest、`npm run build`。
- `web/src/components/common/__tests__/designTokens.css.test.ts` 有 1 个**既有**失败（`ProxyDirectionExamplesModal.vue` 用了未定义的 `--font-size-base`，main 上 `17a579d2c` 的代码），与本次改动无关，未动。
- 未在真实浏览器里走 git 历史下拉与设置页；未在真实模型端点上验 Anthropic 断流重试与 split-turn。

---

## 未验证（两轮共同）
- 全量 `go test ./...`、全量 vitest、`npm run build` 均未跑。
- 未起真实服务/真实模型走查、未做浏览器肉眼走查。
- 未在真实模型端点上验证 compaction 的实际触发阈值、split-turn 行为、Anthropic 断流重试。
