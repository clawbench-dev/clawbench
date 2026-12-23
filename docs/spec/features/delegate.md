# 委派模式

`internal/plugin/delegate` 管理按项目保存的分组及会话快照。主会话为普通 `chat`，成员首次派活时创建隐藏 `delegate_member` 会话，`group_id` 指向主会话，历史独立保存。同一成员后续任务复用该会话。修改或删除分组不改变已有快照。

## 执行与回送

- 内置 MCP 进程凭 `MCPSessionID` 和项目 cookie 判断是否为主会话，只有主会话注册 `delegate_task/status/stop/approve`。分组的主智能体必须支持按会话的内置 MCP。
- 一次派活为一个批次，任务在整数项目归属下校验。每个成员串行，同一项目路径的执行任务串行，每个主会话最多四个只读任务并行。成员用 `RunTurn` 执行，主会话无需等待 RPC。
- 状态为 queued、running、done、failed、cancelled、needs_input。批次全部终结后经 `EnqueueAndMaybeStart` 回送一次 `source=delegate` 消息。固定队列 ID、批次状态 CAS 与历史正文批次标识用于恢复查重。重启时遗留 queued/running 标为 failed。
- 主会话归档或删除由调度循环发现并取消成员任务，停止主会话的一轮不停止成员。归档、删除主会话时一并关闭成员的智能体连接，永久删除主会话级联成员私有时间线。主会话移动到别的项目时成员会话一起移动，有成员在运行时拒绝移动。成员使用的智能体被删除并由别的智能体接管后，成员改用接管者，原来选的模型和推理强度不再使用。成员自己的回合结束不产生通知。只读成员尽量选用只读模式，拒绝 ACP edit/delete/move，工作区 Git 指纹变化且无执行任务重叠时记录警告。只读约束并非操作系统沙箱。

## 审批与接口

主智能体审批启用时，成员权限请求进入内存待审批表，平台把审批编号、工具和内容入队给主会话。主智能体可批准、拒绝或 `ask_user`。批准和拒绝只对这一次请求有效，优先选智能体给出的一次性选项。超时十分钟转用户审批，ACP 卡片映射到主会话。请求取消清除待审批。

`/api/delegate/groups` 提供分组 CRUD，`POST /api/delegate/sessions` 创建快照，`GET /api/delegate/sessions/{sessionId}` 返回成员状态和最近 50 项任务，普通会话返回 `delegate:false`。`POST /api/delegate/tasks/{taskId}/stop` 停止任务。`context`、`tasks`、`approvals/{id}` 仅供 MCP 回调；完整结果由 MCP 以 `taskId` 查询参数读取。
