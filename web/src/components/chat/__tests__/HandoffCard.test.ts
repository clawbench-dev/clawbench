import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import HandoffCard from '@/components/chat/HandoffCard.vue'
import { setWorkflowHandoffTargets } from '@/components/workflow/handoffTargets'

/**
 * 交接卡后面的「下一步」来自模块级表（卡片由 CardHost 用 render() 挂载，
 * 拿不到宿主 provide）。测试里灌一份最小运行：这一步 n1（会话 s1）接到 n2（会话 s2）。
 */
function seedNextStep() {
  setWorkflowHandoffTargets({
    id: 'r1',
    workflowId: 'wf',
    workflowName: '测试',
    projectId: 1,
    input: '',
    status: 'running',
    waitReason: '',
    trigger: 'manual',
    sessionId: 'run-sess',
    totalNodes: 2,
    doneNodes: 1,
    skippedNodes: 0,
    currentNode: 'n1',
    round: 0,
    error: '',
    startedAt: '',
    finishedAt: '',
    graph: {
      version: 1,
      nodes: [
        { id: 'n1', type: 'agent', name: '起草', x: 0, y: 0 },
        { id: 'n2', type: 'agent', name: '评审', x: 300, y: 0 },
      ],
      edges: [
        { id: 'e1', from: 'n1', to: 'n2', condition: { type: 'none' } },
      ],
    },
    nodes: [
      { id: 'x1', runId: 'r1', nodeId: 'n1', nodeName: '起草', nodeType: 'agent', agentId: 'ag', model: '', iteration: 0, attempt: 0, execSeq: 0, status: 'succeeded', sessionId: 's1', messageId: 0, inputPrompt: '', output: '', error: '', startedAt: '2026-01-01T00:00:01Z', finishedAt: '' },
      { id: 'x2', runId: 'r1', nodeId: 'n2', nodeName: '评审', nodeType: 'agent', agentId: 'ag', model: '', iteration: 0, attempt: 0, execSeq: 0, status: 'pending', sessionId: 's2', messageId: 0, inputPrompt: '', output: '', error: '', startedAt: '2026-01-01T00:00:02Z', finishedAt: '' },
    ],
  })
}

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      workflow: {
        handoff: {
          title: '交接',
          submit: '提交到下一步',
          openNext: '查看下一步',
          submitted: '已提交',
          sending: '提交中…',
          failed: '提交失败，请重试',
          nextStep: '下一步',
          finalTitle: '最后一步',
          finalEnd: '流程到此结束',
          expired: '已过期',
          cancelled: '已作废',
        },
      },
    },
  },
})

function mountCard(props: Record<string, unknown> = {}) {
  return mount(HandoffCard, {
    props: { handoff: '## 结论\n做完了', routes: ['e1'], ...props },
    global: { plugins: [i18n] },
  })
}

