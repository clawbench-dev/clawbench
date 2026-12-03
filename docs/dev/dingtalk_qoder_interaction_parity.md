# 钉钉交互文案与 Qoder CN 0.0.3 对齐审计

对照源：`/data/packages/clawbench-all/0.0.3/im/channel.mjs`
- 交互消息表：`channel.mjs:47960`–`48245`（`messages` 对象）
- 命令帮助：`channel.mjs:48107`–`48108`
- 配对标题与动作：`channel.mjs:94029`、`94748`–`94749`
- 结果投递提示词：`channel.mjs:95315`

对照目标：`internal/i18n/locales/active.zh.yaml`、`active.en.yaml`（同一 key 在两文件顺序一致）。

**规则**：Qoder 文案里点名产品（`Qoder`）的地方一律改为 `ClawBench`，其余句式照抄；Qoder 的 `{time}` / `{command}` 等占位符改为本项目的 Go 模板形式（`{{.Time}}` / `{{.Command}}`），**中英文占位符逐字一致**。本次只动文案，不新增/删除任何已有 key。

## 1. 核心交互（`interaction*`）

| Qoder key | Qoder zh / en | 我们的 key | 我们的值 zh / en | 决定 |
|---|---|---|---|---|
| `interactionMulti` | 多选用逗号分隔，也可直接回答。/ Separate choices with commas, or type your answer. | **`PushAskMultiHint`（新增）** | 多选用逗号分隔，也可直接回答。/ Separate choices with commas, or type your answer. | 已对齐 |
| `interactionMention` | 发起人 @机器人回复。/ The requester should mention the bot when replying. | **`PushInteractionMention`（新增）** | 同 Qoder | 已对齐 |
| `interactionDeadline` | 此请求将于 {time} 自动处理，当前状态以 Qoder 为准。/ … at {time}. Check Qoder … | **`PushInteractionDeadline`（新增）** | 此请求将于 **{{.Time}}** 自动处理，当前状态以 **ClawBench** 为准。/ … at **{{.Time}}**. Check **ClawBench** … | 已对齐（品牌化 + 占位符） |
| `interactionDesktop` | 此请求需在 Qoder 中查看详情或完成授权。/ Open Qoder to review … | **`PushInteractionDesktop`（新增）** | 此请求需在 **ClawBench** 中查看详情或完成授权。/ Open **ClawBench** … | 已对齐（品牌化） |
| `interactionNotReady` | 暂时无法接收回答。发送 /pending 查看当前请求后再试。/ Your answer cannot be accepted yet. Send /pending … | **`PushInteractionNotReady`（新增）** | 同 Qoder | 已对齐 |
| `interactionSyntax` | 未能识别这个回答。按当前问题回复选项序号或文字；审批可回复“批准”或“拒绝”。/ … For approval, reply yes or no. | **`PushInteractionSyntax`（新增）** | 同 Qoder（保留 Qoder 自身中文写“批准/拒绝”、英文写 yes/no 的对应） | 已对齐 |
| `interactionOwner` | 此请求只能由发起人回答或审批。/ Only the requester can answer or approve this request. | **`PushInteractionOwner`（新增）** | 同 Qoder | 已对齐 |
| `interactionQueued` | 当前请求正在等待其发起人回答。发送 /pending 查看你的待处理请求。/ The current request is waiting for its requester. Send /pending … | **`PushInteractionQueued`（新增）** | 同 Qoder | 已对齐 |
| `interactionChanged` | 这条请求已更新，按最新显示的内容重新回答。/ The current request has changed. Reply using the latest prompt. | **`PushInteractionChanged`（新增）** | 同 Qoder | 已对齐 |
| `interactionResolved` | 此请求已处理或失效，无需回答。/ This request was handled or expired. No answer is needed. | `PushAskCardResolved`（保留） | 此请求已处理或失效，无需回答。/ This request was handled or expired. No answer is needed. | 已对齐（原本即逐字相同，未改）。审批专用另有 `PushApprovalHandledElsewhere` |
| `interactionEmpty` | 当前没有等待你回答或审批的请求。/ No requests are waiting for your answer or approval. | `PushPendingEmpty`（保留） | 当前没有等待你回答或审批的请求。/ No requests are waiting for your answer or approval. | 已对齐（原本即逐字相同，未改） |
| `interactionSubmitted` | 已将你的回答提交给 Qoder。/ Your answer was submitted to Qoder. | `PushAnswerSubmitted`（保留，改英文） | 已将你的回答提交给 {{.Name}}。/ Your answer **was** submitted to {{.Name}}. | 已对齐：`{Name}` 槽位沿用为 `{{.Name}}`（产品名/接待方），英文 `has been`→`was`，中文原文已符合句式未改 |
| `interactionFailed` | 暂时无法确认回答是否已提交。发送 /pending 查看最新状态；审批不会自动重试。/ … Approval will not be retried automatically. | `PushAnswerSubmitUnconfirmed`（保留，补子句） | 暂时无法确认回答是否已提交。发送 /pending 查看最新状态**；审批不会自动重试**。/ … check its status. **Approval will not be retried automatically.** | 已对齐（补齐 Qoder 的「审批不会自动重试」子句） |
| `interactionPermission` | Qoder 需要你审批 / Qoder needs your approval | `PushActionRequired` / `PushApprovalTitle` | 操作需批准 / Action requires approval；需要批准 / Approval required | **有意不同**：我们点名「操作/审批」，Qoder 点名发起方；审批场景由卡片标题承担 |
| `interactionProgress` | 问题 {current} / {total} / Question {current} / {total} | **`PushAskCardCount`（新增，应工作线 #5 请求）** | 共 **{{.Count}}** 题 / **{{.Count}}** question(s) | 已对齐题数语义：本平台卡片承载多问题，显示总数而非 `current/total`；仅多题 (>1) 时显示 |
| `interactionRequiresText` | （需附上说明）/ (feedback required) | `PushAskCardExtra` | 补充说明 / Additional notes | **有意不同**：作为输入项标签使用，而非提示后缀 |
| `interactionChoose` | 回复序号或选项文字。/ Reply with an option number or label. | `PushAskFallbackHint` | 直接回复选项序号或内容即可；多个问题请按顺序每行回答一个。 | **有意不同**：多了一行「多问题逐行作答」的本地说明 |
| `interactionChooseOption` | 回复序号或选项文字；需要说明时在后面补充。/ … append feedback where required. | `PushAskCardHint` | 请在下拉框中选择，或在补充框中填写后提交；也可以直接回复选项序号或文字。 | **有意不同**：卡片专用提示，含下拉框/补充框路径 |
| `interactionAnswer` | 回复序号或答案。/ Reply with an option number or your answer. | `PushAskFallbackHint`（覆盖） | 同上 | **有意不同**：与 `interactionChoose` 合并为一条兜底提示 |
| `interactionAllowOnce` | 允许一次 / Allow once | — | — | **有意不同**：按钮文案未单独建键；审批卡动作由工作线 #6 处理 |
| `interactionDeny` | 拒绝 / Deny | `PushApprovalRejected` | 已拒绝：{{.Name}} / Rejected: {{.Name}} | **有意不同**：我们是处理结果回执，不是按钮标签 |
| `interactionAnswerCommand` | /answer {token} <回答> / /answer {token} <answer> | `PushHelpAnswer`（新增，见第 3 节） | 直接回复选项序号或文字，即可回答卡片中的问题或审批。/ Reply with an option number or text to answer a card question or approval. | **有意不同**：本平台直接在聊天里回复即可，不走 `/answer token` 命令；帮助文案也据此写成文字回答说明（工作线 #7） |

