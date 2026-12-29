import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import SessionScopeSwitch from '@/components/session/SessionScopeSwitch.vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (k: string) => k }),
}))

function mountSwitch(modelValue = 'project') {
  return mount(SessionScopeSwitch, { props: { modelValue } })
}

describe('SessionScopeSwitch', () => {
  it('highlights the current scope and exposes aria-selected', () => {
    const wrapper = mountSwitch('project')
    expect(wrapper.find('[data-scope="project"]').classes()).toContain('active')
    expect(wrapper.find('[data-scope="project"]').attributes('aria-selected')).toBe('true')
    expect(wrapper.find('[data-scope="global"]').attributes('aria-selected')).toBe('false')
    expect(wrapper.find('.scope-thumb').classes()).not.toContain('is-global')
  })

  it('moves the thumb when global is selected', () => {
    const wrapper = mountSwitch('global')
    expect(wrapper.find('.scope-thumb').classes()).toContain('is-global')
    expect(wrapper.find('[data-scope="global"]').classes()).toContain('active')
  })

  it('emits update:modelValue when the other scope is clicked', async () => {
    const wrapper = mountSwitch('project')
    await wrapper.find('[data-scope="global"]').trigger('click')
    expect(wrapper.emitted('update:modelValue')?.at(-1)).toEqual(['global'])
  })

  it('does not emit when clicking the already-selected scope', async () => {
    const wrapper = mountSwitch('project')
    await wrapper.find('[data-scope="project"]').trigger('click')
    expect(wrapper.emitted('update:modelValue')).toBeFalsy()
  })
})
