# 测试稳定性整治：实施计划

- 日期：2026-12-29
- 分支：`fix/test-stability`（worktree `/home/loadmin/clawbench-flaky`）
- 设计文档：`docs/plans/2026-12-29-test-stability-design.md`
- 执行方式：多个子智能体按目录并行；主控收口。**全程只提交到本分支，不 push、不合主线。**

---

## 分工总览

| 任务 | 范围 | 改什么 | 验证 |
|---|---|---|---|
| T1 | `cmd/bridge/coverage_test.go` | 探针临时端口 → 固定不可达端口 1 | `go test ./cmd/bridge/ -run TestRunOnce_ErrorsAndProtocolFlow -count=20` |
| T2 | `internal/portregistry/bridge_forward_test.go` | `waitFrame`/`waitCommand` 超时 3s→15s 并打印已收帧；`StartSkipsWhenDeviceCannotListen` 的 50ms sleep 改轮询 | `go test ./internal/portregistry/ -count=3`、`-race` |
| T3 | `internal/i18n/` | 并发安全（bundle 读/写加锁）+ `-race` 压力测试 | `go test -race ./internal/i18n/ -run TestConcurrent` |
| T4 | Go 测试固定 sleep 分批 | 见 §T4 分批表 | 各包 `go test` |
| T5 | 前端测试固定 sleep | 见 §T5 分批表 | 各文件 `npx vitest run` |
| T6 | `e2e/specs/knowledge-base.spec.ts` | `TODO(flaky)` 断言改等导入完成 + 失败诊断 | 仅静态检查（本地不跑全量 e2e） |

---

## T1 · cmd/bridge 探针（A）

文件：`cmd/bridge/coverage_test.go`

```go
// 现在
ln, err := net.Listen("tcp", "127.0.0.1:0")
if err != nil {
    t.Fatal(err)
}
closedPort := ln.Addr().(*net.TCPAddr).Port
_ = ln.Close()
...
cmd, _ := json.Marshal(wsCommand{ID: "p1", Type: "probe", Host: "127.0.0.1", Port: closedPort})
```

改成（与 PR #874 的 `7279a8ba4` 一致）：

```go
// 用固定端口 1（非管理员无法占用、系统服务通常不监听）而不是先开再关的
// 临时端口：后者会被系统放回临时端口池，并行跑的其他测试包可能正好监听上它，
// 导致 probe 被误判为可达（CI 上偶发过一次）。probeTarget 不接受端口 0。
const unreachablePort = 1
...
cmd, _ := json.Marshal(wsCommand{ID: "p1", Type: "probe", Host: "127.0.0.1", Port: unreachablePort})
```

验证：`go test ./cmd/bridge/ -run TestRunOnce_ErrorsAndProtocolFlow -count=20`。

---

## T2 · portregistry 等待（B）

文件：`internal/portregistry/bridge_forward_test.go`

1. `waitCommand` / `waitFrame`（各在文件 ~51 行、~67 行）：
   - `time.After(3 * time.Second)` → `15 * time.Second`；
   - 超时消息带上「已收到的类型」便于下次定位；
   - 收到不匹配类型时继续循环（现状如此），但记下已见类型。
2. `TestBridgeForward_StartSkipsWhenDeviceCannotListen`（~292 行）：
   - 现状：`time.Sleep(50 * time.Millisecond)` + `drain:` 清空通道，赌 `notifyAttach` 的异步同步跑完。
   - 改成：轮询条件「`r.ports[localPort]` 的 active 状态已是 false」或直接等 `syncBridgeForwardLocked` 可观测的副作用；不再用 sleep + 清空通道。
   - 断言部分保留「不得再收到 listen 命令」（用一个短超时但非固定时长依赖：等 `r` 状态稳定后再取通道）。
3. 检查通道容量（`commands: 16`、`frames: 64`）是否够，避免发送方阻塞。

验证：`go test ./internal/portregistry/ -count=3`、`go test -race ./internal/portregistry/ -count=1`。

---

## T3 · i18n 并发（C）

文件：`internal/i18n/i18n.go`、新建 `internal/i18n/concurrent_test.go`

1. 给 bundle 的读路径加保护：`Localizer` / `LocalizerForLocale` / `T` 不直接裸读全局 `bundle`；用 `sync.RWMutex`（或 `sync.Once` 保护初始化）包住，避免并发读时被懒写。
2. 写压力测试：32 goroutine × 200 次 × 6 个 locale（`zh`/`en`/`zh-CN`/`en-US`/空/`fr`），调 `T(loc, "PushFileDownloadFailed")` 等几条带模板数据的 key。
3. 用 `-race` 跑。

注意：本机 `-race` 已跑过不崩（可能是写方在 Windows 上才触发）；测试的价值是**钉住并发读路径**，不是复现崩溃。

验证：`go test -race ./internal/i18n/ -run TestConcurrent -count=3`。

