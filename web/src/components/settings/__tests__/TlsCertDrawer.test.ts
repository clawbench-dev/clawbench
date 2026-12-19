import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import en from '@/i18n/locales/en'

const setServerValue = vi.fn()
const getServerValueWithDefault = vi.fn()
const toastShow = vi.fn()

vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({
    getServerValueWithDefault: (...args: unknown[]) => getServerValueWithDefault(...(args as [string])),
    setServerValue: (...args: unknown[]) => setServerValue(...(args as [string, unknown])),
  }),
}))
vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: toastShow }),
}))

const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })

// The certificate panel itself is covered by its own test; here it is an inert
// child so the assertions are about the drawer around it.
const TlsCertPanelStub = { name: 'TlsCertPanel', template: '<div class="tls-panel-stub" />' }
// BottomSheet teleports to body; a plain wrapper keeps the drawer's own content
// in the component tree for assertions.
const BottomSheetStub = {
  name: 'BottomSheet',
  props: ['open', 'title'],
  template: '<div class="sheet-stub"><slot /><slot name="footer" /></div>',
}

import TlsCertDrawer from '@/components/settings/TlsCertDrawer.vue'

function mountDrawer(props: Record<string, unknown> = {}) {
  return mount(TlsCertDrawer, {
    props: { open: true, ...props },
    global: {
      plugins: [i18n],
      stubs: { TlsCertPanel: TlsCertPanelStub, BottomSheet: BottomSheetStub },
    },
  })
}

describe('TlsCertDrawer', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    getServerValueWithDefault.mockReturnValue('/srv/tls')
    setServerValue.mockResolvedValue({ needsRestart: false, changedColdFields: [], warnings: [] })
  })

  it('renders the certificate panel inside the sheet', () => {
    const wrapper = mountDrawer()
    expect(wrapper.find('.tls-panel-stub').exists()).toBe(true)
  })

  // The panel reads the certificate state when it mounts, so opening the drawer
  // again has to remount it — otherwise a certificate generated meanwhile would
  // never reach the panel.
  it('only mounts the panel while the drawer is open', async () => {
    const closed = mountDrawer({ open: false })
    expect(closed.find('.tls-panel-stub').exists()).toBe(false)

    await closed.setProps({ open: true })
    expect(closed.find('.tls-panel-stub').exists()).toBe(true)
  })

  it('loads the stored certificate directory into the field', () => {
    const wrapper = mountDrawer()
    const input = wrapper.find('#tls-drawer-cert-dir').element as HTMLInputElement
    expect(input.value).toBe('/srv/tls')
    // Nothing changed yet → the save button is inert.
    expect((wrapper.find('[data-action="tls-dir-save"]').element as HTMLButtonElement).disabled).toBe(true)
  })

  it('saves the edited directory and emits no restart when the server needs none', async () => {
    const wrapper = mountDrawer()
    await wrapper.find('#tls-drawer-cert-dir').setValue('/data/certs')
    await wrapper.find('[data-action="tls-dir-save"]').trigger('click')
    await flushPromises()

    expect(setServerValue).toHaveBeenCalledWith('tls.cert_dir', '/data/certs')
    expect(wrapper.emitted('restartNeeded')).toBeUndefined()
  })

  it('asks for a restart when the new directory only applies after one', async () => {
    setServerValue.mockResolvedValueOnce({
      needsRestart: true,
      changedColdFields: ['tls.cert_dir'],
      warnings: [],
    })
    const wrapper = mountDrawer()
    await wrapper.find('#tls-drawer-cert-dir').setValue('/data/certs')
    await wrapper.find('[data-action="tls-dir-save"]').trigger('click')
    await flushPromises()

    expect(wrapper.emitted('restartNeeded')).toEqual([[['tls.cert_dir']]])
  })

  it('toasts the server warnings a save came back with', async () => {
    setServerValue.mockResolvedValueOnce({
      needsRestart: false,
      changedColdFields: [],
      warnings: ['nothing was written'],
    })
    const wrapper = mountDrawer()
    await wrapper.find('#tls-drawer-cert-dir').setValue('/data/certs')
    await wrapper.find('[data-action="tls-dir-save"]').trigger('click')
    await flushPromises()
    expect(toastShow).toHaveBeenCalledWith('nothing was written', expect.any(Object))
  })

  it('reports a failed save and falls back to the stored directory', async () => {
    setServerValue.mockRejectedValueOnce(new Error('nope'))
    const wrapper = mountDrawer()
    await wrapper.find('#tls-drawer-cert-dir').setValue('/data/certs')
    await wrapper.find('[data-action="tls-dir-save"]').trigger('click')
    await flushPromises()

    expect(toastShow).toHaveBeenCalledWith('Save failed', expect.any(Object))
    // The draft falls back to what is actually stored, not the rejected text.
    const input = wrapper.find('#tls-drawer-cert-dir').element as HTMLInputElement
    expect(input.value).toBe('/srv/tls')
  })
})
