import { describe, it, expect, vi } from 'vitest'

vi.mock('@/composables/useLocale', () => ({ gt: (k: string) => k }))

import { modeDisplayName, effortDisplayName } from '@/utils/optionDisplay'

/**
 * 每个智能体实际上报的模式（取自真实的 ACP 握手结果）。
 *
 * 这份数据是"同一智能体内名字不重复"这条规则的作用对象：加一个新模式、
 * 或改一条翻译，只要让同一个下拉里出现两个一样的名字，下面的检查就会红。
 * 数据过时了也要更新——它是断言的一部分，不是装饰。
 */
const REPORTED_MODES: Record<string, Array<{ id: string; name: string; level?: string }>> = {
  claude: [
    { id: 'default', name: 'Manual', level: 'askFirst' },
    { id: 'acceptEdits', name: 'Accept edits', level: 'autoEdit' },
    { id: 'plan', name: 'Plan', level: 'readOnly' },
    { id: 'auto', name: 'Auto', level: 'auto' },
    { id: 'bypassPermissions', name: 'Bypass permissions', level: 'bypass' },
  ],
  codebuddy: [
    { id: 'default', name: 'Always Ask', level: 'askFirst' },
    { id: 'acceptEdits', name: 'Accept Edits', level: 'autoEdit' },
    { id: 'plan', name: 'Plan', level: 'readOnly' },
    { id: 'dontAsk', name: "Don't Ask", level: 'dontAsk' },
    { id: 'bypassPermissions', name: 'Bypass Permissions', level: 'bypass' },
    { id: 'fullAccess', name: 'Full Access', level: 'unrestricted' },
  ],
  codex: [
    { id: 'read-only', name: 'Read-only', level: 'readOnly' },
    { id: 'workspace-write', name: 'Workspace access', level: 'autoEdit' },
    { id: 'agent', name: 'Auto review', level: 'autoReview' },
    { id: 'agent-full-access', name: 'Full access', level: 'fullAccess' },
  ],
  commandcode: [
    { id: 'default', name: 'Standard', level: 'askFirst' },
    { id: 'auto-accept', name: 'Accept Edits', level: 'autoEdit' },
    { id: 'plan', name: 'Plan', level: 'readOnly' },
    { id: 'dont-ask', name: "Don't Ask", level: 'dontAsk' },
    { id: 'bypass', name: 'Bypass Permissions', level: 'bypass' },
  ],
  qoder: [
    { id: 'default', name: 'Default', level: 'askFirst' },
    { id: 'acceptEdits', name: 'Accept Edits', level: 'autoEdit' },
    { id: 'bypassPermissions', name: 'Bypass Permissions', level: 'bypass' },
    { id: 'plan', name: 'Plan', level: 'readOnly' },
  ],
  hermes: [
    { id: 'default', name: 'Default', level: 'askFirst' },
    { id: 'accept_edits', name: 'Accept Edits', level: 'autoEdit' },
    { id: 'dont_ask', name: "Don't Ask", level: 'dontAsk' },
  ],
  cursor: [
    { id: 'agent', name: 'Agent', level: 'askFirst' },
    { id: 'plan', name: 'Plan', level: 'readOnly' },
    { id: 'ask', name: 'Ask', level: 'ask' },
  ],
  zcode: [
    { id: 'plan', name: 'Plan', level: 'readOnly' },
    { id: 'build', name: 'Build', level: 'autoEdit' },
    { id: 'edit', name: 'Edit', level: 'askFirst' },
    { id: 'guarded', name: 'Guarded', level: 'guarded' },
    { id: 'yolo', name: 'Yolo', level: 'fullAccess' },
  ],
  opencode: [
    { id: 'build', name: 'Build', level: 'autoEdit' },
    { id: 'plan', name: 'Plan', level: 'readOnly' },
  ],
  mimo: [
    { id: 'build', name: 'build', level: 'autoEdit' },
    { id: 'plan', name: 'plan', level: 'readOnly' },
    { id: 'compose', name: 'compose', level: 'compose' },
  ],
  doubao: [
    { id: 'default', name: 'Default', level: 'askFirst' },
    { id: 'plan', name: 'Plan', level: 'readOnly' },
    { id: 'bypass_permissions', name: 'Bypass approvals', level: 'bypass' },
  ],
  kimi: [{ id: 'default', name: 'Default', level: 'askFirst' }],
  builtin: [
    { id: 'read', name: 'Read only', level: 'readOnly' },
    { id: 'write', name: 'Write', level: 'askFirst' },
    { id: 'full', name: 'Full', level: 'fullAccess' },
  ],
}

