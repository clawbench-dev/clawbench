import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import SwitchControl from '@/components/common/SwitchControl.vue'
import CheckboxRow from '@/components/common/CheckboxRow.vue'

/**
 * The two shared form controls that replace hand-copied markup:
 *
 *   - `SwitchControl` — the `label > input + track` trio was copied 17 times
 *     across 14 files (plus 4 renamed copies). The component only writes the
 *     markup; the shape is still `.settings-item__switch*` in components.css.
 *   - `CheckboxRow` — a row = `.settings-item__choice` box + text. The box
 *     geometry is the shared class, not a second `.form-checkbox input[…]`
 *     rule.
 */

describe('SwitchControl', () => {
  it('renders the shared switch trio and reflects modelValue', () => {
    const w = mount(SwitchControl, { props: { modelValue: true } })
    expect(w.find('label.settings-item__switch').exists()).toBe(true)
    const input = w.find('input.settings-item__switch-input')
    expect((input.element as HTMLInputElement).checked).toBe(true)
    expect(w.find('.settings-item__switch-track').exists()).toBe(true)
  })

  it('emits update:modelValue with the new boolean on change', async () => {
    const w = mount(SwitchControl, { props: { modelValue: false } })
    await w.find('input').setValue(true)
    expect(w.emitted('update:modelValue')?.[0]).toEqual([true])
  })

  it('passes id / data-role / aria-label to the input, class + title to the label', () => {
    // The label is the row's layout hook (`.plugin-switch`, `.ent-panel__switch`)
    // and the hover title; everything else must reach the real control.
    const w = mount(SwitchControl, {
      props: { modelValue: false },
      attrs: { id: 'sw1', 'data-role': 'ent-enabled', 'aria-label': 'Enable', class: 'ent-panel__switch', title: '提示' },
    })
    const input = w.find('input')
    expect(input.attributes('id')).toBe('sw1')
    expect(input.attributes('data-role')).toBe('ent-enabled')
    expect(input.attributes('aria-label')).toBe('Enable')
    expect(input.attributes('class')).not.toContain('ent-panel__switch')
    const label = w.find('label')
    expect(label.classes()).toContain('ent-panel__switch')
    expect(label.attributes('title')).toBe('提示')
  })

  it('disables the input when disabled', () => {
    const w = mount(SwitchControl, { props: { modelValue: false, disabled: true } })
    expect((w.find('input').element as HTMLInputElement).disabled).toBe(true)
  })
})

describe('CheckboxRow', () => {
  it('wears the shared tick box class and the row class', () => {
    const w = mount(CheckboxRow, { props: { modelValue: true }, slots: { default: '只在这个项目里可用' } })
    expect(w.find('label.form-checkbox').exists()).toBe(true)
    const input = w.find('input.settings-item__choice')
    expect(input.exists()).toBe(true)
    expect((input.element as HTMLInputElement).checked).toBe(true)
    expect(w.text()).toContain('只在这个项目里可用')
  })

  it('emits update:modelValue on change', async () => {
    const w = mount(CheckboxRow, { props: { modelValue: false } })
    await w.find('input').setValue(true)
    expect(w.emitted('update:modelValue')?.[0]).toEqual([true])
  })

  it('supports radio rows with name/value', () => {
    const w = mount(CheckboxRow, { props: { modelValue: true, type: 'radio', name: 'mode', value: 'once' } })
    const input = w.find('input')
    expect(input.attributes('type')).toBe('radio')
    expect(input.attributes('name')).toBe('mode')
    expect(input.attributes('value')).toBe('once')
  })
})
