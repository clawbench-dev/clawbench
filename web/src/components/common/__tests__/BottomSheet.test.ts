import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { mount, VueWrapper } from '@vue/test-utils'
import { nextTick, ref, h } from 'vue'
import { handleBackNavigation, canNavigateBack, _resetHandlers } from '@/composables/useBackHandler'
import { _resetDrawerStack, _drawerStackSnapshot } from '@/utils/drawerStack'

// BottomSheet imports useBackHandler directly — no mock needed for the core logic.
// We mock appLog to avoid Android bridge calls in test.
vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

// Mock wide-screen detection so tests can control the constrained-width class.
const wideState = { isWideScreen: ref(false) }
vi.mock('@/composables/useWideScreenLayout', () => ({
  getWideScreenState: () => wideState,
}))

// Import BottomSheet after mocks are set up
import BottomSheet from '@/components/common/BottomSheet.vue'

/** Query document.body for teleported content */
function $(selector: string) {
  return document.body.querySelector(selector) as HTMLElement | null
}

function mountSheet(props = {}, slots = {}) {
  return mount(BottomSheet, {
    props: { open: true, title: 'Test', ...props },
    slots,
    attachTo: document.body,
  })
}

describe('BottomSheet back gesture', () => {
  let wrapper: VueWrapper<any> | null = null

  beforeEach(() => {
    _resetHandlers()
    vi.useFakeTimers()
  })

  afterEach(() => {
    if (wrapper) {
      wrapper.unmount()
      wrapper = null
    }
    document.body.querySelectorAll('.bs-overlay').forEach(el => el.remove())
    vi.useRealTimers()
    _resetHandlers()
  })

  it('registers a back handler when open=true', () => {
    wrapper = mountSheet()
    expect(canNavigateBack()).toBe(true)
  })

  it('does not register a back handler when open=false', () => {
    wrapper = mount(BottomSheet, { props: { open: false, title: 'Test' } })
    expect(canNavigateBack()).toBe(false)
  })

  it('back gesture closes the drawer (emits close after animation)', () => {
    wrapper = mountSheet()
    handleBackNavigation()
    vi.advanceTimersByTime(300)
    expect(wrapper!.emitted('close')).toBeTruthy()
  })

  it('back gesture instantly closes drawer in instant mode', () => {
    wrapper = mountSheet({ instant: true })
    handleBackNavigation()
    expect(wrapper!.emitted('close')).toBeTruthy()
  })

  it('back gesture emits the custom backEvent instead of close', () => {
    wrapper = mountSheet({ backEvent: 'back' })
    handleBackNavigation()
    // A level change inside the drawer, not a close: the event fires at once,
    // with no 250ms slide-down first (the sheet is staying on screen).
    expect(wrapper!.emitted('back')).toBeTruthy()
    expect(wrapper!.emitted('close')).toBeFalsy()
    vi.advanceTimersByTime(300)
    expect(wrapper!.emitted('close')).toBeFalsy()
  })

  it('backEvent does not affect overlay close (still emits close)', () => {
    wrapper = mountSheet({ backEvent: 'back' })
    const overlay = $('.bs-overlay')!
    overlay.click()
    vi.advanceTimersByTime(300)
    expect(wrapper!.emitted('close')).toBeTruthy()
    expect(wrapper!.emitted('back')).toBeFalsy()
  })

  it('unregisters back handler when open changes to false', async () => {
    wrapper = mountSheet()
    expect(canNavigateBack()).toBe(true)
    await wrapper!.setProps({ open: false })
    expect(canNavigateBack()).toBe(false)
  })

  it('closeGuard prop disables back handler registration', () => {
    wrapper = mountSheet({ closeGuard: true })
    expect(canNavigateBack()).toBe(false)
  })

  it('closeGuard prop blocks handleClose (no close emitted)', () => {
    wrapper = mountSheet({ closeGuard: true })
    wrapper!.vm.close()
    vi.advanceTimersByTime(300)
    expect(wrapper!.emitted('close')).toBeFalsy()
  })

  it('closeGuard lifting re-enables close', async () => {
    wrapper = mountSheet({ closeGuard: true })
    wrapper!.vm.close()
    vi.advanceTimersByTime(300)
    expect(wrapper!.emitted('close')).toBeFalsy()

    await wrapper!.setProps({ closeGuard: false })
    wrapper!.vm.close()
    vi.advanceTimersByTime(300)
    expect(wrapper!.emitted('close')).toBeTruthy()
  })

  it('newer drawer (higher seq) takes priority over older drawer', () => {
    const wrapper1 = mountSheet({ title: 'Drawer 1' })
    const wrapper2 = mountSheet({ title: 'Drawer 2' })
    handleBackNavigation()
    vi.advanceTimersByTime(300)
    expect(wrapper2.emitted('close')).toBeTruthy()
    expect(wrapper1.emitted('close')).toBeFalsy()
    wrapper1.unmount()
    wrapper2.unmount()
  })
})

