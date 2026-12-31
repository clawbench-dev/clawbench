import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { createI18n } from 'vue-i18n'
import en from '@/i18n/locales/en'
import FileEncodingSelect from '@/components/file/FileEncodingSelect.vue'

const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })

function mountSelect(props: Record<string, unknown> = {}) {
  return mount(FileEncodingSelect, {
    props,
    global: { plugins: [i18n] },
  })
}

describe('FileEncodingSelect', () => {
  it('shows the detected charset while on auto', async () => {
    const w = mountSelect({ encoding: 'auto', detectedEncoding: 'GBK' })
    await nextTick()
    expect(w.find('.file-encoding-label').text()).toBe('GBK')
    expect(w.find('.menu-select').attributes('title')).toContain('GBK')
    w.unmount()
  })

  it('falls back to the auto label when nothing was detected yet', async () => {
    const w = mountSelect({ encoding: 'auto', detectedEncoding: '' })
    await nextTick()
    expect(w.find('.file-encoding-label').text()).toBe('Auto')
    w.unmount()
  })

  it('shows the explicit pick when one was made', async () => {
    const w = mountSelect({ encoding: 'GB18030', detectedEncoding: 'GB18030' })
    await nextTick()
    expect(w.find('.file-encoding-label').text()).toBe('GB18030')
    w.unmount()
  })

  it('disables the trigger and shows the reason in the tooltip', async () => {
    const w = mountSelect({ encoding: 'auto', detectedEncoding: 'GBK', disabled: true, disabledReason: 'finish editing first' })
    await nextTick()
    const trigger = w.find('.menu-select')
    expect(trigger.attributes('disabled')).toBeDefined()
    expect(trigger.attributes('title')).toBe('finish editing first')
    w.unmount()
  })

  it('offers every encoding and emits change on pick', async () => {
    const w = mountSelect({ encoding: 'auto', detectedEncoding: 'UTF-8' })
    await nextTick()
    await w.find('.menu-select').trigger('click')
    await nextTick()
    // The popup teleports to <body>; query inside it and pick by label, not by
    // index (option order is not part of the contract).
    const items = Array.from(document.querySelectorAll('.menu-select-item'))
    const labels = items.map(i => i.textContent || '')
    expect(labels.some(l => l.includes('GBK'))).toBe(true)
    expect(labels.some(l => l.includes('Auto (UTF-8)'))).toBe(true)
    const utf8 = items.find(i => (i.textContent || '').trim() === 'UTF-8') as HTMLElement
    expect(utf8).toBeTruthy()
    utf8.click()
    await nextTick()
    expect(w.emitted('change')?.[0]?.[0]).toBe('UTF-8')
    w.unmount()
  })
})
