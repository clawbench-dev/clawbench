# 钉钉 IM 交互对齐（QoderWork 体验）

本文记录 `feat/dingtalk-interactive` 分支的钉钉交互实现：即时回执、会话绑定、问题卡片、答案回传、文件回传、群聊、引用消息读取，以及和 QoderWork 钉钉 IM 的逐项对齐结果。所有能力只走已有的 Stream 长连接，不新增公网回调地址，也不使用群自定义 Webhook。

## 元素 → 钉钉能力 → 实现 / 降级

| 截图元素 | 钉钉实际能力 | 本项目实现 / 降级 |
| --- | --- | --- |
| 发送者显示 `Qoder \| clusterEnv` | 机器人名称/头像由企业应用固定，单条消息不能改发送者名称；`sampleMarkdown.title` 只进会话列表预览，卡片正文由 `text` 渲染 | **部分实现**：会话标题只留在 `sampleMarkdown.title`（会话列表预览）与互动卡片 `title`；助手回复正文直接以答案开头，与 Qoder CN 的回复卡片一致；`display_name` 可配置。发送者本身仍是应用名，无法按会话变化 |
| 富文本：标题、列表、行内代码、代码块、表格 | `sampleMarkdown` 支持常见 Markdown；表格在手机端不保证渲染；没有原生「查看更多」折叠 | **已实现**：超长回复按段落/标题/代码围栏边界分段发送（每段 ≤3200 rune、最多 6 段、段首标 `（i/n）`），超出段数上限自动打包 zip 附件回传；GFM 表格降级——窄表转「字段：值」列表，宽表/长表转代码块；不再 4000 rune 硬截断丢内容 |
| 文件卡片：文件名 + 大小 + 下载/添加到云文档；图片直接出图 | `sampleFile` 由钉钉客户端渲染文件名、大小、下载与「添加到云文档」；图片走 `sampleImageMsg` 内联 | **已实现**：`send_created_files: true` 时把本轮生成的文件回传——png/jpg/jpeg/gif/webp 以 `sampleImageMsg` 内联显示，其余 `sampleFile` 卡片；预算同 Qoder（最多 10 个、图片 ≤10 MB、文件 ≤16 MB、单轮 ≤32 MB），漏发的附件有一条明确提示 |
| `@Qoder + 指令` 后返回提交表/改动摘要 | 单聊里机器人不需要被 @；`@短ID` 是本项目已有的会话寻址方式。提交表是模型输出的 Markdown，表格在手机端可能退化 | **保留本项目语义**：`@短ID 消息` 指定会话，普通消息走默认会话。提交表/摘要由模型输出决定，不额外伪造 |
| 即时「👌收到」回执 | `POST /v1.0/robot/emotion/reply` 可在用户原消息上贴文本表情（`emotionType=2`、固定 `emotionId=2659900`/`im_bg_1`），不产生新气泡 | **已实现**：消息成功入队后在用户消息上贴 `👌收到` 表情回执（与 Qoder 官方钉钉插件一致，不再另发「已收到」气泡）；表情 API 失败、或存在必须可见的告警（附件下载失败/截断）时，降级为带 `<display_name> \| <会话>` 标题的 Markdown 回执。并发上限 8，超出直接丢弃 |
| 流式进度 + 单卡片正文 | 普通机器人 Markdown 不支持 token 级流式；AI 卡片流式需要已发布的 AI 卡片模板与 `Card.Streaming.Write` 权限 | **已实现（默认免建模板）**：`ai_card_template_id` 未配置时回落到钉钉发布的**公共回复 AI 卡片**（`675cde2f-f526-40cb-b828-f5b2b57b8b77.schema`，Qoder CN 同款：普通气泡 + 左下角 `statusLine` 状态行「处理中…/处理已结束。」，无彩虹边框与「内容由AI生成」脚注；流式变量同为 `content`）；IM 触发的回合自动创建 AI 卡片并按 ~250ms 节流全量更新（`PUT /v1.0/card/streaming`，`isFull=true`），卡片就是本轮回复的唯一正文载体；回复按 4000 rune 一段（Qoder `splitDeliveryText` 同款断句），一段一张卡、**中途不截断也不写「仅预览」提示**，终帧逐卡经 `PUT /v1.0/card/instances` 写入该段完整正文并把卡片翻到完成态（`flowStatus=3` + `blockList` 分段 + `copy_content`）。发送侧按「投递台账」记账：卡片已完整承载的终态不再重复推送；超出的剩余部分以「接续」消息补发；创建/流式失败（如缺权限）静默降级为「回执 + 终态分段推送」 |
| 问题卡片：问题 + 下拉选项 + 提交 | 钉钉官方公共交互模板（formCard，Qoder 插件同款）支持 `SELECT` / `MULTI_SELECT` 动态表单与提交/取消回调 | **已实现（默认免建模板）**：`card_template_id` 留空即用公共交互模板；配置则走自建模板 q0..qN 旧契约；两者都失败才降级为编号文本选项，用户直接回复序号/内容 |
| 高风险操作审批（工具批准/拒绝） | 公共交互模板表单提交经 Stream 回调 `permission:form`，`params.form` 携带选项 | **已实现（默认免建模板）**：`approval_card_template_id` 留空即用公共交互模板（操作/命令/文件/风险 + 选项下拉 + 可选补充说明）；配置则走 b1..b4 按钮旧契约；卡片回调经 `RespondPermission` 落回引擎，Web 端先处理时卡片自动锁定为「已处理」 |
| 选择后「你的回答 / 已将你的回答提交给 Qoder」 | Stream 卡片回调可回传 `form_data`；机器人可再发一条确认消息 | **已实现**：回调在 Stream 连接内处理，答案以桌面端相同的 `- 选项` 格式发回会话；随后发确认消息，并把卡片更新为已提交状态 |
| 仅 Stream、无需公网 | Stream SDK 同时支持 ChatBot 与卡片回调 | **已实现**：`RegisterCardCallbackRouter` 与机器人消息路由注册在同一 `StreamClient`；卡片 `callbackType=STREAM`。机器人路由走 SDK 的**原始帧**注册（`RegisterRouter(CALLBACK, /v1.0/im/bot/messages/get)`）而不是 `RegisterChatBotCallbackRouter`——后者按 `BotCallbackDataModel` 解码，会丢掉引用消息需要的 `text.isReplyMsg` / `text.repliedMsg` |
| `/bind` 绑定任务 | 钉钉侧没有桌面任务概念；ClawBench 没有多用户账号体系 | **等价实现**：`/bind` 把「钉钉用户 → ClawBench 会话」写入 `dingtalk_subscribers.bound_session_id`；`/unbind` 解除。绑定优先级高于原有粘性会话，但只用于**下一条消息的寻址**，不开启双向同步（第 11 节） |
| `@短ID` 会话寻址 | 已有能力 | **保留**：显式 `@短ID` 始终优先于 `/bind` 和粘性会话 |
| 群聊 @机器人 | 群回调 `conversationType=2` + `isInAtList`；群消息正文由钉钉剥掉 `@机器人`；群主动发送走 `/v1.0/robot/groupMessages/send`；卡片群场域 `openSpaceId=IM_GROUP.<openConversationId>` + `imGroupOpenDeliverModel` | **已实现**：未 @ 直接忽略（与插件 `not_mentioned` 同判据）；**整群共享一条会话**——`dingtalk_group_targets` 按 `conversation_id` 存 `last/bound_session_id`，成员发言进入共同上下文并在正文前标注发言人（昵称只是显示文本，不作身份或权限依据）；`/bind` 在群里作用于整群；终态推送在群里只发一份，群发送失败才回退给「已见过发言」的成员逐个私聊 |
| 引用消息读取 | 钉钉回调在 `text.isReplyMsg` + `text.repliedMsg` 上带被引用消息（Go SDK 结构体不含，需自注册原始帧） | **已实现**：文本引用直读；被引用的 AI/交互卡片遍历 `cardContent` 取 `TEXT` 节点拼正文（512 节点/16 层/128KB 上限，越界整树丢弃），退回 `content.text` 摘要并识别 `[交互卡片消息]` 占位符，都没有则「原卡片正文不可用」；引用附件并入本条下载列表并按合并后序号标注「引用附件：…」；正文包成 `[引用消息，仅作上下文]` + `[用户消息]` 两段，且**引用消息永不执行命令** |
| `/model` 选择模型 | ClawBench 的模型切换能力在 ACP：`ACPConn.ApplyModel` + `service.UpdateSessionModel`（Web 选择器同一条路） | **已实现**：`/model` 列出该会话 Agent 的可用模型（优先取运行中 Agent 上报的 `AvailableModels`，回落 Agent 记录，并标出当前），`/model 序号|模型名` 切换；Agent 忙或未启动时延后到下一条 prompt 生效，仍算成功；硬拒绝才报错 |
| `/workspace` 选择工作区 | Qoder 的 workspace 是「下一条对话跑在哪」；ClawBench 没有独立工作区实体，项目就是它 | **等价实现**：`/workspace [序号|路径]` 直接复用 `/new` 的项目选择链路，回复里保留 `/workspace` 这个词（`Route.Typed`） |
| 渠道未实现的命令 | 路由表由三个渠道共用，钉钉先长出 `/status` `/pending` `/model` | **已兜底**：飞书/微信的 `handleIncomingText` 加了 `default` 分支，回 `PushCommandUnsupportedHere` 并报出命令名——之前这些消息会命中空分支，用户什么都收不到 |

