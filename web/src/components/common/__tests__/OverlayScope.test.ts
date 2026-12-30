import { describe, expect, it, vi, afterEach } from 'vitest'
import { mount, VueWrapper } from '@vue/test-utils'
import { defineComponent, h, nextTick, ref } from 'vue'
import { createI18n } from 'vue-i18n'
import TabPanel from '@/components/common/TabPanel.vue'
import ModalDialog from '@/components/common/ModalDialog.vue'
import BottomSheet from '@/components/common/BottomSheet.vue'
import OverlayScopeProvider from '@/components/common/OverlayScopeProvider.vue'
import DialogOverlay from '@/components/common/DialogOverlay.vue'
import { useDialog } from '@/composables/useDialog'
import {
  _resetOverlayScopeTrackerForTest,
  getLastOverlayScopeTarget,
  installOverlayScopeTracker,
  overlayScopeTargetForTab,
} from '@/composables/overlayScope'
import { askUploadConflict, resolveUploadConflict, useUploadConflict, _resetUploadConflict } from '@/composables/useUploadConflict'
import { _resetHandlers } from '@/composables/useBackHandler'
import { resetEscapeLayersForTest } from '@/utils/escapeStack'

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

const wideState = { isWideScreen: ref(false) }
vi.mock('@/composables/useWideScreenLayout', () => ({
  getWideScreenState: () => wideState,
}))

let wrapper: VueWrapper<any> | null = null

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  document.body.querySelectorAll('.modal-overlay, .bs-overlay, .dlg-overlay').forEach((el) => el.remove())
  document.body.querySelectorAll('[data-test-scope]').forEach((el) => el.remove())
  const { state, resolve } = useDialog()
  if (state.value.visible) resolve(null)
  _resetHandlers()
  resetEscapeLayersForTest()
  _resetOverlayScopeTrackerForTest()
  _resetUploadConflict()
})

function mountTabWith(overlay: any, props: Record<string, unknown> = {}) {
  const Host = defineComponent({
    render() {
      return h(TabPanel, { tabId: 'settings', activeTab: 'settings' }, () => [overlay])
    },
  })
  return mount(Host, { attachTo: document.body })
}

