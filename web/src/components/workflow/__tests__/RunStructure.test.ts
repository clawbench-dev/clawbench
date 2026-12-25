import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import RunStructure from '@/components/workflow/RunStructure.vue'
import { readWebFile } from '@/testUtils/readWebFile'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

function runWith(nodeStatus: string) {
  return {
    id: 'r1',
    workflowId: 'wf',
    workflowName: '测试',
    status: 'failed',
    trigger: 'manual',
    input: '',
    doneNodes: 0,
    totalNodes: 1,
    skippedNodes: 0,
    graph: {
      version: 1,
      nodes: [{ id: 'a', type: 'agent', name: '执行', agentId: 'ag', prompt: 'x' }],
      edges: [],
    },
    nodes: [
      {
        id: 'exec-1',
        nodeId: 'a',
        nodeName: '执行',
        agentId: 'ag',
        status: nodeStatus,
        iteration: 0,
        attempt: 0,
        durationMs: 0,
        output: '',
        error: '',
        sessionId: 's1',
        execSeq: 0,
      },
    ],
  }
}

function mountStructure(nodeStatus: string) {
  return mount(RunStructure, {
    props: { run: runWith(nodeStatus) },
  })
}

describe('RunStructure retry hint', () => {
  // 重跑的说明收进了按钮旁的问号里（气泡），不再在底部摊一行小字。
  it('carries the retry explanation in a question mark next to the button', () => {
    const wrapper = mountStructure('failed')
    const retry = wrapper.find('[data-action="workflow-retry-node"]')
    expect(retry.exists()).toBe(true)

    const help = wrapper.find('.wf-structure-retry .field-help')
    expect(help.exists()).toBe(true)
    expect(help.attributes('data-tip')).toBe('workflow.run.retryHint')
    // 旧的原生 title 与底部整行说明都删掉了
    expect(retry.attributes('title')).toBeUndefined()
    expect(wrapper.find('.wf-structure-hint').exists()).toBe(false)
    expect(wrapper.findAll('p').map((p) => p.text())).not.toContain('workflow.run.retryHint')
  })

  // 不能重跑的行（还在排队 / 正在跑）不出现按钮，也就没有问号。
  it('shows neither the button nor the question mark on a row that cannot retry', () => {
    const wrapper = mountStructure('pending')
    expect(wrapper.find('[data-action="workflow-retry-node"]').exists()).toBe(false)
    expect(wrapper.find('.wf-structure-retry .field-help').exists()).toBe(false)
  })
})

describe('RunStructure progress', () => {
  // 进度 / 分解 / 状态 / 操作统一收在面板顶部的吸顶状态条里，结构视图不再重复一份。
  it('renders no status head, progress count or breakdown of its own', () => {
    const wrapper = mountStructure('running')
    expect(wrapper.find('.wf-structure-head').exists()).toBe(false)
    expect(wrapper.find('.wf-progress-text').exists()).toBe(false)
    expect(wrapper.find('.wf-structure-progress').exists()).toBe(false)
    expect(wrapper.find('.wf-structure-breakdown').exists()).toBe(false)
    expect(wrapper.find('[data-action="workflow-run-cancel"]').exists()).toBe(false)
    expect(wrapper.find('[data-action="workflow-run-resume"]').exists()).toBe(false)
  })
})