## 交互链路

### 1. 普通消息

```
用户钉钉单聊发消息
  → Stream ChatBot 回调
  → 自动订阅（UpsertSubscriber）
  → 目标解析：@短ID > /bind 绑定 > 粘性 last_session_id
  → SendMessageToSession（入队或启动执行）
  → 表情回执：在用户消息上贴 👌收到（emotion/reply，失败或带附件告警时降级为 Markdown 回执）
  → 回合结束：终态推送（有 AI 卡片投递台账时只补发剩余部分；见「单卡片正文与接续」）
```

### 2. 问题卡片

```
Agent 输出 <clawbench-ask-question> 或 AskUserQuestion
  → Finalize 转成 AskUserQuestion tool_use block
  → service.notifyAskQuestions 提取问题
  → push.AskQuestion → 钉钉渠道
  → 默认（card_template_id 留空）：createAndDeliver 公共交互模板卡片
    （callbackType=STREAM，openSpaceId=IM_ROBOT.<staffId>，formCard 参数见「卡片模板契约」）
  → 配置了 card_template_id：自建模板（q0..qN 旧契约）
  → 发卡失败：编号文本选项，并登记该用户的待回答状态
  → 用户下拉选择并提交（question:0:submitAll）或点「取消」（user_cancel）
  → Stream 卡片回调 onCardCallback
  → 从 form.qN_choice/qN_custom 解析答案 → "- 选项"；同一题同时有选中项和输入文本时两者都保留、各占一行（与 Web 卡片一致），多题之间空行分隔
  → SendMessageToSession 把答案发回原会话；取消则 StopAndClearSession 结束本次执行
  → 回复「你的回答 / 已将你的回答提交给 ClawBench。」
  → 卡片更新为 submitted 终态（摘要表），移除表单
```

卡片发出后会抑制紧随其后的「会话已完成」终态推送（只抑制一次），避免用户刚看到问题就收到「已完成」的矛盾通知；用户作答后下一轮完成推送恢复正常。

### 3. 打字回答（文本回复交互请求）

Qoder 把「下一条普通消息」当作当前交互的答案，判定顺序为：`commandEligible===false`（引用消息）直接不认领 → `/pending` 走清单 → 无当前请求且非审批措辞则放行 → 请求不属于本会话/本发起人 → `interactionOwner` → 请求已失效 → `interactionResolved` → 提交结果未知 → `interactionFailed` → 已被新请求顶替 → `interactionChanged` → 卡片还没呈现完 → `interactionNotReady` → 解析不出答案 → `interactionSyntax` → 提交成功 → `interactionSubmitted`。

本实现的认领规则（`shouldConsumeAsTextAnswer`）：

| 情形 | 是否认领 | 结果 |
| --- | --- | --- |
| 文本降级的问题（没有卡片） | 任何普通消息 | 直接当答案发出（卡片文案承诺了「直接回复序号或内容」） |
| 已发卡的问题 | 仅当回复**精确命中选项**：单题是 1 基序号或完全一致的选项文字（多选允许逗号/顿号/空格分隔），多问题需逐行对齐 | 发回会话 + 把卡片更新成 submitted + 记 `submittedAnswer` 台账（钉钉重放按钮回调时只回执，不会二次提交） |
| 已发卡但回复不像答案 | 否 | 照常投递给会话，不被吞掉 |
| `/命令`、`@短ID` | 否 | 命令/寻址始终优先 |
| 引用消息 | 否 | 见第 10 节，永不作为答案或命令 |

提交失败回复 `暂时无法确认回答是否已提交。发送 /pending 查看最新状态。`（对齐 Qoder `interactionFailed`），不再回显底层错误串。

两处**有意不照抄**：

1. **不用 `interactionSyntax` 拒收**：Qoder 在答案解析失败时把消息吃掉并提示语法；本实现选择把原话发给会话（`formatTextAnswer` 回落 verbatim），因为 ClawBench 的 Agent 能理解自由文本答复，吞掉用户消息的代价更大。
2. **没有 `interactionDesktop` / `interactionDeadline`**：两者分别对应「只能在桌面端处理的请求」和「到点自动按默认值处理」，ClawBench 的 ACP 桥既无桌面独占请求，也不给问题设自动处理期限，没有可显示的状态。
3. **没有 `interactionOwner` / `interactionQueued`**：待回答记录按发起人 `staffID` 键控，别人的回复不会被认领（因此也不会被误挡），只会作为普通消息进入会话。

### 4. 文本降级回答

公共模板/自建模板发卡失败时（如缺互动卡片写权限）：

```
问题以编号选项发出，并登记 pendingAsk（按用户，30 分钟 TTL）
  → 用户下一条普通文本被当作答案
  → 命中选项序号/文案时格式化为 "- 选项"；否则原文转发
  → 命令（/ls、/stop、/bind…）和 @短ID 不会被吞掉
```