/**
 * 每个后端实际会提供的思考强度（静态声明的，加上 ACP 实测上报的）。
 *
 * 与模式那份同理：同一个智能体的强度下拉里出现两行一样的名字，用户无从选择。
 */
const REPORTED_EFFORTS: Record<string, Array<{ id: string; name: string; level?: string }>> = {
  claude: [
    { id: 'low', name: 'Low', level: 'low' },
    { id: 'medium', name: 'Medium', level: 'medium' },
    { id: 'high', name: 'High', level: 'high' },
    { id: 'xhigh', name: 'XHigh', level: 'xhigh' },
    { id: 'max', name: 'Max', level: 'max' },
  ],
  cline: [
    { id: 'none', name: 'None', level: 'off' },
    { id: 'low', name: 'Low', level: 'low' },
    { id: 'medium', name: 'Medium', level: 'medium' },
    { id: 'high', name: 'High', level: 'high' },
    { id: 'xhigh', name: 'Extra high', level: 'xhigh' },
  ],
  grok: [
    { id: 'none', name: 'None', level: 'off' },
    { id: 'minimal', name: 'Minimal', level: 'minimal' },
    { id: 'low', name: 'Low', level: 'low' },
    { id: 'medium', name: 'Medium', level: 'medium' },
    { id: 'high', name: 'High', level: 'high' },
    { id: 'xhigh', name: 'Extra high', level: 'xhigh' },
    { id: 'max', name: 'Max', level: 'max' },
  ],
  kimi: [
    { id: 'off', name: 'Off', level: 'off' },
    { id: 'on', name: 'On', level: 'on' },
  ],
  pi: [
    { id: 'off', name: 'Off', level: 'off' },
    { id: 'minimal', name: 'Minimal', level: 'minimal' },
    { id: 'low', name: 'Low', level: 'low' },
    { id: 'medium', name: 'Medium', level: 'medium' },
    { id: 'high', name: 'High', level: 'high' },
    { id: 'xhigh', name: 'Extra high', level: 'xhigh' },
  ],
  omp: [
    { id: 'off', name: 'Off', level: 'off' },
    { id: 'auto', name: 'Auto', level: 'auto' },
    { id: 'low', name: 'Low', level: 'low' },
    { id: 'medium', name: 'Medium', level: 'medium' },
    { id: 'high', name: 'High', level: 'high' },
  ],
  builtin: [
    { id: 'auto', name: 'Auto', level: 'auto' },
    { id: 'low', name: 'Low', level: 'low' },
    { id: 'medium', name: 'Medium', level: 'medium' },
    { id: 'high', name: 'High', level: 'high' },
  ],
  openclaw: [
    { id: 'off', name: 'Off', level: 'off' },
    { id: 'minimal', name: 'Minimal', level: 'minimal' },
    { id: 'low', name: 'Low', level: 'low' },
    { id: 'medium', name: 'Medium', level: 'medium' },
    { id: 'high', name: 'High', level: 'high' },
    { id: 'adaptive', name: 'Adaptive', level: 'adaptive' },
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

describe('同一智能体内的思考强度名必须互不相同', () => {
  for (const [agentID, levels] of Object.entries(REPORTED_EFFORTS)) {
    it(`${agentID} 没有两个强度叫同一个名字`, () => {
      const seen = new Map<string, string[]>()
      for (const l of levels) {
        const label = effortDisplayName(l)
        seen.set(label, [...(seen.get(label) ?? []), `${l.name}(${l.id})`])
      }
      const dupes = [...seen.entries()].filter(([, who]) => who.length > 1)
      expect(dupes.map(([label, who]) => `${label} <- ${who.join(' / ')}`)).toEqual([])
    })
  }

  it('每个强度都有名字，没有一条退回英文原文', () => {
    const untranslated: string[] = []
    for (const [agentID, levels] of Object.entries(REPORTED_EFFORTS)) {
      for (const l of levels) {
        if (effortDisplayName(l) === l.name) {
          untranslated.push(`${agentID}: ${l.name}(${l.id})`)
        }
      }
    }
    expect(untranslated).toEqual([])
  })
})