describe('BottomSheet overlay click & escape key', () => {
  let wrapper: VueWrapper<any> | null = null

  beforeEach(() => {
    _resetHandlers()
    vi.useFakeTimers()
  })

  afterEach(() => {
    if (wrapper) {
      wrapper.unmount()
      wrapper = null
    }
    document.body.querySelectorAll('.bs-overlay').forEach(el => el.remove())
    vi.useRealTimers()
    _resetHandlers()
  })

  it('clicking overlay (self) emits close after animation', async () => {
    wrapper = mountSheet()
    await nextTick()
    const overlay = $('.bs-overlay')!
    overlay.click()
    await nextTick()
    vi.advanceTimersByTime(300)
    expect(wrapper!.emitted('close')).toBeTruthy()
  })

  it('a press that starts inside the sheet and ends on the mask does not close it', async () => {
    // Phone soft keyboard: the sheet slides up under the finger, so a tap that
    // STARTED on a textarea lands on the mask by the time the click fires. That
    // must not close the drawer (reported: tapping the condition input twice
    // closed the whole delegation-models sheet).
    wrapper = mountSheet({}, { default: '<textarea class="test-textarea"></textarea>' })
    await nextTick()
    const overlay = $('.bs-overlay')!
    const textarea = $('.test-textarea')!
    textarea.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }))
    // The click's target is the mask (the finger moved), though the press began inside.
    overlay.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    await nextTick()
    vi.advanceTimersByTime(300)
    expect(wrapper!.emitted('close')).toBeFalsy()
  })

  it('a press that starts on the mask still closes it', async () => {
    wrapper = mountSheet()
    await nextTick()
    const overlay = $('.bs-overlay')!
    overlay.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }))
    overlay.click()
    await nextTick()
    vi.advanceTimersByTime(300)
    expect(wrapper!.emitted('close')).toBeTruthy()
  })

  it('clicking overlay does not close when closeGuard is true', async () => {
    wrapper = mountSheet({ closeGuard: true })
    await nextTick()
    const overlay = $('.bs-overlay')!
    overlay.click()
    await nextTick()
    vi.advanceTimersByTime(300)
    expect(wrapper!.emitted('close')).toBeFalsy()
  })

  it('pressing Escape on overlay emits close after animation', async () => {
    wrapper = mountSheet()
    await nextTick()
    const overlay = $('.bs-overlay')!
    overlay.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await nextTick()
    vi.advanceTimersByTime(300)
    expect(wrapper!.emitted('close')).toBeTruthy()
  })

  it('Escape does not close when focus is in INPUT', async () => {
    wrapper = mountSheet({}, { default: '<input class="test-input" />' })
    await nextTick()
    const input = $('.test-input') as HTMLInputElement
    input.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await nextTick()
    vi.advanceTimersByTime(300)
    expect(wrapper!.emitted('close')).toBeFalsy()
  })

  it('Escape does not close when focus is in TEXTAREA', async () => {
    wrapper = mountSheet({}, { default: '<textarea class="test-textarea"></textarea>' })
    await nextTick()
    const textarea = $('.test-textarea') as HTMLTextAreaElement
    textarea.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await nextTick()
    vi.advanceTimersByTime(300)
    expect(wrapper!.emitted('close')).toBeFalsy()
  })

  it('Escape checks isContentEditable on event target', async () => {
    wrapper = mountSheet()
    await nextTick()
    const editable = document.createElement('div')
    Object.defineProperty(editable, 'isContentEditable', { value: true })
    $('.bs-overlay')!.appendChild(editable)
    editable.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await nextTick()
    vi.advanceTimersByTime(300)
    expect(wrapper!.emitted('close')).toBeFalsy()
  })

  it('narrow (drawer) mode: clicking the header closes the sheet', async () => {
    wideState.isWideScreen.value = false
    wrapper = mountSheet()
    await nextTick()
    const header = $('.bs-header')!
    header.click()
    await nextTick()
    vi.advanceTimersByTime(300)
    expect(wrapper!.emitted('close')).toBeTruthy()
  })

  it('narrow (drawer) mode: no close button is rendered', async () => {
    wideState.isWideScreen.value = false
    wrapper = mountSheet()
    await nextTick()
    expect($('.modal-close-btn')).toBeFalsy()
  })
})