### 5. 文件回传

```
回合 Finalize 收集顶层 Write 工具生成的文件（最多 10 个）
  → 相对路径按会话项目目录补全
  → 按扩展名分类：png/jpg/jpeg/gif/webp 走 media/upload?type=image → batchSend(sampleImageMsg, photoURL) —— 聊天里直接出图
    其余走 media/upload?type=file → batchSend(sampleFile, mediaId/fileName/fileType) —— 客户端渲染文件名、大小、下载/添加到云文档
  → 群回合只投一张共享附件，群成员不再各收一份
```

只有 `send_created_files: true` 才发送。预算与 Qoder 一致：图片 ≤10 MB、其他文件 ≤16 MB、单轮合计 ≤32 MB、最多 10 个；超预算的文件直接跳过（不截断内容）。有附件没发出去时，向该会话补一条 `PushAttachmentDeliveryFailed`（「有附件未能发送，请在 ClawBench 中查看。」），不会静默缺失。

### 6. 长消息分段与表格降级

```
终态推送 / 任务推送 / PushMessage / /show 回复
  → degradeTables：窄表（≤3 列、≤10 行）转「字段：值」列表；宽表/长表转 ``` 代码块
  → splitMarkdown：按段落/标题切块（≤3200 rune/段），代码围栏永不切断；
    超限单块按行拆分并闭合/重开围栏，保证每段独立渲染
  → 段数 ≤6：逐段发送，段首标（i/n），段间 300ms 节流
  → 段数 >6：只发前 6 段，末段附提示，完整文本打包 <标题>.md 的 zip 经 sampleFile 回传
```

`truncateForDingTalk` 已退役，仅剩 `/new` 项目清单等单条场景沿用 `dingtalkPreviewMaxRunes` 预算。

### 7. AI 卡片流式（回合预览）

```
IM 消息成功入队 → WatchStreamCard 登记（sessionID → 用户）**并立即建卡**（正文写 `已收到，正在处理…` 作占位、`statusLine` 同为处理态，对齐 Qoder `StreamingReplies.update(placeholder:true)`「回执后就有框」；占位只是展示文案，不计入投递台账也不进最终答案，首条真实增量直接覆盖，工具执行期间不再一片空白）
  → 执行器 emitStreamEvent 把合并后的 content 增量喂给 push.ImStreamDelta
  → 全文按 Qoder 的 splitDeliveryText 切成 ≤4000 rune 的段（`splitStreamSegments`：段内在预算里找最后一个 `\n` 断，不早于 60%；断点后的空行丢掉）
  → 每段 = 一张卡；每 ≥250ms 一帧 PUT /v1.0/card/streaming（isFull=true，全量覆盖该段全文，**不截断、不加「仅预览」提示**）
  → 段数增长时才新建下一张卡（首卡始终在回执时就存在）
  → 回合 Finalize：push.ImStreamFinal(sessionID, outcome) 逐卡发 isFinalize 帧并同步等它落地；随后逐卡 PUT /v1.0/card/instances 写该段完整正文 + statusLine/flowStatus=3 完成态，记投递台账（**正文为空的卡片不记账**，终态推送照旧发全文）
  → 非正常结束的轮次在收尾正文里自己说明：停止=「这次处理已停止。」、失败=「这次处理未完成，可以重新发送消息再试。」（PushTurnInterrupted / PushTurnFailed，只写在最后一张承载全文的卡上）
  → 某张卡建卡或推帧失败：该卡之后停止流式，已落地的卡照常收尾，台账只记它们确实承载的前缀
  → 卡片 = 唯一正文载体：终态推送按台账只补发未承载的剩余部分（接续消息），完全承载则不再发文本
```

**终态归属**（对齐 Qoder「一次轮次只有一句收尾」）：卡片承载全文时收尾行写在最后一张卡里，接续消息不再重复；卡片中途失败、只承载了前段时，收尾行改由 `cancelled` 的终态推送补上。一条轮次因此最多出现一次结局说明。失败轮次今天不产生终态推送（执行器只发 WS error），所以它的说明只在卡片上；没有卡片时（该会话正被客户端查看/未启流式）由 Web UI 承担，与 Qoder 的 `deliveryUnconfirmed` 场景不同——ClawBench 的「发送结果未确认」走既有 pending 事件重放：推送失败返回 false，离线客户端下次连上重发，不会静默丢消息。

Qoder 从不用 `isError` 帧表达失败（`im/channel.mjs` 的 `#finishStream` 始终 `error:false`），失败信息只落在正文；卡片空正文时它用 `finishedText`（「处理已结束。」）收尾而不是留白，本实现一致。

钉钉群成员发言（`MemberName` 非空，指 ClawBench 内部的 AI 群聊，不是钉钉群）时整条链路为无操作。`content_reset` 会清空卡片缓冲文本。钉钉群自己的流式卡片见第 9 节。

### 8. 审批卡片

```
ACP RequestPermission → PermissionApproval tool_use 事件（含 options/permissionId）
  → 执行器 emitStreamEvent → notifyIMPermission → push.PermissionRequest
  → 按「会话关联订阅者」逐人投放审批卡（默认公共交互模板；显式 approval_card_template_id 走 b1..b4 旧契约；无客户端在线门槛）
  → 公共模板回调：permission:form + form.approval（值为 ACP optionId，{index,value} 或纯字符串）→ 校验点击者 = 卡片收件人
    （旧契约回调 option_index 序号；「取消」按钮 user_cancel → StopAndClearSession）
  → sessionMessenger.RespondPermission(sessionID, "perm_…", optionID) → 卡片翻已允许/已拒绝终态
  → feedback 非空时以「补充说明：…」发回会话（失败不阻塞）
  → Web 端先处理：tool_result 关闭 PermissionApproval → PushPermissionResolved 把卡片更新为「已在其他端处理」（公共模板 card_status=expired）
  → 2 分钟窗口内该会话的 permission_pending 文本推送被卡片接管，避免双重通知（极端时序下可能两条都到，可接受）
```

注意：审批卡片只发给与会话有订阅关系的用户（不做全量广播回退）；收到卡片的人就能批自己那张卡。准入配对（见「已实现」一节）已经关住了「陌生人根本进不来」这一层，卡片本身不再需要额外白名单。

### 9. 群聊（@机器人）

```
群成员 @机器人 发消息 → Stream ChatBot 回调（conversationType=2）
  → inboundScope：data.IsInAtList 为 false 直接忽略（钉钉自己的判定字段，
    插件同判据：conversationType==="2" && isInAtList!==true → "not_mentioned"）
  → noteGroupMessage：登记 dingtalk_group_targets（群 + 标题）与 dingtalk_group_members（发言成员）
     —— 群不写订阅者表：订阅者行是「可用 oToMessages 私聊的人」，群不是
  → 目标解析：@短ID > 群 bound_session_id > 群 last_session_id（整群一个作用域，键是 conversation_id）
  → 正文前标注发言人（昵称仅显示文本，不作身份/权限依据——共享群不推断成员身份）
  → 表情回执照旧贴在用户原消息上（emotion/reply 带 openConversationId）
  → 流式卡片投放到 IM_GROUP.<openConversationId>（群成员看同一个框，不是各自私聊）
  → 审批卡仍只发给「发起这条消息的那个人」（person target），群内其他人无权批
  → 回合终态：群发一条（/v1.0/robot/groupMessages/send）；群发失败才回退给
    「已登记发言」的成员逐个私聊
```