describe('overlay scope — shells follow their panel', () => {
  it('mounts ModalDialog inside the TabPanel and marks it scoped', async () => {
    wrapper = mountTabWith(h(ModalDialog, { open: true, title: 'T' }, () => 'body'))
    await nextTick()
    await nextTick()

    const panel = wrapper.find('.tab-panel').element
    const overlay = document.body.querySelector('.modal-overlay') as HTMLElement | null
    expect(overlay).toBeTruthy()
    expect(overlay!.parentElement).toBe(panel)
    expect(overlay!.classList.contains('modal-overlay--scoped')).toBe(true)
  })

  it('mounts BottomSheet inside the TabPanel and marks it scoped', async () => {
    wrapper = mountTabWith(h(BottomSheet, { open: true, title: 'T' }, () => 'body'))
    await nextTick()
    await nextTick()

    const panel = wrapper.find('.tab-panel').element
    const overlay = document.body.querySelector('.bs-overlay') as HTMLElement | null
    expect(overlay).toBeTruthy()
    expect(overlay!.parentElement).toBe(panel)
    expect(overlay!.classList.contains('bs-overlay--scoped')).toBe(true)
  })

  it('leaves overlays outside any scope global (body, no scoped class)', async () => {
    wrapper = mount(defineComponent({
      render() {
        return h('div', [
          h(ModalDialog, { open: true, title: 'T' }, () => 'body'),
          h(BottomSheet, { open: true, title: 'T' }, () => 'body'),
        ])
      },
    }), { attachTo: document.body })
    await nextTick()
    await nextTick()

    const modal = document.body.querySelector('.modal-overlay') as HTMLElement | null
    const sheet = document.body.querySelector('.bs-overlay') as HTMLElement | null
    expect(modal).toBeTruthy()
    expect(sheet).toBeTruthy()
    expect(modal!.parentElement).toBe(document.body)
    expect(sheet!.parentElement).toBe(document.body)
    expect(modal!.classList.contains('modal-overlay--scoped')).toBe(false)
    expect(sheet!.classList.contains('bs-overlay--scoped')).toBe(false)
  })

  it('explicit scopeTarget overrides the injected scope, null forces global', async () => {
    const external = document.createElement('div')
    external.dataset.testScope = 'external'
    document.body.appendChild(external)

    wrapper = mountTabWith(h(ModalDialog, { open: true, scopeTarget: external }, () => 'body'))
    await nextTick()
    await nextTick()
    const scoped = document.body.querySelector('.modal-overlay') as HTMLElement | null
    expect(scoped!.parentElement).toBe(external)
    expect(scoped!.classList.contains('modal-overlay--scoped')).toBe(true)
    wrapper.unmount()
    document.body.querySelectorAll('.modal-overlay').forEach((el) => el.remove())

    wrapper = mountTabWith(h(ModalDialog, { open: true, scopeTarget: null }, () => 'body'))
    await nextTick()
    await nextTick()
    const global = document.body.querySelector('.modal-overlay') as HTMLElement | null
    expect(global!.parentElement).toBe(document.body)
    expect(global!.classList.contains('modal-overlay--scoped')).toBe(false)
  })

  it('lets a TabPanel with overlayScope=false inherit the outer scope (chat pane pattern)', async () => {
    const target = document.createElement('div')
    target.dataset.testScope = 'right-pane'
    document.body.appendChild(target)

    wrapper = mount(OverlayScopeProvider, {
      props: { target },
      slots: {
        default: () => h(TabPanel, { tabId: 'chat', activeTab: 'chat', overlayScope: false }, () => [
          h(ModalDialog, { open: true }, () => 'body'),
        ]),
      },
      attachTo: document.body,
    })
    await nextTick()
    await nextTick()
    const overlay = document.body.querySelector('.modal-overlay') as HTMLElement | null
    expect(overlay).toBeTruthy()
    expect(overlay!.parentElement).toBe(target)
    expect(overlay!.classList.contains('modal-overlay--scoped')).toBe(true)
  })

  it('overlayScopeTargetForTab resolves a visible tab panel and ignores a hidden one', async () => {
    const activeTab = ref('settings')
    const Host = defineComponent({
      render() {
        return h(TabPanel, { tabId: 'settings', activeTab: activeTab.value }, () => [h('div', 'content')])
      },
    })
    wrapper = mount(Host, { attachTo: document.body })
    await nextTick()
    await nextTick()
    const panel = wrapper.find('.tab-panel').element
    expect(overlayScopeTargetForTab('settings')).toBe(panel)
    expect(overlayScopeTargetForTab('missing')).toBeNull()

    activeTab.value = 'other'
    await nextTick()
    expect(overlayScopeTargetForTab('settings')).toBeNull()
  })

  it('OverlayScopeProvider supplies a target element to descendants', async () => {
    const target = document.createElement('div')
    target.dataset.testScope = 'provider'
    document.body.appendChild(target)

    wrapper = mount(OverlayScopeProvider, {
      props: { target },
      slots: { default: () => h(ModalDialog, { open: true }, () => 'body') },
      attachTo: document.body,
    })
    await nextTick()
    await nextTick()
    const overlay = document.body.querySelector('.modal-overlay') as HTMLElement | null
    expect(overlay!.parentElement).toBe(target)
    expect(overlay!.classList.contains('modal-overlay--scoped')).toBe(true)
  })
})