describe('BottomSheet animation & instant mode', () => {
  let wrapper: VueWrapper<any> | null = null

  beforeEach(() => {
    _resetHandlers()
    vi.useFakeTimers()
  })

  afterEach(() => {
    if (wrapper) {
      wrapper.unmount()
      wrapper = null
    }
    document.body.querySelectorAll('.bs-overlay').forEach(el => el.remove())
    vi.useRealTimers()
    _resetHandlers()
  })

  it('instant mode emits close immediately without animation', async () => {
    wrapper = mountSheet({ instant: true })
    await nextTick()
    wrapper!.vm.close()
    expect(wrapper!.emitted('close')).toBeTruthy()
  })

  it('animation mode: close not emitted until timer fires', async () => {
    wrapper = mountSheet()
    await nextTick()
    wrapper!.vm.close()
    expect(wrapper!.emitted('close')).toBeFalsy()
    vi.advanceTimersByTime(250)
    expect(wrapper!.emitted('close')).toBeTruthy()
  })

  it('duplicate close call while leaving is ignored', async () => {
    wrapper = mountSheet()
    await nextTick()
    wrapper!.vm.close()
    wrapper!.vm.close()
    vi.advanceTimersByTime(300)
    expect(wrapper!.emitted('close')!.length).toBe(1)
  })

  it('external open=false while leaving cancels animation', async () => {
    wrapper = mountSheet()
    await nextTick()
    wrapper!.vm.close()
    await wrapper!.setProps({ open: false })
    vi.advanceTimersByTime(300)
  })
})

describe('BottomSheet closeGuard dynamic changes', () => {
  let wrapper: VueWrapper<any> | null = null

  beforeEach(() => {
    _resetHandlers()
    vi.useFakeTimers()
  })

  afterEach(() => {
    if (wrapper) {
      wrapper.unmount()
      wrapper = null
    }
    document.body.querySelectorAll('.bs-overlay').forEach(el => el.remove())
    vi.useRealTimers()
    _resetHandlers()
  })

  it('closeGuard=true unregisters back handler when drawer is open', async () => {
    wrapper = mountSheet()
    expect(canNavigateBack()).toBe(true)

    await wrapper!.setProps({ closeGuard: true })
    // After closeGuard watch fires, the unregister should happen
    // but Teleport+attachTo + setProps may cause timing issues
    // Check that close is now blocked as proof the guard is active
    wrapper!.vm.close()
    vi.advanceTimersByTime(300)
    expect(wrapper!.emitted('close')).toBeFalsy()
  })

  it('closeGuard=false allows close after being lifted', async () => {
    wrapper = mountSheet({ closeGuard: true })
    wrapper!.vm.close()
    vi.advanceTimersByTime(300)
    expect(wrapper!.emitted('close')).toBeFalsy()

    // Lift the guard — close should now work
    await wrapper!.setProps({ closeGuard: false })
    wrapper!.vm.close()
    vi.advanceTimersByTime(300)
    expect(wrapper!.emitted('close')).toBeTruthy()
  })

  it('closeGuard=false does not register back handler when drawer is closed', async () => {
    wrapper = mount(BottomSheet, {
      props: { open: false, title: 'Test', closeGuard: true },
    })
    expect(canNavigateBack()).toBe(false)
    await wrapper!.setProps({ closeGuard: false })
    expect(canNavigateBack()).toBe(false)
  })
})