投递台账在群场景按 `会话 + 发起人 staffID` 记账（卡片挂在请求者名下），所以群终态只补发卡片没承载的剩余部分。群作用域与私聊作用域互不污染：同一个人在群里 `/bind` 不改变他私聊的默认会话，反之亦然；`/bind` 列表缓存也按 `group:<cid>` 与 `staffID` 分开命名空间。

外部群成员没有 `senderStaffId` 时：群仍可对话（目标是会话），但按人键控的能力降级——无台账、无审批卡、无私聊回退。

### 10. 引用消息（回复某条消息）

```
用户长按/右键某条消息「回复」再发消息 → Stream 回调的 text 对象带
  isReplyMsg=true 与 repliedMsg={msgType, content}
  ⚠️ Go SDK 的 BotCallbackDataModel 没有这两个字段，注册 SDK 的
     RegisterChatBotCallbackRouter 会把它们丢掉——必须自己注册
     /v1.0/im/bot/messages/get 的原始帧（stream.go onChatBotFrame，双解码：SDK 模型 + inboundTextModel）
  → parseQuote 按 repliedMsg.msgType 读正文（content 可能是对象，也可能是转义的 JSON 字符串）：
      text → content.text / content 本身
      interactiveCard → 遍历 cardContent 取 elementType=="TEXT" 的 value，按文档顺序 \n 拼接
        上限 512 节点 / 16 层 / 128KB，越界整棵树丢弃（外部数据，不做无界遍历）
        再退回 content.text 摘要，但 [交互卡片消息] / [interactive card message] 这类占位符不算正文
        都没有 → 「[交互卡片引用：原卡片正文不可用]」
      picture / file / richText → 附件（downloadCode，或 pictureDownloadCode）
  → mergeQuoteMedia：被引用的附件并进本条消息的下载列表（按 downloadCode 去重），
    并生成「引用附件：2, 3（按本条消息附件顺序编号）」——序号是合并后的位置，用户看到的编号必须是这个
  → 交给会话的正文变成两段信封（对齐 Qoder 的 inboundQuote / inboundUserMessage）：
      [引用消息，仅作上下文]
      <引用正文>
      引用附件：…

      [用户消息]
      <用户这次打字的内容>
```

**引用消息永不执行命令**（`classifyInbound`，对应 Qoder 的 `commandEligible = msgtype==="text" && !quote && !inboundError`）：引用里的 `/stop` 是用户在指那条消息，不是要停任务；它也不作为待答问题的文本答案。`@短ID` 前缀仍然生效（那是文档承诺的目标选择方式，不是命令）。

两处**有意不照抄** Qoder，都在代码注释里写了原因：

1. 引用载荷读不出来时 Qoder 直接拒收整条消息（`prepareInbound` 抛 `CHANNEL_INBOUND_DOWNLOAD_FAILED`），用户打的字就没了；本实现保留正文、只标注「引用内容不可读」。
2. 带附件的 slash 命令 Qoder 当普通文本吞掉；本实现沿用 `CommandWithAttachment` 拒绝并解释，命令不会静默丢失。

## 11. 桌面 ↔ 钉钉双向镜像

对齐 Qoder「在桌面端继续对话」：只有在钉钉里**显式 `@短ID` 指定过**的会话才与钉钉聊天双向镜像。`/bind` 与粘性目标只决定下一条消息进哪个会话，不再自动开启镜像；一次新的 @ 会替换旧的同步会话，因此一个钉钉用户/群任意时刻只同步一个会话。

```
钉钉 → 会话：既有链路（Stream 回调 → SendMessageToSessionFromDingTalk → EnqueueAndMaybeStart）
  → 仅当消息显式 @短ID 时写入 sync_session_id（用户/群各一行；新 @ 覆盖旧值）
会话 → 钉钉：Web/桌面 chat handler 在消息落库成功后调 MirrorUserInput
  → 只解析 sync_session_id 指向的那一个会话（不广播给无关订阅者）
  → 复用 mgr.sendLongMarkdown（同一 sender、分段、表格降级、群/私聊场域）
  → 用户消息一条：`📝[ClawBench | 会话名] <原文>` 单行小字前缀，对齐 Qoder 的 `📝[Qoder] <text>`；
    括号里用 `sessionDisplayLabel`（`display_name | 会话名`，与回复卡片标题一致），
    会话名解析不到时退回 `📝[ClawBench]`；不用 `### 会话标题` 大标题，
    避免镜像提示比回答本身更醒目
  → 助手回复仍走 PushSessionEvent → sendTerminalToChats 一条
  → 钉钉-origin 输入不会回环（入口不同，且 MirrorUserInput 拒绝 MirrorIM）
```

同步的群按 `conversation_id` 整群投一份，不按成员逐个私聊；会话没有被显式 @ 过时整条链路 no-op（包括 `/bind` 与粘性目标都不触发镜像/终态推送）。会话级投递与「WS 在线是否抑制」是两件事：`push_when_client_online` 关闭（默认）时只要有一个网页/桌面客户端连着，钉钉对所有会话都静默（`clientOnline()` 的全局 `HasConnectedClients` 门）；开启后只放行被显式 `@短ID` 的那个会话（`explicitlyAddressedSession()` 读 sync 标记），其他会话仍静默；验证被 @ 的会话时不必关浏览器。`/bind` 与粘性目标只寻址，不决定镜像范围。

助手回复正文与 Qoder CN 的回复卡片同形：直接以答案开头，不再有 `### 会话标题` 或 `**项目**: <path>`；会话标题只留在 `msgParam.title`（会话列表预览），输入镜像仍是紧凑的 `📝[ClawBench] <原文>` 单行。

## 12. 任务结果投递

对齐 Qoder 的 `deliver_result`，但用进程内文本协议替代它的外部 MCP server：只有 `push_mode: dingtalk` 时，系统提示才会告诉 Agent 可以发 `<clawbench-deliver-result files="/abs/a.png,…">正文</clawbench-deliver-result>`。没有这个标签就什么也不投——自动 `send_created_files` 是另一条路，不作为触发条件。

```
Agent  replies 带 delivery 标签
  → ExtractDeliverResult 从文本块解析，保留标签内正文、剥掉包装
  → 投递门槛：会话必须唯一关联一个钉钉聊天
    （dingtalk_subscribers / dingtalk_group_targets 的 bound、last 目标）
    0 个或 >1 个不同目标 → fail closed，不猜收件人
  → 预算同 Qoder：10 个文件 / 图片 10MB / 文件 16MB / 单轮 32MB
  → 用 Manager 的定向 sender 发送文本与文件；群只投一份
  → runTurnFinalize 从最终正文读改写回库，剥掉残留标签
```