## 2. 入站 / 轮次

| Qoder key | Qoder zh / en | 我们的 key | 我们的值 zh / en | 决定 |
|---|---|---|---|---|
| `inboundUserMessage` | [用户消息] / [User message] | `PushQuoteUserMessageTag` | '[用户消息]' / '[User message]' | 已对齐（原本即一致） |
| `inboundQuote` | [引用消息，仅作上下文]\n{content} | `PushQuoteEnvelope` | [引用消息，仅作上下文]\n{{.Content}} | 已对齐（占位符形式不同，语义一致） |
| `inboundQuoteCardUnavailable` | [交互卡片引用：原卡片正文不可用] | `PushQuoteCardUnavailable` | 同 Qoder | 已对齐 |
| `inboundQuoteAttachments` | 引用附件：{indices}（按本条消息附件顺序编号）| `PushQuoteAttachments` | 引用附件：{{.Indices}}（按本条消息附件顺序编号）| 已对齐 |
| `turnFailed` | 这次处理未完成，可以重新发送消息再试。/ This request could not be completed. Send your message again to retry. | `PushTurnFailed` | 同 Qoder | 已对齐 |
| `turnInterrupted` | 这次处理已停止。/ This request was stopped. | `PushTurnInterrupted` | 同 Qoder | 已对齐 |
| `turnResultTruncated` | 完整回复可在 Qoder 中查看。/ View the full reply in Qoder. | **`PushTurnTruncated`（新增）** | 完整回复可在 **ClawBench** 中查看。/ View the full reply in **ClawBench**. | 已对齐（品牌化） |
| `inboundStreamReceived` | 已收到，正在处理… / Message received. Processing… | `PushAckProcessing` / `PushCardStatusProcessing` | 已收到，正在处理… / Received — working on it… | **有意不同**：英文沿用既有更口语的卡片/回执语气 |
| `inboundUnsupported` | 暂不支持这种消息类型，请发送文字、图片或文件。 | `PushUnsupportedMsgType` | 暂不支持该消息类型（{{.Type}}）。请发送文字、图片或文件。 | **有意不同**：回显具体类型便于排查 |
| `inboundSummary` / `inboundSourceHeader` | [收到附件：{name}]；[消息来源，仅作上下文；…] | — | — | **缺失**：附件摘要与安全上下文块本平台未实现（其他工作线） |
| `inboundFailed` / `inboundReceiveFailed` / `inboundLimited` | 附件/语音接收失败或受限，含 {attachmentCount} 等限制说明 | `PushFileTooLarge`、`PushFilesDownloadFailed` 等 | 按附件维度拆分 | **有意不同**：本平台按文件分别报错，不使用 Qoder 的合并长句 |
| `directTitle` / `groupTitle` | 私聊 · / Direct · ；群聊 · / Group · | `PushGroupSpeakerLine` / `PushSessionLabelPrefix` | 【钉钉群 · {{.Name}}】{{.Text}} / 'Session ' | **有意不同**：群发言人标签带群名，未用「私聊·/群聊·」前缀 |

