import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import SkillsSetting from '@/components/settings/SkillsSetting.vue'

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

const setServerValue = vi.fn(async () => ({ needsRestart: false, changedColdFields: [], warnings: [] }))

vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({
    setServerValue: (...a: unknown[]) => setServerValue(...(a as [])),
  }),
}))

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      settings: {
        items: {
          skillsProjectAutoInject: 'Inject project skills',
          skillsProjectAutoInjectDesc: 'desc',
        },
      },
    },
  },
})

function skillsResponse(projectAutoInject = false) {
  return {
    ok: true,
    json: async () => ({
      project_auto_inject: projectAutoInject,
      dirs: [],
      refresh_hours: 6,
      last_sync_at: 0,
      repos: [],
      skills: [],
    }),
  } as unknown as Response
}

// The card renders a SettingsItem switch; stub it down to a real checkbox so the
// test drives the same event the component listens for.
function mountCard() {
  return mount(SkillsSetting, {
    props: { description: 'desc' },
    global: {
      plugins: [i18n],
      stubs: {
        SettingsItem: {
          props: ['modelValue', 'label'],
          emits: ['update:modelValue'],
          // No TS casts here: this is a runtime-compiled template string, so a
          // type assertion is a syntax error (the real component is SFC-compiled).
          template: `<label class="settings-item">{{ label }}
            <input class="sw" type="checkbox" :checked="modelValue"
                   @change="$emit('update:modelValue', $event.target.checked)" />
          </label>`,
        },
      },
    },
  })
}

describe('SkillsSetting (project skills switch)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse()))
  })

  it('reflects the configured project_auto_inject state', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse(true)))
    const wrapper = mountCard()
    await flushPromises()

    expect((wrapper.find('.sw').element as HTMLInputElement).checked).toBe(true)
  })

  it('persists a toggle to skills.project_auto_inject', async () => {
    const wrapper = mountCard()
    await flushPromises()

    await wrapper.find('.sw').setValue(true)
    await flushPromises()

    expect(setServerValue).toHaveBeenCalledWith('skills.project_auto_inject', true)
  })

  // Automatic injection of global skills is configured per agent now, so this
  // card must not offer a master switch for it (it would be a control with no
  // effect). Only the project switch remains.
  it('renders exactly one switch and no directory or repo controls', async () => {
    const wrapper = mountCard()
    await flushPromises()

    expect(wrapper.findAll('input.sw')).toHaveLength(1)
    expect(wrapper.find('.skills-dir').exists()).toBe(false)
    expect(wrapper.find('.skills-repo').exists()).toBe(false)
    expect(wrapper.find('.skills-sync').exists()).toBe(false)
  })
})