定时任务走同一个 finalize 钩子（`settleTaskAttempt`），因此「做完周报后把正文和原文件发到钉钉」这类请求不需要单独代码路径。流式卡片与 Web 实时气泡都会过滤标签包装（支持跨增量拆包），不会看到 `<clawbench-deliver-result…>`；标签内正文仍是用户可见的回答。`files` 只接受会话项目目录内的绝对路径（模型输出可被注入，不能让它把数据库或家目录文件上传到钉钉）。与 Qoder 的差异：**没有**收件人目录/`choose_recipient`/staging 目录/回执轮询——目标由会话绑定唯一决定，Agent 不能指定收件人，这也避免了跨会话投递。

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
  card_template_id: ""    # 可选：问题卡片模板 ID；留空=钉钉官方公共交互模板（Qoder 同款，默认发卡），配置则走自建模板旧契约
  send_created_files: false # 可选：是否把本轮生成文件回传钉钉
  ai_card_template_id: ""   # 可选：AI 流式卡片模板 ID；为空回落钉钉官方公共回复卡片（Qoder CN 同款）
  approval_card_template_id: "" # 可选：审批卡片模板 ID；留空=官方公共交互模板（Qoder 同款），配置则走自建模板旧契约
```

**开关语义**：`dingtalk.enabled` 是真正的启停开关，启动与热更新的门都读它——写成 `enabled: false` 时，即使 `push_mode: dingtalk` 且凭据齐全也不会创建 Stream 客户端（同一个 AppKey 只能有一个 Stream 会话，写关却还在跑会白白占住这个会话）。`push_mode` 仍然负责「三选一」选渠道，所以 `enabled: true` 但 `push_mode` 不是 `dingtalk` 时也不会启动。两者缺省时：`ApplyDefaults` 从 `push_mode == "dingtalk"` 派生 `Enabled`（兼容只写 `push_mode` 的老配置），也反向从 `enabled: true` 派生 `push_mode`；**只有 config.yaml 显式写了 `dingtalk.enabled` 时，显式值优先，不再被 `push_mode` 覆盖**。Settings UI 改 `push_mode` 或 `dingtalk.enabled` 会同步这两个字段，热更新走同一条门（`hotReloadDingTalk`）。

访问仍走 Stream：企业应用需开启机器人能力与 Stream 模式；卡片模板需已发布并授予互动卡片实例写权限。**AI 流式卡片另需「AI 卡片流式更新权限」（`Card.Streaming.Write`）**。**同一个 AppKey 只能运行一个 Stream 客户端**，多副本部署时需保证只有一个实例消费 Stream（或使用钉钉的多实例分流能力）。

群聊不需要额外配置：机器人被拉进群、应用授予「企业内机器人发送消息」权限即可；群主动发送走 `/v1.0/robot/groupMessages/send`（`robotCode` + `openConversationId`），群卡片场域需 `Card.Instance.Write`。群成员名单不依赖通讯录权限——只登记「在群里发过言」的人，因此私聊回退的范围等于实际发言者。

## 扫码接入（设备码注册）

除了手工填写 AppKey / AppSecret，设置 → 消息推送 → 钉钉提供「扫码接入钉钉」：用手机钉钉扫码，由钉钉在该账号当前组织下创建一个企业内部应用与机器人，凭据自动回写。服务端只拿设备码轮询，不代用户操作组织。

### 流程

```
POST /api/push/dingtalk/login          取二维码与 login_id（进行中重复调用复用同一会话）
  → 前端渲染 qr_url 为二维码
  → 手机钉钉扫码，在扫码账号的当前组织下创建企业内部应用 + 机器人，手机端确认
  → GET /api/push/dingtalk/login?id=<login_id>   按 poll_interval_ms 轮询
  → state=success：服务端把 client_id / client_secret 写入
      dingtalk.app_key / dingtalk.app_secret（有 agent_id 时一并写入），
      自动启用 push_mode=dingtalk 并触发 Stream 重连（与手工填凭据走同一条热更新门）
  → state=failed / expired：结束轮询，保留手工填 Client ID / Secret 的降级路径
DELETE /api/push/dingtalk/login?id=<login_id>    取消会话、停止后台轮询（幂等）
```

`success` 是唯一落盘凭据的状态；`waiting` 同时涵盖「未扫码」与「已扫码待手机端确认」。已成功落盘的凭据不因 `DELETE` 或被回收的会话而清除。

**「已连接」状态来自持久化配置，不是内存会话**：扫码会话只存在服务端内存，页面刷新或服务重启都会让它消失；凭据则写在 `config.yaml`，启动时重新加载。因此面板以 `GET /api/config` 的持久化配置为准（尚未加载时先拉取），`push_mode=dingtalk`、`dingtalk.enabled` 未被显式关闭且 `app_key` / `app_secret` 齐全即显示「已连接」并提供重新扫码入口——不能因为内存会话消失就退回「未开始」。轮询遇到 `404`（会话被回收或服务重启）时同样先重读配置：若凭据已落盘说明扫码其实已经成功，直接显示已连接，而不是「二维码已过期」。

**凭据不出服务端**：任何 `DingTalkLoginView` 响应都不含 `client_secret` 或 `device_code`——前者只写盘不回读，后者是服务端持有的设备码轮询凭据，不下发给浏览器；前端只拿到 `login_id` 和二维码内容。

**失败原因分类**：钉钉 `poll` 返回 `FAIL` 时，服务端解析 `fail_reason` / `errmsg`：未加入组织、权限不足、组织限制创建应用/机器人分别映射到明确中文文案与 `CHANNEL_PERMISSION_REQUIRED`（其它原因仍为 `CHANNEL_SETUP_FAILED`），钉钉原始提示以截断形式附在文案末尾。前端优先展示 `message`（诊断码仅作兜底），失败态给「创建组织」AppLink 按钮加主按钮样式并高亮引导卡片，避免用户只看到裸错误码。

### 组织创建约束（必须用户本人完成）

钉钉**没有创建组织 / 企业的服务端 API**，默认组织可能限制创建应用。若扫码时报「当前组织不允许创建应用」：

1. 先用**手机钉钉**新建或切换到一个新组织，再回到页面重新扫码。可从 AppLink `https://applink.dingtalk.com/page/createorg` 唤起（Android / iOS 客户端需 ≥ 6.5.45）。
2. 这一步只能由用户本人在手机上完成，服务端和网页都代替不了。
3. **应用归属创建它的组织**，建错组织不能迁移：需要换组织重新扫码创建，并删除旧应用。

### 协议来源与降级

扫码注册调用 `oapi.dingtalk.com/app/registration/{init,begin,poll}` 三段端点，协议来自钉钉官方 MIT 插件 `dingtalk-openclaw-connector`（Qoder 0.0.3 同款），**未被钉钉开发者文档正式承诺**，接口/字段可能随插件版本变化。请求带品牌参数 `source=ClawBench`、`defaultRobotName=ClawBench`；但钉钉托管授权页的文案仍可能显示 OpenClaw 品牌，这是钉钉侧页面，不是本项目配置错误。

任何一段失败（网络、组织限制、钉钉改协议、用户取消）都**不修改已有配置**，用户仍可在同一页面手工填 Client ID / Client Secret（及 AgentID）接入。

### 端点与字段

