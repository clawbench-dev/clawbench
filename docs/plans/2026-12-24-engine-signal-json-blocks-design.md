# 调度信号改 JSON 围栏块（cb-schedule，引擎私有）

> 日期：2026-12-24
> 状态：已实施（2026-12-24）
> 命名：用户拍板「Card 是给用户看的东西，调度信号不该占用」——围栏语言 **`cb-schedule`**、顶层 JSON 键 **`schedule`**；卡片自己的 `cb-card` / `card` 不动。通用扫描包 `internal/blockfence`（Go）/ `web/src/utils/blockFence.ts`（TS）。
> 关联：`internal/grouprouting/`、`internal/plugin/workflow/`、`internal/blockfence/`、`internal/cardkit/`、`internal/service/group_prompt.go`、`web/src/utils/groupRouting.ts`、`web/src/utils/blockFence.ts`、`web/src/utils/engineTags.ts`、`cmd/acp-mock/main.go`

## 1. 要解决的问题

群聊调度（主持人点名 / 密送 / 结束 / 目标达成）与工作流调度（分支路由 / 入口澄清结束）原先由模型输出平台自造的 XML 标签。模型写非训练分布的语法容易出错，而且与平台自己的卡片围栏块是两套写法。统一借「围栏代码块 + 一个 JSON 对象」这个外壳，另起名字 `cb-schedule`（不是卡片）。

## 2. 已拍板的决策（用户确认）

| # | 决策 | 说明 |
|---|---|---|
| 1 | 借外壳、不进卡片体系 | 复用围栏 + JSON 的读取规则，但它是**引擎私有调度块**：解析后从气泡正文里摘掉，不进 `cardkit` 注册表、不画成卡片、不加载卡片模块。 |
| 2 | 旧 XML 完全不认、不迁移 | 不做任何向后兼容，不留旧解析分支。项目未发布，老数据由用户直接清掉。 |
| 3 | 按用途分开命名五个信号 | `group-mention` / `group-end` / `goal-satisfied` / `workflow-route` / `clarify-done`。 |
| 4 | 名字叫 CB 调度 | 围栏 `cb-schedule`，JSON 顶层键 `schedule`（卡片是 `cb-card` / `card`）。 |

## 3. 写法

一个信号 = 一个 `cb-schedule` 围栏代码块，内容恰好一个 JSON 对象：顶层只有 `schedule` 与可选 `data`（对象）。**围栏必须独占一行**（≤3 空格缩进、可在列表项内；引用块或 4 格缩进代码块不算）。

```cb-schedule
{"schedule":"group-mention","data":{"targets":["A","B"],"text":"请你们各自独立作答"}}
```

| data 字段 | 类型 | 说明 |
|---|---|---|
| `targets` | 字符串数组 | 必填、非空；每项 trim 后非空，空项丢弃。**每项必须是 JSON 字符串**（`null`/数字 → 整块非法，Go 与 TS 一致） |
| `text` | 字符串 | 指令 / 密送内容；缺省或非字符串 = 空串 |
| `private` | 布尔 | `true` = 密送；非布尔按 `false` |
| `mode` | 字符串 | 仅 `"parallel"`（大小写不敏感）= 并发；缺省/未知/非字符串 = 串行，不判非法 |

其余四个是状态块（无 data）：

```cb-schedule
{"schedule":"group-end"}
```
```cb-schedule
{"schedule":"goal-satisfied"}
```
```cb-schedule
{"schedule":"workflow-route","data":{"route":"<边 id>"}}
```
```cb-schedule
{"schedule":"clarify-done"}
```

## 4. 共享扫描器：`internal/blockfence`（新 Go 叶子包）

围栏扫描规则只保留一份：`internal/blockfence`（不 import 任何内部包）。`cardkit` 用 `CardLanguage = "cb-card"`（读 `card` 键），调度信号用 `ScheduleLanguage = "cb-schedule"`（读 `schedule` 键）；**两种语言互不认**：`cb-card` 不会被 `Scan(text, ScheduleLanguage)` 读到，`cb-schedule` 也不会被当卡片读；混用顶层键的块判非法。

```go
const (
    CardLanguage     = "cb-card"
    ScheduleLanguage = "cb-schedule"
)

// 调度的五个名字（schedule 键的值，闭合集合）
const (
    SchedGroupMention  = "group-mention"
    SchedGroupEnd      = "group-end"
    SchedGoalSatisfied = "goal-satisfied"
    SchedWorkflowRoute = "workflow-route"
    SchedClarifyDone   = "clarify-done"
)

type Block struct {
    Start, End int
    Raw        string
    Content    string
    Language   string          // 请求的语言
    Name       string          // 顶层名字（card / schedule 键的值）
    Data       json.RawMessage // 顶层 data；nil = 缺省或非法
    Valid      bool            // 单一 JSON 对象、仅「名键 + data」、名字非空、data（如存在）为对象
    Reason     string
}

func Scan(text, language string) []Block
func Replace(text, language string, hit func(Block) bool, fn func(Block) string) string
```

- `readBlock` 按语言选键名（`schedule` / `card`）；JSON 不可解析时用正则 `"(?:card|schedule)"\s*:\s*"…"` 兜底捞名字（`Name` 仍可读，状态块 fail-closed 靠它）。
- `FenceLanguage` 词匹配大小写不敏感（`languageOf` 转小写）。
- `cardkit` 的 `Extract` 调 `blockfence.Scan(text, blockfence.CardLanguage)`，其余校验（注册表、属性、platform-only）不变；`cardkit.FenceLanguage` 是 `blockfence.CardLanguage` 的别名。
- 前端镜像 `web/src/utils/blockFence.ts`：`scanBlocks(text, language)` / `stripBlocks` / `replaceBlocks`，字段 `start/end/raw/content/language/name/data/valid`。

