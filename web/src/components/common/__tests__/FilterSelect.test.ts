import { describe, it, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import FilterSelect from '../FilterSelect.vue'

// PopupMenu teleports to <body>; the stub renders in place so menu rows are
// queryable from the wrapper. Positioning/outside-click belong to PopupMenu.
// SearchInput pulls vue-i18n in; these tests install no i18n plugin, so it is
// stubbed with a plain input speaking the same v-model contract.
const SearchInputStub = {
  name: 'SearchInput',
  props: ['modelValue', 'placeholder'],
  emits: ['update:modelValue'],
  template: '<input class="search-input-stub" :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value)" />',
}

const global = {
  stubs: { Teleport: { template: '<div><slot/></div>' }, SearchInput: SearchInputStub },
}

const options = [
  { value: 'open', label: 'Open' },
  { value: 'closed', label: 'Closed' },
]

// Defaults live here rather than in the props object below: the component
// carries a static wrapper class, and a test that passes `class` through
// `mount()` would replace it instead of merging. Passing the data the face is
// derived from keeps the assertions honest.
type Props = {
  modelValue?: string | number | (string | number)[]
  allValue?: string | number
  options?: { value: string | number, label: string }[]
  caption?: string
  allLabel?: string
  multiple?: boolean
  minSelected?: number
}

function mountFilter(props: Props = {}) {
  return mount(FilterSelect, {
    props: {
      modelValue: '',
      options,
      caption: 'State',
      allLabel: 'All states',
      ...props,
    },
    global,
    attachTo: document.body,
  })
}

/** Menu row (only present while the popup is open). */
function rowLabels(wrapper: ReturnType<typeof mountFilter>): string[] {
  return wrapper.findAll('.menu-select-item-label').map(r => r.text())
}

describe('FilterSelect', () => {
  it('shows the caption plus the current value', () => {
    const wrapper = mountFilter({ modelValue: 'closed' })
    expect(wrapper.find('.filter-select-caption').text()).toBe('State')
    expect(wrapper.find('.filter-select-value').text()).toBe('Closed')
  })

  it('shows the all-label when nothing is filtered', () => {
    const wrapper = mountFilter({ modelValue: '' })
    expect(wrapper.find('.filter-select-value').text()).toBe('All states')
  })

  it('prepends the "all" row from allLabel instead of asking the caller for it', async () => {
    // The whole point of the extraction: a caller supplies real choices only.
    // Every caller used to hand-build a `__all__` sentinel row with its own
    // caption baked into the label.
    const wrapper = mountFilter()
    await wrapper.find('.menu-select').trigger('click')
    expect(rowLabels(wrapper)).toEqual(['All states', 'Open', 'Closed'])
  })

  it('does not duplicate the "all" row when the caller already includes it', async () => {
    const wrapper = mountFilter({
      options: [{ value: '', label: 'Everything' }, ...options],
    })
    await wrapper.find('.menu-select').trigger('click')
    expect(rowLabels(wrapper)).toEqual(['All states', 'Open', 'Closed'])
  })

  it('honours a custom all-value (the project filter resets to a path sentinel)', async () => {
    // Notifications reset the project scope to ALL_PROJECTS (''), but a filter
    // like the usage panel's may use a real value as "all". The component must
    // not assume ''.
    const wrapper = mountFilter({ allValue: 'any', modelValue: 'any' })
    await wrapper.find('.menu-select').trigger('click')
    const rows = wrapper.findAll('.menu-select-item-label').map(r => r.text())
    expect(rows[0]).toBe('All states')

    await wrapper.findAll('.menu-select-item')[2].trigger('click')
    expect(wrapper.emitted('update:modelValue')?.[0]).toEqual(['closed'])
  })

  describe('one look in every state', () => {
    it('never marks a pill as active, whatever the value', () => {
      // The pill used to outline itself in the accent colour whenever the
      // value differed from "all". Pages whose default is a concrete choice
      // (usage stats' scope/dims/metrics, forge's open state, pipelines'
      // failures) then opened already outlined, so the same control read as
      // "filtering" in one place and "idle" in another. The value is the state.
      for (const modelValue of ['', 'open', 'closed']) {
        const wrapper = mountFilter({ modelValue })
        expect(wrapper.find('.filter-select').classes()).not.toContain('is-active')
      }
    })

    it('does not mark a multi pill as active either', () => {
      const multiOptions = [{ value: '', label: 'All agents' }, ...options]
      for (const modelValue of [[''], ['open'], ['open', 'closed']]) {
        const wrapper = mountFilter({ multiple: true, modelValue, options: multiOptions, allLabel: 'All agents' })
        expect(wrapper.find('.filter-select').classes()).not.toContain('is-active')
      }
    })
  })

  it('emits the chosen value and never an array', async () => {
    const wrapper = mountFilter()
    await wrapper.find('.menu-select').trigger('click')
    await wrapper.findAll('.menu-select-item')[1].trigger('click')
    expect(wrapper.emitted('update:modelValue')).toEqual([['open']])
  })

  describe('multiple mode', () => {
    const multiOptions = [{ value: '', label: 'All agents' }, ...options]

    function mountMulti(modelValue: (string | number)[]) {
      return mountFilter({
        multiple: true,
        minSelected: 1,
        modelValue,
        options: multiOptions,
        allLabel: 'All agents',
      })
    }

    it('is quiet when only the sentinel is selected', () => {
      const wrapper = mountMulti([''])
      expect(wrapper.find('.filter-select-value').text()).toBe('All agents')
    })

    it('shows a narrowed selection without any highlight', () => {
      const wrapper = mountMulti(['open'])
      expect(wrapper.find('.filter-select-value').text()).toBe('Open')
      expect(wrapper.find('.filter-select').classes()).not.toContain('is-active')
    })

    it('ignores the sentinel in the collapse count', () => {
      // The sentinel is a state marker, not a choice: it must not turn a
      // one-agent selection into "All agents +1".
      const wrapper = mountMulti(['', 'open'])
      expect(wrapper.find('.filter-select-value').text()).toBe('Open')
    })
  })

  describe('search', () => {
    it('has no search box unless the caller opts in', async () => {
      const wrapper = mountFilter()
      await wrapper.find('.menu-select').trigger('click')
      expect(wrapper.find('.menu-select-search').exists()).toBe(false)
    })

    it('forwards searchable to the menu so rows narrow by label', async () => {
      const wrapper = mountFilter({ searchable: true, searchPlaceholder: 'Find…', noMatchLabel: 'None' })
      await wrapper.find('.menu-select').trigger('click')
      expect(wrapper.find('.menu-select-search input').exists()).toBe(true)

      const vm = wrapper.vm as any
      // MenuSelect owns the query; set it through the child component.
      const menu = wrapper.findComponent({ name: 'MenuSelect' })
      ;(menu.vm as any).$.setupState.query = 'open'
      await wrapper.vm.$nextTick()
      expect(rowLabels(wrapper)).toEqual(['Open'])

      ;(menu.vm as any).$.setupState.query = 'zzz'
      await wrapper.vm.$nextTick()
      expect(rowLabels(wrapper)).toEqual([])
      expect(wrapper.find('.menu-select-empty').text()).toBe('None')
    })
  })

  it('puts caption and value in the tooltip', () => {
    // The pill is narrow on a phone and the value can be ellipsised; the
    // tooltip is the fallback that always spells it out.
    const wrapper = mountFilter({ modelValue: 'closed' })
    expect(wrapper.find('.menu-select').attributes('title')).toBe('State: Closed')
  })

  it('drops the caption from the tooltip when there is none', () => {
    const wrapper = mountFilter({ caption: '', modelValue: 'closed' })
    expect(wrapper.find('.menu-select').attributes('title')).toBe('Closed')
  })
})