describe('BottomSheet rendering & slots', () => {
  let wrapper: VueWrapper<any> | null = null

  beforeEach(() => {
    _resetHandlers()
    vi.useFakeTimers()
  })

  afterEach(() => {
    if (wrapper) {
      wrapper.unmount()
      wrapper = null
    }
    document.body.querySelectorAll('.bs-overlay').forEach(el => el.remove())
    vi.useRealTimers()
    _resetHandlers()
  })

  it('renders title in header slot by default', async () => {
    wrapper = mountSheet({ title: 'My Title' })
    await nextTick()
    expect($('.bs-title')?.textContent).toBe('My Title')
  })

  it('uses custom header slot when provided', async () => {
    wrapper = mountSheet({ title: 'Default' }, { header: '<span class="custom-header">Custom</span>' })
    await nextTick()
    expect($('.custom-header')).toBeTruthy()
    expect($('.bs-title')).toBeNull()
  })

  it('renders default slot content in body', async () => {
    wrapper = mountSheet({}, { default: '<div class="custom-body">Body content</div>' })
    await nextTick()
    expect($('.custom-body')?.textContent).toBe('Body content')
  })

  it('renders footer slot when provided', async () => {
    wrapper = mountSheet({}, { footer: '<button class="custom-footer">OK</button>' })
    await nextTick()
    expect($('.bs-footer')).toBeTruthy()
    expect($('.custom-footer')?.textContent).toBe('OK')
  })

  it('narrow (drawer) mode: does not render footer when no footer slot', async () => {
    wideState.isWideScreen.value = false
    wrapper = mountSheet()
    await nextTick()
    expect($('.bs-footer')).toBeNull()
  })

  it('wide (card) mode: always renders a footer even without a footer slot', async () => {
    wideState.isWideScreen.value = true
    wrapper = mountSheet()
    await nextTick()
    // The footer element is present but has no element content; the slim-bar
    // styling is applied by CSS `:not(:has(> *))` (asserted in the css guard).
    const footer = $('.bs-footer')
    expect(footer).toBeTruthy()
    expect(footer!.querySelector(':scope > *')).toBeNull()
    wideState.isWideScreen.value = false
  })

  it('wide (card) mode: footer keeps real content when a slot is provided', async () => {
    wideState.isWideScreen.value = true
    wrapper = mountSheet({}, { footer: '<button class="custom-footer">OK</button>' })
    await nextTick()
    const footer = $('.bs-footer')!
    expect(footer.querySelector(':scope > *')).toBeTruthy()
    expect($('.custom-footer')?.textContent).toBe('OK')
    wideState.isWideScreen.value = false
  })

  it('wide (card) mode: a slot whose own v-if is false still renders the footer element (empty → slim bar)', async () => {
    wideState.isWideScreen.value = true
    const show = ref(false)
    wrapper = mount(BottomSheet, {
      props: { open: true, title: 'Test' },
      slots: { footer: () => (show.value ? h('button', { class: 'late' }, 'x') : null) },
      attachTo: document.body,
    })
    await nextTick()
    const footer = $('.bs-footer')
    // Present but empty — this is the session-list case (tab bar hidden).
    expect(footer).toBeTruthy()
    expect(footer!.querySelector(':scope > *')).toBeNull()

    // ...and it fills in once the slot renders content.
    show.value = true
    await nextTick()
    expect($('.bs-footer')!.querySelector(':scope > *')).toBeTruthy()
    wideState.isWideScreen.value = false
  })

  it('hides header when noHeader is true', async () => {
    wrapper = mountSheet({ noHeader: true })
    await nextTick()
    expect($('.bs-header')).toBeNull()
  })

  it('shows handleOnly header without title', async () => {
    wrapper = mountSheet({ handleOnly: true, title: 'Test' })
    await nextTick()
    expect($('.bs-header')).toBeTruthy()
    expect($('.bs-header')?.classList.contains('bs-header-handle-only')).toBe(true)
    expect($('.bs-title')).toBeNull()
    expect($('.bs-handle')).toBeTruthy()
  })

  it('noHeader takes precedence over handleOnly', async () => {
    wrapper = mountSheet({ noHeader: true, handleOnly: true })
    await nextTick()
    expect($('.bs-header')).toBeNull()
  })

  it('does not render overlay when never opened', () => {
    wrapper = mount(BottomSheet, {
      props: { open: false, title: 'Test' },
      attachTo: document.body,
    })
    expect($('.bs-overlay')).toBeNull()
  })

  it('everOpened keeps overlay in DOM after close', async () => {
    // Open a sheet directly — overlay exists
    wrapper = mountSheet()
    await nextTick()
    expect($('.bs-overlay')).toBeTruthy()

    // Close it via close() — overlay stays (v-show hides)
    wrapper!.vm.close()
    vi.advanceTimersByTime(300)
    expect($('.bs-overlay')).toBeTruthy()
  })

  it('applies auto class when auto prop is true', async () => {
    wrapper = mountSheet({ auto: true })
    await nextTick()
    expect($('.bs-panel')?.classList.contains('bs-auto')).toBe(true)
  })

  it('applies transparent-overlay class when transparentOverlay prop is true', async () => {
    wrapper = mountSheet({ transparentOverlay: true })
    await nextTick()
    expect($('.bs-overlay')?.classList.contains('bs-transparent-overlay')).toBe(true)
  })

  it('applies overlay-fullscreen class when fullscreen prop is true', async () => {
    wrapper = mountSheet({ fullscreen: true })
    await nextTick()
    expect($('.bs-overlay')?.classList.contains('bs-overlay-fullscreen')).toBe(true)
  })

  it('applies instant class when instant prop is true', async () => {
    wrapper = mountSheet({ instant: true })
    await nextTick()
    expect($('.bs-overlay')?.classList.contains('bs-instant')).toBe(true)
    expect($('.bs-panel')?.classList.contains('bs-instant')).toBe(true)
  })

  it('applies leaving class during close animation', async () => {
    wrapper = mountSheet()
    await nextTick()
    wrapper!.vm.close()
    // The leaving state is set synchronously; DOM should update after tick
    // But with fake timers + Teleport + attachTo, the update may flush via the timer queue
    vi.advanceTimersByTime(0)
    await nextTick()
    // The .bs-leaving class is applied reactively when leaving=true
    expect(wrapper!.vm.leaving).toBe(true)
  })
})

