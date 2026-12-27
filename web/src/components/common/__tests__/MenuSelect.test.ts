import { describe, it, expect } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { mount } from '@vue/test-utils'
import MenuSelect from '../MenuSelect.vue'

// PopupMenu teleports to <body>; the stub renders in place so options are
// queryable from the wrapper. Its own positioning/outside-click behaviour is
// covered by PopupMenu.test.ts.
// SearchInput pulls vue-i18n in (these tests install no i18n plugin), so it is
// replaced by a plain input that still speaks the same v-model contract — the
// filtering logic under test lives in MenuSelect itself.
const SearchInputStub = {
  name: 'SearchInput',
  props: ['modelValue', 'placeholder'],
  emits: ['update:modelValue'],
  template: '<input class="search-input-stub" :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value)" />',
}

const global = {
  stubs: { Teleport: { template: '<div><slot/></div>' }, SearchInput: SearchInputStub },
}

// Stand-in for PopupMenu that exposes the width props it would receive. Used by
// the sizing tests: the real component writes those onto the popup ROOT (the
// scroll container) inside a requestAnimationFrame, which jsdom cannot measure.
const PopupMenuStub = {
  name: 'PopupMenu',
  props: ['show', 'minWidth', 'maxWidth', 'closeOnClick'],
  template: '<div v-if="show"><slot/></div>',
}

const options = [
  { value: '', label: 'No repository' },
  { value: 'github|github.com|acme/widgets', label: 'acme/widgets' },
]

function mountSelect(props: Record<string, unknown> = {}) {
  return mount(MenuSelect, {
    props: { modelValue: '', options, ...props },
    global,
  })
}

function mountWithPopupStub(props: Record<string, unknown> = {}) {
  return mount(MenuSelect, {
    props: { modelValue: '', options, ...props },
    global: { stubs: { Teleport: { template: '<div><slot/></div>' }, PopupMenu: PopupMenuStub, SearchInput: SearchInputStub } },
  })
}

