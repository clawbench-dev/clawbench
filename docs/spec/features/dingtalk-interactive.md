# 钉钉 IM 交互对齐（QoderWork 体验）

本文记录 `feat/dingtalk-interactive` 分支的钉钉单聊交互实现：即时回执、会话绑定、问题卡片（下拉选择）、答案回传、文件回传，以及和 QoderWork 钉钉 IM 的逐项对齐结果。所有能力只走已有的 Stream 长连接，不新增公网回调地址，也不使用群自定义 Webhook。

## 元素 → 钉钉能力 → 实现 / 降级

| 截图元素 | 钉钉实际能力 | 本项目实现 / 降级 |
| --- | --- | --- |
| 发送者显示 `Qoder \| clusterEnv` | 机器人名称/头像由企业应用固定，单条消息不能改发送者名称；`sampleMarkdown.title` 只进会话列表预览，卡片正文由 `text` 渲染 | **部分实现**：每条消息正文首行、互动卡片 `title` 都写成 `<display_name> \| <会话标题或短 ID>`；`display_name` 可配置。发送者本身仍是应用名，无法按会话变化 |
| 富文本：标题、列表、行内代码、代码块、表格 | `sampleMarkdown` 支持常见 Markdown；表格在手机端不保证渲染；没有原生「查看更多」折叠 | **部分实现**：模型输出原样透传，超长截断到 4000 rune（保留省略号）；不伪造折叠/表格。复杂排版建议用文件回传 |
| 文件卡片：文件名 + 大小 + 下载/添加到云文档 | `sampleFile` 消息由钉钉客户端渲染文件名、大小、下载与「添加到云文档」；单文件上限 20 MB | **已实现**：`send_created_files: true` 时，把本轮 `Write` 生成的文件（最多 3 个、每个 ≤20 MB）上传后以文件消息回传；按钮由客户端提供 |
| `@Qoder + 指令` 后返回提交表/改动摘要 | 单聊里机器人不需要被 @；`@短ID` 是本项目已有的会话寻址方式。提交表是模型输出的 Markdown，表格在手机端可能退化 | **保留本项目语义**：`@短ID 消息` 指定会话，普通消息走默认会话。提交表/摘要由模型输出决定，不额外伪造 |
| 即时「已收到，正在处理…」 | 机器人可主动发单聊 Markdown | **已实现**：消息成功入队后立即回执 `已收到，正在处理…`，并带 `<display_name> \| <会话>` 标题；附件消息同时显示发送数量与失败数 |
| 流式/分段进度、任务进度推送 | 普通机器人 Markdown 不支持 token 级流式；AI 卡片流式需要已发布的 AI 卡片模板与 `Card.Streaming.Write` 权限 | **部分实现**：即时回执 + 终态结果推送（已有）+ 问题卡片；token 级流式列为后续项，未伪造 |
| 问题卡片：问题 + 下拉选项 + 提交 | 互动卡片模板的 Form 组件支持 `SELECT` / `MULTI_SELECT`，动态 `form` 变量可生成字段；提交经 Stream 回调 | **已实现（需配置模板）**：`card_template_id` 存在时发互动卡片；未配置时降级为编号文本选项，用户直接回复序号/内容 |
| 选择后「你的回答 / 已将你的回答提交给 Qoder」 | Stream 卡片回调可回传 `form_data`；机器人可再发一条确认消息 | **已实现**：回调在 Stream 连接内处理，答案以桌面端相同的 `- 选项` 格式发回会话；随后发确认消息，并把卡片更新为已提交状态 |
| 仅 Stream、无需公网 | Stream SDK 同时支持 ChatBot 与卡片回调 | **已实现**：`RegisterCardCallbackRouter` 与 `RegisterChatBotCallbackRouter` 注册在同一 `StreamClient`；卡片 `callbackType=STREAM` |
| `/bind` 绑定任务 | 钉钉侧没有桌面任务概念；ClawBench 没有多用户账号体系 | **等价实现**：`/bind` 把「钉钉用户 → ClawBench 会话」写入 `dingtalk_subscribers.bound_session_id`；`/unbind` 解除。绑定优先级高于原有粘性会话 |
| `@短ID` 会话寻址 | 已有能力 | **保留**：显式 `@短ID` 始终优先于 `/bind` 和粘性会话 |

## 交互链路

### 1. 普通消息

```
用户钉钉单聊发消息
  → Stream ChatBot 回调
  → 自动订阅（UpsertSubscriber）
  → 目标解析：@短ID > /bind 绑定 > 粘性 last_session_id
  → SendMessageToSession（入队或启动执行）
  → 立即回执：<display_name> | <会话> / 已收到，正在处理…
  → 回合结束：终态推送（已有）
```

### 2. 问题卡片

