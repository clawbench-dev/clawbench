import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

const { mockPatchAgentField, mockApiPost } = vi.hoisted(() => ({
  mockPatchAgentField: vi.fn().mockResolvedValue(undefined),
  mockApiPost: vi.fn().mockResolvedValue({ ok: true, latencyMs: 12 }),
}))

vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({ patchAgentField: mockPatchAgentField }),
}))
vi.mock('@/utils/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/utils/api')>()
  return { ...actual, apiPost: (...args: unknown[]) => mockApiPost(...args) }
})

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      common: { cancel: 'Cancel', save: 'Save', close: 'Close' },
      chat: {
        sessionSetting: {
          searchPlaceholder: 'Search models',
          noSearchResults: 'No results',
        },
      },
      settings: {
        saveFailed: 'Save failed',
        items: {
          agentDelegationModels: 'Delegation models',
          agentDelegationModelsDesc: 'Models sub-tasks can run on',
          agentDelegationModelsCount: '{n} configured',
          agentDelegationModelsEmpty: 'No delegation model yet',
          agentDelegationModelPick: 'Model',
          agentDelegationModelPickTitle: 'Pick a delegation model',
          agentDelegationModelPrompt: 'When to use it',
          agentDelegationModelThinkingEffort: 'Thinking effort',
          providerTestConn: 'Test connection',
          providerTestingConn: 'Testing…',
          providerTestFailed: 'Connection failed',
          providerModelTestOk: '{model} · {ms} ms',
          providerModelTestFail: '{model}: {reason}',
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
          { id: 'p1:cheap', name: 'cheap', provider: 'P1' },
          { id: 'p2:strong', name: 'strong', provider: 'P2' },
        ],
        ...agent,
      },
    },
    global: { plugins: [i18n] },
  })
}

async function testEntry(idx: number) {
  const btn = document.body.querySelector(`[data-entry="${idx}"] [data-action="delegation-model-test"]`) as HTMLButtonElement
  btn.click()
  await flushPromises()
}