| 方法 / 路径 | 参数 | 响应 |
| --- | --- | --- |
| `POST /api/push/dingtalk/login` | 无 | `202` + `DingTalkLoginView`；进行中重复调用复用同一会话 |
| `GET /api/push/dingtalk/login` | `id`（`login_id`，必填） | `200` + `DingTalkLoginView`；`400` 缺 id；`404` 会话不存在 |
| `DELETE /api/push/dingtalk/login` | `id`（`login_id`，必填） | `204` 取消（幂等，未知 id 同样 204） |

`DingTalkLoginView` 字段（与 `internal/api/openapi.yaml` 一致）：

| 字段 | 类型 | 含义 |
| --- | --- | --- |
| `login_id` | string | 会话标识，用于轮询 / 取消的 `id` 参数 |
| `state` | string | `waiting` / `success` / `failed` / `expired`，业务判定只看它 |
| `qr_url` | string | 待渲染成二维码的内容 |
| `stage` | string | 钉钉注册流程原始阶段码，仅用于进度展示与排障 |
| `message` | string | 面向用户的进度提示 |
| `error` | string | 失败原因（成功时为空） |
| `expires_at` | integer(int64) | 会话过期时间，Unix 毫秒 |
| `poll_interval_ms` | integer | 前端下次轮询应等待的毫秒数 |

「二段状态码」指外层 `state` 与内层 `stage` 不是一回事：钉钉侧先报「待扫码」、再报「已扫码待手机确认」，这两段在本项目都收敛为 `waiting`；`stage` 保留原始阶段码用于排障，前端不要拿它自行推断成功，只有 `state=success` 才表示凭据已落盘。

## 卡片模板契约

### 公共交互模板（默认，`card_template_id` / `approval_card_template_id` 留空）

问题卡片与审批卡片共用钉钉官方发布的**公共交互模板** `c2a6355b-9724-4f7e-9653-d33fcb3311bb.schema`——与 Qoder 官方钉钉插件（`dingtalk-channel`）的 formCard 契约逐字段对齐，无需自建模板即可发卡。留空即用此模板（默认开启卡片）；显式配置任一模板 ID 则该卡片族回落到自建模板的旧契约（见下节）。

公共参数（`cardParamMap`，全部字符串）：

| 变量 | 问题卡 | 审批卡 |
| --- | --- | --- |
| `question_id` | 活动 `question:0:submitAll`；终态 `readonly` | 活动 `permission:form`；终态 `readonly` |
| `question_title` | i18n「需要你补充信息」 | `display \| 会话` |
| `question_desc` | 活动：逐题「N. 问题」+ 带描述的选项 + 作答提示 + 「点击「取消」将结束本次执行。」；终态：状态文案 + 「你的回答」摘要表（每题 问题/答案 两行，总量 1800 rune 预算截断） | 活动：提示语 + 操作/命令/文件 + 风险 + 取消提示；终态：状态文案 + 同描述（+ 批准/拒绝结果行） |
| `card_status` | `pending` / `submitted` | `pending` / `submitted` / `expired`（他端已处理/过期）/ `unconfirmed` |
| `form_btn_text` | 活动=「提交答案」；终态=状态文案 | 活动=「提交选择」；终态=状态文案 |
| `form` | JSON 字符串 `{"fields":[...]}`；终态置空 `{"fields":[]}` | 同左 |

问题卡 form 字段（每题两个，映射 `qN_choice` / `qN_custom`）：

- `qN_choice`：`SELECT`（单选）/ `MULTI_SELECT`（多选），`label` 为 `N. <问题>`，`required:false`；选项 value 依次为 `option_0..option_N`（text 为 `标签 — 描述`，无描述时仅标签）。单选在最前面追加一个空值选项「不选择（清空）」——钉钉原生 SELECT 没有清除控件，这是撤销误点的唯一办法，空值按「未选」处理；不再生成「其他」选项（自由输入框始终可见）。单选 `defaultValue` 为 `{index,value}`；多选为 `{index:[…],value:[…]}`（初始为空数组）。
- `qN_custom`：`TEXT`，**始终可见**（`hidden:false`）：单选下拉的推荐项未必包含用户想要的答案，用户不需要先选「其他」才能输入。有选项时 `label` 为 `输入答案`/`补充说明`，**不带题号**（它与上方下拉属于同一题，重复 `N.` 会看起来像两道题）；无选项时才是 `N. 输入答案`。`placeholder` 输入提示。只填这一栏、不动下拉也能提交：`parsePublicAskForm` 把 `qN_choice` 缺省 / `""` / `{value:""}` / 空数组都视为「未选」，直接把 `qN_custom` 文本作为答案（钉钉没选下拉时回传的是空字符串，不是缺字段）。下拉已选具体选项、这一栏也填了内容时，**两者都保留**（选项一行 + 输入文本一行），与 Web 卡片一致。

审批卡 form 字段：

- `approval`：`SELECT`、`required:true`、`label`「请选择操作」，选项 `{value:<ACP optionId>, text:<option 名称>}`——value 直接用 ACP optionId，不再用序号。
- `feedback`：`TEXT`、`required:false`、label「补充说明（可选）」；有值时以「补充说明：…」发回会话（尽力而为，失败不阻塞审批）。

回调（`cardPrivateData.actionIds` + `.params`，按 outTrackId 前缀 `clawbench-ask-` / `clawbench-appr-` 路由）：

| 回调 | 判别 | 处理 |
| --- | --- | --- |
| 取消 | `params.user_cancel == true/"true"` | `StopAndClearSession` 结束本次执行；卡片翻终态（`card_status=submitted`、状态文案「正在结束本次执行。」）；移除待答/待批登记 |
| 问题提交 | `actionIds[0]==question:0:submitAll`，`params.form`（对象或 JSON 字符串均可解析） | 单选 `{index,value}`：`value=="other"` 或**未选下拉**时取 `qN_custom` 文本，选中具体选项且 `qN_custom` 非空时两者都保留（选项一行 + 输入文本一行，与 Web 卡片一致）；多选 value 字符串数组（`option_N` → 标签，没勾选项时取 `qN_custom`，有勾选项时补充文本追加在选中项之后）→ 组装桌面同款 `- 选项` 列表（多题空行分隔）→ `SendMessageToSession` → 卡片 submitted 终态 + 「回答已提交」确认；重放语义同旧契约 |
| 审批提交 | `actionIds[0]==permission:form`，`form.approval` 为 `{index,value}` 或纯 optionId 字符串（两种都防御） | 校验 value ∈ 已知 optionId → `RespondPermission(sessionID, permissionID, optionID, false)`；成功→ submitted 终态（已允许/已拒绝）；权限已被他端处理 → expired 终态（已在其他端处理）；`form.feedback` 非空时并入结果文本发回会话 |
| 校验失败 | form 非法 / 选项越界 / 可疑键 | 卡片保持 `pending`，`lastMessage` 提示重选 |

防御规则与插件 `callbackAction` 一致：`actionIds` 必须恰好一个；`params` 出现 `choice/actionId/operation/version/token/sessionId/turnId/user_cancel` 中任一键（取消路径除外）即不视为可信提交，绝不把 params 直接当答案。点击者 ≠ 卡片收件人时保持拒绝（`PushApprovalDenied`）。

### 自建模板旧契约（`card_template_id` / `approval_card_template_id` 显式配置）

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

