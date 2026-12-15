# 自我提升：改成内置智能体 + 默认直接写（设计）

> 状态：已实现（2026-12-15）
> 日期：2026-12-15
> 取代：`2026-12-14-archived-session-memory-design.md` 里「一次模型调用 → 待审 → 采纳 → 应用」那条链路
> 参考：Hermes Agent 的 background review（`~/.hermes/hermes-agent/agent/background_review.py`）

---

## 1. 一句话

晚上还是批量过一遍归档会话；但**不再是一次模型调用吐 JSON、再进待审等人点**——
改成**派内置智能体去看、去改技能文件，写完即生效**，用户事后看差异、能回退。

调度不动；写入前的那道闸拿掉。

---

## 2. 为什么改

旧链路有三处不如人：

1. **模型看不到别的东西。** 旧路子把托管技能全文硬塞进提示词（每个截 6000 字），
   别的技能只给名字和简介。它没法自己翻目录、也没法读某个技能的正文。
   Hermes 那边后台智能体带 `skills_list` / `skill_view`，自己找、自己读。
2. **待审时看不到会改成什么样。** 旧路子只给一句「该补什么规则」，真正落到哪一行
   要等用户点了应用、再调一次模型生成锚点才知道。用户是在**盲审**。
3. **写入要调两次模型。** 第一次想「该补什么」，第二次想「往哪儿插」。两次之间没人能插话。

还有一条是后来才发现的（见 5.1）：

4. **会话被砍得只剩骨架。** 工具调用只留名字、输入输出全丢；每条消息截 800 字；
   整个会话截 3 万字还砍掉中间。而「怎么做到的」恰恰是技能要记的东西——
   它现在看不到。

改成智能体之后这三条一起没了：自己能看，自己知道自己改了什么，
并且**写入就是一个动作**，不用二次构思。

---

## 3. 已经定下来的事

| 决定 | 取值 | 备注 |
|---|---|---|
| 调度 | **不变**，晚上批量过归档/软删除会话 | 不用 Hermes 的“每轮对话后 fork” |
| 怎么改技能 | 内置智能体（`agentcore.RunSync`）直接改 | 不走外部 CLI、不走 ACP |
| 写入前要不要人点头 | **不要**。默认直接写，事后能回退 | 跟 Hermes 一致 |
| 改文件用什么工具 | 新做一个 **`skill_write`**，加在现有 `skill_list` / `skill_read` 上 | 尽量复用现有技能工具的做法 |
| 「已拒绝 / 别再提」按钮 | **砍掉** | Hermes 没有这个；靠“先读后写”自己看见已经写过 |
| 一次性做完 | 工具 + 调度接线 + 前端状态精简，一次做完 | 不切三步 |

---

## 4. 工具：`skill_write`

加在 `internal/agentcore/tools/skill.go` 里，跟 `skill_list` / `skill_read` 同一套做法：
**按名字查注册表取技能，模型永远给不了路径。**

### 4.1 动作只有两个

| 动作 | 干什么 |
|---|---|
| `patch` | 在 SKILL.md 里精确替换一段：`old_string` → `new_string`，**必须刚好匹配一处** |
| `create` | 新建一个技能，仅 `allow_create_skill` 开着时可用 |

参数：`name`、`old_string`、`new_string`、`create` 时另给 `description` 和 `body`。

### 4.2 硬规则（做在工具里，不指望模型自觉）

1. **只认托管技能。** `SkillLookup` 返回的技能里，`Source.Managed` 为真的才可写。
   用户自己的、Git 装的、市场装的一律拒绝。**（比 Hermes 严——它所有技能都能改）**
2. **先读后写。** 这次运行里没读过这个技能就拒绝写。抄 Hermes 那条
   （`_background_review_read_before_write_guard`）。
3. **唯一匹配。** `old_string` 出现 0 次或多次都报错，不猜。
4. **不整份重写。** 只给 `patch`，没有“全量覆盖”这个动作。
5. **写完做结构检查。** frontmatter 还在、description 没超长、正文非空；
   不合格就回滚这次写入。
