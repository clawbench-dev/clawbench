import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import RunStructure from '@/components/workflow/RunStructure.vue'
import { readWebFile } from '@/testUtils/readWebFile'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

function runWithSteps() {
  return {
    id: 'r1',
    workflowId: 'wf',
    workflowName: '测试',
    status: 'succeeded',
    trigger: 'manual',
    input: '',
    doneNodes: 2,
    totalNodes: 2,
    skippedNodes: 0,
    graph: {
      version: 1,
      nodes: [
        { id: 'a', type: 'agent', name: '甲', agentId: 'ag', prompt: 'x' },
        { id: 'b', type: 'agent', name: '乙', agentId: 'ag', prompt: 'x' },
      ],
      edges: [{ id: 'e1', from: 'a', to: 'b', condition: { type: 'none' }, when: 'success' }],
    },
    nodes: [
      { id: 'exec-1', nodeId: 'a', nodeName: '甲', agentId: 'ag', status: 'succeeded', iteration: 0, attempt: 0, durationMs: 0, output: '', error: '', sessionId: 's1', execSeq: 0 },
      { id: 'exec-2', nodeId: 'b', nodeName: '乙', agentId: 'ag', status: 'succeeded', iteration: 0, attempt: 0, durationMs: 0, output: '', error: '', sessionId: 's2', execSeq: 0 },
    ],
  }
}

interface Geo {
  scrollHeight: number
  clientHeight: number
  scrollTop: number
}

function fakeGeometry(el: HTMLElement, init: Geo) {
  const state = { ...init }
  Object.defineProperty(el, 'scrollHeight', { configurable: true, get: () => state.scrollHeight })
  Object.defineProperty(el, 'clientHeight', { configurable: true, get: () => state.clientHeight })
  Object.defineProperty(el, 'scrollTop', {
    configurable: true,
    get: () => state.scrollTop,
    set: (v: number) => { state.scrollTop = v },
  })
  Object.defineProperty(el, 'getBoundingClientRect', {
    configurable: true,
    value: () => ({
      top: 0, left: 0, right: 0, bottom: state.clientHeight,
      width: 0, height: state.clientHeight, x: 0, y: 0, toJSON: () => ({}),
    }),
  })
  return state
}

function mountStructure() {
  const wrapper = mount(RunStructure, { props: { run: runWithSteps() as never }, attachTo: document.body })
  const el = wrapper.find('.wf-structure').element as HTMLElement
  return { wrapper, el }
}