### AI 流式卡片模板（`ai_card_template_id`）

**默认无需建模板**：`ai_card_template_id` 留空时，代码回落钉钉官方发布的**公共回复卡片** `675cde2f-f526-40cb-b828-f5b2b57b8b77.schema`——与 Qoder CN 钉钉机器人同款的样式：普通气泡、左下角状态行（`statusLine`：处理中… / 处理已结束。），**没有**彩虹渐变边框和「内容由AI生成」脚注。变量契约：流式变量 `content`；建卡发 `title/lastMessage/statusLine/flowStatus=2/hasAction=false/blockList=[]/copy_content=""`；终帧实例更新发 `content=该段全文`（每卡一段，不再有 8K 总量闸门）、`statusLine=处理已结束。`、`flowStatus=3`、`copy_content=该段全文`、`blockList=5500-rune 分段`。钉钉另有带彩虹边的旧公共流式打字机卡片 `8aebdfb9-…-schema`（AgentScope 内置的那个），代码不再内置它——若要换过去就把模板 ID 显式配进 `ai_card_template_id`，或自建模板。自建**AI 卡片**类型模板时，开启流式 Markdown 组件并绑定变量：

| 变量 | 含义 |
| --- | --- |
| `title` | 标题，形如 `Qoder \| 会话名` |
| `content` | 流式 Markdown 变量（组件必须选「流式」类型；服务端每帧 `isFull=true` 全量覆盖） |
| `lastMessage` | 会话列表预览 |

应用需授予「AI 卡片流式更新权限」（`Card.Streaming.Write`）。流式状态（处理中/输入中/完成/失败）由卡片平台按 streaming API 的 `isFinalize`/`isError` 自动驱动。

`PUT /v1.0/card/streaming` 的请求体按官方 API 调试台（apiExplorer「卡片流式更新内容」）逐字段核对为：`outTrackId`、`guid`（每帧一个新 UUID）、`key`（流式变量名）、`content`、`isFull=true`（Markdown 变量必须全量覆盖）、`isFinalize`、`isError`——**没有** `type` 字段。与 Qoder 插件的调用完全一致（`im/channel.mjs` 的 `stream()`），且它从不把 `isError` 置真：失败与停止都用正文说明，见第 7 节。

### 单框交互：表情回执 + 卡片正文 + 投递台账

对齐 Qoder CN 钉钉 IM「一个框、左下角状态变化」的体验，避免一轮对话出现多个气泡：

1. **表情回执（`emotion.go`）**：入队成功后调 `POST /v1.0/robot/emotion/reply`（`emotionType=2`，固定 `emotionId=2659900`/`backgroundId=im_bg_1`，文案 `PushAckEmotion`），在用户原消息上贴 `👌收到` 表情，不产生机器人气泡。并发上限 8；表情 API 失败、或消息带附件告警（下载失败/截断）时，降级为原 Markdown 回执。
2. **卡片正文（`stream_card.go`）**：回复按 4000 rune 一段（Qoder `splitDeliveryText` 同款断句），每段一张卡，段内每帧全量覆盖；终帧逐卡发 `isFinalize` 后再发一次 `PUT /v1.0/card/instances`（`updateCardDataByKey`）把该段完整回复写进 `content`，仍不出现 Markdown 气泡。官方回复卡片在终帧实例更新里同时翻到完成态：`statusLine=处理已结束。`、`flowStatus=3`、`copy_content`/`blockList`（5500-rune 分段）；处理中时 `statusLine=处理中…`。
3. **钉钉不附加「回复提示」**：飞书/微信的终态 Markdown 会拼 `发送 @短ID <消息>` 提示，钉钉通道不拼——Qoder 没有这条，且卡片已承载全文时它会变成一条只含提示的独立气泡（与「一个框」目标冲突）。`@短ID` 仍在 `/help` 里说明。
4. **投递台账（`recordCardDelivery` / `takeCardDelivery`）**：卡片成功承载的 rune 数按 `会话+用户` 记账（TTL 10 分钟，取后即删）。终态推送（`sendTerminalToSubscribers`）据此只补发未承载的剩余部分（段首标 `PushCardContinues`），完全承载则不再发文本消息；没有卡片台账的用户仍收全量 Markdown（正文以答案开头，不带会话标题/项目行）。该会话正被客户端查看时整轮推送才抑制；别的会话照常送达。**`StreamFinal` 同步等待终帧完成（上限 6s）才返回**——台账由终帧 HTTP 落账，而完成推送紧跟执行器 `Finalize` 发出，不等就会「卡片 + 全量 Markdown」各发一份（回归测试 `TestStreamCard_SlowFinalFrameDoesNotRaceTerminalPush`）。

### 审批卡片模板旧契约（`approval_card_template_id` 显式配置时）

普通互动卡片模板，变量（`cardParamMap` 键）：

| 变量 | 含义 |
| --- | --- |
| `title` | 标题，形如 `Qoder \| 会话名` |
| `intro` | 提示语（Agent 请求执行以下操作） |
| `tool` / `command` / `file_path` | 工具名、命令、文件路径（后两者可能为空） |
| `risk` | 风险提示文案 |
| `status` | `pending` / `approved` / `rejected` / `handled`，模板据此显示结果并禁用按钮 |
| `result` | 处理结果文本（已批准：Allow once 等） |
| `b1`…`b4` | 按钮文案，来自 ACP options（按序填充，空串表示无该按钮，模板据此隐藏） |
| `lastMessage` | 会话列表预览 |

按钮动作必须走卡片回调（Stream），每个按钮的私有参数写死自己的序号：`{"option_index": "0"}`…`{"option_index": "3"}`（0 基）。服务端按序号映射回会话的真实 optionId，模板无需注入动态 id。

## 已实现 / 未实现

已实现：

- 即时回执（文本、图片、文件、富文本消息）：首选 `👌收到` 表情回执，降级 Markdown
- 引用消息（回复某条消息）读取：卡片正文/文本/附件都能带进上下文，引用消息不执行命令（见第 10 节）
- `display_name | 会话` 消息标题与卡片标题
- `/bind`、`/unbind`、绑定优先级、`@短ID` 优先级；`/bind --limit N`（上限 10，序号→会话用上次列表缓存）、列表项的相对时间（刚刚/N 分钟前/昨天/MM-DD）
- `/status`（当前会话 + 是否在处理）与 `/pending`（等待回答/审批的请求清单）
- `/model`（列出会话 Agent 可用模型 + 标出在用）与 `/model <序号|模型名>` 切换；`/workspace` 作为 `/new` 的同义命令
- 桌面 ↔ 钉钉双向镜像：仅最近一次显式 `@短ID` 指定的会话同步 Web/桌面输入与回复（每次 @ 替换旧会话）；`/bind` 与粘性目标只寻址不镜像；钉钉-origin 输入不回环（第 11 节）
- 任务结果按需投递：Agent 用 `<clawbench-deliver-result>` 显式请求，只投会话唯一绑定的聊天，支持定时任务（第 12 节）