describe('MenuSelect', () => {
  it('shows the label of the matching option', () => {
    const wrapper = mountSelect({ modelValue: 'github|github.com|acme/widgets' })
    expect(wrapper.find('.menu-select-label').text()).toBe('acme/widgets')
  })

  // A value with no matching option (e.g. a scope pointing at a repo the
  // project is no longer bound to) must not render blank.
  it('falls back to the placeholder when nothing matches', () => {
    const wrapper = mountSelect({ modelValue: 'github|github.com|gone/repo', placeholder: 'Unlinked' })
    expect(wrapper.find('.menu-select-label').text()).toBe('Unlinked')
  })

  it('starts closed and opens on click', async () => {
    const wrapper = mountSelect()
    expect(wrapper.find('.menu-select-list').exists()).toBe(false)
    await wrapper.find('.menu-select').trigger('click')
    expect(wrapper.find('.menu-select-list').exists()).toBe(true)
  })

  it('emits the chosen value and closes', async () => {
    const wrapper = mountSelect()
    await wrapper.find('.menu-select').trigger('click')
    const items = wrapper.findAll('.menu-select-item')
    await items[1].trigger('click')

    expect(wrapper.emitted('update:modelValue')?.[0]).toEqual(['github|github.com|acme/widgets'])
    expect(wrapper.emitted('change')?.[0]).toEqual(['github|github.com|acme/widgets'])
    expect(wrapper.find('.menu-select-list').exists()).toBe(false)
  })

  // Re-picking the current value is a no-op: emitting would mark the form dirty
  // and could trigger an unnecessary save.
  it('emits nothing when the current value is re-picked', async () => {
    const wrapper = mountSelect({ modelValue: 'github|github.com|acme/widgets' })
    await wrapper.find('.menu-select').trigger('click')
    const active = wrapper.findAll('.menu-select-item').find(i => i.classes().includes('active'))!
    await active.trigger('click')

    expect(wrapper.emitted('update:modelValue')).toBeFalsy()
    expect(wrapper.find('.menu-select-list').exists()).toBe(false)
  })

  it('marks the selected option active', async () => {
    const wrapper = mountSelect({ modelValue: 'github|github.com|acme/widgets' })
    await wrapper.find('.menu-select').trigger('click')
    const items = wrapper.findAll('.menu-select-item')
    expect(items[0].classes()).not.toContain('active')
    expect(items[1].classes()).toContain('active')
  })

  it('does not open or emit while disabled', async () => {
    const wrapper = mountSelect({ disabled: true })
    const trigger = wrapper.find('.menu-select')
    expect(trigger.attributes('disabled')).toBeDefined()
    await trigger.trigger('click')
    expect(wrapper.find('.menu-select-list').exists()).toBe(false)
  })

  // The whole point of the component: it must never be a native <select>, whose
  // OS picker is what this replaces.
  it('renders as a button trigger, not a native select', () => {
    const wrapper = mountSelect()
    expect(wrapper.find('select').exists()).toBe(false)
    expect(wrapper.find('button.menu-select').exists()).toBe(true)
  })

  // A caller may replace the trigger's face (the mail bar shows an avatar and a
  // folder + unread badge instead of a label). The button itself must survive:
  // it is what the popup anchors to and what carries disabled/focus state.
  it('lets a caller replace the trigger face through the trigger slot', async () => {
    const wrapper = mount(MenuSelect, {
      props: { modelValue: '', options },
      global,
      slots: { trigger: '<span class="custom-face">avatar</span>' },
    })
    const trigger = wrapper.find('button.menu-select')
    expect(trigger.find('.custom-face').text()).toBe('avatar')
    expect(trigger.find('.menu-select-label').exists()).toBe(false)

    // Still a working dropdown.
    await trigger.trigger('click')
    expect(wrapper.find('.menu-select-list').exists()).toBe(true)
  })

  // The menu is measured against the trigger so it cannot open narrower than
  // the control it drops out of. The width goes on the popup ROOT (the scroll
  // container), not on the list inside it — a child wider than the root's
  // content box painted a horizontal scrollbar under the menu.
  it('sizes the menu to the trigger width', async () => {
    const wrapper = mountWithPopupStub()
    const trigger = wrapper.find('.menu-select')
    Object.defineProperty(trigger.element, 'offsetWidth', { value: 180, configurable: true })
    await trigger.trigger('click')

    expect(wrapper.findComponent(PopupMenuStub).props('minWidth')).toBe(180)
    expect(wrapper.find('.menu-select-list').attributes('style')).toBeUndefined()
  })

  // A `block` field stretches to the form width (600px), which is wider than the
  // popup's max width; the popup clamps the floor to that max width itself.
  it('passes the raw trigger width and leaves the clamping to the popup', async () => {
    const wrapper = mountWithPopupStub({ block: true, menuWidth: 400 })
    const trigger = wrapper.find('.menu-select')
    Object.defineProperty(trigger.element, 'offsetWidth', { value: 600, configurable: true })
    await trigger.trigger('click')

    const popup = wrapper.findComponent(PopupMenuStub)
    expect(popup.props('minWidth')).toBe(600)
    expect(popup.props('maxWidth')).toBe(400)
  })

  // 表单字段的下拉：浮层宽度要跟收起时的触发器一模一样，不能比它宽。
  it('pins the popup to the trigger width when matchTriggerWidth is set', async () => {
    const wrapper = mountWithPopupStub({ matchTriggerWidth: true })
    const trigger = wrapper.find('.menu-select')
    Object.defineProperty(trigger.element, 'offsetWidth', { value: 180, configurable: true })
    await trigger.trigger('click')

    const popup = wrapper.findComponent(PopupMenuStub)
    expect(popup.props('minWidth')).toBe(180)
    expect(popup.props('maxWidth')).toBe(180)
  })

  // 不设 matchTriggerWidth 时保持原样（上限是 menuWidth，浮层可被内容撑宽）。
  it('keeps the menuWidth ceiling by default', async () => {
    const wrapper = mountWithPopupStub()
    const trigger = wrapper.find('.menu-select')
    Object.defineProperty(trigger.element, 'offsetWidth', { value: 180, configurable: true })
    await trigger.trigger('click')

    const popup = wrapper.findComponent(PopupMenuStub)
    expect(popup.props('minWidth')).toBe(180)
    expect(popup.props('maxWidth')).toBe(260)
  })

  // --- searchable ---

  it('hides the search box unless the caller opts in', async () => {
    const wrapper = mountSelect()
    await wrapper.find('.menu-select').trigger('click')
    expect(wrapper.find('.menu-select-search').exists()).toBe(false)
  })

  it('narrows the rows by label and shows a no-match line', async () => {
    const wrapper = mountSelect({ searchable: true, noMatchLabel: 'Nothing here' })
    await wrapper.find('.menu-select').trigger('click')
    const vm = wrapper.vm as any
    vm.$.setupState.query = 'widget'
    await wrapper.vm.$nextTick()
    expect(wrapper.findAll('.menu-select-item-label').map(r => r.text())).toEqual(['acme/widgets'])
    expect(wrapper.find('.menu-select-empty').exists()).toBe(false)

    vm.$.setupState.query = 'zzz'
    await wrapper.vm.$nextTick()
    expect(wrapper.findAll('.menu-select-item')).toHaveLength(0)
    expect(wrapper.find('.menu-select-empty').text()).toBe('Nothing here')
  })

  it('clears the search when the menu closes', async () => {
    const wrapper = mountSelect({ searchable: true })
    await wrapper.find('.menu-select').trigger('click')
    const vm = wrapper.vm as any
    vm.$.setupState.query = 'widget'
    await wrapper.vm.$nextTick()
    await wrapper.findAll('.menu-select-item')[0].trigger('click')
    expect(vm.$.setupState.query).toBe('')
  })

  // The search box lives inside the popup, so a single-select menu must not
  // close on a click inside it (PopupMenu's closeOnClick is turned off while
  // searchable); picking a row still closes.
  it('keeps the popup open on an inside click while searchable', async () => {
    const wrapper = mountWithPopupStub({ searchable: true })
    await wrapper.find('.menu-select').trigger('click')
    expect(wrapper.findComponent(PopupMenuStub).props('closeOnClick')).toBe(false)
  })

  // --- multiple ---

  const multiOptions = [
    { value: 'a', label: 'Alpha' },
    { value: 'b', label: 'Beta' },
    { value: 'c', label: 'Gamma' },
  ]

  function mountMulti(props: Record<string, unknown> = {}) {
    return mount(MenuSelect, {
      props: { modelValue: ['a'], options: multiOptions, multiple: true, ...props },
      global,
    })
  }

  it('collapses a multi selection to the first label plus a count', () => {
    const one = mountMulti()
    expect(one.find('.menu-select-label').text()).toBe('Alpha')

    const three = mountMulti({ modelValue: ['a', 'b', 'c'] })
    expect(three.find('.menu-select-label').text()).toBe('Alpha +2')
    // The full list stays reachable even when the trigger ellipsises.
    expect(three.find('.menu-select').attributes('title')).toBe('Alpha / Beta / Gamma')
  })

  it('toggles a row into the selection and keeps the menu open', async () => {
    const wrapper = mountMulti()
    await wrapper.find('.menu-select').trigger('click')
    const rows = wrapper.findAll('.menu-select-item')
    await rows[1].trigger('click')

    expect(wrapper.emitted('update:modelValue')?.[0]).toEqual([['a', 'b']])
    expect(wrapper.emitted('change')?.[0]).toEqual([['a', 'b']])
    // Several columns in one visit — closing after each pick would make the
    // dropdown useless for multi-select.
    expect(wrapper.find('.menu-select-list').exists()).toBe(true)
  })

  it('toggles a selected row out of the selection', async () => {
    const wrapper = mountMulti({ modelValue: ['a', 'b'] })
    await wrapper.find('.menu-select').trigger('click')
    await wrapper.findAll('.menu-select-item')[0].trigger('click')

    expect(wrapper.emitted('change')?.[0]).toEqual([['b']])
    expect(wrapper.find('.menu-select-list').exists()).toBe(true)
  })

  it('marks every selected row active and exposes checkbox semantics', async () => {
    const wrapper = mountMulti({ modelValue: ['a', 'c'] })
    await wrapper.find('.menu-select').trigger('click')
    const rows = wrapper.findAll('.menu-select-item')

    expect(rows.map(r => r.classes().includes('active'))).toEqual([true, false, true])
    expect(rows[0].attributes('aria-checked')).toBe('true')
    expect(rows[1].attributes('aria-checked')).toBe('false')
    expect(rows[0].attributes('role')).toBe('menuitemcheckbox')
  })

  // The consumer requires at least one selection; the last remaining row must
  // not be removable, and it must say so (disabled) instead of silently
  // ignoring the click.
  it('disables the last selected row when minSelected is 1', async () => {
    const wrapper = mountMulti({ modelValue: ['b'], minSelected: 1 })
    await wrapper.find('.menu-select').trigger('click')
    const rows = wrapper.findAll('.menu-select-item')

    expect(rows[1].attributes('disabled')).toBeDefined()
    await rows[1].trigger('click')
    expect(wrapper.emitted('change')).toBeFalsy()

    // A different row can still be added; the floor only blocks removal.
    await rows[0].trigger('click')
    expect(wrapper.emitted('change')?.[0]).toEqual([['b', 'a']])
  })

  // Single mode must be untouched by the multi-mode plumbing.
  it('still closes after a single-mode pick', async () => {
    const wrapper = mountSelect()
    await wrapper.find('.menu-select').trigger('click')
    await wrapper.findAll('.menu-select-item')[1].trigger('click')
    expect(wrapper.find('.menu-select-list').exists()).toBe(false)
  })

  // 行样式要能作用到调用方通过 `options` 插槽传入的行：插槽内容带的是调用方
  // 的 scope id，普通 scoped 规则选不中，必须走 :deep，否则自定义下拉的行会退回
  // 浏览器默认按钮样式（收缩、居中、并排换行）。
  it('styles rows supplied through the options slot with :deep', () => {
    // The web source root differs by invocation (repo root vs web/), so probe both
    // rather than assuming process.cwd().
    let src = ''
    for (const p of [join(process.cwd(), 'web/src/components/common/MenuSelect.vue'), join(process.cwd(), 'src/components/common/MenuSelect.vue')]) {
      try {
        src = readFileSync(p, 'utf8')
        break
      } catch {
        // try the next candidate root
      }
    }
    expect(src, 'MenuSelect.vue must be readable from either cwd').not.toBe('')
    for (const cls of ['menu-select-item', 'menu-select-item-label', 'menu-select-item-check']) {
      expect(src, `${cls} needs a :deep rule`).toMatch(
        new RegExp(`\\.${cls},\\n\\.menu-select-list :deep\\(\\.${cls}\\)`),
      )
    }
    expect(src).toMatch(/\.menu-select-list :deep\(\.menu-select-item\.active\)/)
    expect(src).toMatch(/\.menu-select-label,\n\.menu-select :deep\(\.menu-select-label\)/)
  })
})
