/**
 * 工作流「需确认」步骤在运行会话里落成 `WorkflowConfirm` 工具卡。
 *
 * 卡片状态完全由卡的 input/output 决定，不在本地另记：
 *  - input: `{ runId, nodeId, title, preview, rejectTargets? }`
 *  - output: 空 = 等你处理；`{"action":"approve|reject|abort","comment":"…","rejectTo":"…"}` = 已处理
 *
 * `rejectTargets` 是这个节点的上游专家步骤：打回目标由用户点打回时当场选
 * （流程配置里已经没有「打回目标」「最多返工次数」）。
 *
 * 为什么以 output 为准：页面刷新 / 切走切回都会从 DB 重放一遍，只有卡本身
 * 是持久的事实，本地状态会丢、也会和另一次重渲染打架。
 */
export type ConfirmAction = 'approve' | 'reject' | 'abort'

export interface ConfirmTarget {
  id: string
  name: string
}

export interface ConfirmCardInput {
  runId: string
  nodeId: string
  title: string
  preview: string
  /** 打回可选的步骤（这个节点的上游专家节点）；没开打回时为空。 */
  rejectTargets: ConfirmTarget[]
}

export interface ConfirmCardState {
  input: ConfirmCardInput
  action: ConfirmAction | null
  comment: string
}

/** 工具名（大小写不敏感比较用）。 */
export const WORKFLOW_CONFIRM_TOOL = 'WorkflowConfirm'

export function isWorkflowConfirmTool(name: string | undefined | null): boolean {
  return (name || '').toLowerCase() === WORKFLOW_CONFIRM_TOOL.toLowerCase()
}

function asRecord(v: unknown): Record<string, unknown> | null {
  if (!v || typeof v !== 'object') return null
  if (Array.isArray(v)) return null
  return v as Record<string, unknown>
}

/** 落库的 output 是 JSON 字符串；live 块可能是已经解好的对象。两种都认。 */
function parseOutputObject(output: unknown): Record<string, unknown> | null {
  if (typeof output === 'string') {
    const s = output.trim()
    if (!s.startsWith('{')) return null
    try {
      return asRecord(JSON.parse(s))
    } catch {
      return null
    }
  }
  return asRecord(output)
}

/** 解析工具卡的 output。空串 / null / 无法解析 = 还在等你处理。 */
export function parseConfirmOutput(output: unknown): { action: ConfirmAction; comment: string } | null {
  const obj = parseOutputObject(output)
  if (!obj) return null
  const action = String(obj.action || '')
  if (action !== 'approve' && action !== 'reject' && action !== 'abort') return null
  return { action, comment: String(obj.comment || '') }
}

/** 读 input 里的打回候选，丢掉形状不对的项（老卡没有这个键 → 空数组）。 */
function readTargets(v: unknown): ConfirmTarget[] {
  if (!Array.isArray(v)) return []
  const out: ConfirmTarget[] = []
  for (const raw of v) {
    const o = asRecord(raw)
    if (!o) continue
    const id = String(o.id || '')
    if (!id) continue
    out.push({ id, name: String(o.name || id) })
  }
  return out
}

/**
 * 把工具卡的 input + output 归一成卡片要渲染的状态。
 *
 * input 缺 runId/nodeId 时返回 null：那种卡不可能被处理，渲染成可点的按钮只会
 * 让用户点出一串失败请求。
 */
export function readConfirmCard(input: unknown, output: unknown): ConfirmCardState | null {
  const obj = asRecord(input)
  if (!obj) return null
  const runId = String(obj.runId || '')
  const nodeId = String(obj.nodeId || '')
  if (!runId || !nodeId) return null
  const state: ConfirmCardState = {
    input: {
      runId,
      nodeId,
      title: String(obj.title || ''),
      preview: String(obj.preview || ''),
      rejectTargets: readTargets(obj.rejectTargets),
    },
    action: null,
    comment: '',
  }
  const done = parseConfirmOutput(output)
  if (done) {
    state.action = done.action
    state.comment = done.comment
  }
  return state
}

export function isConfirmHandled(state: ConfirmCardState | null): boolean {
  return !!state && state.action !== null
}

/** 打回必须给出意见，并且选好打回目标；通过 / 终止不需要。 */
export function canSubmitConfirm(action: ConfirmAction, comment: string, targetId = ''): boolean {
  if (action === 'reject') return comment.trim().length > 0 && targetId.trim().length > 0
  return true
}

/** 处理完的动作对应哪条状态文案的 key 后缀（`workflow.confirm.done*`）。 */
export function confirmActionLabelKey(action: ConfirmAction): string {
  switch (action) {
    case 'approve':
      return 'workflow.confirm.doneApprove'
    case 'reject':
      return 'workflow.confirm.doneReject'
    default:
      return 'workflow.confirm.doneAbort'
  }
}
