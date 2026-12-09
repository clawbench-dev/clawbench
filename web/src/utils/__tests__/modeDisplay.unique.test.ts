import { describe, it, expect, vi } from 'vitest'

vi.mock('@/composables/useLocale', () => ({ gt: (k: string) => k }))

import { modeDisplayName } from '@/utils/modeDisplay'

/**
 * 每个智能体实际上报的模式（取自真实的 ACP 握手结果）。
 *
 * 这份数据是"同一智能体内名字不重复"这条规则的作用对象：加一个新模式、
 * 或改一条翻译，只要让同一个下拉里出现两个一样的名字，下面的检查就会红。
 * 数据过时了也要更新——它是断言的一部分，不是装饰。
 */
const REPORTED_MODES: Record<string, Array<{ id: string; name: string; tier?: number }>> = {
  claude: [
    { id: 'default', name: 'Manual', tier: 2 },
    { id: 'acceptEdits', name: 'Accept edits', tier: 3 },
    { id: 'plan', name: 'Plan', tier: 1 },
    { id: 'auto', name: 'Auto' },
    { id: 'bypassPermissions', name: 'Bypass permissions', tier: 4 },
  ],
  codebuddy: [
    { id: 'default', name: 'Always Ask', tier: 2 },
    { id: 'acceptEdits', name: 'Accept Edits', tier: 3 },
    { id: 'plan', name: 'Plan', tier: 1 },
    { id: 'auto', name: 'Auto' },
    { id: 'dontAsk', name: "Don't Ask", tier: 4 },
    { id: 'bypassPermissions', name: 'Bypass Permissions', tier: 4 },
    { id: 'fullAccess', name: 'Full Access', tier: 4 },
  ],
  codex: [
    { id: 'read-only', name: 'Read-only', tier: 1 },
    { id: 'workspace-write', name: 'Workspace access', tier: 3 },
    { id: 'agent', name: 'Auto review' },
    { id: 'agent-full-access', name: 'Full access', tier: 4 },
  ],
  commandcode: [
    { id: 'default', name: 'Standard', tier: 2 },
    { id: 'auto-accept', name: 'Accept Edits', tier: 3 },
    { id: 'plan', name: 'Plan', tier: 1 },
    { id: 'dont-ask', name: "Don't Ask", tier: 4 },
    { id: 'bypass', name: 'Bypass Permissions', tier: 4 },
  ],
  qoder: [
    { id: 'default', name: 'Default', tier: 2 },
    { id: 'acceptEdits', name: 'Accept Edits', tier: 3 },
    { id: 'bypassPermissions', name: 'Bypass Permissions', tier: 4 },
    { id: 'plan', name: 'Plan', tier: 1 },
  ],
  hermes: [
    { id: 'default', name: 'Default', tier: 2 },
    { id: 'accept_edits', name: 'Accept Edits', tier: 3 },
    { id: 'dont_ask', name: "Don't Ask", tier: 4 },
  ],
  cursor: [
    { id: 'agent', name: 'Agent', tier: 2 },
    { id: 'plan', name: 'Plan', tier: 1 },
    { id: 'ask', name: 'Ask' },
  ],
  zcode: [
    { id: 'plan', name: 'Plan', tier: 1 },
    { id: 'build', name: 'Build', tier: 3 },
    { id: 'edit', name: 'Edit', tier: 2 },
    { id: 'guarded', name: 'Guarded' },
    { id: 'yolo', name: 'Yolo', tier: 4 },
  ],
  opencode: [
    { id: 'build', name: 'Build', tier: 3 },
    { id: 'plan', name: 'Plan', tier: 1 },
  ],
  mimo: [
    { id: 'build', name: 'build', tier: 3 },
    { id: 'plan', name: 'plan', tier: 1 },
    { id: 'compose', name: 'compose' },
  ],
  doubao: [
    { id: 'default', name: 'Default', tier: 2 },
    { id: 'plan', name: 'Plan', tier: 1 },
    { id: 'bypass_permissions', name: 'Bypass approvals', tier: 4 },
  ],
  kimi: [{ id: 'default', name: 'Default', tier: 2 }],
  builtin: [
    { id: 'read', name: 'Read only', tier: 1 },
    { id: 'write', name: 'Write', tier: 2 },
    { id: 'full', name: 'Full', tier: 4 },
  ],
}

describe('同一智能体内的模式名必须互不相同', () => {
  for (const [agentID, modes] of Object.entries(REPORTED_MODES)) {
    it(`${agentID} 没有两个模式叫同一个名字`, () => {
      const seen = new Map<string, string[]>()
      for (const m of modes) {
        const label = modeDisplayName(m)
        seen.set(label, [...(seen.get(label) ?? []), `${m.name}(${m.id})`])
      }
      const dupes = [...seen.entries()].filter(([, who]) => who.length > 1)

      // 一个下拉里出现两个一模一样的选项，用户无从选择——这比显示英文更糟，
      // 因为英文至少还能看出是两个不同的东西。
      expect(dupes.map(([label, who]) => `${label} <- ${who.join(' / ')}`)).toEqual([])
    })
  }

  it('每个模式都有名字，没有一条退回英文原文', () => {
    // 已知上报的模式必须全部被覆盖。新模式先在上面加数据、再补翻译；
    // 这里红了说明有人加了后端模式却忘了给中文名。
    const untranslated: string[] = []
    for (const [agentID, modes] of Object.entries(REPORTED_MODES)) {
      for (const m of modes) {
        if (modeDisplayName(m) === m.name) {
          untranslated.push(`${agentID}: ${m.name}(${m.id})`)
        }
      }
    }
    expect(untranslated).toEqual([])
  })
})
