import { describe, expect, it, vi } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { mount } from '@vue/test-utils'
import RunStructure from '@/components/workflow/RunStructure.vue'

/**
 * 「已执行」节点（成功 / 失败 / 跳过）在画布节点和结构视图列表行里
 * 必须同形：淡色底 + 状态图标，和「待执行」拉开区别。
 * 两处共用 `assets/workflow-status.css` 的配方，组件不各写一份。
 */

function readWebFile(relPath: string): string {
  for (const base of [process.cwd(), join(process.cwd(), 'web')]) {
    try {
      return readFileSync(join(base, relPath), 'utf8')
    } catch {
      // try the next candidate root
    }
  }
  throw new Error(`${relPath} not found from cwd: ` + process.cwd())
}

const css = readWebFile('src/assets/workflow-status.css')
const nodeSfc = readWebFile('src/components/workflow/WorkflowNode.vue')
const structureSfc = readWebFile('src/components/workflow/RunStructure.vue')

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

function rowRun(status: string) {
  return {
    id: 'r1',
    workflowId: 'wf',
    workflowName: '测试',
    status: 'failed',
    trigger: 'manual',
    input: '',
    doneNodes: 1,
    totalNodes: 1,
    skippedNodes: 0,
    graph: {
      version: 1,
      nodes: [{ id: 'a', type: 'agent', name: '执行', agentId: 'ag', prompt: 'x' }],
      edges: [],
    },
    nodes: [
      {
        nodeId: 'a',
        nodeName: '执行',
        agentId: 'ag',
        status,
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

function mountRow(status: string) {
  return mount(RunStructure, {
    props: { run: rowRun(status) },
  })
}

describe('executed node status styling', () => {
  it('declares the tinted background recipe once, globally, for both hosts', () => {
    expect(css).toMatch(/\.wf-node\.is-succeeded\.is-succeeded,\s*\.wf-structure-row\.wf-structure-row\[data-status='succeeded'\]\s*\{[\s\S]*?background:\s*color-mix\(in srgb, var\(--color-success/)
    // 不透明混合进 --bg-secondary，不是铺半透明色
    expect(css).toMatch(/var\(--color-success[^)]*\)\s*\d+%,\s*var\(--bg-secondary\)\)/)
    expect(css).not.toMatch(/background:\s*color-mix\(in srgb, var\(--color-success[^;]*transparent/)
  })

  // 失败态跟成功同一配方（淡红底 + 淡红描边），不铺整张红底，也不再加左侧红竖条。
  it('marks a failed node with a tinted danger fill instead of a left bar', () => {
    expect(css).toMatch(/\.wf-node\.is-failed\.is-failed,\s*\.wf-structure-row\.wf-structure-row\[data-status='failed'\]\s*\{[\s\S]*?background:\s*color-mix\(in srgb, var\(--color-danger[^)]*\)\s*8%,\s*var\(--bg-secondary\)\)/)
    expect(css).toMatch(/\.wf-node\.is-failed\.is-failed,\s*\.wf-structure-row\.wf-structure-row\[data-status='failed'\]\s*\{[\s\S]*?border-color:\s*color-mix\(in srgb, var\(--color-danger[^)]*\)\s*28%,\s*var\(--border-color\)\)/)
    expect(css).not.toMatch(/\.wf-node\.is-failed\.is-failed[\s\S]*?border-left:/)
  })

  it('keeps the failure error text in the ordinary text colour', () => {
    const style = structureSfc.match(/<style[^>]*>[\s\S]*<\/style>/)?.[0] ?? ''
    const rowError = style.match(/\.wf-structure-row-error\s*\{[^}]*\}/)?.[0] ?? ''
    expect(rowError).toContain('color: var(--text-secondary)')
    const banner = style.match(/\.wf-structure-error\s*\{[^}]*\}/)?.[0] ?? ''
    expect(banner).toContain('color: var(--text-secondary)')
    // 顶部错误横幅的淡红底 + 淡红描边在全局表里声明一次，不再有左侧红竖条
    expect(css).toMatch(/\.wf-structure-error\.wf-structure-error\s*\{[\s\S]*?background:\s*color-mix\(in srgb, var\(--color-danger/)
    expect(css).toMatch(/\.wf-structure-error\.wf-structure-error\s*\{[\s\S]*?border:\s*1px solid color-mix\(in srgb, var\(--color-danger/)
    expect(banner).not.toContain('border-left')
  })

  it('imports the shared sheet in both components and never re-declares the tint', () => {
    expect(nodeSfc).toContain("import '@/assets/workflow-status.css'")
    expect(structureSfc).toContain("import '@/assets/workflow-status.css'")
    // 组件 scoped 块里不得再写一份淡色底（颜色的配方只在全局表里）
    expect(nodeSfc.match(/<style[^>]*>[\s\S]*<\/style>/)?.[0] ?? '').not.toMatch(/color-mix\(in srgb, var\(--color-(success|danger)/)
    expect(structureSfc.match(/<style[^>]*>[\s\S]*<\/style>/)?.[0] ?? '').not.toMatch(/color-mix\(in srgb, var\(--color-(success|danger)/)
  })

  it('shows a matching status icon in the graph node', () => {
    expect(nodeSfc).toMatch(/CheckCircle2[\s\S]*?status === 'succeeded'[\s\S]*?wf-status-icon/)
    expect(nodeSfc).toMatch(/XCircle[\s\S]*?status === 'failed'[\s\S]*?wf-status-icon/)
  })

  it('shows the same status icon in the list row', () => {
    const done = mountRow('succeeded')
    expect(done.find('.wf-structure-row .wf-status-icon').exists()).toBe(true)
    expect(done.find('.wf-structure-row [data-tone="ok"]').exists()).toBe(true)

    const failed = mountRow('failed')
    expect(failed.find('.wf-structure-row [data-tone="bad"]').exists()).toBe(true)

    // 待执行 / 运行中不挂完成图标
    for (const status of ['pending', 'running']) {
      expect(mountRow(status).find('.wf-structure-row .wf-status-icon').exists(), status).toBe(false)
    }
  })
})
