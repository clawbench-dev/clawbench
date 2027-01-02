import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * 会话列表里的工作流行 → 点「正在执行的节点」子行 → 聊天面板打开该节点会话。
 *
 * 发起方在会话列表的行组件（侧栏或移动端抽屉共用同一个 SessionRow），消费方在
 * 聊天面板，中间隔着 App 与壳组件，所以走模块级 ref `nodeRequest.ts`（跟
 * newRequest.ts 同一套路）。
 *
 * 运行状态由会话列表接口直接带在行上（session.workflowRun），本项目列表与全局
 * 列表共用 SessionRow 的同一处渲染，不再各自去查运行详情。
 */
const ROW = readWebFile('src/components/session/SessionRow.vue')
const PANEL = readWebFile('src/components/chat/ChatPanelContent.vue')
const REQUEST = readWebFile('src/components/workflow/nodeRequest.ts')
const LIST = readWebFile('src/components/session/SessionList.vue')
const ROW_UTIL = readWebFile('src/utils/workflowRow.ts')

describe('workflow active nodes in the session list', () => {
  it('renders a node chip per running / waiting node and nothing else', () => {
    // 只认 running / paused；已结束与未开始的不列。
    expect(ROW_UTIL).toContain("n.status === 'running' || n.status === 'paused'")
    // 节点胶囊挂在元信息行里（不再有独立的一行子行）。
    expect(ROW).toContain('class="wf-chips"')
    expect(ROW).not.toContain('session-wf-nodes')
    expect(ROW).toContain('v-for="node in wfNodes"')
    expect(ROW).toContain('@click.stop="openWorkflowNode(node)"')
  })

  it('clicking a child row selects the run session and requests that node', () => {
    expect(ROW).toMatch(/function openWorkflowNode\(node\)[\s\S]{0,500}requestOpenWorkflowNode\(/)
    expect(ROW).toMatch(/requestOpenWorkflowNode\(\{[\s\S]{0,200}sessionId: props\.session\.id,[\s\S]{0,120}nodeId: node\.nodeId,[\s\S]{0,120}execId: node\.id/)
    expect(ROW).toMatch(/emit\('select', props\.session\)/)
  })

  it('reads the run state from the row itself instead of fetching each run', () => {
    // 运行状态来自行上的 workflowRun（会话列表接口带的）；列表里没有逐条查询。
    expect(ROW).toContain('props.session?.workflowRun')
    expect(LIST).not.toContain('getRunBySession')
    expect(LIST).not.toContain('refreshWorkflowRows')
    expect(LIST).not.toContain('scheduleWorkflowRefresh')
    expect(LIST).not.toMatch(/setInterval\(/)
  })

  it('the chat panel consumes the request and opens the node view once the run lands', () => {
    expect(REQUEST).toContain('export const openWorkflowNodeRequest = ref<OpenWorkflowNodeRequest | null>(null)')
    expect(REQUEST).toContain('export function requestOpenWorkflowNode(req: OpenWorkflowNodeRequest)')
    expect(PANEL).toMatch(/watch\(\s*openWorkflowNodeRequest,/)
    expect(PANEL).toMatch(/function tryConsumePendingWorkflowNode\(\)[\s\S]{0,500}openWorkflowNode\(\{ nodeId: req\.nodeId, name: req\.name, execId: req\.execId \}\)/)
    // 切会话交给列表的 select 事件，不在聊天面板里再切一次。
    expect(PANEL).not.toContain('identity.switchSession(req.sessionId)')
    // 挂起的请求有上限：超时作废（切会话失败 / 详情一直没到时不留着误触发）。
    expect(PANEL).toContain('PENDING_OPEN_NODE_TTL_MS')
    expect(PANEL).toContain('clearPendingOpenWorkflowNode()')
  })
})
