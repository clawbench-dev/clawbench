import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (k: string) => k }),
}))

const setLocalConfigMock = vi.hoisted(() => vi.fn())
const localConfig = vi.hoisted(() => ({ sessionSortMode: 'recent', sessionHideEmpty: false, sessionGroupByProject: true }))
vi.mock('@/composables/useSettingsConfig', () => ({
  localConfig,
  setLocalConfig: setLocalConfigMock,
}))

import SessionListFooter from '@/components/session/SessionListFooter.vue'
import { tagFilterTags, projectTagFilter, globalTagFilter, resetSessionTagFilterForTest } from '@/composables/useSessionTagFilter'

function mountFooter(props: Record<string, unknown> = {}) {
  return mount(SessionListFooter, { props: { modelValue: 'global', ...props }, attachTo: document.body })
}

describe('SessionListFooter', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    localConfig.sessionSortMode = 'recent'
    localConfig.sessionHideEmpty = false
    localConfig.sessionGroupByProject = true
    resetSessionTagFilterForTest()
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

  it('opens the sort menu and lists the three modes plus the hide-empty toggle', async () => {
    const wrapper = mountFooter({ modelValue: 'project' })
    await wrapper.find('[data-role="session-sort-btn"]').trigger('click')
    await nextTick()
    const items = document.querySelectorAll('[data-sort-mode]')
    expect(items.length).toBe(4)
    expect(document.querySelector('[data-sort-mode="recent"]')?.getAttribute('aria-checked')).toBe('true')
    expect(document.querySelector('[data-sort-mode="hide-empty"]')?.getAttribute('aria-checked')).toBe('false')
    expect(document.querySelector('[data-sort-mode="group-by-project"]')).toBeNull()
    wrapper.unmount()
  })

  it('offers the group-by-project toggle only in the global view', async () => {
    const wrapper = mountFooter({ modelValue: 'global' })
    await wrapper.find('[data-role="session-sort-btn"]').trigger('click')
    await nextTick()
    const toggle = document.querySelector('[data-sort-mode="group-by-project"]') as HTMLElement
    expect(toggle).not.toBeNull()
    expect(toggle.getAttribute('aria-checked')).toBe('true')
    toggle.click()
    expect(setLocalConfigMock).toHaveBeenCalledWith('sessionGroupByProject', false)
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

  it('toggles the hide-empty switch', async () => {
    const wrapper = mountFooter()
    await wrapper.find('[data-role="session-sort-btn"]').trigger('click')
    await nextTick()
    ;(document.querySelector('[data-sort-mode="hide-empty"]') as HTMLElement).click()
    expect(setLocalConfigMock).toHaveBeenCalledWith('sessionHideEmpty', true)
    wrapper.unmount()
  })

  describe('tag filter button', () => {
    it('is hidden while the scope has no tags in use', () => {
      const wrapper = mountFooter()
      expect(wrapper.find('[data-role="session-tag-filter-btn"]').exists()).toBe(false)
      wrapper.unmount()
    })

    it('appears next to the sort button once there are tags in use', () => {
      tagFilterTags.value = [{ name: 'bug', scope: 'project', count: 2 }]
      const wrapper = mountFooter()
      const filter = wrapper.find('[data-role="session-tag-filter-btn"]')
      expect(filter.exists()).toBe(true)
      // Same utility-button look as the sort button beside it.
      expect(filter.classes()).toContain('session-sort-btn')
      wrapper.unmount()
    })

    it('opens a menu listing the in-use tags as chips with their counts', async () => {
      tagFilterTags.value = [
        { name: 'bug', scope: 'project', count: 2 },
        { name: 'urgent', scope: 'global', count: 1 },
      ]
      const wrapper = mountFooter()
      await wrapper.find('[data-role="session-tag-filter-btn"]').trigger('click')
      await nextTick()

      const items = document.querySelectorAll('[data-tag-filter]')
      expect(items.length).toBe(2)
      expect(items[0].textContent).toContain('bug')
      expect(items[0].textContent).toContain('2')
      expect(items[0].getAttribute('aria-checked')).toBe('false')
      wrapper.unmount()
    })

    it('renders each option as a tag chip in the tag accent, like the session rows', async () => {
      // The user asked for the options to look like tags, not plain menu rows:
      // a chip per tag, coloured by the same hash palette the rows use, with no
      // leading check column (which is what pushed the labels to the right).
      tagFilterTags.value = [{ name: 'bug', scope: 'project', count: 2 }]
      const wrapper = mountFooter()
      await wrapper.find('[data-role="session-tag-filter-btn"]').trigger('click')
      await nextTick()

      const chip = document.querySelector('[data-tag-filter="bug"]') as HTMLElement
      expect(chip.classList.contains('session-tag-chip')).toBe(true)
      expect(chip.querySelector('.session-sort-menu-check')).toBeNull()
      const style = chip.getAttribute('style') || ''
      expect(style).toContain('--tag-accent-light')
      expect(style).toContain('--tag-accent-dark')
      expect(style).toMatch(/--tag-chip-text-light:\s*#(000000|ffffff)/)
      wrapper.unmount()
    })

    it('picks a tag for the current scope only, and toggles it off on a second pick', async () => {
      tagFilterTags.value = [{ name: 'bug', scope: 'project', count: 1 }]
      const wrapper = mountFooter({ modelValue: 'project' })
      await wrapper.find('[data-role="session-tag-filter-btn"]').trigger('click')
      await nextTick()
      ;(document.querySelector('[data-tag-filter="bug"]') as HTMLElement).click()
      expect(projectTagFilter.value).toBe('bug')
      expect(globalTagFilter.value).toBe('')
      await nextTick()

      // The applied tag is marked, and the button names it.
      expect(wrapper.find('[data-role="session-tag-filter-btn"]').classes()).toContain('is-active')
      expect(wrapper.find('[data-role="session-tag-filter-btn"]').text()).toContain('bug')

      await wrapper.find('[data-role="session-tag-filter-btn"]').trigger('click')
      await nextTick()
      ;(document.querySelector('[data-tag-filter="bug"]') as HTMLElement).click()
      expect(projectTagFilter.value).toBe('')
      wrapper.unmount()
    })

    it('offers a clear entry only while a filter is applied', async () => {
      tagFilterTags.value = [{ name: 'bug', scope: 'project', count: 1 }]
      const wrapper = mountFooter({ modelValue: 'project' })
      await wrapper.find('[data-role="session-tag-filter-btn"]').trigger('click')
      await nextTick()
      expect(document.querySelector('[data-tag-filter-clear]')).toBeNull()
      wrapper.unmount()

      projectTagFilter.value = 'bug'
      const filtered = mountFooter({ modelValue: 'project' })
      await filtered.find('[data-role="session-tag-filter-btn"]').trigger('click')
      await nextTick()
      const clear = document.querySelector('[data-tag-filter-clear]') as HTMLElement
      expect(clear).not.toBeNull()
      clear.click()
      expect(projectTagFilter.value).toBe('')
      filtered.unmount()
    })

    it('reads and writes the global selection in the global view', async () => {
      tagFilterTags.value = [{ name: 'urgent', scope: 'global', count: 1 }]
      globalTagFilter.value = 'urgent'
      const wrapper = mountFooter({ modelValue: 'global' })
      expect(wrapper.find('[data-role="session-tag-filter-btn"]').text()).toContain('urgent')
      await wrapper.find('[data-role="session-tag-filter-btn"]').trigger('click')
      await nextTick()
      expect(document.querySelector('[data-tag-filter="urgent"]')?.getAttribute('aria-checked')).toBe('true')
      wrapper.unmount()
    })
  })
})