## 3. 命令 / 帮助 / 会话

| Qoder key | Qoder zh / en | 我们的 key | 决定 |
|---|---|---|---|
| `usage` | 用法：{command}，无需附加参数。 | `PushCommandUsage`（保留 `{{.Command}}`） | 已对齐（原本即一致） |
| `replyFinished` | 处理已结束。/ Processing has ended. | `PushCardStatusFinished` / `PushCardStatusLineDone` | 已对齐（卡片状态行另有简写） |
| `selectionUnavailable` | 无法选择此项。发送 {command} 查看可用选项后再试。 | **`PushSelectionUnavailable`（新增）** | 已对齐（占位符 `{{.Command}}`） |
| `helpAnswer` | /answer — 回答卡片中的问题或审批 | **`PushHelpAnswer`（新增）** | **有意不同**：本平台没有 `/answer` 命令（代码中无此处理器），改为描述真实操作——「直接回复选项序号或文字，即可回答卡片中的问题或审批。」/ "Reply with an option number or text to answer a card question or approval." |
| `helpGroupMention` | 群聊中使用命令前也需要 @机器人。 | **`PushHelpGroupMention`（新增）** | 已对齐 |
| `help` | 命令清单（/new /status /stop /pending /bind /help） | `PushHelpBody` | **有意不同**：本平台命令面不同（/ls /show /new /workspace /model /status /pending /bind /unbind /help 及 @短ID），不套用 Qoder 命令表 |
| `helpWorkspace` / `helpModel` | /workspace — 选择工作区；/model — 选择模型 | `PushHelpBody` 内两行 | **有意不同**：合并进同一份帮助正文 |
| `unknownCommand` | 无法识别这个命令。发送 /help 查看可用命令。 | `PushUnknownCommand` | **有意不同**：保留 `{{.Command}}` 回显用户输入，便于排查 |
| `sessionStatus` | Qoder 会话\n状态：{state}\n会话 ID：{session} | `PushStatusBody` | **有意不同**：加粗标签 + 短 ID，信息更全 |
| `running` / `ready` / `notRunning` | 处理中，或等待你回答 / 审批；空闲，可以发送消息；当前没有正在处理的请求，无需停止。 | `PushStatusRunning` / `PushStatusIdle` / `PushStoppedIdle` | **有意不同**：本平台用紧凑状态词，Qoder 用整句说明 |
| `sessionListUsage` / `sessionListTitle` / `sessionSelectHint` / `sessionListEmpty` / `sessionUnavailable` / `sessionSelected` | 围绕 /bind「切换会话」 | `PushBindLimitUsage` / `PushSessionListTitle` / `PushBindIntro` / `PushNewNoProjects` / `PushInvalidSessionID` / `PushBindDone` | **有意不同**：本平台 /bind 是「绑定会话到 IM」，语义与 Qoder 的「切换会话」不同 |
| `untitled` | 未命名会话 / Untitled session | `PushNoTitle`（（无标题）/ (untitled)） | **有意不同**：占位符样式不同，语义一致 |
| `new` / `idle` / `stopped` / `sessionMissing` / `sessionAccessDenied` / `channelPolicyDenied` / `boundSessionUnavailable` / `hostUnavailable` / `requestUnconfirmed` / `turnRejected` / `failed` | 会话生命周期与错误说明 | `PushNewCreated`、`PushStoppedTitle`、`PushSessionNotFound`、`PushRecentSessionUnavailable`、`PushSendMessageFailed` 等 | **有意不同**：按本平台的会话/项目/绑定语义撰写（工作线 #7） |
| `models` / `workspaces` / `modelSelected` / `workspaceSelected` / `workspaceNone` | 可用模型/工作区及选择回执 | `PushModelTitle`、`PushNewTitle`、`PushModelSelected`、`PushNewCreated` | **有意不同**：本平台「工作区」即项目，命令语义不同 |

