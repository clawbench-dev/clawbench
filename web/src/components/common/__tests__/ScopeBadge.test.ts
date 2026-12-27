import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import ScopeBadge from '@/components/common/ScopeBadge.vue'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key,
    }),
  }
})

describe('ScopeBadge', () => {
  it('renders the project-level label and stays a non-button when read-only', () => {
    const w = mount(ScopeBadge, { props: { scope: 'project' } })
    expect(w.element.tagName).toBe('SPAN')
    expect(w.text()).toContain('common.scopeProject')
    expect(w.classes()).not.toContain('is-global')
    expect(w.attributes('title')).toBe('common.scopeProjectHint')
  })

  it('renders a button with the global-level label and class when interactive', () => {
    const w = mount(ScopeBadge, { props: { scope: 'global', interactive: true } })
    expect(w.element.tagName).toBe('BUTTON')
    expect(w.text()).toContain('common.scopeGlobal')
    expect(w.classes()).toContain('is-global')
    expect(w.attributes('title')).toBe('common.scopeGlobalHint')
  })

  it('uses the caller hint when given and emits click when clicked', async () => {
    const w = mount(ScopeBadge, {
      props: { scope: 'project', interactive: true, hint: 'custom hint' },
    })
    expect(w.attributes('title')).toBe('custom hint')
    await w.trigger('click')
    expect(w.emitted('click')).toHaveLength(1)
  })

  it('disables the interactive button when asked', () => {
    const w = mount(ScopeBadge, { props: { scope: 'project', interactive: true, disabled: true } })
    expect(w.attributes('disabled')).toBeDefined()
  })
})
