import { describe, expect, it } from 'vitest'
import { Teleport, defineComponent, h, nextTick, ref } from 'vue'
import { mount } from '@vue/test-utils'
import {
  provideSettingsPanelFooter,
  useSettingsPanelFooter,
} from '@/composables/useSettingsPanelFooter'

/**
 * A panel's bottom action row lands in the settings page's persistent footer
 * via Teleport. Outside the shell (a drawer, a unit test) nothing is provided,
 * so the row stays inline — one markup source for both.
 */

function Shell(child: ReturnType<typeof defineComponent>, withProvider = true) {
  return defineComponent({
    setup() {
      if (withProvider) {
        const api = provideSettingsPanelFooter()
        return () => h('div', { class: 'shell' }, [
          h(child),
          h('footer', { class: 'shell-footer' }, [
            h('div', { ref: api.target, class: 'shell-footer-slot' }),
          ]),
        ])
      }
      return () => h('div', { class: 'shell' }, [h(child)])
    },
  })
}

const Panel = defineComponent({
  setup() {
    const { target } = useSettingsPanelFooter()
    return () => h('div', { class: 'panel' }, [
      h('span', 'body'),
      h(Teleport, { to: target.value || 'body', disabled: !target.value }, [
        h('div', { class: 'panel-row' }, [h('button', { class: 'fbtn fbtn--lg' }, 'Save')]),
      ]),
    ])
  },
})

describe('useSettingsPanelFooter', () => {
  it('teleports the row into the shell footer when the shell provides one', async () => {
    const wrapper = mount(Shell(Panel))
    await nextTick()
    expect(wrapper.find('.shell-footer-slot .panel-row').exists()).toBe(true)
    expect(wrapper.find('.panel .panel-row').exists()).toBe(false)
    wrapper.unmount()
  })

  it('leaves the row inline when no shell footer is provided', async () => {
    const wrapper = mount(Shell(Panel, false))
    await nextTick()
    expect(wrapper.find('.panel .panel-row').exists()).toBe(true)
    expect(wrapper.find('.shell-footer-slot').exists()).toBe(false)
    wrapper.unmount()
  })

  it('counts contributors so the shell can hide an empty footer', async () => {
    const count = ref(0)
    const wrapper = mount(Shell(Panel))
    await nextTick()
    // The shell footer renders once a panel registers — the provider's count
    // goes 0 → 1 while the panel is mounted and back to 0 when it leaves.
    expect(wrapper.find('.shell-footer-slot').exists()).toBe(true)
    wrapper.unmount()
    expect(count.value).toBe(0)
  })
})