## 4. 配对 / 结果投递 / 注册

| Qoder 位置 | Qoder 文案 | 我们的 key | 决定 |
|---|---|---|---|
| `pairingRequested`（messages） | 你暂时还无法与机器人对话，已向机器人主人发起访问申请。主人可在 Qoder 的{channel}配置页允许访问。 | `PushPairingRequested` | **有意不同**：Qoder 指向 {channel} 配置页，我们写「机器人主人允许后即可使用」 |
| `pairingApproved` | 已允许访问，你现在可以与机器人对话。/ Access approved. You can now chat with the bot. | `PushPairingApproved` | **有意不同**：措辞按本平台配对流程撰写（工作线 #8） |
| `pairingRejected` | 访问申请已被拒绝，请联系机器人主人。/ Access denied. Contact the bot owner. | **`PushPairingRejected`（新增，应工作线 #8 请求）** | 已对齐（逐字一致） |
| 过期卡片（Qoder 语义近似 `interactionResolved`） | — | **`PushPairingStale`（新增，应工作线 #8 请求）** | 该配对申请已处理或已过期，请勿重复操作。/ This pairing request has already been handled or has expired. | 新增：用于回调重投/过期卡片锁卡 |
| `94748`–`94749` 配对卡片 | 钉钉私聊/群聊配对申请；允许配对 / 忽略配对 | `PushPairingTitlePerson` / `PushPairingTitleGroup` / `PushPairingAllow` / `PushPairingIgnore` | 已对齐（语义一致，中文逐字相同） |
| `commandDenied`（messages） | 你可以发送普通消息，但没有执行命令的权限… | — | **缺失**：本平台无独立的命令权限拒绝文案（工作线 #7/#8；不属于本次交互对齐范围） |
| `deliveryUnconfirmed`（messages） | 有消息或产物的发送结果尚未确认，请在 Qoder 中检查；不会自动重复发送。 | `PushAttachmentDeliveryFailed`（部分覆盖） | **有意不同**：本平台仅对附件投递失败报错，不覆盖全部产物 |
| `textCopy`（`95315`） | 「以下是从用户的 Qoder 任务投递到当前钉钉聊天的结果…」 | — | **不适用**：这是给结果投递 agent 的提示词，不是用户可见文案，不参与 i18n 对齐 |
| `welcome` / `registrationName` / `registrationDescription` / `anonymousUser` / `inboundBusy` / `turnAttachmentDeliveryFailed` | 欢迎语、机器人命名与匿名标签 | — | **不适用**：注册与欢迎流程文案，不属于本次交互文案对齐范围 |