---

## T4 · Go 测试固定 sleep（D）

现状：`time.Sleep` 共 424 处、167 个文件。**只改「结果取决于计时」的**，按目录分 4 批并行。

判据：
- **要改**：sleep 后立刻断言某个异步结果（如 `assert` 某个状态、读某文件），也就是「等条件」写成了「等时间」。
- **可留**：故意让后台 goroutine 跑一会儿、或者本来就是测超时行为的；但要在该行补注释说明为什么必须 sleep。

分批（按 sleep 密度）：

| 批 | 目录/文件 | sleep 数 | 备注 |
|---|---|---|---|
| T4-a | `internal/ws/manager_test.go`、`internal/ws/events_test.go` | 20 + 6 | 大量 500ms/2s 等待，先看能否改 `require.Eventually` |
| T4-b | `internal/ssh/server_test.go`、`internal/terminal/terminal_test.go`、`internal/terminal/ssh_test.go` | 17 + 14 + 4 | 终端/SSH 就绪等待 |
| T4-c | `internal/filewatch/filewatch_test.go`、`internal/metricspusher/metrics_pusher_test.go`、`internal/proxy/reverse_proxy_test.go` | 14 + 13 + 11 | 文件监听/指标推送/反向代理 |
| T4-d | `internal/service/*_test.go`（`session_runtime_test.go` 13、`forge_task_trigger_test.go` 11、`chat_test.go` 5、`background_turn_test.go` 5 等）、`internal/ai/acp_*`、`internal/rag/cluster_worker_test.go`、`internal/push/wechat/login_test.go`、`internal/handler/tunnel_control_test.go`、`internal/handler/connection_device_ws_test.go` | ~60 | 面广但每文件少 |

统一做法：
- 用已有的 `waitFor(t, timeout, cond)` 模式（`internal/terminal/foreground_test.go:47` 是范本），或 testify 的 `require.Eventually`。
- 轮询间隔 10~20ms，上限 3~5s（按场景）。
- 不调大全局超时。

每批验证：该目录 `go test` 通过；改过的文件用 `-count=3` 再跑一次。

---

## T5 · 前端测试固定 sleep（E）

现状：`await new Promise(r => setTimeout(r, ...))` 共 207 处、28 个文件。

优先文件（按数量）：

| 文件 | 数量 |
|---|---|
| `web/src/components/__tests__/forgePanel.test.ts` | 56 |
| `web/src/utils/__tests__/codeMirrorSearchPanel.test.ts` | 34 |
| `web/src/composables/__tests__/useGroupMembers.test.ts` | 12 |
| `web/src/components/__tests__/TocPanel.test.ts` | 12 |
| `web/src/composables/__tests__/useChatStream.test.ts` | 11 |
| `web/src/components/forge/__tests__/ForgeDetail.annotations.test.ts` | 11 |
| 其余（`appLog`、`usePortForward`、`useChatSession`、`WallpaperSetting`、`UsageStatsPanel`、`useSingleTab`、`DateTimeField` 等） | 各 4~8 |

做法：
- 用 `vi.waitFor(() => expect(...))` 或 `await flushPromises()`（项目已有 55 处 `vi.waitFor` 用法）。
- 测试「防抖 / 定时器」的用 `vi.useFakeTimers()` + `vi.advanceTimersByTime()`。
- 顺带复跑确认 4 个已知并发假失败文件：`useFreeDialog.test.ts`、`useLiveShare.test.ts`、`plugins/todo/plugin.test.ts`、`ChatMessageList.test.ts`。

验证：每个改过的文件 `npx vitest run <file>`；最后 `npm run typecheck`。

---

## T6 · e2e TODO(flaky)（F）

文件：`e2e/specs/knowledge-base.spec.ts:234`

现状：`await expect(page.locator('.kb-doc').filter({ hasText: dirFileA })).toBeVisible(...)`，注释说曾有一次只进了顶层文件。

做法：
- 断言前先等「导入完成」信号（summary toast 或列表稳定）；
- 失败时把导入 summary 打印出来（added/skipped 计数），便于判断是服务端还是前端丢的。

验证：静态检查（本地不跑全量 e2e）。

---

## 收口（主控）

1. `go build ./...`
2. 受影响包 `go test`（`cmd/bridge`、`internal/portregistry`、`internal/i18n`、`internal/ws`、`internal/ssh`、`internal/terminal`、`internal/filewatch`、`internal/metricspusher`、`internal/proxy`、`internal/service`、`internal/ai`、`internal/rag`、`internal/push/wechat`、`internal/handler`）
3. 前端：`npx vitest run` 改过的文件 + `npm run typecheck` + `npm run build`
4. 按主题分组提交到 `fix/test-stability`（不 push、不合主线）
5. 汇报：改了什么、验证结果、还剩哪些未改的 sleep 及原因
