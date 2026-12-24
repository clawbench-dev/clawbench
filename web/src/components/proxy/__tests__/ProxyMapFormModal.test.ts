import { describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import zh from '@/i18n/locales/zh'
import ProxyMapFormModal from '@/components/proxy/ProxyMapFormModal.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: { zh },
  missingWarn: false,
  fallbackWarn: false,
})

vi.mock('lucide-vue-next', () => {
  const stub = (name: string) => ({ name, template: '<span />' })
  return {
    AlertTriangle: stub('AlertTriangle'),
    Bot: stub('Bot'),
    Check: stub('Check'),
    ChevronDown: stub('ChevronDown'),
    Cpu: stub('Cpu'),
    HardDrive: stub('HardDrive'),
    Info: stub('Info'),
    Lightbulb: stub('Lightbulb'),
    MonitorSmartphone: stub('MonitorSmartphone'),
    Router: stub('Router'),
    Server: stub('Server'),
  }
})

vi.mock('@/components/common/MenuSelect.vue', () => ({
  default: {
    name: 'MenuSelect',
    props: ['modelValue', 'options', 'block', 'matchTriggerWidth', 'menuWidth'],
    emits: ['update:modelValue'],
    template: '<div class="menu-select-stub"><slot name="trigger" :open="false" :label="modelValue" /><div class="menu-select-options"><slot name="options" /></div></div>',
  },
}))

const mockNativeDeviceStatus = vi.fn(async () => null as { deviceId: string; connected: boolean } | null)
vi.mock('@/utils/clawbenchNative', () => ({
  nativeDeviceStatus: () => mockNativeDeviceStatus(),
}))

vi.mock('@/components/common/ModalDialog.vue', () => ({
  default: {
    name: 'ModalDialog',
    props: ['open'],
    template: '<div v-if="open"><slot name="header" /><slot /><slot name="footer" /></div>',
  },
}))

const DEVICES = [
  { id: 'br-conn', name: '办公室开发机', kind: 'connector', online: true },
  { id: 'dev-native', name: '我的手机', kind: 'native', online: false },
]

function mountForm(props: Record<string, unknown> = {}) {
  return mount(ProxyMapFormModal, {
    props: { open: true, bridges: DEVICES, ...props },
    global: { plugins: [i18n] },
  })
}

