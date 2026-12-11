import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import WorkflowShape from '@/components/workflow/WorkflowShape.vue'

/**
 * 形状图按「第几层」压扁节点。这里钉三件事：串行/分叉的层数、同层节点并排、
 * 以及带环的图不能死循环（回边在真实流程里很常见）。
 */
function mountShape(nodes: Array<{ id: string; type: string }>, edges: Array<{ from: string; to: string }>) {
  return mount(WorkflowShape, { props: { nodes, edges } })
}

describe('WorkflowShape', () => {
  it('puts a linear flow in one layer per node', () => {
    const w = mountShape(
      [
        { id: 'a', type: 'agent' },
        { id: 'b', type: 'agent' },
        { id: 'c', type: 'script' },
      ],
      [
        { from: 'a', to: 'b' },
        { from: 'b', to: 'c' },
      ],
    )
    expect(w.findAll('.wf-shape-layer')).toHaveLength(3)
    expect(w.findAll('.wf-shape-node')).toHaveLength(3)
    expect(w.findAll('.wf-shape-link')).toHaveLength(2)
  })

  it('keeps parallel branches in the same layer', () => {
    const w = mountShape(
      [
        { id: 'p', type: 'agent' },
        { id: 'x', type: 'agent' },
        { id: 'y', type: 'agent' },
        { id: 'z', type: 'agent' },
        { id: 's', type: 'agent' },
      ],
      [
        { from: 'p', to: 'x' },
        { from: 'p', to: 'y' },
        { from: 'p', to: 'z' },
        { from: 'x', to: 's' },
        { from: 'y', to: 's' },
        { from: 'z', to: 's' },
      ],
    )
    const layers = w.findAll('.wf-shape-layer')
    expect(layers).toHaveLength(3)
    expect(layers[1].findAll('.wf-shape-node')).toHaveLength(3)
  })

  it('folds a crowded layer into +N instead of growing forever', () => {
    const nodes = ['a', 'b', 'c', 'd', 'e', 'f'].map((id) => ({ id, type: 'agent' }))
    const edges = ['b', 'c', 'd', 'e', 'f'].map((id) => ({ from: 'a', to: id }))
    const w = mountShape(nodes, edges)
    expect(w.findAll('.wf-shape-node')).toHaveLength(5) // a + 同一层最多 4 个
    expect(w.find('.wf-shape-more').text()).toBe('+1')
  })

  it('survives a loop instead of recursing forever', () => {
    const w = mountShape(
      [
        { id: 'a', type: 'agent' },
        { id: 'b', type: 'agent' },
      ],
      [
        { from: 'a', to: 'b' },
        { from: 'b', to: 'a' },
      ],
    )
    expect(w.findAll('.wf-shape-node')).toHaveLength(2)
  })
})
