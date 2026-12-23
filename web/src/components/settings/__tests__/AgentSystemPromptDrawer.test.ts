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
          agentSystemPrompt: 'System Prompt',
          agentSystemPromptDesc: 'Custom system prompt',
          agentSystemPromptNote: 'May not apply mid-session',
          agentSystemPromptWarning: 'Do not override safety rules',
          agentAppManagedDesc: 'Owned by the app',
        },
      },
    },
  },
})

import AgentSystemPromptDrawer from '@/components/settings/AgentSystemPromptDrawer.vue'

function mountDrawer(overrides: Record<string, unknown> = {}) {
  return mount(AgentSystemPromptDrawer, {
    props: { open: true, agent: { id: 'a1', customSystemPrompt: 'be brief', ...overrides } },
    global: { plugins: [i18n] },
  })
}

function textarea(): HTMLTextAreaElement {
  return document.body.querySelector('[data-role="agent-system-prompt-input"]') as HTMLTextAreaElement
}

describe('AgentSystemPromptDrawer', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    document.body.querySelectorAll('.bs-overlay').forEach((el) => el.remove())
  })

  it('loads the stored prompt into the field', () => {
    mountDrawer()
    expect(textarea().value).toBe('be brief')
  })

  // The caveat is about WHEN an edit takes effect, so it must be readable in
  // the sheet where the prompt is written.
  it('carries the mid-session caveat and the safety warning', () => {
    mountDrawer()
    const text = document.body.textContent || ''
    expect(text).toContain('May not apply mid-session')
    expect(text).toContain('Do not override safety rules')
  })

  it('saves the edited prompt and closes', async () => {
    const w = mountDrawer()
    const field = textarea()
    field.value = 'be very brief'
    field.dispatchEvent(new Event('input'))
    await flushPromises()

    const save = document.body.querySelector('[data-action="system-prompt-save"]') as HTMLButtonElement
    save.click()
    await flushPromises()

    expect(mockPatchAgentField).toHaveBeenCalledWith('a1', 'custom_system_prompt', 'be very brief')
    expect(w.emitted('close')).toBeTruthy()
  })

  it('leaves the save button inert while nothing changed', () => {
    mountDrawer()
    const save = document.body.querySelector('[data-action="system-prompt-save"]') as HTMLButtonElement
    expect(save.disabled).toBe(true)
  })

  // An app-provided agent's persona is owned by the app: the text is readable
  // but not editable, and there is no save button to offer.
  it('is read-only for an app-provided agent', () => {
    mountDrawer({ sourceApp: 'app-1' })
    expect(textarea().readOnly).toBe(true)
    expect(document.body.querySelector('[data-action="system-prompt-save"]')).toBeNull()
    expect(document.body.textContent).toContain('Owned by the app')
  })
})
