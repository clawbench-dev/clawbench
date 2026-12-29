import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (k: string) => k }),
}))

const setLocalConfigMock = vi.hoisted(() => vi.fn())
const localConfig = vi.hoisted(() => ({ sessionSortMode: 'recent', sessionSortEmptyLast: true }))
vi.mock('@/composables/useSettingsConfig', () => ({
  localConfig,
  setLocalConfig: setLocalConfigMock,
}))

import SessionListFooter from '@/components/session/SessionListFooter.vue'

function mountFooter(props: Record<string, unknown> = {}) {
  return mount(SessionListFooter, { props: { modelValue: 'global', ...props }, attachTo: document.body })
}

describe('SessionListFooter', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    localConfig.sessionSortMode = 'recent'
    localConfig.sessionSortEmptyLast = true
    document.body.innerHTML = ''
  })

  it('renders the scope switch and the sort button showing the current mode', () => {
    const wrapper = mountFooter()
    expect(wrapper.find('.session-scope-switch').exists()).toBe(true)
    const btn = wrapper.find('[data-role="session-sort-btn"]')
    expect(btn.exists()).toBe(true)
    expect(btn.text()).toContain('session.sortRecent')
    wrapper.unmount()
  })

  it('passes the scope switch through to the host', async () => {
    const wrapper = mountFooter({ modelValue: 'project' })
    await wrapper.find('[data-scope="global"]').trigger('click')
    expect(wrapper.emitted('update:modelValue')?.at(-1)).toEqual(['global'])
    wrapper.unmount()
  })

  it('opens the sort menu and lists the three modes plus the empty-last toggle', async () => {
    const wrapper = mountFooter()
    await wrapper.find('[data-role="session-sort-btn"]').trigger('click')
    await nextTick()
    const items = document.querySelectorAll('[data-sort-mode]')
    expect(items.length).toBe(4)
    expect(document.querySelector('[data-sort-mode="recent"]')?.getAttribute('aria-checked')).toBe('true')
    expect(document.querySelector('[data-sort-mode="empty-last"]')?.getAttribute('aria-checked')).toBe('true')
    wrapper.unmount()
  })

  it('saves the picked mode', async () => {
    const wrapper = mountFooter()
    await wrapper.find('[data-role="session-sort-btn"]').trigger('click')
    await nextTick()
    ;(document.querySelector('[data-sort-mode="created"]') as HTMLElement).click()
    expect(setLocalConfigMock).toHaveBeenCalledWith('sessionSortMode', 'created')
    wrapper.unmount()
  })

  it('toggles the empty-last switch', async () => {
    const wrapper = mountFooter()
    await wrapper.find('[data-role="session-sort-btn"]').trigger('click')
    await nextTick()
    ;(document.querySelector('[data-sort-mode="empty-last"]') as HTMLElement).click()
    expect(setLocalConfigMock).toHaveBeenCalledWith('sessionSortEmptyLast', false)
    wrapper.unmount()
  })
})
