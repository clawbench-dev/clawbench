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
 * 「检查」面板把两类问题分开：结构 / 配置（都会拦运行）。hint（只提醒不拦人）
 * 这一类已整块删除（它唯一的一条是「有条件边但没有兜底边」，随默认边一起删）。
 */
describe('IssuePanel', () => {
  it('labels config and structure issues with their own badges', () => {
    const w = mountPanel([
      { nodeId: 'b', message: '提示词是空的', kind: 'config' },
      { nodeId: 'c', message: '只能有一个入口节点', kind: 'structure' },
    ])
    const items = w.findAll('.wf-issue-item')
    expect(items).toHaveLength(2)
    expect(items[0].attributes('data-kind')).toBe('config')
    expect(items[0].find('.wf-issue-badge').text()).toBe('workflow.check.config')
    expect(items[1].attributes('data-kind')).toBe('structure')
    expect(items[1].find('.wf-issue-badge').text()).toBe('workflow.check.structure')
    w.unmount()
  })

  it('has no hint kind left', () => {
    const src = readWebFile('src/components/workflow/IssuePanel.vue')
    expect(src).not.toContain("'hint'")
    expect(src).not.toContain('workflow.check.hint')
  })

  // 所有问题都拦运行：检查面板数到的就是「运行」按钮挡住的问题数。
  it('counts every issue as blocking on the canvas', () => {
    const canvas = readWebFile('src/components/workflow/WorkflowCanvas.vue')
    expect(canvas).toContain('const blockingIssues = computed(() => issues.value)')
    expect(canvas).toContain('const issueCount = computed(() => blockingIssues.value.length)')
    expect(canvas).toContain('if (blockingIssues.value.length === 0) return true')
  })
})
