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
      common: { cancel: 'Cancel', save: 'Save', close: 'Close' },
      settings: {
        saveFailed: 'Save failed',
        items: {
          agentDelegationModels: 'Delegation models',
          agentDelegationModelsDesc: 'Models sub-tasks can run on',
          agentDelegationModelsCount: '{n} configured',
          agentDelegationModelsEmpty: 'No delegation model yet',
          agentDelegationModelPick: 'Model',
          agentDelegationModelPrompt: 'When to use it',
          agentDelegationModelPromptPlaceholder: 'e.g. broad read-only searches',
          agentDelegationModelAdd: 'Add',
          agentDelegationModelRemove: 'Remove',
          agentDelegationModelIncomplete: 'No condition written; not active yet',
          agentDelegationModelIncompleteModel: 'No model picked; not active yet',
          agentDelegationModelsHint: 'Not booked into usage statistics',
        },
      },
    },
  },
})

import AgentDelegationModelsDrawer from '@/components/settings/AgentDelegationModelsDrawer.vue'

function mountDrawer(agent: Record<string, unknown> = {}) {
  return mount(AgentDelegationModelsDrawer, {
    props: {
      open: true,
      agent: {
        id: 'a1',
        delegationModels: [],
        providerModels: [
          { id: 'p1:cheap', name: 'cheap' },
          { id: 'p2:strong', name: 'strong' },
        ],
        ...agent,
      },
    },
    global: { plugins: [i18n] },
  })
}

describe('AgentDelegationModelsDrawer', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    document.body.querySelectorAll('.bs-overlay').forEach((el) => el.remove())
  })

  it('shows the empty state when nothing is configured', () => {
    mountDrawer()
    expect(document.body.textContent).toContain('No delegation model yet')
  })

  it('loads the stored entries into the editor', () => {
    mountDrawer({ delegationModels: [{ model: 'p1:cheap', prompt: 'broad searches' }] })
    const select = document.body.querySelector('[data-entry="0"] select') as HTMLSelectElement
    const prompt = document.body.querySelector('[data-entry="0"] textarea') as HTMLTextAreaElement
    expect(select.value).toBe('p1:cheap')
    expect(prompt.value).toBe('broad searches')
  })

  it('flags a half-filled entry as not active', async () => {
    mountDrawer()
    const add = document.body.querySelector('[data-action="delegation-model-add"]') as HTMLButtonElement
    add.click()
    await flushPromises()
    expect(document.body.textContent).toContain('No model picked; not active yet')

    const select = document.body.querySelector('[data-entry="0"] select') as HTMLSelectElement
    select.value = 'p1:cheap'
    select.dispatchEvent(new Event('change'))
    await flushPromises()
    expect(document.body.textContent).toContain('No condition written; not active yet')
  })

  it('saves the trimmed list and closes', async () => {
    const w = mountDrawer({ delegationModels: [{ model: 'p1:cheap', prompt: ' broad searches ' }] })
    const prompt = document.body.querySelector('[data-entry="0"] textarea') as HTMLTextAreaElement
    prompt.value = '  broad searches  '
    prompt.dispatchEvent(new Event('input'))
    await flushPromises()

    const save = document.body.querySelector('[data-action="delegation-models-save"]') as HTMLButtonElement
    save.click()
    await flushPromises()

    expect(mockPatchAgentField).toHaveBeenCalledWith('a1', 'delegation_models', [
      { model: 'p1:cheap', prompt: 'broad searches' },
    ])
    expect(w.emitted('close')).toBeTruthy()
  })

  it('adds and removes entries', async () => {
    mountDrawer({ delegationModels: [{ model: 'p1:cheap', prompt: 'x' }] })
    const add = document.body.querySelector('[data-action="delegation-model-add"]') as HTMLButtonElement
    add.click()
    await flushPromises()
    expect(document.body.querySelectorAll('[data-entry]').length).toBe(2)

    const remove = document.body.querySelector('[data-entry="0"] button') as HTMLButtonElement
    remove.click()
    await flushPromises()
    expect(document.body.querySelectorAll('[data-entry]').length).toBe(1)
  })
})
