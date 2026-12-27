import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * 会话列表里的工作流行 → 点「正在执行的节点」子行 → 聊天面板打开该节点会话。
 *
 * 发起方在会话列表（侧栏或移动端抽屉），消费方在聊天面板，中间隔着 App 与
 * 壳组件，所以走模块级 ref `nodeRequest.ts`（跟 newRequest.ts 同一套路）。
 */
const LIST = readWebFile('src/components/session/SessionList.vue')
const PANEL = readWebFile('src/components/chat/ChatPanelContent.vue')
const REQUEST = readWebFile('src/components/workflow/nodeRequest.ts')

describe('workflow active nodes in the session list', () => {
  it('renders a child row per running / waiting node and nothing else', () => {
    // 只认 running / waiting_input；已结束与未开始的不列。
    expect(LIST).toContain("n.status === 'running' || n.status === 'waiting_input'")
    // 子行挂在运行行内部（主行之下），不新增排序项。
    expect(LIST).toContain('class="session-wf-nodes"')
    expect(LIST).toContain('v-for="node in activeWorkflowNodes[row.session.id]"')
    expect(LIST).toContain('@click.stop="openWorkflowNodeFromList(row.session, node)"')
  })

  it('clicking a child row selects the run session and requests that node', () => {
    expect(LIST).toMatch(/function openWorkflowNodeFromList\(session, node\)[\s\S]{0,500}requestOpenWorkflowNode\(/)
    expect(LIST).toMatch(/requestOpenWorkflowNode\(\{[\s\S]{0,200}sessionId: session\.id,[\s\S]{0,120}nodeId: node\.nodeId,[\s\S]{0,120}execId: node\.id/)
    expect(LIST).toMatch(/emit\('select', session\.id, session\.backend\)/)
  })

  it('refreshes on the workflow_run_update WS event instead of polling', () => {
    expect(LIST).toMatch(/isActiveRun\(merged\[id\]\.status\)[\s\S]{0,300}getRun\(merged\[id\]\.id\)/)
    // 状态变化由后端经 WS 广播，列表收到后防抖重拉；不再有定时器轮询。
    // 载荷带 session_id：只重拉那一条会话对应的运行，不对全表每条工作流会话各发一次。
    expect(LIST).toMatch(/event === 'workflow_run_update'\) \{[\s\S]{0,500}scheduleWorkflowRefresh\(typeof sessionId === 'string' \? sessionId : undefined\)/)
    expect(LIST).toMatch(/function scheduleWorkflowRefresh\(sessionId\)[\s\S]{0,700}refreshWorkflowRows\(only\)/)
    // 旧的 3 秒轮询函数已删除，也没有 setInterval 定时器。
    expect(LIST).not.toContain('scheduleWorkflowPoll')
    expect(LIST).not.toContain('workflowPollTimer')
    expect(LIST).not.toMatch(/setInterval\(/)
    // 终态运行不沿用上一轮的节点记录（否则子行永远残留）。
    expect(LIST).toMatch(/nodes: isActiveRun\(run\.status\) \? \(prev\?\.nodes \|\| \[\]\) : \[\]/)
  })

  it('catches up after a WS reconnect (the hint event is not replayed)', () => {
    expect(LIST).toMatch(/window\.addEventListener\('clawbench-reconnect', onWorkflowReconnect\)/)
    expect(LIST).toMatch(/function onWorkflowReconnect\(\)[\s\S]{0,120}scheduleWorkflowRefresh\(\)/)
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