describe('RunStructure scroll FAB', () => {
  // 向上滚出一组「回到顶部 / 上一步」，向下滚出「回到底部 / 下一步」，离底边太近不出。
  it('shows the up group when scrolling up far from the bottom, and the down group when scrolling down', async () => {
    const { wrapper, el } = mountStructure()
    const geo = fakeGeometry(el, { scrollHeight: 3000, clientHeight: 500, scrollTop: 1000 })

    // 向下滚一点（离底边仍很远）→ 出现向下那一组
    geo.scrollTop = 1030
    await wrapper.find('.wf-structure').trigger('scroll')
    await nextTick()
    expect(wrapper.find('.wf-scroll-fab-group').exists()).toBe(true)
    expect(wrapper.find('[data-action="workflow-scroll-bottom"]').exists()).toBe(true)
    expect(wrapper.find('[data-action="workflow-scroll-next"]').exists()).toBe(true)

    // 向上滚 → 换成向上那一组
    geo.scrollTop = 1000
    await wrapper.find('.wf-structure').trigger('scroll')
    await nextTick()
    expect(wrapper.find('[data-action="workflow-scroll-top"]').exists()).toBe(true)
    expect(wrapper.find('[data-action="workflow-scroll-prev"]').exists()).toBe(true)
    expect(wrapper.find('[data-action="workflow-scroll-bottom"]').exists()).toBe(false)

    // 回到接近顶部 → 自动收起
    geo.scrollTop = 20
    await wrapper.find('.wf-structure').trigger('scroll')
    await nextTick()
    expect(wrapper.find('.wf-scroll-fab-group').exists()).toBe(false)

    wrapper.unmount()
  })

  // 离底边不到 200px 时，即使往下滚也不出按钮（避免在末尾反复闪）。
  it('does not pop the buttons when close to the bottom', async () => {
    const { wrapper, el } = mountStructure()
    const geo = fakeGeometry(el, { scrollHeight: 1000, clientHeight: 500, scrollTop: 400 })

    geo.scrollTop = 440
    await wrapper.find('.wf-structure').trigger('scroll')
    await nextTick()
    expect(wrapper.find('.wf-scroll-fab-group').exists()).toBe(false)
    wrapper.unmount()
  })

  // 「回到顶部」把容器滚到 0；「回到底部」滚到 scrollHeight（平滑滚动，走 scrollTo）。
  it('scrolls to top and to bottom from the buttons', async () => {
    const { wrapper, el } = mountStructure()
    const geo = fakeGeometry(el, { scrollHeight: 3000, clientHeight: 500, scrollTop: 1000 })
    const scrollTo = vi.fn((opts: { top: number }) => { geo.scrollTop = opts.top })
    Object.defineProperty(el, 'scrollTo', { configurable: true, value: scrollTo })

    // 先往下滚一下（确立上一位置），再往回滚 → 出现向上那一组
    geo.scrollTop = 1030
    await wrapper.find('.wf-structure').trigger('scroll')
    geo.scrollTop = 1000
    await wrapper.find('.wf-structure').trigger('scroll')
    await nextTick()
    await wrapper.find('[data-action="workflow-scroll-top"]').trigger('click')
    expect(scrollTo).toHaveBeenCalledWith({ top: 0, behavior: 'smooth' })

    // 滚动停下后程序滚动标记放开（SCROLL_STOP_MS 之后）。用假时钟精确跨过
    // 250ms 的停止窗口，不真实睡 320ms（假时钟要在触发 scroll 之前装好，
    // 否则滚动停止计时器按真实时钟排程）。
    vi.useFakeTimers()
    try {
      await wrapper.find('.wf-structure').trigger('scroll')
      vi.advanceTimersByTime(320)
    } finally {
      vi.useRealTimers()
    }
    await nextTick()

    geo.scrollTop = 1030
    await wrapper.find('.wf-structure').trigger('scroll')
    await nextTick()
    await wrapper.find('[data-action="workflow-scroll-bottom"]').trigger('click')
    expect(scrollTo).toHaveBeenLastCalledWith({ top: 3000, behavior: 'smooth' })

    wrapper.unmount()
  })

  // 选中文字时按钮不出现（与聊天列表同一口径）。
  it('hides the buttons while text is selected', async () => {
    const { wrapper, el } = mountStructure()
    const geo = fakeGeometry(el, { scrollHeight: 3000, clientHeight: 500, scrollTop: 1000 })

    geo.scrollTop = 960
    await wrapper.find('.wf-structure').trigger('scroll')
    await nextTick()
    expect(wrapper.find('.wf-scroll-fab-group').exists()).toBe(true)

    const spy = vi.spyOn(window, 'getSelection').mockReturnValue({ toString: () => '选中的文字' } as unknown as Selection)
    document.dispatchEvent(new Event('selectionchange'))
    await nextTick()
    expect(wrapper.find('.wf-scroll-fab-group').exists()).toBe(false)
    spy.mockRestore()
    wrapper.unmount()
  })

  // 源码契约：复用共享的文本选中 composable 与 domFlash，且外层容器带相对定位。
  it('reuses the shared selection composable and keeps the dock inside a positioned wrapper', () => {
    const sfc = readWebFile('src/components/workflow/RunStructure.vue')
    expect(sfc).toContain("import { useTextSelectionActive } from '@/composables/useTextSelection.ts'")
    expect(sfc).toContain("import { flashElement } from '@/utils/domFlash'")
    expect(sfc).toMatch(/\.wf-structure-wrap \{[\s\S]*?position: relative/)
    expect(sfc).toMatch(/\.wf-scroll-dock \{[\s\S]*?position: absolute/)
    expect(sfc).toMatch(/<div ref="rootRef" class="wf-structure" @scroll\.passive="onScroll">/)
  })

  // 跳转闪烁落在卡片本身（.wf-structure-row），不是整条时间轴行——行里还包着
  // 左侧的轴、圆点与上下留白，闪整行会把卡片下面那一整条也闪了。
  it('flashes the card itself, not the whole timeline row', () => {
    const sfc = readWebFile('src/components/workflow/RunStructure.vue')
    expect(sfc).toMatch(/item\.querySelector<HTMLElement>\('\.wf-structure-row, \.wf-input-card'\)[\s\S]*?queueFlash\(card\)/)
  })

  // 最上面的「用户输入」卡片没有 .wf-structure-row，要单独认它，否则退回闪整行。
  it('flashes the user-input card too', () => {
    const sfc = readWebFile('src/components/workflow/RunStructure.vue')
    expect(sfc).toContain(".wf-structure-row, .wf-input-card")
    expect(sfc).toMatch(/\.wf-input-card\.line-flash \{[\s\S]*?box-shadow/)
  })
})
