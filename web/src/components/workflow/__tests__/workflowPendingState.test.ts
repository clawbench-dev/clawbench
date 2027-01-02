import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * 半成品流程（结构 / 配置 / 变量引用还有问题）也能保存，但「能不能运行」
 * 由服务端 checkWorkflow 的一份清单说了算：画布顶部横幅列出问题，列表卡片
 * 挂「待处理 N」徽标，定时任务不允许绑定半成品。
 *
 * 检查清单就在横幅里内联展开 / 收起，不另起浮层（原来的 IssuePanel 浮层已删）。
 */
describe('half-finished workflows', () => {
  const canvas = readWebFile('src/components/workflow/WorkflowCanvas.vue')
  const list = readWebFile('src/components/workflow/WorkflowList.vue')
  const taskForm = readWebFile('src/components/task/TaskFormPage.vue')

  it('shows a pending banner on the canvas when there are issues', () => {
    expect(canvas).toContain('data-action="workflow-pending-banner"')
    expect(canvas).toContain("t('workflow.canvas.pendingBanner'")
    expect(canvas).toContain('@click="toggleIssues"')
  })

  it('expands the issue list inline inside the banner instead of a floating panel', () => {
    expect(canvas).toContain('data-role="workflow-issues"')
    expect(canvas).toContain('issuesExpanded')
    expect(canvas).toContain("t('workflow.check.collapse')")
    // 独立浮层（IssuePanel + 它自己的遮罩）已整块删除。
    expect(canvas).not.toContain('IssuePanel')
    expect(canvas).not.toContain('issuesOpen')
  })

  it('keeps the long "why you cannot run" text out of the overflow menu label', () => {
    // 溢出菜单只列短名字；长说明在点击后的弹框里。
    expect(canvas).toContain(':data-menu-label="t(\'workflow.canvas.run\')"')
    expect(canvas).toContain('showRunBlockedDialog')
    expect(canvas).toContain("t('workflow.canvas.runBlockedTitle')")
  })

  it('shows the pending badge on the list card', () => {
    expect(list).toContain('data-role="workflow-pending-badge"')
    expect(list).toContain("t('workflow.list.pending'")
    expect(list).toContain('wf.issues?.length')
  })

  it('keeps half-finished workflows out of the scheduled task picker', () => {
    expect(taskForm).toContain('(w.issues?.length ?? 0) === 0')
    expect(taskForm).toContain("t('task.form.targetKindWorkflowPending')")
  })

  it('has both Chinese and English copy for the new strings', () => {
    const zh = readWebFile('src/i18n/locales/zh.ts')
    const en = readWebFile('src/i18n/locales/en.ts')
    for (const key of ['pendingBanner:', 'pending:', 'pendingHint:', 'targetKindWorkflowPending:', 'runBlockedTitle:', 'collapse:']) {
      expect(zh).toContain(key)
      expect(en).toContain(key)
    }
  })
})