6. **每次写入存一份快照**，复用 `internal/selfimprove/history.go` 的 `Snapshot`。

### 4.3 还需要加的两个小件

- **`description` 硬上限。** 照 Hermes 那条：新技能的 description 超过 N 字就拒绝，
  理由也是它写的——技能目录会把 description 截短，超了路由信号就没了。
  现在 `CreateManagedSkill` 只检查非空，`NewSkillDescription` 截到 200 字。
- **子文件（`references/` 等）**：Hermes 有，**这次不做**。一个技能还是一个 SKILL.md。

---

## 5. 调度怎么接

```
晚上到点（不变，manager.go 的 run/runPass）
  → 遍历待处理的归档会话（不变）
    → 每个会话：先把会话全文导出成一个临时文件（原样，不截断）
    → 派内置智能体（agentcore.RunSync）
         · 告诉它：会话文件在哪一行
         · 给工具：read / grep / glob（读那个文件） + skill_list / skill_read / skill_write
         · Policy：只开读文件 + 写文件，**不开跑命令**
         · WorkDir = 那一次临时目录（读范围锁死在这）
    → 智能体自己看、自己改、自己新建
    → 每次写入存快照（能回退）
    → 跑完删掉那个临时文件
  → 记一条“这次改了哪些”的日志
```

### 5.1 会话导出成文件（已定）

**把会话全文原样写成一个文件，让智能体用自己的读文件工具去读。**

这样做把原来「我们替它决定截什么」的麻烦整个去掉了：

| 原来 | 现在 |
|---|---|
| 工具调用只留名字，输入输出全丢 | **原样保留**（命令、报错、文件内容都在） |
| 每条消息截 800 字 | 不截 |
| 整个会话截 3 万字，砍中间留头尾 | 不截 |
| `transcript.go` 整套截断逻辑 | **作废**（文件不用再写这一段） |

具体约束：

- **一个会话一个文件**，跑完就删；进程崩了要能清理残留。
- **不做跨会话**：这一次只看这一个会话的文件，不给它翻别的会话。
- **读的范围锁死**：`read` 工具要给，但访问范围限定在这次临时目录里，
  否则它就能去读别的地方。所以 `WorkDir` 设成那一次临时目录。
- **文件很大**：不能让它整个读进来，提示词里说清楚「先看行数，再按需读某一段」。
- **文件里可能有密钥、隐私**：所以用完就删、不放数据目录以外的东西。
- 提示词里要告诉它「这是哪次会话、这次任务是什么」。

**权限**：不开 `exec`。设计文档里那句「`exec` 一开，`fs.write` 形同虚设」照旧成立，
所以这个任务的能力就限定在「读写文件」，正好 `ToolPolicy` 支持。

**模型**：`RunBuiltinAgentTask` 现在拿的是内置智能体自己的模型
（`builtinAgentClient`），没有“指定模型”这个入口。要按自我提升设置里那个便宜模型跑，
**得给这个入口加一个模型覆盖字段**。

---

## 6. 砍掉的东西

| 砍掉 | 原来在哪 |
|---|---|
| 待审 / 已同意 两个状态 | `types.go` 的 `Status`、`manager.go` 的 `Decide` |
| 「应用」按钮与 `ApplyAgreed` | `apply.go` |
| `apply_on_timer` 开关 | `model/config.go`、设置页、`SelfImproveSetting.vue` |
| 「已拒绝 / 别再提」按钮 | `manager.go` 的 `Decide` 分支、前端 |

**保留**：写入日志（改了哪些、什么时候、能看 diff、能回退）——直接复用
`selfimprove` 的 `Version` 快照，它已经带 `Summary` / `Kind` / `SuggestionID`。
不另造表。

**前端**：`SelfImprovePanel.vue` 现在五个标签页（待审 / 已同意 / 已拒绝 / 记忆 / 技能），
要按新的状态重排。