/** The two BottomSheets both teleport to body; the picker rows carry data-model-id. */
function pickerRow(id: string): HTMLButtonElement | null {
  return document.body.querySelector(`[data-model-id="${id}"]`) as HTMLButtonElement | null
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
    const prompt = document.body.querySelector('[data-entry="0"] textarea') as HTMLTextAreaElement
    expect(prompt.value).toBe('broad searches')
    // The model row renders the shared ModelRow, with the provider scope stripped.
    expect(document.body.querySelector('[data-entry="0"] .model-row')).toBeTruthy()
    expect(document.body.querySelector('[data-entry="0"]')!.textContent).toContain('cheap')
    expect(document.body.querySelector('[data-entry="0"]')!.textContent).not.toContain('p1:')
  })

  it('picks a model from the shared picker sheet instead of a native select', async () => {
    mountDrawer()
    const add = document.body.querySelector('[data-action="delegation-model-add"]') as HTMLButtonElement
    add.click()
    await flushPromises()
    expect(document.body.querySelector('[data-entry="0"] select')).toBeNull()

    const pick = document.body.querySelector('[data-entry="0"] [data-action="delegation-model-pick"]') as HTMLButtonElement
    pick.click()
    await flushPromises()

    const row = pickerRow('p1:cheap')
    expect(row).toBeTruthy()
    row!.click()
    await flushPromises()

    expect(document.body.querySelector('[data-entry="0"]')!.textContent).toContain('cheap')
    expect(document.body.textContent).toContain('No condition written; not active yet')
  })

  it('flags a half-filled entry as not active', async () => {
    mountDrawer()
    const add = document.body.querySelector('[data-action="delegation-model-add"]') as HTMLButtonElement
    add.click()
    await flushPromises()
    expect(document.body.textContent).toContain('No model picked; not active yet')
  })

  it('saves the trimmed list and closes (no test required)', async () => {
    const w = mountDrawer({ delegationModels: [{ model: 'p1:cheap', prompt: ' broad searches ' }] })
    const prompt = document.body.querySelector('[data-entry="0"] textarea') as HTMLTextAreaElement
    prompt.value = '  broad searches  '
    prompt.dispatchEvent(new Event('input'))
    await flushPromises()

    const save = document.body.querySelector('[data-action="delegation-models-save"]') as HTMLButtonElement
    expect(save.disabled).toBe(false)
    save.click()
    await flushPromises()

    expect(mockPatchAgentField).toHaveBeenCalledWith('a1', 'delegation_models', [
      { model: 'p1:cheap', prompt: 'broad searches', thinkingEffort: '' },
    ])
    expect(w.emitted('close')).toBeTruthy()
  })

  it('picks a thinking effort per entry and saves it', async () => {
    const w = mountDrawer({ delegationModels: [{ model: 'p1:cheap', prompt: 'broad searches' }] })
    const high = document.body.querySelector('[data-entry="0"] [data-effort="high"]') as HTMLButtonElement
    expect(high).toBeTruthy()
    high.click()
    await flushPromises()

    const save = document.body.querySelector('[data-action="delegation-models-save"]') as HTMLButtonElement
    save.click()
    await flushPromises()

    expect(mockPatchAgentField).toHaveBeenCalledWith('a1', 'delegation_models', [
      { model: 'p1:cheap', prompt: 'broad searches', thinkingEffort: 'high' },
    ])
    expect(w.emitted('close')).toBeTruthy()
  })

  it('loads a stored thinking effort and treats empty as auto', () => {
    mountDrawer({ delegationModels: [{ model: 'p1:cheap', prompt: 'x', thinkingEffort: 'low' }] })
    const active = document.body.querySelector('[data-entry="0"] .seg-btn.active') as HTMLButtonElement
    expect(active?.dataset.effort).toBe('low')
  })

  it('a failed test only shows why — it does not block saving', async () => {
    mockApiPost.mockResolvedValueOnce({ ok: false, error: 'boom' })
    mountDrawer({ delegationModels: [{ model: 'p1:cheap', prompt: 'broad searches' }] })
    await testEntry(0)
    expect(document.body.textContent).toContain('boom')
    const save = document.body.querySelector('[data-action="delegation-models-save"]') as HTMLButtonElement
    expect(save.disabled).toBe(false)
  })

  it('each entry has its own test button inside its card, and only that entry is tested', async () => {
    mountDrawer({
      delegationModels: [
        { model: 'p1:cheap', prompt: 'a' },
        { model: 'p2:strong', prompt: 'b' },
      ],
    })
    const testBtns = document.body.querySelectorAll('[data-entry] [data-action="delegation-model-test"]')
    expect(testBtns.length).toBe(2)
    await testEntry(1)
    expect(mockApiPost).toHaveBeenCalledTimes(1)
    expect(mockApiPost).toHaveBeenCalledWith(
      '/api/providers/test',
      { id: 2, model: 'strong' },
      expect.objectContaining({ timeoutMs: 45_000 }),
    )
    // The verdict stays in the entry that was tested.
    expect(document.body.querySelector('[data-entry="1"]')!.textContent).toContain('strong')
    expect(document.body.querySelector('[data-entry="0"] .delegation-entry__test-result')).toBeNull()
  })

  it('the test and remove actions are shared icon buttons (no text labels)', () => {
    mountDrawer({ delegationModels: [{ model: 'p1:cheap', prompt: 'x' }] })
    const entry = document.body.querySelector('[data-entry="0"]')!
    const testBtn = entry.querySelector('[data-action="delegation-model-test"]') as HTMLButtonElement
    const removeBtn = entry.querySelector('button[aria-label="Remove"]') as HTMLButtonElement
    expect(testBtn.className).toContain('icon-btn')
    expect(testBtn.textContent?.trim()).toBe('')
    expect(testBtn.getAttribute('title')).toBeTruthy()
    expect(removeBtn.className).toContain('icon-btn')
    expect(removeBtn.className).toContain('icon-btn--danger')
    expect(removeBtn.textContent?.trim()).toBe('')
  })

  it('drops the verdict when the model changes', async () => {
    mountDrawer({ delegationModels: [{ model: 'p1:cheap', prompt: 'x' }] })
    await testEntry(0)
    expect(document.body.querySelector('[data-entry="0"] .delegation-entry__test-result')).not.toBeNull()

    const pick = document.body.querySelector('[data-entry="0"] [data-action="delegation-model-pick"]') as HTMLButtonElement
    pick.click()
    await flushPromises()
    ;(document.body.querySelector('[data-model-id="p2:strong"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(document.body.querySelector('[data-entry="0"] .delegation-entry__test-result')).toBeNull()
  })

  it('adds and removes entries', async () => {
    mountDrawer({ delegationModels: [{ model: 'p1:cheap', prompt: 'x' }] })
    const add = document.body.querySelector('[data-action="delegation-model-add"]') as HTMLButtonElement
    add.click()
    await flushPromises()
    expect(document.body.querySelectorAll('[data-entry]').length).toBe(2)

    const remove = document.body.querySelector('[data-entry="0"] button[aria-label="Remove"]') as HTMLButtonElement
    remove.click()
    await flushPromises()
    expect(document.body.querySelectorAll('[data-entry]').length).toBe(1)
  })
})
