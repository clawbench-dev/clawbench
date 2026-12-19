import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

const { mockPatchAgentField } = vi.hoisted(() => ({
  mockPatchAgentField: vi.fn().mockResolvedValue(undefined),
}))

vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({ patchAgentField: mockPatchAgentField }),
}))

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      common: { close: 'Close', done: 'Done' },
      chat: { sessionSetting: { on: 'On', off: 'Off' } },
      settings: {
        items: {
          agentConfigOptionsSection: 'Session defaults',
          agentConfigOptionsDesc: 'What this agent options default to',
          agentConfigOptionsEmpty: 'This agent has no configurable options',
          agentConfigOptionsCount: '{selected} of {total} set',
          agentConfigOptionUnset: "Follow the agent's own default",
        },
      },
    },
  },
})

import AgentConfigOptionsDrawer from '@/components/settings/AgentConfigOptionsDrawer.vue'

const options = [
  {
    configId: 'fast-mode', name: 'Fast mode', description: 'Faster replies',
    type: 'select', currentValueId: 'off',
    values: [{ id: 'off', name: 'Off' }, { id: 'on', name: 'On' }],
  },
  { configId: 'fast-toggle', name: 'Fast toggle', type: 'boolean', currentValueId: 'false' },
]

function mountDrawer(props: Record<string, unknown> = {}) {
  return mount(AgentConfigOptionsDrawer, {
    props: {
      open: true,
      options,
      picks: { 'fast-mode': 'on' },
      saving: false,
      ...props,
    },
    global: { plugins: [i18n] },
  })
}

describe('AgentConfigOptionsDrawer', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    document.body.querySelectorAll('.bs-overlay').forEach((el) => el.remove())
  })

  it('lists each option with its remembered default selected', () => {
    mountDrawer()
    const select = document.body.querySelector('[data-config-option="fast-mode"] select') as HTMLSelectElement
    expect(select).toBeTruthy()
    expect(select.value).toBe('on')
    // The empty option is "follow the agent's own default" (issue #746).
    expect([...select.options].map(o => o.value)).toEqual(['', 'off', 'on'])
  })

  // A boolean option is a tri-state select, not a switch: "no default
  // configured" must be expressible, otherwise saving pins the agent's OFF
  // forever with no way back.
  it('renders a boolean option as a tri-state select', () => {
    mountDrawer({ picks: {} })
    const select = document.body.querySelector('[data-config-option="fast-toggle"] select') as HTMLSelectElement
    expect(select).toBeTruthy()
    expect([...select.options].map(o => o.value)).toEqual(['', 'true', 'false'])
    expect([...select.options].map(o => o.textContent?.trim())).toEqual([
      "Follow the agent's own default", 'On', 'Off',
    ])
    expect(select.value).toBe('')
  })

  it('emits the changed id and value so the page can merge them', async () => {
    const w = mountDrawer({ picks: {} })
    const select = document.body.querySelector('[data-config-option="fast-toggle"] select') as HTMLSelectElement
    select.value = 'true'
    select.dispatchEvent(new Event('change'))
    await flushPromises()

    expect(w.emitted('set')).toEqual([['fast-toggle', 'true']])
  })

  it('says so when the agent declares no options', () => {
    mountDrawer({ options: [] })
    expect(document.body.textContent).toContain('This agent has no configurable options')
  })
})