---

## 7. 记忆怎么办

**已定：跟着一起改，默认直接写、事后回退，但写入后多一道自检。**

记忆跟技能不一样的地方在于：

- 记忆没有“技能目录可自己翻”这回事，也没有 `skill_write` 这样带硬规则的工具；
- 记忆的写入是「同主题替换、不同主题追加」（`memory_store.go` 的 `upsertMemoryLocked`）；
- 记忆有自己的新陈代谢：确认 / 修订 / 合并 / 降权 / 归档（`metabolism.go`）。

### 7.1 为什么记忆照搬风险更大

记忆是**每轮对话都注入**的（全局 1500 字 + 项目 1500 字）。技能写错了顶多走一次弯路，
记忆写错了是之后每一轮都在误导。所以除了“允许直接写”，还要多一层保险。

### 7.2 要做的

1. **一个「记忆写入」工具**（对位 `skill_write`），不靠模型自觉，硬规则做在工具里：
   - 只碰 `self-improve/memory/` 下的文件；
   - 必须带来源（会话 + 消息 + 原话）；
   - 内容不超过 80 字、主题必须给；
   - 敏感内容（`sk-` / `Bearer` / `password=` / 私钥头等）服务端直接丢弃；
   - 每个作用域最多 100 条，满了拒绝新增并点名“最弱”的那条；
   - 写入后存一份快照（复用 `memory_store` 现有的快照逻辑）。
2. **写入后自检**：写完自己读回来看一眼——跟已有条目冲突吗？这句话说得对吗？
   **由同一个智能体读回来看一眼**（它上下文还在，不额外花钱，也不另起调用）。
   不过关就**撤回并记一笔**（留着记录给人看，不悄悄扔掉）；有快照，能回退。
3. **新陈代谢仍归代码**：确认次数、修订、合并、降权、归档这些**继续由
   `metabolism.go` 的规则做**，不交给智能体自己判断。

### 7.3 已经定下来的

- 记忆的“待观察期”——**第一版不做**
- 确认（同一件事又说了一遍 → 确认次数 +1）——**归代码**，见第 11 节

---

## 8. 可访问路径：从「一个目录」改成「一组路径」

**已定：把「允许访问的路径」改成一个列表——可以是目录，也可以是文件。**
这样能完全控制住它「能访问什么、不能访问什么」。

### 8.1 现在的样子

「能不能读」这个判断只有一个中心入口（`internal/agentcore/tools/tools.go` 的
`resolve`），所有文件工具（read / write / edit / glob / grep）都过它。里面写着：

> `ConfineToWorkDir` 开着 → 只准落在 `Root` 这一个目录里（`resolvePath`）
> 关着 → 随便读

**所以现在只有两个状态：一个目录，或者全盘。** 多目录做不到——判断都是对着
`Root` 一个字符串做的。

### 8.2 要改成什么

| 环节 | 现在 | 改成 |
|---|---|---|
| 配置 | `RestrictToWorkDir` 开关 + `Root` | `AllowedPaths` 一组路径（目录或文件） |
| 判归属 | `isWithin(root, 候选)` | 候选落在**任一**允许条目里就算过 |
| 符号链接复检 | 对着 `Root` | 对着这一组复检 |
| 目录遍历（glob / grep） | 能进 `Root` 以内 | 能进任一条目以内 |

- **文件条目**：实现上是「落在它之下就算」（同一个 `isWithin` 判断），
  **不是**「只认等于这个文件」。也就是说，允许了 `AGENTS.md`，那么
  `AGENTS.md/xxx` 这样的路径也过得了这道检查。
  实际影响很小 —— 文件底下通常没法建东西，写会失败；而且这一层是「范围」检查，
  不负责「这东西是不是文件」。真要用这个语义得另写一个判断，现在**不做**。
