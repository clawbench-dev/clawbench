import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import IssuePanel from '@/components/workflow/IssuePanel.vue'
import type { CheckIssue } from '@/components/workflow/api'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

function mountPanel(issues: CheckIssue[]) {
  return mount(IssuePanel, {
    props: { visible: true, issues, panelTop: 0, panelLeft: 0 },
    global: { stubs: { Teleport: true } },
  })
}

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

/**
 * 「检查」面板把三类问题分开：结构 / 配置会拦运行，提醒（hint）只提示不拦人
 * ——以前 hint 被当成「结构」渲染成红色，和真错误混在一起，也数进了拦运行的问题数。
 */
describe('IssuePanel', () => {
  it('labels a hint issue with its own badge instead of calling it a structure problem', () => {
    const w = mountPanel([
      { nodeId: 'a', message: '有条件边但没有默认边', kind: 'hint' },
      { nodeId: 'b', message: '提示词是空的', kind: 'config' },
      { nodeId: 'c', message: '只能有一个入口节点', kind: 'structure' },
    ])
    const items = w.findAll('.wf-issue-item')
    expect(items).toHaveLength(3)
    expect(items[0].attributes('data-kind')).toBe('hint')
    expect(items[0].find('.wf-issue-badge').text()).toBe('workflow.check.hint')
    expect(items[1].find('.wf-issue-badge').text()).toBe('workflow.check.config')
    expect(items[2].find('.wf-issue-badge').text()).toBe('workflow.check.structure')
    w.unmount()
  })

  it('gives the hint row its own accent style, separate from the danger colour', () => {
    const src = readWebFile('src/components/workflow/IssuePanel.vue')
    expect(src).toContain(".wf-issue-item[data-kind='hint'] .wf-issue-badge")
    expect(src).toContain('workflow.check.hint')
  })

  // hint 只提示不拦人：不算进拦运行的问题数（否则「运行」按钮会被一条提醒挡住）。
  it('excludes hints from the blocking issue count on the canvas', () => {
    const canvas = readWebFile('src/components/workflow/WorkflowCanvas.vue')
    expect(canvas).toContain("const blockingIssues = computed(() => issues.value.filter((it) => (it.kind || 'structure') !== 'hint'))")
    expect(canvas).toContain('const issueCount = computed(() => blockingIssues.value.length)')
    expect(canvas).toContain('if (blockingIssues.value.length === 0) return true')
  })
})
