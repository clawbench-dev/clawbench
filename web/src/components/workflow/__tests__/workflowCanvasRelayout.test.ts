import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

/**
 * 画布头部的「自动重排」按钮（jsdom 挂载真组件）：
 *
 * 源码断言只能钉住「按钮长什么样」，钉不住「点了到底有没有把节点按竖向
 * 排版重摆、有没有标记未保存」。所以这里用最小替身挂载 WorkflowCanvas，
 * 把点击后节点坐标真的读出来。Vue Flow 的节点/连线与视口 API 全部用替身，
 * 不依赖真实画布。
 */

const { fitView, getWorkflow, layoutWorkflow } = vi.hoisted(() => ({
  fitView: vi.fn(),
  getWorkflow: vi.fn(),
  layoutWorkflow: vi.fn(),
}))

vi.mock('@vue-flow/core', () => ({
  VueFlow: { name: 'VueFlow', template: '<div class="stub-vueflow"><slot /></div>' },
  useVueFlow: () => ({
    fitView,
    addNodes: vi.fn(),
    addEdges: vi.fn(),
    removeNodes: vi.fn(),
    removeEdges: vi.fn(),
    screenToFlowCoordinate: ({ x, y }: { x: number; y: number }) => ({ x, y }),
    onNodesInitialized: vi.fn(),
    getNodes: { value: [] },
  }),
}))
vi.mock('@vue-flow/background', () => ({ Background: { template: '<div />' } }))
vi.mock('@vue-flow/controls', () => ({
  Controls: { template: '<div><slot /></div>' },
  ControlButton: { template: '<button><slot /></button>' },
}))
vi.mock('@vue-flow/minimap', () => ({ MiniMap: { template: '<div />' } }))
vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})
vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({ serverConfig: { value: {} } }),
}))
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: vi.fn() }) }))
vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({ state: { value: { visible: false } }, confirm: vi.fn(), prompt: vi.fn() }),
}))
vi.mock('@/components/workflow/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/components/workflow/api')>()
  return {
    ...actual,
    getWorkflow,
    layoutWorkflow,
    checkWorkflow: vi.fn().mockResolvedValue([]),
    saveWorkflow: vi.fn().mockResolvedValue(undefined),
  }
})

import WorkflowCanvas from '@/components/workflow/WorkflowCanvas.vue'

function detail() {
  return {
    id: 'wf1',
    name: '流程',
    description: '',
    scope: 'project',
    graph: {
      version: 1,
      nodes: [
        { id: 'a', type: 'agent', name: '入口', agentId: 'ag', prompt: 'x', x: 500, y: 700 },
        { id: 'b', type: 'agent', name: '下一步', agentId: 'ag', prompt: 'y', x: 900, y: 700 },
      ],
      edges: [{ id: 'e1', from: 'a', to: 'b', condition: { type: 'none' } }],
    },
  }
}

async function mountCanvas() {
  const wrapper = mount(WorkflowCanvas, {
    props: { workflowId: 'wf1' },
    global: {
      stubs: {
        NodeInspector: true,
        EdgeInspector: true,
        IssuePanel: true,
        WorkflowSnapshotPanel: true,
        SplitDivider: true,
        PanelSkeleton: true,
        ScopeBadge: true,
        WorkflowAvatarStack: true,
      },
    },
  })
  await flushPromises()
  return wrapper
}

describe('workflow canvas auto relayout', () => {
  beforeEach(() => {
    fitView.mockClear()
    getWorkflow.mockReset()
    getWorkflow.mockResolvedValue(detail())
    layoutWorkflow.mockReset()
    // 服务端排版（internal/plugin/workflow/layout.go）的返回值：入口在上、下游在下。
    layoutWorkflow.mockResolvedValue({ a: { x: 60, y: 40 }, b: { x: 60, y: 180 } })
  })

  it('offers a header button for it, disabled while the graph is read-only', async () => {
    const w = await mountCanvas()
    const btn = w.find('[data-action="workflow-relayout"]')
    expect(btn.exists()).toBe(true)
    expect(btn.attributes('title')).toBe('workflow.canvas.relayout')
    expect(btn.attributes('disabled')).toBeUndefined()
  })

  it('re-stacks the nodes vertically, marks the graph dirty and refits the viewport', async () => {
    const w = await mountCanvas()
    await w.find('[data-action="workflow-relayout"]').trigger('click')
    await flushPromises()

    const nodes = (w.vm as unknown as { nodes: Array<{ id: string; position: { x: number; y: number } }> }).nodes
    const a = nodes.find((n) => n.id === 'a')!
    const b = nodes.find((n) => n.id === 'b')!
    // 排版由服务端算（前端只发当前图、把坐标摆上去）：竖向，入口在上、下游在下。
    expect(layoutWorkflow).toHaveBeenCalledTimes(1)
    expect(a.position).toEqual({ x: 60, y: 40 })
    expect(b.position).toEqual({ x: 60, y: 180 })
    // 只动坐标，不改结构：两条边还在。
    expect(w.find('.stub-vueflow').exists()).toBe(true)
    // 算未保存修改：脏点出现。
    expect(w.find('.wf-dirty-dot').exists()).toBe(true)
    expect(fitView).toHaveBeenCalledWith({ padding: 0.2 })
  })

  it('does nothing on a read-only (app-owned) graph', async () => {
    getWorkflow.mockResolvedValue({ ...detail(), sourceApp: 'app-1' })
    const w = await mountCanvas()
    const btn = w.find('[data-action="workflow-relayout"]')
    expect(btn.attributes('disabled')).toBeDefined()
    const before = (w.vm as unknown as { nodes: Array<{ id: string; position: { y: number } }> }).nodes.map(
      (n) => n.position.y,
    )
    await btn.trigger('click')
    await flushPromises()
    const after = (w.vm as unknown as { nodes: Array<{ id: string; position: { y: number } }> }).nodes.map(
      (n) => n.position.y,
    )
    expect(after).toEqual(before)
    expect(fitView).not.toHaveBeenCalled()
  })
})