- **`RestrictToWorkDir` 开关留着**，意思变成「只准落在 `AllowedPaths` 里」。
  列表为空 = 不管你（跟现在的关着一样）。

### 8.3 三个要注意的地方

1. **不止一处依赖「一个目录」这个假设**：系统提示词的 `<environment>` 那一行、
   图片附件那条路径的判断（`backend.go:397`）都写着「工作目录在哪」。改成列表后
   这两处要说清楚「多个位置」怎么显示。
2. **相对路径会变歧义**：现在 `src/x.go` 是相对 `Root` 说的。改成一个列表后，
   相对谁？→ **第一个条目是「工作目录」**（相对路径还按它算），后面的只能用绝对路径。
   这条要写进规则。
3. **安全边界全靠这个判断**：它是所有文件工具共用的，改的时候要有测试钉住。

### 8.4 这个任务里会传什么

- **临时目录**（会话导出文件在这儿）
- **项目的目录**（它要读 `AGENTS.md`，判断规则是项目级还是全局级）
- **自我提升技能的根目录**（它要改技能）

三个一起列进去，**别的都读不到**。

---

## 9. 不做的

- 不做 Hermes 那种「每轮对话后 fork 一次」的触发
- 不做 `/learn`（用户主动说“学这个”）
- 不做技能的子文件（`references/` 等）
- 不放开「只能动托管技能」这条边界
- 不开放 `exec`（跑命令）能力给这个任务
- 不让智能体翻别的会话（一次只看这一次的会话文件）

---

## 10. 内置智能体的能力核对

对着 `internal/agentcore/` 的现有实现核了一遍：**骨架够用，要补三样，另有一处当心。**

### 10.1 现成的、正好顶用的

| 现有能力 | 怎么用上 | 在哪 |
|---|---|---|
| `read` / `glob` / `grep` | 读导出的会话文件 | `agentcore/tools/` |
| `skill_list` / `skill_read` | 自己翻技能目录、读某个技能全文 | `agentcore/tools/skill.go` |
| 能力位开关（读 / 写 / 跑命令） | 只给读文件 + 写文件，不给跑命令 | `model.ToolPolicy` |
| `RestrictToWorkDir` | 把文件工具锁在允许的路径里（第 8 节改成一组路径） | `model/toolpolicy.go` |
| 每回合的轮数 / 工具调用次数 / 超时上限 | 无人看守时的兜底 | `agentcore/run.go` |
| `RunSync`：不进对话流、一次拿结果 | 晚上批量跑正好 | `agentcore/run.go:363`，`service/builtin_task.go:127` 已在用 |

### 10.2 三处缺口（要新做）

1. **`skill_write`** —— 就是第 4 节那个。不给它，智能体只能用 `write` / `edit` 去改技能文件，
   那条「只能动托管技能」的边界就没了。
2. **「记忆写入」工具** —— 第 7 节。不给它，智能体只能拿普通文件工具去动 json，
   那几条老规矩（带原话、80 字、敏感词、100 条上限）就全没挡板。
3. **指定模型** —— `RunBuiltinAgentTask` 现在固定用内置智能体自己绑的模型
   （`builtinAgentClient`，`service/builtin_task.go:160`），**没有入口能换**。
   要按自我提升设置里那个便宜模型跑，得给这个入口加一个模型覆盖字段。

### 10.3 一处当心：给了 `read` 就等于能读任何文件

`RestrictToWorkDir` **默认是关的**（关闭 = 文件工具能读任意路径）。而且它只管**文件工具**——
一旦开了跑命令，一个 `cat` 就能读整块盘。

所以这个任务的三条必须同时成立：

- `RestrictToWorkDir = true`，且 `AllowedPaths` 只列那几项（见 8.4）
- 不给 `exec`
- 第一个条目（相对路径的基准）是那一次的临时目录

**缺一条，这道墙就是假的。** 这是这次改动最容易踩的地方，写代码时要专门有测试钉住。

### 10.4 顺带：子智能体（`task` 工具）