## 5. 本次变更汇总

**新增 16 个 key（zh/en 同时新增，占位符一致）**
- 交互主集合 13 个：`PushAskMultiHint`、`PushInteractionMention`、`PushInteractionDeadline`（`{{.Time}}`）、`PushInteractionDesktop`、`PushInteractionNotReady`、`PushInteractionSyntax`、`PushInteractionOwner`、`PushInteractionQueued`、`PushInteractionChanged`、`PushTurnTruncated`、`PushSelectionUnavailable`（`{{.Command}}`）、`PushHelpAnswer`、`PushHelpGroupMention`。
- 应其他工作线请求追加 3 个：`PushAskCardCount`（`{{.Count}}`，工作线 #5）、`PushPairingRejected`、`PushPairingStale`（工作线 #8）。

**改动 2 个已有 key**
- `PushAnswerSubmitUnconfirmed`：补齐「审批不会自动重试」子句。
- `PushAnswerSubmitted`：英文 `has been submitted` → `was submitted`（中文不变）。

**未改但已核对一致**：`PushPendingEmpty`、`PushAskCardResolved`、`PushCommandUsage`、`PushTurnFailed`、`PushTurnInterrupted`、`PushQuote*`、`PushCardStatusFinished` 等。

**有意不同（一句话理由）**
- 产品/命令面差异：本平台命令集、`/bind` 语义与 Qoder 不同 → 帮助与会话类文案不套用。
- 交互形态差异：Qoder 的 `/answer token`、逐题进度、「允许一次/拒绝」按钮、附件合并长句在本平台不存在对应形态。
- 回显优先：`PushUnknownCommand`、`PushUnsupportedMsgType` 回显用户输入/类型，比 Qoder 的通用句更利于排查。
- 紧凑状态词：`PushStatusRunning` / `PushStatusIdle` 等沿用既有短标签，不改成 Qoder 的整句说明。
- 回执 vs 按钮：审批类文案（`PushApprovalRejected` 等）是结果回执而非按钮标签。
- `/answer` 不存在：`PushHelpAnswer` 改写为「直接回复选项序号或文字」，避免 /help 宣传一个没有实现的命令（已向 team-lead 报备此偏差）。