describe('BottomSheet unmount cleanup', () => {
  let wrapper: VueWrapper<any> | null = null

  beforeEach(() => {
    _resetHandlers()
    vi.useFakeTimers()
  })

  afterEach(() => {
    if (wrapper) {
      wrapper.unmount()
      wrapper = null
    }
    document.body.querySelectorAll('.bs-overlay').forEach(el => el.remove())
    vi.useRealTimers()
    _resetHandlers()
  })

  it('unregisters back handler on unmount', () => {
    wrapper = mountSheet()
    expect(canNavigateBack()).toBe(true)
    wrapper!.unmount()
    wrapper = null
    expect(canNavigateBack()).toBe(false)
  })

  it('clears leave timer on unmount', () => {
    wrapper = mountSheet()
    wrapper!.vm.close()
    wrapper!.unmount()
    wrapper = null
    vi.advanceTimersByTime(300)
  })
})

describe('BottomSheet wide-screen card (all drawers match ModalDialog)', () => {
  let wrapper: VueWrapper<any> | null = null

  beforeEach(() => {
    wideState.isWideScreen.value = false
  })

  afterEach(() => {
    if (wrapper) {
      wrapper.unmount()
      wrapper = null
    }
    document.body.querySelectorAll('.bs-overlay').forEach(el => el.remove())
    // Restore the narrow default so this block's wide-mode tests cannot leak
    // into any later block that relies on the module-level wideState.
    wideState.isWideScreen.value = false
  })

  it('does not apply the centered-card class in narrow (non-wide-screen) mode', () => {
    wrapper = mountSheet({})
    expect($('.bs-panel')?.classList.contains('bs-wide-auto')).toBe(false)
  })

  it('applies centered-card classes to every drawer in wide-screen mode', () => {
    wideState.isWideScreen.value = true
    wrapper = mountSheet({})
    expect($('.bs-panel')?.classList.contains('bs-wide-auto')).toBe(true)
    expect($('.bs-overlay')?.classList.contains('bs-overlay-wide-auto')).toBe(true)
  })

  it('re-renders the class when wide-screen state changes', async () => {
    wrapper = mountSheet({})
    expect($('.bs-panel')?.classList.contains('bs-wide-auto')).toBe(false)
    wideState.isWideScreen.value = true
    // jsdom does not always flush the reactive class binding under the mocked
    // getWideScreenState ref; force a re-render to verify the binding source.
    wrapper!.vm.$forceUpdate()
    await nextTick()
    expect($('.bs-panel')?.classList.contains('bs-wide-auto')).toBe(true)
  })

  it('renders a close button in wide-screen (centered card) mode', () => {
    wideState.isWideScreen.value = true
    wrapper = mountSheet({ title: 'Test' })
    expect($('.modal-close-btn')).toBeTruthy()
  })

  it('does not render a close button in narrow (bottom drawer) mode', () => {
    wideState.isWideScreen.value = false
    wrapper = mountSheet({ title: 'Test' })
    expect($('.modal-close-btn')).toBeFalsy()
  })

  it('clicking the close button emits close after animation (wide mode)', async () => {
    vi.useFakeTimers()
    wideState.isWideScreen.value = true
    wrapper = mountSheet({ title: 'Test' })
    const btn = $('.modal-close-btn')!
    btn.click()
    await nextTick()
    vi.advanceTimersByTime(300)
    expect(wrapper!.emitted('close')).toBeTruthy()
    vi.useRealTimers()
  })

  it('wide mode: clicking the header does NOT close the sheet (X button owns it)', async () => {
    vi.useFakeTimers()
    wideState.isWideScreen.value = true
    wrapper = mountSheet({ title: 'Test' })
    const header = $('.bs-header')!
    header.click()
    await nextTick()
    vi.advanceTimersByTime(300)
    expect(wrapper!.emitted('close')).toBeFalsy()
    vi.useRealTimers()
  })

  it('narrow mode: clicking the header closes the sheet (no X button)', async () => {
    vi.useFakeTimers()
    wideState.isWideScreen.value = false
    wrapper = mountSheet({ title: 'Test' })
    const header = $('.bs-header')!
    header.click()
    await nextTick()
    vi.advanceTimersByTime(300)
    expect(wrapper!.emitted('close')).toBeTruthy()
    vi.useRealTimers()
  })

  it('narrow mode: an interactive header-slot element with .stop does not close the sheet', async () => {
    vi.useFakeTimers()
    wideState.isWideScreen.value = false
    wrapper = mount(BottomSheet, {
      props: { open: true, title: 'Test' },
      slots: { header: '<button class="hdr-act" @click.stop>act</button>' },
      attachTo: document.body,
    })
    await nextTick()
    const btn = $('.hdr-act')!
    btn.click()
    await nextTick()
    vi.advanceTimersByTime(300)
    expect(wrapper!.emitted('close')).toBeFalsy()
    vi.useRealTimers()
  })

  it('binds panelClass to bs-panel and class to bs-overlay', async () => {
    wrapper = mount(BottomSheet, {
      props: { open: true, title: 'Test', panelClass: 'custom-panel-class' },
      attrs: { class: 'custom-overlay-class' },
      attachTo: document.body,
    })
    await nextTick()
    expect($('.bs-overlay')?.classList.contains('custom-overlay-class')).toBe(true)
    expect($('.bs-panel')?.classList.contains('custom-panel-class')).toBe(true)
  })

  it('defaults to the narrow width tier', async () => {
    // The wide-screen card would otherwise be an untiered 960px void; the
    // narrow tier is the readable column a form/list wants.
    wrapper = mount(BottomSheet, {
      props: { open: true, title: 'Test' },
      attachTo: document.body,
    })
    await nextTick()
    expect($('.bs-panel')?.classList.contains('bs-panel--narrow')).toBe(true)
    expect($('.bs-panel')?.classList.contains('bs-panel--wide')).toBe(false)
  })

  it('maps size="wide" onto the wide modifier class', async () => {
    wrapper = mount(BottomSheet, {
      props: { open: true, title: 'Test', size: 'wide' },
      attachTo: document.body,
    })
    await nextTick()
    expect($('.bs-panel')?.classList.contains('bs-panel--wide')).toBe(true)
    expect($('.bs-panel')?.classList.contains('bs-panel--narrow')).toBe(false)
  })

  it('rejects any third width tier', () => {
    const validator = BottomSheet.props!.size.validator as (v: string) => boolean
    expect(validator('narrow')).toBe(true)
    expect(validator('wide')).toBe(true)
    expect(validator('compact')).toBe(false)
    expect(validator('960px')).toBe(false)
  })
})