describe('ProxyMapFormModal direction / peer copy', () => {
  it('names the two directions by what they do, without jargon', () => {
    const w = mountForm()
    const opts = w.findAll('#map-direction option').map(o => o.text())
    expect(opts).toEqual(['让外部网络访问服务端', '让服务端访问外部网络'])
    for (const o of opts) {
      expect(o).not.toContain('ssh')
      expect(o).not.toContain('反向')
      expect(o).not.toContain('对端')
    }
  })

  it('explains the chosen direction in a banner below the select and switches with it', async () => {
    const w = mountForm()
    const banner = w.find('[data-role="direction-banner"]')
    expect(banner.exists()).toBe(true)
    expect(banner.text()).toContain('ClawBench 客户端与服务端之间建好隧道')

    await w.find('#map-direction').setValue('reverse')
    const after = w.find('[data-role="direction-banner"]').text()
    expect(after).toContain('在外部网络里放一台桥接器')
    expect(after).not.toContain('ssh')
  })

  it('offers one device picker (this client + every client / bridge) in both directions', async () => {
    const w = mountForm()
    // The old "转给谁" select is gone: one picker replaces it.
    expect(w.find('#map-peer').exists()).toBe(false)
    expect(w.find('#map-bridge').exists()).toBe(false)

    const opts = w.findAll('[data-role="device"] .map-device-option')
    expect(opts.map(o => o.text().replace(/\s+/g, ''))).toEqual([
      '客户端本机',
      '办公室开发机桥接器',
      '我的手机客户端',
    ])
    // State dot: green online, red offline.
    expect(opts[0].find('.map-device-dot').classes()).toContain('on')
    expect(opts[1].find('.map-device-dot').classes()).toContain('on')
    expect(opts[2].find('.map-device-dot').classes()).not.toContain('on')

    await w.find('#map-direction').setValue('reverse')
    expect(w.find('[data-role="device"]').exists()).toBe(true)
  })

  it('submits targetKind local for this client and bridge + deviceId for a picked device', async () => {
    const w = mountForm()
    await w.find('#map-port').setValue('22')
    // Default: this client.
    await w.find('[data-action="proxy-save"]').trigger('click')
    let payload = w.emitted('submit')!.at(-1)![0].payload
    expect(payload.targetKind).toBe('local')
    expect(payload.deviceId).toBe('')

    // Pick the connector bridge.
    await w.find('[data-role="device"] .map-device-option[data-device-id="br-conn"]').trigger('click')
    await w.find('[data-action="proxy-save"]').trigger('click')
    payload = w.emitted('submit')!.at(-1)![0].payload
    expect(payload.targetKind).toBe('bridge')
    expect(payload.deviceId).toBe('br-conn')
  })

  it('tags this machine\'s own device row as 本机 instead of adding a duplicate row', async () => {
    mockNativeDeviceStatus.mockResolvedValue({ deviceId: 'l-mine', connected: true })
    const w = mountForm({
      bridges: [
        { id: 'dev-me', name: '我的电脑', kind: 'native', online: true, local_id: 'l-mine' },
        { id: 'br-conn', name: '办公室开发机', kind: 'connector', online: true },
        { id: 'dev-other', name: '别人的手机', kind: 'native', online: false, local_id: 'l-other' },
      ],
    })
    await flushPromises()

    const opts = w.findAll('[data-role="device"] .map-device-option')
    // Exactly one row per device: no extra synthetic "客户端 · 本机" entry.
    expect(opts).toHaveLength(3)
    expect(opts[0].text().replace(/\s+/g, '')).toBe('我的电脑客户端本机')
    expect(opts[1].text().replace(/\s+/g, '')).toBe('办公室开发机桥接器')
    expect(opts[2].text().replace(/\s+/g, '')).toBe('别人的手机客户端')
    // The local row still submits as the local target (value '').
    expect(opts[0].attributes('data-device-id')).toBe('')
    mockNativeDeviceStatus.mockResolvedValue(null)
  })

  it('explains what the device picker means, without ssh jargon', () => {
    const w = mountForm()
    const peerBanner = w.find('[data-role="peer-banner"]')
    expect(peerBanner.exists()).toBe(true)
    expect(peerBanner.text()).toContain('这条映射的另一端是谁')
    expect(peerBanner.text()).not.toContain('ssh')
  })

  it('names the field first, splits host and port onto their own rows and keeps explanations out of the labels', () => {
    const w = mountForm()
    // Name moved to the top.
    const fields = w.findAll('.map-form > .map-field, .map-form > div')
    const firstField = fields[0]
    expect(firstField.find('#map-name').exists()).toBe(true)

    // Host and port are no longer in one grid row; each has its own banner.
    expect(w.find('.map-grid-2 #map-host').exists()).toBe(false)
    expect(w.find('#map-host').element.closest('.map-field')?.textContent).not.toContain('127.0.0.1（')
    expect(w.find('label[for="map-host"]').text()).toBe('目标主机')
    expect(w.find('label[for="map-port"]').text()).toBe('目标端口 *')
    expect(w.find('[data-role="host-banner"]').text()).toContain('127.0.0.1')
    expect(w.find('[data-role="port-banner"]').text()).toContain('端口号')
  })

  it('drops the two protocol hints that were deleted on purpose', () => {
    const w = mountForm()
    const body = w.text()
    expect(body).not.toContain('自动识别')
    expect(body).not.toContain('串口映射必须是')
  })

  it('opens the two direction examples from the button beside the direction select', async () => {
    const w = mountForm()
    expect(w.text()).not.toContain('两个方向是什么样')

    await w.find('[data-action="proxy-direction-examples"]').trigger('click')
    const body = w.text()
    expect(body).toContain('两个方向是什么样')
    expect(body).toContain('让外部网络访问服务端')
    expect(body).toContain('让服务端访问外部网络')
    expect(body).toContain('路由器后台')
    expect(body).toContain('机房里的设备')

    await w.find('[data-action="proxy-examples-close"]').trigger('click')
    expect(w.text()).not.toContain('两个方向是什么样')
  })

  it('keeps jargon out of the other direction hints', () => {
    const zhMsgs = zh as any
    for (const key of ['directionForwardHint', 'directionReverseHint']) {
      expect(zhMsgs.proxy[key]).not.toContain('ssh')
    }
  })
})