内置智能体只要开了读或写文件的能力，就会**自动带上 `task` 工具**（`run.go` 的
`canDelegate()`）——能派一个小的帮手去干一件事。

建议**先用着，不特意关**（会话很长时可以派一个去读一大段、把结论带回来，省 token），
`MaxSubagents` 定为 **2**（第 11 节），否则能无限派。

---

## 11. 已经定下来的其余条款

- [x] `skill_write` 工具一次能改几个技能——**不设限**，它想改几个改几个
      （每次写入都有快照能退）
- [x] ~~一次运行里被拒（如锚点不唯一）之后——给一次重试机会，第二次还不行就放弃并记一笔~~
      **不做。** 原来的想法是加一条「只准重试一次」的规则；实际想下来，
      工具被拒是把原因原样告诉模型，它自己决定下一步（换个说法重试 / 放弃）
      更自然。硬加个次数限制反而添乱。
      兜底靠的是每回合的轮数 / 工具调用数上限（第 10.1 节），不是这一条。
- [x] `MaxSubagents` = **2**（第 10.4 节）。这个任务不复杂，2 个够用；
      设多了模型可能无限派小帮手
- [x] **写入日志并进「技能」页签**，不单独开页签。面板本就该简化，再开一页更乱；
      技能页签里本来就有版本记录和 diff
- [x] **`analyze_prompt` / `write_prompt` 两个配置项删掉**。
      它们是「一次模型调用吐 JSON」那个流程的产物，改成智能体之后这两个概念都不存在了。
      留着只会让人在设置页填了没反应，比没有更糟
- [x] **记忆自检不过关的记录，就记在这条记忆自己身上**（比如标一句
      「自检没过、已撤回」），不另开列表。跟「确认次数 / 最后确认时间」是同一类东西
- [x] **记忆的「确认」归代码**，跟新陈代谢那一块一致。智能体只管「该不该记、怎么写」

---

## 12. 实现清单（2026-12-15）

### 新增

| 文件 | 干什么 |
|---|---|
| `internal/agentcore/tools/skillwrite.go` | `skill_write` 工具（6 条硬规则）+ `SkillReadMarks` |
| `internal/agentcore/tools/memorywrite.go` | `memory_write` 工具（add / list / archive） |
| `internal/selfimprove/toolstore.go` | `tools.MemoryStore` 的实现（接回记忆存储的规矩） |
| `internal/selfimprove/learner.go` | 会话导出成文件 + 派学习智能体 + 错误哨兵 |
| `internal/service/selfimprove_learner.go` | `selfimprove.SessionLearner` 的实现（内置智能体、只读写不跑命令） |
| `internal/agentcore/tools/allowedpaths_test.go` | `AllowedPaths` 的 7 个测试 |
| `internal/agentcore/tools/skillwrite_test.go` | `skill_write` 的 8 个测试 |
| `internal/agentcore/tools/memorywrite_test.go` | `memory_write` 的 6 个测试 |
| `internal/selfimprove/toolstore_test.go` | 记忆适配器的 5 个测试 |
| `internal/selfimprove/learner_test.go` | 假的学习智能体（`fakeLearner`） |

### 改

