# 委派模式

`internal/plugin/delegate` 管理按项目保存的分组及会话快照。主会话为普通 `chat`，成员首次派活时创建隐藏 `delegate_member` 会话，`group_id` 指向主会话，历史独立保存。同一成员后续任务复用该会话。修改或删除分组不改变已有快照。

## 执行与回送

- 内置 MCP 进程凭 `MCPSessionID` 和项目 cookie 判断是否为主会话，只有主会话注册 `delegate_task/status/stop/approve`。分组的主智能体必须支持按会话的内置 MCP。
- 一次派活为一个批次，任务在整数项目归属下校验。每个成员串行，同一项目路径的执行任务串行，每个主会话最多四个只读任务并行。成员用 `RunTurn` 执行，主会话无需等待 RPC。
- 状态为 queued、running、done、failed、cancelled、needs_input。批次全部终结后经 `EnqueueAndMaybeStart` 回送一次 `source=delegate` 消息。固定队列 ID、批次状态 CAS 与历史正文批次标识用于恢复查重。重启时遗留 queued/running 标为 failed。
- 主会话归档或删除由调度循环发现并取消成员任务，停止主会话的一轮不停止成员。归档、删除主会话时一并关闭成员的智能体连接，永久删除主会话级联成员私有时间线。主会话移动到别的项目时成员会话一起移动，有未结束的任务时拒绝移动，还没接过任务的成员也要能在目标项目使用。成员使用的智能体被删除并由别的智能体接管时，会话快照同时改用接管者（没接过任务的成员也一样），原来选的模型和推理强度不再使用。主会话归档期间不回送结果，恢复后补送。成员私有会话不进入检索索引。成员自己的回合结束不产生通知。只读成员尽量选用只读模式（内置专家为 `read`），拒绝 ACP edit/delete/move，工作区 Git 指纹变化且无执行任务重叠时记录警告。只读约束并非操作系统沙箱。

## 审批与接口

主智能体审批启用时，成员权限请求进入内存待审批表，平台把审批编号、工具和内容入队给主会话。主智能体可批准、拒绝或 `ask_user`。批准和拒绝只对这一次请求有效，优先选智能体给出的一次性选项。智能体没有给一次性选项时，批准转为用户审批，拒绝则取消该请求。超时十分钟转用户审批。请求取消或任务停止、结束时清除待审批。成员触发的审批卡、内置 MCP 确认卡和凭证卡都显示在主会话。

`/api/delegate/groups` 提供分组 CRUD，`POST /api/delegate/sessions` 创建快照（受项目会话数上限约束，不接受停用的智能体），两者只供用户界面使用，MCP 回调返回 403。`GET /api/delegate/sessions/{sessionId}` 返回成员状态、全部未结束任务和最近 50 项任务，普通会话返回 `delegate:false`。`POST /api/delegate/tasks/{taskId}/stop` 停止任务。`context`、`tasks`、`approvals/{id}` 仅供 MCP 回调；完整结果由 MCP 以 `taskId` 查询参数读取。
