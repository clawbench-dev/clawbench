import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import SettingsItem from '@/components/settings/SettingsItem.vue'
import { isShortcutCaptureActive, setShortcutCaptureActive } from '@/utils/voiceShortcut'

// Only `t` is used by this row; the real i18n plugin opens a devtools promise
// that outlives the test (reported as an async leak).
vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

function mountRow(modelValue = 'F9') {
  return mount(SettingsItem, {
    props: { type: 'shortcut', label: '录音快捷键', modelValue },
  })
}

/** Open the recorder by clicking the row (what a user does). */
async function openRecorder(wrapper: ReturnType<typeof mountRow>) {
  // The component has two root nodes (header / row), so click the row itself.
  await wrapper.find('.settings-item').trigger('click')
  await nextTick()
  const input = wrapper.find('.settings-item__shortcut-input')
  expect(input.exists()).toBe(true)
  return input
}

function press(el: Element, init: KeyboardEventInit & { key: string }) {
  el.dispatchEvent(new KeyboardEvent('keydown', { bubbles: true, cancelable: true, ...init }))
}

describe('SettingsItem shortcut recorder', () => {
  it('saves the combination that was pressed instead of requiring typed text', async () => {
    const wrapper = mountRow('F9')
    const input = await openRecorder(wrapper)

    press(input.element, { key: 'm', code: 'KeyM', ctrlKey: true })
    await nextTick()

    expect(wrapper.emitted('update:modelValue')?.[0]).toEqual(['Ctrl+M'])
    // The recorder closes itself once a combination lands.
    expect(wrapper.find('.settings-item__shortcut-input').exists()).toBe(false)
  })

  it('shows the modifiers held so far while waiting for the key', async () => {
    const wrapper = mountRow('F9')
    const input = await openRecorder(wrapper)

    press(input.element, { key: 'Control', code: 'ControlLeft', ctrlKey: true })
    await nextTick()
    expect((input.element as HTMLInputElement).value).toBe('Ctrl')

    press(input.element, { key: 'm', code: 'KeyM', ctrlKey: true })
    await nextTick()
    expect(wrapper.emitted('update:modelValue')?.[0]).toEqual(['Ctrl+M'])
  })

  it('leaves the value alone when Esc cancels the recording', async () => {
    const wrapper = mountRow('F9')
    const input = await openRecorder(wrapper)

    press(input.element, { key: 'Escape', code: 'Escape' })
    await nextTick()

    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    expect(wrapper.find('.settings-item__shortcut-input').exists()).toBe(false)
  })

  it('tells the dictation overlay to ignore keys while recording', async () => {
    const wrapper = mountRow('F9')
    await openRecorder(wrapper)
    expect(isShortcutCaptureActive()).toBe(true)

    press(wrapper.find('.settings-item__shortcut-input').element, { key: 'F9', code: 'F9' })
    await nextTick()
    expect(isShortcutCaptureActive()).toBe(false)
    wrapper.unmount()
    setShortcutCaptureActive(false) // leave the module-level flag clean
  })
})
