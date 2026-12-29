# 测试稳定性整治：设计

- 日期：2026-12-29
- 基线：`main` = `7465ae1a1`（工作分支 `fix/test-stability`，独立 worktree `/home/loadmin/clawbench-flaky`）
- 目标：把「每次开 PR 都要花大量时间处理偶发失败」这件事从根上解决掉。
- 原则：**只修不确定性，不调大超时压绿；作用有限又不稳的用例宁可删掉；核心行为必须有覆盖。**

---

## 1. 问题是什么

近一周（12-22 ~ 12-29）每次开 PR，CI 里总有 1~3 个 job 偶发失败，重跑就过。翻完全部失败运行的日志（`gh api .../actions/runs` + 每个失败 job 的完整日志，逐个抓 `--- FAIL:` / `FAIL  web/`）后，结论是两类：

**第一类：真·偶发（会反复咬人，必须根治）**

| 用例 | 命中次数 | 根因 |
|---|---|---|
| `TestRunOnce_ErrorsAndProtocolFlow`（`cmd/bridge/coverage_test.go`） | 1 | 探针测试先 `net.Listen(":0")` 再 `Close()`，端口回到系统池，并行跑的其他测试包正好监听它 → probe 被判「可达」。PR #874 的第 3 个提交（改用固定不可达端口 1）**没合进主线**。 |
| `TestBridgeForward_InboundStreamDialsServerSideTarget`（`internal/portregistry/bridge_forward_test.go`） | 1 | `waitFrame` 硬等 3 秒（`time.After(3s)`），Windows 慢 runner 上偶尔等不到 `data` 帧。同文件 `TestBridgeForward_StartSkipsWhenDeviceCannotListen` 还靠 `time.Sleep(50ms)` + 清空通道来绕过 `notifyAttach` 异步，是同一类脆皮的温床。 |
| feishu 包 `fatal error: concurrent map read and map write` | 1 | 崩溃栈：`TestDownloadFailureText` → `common.T` → `i18n.T` → `go-i18n` `MessageTemplate.execute`（`message_template.go:74`）读 `PluralTemplates` map 时被并发写。**未定位到写方**（见 §4 风险）。 |
| `TestServiceHoldsOnlySessionRuntime`（archguard） | 4 | 曾因 webhook 辅助写进 `internal/service` 违反分层守卫（已修）。属「自己引入」而非环境偶发，但说明守卫会在 PR 阶段挡住合并。 |
| `TestLookupSessionProjectPathAny_ArchivedIsFound`（Windows） | 5 | 断言用 `"/project"`，Windows 入库时被归一化成 `D:\project`（已修，改用 `store.NormalizeProjectPath`）。 |
| `TestNoNewHardcodedUserVisibleCJKFrontend`（Windows） | 5 | `galleryPrefix` 用反斜杠，Windows 上 `rel` 已 `ToSlash`，整目录被判成硬编码中文（已修，改成正斜杠）。 |
| `TestSessionExecutor_Finalize_WithBlocks_Timeout`（Windows） | 1 | 1ms 超时 + `time.Sleep` 赌计时器（Windows 计时粒度 ~15ms），`ctx.Err()` 还是 nil（已修，改 `<-ctx.Done()` 等真的到期）。 |
| `TestMonitor_ExpiredStopsPromptly`（Windows） | 1 | `Start()` 后立刻断言 `isStarted()`，与监控 goroutine 抢跑（已修，删掉这条与行为无关的调度断言）。 |
| `TestSession_HandleResize_ClosedSession` | 1 | 报错取决于已终止 PTY 的 `Setsize` 是否恰好失败（已修，锁内读 `closed`，关闭即拒绝）。 |

**第二类：改代码没跟上（一次性，修了就没了）**

`designTokens.css.test.ts` 未声明 token（4 次，已随代码修正）、`workflowStartInput.test.ts` 契约断言（2 次，已修）、`TestServeLiveShareNotesMinutes_...` / `TestValidateNodeChatFiles`（Windows，已修）。

**第三类：潜在隐患（还没炸，但结构上会炸）**

- Go 测试里 `time.Sleep` 共 **424 处**，分布在 **167 个文件**（`internal/ws/manager_test.go` 20 处、`internal/ssh/server_test.go` 17 处、`internal/terminal/terminal_test.go` 14 处…）。
- 前端测试里 `await new Promise(r => setTimeout(r, ...))` 共 **207 处**，集中在 28 个文件（`forgePanel.test.ts` 56 处、`codeMirrorSearchPanel.test.ts` 34 处）。
- 并发跑全量 vitest 时会假失败的：`useFreeDialog`、`useLiveShare`、`plugins/todo/plugin.test.ts`、`ChatMessageList.test.ts`（超时）、`materialIcons.lazy.test.ts`。
- `e2e/specs/knowledge-base.spec.ts:234` 有 `TODO(flaky)`（文件夹导入只进了顶层文件）。

---

## 2. 决策