| 文件 | 改什么 |
|---|---|
| `internal/agentcore/tools/tools.go` | `Env.AllowedPaths`；路径判断改成按一组路径（`resolvePathIn`） |
| `internal/agentcore/run.go` | `Spec.AllowedPaths`；`Spec.SkillWrite`；`skill_read`/`skill_write` 共享 read marks |
| `internal/agentcore/tools/skill.go` | `skill_read` 读后打标 |
| `internal/service/builtin_task.go` | `AllowedPaths` / `ExtraTools` / `Skills` / `SkillWrite` / **`Model` 覆盖** |
| `internal/selfimprove/manager.go` | `processSession` 走学习智能体；`AnalyzeOne` 同；`StatusOf` 去掉待申请数 |
| `internal/selfimprove/types.go` | `Version.SuggestionID` → `SessionID`；删建议状态机相关类型 |
| `internal/selfimprove/history.go` | 快照记 `SessionID` |
| `internal/plugin/selfimprove/source.go` | 装 `SetSessionLearner` |
| `internal/plugin/selfimprove/routes.go` | 删 `/suggestions`、`/suggestions/{id}/decision`、`/apply`；`/sessions/{id}/summary` 改走智能体 |
| `internal/model/config.go` | 删 `ApplyOnTimer` / `AnalyzePrompt` / `WritePrompt` / `MaxSelfImprovePromptRunes` |
| `internal/plugin/config/selfimprove.go` | 同上（字段表、校验） |
| `internal/handler/settings.go` | 同上（config 结构） |
| `internal/api/openapi.yaml` | 删三个端点 |
| `web/src/components/selfimprove/SelfImprovePanel.vue` | 五个页签改两个（记忆 / 技能） |
| `web/src/components/selfimprove/SkillHistoryDialog.vue` | 历史版本加「来源会话」跳转 |
| `web/src/plugins/selfimprove/{store,types,helpers}.ts` | 删建议相关；`suggestionId` → `sessionId` |
| `web/src/components/settings/SelfImproveSetting.vue` | 删三个配置项 |
| `web/src/i18n/locales/{zh,en}.ts` | 删已无引用的 key |

### 删

| 文件 | 为什么 |
|---|---|
| `internal/selfimprove/runner.go` | 一次模型调用吐 JSON 的旧分析路径（760 行） |
| `internal/selfimprove/apply.go` | 按建议应用（含生成锚点那次模型调用） |
| `internal/selfimprove/transcript.go` | 截断逻辑（改为导出全文） |
| `web/src/components/selfimprove/TypeBadges.vue` | 待审卡片的类型徽标（已无引用） |

### 验证

- `go build ./...` — 通过
- `go test -count=1 ./internal/selfimprove/ ./internal/plugin/selfimprove/ ./internal/plugin/config/ ./internal/api/ ./internal/archguard/ ./internal/agentcore/...` — 全过
- `vue-tsc --noEmit` — 无报错
- 前端测试（自我提升 6 个文件 64 个用例；i18n 24 个文件 139 个用例） — 全过
- `npm run build` — 成功，产物在 `.clawbench-web/`

---

## 13. 复查补漏（2026-12-15）

实现完以后对着这份文档逐条核过一遍，补了这些：

| 漏的 | 补了什么 |
|---|---|
| 记忆写入后的「自检」（§7.2 第 2 条） | 提示词加了自检要求；`memory_write` 加 `reason` 参数（撤回时说清为什么）；`MemoryEntry.ArchivedReason` 记录原因；记忆页签加「已撤回」小节（带原因显示，不悄悄消失） |
| 崩溃残留清理（§5.1） | `cleanupTranscripts()` 接上：每趟 `runPass` 开头清一次 |
| 记忆的「确认」（§11） | `memory_write` 加 `action=confirm`：同一件事又说一遍 → 确认次数 +1、多一条来源，内容不动。**由智能体自己报**（不做成代码查重）。提示词写明了 confirm / add 的区别 |
| 提示词两句话的条件写反了 | `ifNot` 语义反了：ProjectContext 开着才说「可以读 AGENTS.md」、AllowCreateSkill 开着才说「可以新建技能」。改成 `when`（正的语义） |
| `memory_write` 的 add 不说 id | 返回文本带上 id（自检撤回要用它） |
| `memory_write action=list` 不显示 id | 每行带上 id（archive / confirm 都要用它） |

**不做**（文档措辞已改）：

- 「被拒后给一次重试机会」（§11）：不做。工具把原因告诉模型就够了，它自己决定下一步。
- 「文件条目只认它自己」（§8.2）：实现是 `isWithin`（落在它之下就算），
  不是「只认等于这个文件」。实际影响很小，文档已如实写。