describe('overlay scope — DialogOverlay follows useDialog caller scope', () => {
  function i18nPlugin() {
    return createI18n({ legacy: false, locale: 'en', messages: { en: {} } })
  }

  it('scopes a confirm dialog opened from a component inside TabPanel', async () => {
    const Inner = defineComponent({
      setup() {
        const dlg = useDialog()
        return () => h('button', { class: 'open-dlg', onClick: () => { void dlg.confirm('Sure?') } }, 'go')
      },
    })
    const Host = defineComponent({
      render() {
        return h(TabPanel, { tabId: 'settings', activeTab: 'settings' }, () => [h(Inner)])
      },
    })
    wrapper = mount(Host, { attachTo: document.body })
    const dialogHost = mount(DialogOverlay, {
      attachTo: document.body,
      global: { plugins: [i18nPlugin()] },
    })
    await nextTick()
    await wrapper.find('.open-dlg').trigger('click')
    await nextTick()
    await nextTick()

    const panel = wrapper.find('.tab-panel').element
    const overlay = document.body.querySelector('.dlg-overlay') as HTMLElement | null
    expect(overlay).toBeTruthy()
    expect(panel.contains(overlay)).toBe(true)
    expect(overlay!.closest('[data-overlay-scope]')).toBe(panel)
    expect(overlay!.classList.contains('dlg-overlay--scoped')).toBe(true)
    dialogHost.unmount()
  })

  it('keeps a closing dialog inside its panel for the whole leave transition', async () => {
    // VTU stubs <Transition> by default, which would remove the overlay in the
    // same tick and hide the bug. Run the real transition, and give it the 0.2s
    // opacity fade the stylesheet gives `.dlg-overlay` (jsdom computes no
    // duration on its own) so the leave window is actually observable.
    const realGetComputedStyle = window.getComputedStyle.bind(window)
    const styleSpy = vi.spyOn(window, 'getComputedStyle').mockImplementation((el: Element, pseudo?: string | null) => {
      const style = realGetComputedStyle(el, pseudo ?? undefined) as CSSStyleDeclaration
      if (!(el instanceof HTMLElement) || !el.classList.contains('dlg-overlay')) return style
      return new Proxy(style, {
        get(target, prop) {
          if (prop === 'transitionDuration') return '0.2s'
          if (prop === 'transitionDelay') return '0s'
          if (prop === 'transitionProperty') return 'opacity'
          const value = (target as unknown as Record<string | symbol, unknown>)[prop]
          return typeof value === 'function' ? value.bind(target) : value
        },
      }) as CSSStyleDeclaration
    })

    try {
      const Inner = defineComponent({
        setup() {
          const dlg = useDialog()
          return () => h('button', { class: 'open-dlg', onClick: () => { void dlg.confirm('Sure?') } }, 'go')
        },
      })
      const Host = defineComponent({
        render() {
          return h(TabPanel, { tabId: 'settings', activeTab: 'settings' }, () => [h(Inner)])
        },
      })
      wrapper = mount(Host, { attachTo: document.body })
      const dialogHost = mount(DialogOverlay, {
        attachTo: document.body,
        global: { plugins: [i18nPlugin()], stubs: { transition: false } },
      })
      await nextTick()
      await wrapper.find('.open-dlg').trigger('click')
      await nextTick()
      await nextTick()

      const panel = wrapper.find('.tab-panel').element
      const opened = document.body.querySelector('.dlg-overlay') as HTMLElement | null
      expect(panel.contains(opened!)).toBe(true)

      ;(document.body.querySelector('.dlg-ok') as HTMLElement).click()
      await nextTick()
      // The state drops its scope target at once, but the fading overlay must
      // not follow it: re-parenting into <body> removes the scoped class, and
      // the unscoped `position: fixed; inset: 0` mask then covers the whole
      // viewport for the rest of the fade instead of staying in its pane.
      expect(useDialog().state.value.scopeTarget ?? null).toBeNull()
      const leaving = document.body.querySelector('.dlg-overlay') as HTMLElement | null
      expect(leaving, 'overlay is still fading out').toBeTruthy()
      expect(leaving!.parentElement).toBe(panel)
      expect(leaving!.classList.contains('dlg-overlay--scoped')).toBe(true)

      // Past a couple of animation frames — the leave has committed its
      // leave-to state and the fade is still running.
      // Deliberate real-time wait: this test asserts the state MID-transition
      // (still present at 60ms, gone after 260ms). Vue's <Transition> is driven
      // by rAF + transitionend and does not progress under fake timers, so the
      // two fixed waits stay.
      await new Promise((resolve) => setTimeout(resolve, 60))
      const fading = document.body.querySelector('.dlg-overlay') as HTMLElement | null
      expect(fading, 'still fading mid-transition').toBeTruthy()
      expect(fading!.parentElement).toBe(panel)
      expect(fading!.classList.contains('dlg-overlay--scoped')).toBe(true)

      // Once the fade is over the overlay is gone.
      await new Promise((resolve) => setTimeout(resolve, 260))
      await nextTick()
      expect(document.body.querySelector('.dlg-overlay')).toBeNull()
      dialogHost.unmount()
    } finally {
      styleSpy.mockRestore()
    }
  })

  it('falls back to global when the captured panel is hidden (no invisible dialog)', async () => {
    const activeTab = ref('settings')
    const Inner = defineComponent({
      setup() {
        const dlg = useDialog()
        return () => h('button', { class: 'open-dlg', onClick: () => { void dlg.confirm('Sure?') } }, 'go')
      },
    })
    const Host = defineComponent({
      render() {
        return h(TabPanel, { tabId: 'settings', activeTab: activeTab.value }, () => [h(Inner)])
      },
    })
    wrapper = mount(Host, { attachTo: document.body })
    await nextTick()
    await nextTick()
    activeTab.value = 'other'
    await nextTick()
    await nextTick()

    await wrapper.find('.open-dlg').trigger('click')
    await nextTick()
    expect(useDialog().state.value.visible).toBe(true)
    expect(useDialog().state.value.scopeTarget).toBeNull()
  })

  it('keeps a confirm dialog opened outside any scope global', async () => {
    const Inner = defineComponent({
      setup() {
        const dlg = useDialog()
        return () => h('button', { class: 'open-dlg', onClick: () => { void dlg.confirm('Sure?') } }, 'go')
      },
    })
    wrapper = mount(Inner, { attachTo: document.body })
    const dialogHost = mount(DialogOverlay, {
      attachTo: document.body,
      global: { plugins: [i18nPlugin()] },
    })
    await wrapper.find('.open-dlg').trigger('click')
    await nextTick()
    await nextTick()

    const overlay = document.body.querySelector('.dlg-overlay') as HTMLElement | null
    expect(overlay).toBeTruthy()
    expect(overlay!.closest('[data-overlay-scope]')).toBeNull()
    expect(overlay!.classList.contains('dlg-overlay--scoped')).toBe(false)
    dialogHost.unmount()
  })
})