| # | 决策 | 理由 |
|---|---|---|
| D1 | **A：把 PR #874 的第 3 个提交（bridge 探针改用固定不可达端口）拿过来** | 一行改动、现成的修法，直接消掉一类偶发。 |
| D2 | **B：`bridge_forward_test.go` 的等待改成「事件通知 / 轮询条件」而不是硬等固定时长** | 3 秒硬超时在慢 runner 上就是掷骰子；`StartSkipsWhenDeviceCannotListen` 的 50ms sleep 同理。 |
| D3 | **C：feishu/i18n 的并发 map 崩溃——先加一层防护 + 写压力测试**，不在本轮追求「找到唯一写方」 | 崩溃栈在第三方库的 `MessageTemplate.execute`，只读一侧；本轮做到「并发调用不再崩 + 有测试钉住」。 |
| D4 | **D：系统扫一遍 Go 测试里的固定 sleep**，只改「结果取决于计时」的那批，改成 `waitFor`/`require.Eventually` 轮询条件；纯「让后台 goroutine 跑一会儿」的可以留，但要在文件里说明原因 | 不一刀切，避免大范围改动引入新风险。 |
| D5 | **E：前端 28 个文件里的固定 sleep 同理**，用 `vi.waitFor` / `flushPromises()` 替代；高频文件优先 | 项目已有 55 处 `vi.waitFor` 用法，照它来。 |
| D6 | **F：e2e 的 `TODO(flaky)`**：要么把断言改成「等导入完成再断言」，要么补一条失败时抓 summary toast 的诊断 | 至少让它下次失败时能说清是服务端还是前端丢的。 |
| D7 | **不改 `vitest.config.ts` 的超时 / 并发配置** | AGENTS.md：修法是消除不确定性，不是调大超时压绿。 |
| D8 | **全部在独立 worktree + 独立分支做，先不合主线** | 用户要求。 |

---

## 3. 实施拆分（编号步骤）

1. **A · bridge 探针**：`cmd/bridge/coverage_test.go` 的 `TestRunOnce_ErrorsAndProtocolFlow` 里 `net.Listen(":0")`+`Close()` 换成固定端口 1（`const unreachablePort = 1`），并加注释说明为什么不能用临时端口。
2. **B · portregistry 等待**：
   - `fakeForwardBridge.waitFrame` / `waitCommand` 的 `time.After(3 * time.Second)` 改成更宽裕的上限（如 15s）**并且**在超时消息里打印当前已收到的帧类型，便于下次定位。
   - `TestBridgeForward_StartSkipsWhenDeviceCannotListen` 的 `time.Sleep(50ms)` + 清空通道 → 改成「等到 `syncBridgeForwardLocked` 的效果可观测（映射状态 inactive）」的轮询。
   - `attachFakeForwardBridge` 的帧通道容量（64）与命令通道（16）确认足够，避免阻塞发送方。
3. **C · i18n 并发**：
   - 给 `internal/i18n` 的 `LocalizerForLocale` / `T` 加并发安全（`sync.RWMutex` 或 `sync.Once` 保护 bundle 初始化），并写一个 `-race` 压力测试（32 goroutine × 200 次 × 6 个 locale）。
   - 记录：本机 `go test -race ./internal/i18n/` 已通过，但 Windows CI 上崩过；压力测试要能覆盖 `PluralTemplates` 的并发读。
4. **D · Go 测试固定 sleep 排查**：
   - 按目录分组（`internal/ws`、`internal/ssh`、`internal/terminal`、`internal/filewatch`、`internal/service`、`internal/ai`、`internal/metricspusher`、`internal/proxy`、其余）。
   - 每个文件先判断 sleep 是「等条件」还是「等时间」：前者改轮询，后者保留并补一行注释说明。
   - 抽一个共享 helper（`internal/testutil/wait.go` 或各包已有的 `waitFor`）避免每处重复写。
5. **E · 前端固定 sleep**：
   - 先处理 top 5 文件（`forgePanel.test.ts` 56、`codeMirrorSearchPanel.test.ts` 34、`useGroupMembers.test.ts` 12、`TocPanel.test.ts` 12、`useChatStream.test.ts` 11）。
   - 用 `vi.waitFor(() => expect(...))` / `await flushPromises()`。
   - 顺带把已知并发假失败的那 4 个文件单独复跑确认（`useFreeDialog`、`useLiveShare`、`plugins/todo/plugin.test.ts`、`ChatMessageList.test.ts`）。
6. **F · e2e TODO(flaky)**：`e2e/specs/knowledge-base.spec.ts:234` 的断言改成等「导入完成」信号，失败时打印导入 summary。
7. **收口**：`go build ./...`、受影响包 `go test`、`npx vitest run` 受影响文件、`npm run typecheck`、`npm run build`；全部通过后**只提交到 `fix/test-stability`，不推、不合主线**。

---

## 4. 风险与未定项

- **C 的写方没找到**：崩溃栈只显示「读」的一侧（`MessageTemplate.execute` 读 `PluralTemplates`），没有第二个 goroutine 的写栈。可能写方在 `go-i18n` 内部首次解析时懒写入，也可能是某个测试并发改了 bundle。本轮用「加锁 + 压力测试」兜住，但**不保证根治**；若压力测试复现出写方，再单独处理。
- **D/E 改动面大**：167 个 Go 文件 + 28 个前端文件。本轮只改「结果取决于计时」的，不追求把 424 处 sleep 全清掉。
- **不改 CI 配置**：超时、并发数、重跑策略都不动。
- **不合主线**：用户明确要求先放本地独立工作区。

---

## 5. 验收

- `cmd/bridge` 探针用例连续跑 20 次全过；`internal/portregistry` 全包连续跑 5 次全过（含 `-count=3`）。
- `go test -race ./internal/i18n/ ./internal/push/...` 通过。
- 改过的 Go 测试文件所在包 `go test` 通过；改过的前端测试文件 `npx vitest run` 通过。
- `npm run typecheck`、`npm run build` 通过。
- 分支 `fix/test-stability` 上有一组按主题分的提交，**未 push、未合主线**。

---

## 6. 已拍板 / 仍待确认

**已拍板**
- 全做（A/B/C/D/E/F 六项）。
- 写方案文档 + 计划文档。
- 启动多智能体并行干。
- 干完先别合主线，放本地独立工作区。

**仍待确认**
- 无。
