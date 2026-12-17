import { describe, it, expect, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import SearchInput from '../SearchInput.vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key }),
}))

const stubs = { Search: true, X: true }

describe('SearchInput', () => {
  it('renders input with placeholder', () => {
    const wrapper = mount(SearchInput, {
      props: { modelValue: '', placeholder: 'Search...' },
      global: { stubs },
    })
    expect(wrapper.find('input').exists()).toBe(true)
    expect(wrapper.find('input').attributes('placeholder')).toBe('Search...')
  })

  it('emits update:modelValue on input', async () => {
    const wrapper = mount(SearchInput, {
      props: { modelValue: '' },
      global: { stubs },
    })
    const input = wrapper.find('input')
    await input.setValue('hello')
    expect(wrapper.emitted('update:modelValue')).toBeTruthy()
    expect(wrapper.emitted('update:modelValue')![0]).toEqual(['hello'])
  })

  it('shows clear button when modelValue is not empty', () => {
    const wrapper = mount(SearchInput, {
      props: { modelValue: 'test' },
      global: { stubs },
    })
    expect(wrapper.find('.search-pill-clear').exists()).toBe(true)
  })

  it('hides clear button when modelValue is empty', () => {
    const wrapper = mount(SearchInput, {
      props: { modelValue: '' },
      global: { stubs },
    })
    expect(wrapper.find('.search-pill-clear').exists()).toBe(false)
  })

  it('emits enter on Enter key', async () => {
    const wrapper = mount(SearchInput, {
      props: { modelValue: 'test' },
      global: { stubs },
    })
    await wrapper.find('input').trigger('keydown.enter')
    expect(wrapper.emitted('enter')).toBeTruthy()
  })

  it('does not emit enter during IME composition (isComposing)', async () => {
    const wrapper = mount(SearchInput, {
      props: { modelValue: 'test' },
      global: { stubs },
    })
    await wrapper.find('input').trigger('keydown.enter', { isComposing: true })
    expect(wrapper.emitted('enter')).toBeFalsy()
  })

  it('does not emit enter during IME composition (keyCode 229)', async () => {
    const wrapper = mount(SearchInput, {
      props: { modelValue: 'test' },
      global: { stubs },
    })
    await wrapper.find('input').trigger('keydown', { key: 'Enter', isComposing: false, keyCode: 229 })
    expect(wrapper.emitted('enter')).toBeFalsy()
  })

  it('emits down on ArrowDown', async () => {
    const wrapper = mount(SearchInput, {
      props: { modelValue: '' },
      global: { stubs },
    })
    await wrapper.find('input').trigger('keydown', { key: 'ArrowDown' })
    expect(wrapper.emitted('down')).toBeTruthy()
  })

  it('emits up on ArrowUp', async () => {
    const wrapper = mount(SearchInput, {
      props: { modelValue: '' },
      global: { stubs },
    })
    await wrapper.find('input').trigger('keydown', { key: 'ArrowUp' })
    expect(wrapper.emitted('up')).toBeTruthy()
  })

  it('exposes focus method, inputRef and focused flag', () => {
    const wrapper = mount(SearchInput, {
      props: { modelValue: '' },
      global: { stubs },
    })
    expect(typeof wrapper.vm.focus).toBe('function')
    expect(wrapper.vm.inputRef).toBeDefined()
    expect(wrapper.vm.focused).toBe(false)
  })

  it('shows the default translated placeholder when none is provided', () => {
    const wrapper = mount(SearchInput, {
      props: { modelValue: '' },
      global: { stubs },
    })
    expect(wrapper.find('input').attributes('placeholder')).toBe('search.defaultPlaceholder')
  })

  it('clears the input when the clear button is clicked', async () => {
    const wrapper = mount(SearchInput, {
      props: { modelValue: 'test' },
      global: { stubs },
    })
    await wrapper.find('.search-pill-clear').trigger('click')
    expect(wrapper.emitted('update:modelValue')![0]).toEqual([''])
  })

  it('selects existing content when focus() is called with a non-empty value', () => {
    const wrapper = mount(SearchInput, {
      props: { modelValue: 'hello' },
      global: { stubs },
    })
    const el = wrapper.find('input').element as HTMLInputElement
    const select = vi.spyOn(el, 'select')
    wrapper.vm.focus()
    expect(select).toHaveBeenCalled()
  })

  it('does not select content when focus() is called with an empty value', () => {
    const wrapper = mount(SearchInput, {
      props: { modelValue: '' },
      global: { stubs },
    })
    const el = wrapper.find('input').element as HTMLInputElement
    const select = vi.spyOn(el, 'select')
    wrapper.vm.focus()
    expect(select).not.toHaveBeenCalled()
  })

  it('adds focused class on focus', async () => {
    const wrapper = mount(SearchInput, {
      props: { modelValue: '' },
      global: { stubs },
    })
    await wrapper.find('input').trigger('focus')
    expect(wrapper.find('.search-pill').classes()).toContain('focused')
  })

  it('removes focused class on blur', async () => {
    const wrapper = mount(SearchInput, {
      props: { modelValue: '' },
      global: { stubs },
    })
    await wrapper.find('input').trigger('focus')
    await wrapper.find('input').trigger('blur')
    expect(wrapper.find('.search-pill').classes()).not.toContain('focused')
  })
})