Qoder 另有一条 `/answer {token} <回答>`（用文本回答卡片问题/审批，卡片不可用时也有入口）。ClawBench 不需要它：待回答记录按发起人键控，`/answer` 要解决的「找哪张卡」问题在这里不存在——文本直接回答当前问题即可（见第 3 节）。
- 问题卡片（默认公共交互模板下拉/多选 + 「取消」结束执行；自建模板旧契约保留）+ Stream 回调 + 答案回传 + 确认消息 + 卡片状态更新
- 打字回答交互请求：文本降级问题任何消息即答案；已发卡问题只接受精确命中的序号/选项文字（含逗号分隔多选），答完同步把卡片翻到 submitted 并记重放台账
- 发卡失败时的编号文本降级与待回答状态
- 生成文件回传（可配置；图片以 `sampleImageMsg` 内联显示、其余 `sampleFile` 卡片；限 10 个 / 图片 10 MB / 文件 16 MB / 单轮 32 MB；漏发有明确提示）
- 问题待答时抑制一次完成推送
- 按会话定向推送：目标 = 显式 `@短ID` 同步 ∪ `/bind` 绑定 ∪ 粘性 `last_session_id`，再加上本回合的单聊发起人；群回合另加发起群。没有广播兜底——从未与某个会话建立关系的订阅者不会收到它的回复
- 长消息分段 + 表格降级（手机端可读，超出段数上限打包 zip 回传）
- AI 卡片 token 级流式 + 单框终态正文（默认用钉钉官方公共回复卡片——左下角状态行、无彩虹边框，自建模板可选；均需 `Card.Streaming.Write`）：全文落在卡片里（超 4000 rune 分多张卡，绝不截断成预览），不再另发一条全文；发送后立刻建卡（不等首个文本增量），停止/失败的轮次在收尾正文说明结局
- 审批卡片：IM 内批准/拒绝高风险工具（默认公共交互模板，含可选补充说明与「取消」；自建模板旧契约保留），Web 端先处理时卡片自动锁定
- 群聊：@机器人 判定用钉钉 `isInAtList`、整群共享一条会话（`dingtalk_group_targets` 按会话键控 `/bind` 与粘性目标）、发言人标注、群场域流式卡片与问题卡、审批卡只发发起人、群终态只发一份（失败才回退成员私聊）
- 中文/英文文案
- 准入配对（`dingtalk.users` 非空时启用）：`pairing.go` 在**自动订阅和任何会话操作之前**判定作用域是否已被允许——私聊按 `person:<staffId>`、群按 `group:<conversationId>`（整群一次决定，不外溢到成员私聊）。未允许时登记申请、告诉申请人「已向机器人主人发起访问申请」，并给每个主人发一张带「允许配对 / 忽略配对」的交互卡（卡片全失败时降级为 Markdown 文本申请）。主人点「允许」后：状态落库、同批次的其他卡片一并作废、给申请人发「已允许访问」，并**重放他等申请期间发的那条消息**（只留最新一条，10 分钟窗口，取后即删所以回调重投不会二次执行）。
  - 与 Qoder 的差异：Qoder 的申请队列在应用内（`requestCard()` 在钉钉侧直接抛 `CHANNEL_TEMPLATE_AUTHORIZATION_REQUIRED`，只有申请人收到一句提示），ClawBench 没有等价的宿主事件总线，所以申请直接落在钉钉的主人卡片上。代价是卡片可能被错过——因此加了 **30 分钟重问窗口**：pending 超过窗口后对方再发消息会重新发一张卡，不会永远静音。Qoder 不需要这条，它的队列不会丢。
  - 主人身份是**个人的**：主人在一个没被批准的群里发言不会顺带把整群放进来的（群作用域永远要自己那行 approved），否则「我是主人」会退化成「群里所有人都进来了」。
  - 队列上限 100（与 Qoder 同值）：满了之后新申请直接失败并记日志，已有申请仍可刷新名字。
  - `dingtalk.users` 为空 = 网关整体关闭（没有主人可问，行为与旧版本一致）；表为空、读取失败一律按「未允许」处理，宁可掉一条消息也不放开整个会话库。

未实现（平台或权限限制）：

- 发送者名称按会话动态变化（应用级固定）
- 客户端原生「查看更多」折叠、表格在手机端的可靠渲染（发送端已用分段 + 降级规避，但折叠行为本身是客户端的，无法复刻）
- 语音消息转写、合并转发消息解析（当前会回复「暂不支持该消息类型」）
- 一对一复刻 QoderWork 的桌面任务列表/接管语义；ClawBench 用会话绑定等价实现

对照 Qoder 插件源码（`im/channel.mjs`）逐项核实后，以下**不是**该插件的行为，因此本分支也不做，避免被当成缺口重复补：

- **工具步骤进度列表**（「正在读取文件…」「已完成：搜索代码（3 步）」）：插件只把助手文本灌进卡片（`assistantOutput` 过滤掉 `parentToolUseId` 与非 text 片段），`statusLine` 恒为 `inboundStreamReceived` / `replyFinished` 两条固定文案，没有任何渲染步骤清单的代码路径。
- **错误态卡片 / `isError` 流式帧**：`#finishStream` 与增量帧一律 `error:false`；失败只以本地化正文出现（`turnFailed` / `turnInterrupted` / `turnResultTruncated`），提交期错误按错误码映射成 `hostUnavailable` / `turnRejected` / `failed` 文案后当普通消息发出。本实现的对应物是 `PushTurnInterrupted` / `PushTurnFailed` 收尾行与 `PushSendMessageFailed` + 错误详情。
- **多张问题卡排队**：插件把一次 `AskUserQuestion` 的全部问题压进同一张卡（公共表单模式：`qN_choice`/`qN_custom` + 一次 submitAll；自建模板模式才做「问题 i / n」翻页），同一聊天同时只有一个 `current` 交互、后来的排队。本实现同为「一次交互一张卡、逐轮追问各出一张」，等价。

**投递范围按回合来源**（对齐 Qoder 的 `receipt.origin`）：IM 回合必定回投钉钉；桌面/Web 回合只有在会话**显式绑定**了钉钉聊天时才镜像过去（用户消息与助手回复各一条）。是否因 WS 在线而静默由 `push_when_client_online` 单独控制：关闭（默认）时全局静默——任一网页/桌面客户端连着，所有会话都不推送钉钉；开启时只放行被显式 `@短ID` 的那个会话，其余会话（以及无会话上下文的任务/通用推送）仍静默。该开关与「哪些会话能投递」正交，未绑定会话始终不镜像，钉钉-origin 消息不会回环。细节见第 11 节。

## 验证

逐条文案与交互对齐审计（Qoder CN 0.0.3 ↔ 本项目）见 [`docs/dev/dingtalk_qoder_interaction_parity.md`](../dev/dingtalk_qoder_interaction_parity.md)。

- `go test ./internal/push/...`
- `go test ./internal/service -run 'TestAskQuestionsFromBlocks|TestCreatedFilePaths|TestParseIMPermissionInput|TestIMStreamEventHook|TestNoNewHardcodedUserVisibleCJK'`
- `go test ./internal/model -run TestConfigReferenceMatchesConfigFile`
- `go build ./cmd/server`（干净 clone 缺少 `internal/frontend/dist` 时需先构建前端或放置占位文件）