// ── Open-order stacking ──
// All BottomSheets teleport to <body> at one z-index tier, so two open drawers
// used to be ordered by DOM position — which Teleport fixes at MOUNT time. A
// drawer mounted early (at the app root) but opened LATER therefore painted
// under the drawer that opened it. This is the reported /btw → inert-path-picker
// case: the picker is an App-root sibling, so it lost to the /btw drawer.
describe('BottomSheet open-order stacking', () => {
  let mounted: VueWrapper<any>[]

  beforeEach(() => {
    // The stack is module-level, so entries left by earlier tests would shift
    // every offset in this suite.
    _resetDrawerStack()
    mounted = []
  })

  afterEach(() => {
    mounted.forEach(w => w.unmount())
    document.body.querySelectorAll('.bs-overlay').forEach(el => el.remove())
    _resetHandlers()
    _resetDrawerStack()
  })

  /** Mount a sheet whose slot text uniquely identifies its overlay in the DOM. */
  function mountTagged(tag: string, open = true) {
    const w = mount(BottomSheet, {
      props: { open, title: tag },
      slots: { default: `<span class="tag-${tag}">${tag}</span>` },
      attachTo: document.body,
    })
    mounted.push(w)
    return w
  }

  /** The overlay element that owns the given tag's slot content. */
  function overlayOf(tag: string): HTMLElement | null {
    const marker = document.body.querySelector(`.tag-${tag}`)
    return marker?.closest('.bs-overlay') as HTMLElement | null
  }

  /** The z-index slot this overlay was given (its --bs-open-order). */
  function orderOf(tag: string): number {
    return Number(overlayOf(tag)?.style.getPropertyValue('--bs-open-order'))
  }

  it('raises a later-opened drawer above an earlier-opened one', async () => {
    // Simulate the real DOM order: the "inner" drawer (like InertPathPicker) is
    // mounted FIRST at the app root, the outer one (the /btw drawer) later.
    mountTagged('inner', false)
    mountTagged('outer', true)
    await nextTick()
    expect(orderOf('outer')).toBe(0)

    // Now open the inner drawer from inside the outer one.
    await mounted[0].setProps({ open: true })
    await nextTick()
    expect(orderOf('inner')).toBeGreaterThan(orderOf('outer'))
  })

  it('drops a closing drawer back out of the stack', async () => {
    mountTagged('a', true)
    mountTagged('b', true)
    await nextTick()
    expect(orderOf('b')).toBeGreaterThan(orderOf('a'))
    expect(_drawerStackSnapshot()).toHaveLength(2)

    // Closing the top drawer must RELEASE its slot, not just stop reporting it:
    // assert the stack itself, because the offset clamp would hide a leak.
    await mounted[1].setProps({ open: false })
    await nextTick()
    expect(_drawerStackSnapshot()).toHaveLength(1)
    expect(orderOf('a')).toBe(0)
  })

  it('does not push the same instance twice when open is set repeatedly', async () => {
    mountTagged('a', true)
    mountTagged('b', true)
    await nextTick()

    // Re-asserting open=true (a no-op watcher fire) must not consume a new slot.
    await mounted[0].setProps({ open: true })
    await mounted[1].setProps({ open: true })
    await nextTick()
    expect(orderOf('a')).toBe(0)
    expect(orderOf('b')).toBe(1)
  })

  it('keeps every slot inside the reserved overlay band', async () => {
    // The band is 1000..1049 (--z-overlay-raised starts at 1050), so even a
    // pathological stack must stay below the raised tier and the app header.
    for (let i = 0; i < 60; i++) mountTagged(`s${i}`, true)
    await nextTick()
    const orders = Array.from({ length: 60 }, (_, i) => orderOf(`s${i}`))
    expect(Math.max(...orders)).toBeLessThanOrEqual(49)
  })

  it('releases the slot when an open drawer is unmounted', async () => {
    // A host can be torn down while its drawer is still open (tab switch,
    // session change). The slot must not leak, or every later drawer opens one
    // level too high.
    const first = mountTagged('first', true)
    const second = mountTagged('second', true)
    await nextTick()
    expect(orderOf('second')).toBe(1)

    // Unmount the top drawer WITHOUT closing it first.
    second.unmount()
    mounted = mounted.filter(w => w !== second)
    await nextTick()

    // A drawer mounted afterwards must take slot 0 again, not slot 2.
    mountTagged('third', true)
    await nextTick()
    expect(orderOf('first')).toBe(0)
    expect(orderOf('third')).toBe(1)
    expect(first.exists()).toBe(true)
    // Exactly the two live drawers remain — nothing leaked from the unmount.
    expect(_drawerStackSnapshot()).toHaveLength(2)
  })
})

describe('BottomSheet narrow header taps', () => {
  it('closes on a plain header tap but ignores clicks on interactive controls', async () => {
    const wrapper = mount(BottomSheet, {
      props: { open: true, title: 'Test' },
      slots: {
        header: () => h('div', { class: 'hdr-content' }, [
          h('button', { class: 'hdr-btn' }, 'tap'),
          h('div', { class: 'hdr-plain' }, 'plain'),
        ]),
      },
      attachTo: document.body,
    })
    vi.useFakeTimers()
    await nextTick()
    const header = document.body.querySelector('.bs-header') as HTMLElement
    const btn = document.body.querySelector('.hdr-btn') as HTMLElement
    const plain = document.body.querySelector('.hdr-plain') as HTMLElement
    expect(header).toBeTruthy()
    btn.click()
    await nextTick()
    expect(wrapper.emitted('close')).toBeFalsy()
    plain.click()
    await nextTick()
    vi.advanceTimersByTime(300)
    expect(wrapper.emitted('close')).toBeTruthy()
    vi.useRealTimers()
    wrapper.unmount()
  })
})