describe('overlay scope — interaction tracker for root singletons', () => {
  it('remembers a panel interaction, keeps it across teleported menus, clears on global surfaces', () => {
    installOverlayScopeTracker()
    const scope = document.createElement('div')
    scope.dataset.overlayScope = ''
    scope.dataset.testScope = 'tracker'
    const inside = document.createElement('button')
    scope.appendChild(inside)
    document.body.appendChild(scope)

    const menu = document.createElement('div')
    menu.className = 'popup-menu'
    menu.dataset.testScope = 'menu'
    document.body.appendChild(menu)

    const header = document.createElement('header')
    header.className = 'header'
    header.dataset.testScope = 'header'
    document.body.appendChild(header)

    inside.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    expect(getLastOverlayScopeTarget()).toBe(scope)

    menu.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    expect(getLastOverlayScopeTarget()).toBe(scope)

    header.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    expect(getLastOverlayScopeTarget()).toBeNull()

    // A hidden panel (v-show) is not picked up again.
    scope.style.display = 'none'
    inside.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    expect(getLastOverlayScopeTarget()).toBeNull()
  })

  it('treats the quote bar as a global surface, so a picker opened from it mounts at body', () => {
    // The bar is teleported to <body> above every pane. Something opened from
    // it (its 发送到 row) must NOT be scoped into the panel the selection was
    // made in: that panel is its own stacking context under the bar, so the
    // scoped picker would paint behind the bar instead of over it.
    installOverlayScopeTracker()
    const scope = document.createElement('div')
    scope.dataset.overlayScope = ''
    scope.dataset.testScope = 'panel'
    const inside = document.createElement('button')
    scope.appendChild(inside)
    document.body.appendChild(scope)

    const bar = document.createElement('div')
    bar.className = 'quote-question-bar'
    bar.dataset.testScope = 'bar'
    const action = document.createElement('button')
    bar.appendChild(action)
    document.body.appendChild(bar)

    inside.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    expect(getLastOverlayScopeTarget()).toBe(scope)

    action.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    expect(getLastOverlayScopeTarget()).toBeNull()
  })

  it('root upload-conflict prompt records the last interaction scope', async () => {
    installOverlayScopeTracker()
    const scope = document.createElement('div')
    scope.dataset.overlayScope = ''
    scope.dataset.testScope = 'upload'
    const button = document.createElement('button')
    scope.appendChild(button)
    document.body.appendChild(scope)

    button.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    const answer = askUploadConflict([{ name: 'a.txt', relpath: '', path: 'a.txt' }])
    expect(useDialogStateOfUploadConflict().scopeTarget).toBe(scope)
    resolveUploadConflict('cancel')
    await answer
  })
})

function useDialogStateOfUploadConflict() {
  return useUploadConflict().state.value
}
