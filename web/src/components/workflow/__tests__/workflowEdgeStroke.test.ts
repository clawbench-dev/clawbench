import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'

/**
 * WorkflowEdge 的描边配色：错误 / 选中 / 走过 / 回边 / 默认五种状态。
 *
 * 原来只有源码字符串断言（workflowEdgeSelection.test.ts）。配色改成主题词
 * (`--color-danger` / `--border-strong`，variables.css 里的语义别名) 之后，改的正是 `edgeStroke` 里真正的
 * 分支——读源码走不进那个函数，所以这里用 jsdom 挂载组件，直接把五个分支的值
 * 跑出来。Vue Flow 的 BaseEdge / EdgeLabelRenderer 用最小替身，不依赖画布。
 */

const baseEdgeProps = vi.fn()
vi.mock('@vue-flow/core', () => ({
  BaseEdge: {
    name: 'BaseEdge',
    props: ['id', 'path', 'style', 'interactionWidth'],
    template: '<path class="stub-edge" />',
    mounted() {
      baseEdgeProps(this.$props)
    },
  },
  EdgeLabelRenderer: { template: '<slot />' },
  getBezierPath: () => ['M0,0 L10,10', 0, 0],
  useVueFlow: () => ({ getEdges: { value: [] } }),
}))
vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

import WorkflowEdge from '@/components/workflow/WorkflowEdge.vue'

function mountEdge(extra: Record<string, unknown> = {}) {
  baseEdgeProps.mockClear()
  return mount(WorkflowEdge, {
    props: {
      id: 'e1',
      source: 'a',
      target: 'b',
      sourceX: 0,
      sourceY: 0,
      targetX: 10,
      targetY: 10,
      sourcePosition: 'right',
      targetPosition: 'left',
      sourceNode: undefined,
      targetNode: undefined,
      data: { id: 'e1', from: 'a', to: 'b', label: '标签' },
      ...extra,
    } as never,
  })
}

/** 挂载后从替身 BaseEdge 读到的行内样式（就是组件画的描边）。 */
function strokeOf(extra: Record<string, unknown> = {}): string {
  mountEdge(extra)
  const last = baseEdgeProps.mock.calls[baseEdgeProps.mock.calls.length - 1]
  return (last[0].style ?? {}).stroke
}

describe('WorkflowEdge stroke colours use real theme tokens', () => {
  it('paints an errored edge with the theme red token', () => {
    expect(strokeOf({ data: { id: 'e1', from: 'a', to: 'b', errorText: 'boom' } })).toBe('var(--color-danger, #d33)')
  })

  it('paints a selected edge with the accent token and a thicker line', () => {
    mountEdge({ selected: true })
    const style = baseEdgeProps.mock.calls[baseEdgeProps.mock.calls.length - 1][0].style
    expect(style.stroke).toBe('var(--accent-color)')
    expect(style.strokeWidth).toBe(2.6)
  })

  it('paints a traversed edge with the accent token', () => {
    mountEdge({ data: { id: 'e1', from: 'a', to: 'b', traversed: true } })
    const style = baseEdgeProps.mock.calls[baseEdgeProps.mock.calls.length - 1][0].style
    expect(style.stroke).toBe('var(--accent-color)')
    expect(style.strokeWidth).toBe(2.2)
  })

  it('falls back to the theme border token for an ordinary edge', () => {
    expect(strokeOf()).toBe('var(--border-strong, #999)')
  })

  it('keeps the dashed line for a back edge (self loop)', () => {
    mountEdge({ source: 'a', target: 'a', data: { id: 'e1', from: 'a', to: 'a' } })
    const style = baseEdgeProps.mock.calls[baseEdgeProps.mock.calls.length - 1][0].style
    expect(style.strokeDasharray).toBe('5 4')
  })
})
