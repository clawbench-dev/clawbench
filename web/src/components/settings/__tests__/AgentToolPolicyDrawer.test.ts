import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      common: { close: 'Close', done: 'Done' },
      settings: {
        items: {
          toolPolicySection: 'Tool permissions',
          agentToolPolicyRowDesc: 'What this agent may read, write and run',
          agentToolPolicyCount: '{count} capabilities granted',
          toolPolicyIntro: 'Intro',
          toolPolicyRead: 'Read files',
          toolPolicyWrite: 'Write files',
          toolPolicyExec: 'Run commands',
          toolPolicyNoTools: 'No tools',
          toolPolicyOutside: 'Outside',
          toolPolicyMaxRounds: 'Rounds',
          projectContextRead: 'Read AGENTS.md',
        },
      },
    },
  },
})

vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({ patchAgentField: vi.fn() }),
}))

vi.mock('@/composables/useAgents', () => ({
  CAP_FS_READ: 'fs.read',
  CAP_FS_WRITE: 'fs.write',
  CAP_EXEC: 'exec',
}))

import AgentToolPolicyDrawer from '@/components/settings/AgentToolPolicyDrawer.vue'

function mountDrawer(allow: string[]) {
  return mount(AgentToolPolicyDrawer, {
    props: { open: true, agent: { id: 'builtin', toolPolicy: { allow } } },
    global: { plugins: [i18n] },
  })
}

function countText(allow: string[]): string {
  // BottomSheet teleports its content to <body>, so the footer count rides on
  // the shared capability shell's props rather than in the wrapper's own text.
  const w = mountDrawer(allow)
  return String(w.findComponent({ name: 'AgentCapabilityDrawer' }).props('countText'))
}

describe('AgentToolPolicyDrawer', () => {
  it('hands the grant editor the agent it edits', () => {
    const w = mountDrawer(['fs.read'])
    // The sheet is a shell: the nine controls are still the one
    // AgentToolPolicySection the page used to render inline.
    const section = w.findComponent({ name: 'AgentToolPolicySection' })
    expect(section.exists()).toBe(true)
    expect(section.props('agent')).toEqual({ id: 'builtin', toolPolicy: { allow: ['fs.read'] } })
  })

  // The footer count reads the same closure the tick boxes do: exec implies
  // write, write implies read.
  it('counts the closure, not the raw list', () => {
    expect(countText(['exec'])).toContain('3 capabilities granted')
  })

  it('counts read-only as one capability', () => {
    expect(countText(['fs.read'])).toContain('1 capabilities granted')
  })
})
