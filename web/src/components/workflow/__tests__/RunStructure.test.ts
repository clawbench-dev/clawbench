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

describe('RunStructure progress', () => {
  // 进度 / 分解 / 状态只在面板顶部的吸顶状态条里，结构视图不再重复一份；
  // 命令（暂停/继续/取消）在底部命令栏上，也不在这里。
  it('renders no status head, progress count or breakdown of its own', () => {
    const wrapper = mountStructure('running')
    expect(wrapper.find('.wf-structure-head').exists()).toBe(false)
    expect(wrapper.find('.wf-progress-text').exists()).toBe(false)
    expect(wrapper.find('.wf-structure-progress').exists()).toBe(false)
    expect(wrapper.find('.wf-structure-breakdown').exists()).toBe(false)
    expect(wrapper.find('[data-action="workflow-run-cancel"]').exists()).toBe(false)
    expect(wrapper.find('[data-action="workflow-run-resume"]').exists()).toBe(false)
  })

  // 查看快照看的是内容，放在时间轴顶部一行工具行（不占底部命令栏）。
  it('puts the "view snapshot" entry in a tool row above the timeline', () => {
    const wrapper = mountStructure('running')
    const btn = wrapper.find('[data-action="workflow-view-snapshot"]')
    expect(btn.exists()).toBe(true)
    expect(btn.text()).toContain('workflow.run.viewSnapshot')
    expect(wrapper.find('.wf-structure-tools').exists()).toBe(true)
    expect(wrapper.find('.wf-structure-tools .wf-structure-tool-btn').exists()).toBe(true)
    // 工具行在时间轴列表前面
    const tools = wrapper.find('.wf-structure-tools').element
    const list = wrapper.find('.wf-structure-list').element
    expect(tools.compareDocumentPosition(list) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('emits open-snapshot with the run and workflow ids', async () => {
    const wrapper = mountStructure('running')
    await wrapper.find('[data-action="workflow-view-snapshot"]').trigger('click')
    expect(wrapper.emitted('open-snapshot')).toEqual([[{ runId: 'r1', workflowId: 'wf' }]])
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

  // 卡片之间要留出呼吸感，右上角「进入会话」是圆形图标按钮（28dp、带边框和底色），
  // 文字只在悬停提示（v-tip）与 aria-label 里。
  it('gives the cards breathing room and the open-node button is a round 28dp icon button', () => {
    const sfc = readWebFile('src/components/workflow/RunStructure.vue')
    const gapRule = sfc.match(/\.wf-timeline-gap \{[\s\S]*?\}/)?.[0] ?? ''
    const openBtnRule = sfc.match(/\.wf-open-node-btn \{[\s\S]*?\}/)?.[0] ?? ''

    // 过渡链路那一行上下留白（不是贴在卡片边上），左边让出轴那一列
    expect(gapRule).toContain('padding: var(--space-5) 0 var(--space-5) calc(14 * var(--dp) + var(--space-3))')
    expect(sfc).toMatch(/\.wf-timeline-gap-axis \{[\s\S]*?position: absolute;[\s\S]*?top: 0;[\s\S]*?bottom: 0;/)
    expect(openBtnRule).toContain('width: calc(28 * var(--dp))')
    expect(openBtnRule).toContain('height: calc(28 * var(--dp))')
    // 圆形按钮：正圆、带边框、有底色
    expect(openBtnRule).toContain('border-radius: 50%')
    expect(openBtnRule).toContain('border: 1px solid var(--border-color)')
    expect(openBtnRule).toContain('background: var(--bg-primary)')
    // 文字按钮那套样式已删干净
    expect(sfc).not.toContain('.wf-structure-btn-small')
    expect(sfc).not.toContain('.wf-structure-btn {')
  })

  it('renders the open-node button as an icon only, with the label in v-tip and aria-label', () => {
    const wrapper = mountStructure('succeeded')
    const btn = wrapper.find('[data-action="workflow-open-node"]')
    expect(btn.exists()).toBe(true)
    // 按钮里只有图标，没有可见文字
    expect(btn.text()).toBe('')
    expect(btn.find('svg').exists()).toBe(true)
    expect(btn.attributes('aria-label')).toBe('workflow.run.openNode')
    expect(btn.attributes('title')).toBe('workflow.run.openNode')
    // 图标是「跳转」那个箭头（与交接卡下一步标签里的图标同款），不再是聊天气泡。
    expect(btn.find('svg').classes().join(' ')).toContain('lucide-arrow-up-right')
    expect(btn.find('svg').classes().join(' ')).not.toContain('message-square')
  })
})

describe('RunStructure auto-scroll', () => {
  // 运行中跟着往下滚：复用共享的 useStickToBottom（转写页、直播聊天同一套），
  // 滚动容器就是根节点，scroll 事件接上它；只有读者停在底部时才跟。
  it('follows the newest step with the shared stick-to-bottom composable', () => {
    const sfc = readWebFile('src/components/workflow/RunStructure.vue')
    expect(sfc).toContain("import { useStickToBottom } from '@/composables/useStickToBottom'")
    expect(sfc).toMatch(/<div ref="rootRef" class="wf-structure" @scroll\.passive="onScroll">/)
    expect(sfc).toMatch(/useStickToBottom\(rootRef, \(\) => \{[\s\S]*?rows\.value\.length[\s\S]*?last\?\.status[\s\S]*?last\?\.output\.length/)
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

  // 短产出直接全显示，不给底部展开/收起条。
  it('shows a short output in full with no expand bar', () => {
    const wrapper = mountOutput('一小段结果')
    expect(wrapper.find('.wf-fold-bar').exists()).toBe(false)
    expect(wrapper.find('.wf-output-box').classes()).not.toContain('is-collapsed')
  })

  // 长产出默认折叠 4 行，卡片底部一条「展开 / 收起」来回切换（文字 + 箭头，不再是小图标）。
  it('collapses a long output by default and toggles it with a bottom fold bar', async () => {
    const long = Array.from({ length: 12 }, (_, i) => `- 第 ${i + 1} 行输出内容`).join('\n')
    const wrapper = mountOutput(long)
    const box = () => wrapper.find('.wf-output-box')
    expect(box().classes()).toContain('is-collapsed')
    const toggle = () => wrapper.find('[data-action="workflow-toggle-output"]')
    expect(toggle().exists()).toBe(true)
    expect(toggle().classes()).toContain('wf-fold-bar')
    // 文字直接写在按钮里：收起态「展开」，展开态「收起」。
    expect(toggle().text()).toBe('workflow.run.expandOutput')
    expect(toggle().attributes('aria-expanded')).toBe('false')
    expect(toggle().find('svg').classes().join(' ')).toContain('lucide-chevron-down')
    // 折叠条是卡片的最后一个子块（在正文下面）。
    const row = wrapper.find('.wf-structure-row')
    expect(row.element.lastElementChild).toBe(toggle().element)

    await toggle().trigger('click')
    expect(box().classes()).not.toContain('is-collapsed')
    expect(toggle().text()).toBe('workflow.run.collapseOutput')
    expect(toggle().attributes('aria-expanded')).toBe('true')
    expect(toggle().find('svg').classes().join(' ')).toContain('lucide-chevron-up')
    // 展开/收起不触发「进入节点会话」
    expect(wrapper.emitted('open-node')).toBeUndefined()

    await toggle().trigger('click')
    expect(box().classes()).toContain('is-collapsed')
    expect(toggle().text()).toBe('workflow.run.expandOutput')
    expect(toggle().find('svg').classes().join(' ')).toContain('lucide-chevron-down')
  })

  // 头部不再当开关：点卡片空白处不切换折叠，只有底部折叠条和「进入会话」按钮有动作。
  it('does not toggle the output on card click; only the bottom fold bar does', async () => {
    const long = Array.from({ length: 12 }, (_, i) => `- 第 ${i + 1} 行输出内容`).join('\n')
    const wrapper = mountOutput(long)
    const box = () => wrapper.find('.wf-output-box')
    expect(box().classes()).toContain('is-collapsed')

    await wrapper.find('.wf-structure-row').trigger('click')
    expect(box().classes()).toContain('is-collapsed')
    await wrapper.find('.wf-structure-row-head').trigger('click')
    expect(box().classes()).toContain('is-collapsed')
    expect(wrapper.emitted('open-node')).toBeUndefined()

    await wrapper.find('[data-action="workflow-open-node"]').trigger('click')
    expect(wrapper.emitted('open-node')).toEqual([[{ nodeId: 'a', name: '执行', execId: 'exec-1' }]])
  })

  // 长错误也走底部折叠条：默认 4 行，展开看全文。
  it('folds a long error with the same bottom bar', async () => {
    const run = runWith('failed')
    run.nodes[0].error = Array.from({ length: 12 }, (_, i) => `第 ${i + 1} 行错误说明`).join('\n')
    const wrapper = mount(RunStructure, { props: { run } })
    const err = () => wrapper.find('.wf-structure-row-error')
    expect(err().classes()).toContain('is-collapsed')
    const toggle = wrapper.find('[data-action="workflow-toggle-output"]')
    expect(toggle.exists()).toBe(true)
    expect(toggle.text()).toBe('workflow.run.expandOutput')
    await toggle.trigger('click')
    expect(err().classes()).not.toContain('is-collapsed')
    expect(toggle.text()).toBe('workflow.run.collapseOutput')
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

  // 卡片里的输出正文把 .markdown-body 自带的 overflow-x: hidden 改成了
  // overflow: visible，必须自己补长词折行兜底，否则一个长路径 / 长 URL
  // 会把整条时间轴撑宽，概览页出现横向滚动条。
  it('wraps long unbreakable tokens inside the output card', () => {
    const sfc = readWebFile('src/components/workflow/RunStructure.vue')
    expect(sfc).toMatch(
      /\.wf-structure-row-output \.wf-output-md \{[\s\S]*?overflow-wrap:\s*anywhere[\s\S]*?\}/,
    )
  })
})

describe('RunStructure initial prompt card', () => {
  // 用户这次运行自己输入的提示词：排在时间轴最前面的一张独立卡片，样式与节点卡片区分。
  it('puts the run input as its own card at the head of the timeline', () => {
    const run = runWith('succeeded')
    run.input = '把这份周报整理成一页要点'
    const wrapper = mount(RunStructure, { props: { run } })
    const card = wrapper.find('[data-role="workflow-input-card"]')
    expect(card.exists()).toBe(true)
    expect(card.text()).toContain('把这份周报整理成一页要点')
    expect(card.find('.wf-input-card').exists()).toBe(true)
    // 卡上有自己的标签与强调色圆点，跟节点卡片分得开
    expect(card.find('.wf-input-card-label').text()).toBe('workflow.run.userInput')
    expect(card.find('.wf-timeline-dot.is-input').exists()).toBe(true)
    // 它是时间轴的第一项：后面才是节点卡片
    const firstItem = wrapper.find('.wf-timeline-item')
    expect(firstItem.attributes('data-role')).toBe('workflow-input-card')
    expect(wrapper.findAll('.wf-structure-row').length).toBe(1)
    // 卡片和第一步之间留出和节点卡片之间一样的空隙（复用 .wf-timeline-gap 的上下留白），
    // 轴上的竖线从这段空隙里贯穿过去，不能两张卡片贴着。
    const gap = wrapper.find('.wf-input-gap')
    expect(gap.exists()).toBe(true)
    expect(gap.find('.wf-timeline-gap-line').exists()).toBe(true)
    expect(firstItem.element.nextElementSibling).toBe(gap.element)
  })

  it('omits the card when the run has no input', () => {
    const wrapper = mountStructure('succeeded')
    expect(wrapper.find('[data-role="workflow-input-card"]').exists()).toBe(false)
  })

  // 长提示词默认折叠 4 行，可展开/收起。
  it('collapses a long input with an expand toggle', async () => {
    const run = runWith('succeeded')
    run.input = Array.from({ length: 12 }, (_, i) => `第 ${i + 1} 行要求`).join('\n')
    const wrapper = mount(RunStructure, { props: { run } })
    const body = () => wrapper.find('.wf-input-card-body')
    expect(body().classes()).toContain('is-collapsed')
    const toggle = wrapper.find('[data-action="workflow-toggle-input"]')
    expect(toggle.exists()).toBe(true)
    // 底部折叠条：文字 + 箭头，展开/收起都放这里。
    expect(toggle.classes()).toContain('wf-fold-bar')
    expect(toggle.text()).toBe('workflow.run.expandOutput')
    expect(toggle.attributes('aria-expanded')).toBe('false')
    expect(toggle.find('svg').classes().join(' ')).toContain('lucide-chevron-down')
    await toggle.trigger('click')
    expect(body().classes()).not.toContain('is-collapsed')
    expect(toggle.text()).toBe('workflow.run.collapseOutput')
    expect(toggle.find('svg').classes().join(' ')).toContain('lucide-chevron-up')
    await toggle.trigger('click')
    expect(body().classes()).toContain('is-collapsed')
    expect(toggle.text()).toBe('workflow.run.expandOutput')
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
  // 那条链路上标出这次是怎么走过来的（通过 / 打回 / 循环）。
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

describe('RunStructure handoff parse failure', () => {
  it('offers "regenerate handoff card" only for a failed handoff_parse row on a failed run', async () => {
    const run = runWith('failed') as ReturnType<typeof runWith> & { nodes: Array<Record<string, unknown>> }
    run.nodes[0].failureKind = 'handoff_parse'
    run.nodes[0].error = '交接卡解析失败：不是合法的 JSON'
    run.nodes[0].output = '```cb-card\n{"card":"handoff"\n```'
    const wrapper = mount(RunStructure, { props: { run } })
    const btn = wrapper.find('[data-action="workflow-retry-handoff"]')
    expect(btn.exists()).toBe(true)
    expect(btn.text()).toContain('workflow.run.retryHandoff')
    expect(wrapper.find('.wf-fold-bar').exists()).toBe(true)
    await btn.trigger('click')
    expect(wrapper.emitted('retry-handoff')).toEqual([[{ nodeId: 'a', execId: 'exec-1' }]])
  })

  it('does not offer the retry entry for business failures or while the run is running', () => {
    const business = runWith('failed') as ReturnType<typeof runWith> & { nodes: Array<Record<string, unknown>> }
    business.nodes[0].failureKind = 'business'
    expect(mount(RunStructure, { props: { run: business } }).find('[data-action="workflow-retry-handoff"]').exists()).toBe(false)

    const parseFailure = runWith('failed') as ReturnType<typeof runWith> & { nodes: Array<Record<string, unknown>>; unattended?: boolean }
    parseFailure.nodes[0].failureKind = 'handoff_parse'
    parseFailure.status = 'running'
    expect(mount(RunStructure, { props: { run: parseFailure } }).find('[data-action="workflow-retry-handoff"]').exists()).toBe(false)

    parseFailure.status = 'failed'
    parseFailure.unattended = true
    expect(mount(RunStructure, { props: { run: parseFailure } }).find('[data-action="workflow-retry-handoff"]').exists()).toBe(false)
  })

  it('shows the retry entry only on the latest failed execution of a node', () => {
    const run = runWith('failed') as ReturnType<typeof runWith> & { nodes: Array<Record<string, unknown>> }
    run.nodes[0].failureKind = 'handoff_parse'
    run.nodes[0].error = '交接卡解析失败：旧'
    run.nodes.push({
      ...run.nodes[0],
      id: 'exec-2',
      execSeq: 1,
      error: '交接卡解析失败：新',
    })
    const wrapper = mount(RunStructure, { props: { run } })
    const buttons = wrapper.findAll('[data-action="workflow-retry-handoff"]')
    expect(buttons.length).toBe(1)
    expect(buttons[0].element.closest('[data-exec-id]')?.getAttribute('data-exec-id')).toBe('exec-2')
  })
})

describe('RunStructure handoff-retry', () => {
  // 「重新生成交接卡」只在「交接卡解析失败」的那一行出现，而且运行本身得是
  // 失败态、交互式（无人值守会自动催卡）、且那一行是该节点最新一次执行。
  function failedRun(overrides: Record<string, unknown> = {}) {
    const run = runWith('failed') as any
    run.nodes[0].failureKind = 'handoff_parse'
    return { ...run, ...overrides }
  }

  it('shows the retry button on a failed handoff_parse row and emits retry-handoff', async () => {
    const wrapper = mount(RunStructure, { props: { run: failedRun() } })
    const btn = wrapper.find('[data-action="workflow-retry-handoff"]')
    expect(btn.exists()).toBe(true)
    await btn.trigger('click')
    expect(wrapper.emitted('retry-handoff')).toBeTruthy()
    expect(wrapper.emitted('retry-handoff')![0][0]).toEqual({ nodeId: 'a', execId: 'exec-1' })
  })

  it('hides the retry button for any other failure kind', () => {
    const run = failedRun()
    run.nodes[0].failureKind = 'business'
    const wrapper = mount(RunStructure, { props: { run } })
    expect(wrapper.find('[data-action="workflow-retry-handoff"]').exists()).toBe(false)
  })

  it('hides the retry button when the run is not failed', () => {
    const wrapper = mount(RunStructure, { props: { run: failedRun({ status: 'succeeded' }) } })
    expect(wrapper.find('[data-action="workflow-retry-handoff"]').exists()).toBe(false)
  })

  it('hides the retry button for an unattended run (it retries the card itself)', () => {
    const wrapper = mount(RunStructure, { props: { run: failedRun({ unattended: true }) } })
    expect(wrapper.find('[data-action="workflow-retry-handoff"]').exists()).toBe(false)
  })

  it('hides the retry button on a superseded execution row', () => {
    const run = failedRun()
    // 同一节点更晚的一次执行（execSeq 更大）已经存在 → 旧行不能重试。
    run.nodes.push({
      ...run.nodes[0],
      id: 'exec-2',
      execSeq: 1,
      status: 'succeeded',
    })
    const wrapper = mount(RunStructure, { props: { run } })
    const buttons = wrapper.findAll('[data-action="workflow-retry-handoff"]')
    // 只剩新行（它状态是 succeeded，本来也没有按钮）→ 一个都没有。
    expect(buttons.length).toBe(0)
  })
})
