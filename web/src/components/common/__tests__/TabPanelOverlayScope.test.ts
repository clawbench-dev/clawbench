import { describe, expect, it, vi, afterEach } from 'vitest'
import { defineComponent, h, nextTick, ref } from 'vue'
import { mount, VueWrapper } from '@vue/test-utils'
import TabPanel from '@/components/common/TabPanel.vue'
import BottomSheet from '@/components/common/BottomSheet.vue'
import ModalDialog from '@/components/common/ModalDialog.vue'
import { useTabDrawer, onTabSwitch, resetTabDrawerState } from '@/composables/useTabDrawer'
import { _resetHandlers } from '@/composables/useBackHandler'
import { resetEscapeLayersForTest } from '@/utils/escapeStack'

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

let wrapper: VueWrapper<any> | null = null

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  document.body.querySelectorAll('.bs-overlay, .modal-overlay').forEach((el) => el.remove())
  _resetHandlers()
  resetEscapeLayersForTest()
  resetTabDrawerState()
})

function overlayDisplay(selector: string): string {
  const el = document.body.querySelector(selector) as HTMLElement | null
  if (!el) return 'missing'
  return el.style.display
}

describe('TabPanel overlay scope', () => {
  it('hides and closes an unbound BottomSheet when its tab goes inactive', async () => {
    const activeTab = ref('settings')
    const open = ref(true)
    const Host = defineComponent({
      setup() {
        return { activeTab, open }
      },
      render() {
        return h(TabPanel, { tabId: 'settings', activeTab: activeTab.value }, () => [
          h(BottomSheet, { open: open.value, title: 'sheet', onClose: () => { open.value = false } }, () => 'sheet body'),
        ])
      },
    })
    wrapper = mount(Host, { attachTo: document.body })
    await nextTick()
    expect(overlayDisplay('.bs-overlay')).not.toBe('none')

    activeTab.value = 'chat'
    await nextTick()
    await nextTick()
    expect(open.value).toBe(false)
    expect(overlayDisplay('.bs-overlay')).toBe('none')

    activeTab.value = 'settings'
    await nextTick()
    // auto-closed: returning to the tab must not show the old sheet again.
    expect(overlayDisplay('.bs-overlay')).toBe('none')
  })

  it('hides and closes an unbound ModalDialog when its tab goes inactive', async () => {
    const activeTab = ref('settings')
    const open = ref(true)
    const Host = defineComponent({
      setup() {
        return { activeTab, open }
      },
      render() {
        return h(TabPanel, { tabId: 'settings', activeTab: activeTab.value }, () => [
          h(ModalDialog, { open: open.value, title: 'dialog', onClose: () => { open.value = false } }, () => 'dialog body'),
        ])
      },
    })
    wrapper = mount(Host, { attachTo: document.body })
    await nextTick()
    expect(overlayDisplay('.modal-overlay')).not.toBe('none')

    activeTab.value = 'chat'
    await nextTick()
    await nextTick()
    expect(open.value).toBe(false)
    expect(overlayDisplay('.modal-overlay')).toBe('none')
  })

  it('keeps explicit useTabDrawer autoRestore behaviour (hidden while away, restored on return)', async () => {
    const activeTab = ref('settings')
    let drawer!: ReturnType<typeof useTabDrawer>
    const Host = defineComponent({
      setup() {
        drawer = useTabDrawer('settings')
        drawer.open()
        return { activeTab, drawer }
      },
      render() {
        return h(TabPanel, { tabId: 'settings', activeTab: activeTab.value }, () => [
          h(BottomSheet, {
            open: drawer.effectiveOpen.value,
            title: 'restore sheet',
            onClose: () => drawer.close(),
          }, () => 'restore body'),
        ])
      },
    })
    resetTabDrawerState()
    onTabSwitch('settings')
    wrapper = mount(Host, { attachTo: document.body })
    await nextTick()
    expect(overlayDisplay('.bs-overlay')).not.toBe('none')

    activeTab.value = 'chat'
    onTabSwitch('chat')
    await nextTick()
    await nextTick()
    expect(overlayDisplay('.bs-overlay')).toBe('none')
    expect(drawer.isOpen.value).toBe(true)

    activeTab.value = 'settings'
    onTabSwitch('settings')
    await nextTick()
    await nextTick()
    expect(overlayDisplay('.bs-overlay')).not.toBe('none')
    expect(drawer.isOpen.value).toBe(true)
  })

  it('closes a dialog nested inside a teleported sheet when the tab changes', async () => {
    const activeTab = ref('settings')
    const sheetOpen = ref(true)
    const dialogOpen = ref(true)
    const Host = defineComponent({
      setup() {
        return { activeTab, sheetOpen, dialogOpen }
      },
      render() {
        return h(TabPanel, { tabId: 'settings', activeTab: activeTab.value }, () => [
          h(BottomSheet, { open: sheetOpen.value, title: 'sheet', onClose: () => { sheetOpen.value = false } }, () => [
            h(ModalDialog, { open: dialogOpen.value, title: 'nested', onClose: () => { dialogOpen.value = false } }, () => 'nested body'),
          ]),
        ])
      },
    })
    wrapper = mount(Host, { attachTo: document.body })
    await nextTick()
    expect(dialogOpen.value).toBe(true)

    activeTab.value = 'chat'
    await nextTick()
    await nextTick()
    expect(sheetOpen.value).toBe(false)
    expect(dialogOpen.value).toBe(false)
  })

  it('closes an unbound BottomSheet mounted open inside an inactive tab', async () => {
    const activeTab = ref('settings')
    const mounted = ref(false)
    const open = ref(true)
    const Host = defineComponent({
      setup() {
        return { activeTab, mounted, open }
      },
      render() {
        return h(TabPanel, { tabId: 'settings', activeTab: activeTab.value }, () => mounted.value
          ? [h(BottomSheet, { open: open.value, title: 'sheet', onClose: () => { open.value = false } }, () => 'sheet body')]
          : [])
      },
    })
    wrapper = mount(Host, { attachTo: document.body })
    await nextTick()
    activeTab.value = 'chat'
    await nextTick()
    mounted.value = true
    await nextTick()
    await nextTick()
    expect(open.value).toBe(false)
    expect(document.body.querySelector('.bs-overlay')).toBeNull()
  })

  it('closes an unbound ModalDialog mounted open inside an inactive tab', async () => {
    const activeTab = ref('settings')
    const mounted = ref(false)
    const open = ref(true)
    const Host = defineComponent({
      setup() {
        return { activeTab, mounted, open }
      },
      render() {
        return h(TabPanel, { tabId: 'settings', activeTab: activeTab.value }, () => mounted.value
          ? [h(ModalDialog, { open: open.value, title: 'dialog', onClose: () => { open.value = false } }, () => 'dialog body')]
          : [])
      },
    })
    wrapper = mount(Host, { attachTo: document.body })
    await nextTick()
    activeTab.value = 'chat'
    await nextTick()
    mounted.value = true
    await nextTick()
    await nextTick()
    expect(open.value).toBe(false)
    expect(document.body.querySelector('.modal-overlay')).toBeNull()
  })

  it('leaves overlays outside any TabPanel scope active (global overlays)', async () => {
    const closeSheet = vi.fn()
    const closeDialog = vi.fn()
    const Host = defineComponent({
      render() {
        return h('div', [
          h(BottomSheet, { open: true, title: 'sheet', onClose: closeSheet }, () => 'sheet body'),
          h(ModalDialog, { open: true, title: 'dialog', onClose: closeDialog }, () => 'dialog body'),
        ])
      },
    })
    wrapper = mount(Host, { attachTo: document.body })
    await nextTick()
    expect(overlayDisplay('.bs-overlay')).not.toBe('none')
    expect(overlayDisplay('.modal-overlay')).not.toBe('none')
    expect(closeSheet).not.toHaveBeenCalled()
    expect(closeDialog).not.toHaveBeenCalled()
  })
})