```
Agent 输出 <clawbench-ask-question> 或 AskUserQuestion
  → Finalize 转成 AskUserQuestion tool_use block
  → service.notifyAskQuestions 提取问题
  → push.AskQuestion → 钉钉渠道
  → 有 card_template_id：createAndDeliver 互动卡片（callbackType=STREAM，openSpaceId=IM_ROBOT.<staffId>）
  → 无模板 / 发卡失败：编号文本选项，并登记该用户的待回答状态
  → 用户下拉选择并提交
  → Stream 卡片回调 onCardCallback
  → 从 form_data.qN 解析选项 → "- 选项"（多问题以空行分隔）
  → SendMessageToSession 把答案发回原会话
  → 回复「你的回答 / 已将你的回答提交给 ClawBench。」
  → 卡片更新为 submitted，禁用表单
```

卡片发出后会抑制紧随其后的「会话已完成」终态推送（只抑制一次），避免用户刚看到问题就收到「已完成」的矛盾通知；用户作答后下一轮完成推送恢复正常。

### 3. 文本降级回答

未配置卡片模板时：

```
问题以编号选项发出，并登记 pendingAsk（按用户，30 分钟 TTL）
  → 用户下一条普通文本被当作答案
  → 命中选项序号/文案时格式化为 "- 选项"；否则原文转发
  → 命令（/ls、/stop、/bind…）和 @短ID 不会被吞掉
```

### 4. 文件回传

```
回合 Finalize 收集顶层 Write 工具生成的文件（最多 3 个）
  → 相对路径按会话项目目录补全
  → 钉钉 media/upload → batchSend(sampleFile)
  → 客户端渲染文件名、大小、下载/添加到云文档
```

只有 `send_created_files: true` 才发送；每个文件 ≤20 MB。

## 配置

沿用现有 `config.yaml` 结构，不新增密钥：

```yaml
push_mode: "dingtalk"

dingtalk:
  enabled: true
  app_key: "..."          # 企业自建应用 AppKey，也是 robotCode
  app_secret: "..."
  agent_id: 123456
  users: []               # 可选：静态订阅用户
  display_name: "Qoder"   # 可选：消息标题前缀，默认 ClawBench
  card_template_id: ""    # 可选：互动问题卡片模板 ID；为空则用文本选项
  send_created_files: false # 可选：是否把本轮生成文件回传钉钉
```

访问仍走 Stream：企业应用需开启机器人能力与 Stream 模式；卡片模板需已发布并授予互动卡片实例写权限。**同一个 AppKey 只能运行一个 Stream 客户端**，多副本部署时需保证只有一个实例消费 Stream（或使用钉钉的多实例分流能力）。

## 卡片模板契约

`card_template_id` 指向的互动卡片模板需要包含以下变量（`cardParamMap` 键）：

| 变量 | 含义 |
| --- | --- |
| `title` | 标题，形如 `Qoder \| 会话名` |
| `form` | JSON 字符串 `{"fields":[{name,label,type,required,options:[{value,text}]}]}`；`type` 为 `SELECT` 或 `MULTI_SELECT`，字段名为 `q0..qN` |
| `form_status` | `pending` / `submitted`，模板用它切换可提交/已提交状态 |
| `form_btn_text` | 提交按钮文案 |
| `lastMessage` | 会话列表预览/卡片摘要 |
| `submitted` | `"true"` / `"false"` |
| `answer` | 提交后的答案文本（已提交状态展示） |

模板中的 Form 组件需绑定 `form` 变量；提交动作使用卡片回调（Stream）。回调参数中 `form_data` 为表单 JSON（也兼容直接放在 `params.q0`），多选值为数组或以逗号分隔的字符串。

## 已实现 / 未实现

已实现：

- 即时回执（文本、图片、文件、富文本消息）
- `display_name | 会话` 消息标题与卡片标题
- `/bind`、`/unbind`、绑定优先级、`@短ID` 优先级
- 问题卡片（模板下拉/多选）+ Stream 回调 + 答案回传 + 确认消息 + 卡片状态更新
- 无模板时的编号文本降级与待回答状态
- 生成文件回传（可配置、限 3 个、20 MB）
- 问题待答时抑制一次完成推送
- 按会话定向推送：绑定/粘性用户优先，无关系时保持原有广播兼容
- 中文/英文文案

未实现（平台或权限限制）：

- 发送者名称按会话动态变化（应用级固定）
- 普通 Markdown 的 token 级流式输出（需 AI 卡片模板 + `Card.Streaming.Write`）
- 客户端原生「查看更多」折叠、表格在手机端的可靠渲染
- 语音消息转写、合并转发消息解析（当前会回复「暂不支持该消息类型」）
- 一对一复刻 QoderWork 的桌面任务列表/接管语义；ClawBench 用会话绑定等价实现
- 群聊支持（仍只处理单聊，`ConversationType == "1"`）

## 验证

- `go test ./internal/push/...`
- `go test ./internal/service -run 'TestAskQuestionsFromBlocks|TestCreatedFilePaths|TestNoNewHardcodedUserVisibleCJK'`
- `go build ./cmd/server`（干净 clone 缺少 `internal/frontend/dist` 时需先构建前端或放置占位文件）