describe('HandoffCard', () => {
  it('renders the handoff content as Markdown', () => {
    const w = mountCard()
    expect(w.find('.handoff-content').html()).toContain('<h2>结论</h2>')
    expect(w.text()).toContain('做完了')
    expect(w.find('[data-action="workflow-handoff-submit"]').exists()).toBe(true)
  })

  it('names the next step by its node name, not by the edge id', () => {
    seedNextStep()
    const w = mountCard({ sessionId: 's1', routes: ['e1'] })
    const links = w.findAll('.handoff-next-link').map((c) => c.text())
    expect(links).toEqual(['评审'])
    expect(w.text()).not.toContain('e1')
    // 「走这几条线」改成「下一步」。
    expect(w.find('.handoff-next-label').text()).toBe('下一步')
    expect(w.text()).not.toContain('走这几条线')
  })

  it('puts the next-step link in the card footer, not in the body', () => {
    seedNextStep()
    const w = mountCard({ sessionId: 's1', routes: ['e1'], onOpenSession: vi.fn() })
    // 下一步在底部条里，正文区只剩交接内容。
    expect(w.find('.handoff-foot .handoff-next-link').exists()).toBe(true)
    expect(w.find('.handoff-body .handoff-next-link').exists()).toBe(false)
    // 提交按钮也在底部条里。
    expect(w.find('.handoff-foot [data-action="workflow-handoff-submit"]').exists()).toBe(true)
  })

  it('submits the single "submit" answer and then shows 已提交', async () => {
    const onAnswer = vi.fn(() => Promise.resolve())
    const w = mountCard({ onAnswer })
    await w.find('[data-action="workflow-handoff-submit"]').trigger('click')
    expect(onAnswer).toHaveBeenCalledWith([{ id: 'submit', selected: ['submit'] }])
    await w.vm.$nextTick()
    expect(w.text()).toContain('已提交')
    expect(w.find('[data-action="workflow-handoff-submit"]').exists()).toBe(false)
  })

  it('shows 已提交 without a button when the card is already settled (auto submit)', () => {
    const w = mountCard({ state: 'settled' })
    expect(w.text()).toContain('已提交')
    expect(w.find('[data-action="workflow-handoff-submit"]').exists()).toBe(false)
  })

  it('treats a 409 as already settled and reports other failures', async () => {
    // 真实的「已结算」409：body 里带 code=settled。
    const conflict = vi.fn(() => Promise.reject(Object.assign(new Error('x'), { status: 409, code: 'settled' })))
    const w1 = mountCard({ onAnswer: conflict })
    await w1.find('[data-action="workflow-handoff-submit"]').trigger('click')
    await w1.vm.$nextTick()
    expect(w1.text()).toContain('已提交')

    const boom = vi.fn(() => Promise.reject(new Error('net')))
    const w2 = mountCard({ onAnswer: boom })
    await w2.find('[data-action="workflow-handoff-submit"]').trigger('click')
    await w2.vm.$nextTick()
    expect(w2.text()).toContain('提交失败')
    // 非 409 的失败可以再点一次重试（按钮不禁用）。
    const again = w2.find('[data-action="workflow-handoff-submit"]')
    expect(again.exists()).toBe(true)
    expect(again.attributes('disabled')).toBeUndefined()
  })

  it('shows the server refusal reason and stays clickable when a 409 carries one', async () => {
    const refused = vi.fn(() => Promise.reject(Object.assign(new Error('409'), { status: 409, code: 'refused', reason: '运行还在跑，等它跑完再提交' })))
    const w = mountCard({ onAnswer: refused })
    await w.find('[data-action="workflow-handoff-submit"]').trigger('click')
    await w.vm.$nextTick()
    expect(w.text()).toContain('运行还在跑，等它跑完再提交')
    // 被拒绝的卡片不能变成「已提交」，用户处理完还能再点。
    expect(w.text()).not.toContain('已提交')
    expect(w.find('[data-action="workflow-handoff-submit"]').exists()).toBe(true)
  })

  it('treats expired / cancelled as closed (no button, state text)', () => {
    const expired = mountCard({ state: 'expired' })
    expect(expired.text()).toContain('已过期')
    expect(expired.find('[data-action="workflow-handoff-submit"]').exists()).toBe(false)
    const cancelled = mountCard({ state: 'cancelled' })
    expect(cancelled.text()).toContain('已作废')
    expect(cancelled.find('[data-action="workflow-handoff-submit"]').exists()).toBe(false)
  })

  it('shows no route chips for a terminal step (no outgoing edges)', () => {
    seedNextStep()
    const w = mountCard({ sessionId: 's2' })
    expect(w.find('.handoff-next-link').exists()).toBe(false)
  })

  it('never submits when read-only', async () => {
    const onAnswer = vi.fn(() => Promise.resolve())
    const w = mountCard({ onAnswer, readOnly: true })
    await w.find('[data-action="workflow-handoff-submit"]').trigger('click')
    expect(onAnswer).not.toHaveBeenCalled()
  })

  it('puts a small jump icon inside each next-step chip and jumps to that step', async () => {
    seedNextStep()
    const onOpenSession = vi.fn()

    // 没接回调 / 下一步还没有会话 id（还没跑过）→ 只显示名字（灰字），不可点。
    expect(mountCard({ sessionId: 's1', routes: ['e1'] }).find('[data-action="workflow-handoff-open-session"]').exists()).toBe(false)

    const w = mountCard({ sessionId: 's1', routes: ['e1'], onOpenSession })
    // 下一步是底部条里的文字链接，不是独立的箭头按钮。
    expect(w.find('.handoff-next-btn').exists()).toBe(false)
    expect(w.find('.handoff-foot [data-action="workflow-handoff-open-session"]').exists()).toBe(true)

    const chip = w.find('.handoff-next-link')
    expect(chip.exists()).toBe(true)
    expect(chip.attributes('data-action')).toBe('workflow-handoff-open-session')
    expect(chip.text()).toBe('评审')
    // 链接里带一颗跳转箭头，说明文字在 aria-label / title（v-tip 取 title）。
    expect(chip.find('.handoff-next-jump').exists()).toBe(true)
    expect(chip.attributes('aria-label')).toBe('查看下一步')
    expect(chip.attributes('title')).toBe('查看下一步')
    // 在底部条的「下一步」那一排里，左边还有「下一步」字样。
    expect(chip.element.parentElement?.classList.contains('handoff-next')).toBe(true)
    expect(w.find('.handoff-foot .handoff-next-label').text()).toBe('下一步')
    await chip.trigger('click')
    expect(onOpenSession).toHaveBeenCalledWith('s2')

    // 已经提交过的卡片上入口仍在。
    const settled = mountCard({ sessionId: 's1', routes: ['e1'], onOpenSession, state: 'settled' })
    expect(settled.find('.handoff-next-link').exists()).toBe(true)
  })

  it('parallel next steps each get their own jump icon and jump to their own session', async () => {
    setWorkflowHandoffTargets({
      id: 'r1', workflowId: 'wf', workflowName: '测试', projectId: 1, input: '', status: 'running',
      waitReason: '', trigger: 'manual', sessionId: 'run-sess', totalNodes: 4, doneNodes: 1, skippedNodes: 0,
      currentNode: 'n1', round: 0, error: '', startedAt: '', finishedAt: '',
      graph: {
        version: 1,
        nodes: [
          { id: 'n1', type: 'agent', name: '选题', x: 0, y: 0 },
          { id: 'n2', type: 'agent', name: '世界观', x: 300, y: 0 },
          { id: 'n3', type: 'agent', name: '人物', x: 300, y: 100 },
          { id: 'n4', type: 'agent', name: '大纲', x: 300, y: 200 },
        ],
        edges: [
          { id: 'e1', from: 'n1', to: 'n2', condition: { type: 'none' } },
          { id: 'e2', from: 'n1', to: 'n3', condition: { type: 'none' } },
          { id: 'e3', from: 'n1', to: 'n4', condition: { type: 'none' } },
        ],
      },
      nodes: [
        { id: 'x1', runId: 'r1', nodeId: 'n1', nodeName: '选题', nodeType: 'agent', agentId: 'ag', model: '', iteration: 0, attempt: 0, execSeq: 0, status: 'succeeded', sessionId: 's1', messageId: 0, inputPrompt: '', output: '', error: '', startedAt: '2026-01-01T00:00:01Z', finishedAt: '' },
        { id: 'x2', runId: 'r1', nodeId: 'n2', nodeName: '世界观', nodeType: 'agent', agentId: 'ag', model: '', iteration: 0, attempt: 0, execSeq: 0, status: 'succeeded', sessionId: 's2', messageId: 0, inputPrompt: '', output: '', error: '', startedAt: '2026-01-01T00:00:02Z', finishedAt: '' },
        { id: 'x3', runId: 'r1', nodeId: 'n3', nodeName: '人物', nodeType: 'agent', agentId: 'ag', model: '', iteration: 0, attempt: 0, execSeq: 0, status: 'succeeded', sessionId: 's3', messageId: 0, inputPrompt: '', output: '', error: '', startedAt: '2026-01-01T00:00:03Z', finishedAt: '' },
        { id: 'x4', runId: 'r1', nodeId: 'n4', nodeName: '大纲', nodeType: 'agent', agentId: 'ag', model: '', iteration: 0, attempt: 0, execSeq: 0, status: 'succeeded', sessionId: 's4', messageId: 0, inputPrompt: '', output: '', error: '', startedAt: '2026-01-01T00:00:04Z', finishedAt: '' },
      ],
    })
    const onOpenSession = vi.fn()
    // 卡里没写 routes：三条无条件出边都会走（并行）。
    const w = mountCard({ sessionId: 's1', routes: [], onOpenSession })
    const chips = w.findAll('.handoff-next-link')
    expect(chips.map((c) => c.text())).toEqual(['世界观', '人物', '大纲'])
    // 三条链接各有自己的跳转箭头，点了各跳各的会话。
    expect(w.findAll('.handoff-next-jump')).toHaveLength(3)
    await chips[1].trigger('click')
    expect(onOpenSession).toHaveBeenCalledWith('s3')
    await chips[2].trigger('click')
    expect(onOpenSession).toHaveBeenCalledWith('s4')
    await chips[0].trigger('click')
    expect(onOpenSession).toHaveBeenCalledWith('s2')
  })

  it('has no jump entry on a terminal step (no next step at all)', () => {
    seedNextStep()
    const onOpenSession = vi.fn()
    // n2 没有出边：没有下一步，就没有标签，也没有跳转图标。
    const w = mountCard({ sessionId: 's2', onOpenSession })
    expect(w.find('.handoff-next-link').exists()).toBe(false)
    expect(w.find('[data-action="workflow-handoff-open-session"]').exists()).toBe(false)
  })

  it('styles the terminal step as the end of the flow (green, 最后一步, 流程到此结束)', () => {
    seedNextStep()
    const w = mountCard({ sessionId: 's2', state: 'settled' })
    expect(w.classes()).toContain('is-final')
    expect(w.find('.handoff-head-title').text()).toBe('最后一步')
    expect(w.find('[data-role="workflow-handoff-final"]').text()).toBe('流程到此结束')
    // 不再写「交接 / 已提交」，跟中间步骤的卡一眼分开。
    expect(w.text()).not.toContain('已提交')
    // 中间步骤的卡不是收尾样式。
    const mid = mountCard({ sessionId: 's1', routes: ['e1'], state: 'settled' })
    expect(mid.classes()).not.toContain('is-final')
    expect(mid.find('.handoff-head-title').text()).toBe('交接')
    expect(mid.find('[data-role="workflow-handoff-final"]').exists()).toBe(false)
  })

  it('does not claim the flow ended when the run detail is unknown (read-only / share page)', () => {
    setWorkflowHandoffTargets(null)
    const w = mountCard({ sessionId: 's2', state: 'settled' })
    expect(w.classes()).not.toContain('is-final')
    expect(w.find('[data-role="workflow-handoff-final"]').exists()).toBe(false)
    expect(w.find('.handoff-head-title').text()).toBe('交接')
    expect(w.text()).toContain('已提交')
  })
})