describe('RunStructure row layout', () => {
  // 操作按钮只占标题行右侧，正文（输出 / 错误）是另一块 sibling，占满卡片宽度；
  // 否则右侧按钮列会把正文整列挤窄，右边空出一大片。
  function runWithOutput(status: string) {
    const run = runWith(status)
    run.nodes[0].output = '一段很长的节点输出文本'
    return run
  }

  it('keeps the actions in the head row and the output outside it', () => {
    const wrapper = mount(RunStructure, {
      props: { run: runWithOutput('succeeded') },
      })
    const row = wrapper.find('.wf-structure-row')
    const head = row.find('.wf-structure-row-head')
    const main = row.find('.wf-structure-row-main')

    expect(head.exists()).toBe(true)
    expect(head.find('.wf-structure-row-actions').exists()).toBe(true)
    expect(head.find('[data-action="workflow-open-node"]').exists()).toBe(true)
    // 按钮与正文不在同一个横向 flex 行里：head 在前、main 在后，都是 row 的直接子块
    expect(head.element.nextElementSibling).toBe(main.element)
    expect(main.find('.wf-structure-row-actions').exists()).toBe(false)
    expect(main.find('.wf-structure-row-output').text()).toContain('一段很长的节点输出文本')
    // 行的方向是纵向堆叠，正文才能拿满宽度
    const rowRule = readWebFile('src/components/workflow/RunStructure.vue')
      .match(/\.wf-structure-row \{[\s\S]*?\}/)?.[0] ?? ''
    expect(rowRule).toContain('flex-direction: column')
  })

  // 卡片之间要留出呼吸感，卡片内的「进入会话 / 重跑」按钮要抬到
  // 28dp 高、12dp 字，不再是被挤扁的小碎块。
  it('gives the cards breathing room and the inline buttons a 28dp touch height', () => {
    const sfc = readWebFile('src/components/workflow/RunStructure.vue')
    const gapRule = sfc.match(/\.wf-timeline-gap \{[\s\S]*?\}/)?.[0] ?? ''
    const smallBtnRule = sfc.match(/\.wf-structure-btn-small \{[\s\S]*?\}/)?.[0] ?? ''

    // 过渡链路那一行上下留白（不是贴在卡片边上），左边让出轴那一列
    expect(gapRule).toContain('padding: var(--space-5) 0 var(--space-5) calc(14 * var(--dp) + var(--space-3))')
    expect(sfc).toMatch(/\.wf-timeline-gap-axis \{[\s\S]*?position: absolute;[\s\S]*?top: 0;[\s\S]*?bottom: 0;/)
    expect(smallBtnRule).toContain('min-height: calc(28 * var(--dp))')
    expect(smallBtnRule).toContain('font-size: var(--font-size-sm)')
    expect(smallBtnRule).toContain('padding: 0 var(--space-5)')
  })
})

describe('RunStructure output rendering', () => {
  function runWithOutput(text: string) {
    const run = runWith('succeeded')
    run.nodes[0].output = text
    return run
  }

  function mountOutput(text: string) {
    return mount(RunStructure, {
      props: { run: runWithOutput(text) },
      })
  }

  // 节点产出按 Markdown 渲染，不是整段纯文本：列表、粗体、代码块都要成形。
  it('renders the step output as markdown, not as escaped plain text', () => {
    const wrapper = mountOutput('- 第一条\n- **第二条**\n\n```js\nconsole.log(1)\n```')
    const md = wrapper.find('.wf-structure-row-output .wf-output-md')
    expect(md.exists()).toBe(true)
    expect(md.classes()).toContain('markdown-body')
    expect(md.find('ul').exists()).toBe(true)
    expect(md.find('li').exists()).toBe(true)
    expect(md.find('strong').text()).toBe('第二条')
    expect(md.find('pre code').exists()).toBe(true)
    // 原文里的 markdown 标记不应原样露出来
    expect(md.text()).not.toContain('**第二条**')
  })

  // 短产出直接全显示，不给展开/收起按钮。
  it('shows a short output in full with no expand toggle', () => {
    const wrapper = mountOutput('一小段结果')
    expect(wrapper.find('.wf-output-toggle').exists()).toBe(false)
    expect(wrapper.find('.wf-output-box').classes()).not.toContain('is-collapsed')
  })

  // 长产出默认折叠，点「展开」看全文、再点「收起」折回去。
  it('collapses a long output by default and toggles it open and closed', async () => {
    const long = Array.from({ length: 12 }, (_, i) => `- 第 ${i + 1} 行输出内容`).join('\n')
    const wrapper = mountOutput(long)
    const box = () => wrapper.find('.wf-output-box')
    expect(box().classes()).toContain('is-collapsed')
    const toggle = () => wrapper.find('[data-action="workflow-toggle-output"]')
    expect(toggle().exists()).toBe(true)
    expect(toggle().text()).toBe('workflow.run.expandOutput')

    await toggle().trigger('click')
    expect(box().classes()).not.toContain('is-collapsed')
    expect(toggle().text()).toBe('workflow.run.collapseOutput')
    // 展开/收起不触发「进入节点会话」
    expect(wrapper.emitted('open-node')).toBeUndefined()

    await toggle().trigger('click')
    expect(box().classes()).toContain('is-collapsed')
    expect(toggle().text()).toBe('workflow.run.expandOutput')
  })

  // 点卡片本身 = 展开/收起产出，不再直接跳进节点会话；只有「进入会话」按钮才发 open-node。
  it('toggles the output on card click instead of opening the node chat', async () => {
    const long = Array.from({ length: 12 }, (_, i) => `- 第 ${i + 1} 行输出内容`).join('\n')
    const wrapper = mountOutput(long)
    const box = () => wrapper.find('.wf-output-box')
    expect(box().classes()).toContain('is-collapsed')

    await wrapper.find('.wf-structure-row').trigger('click')
    expect(box().classes()).not.toContain('is-collapsed')
    expect(wrapper.emitted('open-node')).toBeUndefined()

    await wrapper.find('.wf-structure-row').trigger('click')
    expect(box().classes()).toContain('is-collapsed')
    expect(wrapper.emitted('open-node')).toBeUndefined()

    await wrapper.find('[data-action="workflow-open-node"]').trigger('click')
    expect(wrapper.emitted('open-node')).toEqual([[{ nodeId: 'a', name: '执行', execId: 'exec-1' }]])
  })

  // 折叠态用行尾省略号（line-clamp），不再铺渐变色遮罩。
  it('clamps the collapsed output with an ellipsis instead of a gradient mask', () => {
    const sfc = readWebFile('src/components/workflow/RunStructure.vue')
    expect(sfc).toContain('-webkit-line-clamp: 4')
    expect(sfc).not.toContain('linear-gradient')
    expect(sfc).not.toContain('.wf-output-box.is-collapsed::after')
  })

  // 折叠只靠 line-clamp，不再给外面套 max-height —— 那会把第 5 行原地切一半，
  // 看起来像「被截了一半的行」而不是省略号。
  it('does not hard-clip the collapsed box with a fixed max-height', () => {
    const sfc = readWebFile('src/components/workflow/RunStructure.vue')
    expect(sfc).toMatch(/\.wf-output-box\.is-collapsed \.wf-output-md \{[\s\S]*?-webkit-line-clamp: 4[\s\S]*?\}/)
    expect(sfc).toContain('max-height: none')
    expect(sfc).not.toMatch(/\.wf-output-box\.is-collapsed \{/)
  })
})

describe('RunStructure lists every execution in time order', () => {
  // 环路里同一个节点跑几遍就列几行，顺序就是当时发生的顺序（服务端已按
  // started_at 排好序，前端不重排、不按节点合并）。
  function loopRun() {
    const run = runWith('succeeded')
    run.nodes = [
      { id: 'e1', nodeId: 'a', nodeName: '甲', agentId: 'ag', status: 'succeeded', iteration: 0, attempt: 0, execSeq: 0, output: 'a 第一次', error: '', sessionId: 's-a1', startedAt: '2026-01-01T00:00:00Z', finishedAt: '2026-01-01T00:00:01Z' },
      { id: 'e2', nodeId: 'b', nodeName: '乙', agentId: 'ag', status: 'succeeded', iteration: 0, attempt: 0, execSeq: 0, output: 'b 第一次', error: '', sessionId: 's-b1', startedAt: '2026-01-01T00:00:02Z', finishedAt: '2026-01-01T00:00:03Z' },
      { id: 'e3', nodeId: 'a', nodeName: '甲', agentId: 'ag', status: 'succeeded', iteration: 1, attempt: 0, execSeq: 0, output: 'a 第二次', error: '', sessionId: 's-a2', startedAt: '2026-01-01T00:00:04Z', finishedAt: '2026-01-01T00:00:05Z' },
    ] as unknown as typeof run.nodes
    return run
  }

  it('renders one row per execution instead of one row per node', () => {
    const wrapper = mount(RunStructure, {
      props: { run: loopRun() },
      })
    const rows = wrapper.findAll('.wf-structure-row')
    expect(rows.length).toBe(3)
    expect(rows.map((r) => r.attributes('data-node-id'))).toEqual(['a', 'b', 'a'])
    expect(rows.map((r) => r.attributes('data-exec-id'))).toEqual(['e1', 'e2', 'e3'])
    expect(rows[0].text()).toContain('a 第一次')
    expect(rows[2].text()).toContain('a 第二次')
    // 跑过不止一次的节点，行上带轮次，看得清是第几次。
    expect(rows[2].find('.wf-structure-round').exists()).toBe(true)
    expect(rows[1].find('.wf-structure-round').exists()).toBe(false)
  })

  it('passes the execution id when entering that execution’s session', async () => {
    const wrapper = mount(RunStructure, {
      props: { run: loopRun() },
      })
    await wrapper.findAll('[data-action="workflow-open-node"]')[2].trigger('click')
    expect(wrapper.emitted('open-node')).toEqual([[{ nodeId: 'a', name: '甲', execId: 'e3' }]])
  })

  it('does not list a node that has not run yet', () => {
    const run = loopRun()
    run.graph = {
      version: 1,
      nodes: [
        { id: 'a', type: 'agent', name: '甲', agentId: 'ag', prompt: 'x' },
        { id: 'z', type: 'agent', name: '丙', agentId: 'ag', prompt: 'x' },
      ],
      edges: [],
    } as unknown as typeof run.graph
    const wrapper = mount(RunStructure, {
      props: { run },
      })
    const rows = wrapper.findAll('.wf-structure-row')
    expect(rows.length).toBe(3)
    expect(rows.map((r) => r.attributes('data-node-id'))).toEqual(['a', 'b', 'a'])
  })

  // 左侧一条节点时间轴：每一步一个圆点，圆点之间由竖线连起来；相邻两步之间
  // 那条链路上标出这次是怎么走过来的（通过 / 打回 / 循环 / 重跑）。
  it('draws a node timeline on the left with the link between steps', () => {
    const run = loopRun()
    run.graph = {
      version: 1,
      nodes: [
        { id: 'a', type: 'agent', name: '甲', agentId: 'ag', prompt: 'x' },
        { id: 'b', type: 'agent', name: '乙', agentId: 'ag', prompt: 'x' },
      ],
      edges: [
        { id: 'e1', from: 'a', to: 'b', condition: { type: 'none' }, when: 'success' },
        { id: 'e2', from: 'b', to: 'a', condition: { type: 'none' }, when: 'success', label: '不通过' },
      ],
    } as unknown as typeof run.graph
    const wrapper = mount(RunStructure, {
      props: { run },
      })
    const items = wrapper.findAll('.wf-timeline-item')
    expect(items.length).toBe(3)
    // 每一步左边都有圆点；圆点对着卡片垂直中央，所以上下各有一段轴（空的那段不画线）。
    for (const it of items) {
      expect(it.find('.wf-timeline-dot').exists()).toBe(true)
      expect(it.find('.wf-timeline-axis .wf-timeline-line').exists()).toBe(true)
    }
    // 第一步没有来路（上半段是空的），最后一步没有去路（下半段是空的）。
    const firstLines = items[0].findAll('.wf-timeline-axis .wf-timeline-line')
    expect(firstLines[0].classes()).toContain('is-empty')
    const lastLines = items[2].findAll('.wf-timeline-axis .wf-timeline-line')
    expect(lastLines[lastLines.length - 1].classes()).toContain('is-empty')
    // 两张卡片之间那条链路：左边轴上有贯穿的竖线 + 一颗「流转节点」小圆环，跟标签同色。
    expect(items[0].find('.wf-timeline-gap').exists()).toBe(false)
    expect(items[1].find('.wf-timeline-gap-line').exists()).toBe(true)
    expect(items[1].find('.wf-timeline-gap-dot').exists()).toBe(true)
    expect(items[1].find('.wf-timeline-gap-dot').attributes('data-tone')).toBe('ok')
    expect(items[2].find('.wf-timeline-gap-line').exists()).toBe(true)
    expect(items[2].find('.wf-timeline-gap-dot').attributes('data-tone')).toBe('warning')
    // 链路标签：a→b 成功；b→a 是回边、带边上的名字。
    const links = wrapper.findAll('.wf-timeline-link')
    expect(links.length).toBe(2)
    expect(links[0].attributes('data-tone')).toBe('ok')
    expect(links[1].attributes('data-tone')).toBe('warning')
    expect(links[1].attributes('data-kind')).toBe('loop')
    expect(links[1].text()).toContain('不通过')
  })
})
