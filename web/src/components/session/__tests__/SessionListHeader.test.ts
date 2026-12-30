import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import SessionListHeader from '@/components/session/SessionListHeader.vue'
import { readWebFile } from '@/testUtils/readWebFile'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (k: string) => k, locale: { value: 'en' } }),
}))

function mountHeader(props = {}) {
  return mount(SessionListHeader, {
    props: { ...props },
  })
}

describe('SessionListHeader', () => {
  it('renders a host-supplied center control in the middle slot', () => {
    const wrapper = mount(SessionListHeader, {
      props: { pinned: true },
      slots: { center: '<div class="center-stub" />' },
    })
    expect(wrapper.find('.center-stub').exists()).toBe(true)
  })

  it('no longer renders a session-count quota meter', () => {
    // The meter was replaced by the project/global scope switch that hosts drop
    // into the center slot — the header itself carries no counter any more.
    const src = readWebFile('src/components/session/SessionListHeader.vue')
    expect(src).not.toContain('session-counter')
    expect(src).not.toMatch(/sessionMaxCount|sessionCount/)
  })

  it('renders default action buttons (search + create)', async () => {
    const wrapper = mountHeader()
    const search = wrapper.find('.header-action-btn[data-action="search"]')
    const create = wrapper.find('.header-action-btn[data-action="create"]')
    expect(search.exists()).toBe(true)
    expect(create.exists()).toBe(true)
  })

  it('emits open-search when search clicked', async () => {
    const wrapper = mountHeader()
    await wrapper.find('.header-action-btn[data-action="search"]').trigger('click')
    expect(wrapper.emitted('open-search')).toBeTruthy()
  })

  it('emits create when create clicked', async () => {
    const wrapper = mountHeader()
    await wrapper.find('.header-action-btn[data-action="create"]').trigger('click')
    expect(wrapper.emitted('create')).toBeTruthy()
  })

  it('renders the create button first in the action row', () => {
    // Create is the row's primary action and ActionBar folds from the tail, so
    // leading the row is what keeps it visible when the header is narrow.
    const wrapper = mountHeader({ pinned: true })
    const actions = wrapper.find('.session-header-actions')
    const first = actions.findAll('button')[0]
    expect(first.attributes('data-action')).toBe('create')
    const order = actions.findAll('button').map(b => b.attributes('data-action'))
    expect(order.indexOf('create')).toBeLessThan(order.indexOf('search'))
  })

  it('no longer renders a separate create-group button', () => {
    // Group creation merged into the create page (single/group switch there), so
    // the session-list header must not keep a standalone group entry.
    const wrapper = mountHeader()
    expect(wrapper.find('[data-action="create-group"]').exists()).toBe(false)
    expect(wrapper.emitted('create-group')).toBeUndefined()
  })

  it('renders a leading extra button passed via slot', () => {
    const wrapper = mount(SessionListHeader, {
      slots: { actions: '<button class="pin-stub" />' },
    })
    expect(wrapper.find('.pin-stub').exists()).toBe(true)
  })

  it('renders the trailing actions-end slot AFTER the built-in buttons', () => {
    // The sidebar's pin/unpin toggle goes here so it is the right-most control.
    // Order is the whole point: a button that renders first is not "right-most".
    const wrapper = mount(SessionListHeader, {
      props: { pinned: true },
      slots: {
        actions: '<button class="leading-stub" />',
        'actions-end': '<button class="trailing-stub" />',
      },
    })
    const buttons = wrapper.findAll('.session-header-actions button')
    const classes = buttons.map((b) => b.classes())
    const trailingIdx = classes.findIndex((c) => c.includes('trailing-stub'))
    const searchIdx = classes.findIndex((c) => c.includes('header-action-btn'))
    expect(trailingIdx).toBeGreaterThan(-1)
    expect(searchIdx).toBeGreaterThan(-1)
    // Trailing slot is the last button; every built-in (search/create/refresh)
    // comes before it.
    expect(trailingIdx).toBe(buttons.length - 1)
    expect(trailingIdx).toBeGreaterThan(searchIdx)
  })

  it('centers the center slot between two equal-flex groups, without overlapping the actions', () => {
    // jsdom does not lay out, so the centering is pinned at the source. The
    // center slot is centered by giving the leading and trailing groups equal
    // share of the free space (`flex: 1 1 0` on both), NOT by absolute
    // positioning: absolute centering was measured to sit on top of the action
    // buttons on a narrow sidebar (220–280px), where 4–5 buttons need more than
    // half the header. The trailing group's `min-width: min-content` is what
    // turns the impossible case into "slide left" instead of "overlap".
    const src = readWebFile('src/components/session/SessionListHeader.vue')

    const ruleFor = (selector: string) => {
      const start = src.indexOf(selector + ' {')
      expect(start, `${selector} rule must exist`).toBeGreaterThan(-1)
      return src.slice(start, src.indexOf('}', start))
    }

    // The center slot keeps its natural width (the old meter used to own this
    // rule) and is not absolutely positioned.
    const centerRule = ruleFor(
      '.session-list-header-content > :not(.session-header-leading):not(.session-header-actions)',
    )
    expect(centerRule).toMatch(/flex:\s*0 0 auto/)
    expect(centerRule).not.toMatch(/position:\s*absolute/)

    // Both side groups share the free space equally — that is the centering.
    const leadingRule = ruleFor('.session-header-leading')
    expect(leadingRule).toMatch(/flex:\s*1 1 0/)
    // …and the leading group clips rather than spilling under the meter when
    // the header is too narrow for everything (220px + 5 buttons).
    expect(leadingRule).toMatch(/overflow:\s*hidden/)
    const actionsRule = ruleFor('.session-header-actions')
    expect(actionsRule).toMatch(/flex:\s*1 1 0/)
    // …and the actions floor their shrink at their own content width so the
    // meter slides left rather than overlapping them.
    expect(actionsRule).toMatch(/min-width:\s*min-content/)
  })

  it('when pinned, keeps search/create and also shows a refresh button', () => {
    const wrapper = mountHeader({ pinned: true })
    expect(wrapper.find('.header-action-btn[data-action="search"]').exists()).toBe(true)
    expect(wrapper.find('.header-action-btn[data-action="create"]').exists()).toBe(true)
    expect(wrapper.find('.header-action-btn[data-action="refresh"]').exists()).toBe(true)
  })

  it('emits refresh when the pinned refresh button is clicked', async () => {
    const wrapper = mountHeader({ pinned: true })
    await wrapper.find('.header-action-btn[data-action="refresh"]').trigger('click')
    expect(wrapper.emitted('refresh')).toBeTruthy()
  })

  it('shows the spinning feedback driven by the refreshing prop', async () => {
    const wrapper = mountHeader({ pinned: true })
    const btn = wrapper.find('.header-action-btn[data-action="refresh"]')
    expect(btn.classes()).not.toContain('refresh-spin--active')

    await btn.trigger('click')
    expect(wrapper.emitted('refresh')).toHaveLength(1)

    // Parent sets refreshing=true while its loadSessions() is in flight
    await wrapper.setProps({ refreshing: true })
    expect(btn.classes()).toContain('refresh-spin--active')

    // Double-click while refreshing is ignored
    await btn.trigger('click')
    expect(wrapper.emitted('refresh')).toHaveLength(1)

    // Refresh completes → spin ends
    await wrapper.setProps({ refreshing: false })
    expect(btn.classes()).not.toContain('refresh-spin--active')
  })
})

