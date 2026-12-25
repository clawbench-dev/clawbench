/**
 * 工作流运行会话的「发言人」解析：节点会话 id → 节点名 + 智能体。
 *
 * 为什么不能靠消息本身：运行会话里所有消息都存在同一条会话里，`msg.agentId`
 * 装的是**节点会话 id**（规格 7.5「SpeakerID 传节点会话 id」）。节点会话是
 * 隐藏的 `workflow_node` 会话，不在群成员名单里，所以群聊那套 resolveSpeaker
 * 查不到它——前端不能从节点 id 反查，只能按 run 的节点记录建映射。
 *
 * 缓存策略：按会话 id 缓存，`WorkflowRunPanel` 经 setWorkflowSpeakerRuns()
 * 把轮询拿到的 run 详情灌进来（它已经每 3 秒拉一次，不需要第二次请求）。
 * 没有 run 详情时退回一次 `getRunBySession`，失败就返回 null（气泡不带
 * 名字也不编一个）。
 */
import { reactive } from 'vue'
import { appLog } from '@/utils/appLog'
import { getRunBySession, getRun, type WorkflowRun } from '@/components/workflow/api'

const TAG = 'WorkflowSpeaker'

export interface WorkflowSpeakerIdentity {
  name: string
  backend: string
  avatar: string
  agentName: string
  agentId: string
}

interface SpeakerEntry {
  name: string
  agentId: string
}

/** 运行会话 id → (节点会话 id → 节点名 + 智能体)。reactive 让后灌的数据即时生效。 */
const maps = reactive(new Map<string, Map<string, SpeakerEntry>>())
/** 已经发起过兜底请求的会话，失败时不反复打。 */
const fetched = new Set<string>()

function buildMap(run: WorkflowRun): Map<string, SpeakerEntry> | null {
  const nodes = run.nodes
  if (!nodes || nodes.length === 0) return null
  const m = new Map<string, SpeakerEntry>()
  for (const n of nodes) {
    if (!n.sessionId) continue
    // 同一节点多轮执行，后来的节点会话覆盖前面的——消息里的 speaker 就是它。
    m.set(n.sessionId, { name: n.nodeName || n.nodeId, agentId: n.agentId || '' })
  }
  return m
}

/** runId 已拉过详情但节点记录为空时，不再反复拉（历史运行可能没有节点行）。 */
const fetchedRunIds = new Set<string>()

function applyRun(run: WorkflowRun): void {
  if (!run.sessionId) return
  const m = buildMap(run)
  if (m) maps.set(run.sessionId, m)
}

/** 把 run 详情的节点记录灌进缓存（WorkflowRunPanel 每次轮询后调用）。 */
export function setWorkflowSpeakerRuns(runSessionId: string, run: WorkflowRun): void {
  if (!runSessionId) return
  applyRun(run)
}

/**
 * 只拿到 run id（来自 `GET /api/workflow-runs?sessionId=` 的列表，里面没有节点记录）
 * 时补拉一次详情。聊天面板里没有轮询器，消息却先于任何详情到达，这条兜底是
 * speaker 能显示名字的唯一来源。失败/空节点只记一次，不重复打。
 */
function ensureRunLoaded(runId: string): void {
  if (!runId || fetchedRunIds.has(runId)) return
  fetchedRunIds.add(runId)
  void getRun(runId)
    .then(applyRun)
    .catch((err) => appLog.w(TAG, 'load run detail failed', err))
}

/**
 * 为运行会话建解析函数。`identityForAgent` 把智能体 id 变成头像/名称
 * （App.vue 拿 useAgents 的结果传进来，缓存层不依赖 composable）。
 */
export function createWorkflowSpeakerResolver(
  runSessionId: string,
  identityForAgent: (agentId: string) => { backend: string; avatar: string; name: string },
): (speakerId: string) => WorkflowSpeakerIdentity | null {
  if (!fetched.has(runSessionId) && !maps.has(runSessionId)) {
    fetched.add(runSessionId)
    void getRunBySession(runSessionId)
      .then((run) => {
        if (!run) return
        applyRun(run)
        // 列表只给摘要，节点记录要详情才有。
        ensureRunLoaded(run.id)
      })
      .catch((err) => appLog.w(TAG, 'load run for speakers failed', err))
  }

  return (speakerId: string) => {
    if (!speakerId) return null
    const entry = maps.get(runSessionId)?.get(speakerId)
    if (!entry) return null
    // 节点没有智能体（老数据 / 没配专家）：用节点名当发言人，不留空头像。
    if (!entry.agentId) {
      return { name: entry.name, backend: '', avatar: '', agentName: entry.name, agentId: '' }
    }
    const a = identityForAgent(entry.agentId)
    return { name: entry.name, backend: a.backend, avatar: a.avatar, agentName: a.name, agentId: entry.agentId }
  }
}

export function __resetWorkflowSpeakers(): void {
  maps.clear()
  fetched.clear()
  fetchedRunIds.clear()
}