## 5. `internal/grouprouting`（导出 API 名字不变）

`Parse`、`StripProtocolTags`、`StripEndTag`、`StripGoalSatisfied`、`ReplaceMentions`、`MentionFromBlock` 与 `Result` / `MentionEntry` / `MentionGroup` / `BccEntry` 保持。

解析/剥离规则：

- 只把 `Scan(text, ScheduleLanguage)` 扫到的 `cb-schedule` 块当信号；块外文字即 Before / After（首个 public mention 块之前 / 最后一个 public mention 块之后；范围内所有引擎块都去掉）。
- **状态块**（group-end / goal-satisfied / workflow-route / clarify-done）：`Name` 精确等于即认作信号并剥离，**JSON 畸形也认**（fail-closed：半截块不漏给用户）。字符串内部的 `"schedule":"goal-satisfied"` 只是文字，不算块。
- **group-mention**：`Valid` 且 `data.targets` 为非空字符串数组（每项 trim 非空）才解析；否则在解析/显示层**不解析、不剥离**（块原文留在正文），而在注入边界整块丢弃（fail-closed）。
- 跨组去重（前一组点过的成员不进后一组）不变。
- 完全不再识别 `<clawbench-*` 旧标签。

| 函数 | 行为 |
|---|---|
| `StripProtocolTags(text)` | 没任何引擎块 → 返回原文（不改空白）；否则 group-mention：public → `text`、private → 删、非法 → 整块删；状态块删；trim |
| `StripEndTag(text)` | 只删 `Name` 为 group-end / goal-satisfied 的块（不论 JSON 是否有效）；没命中返回原文；命中才 trim |
| `StripGoalSatisfied(text)` | 只删 goal-satisfied 块（单聊边界用）；没命中返回原文 |
| `ReplaceMentions(text, fn)` | 每个 group-mention 块：合格 → `fn(entry)`；不合格 → `fn(nil)`（调用方通常返回空串，整块丢） |

Go 与 TS 的围栏词预筛选必须**大小写不敏感**（`hasScheduleWord`），否则 `CB-SCHEDULE` 会被解析却剥离不了（已由语料 `uppercase_fence_*` 钉住）。

### 双端语料

`internal/grouprouting/testdata/parity_corpus.json`（TS `web/src/utils/__tests__/groupRoutingParity.test.ts` 读同一份）：正常/畸形 mention、private、mode、跨组去重、状态块、块外文字、围栏规则（引用块/缩进/嵌套/列表项/未闭合）、`CB-SCHEDULE` 大写、`targets` 含 `null`、无块保留空白等。

## 6. 后端其它模块

### `internal/plugin/workflow`
- `routetags.go`：`injectRouteLabels` 判重看是否已有 `workflow-route` 块；`routeInstruction` 教 JSON 块示例（围栏示例独占行）；`parseRoutes` 取合格 `workflow-route` 的 `data.route`（非空字符串），去重保序；`stripRouteTags` 删全部 `workflow-route` 块；`stripTagFromMessage` 按块名解码后删再条件写回。
- `clarify.go`：`hasClarifyDone` / `stripClarifyDone` 用 `blockHasSignal(text, SchedClarifyDone)` 与 `Replace`。

### `internal/service/group_prompt.go`
所有示例改新写法（`promptMentionExample` 等常量；示例块独占行，注意别把闭合围栏拼进句子）。

### `cmd/acp-mock/main.go`
群聊/巡航/路由/澄清回复输出 `cb-schedule` 块（`mockSchedule`）。

### 注释 / 文档 / 契约
`openapi.yaml`、`docs/spec`、随包 skill、服务端注释同步；不再出现 `<clawbench-*>` 旧标签。

## 7. 前端

- `web/src/utils/blockFence.ts`：TS 镜像（见 §4）。
- `web/src/utils/groupRouting.ts`：导出 API 名保持。`serializeMentionCards` 每个成员一个 public 块（`targets:[id]`），带 note 时再加一个 `private:true` 块（块间 `\n`）；note 里的围栏串（` ``` `/`~~~`）被剥掉防止提前闭合。`buildMentionTag` 返回块 + `\n`。`renderMentionChips`：public → @chip + `text`，private 删，畸形块原文保留；`stripGoalSatisfiedTag` 只删 goal-satisfied。
- **发送拼接**：`ChatPanelContent.vue` 把 `mentionText` 拼进正文时用**换行**（`rawText + '\n' + mentionText`）——围栏必须独占一行，用空格拼会让整块解析失效。
- `web/src/utils/engineTags.ts`：删四类状态块（常量取自 `blockFence.ts`）。
- 测试：`groupRouting.test.ts`、`groupRoutingParity.test.ts`、`blockFence.test.ts`、`engineTags.test.ts`、`quoteItem.test.ts`、组件测试、e2e 8 个 spec。

## 8. 验收（已完成）

- `go build ./...`；`go test`：`blockfence`、`cardkit`、`grouprouting`、`plugin/workflow`、`chatcontent`、`rag`、`summarize`、`db`、`handler`、`cmd/acp-mock`、`archguard`、`service` 相关测试通过。
- 前端：`npm run typecheck`、`npm run build`；受影响 vitest 通过。
- 旧标签不再被任何生产代码识别；调度路径无 `cb-card` / `card` 键残留。

## 9. 风险

- 围栏必须独占行：任何把块拼进正文的地方都必须用换行（已修发送路径）。
- 大小写围栏：剥离侧预筛选若大小写敏感会绕过 fail-closed（已修并由语料钉住）。
- Go/TS 类型口径（targets 每项必须字符串、trim、去空、dedup）由共享语料钉住。
