import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { ref } from 'vue'
import AppCenterSetting from '@/components/settings/AppCenterSetting.vue'
import type { HostApp } from '@/composables/useHostApps'

/**
 * 设置页只做三件事：列出可上栏的应用（坏掉的除外）、给出种类文案、把开关写进
 * 本机偏好。这三件事都在脚本里，模板只是把它们摆出来。
 */

const apps = ref<HostApp[]>([])
const hidden = ref<Record<string, boolean>>({})
const setHidden = vi.fn((id: string, v: boolean) => {
  hidden.value = { ...hidden.value, [id]: v }
})
const loadHostApps = vi.fn(async () => {})

vi.mock('@/composables/useHostApps', () => ({
  useHostApps: () => ({
    apps,
    isHidden: (id: string) => hidden.value[id] === true,
    setHidden,
  }),
  loadHostApps: () => loadHostApps(),
}))

vi.mock('@/components/settings/SettingsCard.vue', () => ({
  default: {
    name: 'SettingsCard',
    props: ['title', 'description'],
    template: '<section class="card-stub"><slot /></section>',
  },
}))

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      hostApps: {
        kindHosted: 'Has a backend',
        kindFrontend: 'Frontend only',
        appCenterHidden: 'Hidden from the sidebar',
      },
      settings: { items: { appCenterDock: 'Show in the sidebar', appCenterDockDesc: 'Which apps appear' } },
    },
  },
})

function app(id: string, kind: HostApp['kind'], broken = false): HostApp {
  return {
    id,
    name: id,
    kind,
    broken,
    runtime: { appId: id, state: 'stopped' },
  } as HostApp
}

function mountCard() {
  return mount(AppCenterSetting, { global: { plugins: [i18n] } })
}

describe('AppCenterSetting', () => {
  beforeEach(() => {
    apps.value = []
    hidden.value = {}
    setHidden.mockClear()
    loadHostApps.mockClear()
  })

  it('loads the list on mount so a direct visit is not empty', () => {
    mountCard()
    expect(loadHostApps).toHaveBeenCalledTimes(1)
  })

  it('lists only usable apps and labels each kind', () => {
    apps.value = [app('hosted-one', 'hosted'), app('broken-one', 'hosted', true)]
    const w = mountCard()
    expect(w.text()).toContain('hosted-one')
    expect(w.text()).not.toContain('broken-one')
    expect(w.text()).toContain('Has a backend')
  })

  it('labels a frontend-only app differently', () => {
    apps.value = [app('lite', 'frontend')]
    const w = mountCard()
    expect(w.text()).toContain('Frontend only')
  })

  it('writes the inverse of the checkbox into the hidden preference', async () => {
    apps.value = [app('hosted-one', 'hosted')]
    const w = mountCard()
    const box = w.find('input[type="checkbox"]')
    expect(box.exists()).toBe(true)
    await box.setValue(false)
    expect(setHidden).toHaveBeenCalledWith('hosted-one', true)
  })
})