describe('SessionListHeader — action buttons', () => {
  it('names its action buttons through tooltips', async () => {
    // The buttons are icons only: `title` is the one place the wording lives,
    // and it is also what ActionBar copies into the "more" menu. The
    // measure/overflow maths lives in ActionBar.test.ts; this pins the wiring.
    const wrapper = mountHeader()
    await nextTick()
    const content = wrapper.find('.session-header-actions')
    expect(content.classes()).not.toContain('ab--labels')
    expect(wrapper.findAll('.header-action-btn .action-label').length).toBe(0)
    const buttons = wrapper.findAll('.header-action-btn')
    expect(buttons.length).toBeGreaterThanOrEqual(2)
    for (const b of buttons) {
      expect(b.attributes('title') || '', 'every button needs a tooltip').toBeTruthy()
    }
  })

  it('names the refresh action too when the sidebar is pinned', async () => {
    const wrapper = mountHeader({ pinned: true })
    await nextTick()
    const refresh = wrapper.find('.header-action-btn[data-action="refresh"]')
    expect(refresh.find('.action-label').exists()).toBe(false)
    expect(refresh.attributes('title')).toBeTruthy()
  })
})

describe('SessionListHeader — slot buttons', () => {
  it('host-injected buttons live in the same row', async () => {
    // The shared-sessions / pin / unpin buttons are injected by the parent
    // through the header's slots. They are plain icon buttons now: ActionBar
    // adds neither a label nor a label-revealing class to them.
    const wrapper = mount(SessionListHeader, {
      slots: {
        actions: '<button class="header-action-btn" title="已分享"><svg /></button>',
        'actions-end': '<button class="header-action-btn" title="固定"><svg /></button>',
      },
    })
    await nextTick()
    const bar = wrapper.find('.session-header-actions')
    expect(bar.classes()).not.toContain('ab--labels')
    expect(wrapper.findAll('.header-action-btn .action-label').length).toBe(0)
    // Both injected buttons survive alongside the two built-in ones.
    expect(wrapper.findAll('.header-action-btn').length).toBe(4)
  })
})

describe('SessionListHeader — action row cannot ratchet the sidebar width', () => {
  it('caps the action row at the header, so a narrowed sidebar folds buttons', () => {
    // jsdom does not lay out or load SFC <style>, so the two facts that make the
    // fold reversible are asserted against the source:
    //   1. the row must not outgrow the header (`max-width: 100%`);
    //   2. ActionBar clamps the room to its parent (see ActionBar.test.ts).
    // The `min-width: min-content` floor used to be the ratchet: it grew to the
    // LABELLED button width, so a narrowed sidebar left the row reporting that
    // width for ever. With icon-only buttons the floor is the icon row itself —
    // the width the bar measures anyway — so it is harmless and stays.
    const src = readWebFile('src/components/session/SessionListHeader.vue')
    const rule = src.match(/\.session-header-actions\s*\{([^}]*)\}/)
    expect(rule, '.session-header-actions rule must exist').not.toBeNull()
    expect(rule![1]).toMatch(/max-width:\s*100%/)
  })
})
