import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import zh from '@/i18n/locales/zh'
import ProxyPortItem from '@/components/proxy/ProxyPortItem.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: { zh },
  missingWarn: false,
  fallbackWarn: false,
})

vi.mock('@/utils/clipboard', () => ({ copyText: vi.fn((_t: string, ok?: () => void) => ok?.()) }))

vi.mock('lucide-vue-next', () => {
  const stub = (name: string) => ({ name, template: `<span class="${name}" />` })
  return {
    ArrowRight: stub('icon-arrow-right'),
    Cable: stub('icon-cable'),
    Check: stub('icon-check'),
    CircleAlert: stub('icon-circle-alert'),
    Copy: stub('icon-copy'),
    Monitor: stub('icon-monitor'),
    Pencil: stub('icon-pencil'),
    Router: stub('icon-router'),
    Server: stub('icon-server'),
    PlugZap: stub('icon-plug-zap'),
    Trash2: stub('icon-trash'),
    RefreshCw: stub('icon-refresh-cw'),
    RotateCw: stub('icon-rotate-cw'),
    RotateCcw: stub('icon-rotate-ccw'),
  }
})

function mountItem(props: Record<string, any> = {}) {
  return mount(ProxyPortItem, {
    props: {
      port: 8080,
      localPort: 8080,
      host: '',
      name: '',
      protocol: 'tcp',
      direction: 'forward',
      targetKind: 'local',
      active: true,
      enabled: true,
      ...props,
    },
    global: { plugins: [i18n] },
  })
}

describe('ProxyPortItem', () => {
  it('renders the local port, protocol badge and flow endpoints', () => {
    // The badge reads the probed service, not a stored protocol choice.
    const w = mountItem({ detectedProtocol: 'https' })
    expect(w.find('.port-number').text()).toBe(':8080')
    const badge = w.find('.port-protocol')
    expect(badge.text()).toBe('HTTPS')
    // The protocol badge rides under the arrow, not in its own row.
    expect(w.find('.port-link').element.contains(badge.element)).toBe(true)
    // Left endpoint = where you visit it from, right endpoint = what it leads to.
    expect(w.find('.port-entry').text()).toContain('从这台设备访问')
    expect(w.find('.port-entry').text()).toContain('这台设备（当前客户端）')
    expect(w.find('.port-target').text()).toContain('Clawbench 服务端')
    expect(w.find('.port-target').text()).toContain('127.0.0.1')
    expect(w.find('.port-target').text()).toContain(':8080')
  })

  it('shows a plain TCP badge until the target was probed', () => {
    const w = mountItem({ protocol: 'tcp', detectedProtocol: '' })
    expect(w.find('.port-protocol').text()).toBe('TCP')
    expect(w.find('.port-protocol').classes()).toContain('tcp')
  })

  it('shows SSH for an ssh target and offers no browser open action for it', () => {
    const w = mountItem({ protocol: 'tcp', detectedProtocol: 'ssh', direction: 'forward' })
    expect(w.find('.port-protocol').text()).toBe('SSH')
    expect(w.find('[data-action="proxy-item-open"]').exists()).toBe(false)
  })

  it('keeps the browser open action for http / https targets', () => {
    for (const kind of ['http', 'https']) {
      const w = mountItem({ protocol: 'tcp', detectedProtocol: kind })
      expect(w.find('[data-action="proxy-item-open"]').exists()).toBe(true)
    }
  })

  it('shows a reverse mapping with this device as the target', () => {
    const w = mountItem({ direction: 'reverse', host: '127.0.0.1', port: 3000, localPort: 9001 })
    // The server listens; the arrow flips to the reverse color.
    expect(w.find('.port-entry').text()).toContain('在服务端上访问')
    expect(w.find('.port-entry').text()).toContain('Clawbench 服务端')
    expect(w.find('.port-entry').text()).toContain(':9001')
    expect(w.find('.port-link').classes()).toContain('is-reverse')
    expect(w.find('.port-target').text()).toContain('这台设备（当前客户端）')
    expect(w.find('.port-target').text()).toContain('127.0.0.1')
    expect(w.find('.port-target').text()).toContain(':3000')
  })

  it('shows the bridge name and marks an offline bridge as the peer', () => {
    const w = mountItem({
      direction: 'reverse', targetKind: 'bridge', deviceId: 'br-1', bridgeName: '办公室', bridgeOnline: false,
      host: '192.168.1.50', port: 22, localPort: 2222, active: false,
    })
    // The bridge IS the target device: offline state rides on the same line.
    expect(w.find('.port-target').text()).toContain('桥接器 · 办公室（离线）')
    expect(w.find('.port-target .peer-dot').exists()).toBe(true)
    expect(w.find('.port-target .port-ep-device').classes()).toContain('is-offline')
    expect(w.find('.port-target').text()).toContain('192.168.1.50')
    expect(w.find('.port-target').text()).toContain(':22')
    expect(w.find('.port-status').attributes('title')).toBe('对端离线')
    expect(w.find('.port-status').attributes('aria-label')).toBe('对端离线')
    expect(w.classes()).toContain('offline')
  })

  it('shows the state as a dot only, with the words in the title', () => {
    const w = mountItem({ active: true, direction: 'reverse', targetKind: 'bridge', deviceId: 'b', host: '1.1.1.1', port: 22 })
    // No visible state text: the dot sits between the icon and the name.
    expect(w.text()).not.toContain('可用')
    const dot = w.find('.port-head .port-status')
    expect(dot.exists()).toBe(true)
    expect(dot.attributes('title')).toBe('可用')
    expect(dot.classes()).toContain('active')
    const children = [...w.find('.port-head').element.children].map(el => el.className)
    expect(children[0]).toContain('port-icon')
    expect(children[1]).toContain('port-status')
    expect(children[2]).toContain('port-name')
    // No standalone toggle text: the header switch is the enable/disable control.
    expect(w.find('[data-action="proxy-item-toggle"]').exists()).toBe(false)
    expect(w.find('.toggle-switch').exists()).toBe(true)
  })

  it('renders the serial spec and keep-open tag', () => {
    const w = mountItem({
      protocol: 'serial', direction: 'reverse', targetKind: 'bridge', deviceId: 'br-1', bridgeName: '办公室',
      port: 0, host: '', name: 'Arduino',
      serial: { port: '/dev/ttyUSB0', baud: 115200, dataBits: 8, parity: 'none', stopBits: 1, flow: 'none', keepSecs: 60 },
    })
    expect(w.find('.port-protocol').text()).toBe('串口')
    expect(w.find('.port-target').text()).toContain('/dev/ttyUSB0')
    expect(w.find('.port-tags').text()).toContain('115200 8N1')
    expect(w.find('.port-tags').text()).toContain('独占 1 条 · 保持 60s')
  })

  it('uses "开终端" as the open action for serial and "打开" otherwise', () => {
    const serial = mountItem({ protocol: 'serial', direction: 'reverse', targetKind: 'bridge', deviceId: 'b' })
    expect(serial.find('[data-action="proxy-item-open"]').text()).toBe('开终端')
    const http = mountItem()
    expect(http.find('[data-action="proxy-item-open"]').text()).toBe('打开')
  })

  it('emits open with the local port', async () => {
    const w = mountItem({ localPort: 5173, port: 5173 })
    await w.find('[data-action="proxy-item-open"]').trigger('click')
    expect(w.emitted('open')![0]).toEqual([5173])
  })

  it('emits toggleEnabled with the new value', async () => {
    // The switch is the shared `SwitchControl` (`.settings-item__switch*`); its
    // `<input>` is the control, so drive it rather than the label (jsdom does
    // not forward a label click into the checkbox).
    const w = mountItem({ localPort: 8080, enabled: true })
    await w.find('.toggle-switch input').setValue(false)
    expect(w.emitted('toggleEnabled')![0]).toEqual([8080, false])

    const off = mountItem({ localPort: 8080, enabled: false })
    await off.find('.toggle-switch input').setValue(true)
    expect(off.emitted('toggleEnabled')![0]).toEqual([8080, true])
  })

  it('shows the tunnel failure reason on an enabled, not-active local row', () => {
    const w = mountItem({ active: false, enabled: true, tunnelReason: 'SSH 认证失败，请检查密码是否正确，或重新登录' })
    const alert = w.find('.port-alert')
    expect(alert.exists()).toBe(true)
    expect(alert.text()).toContain('SSH 认证失败')

    // Hidden when the row is up, disabled, or bound by a bridge.
    expect(mountItem({ active: true, tunnelReason: 'x' }).find('.port-alert').exists()).toBe(false)
    expect(mountItem({ active: false, enabled: false, tunnelReason: 'x' }).find('.port-alert').exists()).toBe(false)
    expect(mountItem({
      active: false, direction: 'reverse', targetKind: 'bridge', deviceId: 'b', host: '1.1.1.1', port: 22, tunnelReason: 'x',
    }).find('.port-alert').exists()).toBe(false)
  })

  it('status dot reflects the local probe, active flag and bridge offline state', () => {
    const title = (props: Record<string, any> = {}) => mountItem(props).find('.port-status').attributes('title')
    expect(title({ active: true })).toBe('可用')
    expect(title({ active: false })).toBe('未连通')
    expect(title({ withTunnelReady: true, tunnelReady: false } as any)).toBe('未连通')
    expect(title({ enabled: false })).toBe('已停用')
    expect(title({ targetKind: 'bridge', direction: 'reverse', deviceId: 'b', bridgeOnline: false, active: false }))
      .toBe('对端离线')
  })

  it('hides the open action and disables the switch for a disabled mapping', () => {
    const w = mountItem({ enabled: false })
    expect(w.find('[data-action="proxy-item-open"]').exists()).toBe(false)
    expect(w.find('.proxy-port-item').classes()).toContain('disabled')
  })

  it('emits test / edit / remove', async () => {
    const w = mountItem({ localPort: 8080 })
    // Icon-only test button: no text label, the words ride in title/aria-label.
    const testBtn = w.find('[data-action="proxy-item-test"]')
    expect(testBtn.text()).toBe('')
    expect(testBtn.find('.icon-plug-zap').exists()).toBe(true)
    expect(testBtn.attributes('title')).toBe('测试')
    await testBtn.trigger('click')
    await w.find('[data-action="proxy-item-edit"]').trigger('click')
    await w.find('[data-action="proxy-item-delete"]').trigger('click')
    expect(w.emitted('test')![0]).toEqual([8080])
    expect(w.emitted('edit')![0]).toEqual([8080])
    expect(w.emitted('remove')![0]).toEqual([8080])
  })

  it('keeps the copy server address button for reverse non-serial mappings only', () => {
    expect(mountItem({ direction: 'reverse', host: '127.0.0.1', port: 3000 }).find('.copy-address').exists()).toBe(true)
    expect(mountItem({ direction: 'forward' }).find('.copy-address').exists()).toBe(false)
    expect(mountItem({ protocol: 'serial', direction: 'reverse', targetKind: 'bridge', deviceId: 'b' }).find('.copy-address').exists()).toBe(false)
  })

  it('offers no browser Open action for reverse mappings (server-side listener)', () => {
    const local = mountItem({ direction: 'reverse', host: '127.0.0.1', port: 3000 })
    expect(local.find('[data-action="proxy-item-open"]').exists()).toBe(false)
    expect(local.find('.copy-address').exists()).toBe(true)

    const bridge = mountItem({
      direction: 'reverse', targetKind: 'bridge', deviceId: 'b', host: '192.168.1.5', port: 5000,
    })
    expect(bridge.find('[data-action="proxy-item-open"]').exists()).toBe(false)
    expect(bridge.find('.copy-address').exists()).toBe(true)

    // Serial keeps "open terminal" (the only meaningful action for a UART).
    const serial = mountItem({
      protocol: 'serial', direction: 'reverse', targetKind: 'bridge', deviceId: 'b', port: 0, host: '',
      serial: { port: '/dev/ttyUSB0', baud: 115200, dataBits: 8, parity: 'none', stopBits: 1, flow: 'none', keepSecs: 60 },
    })
    expect(serial.find('[data-action="proxy-item-open"]').text()).toBe('开终端')
  })

  it('hides the Test action where /api/connections/test would refuse', () => {
    // Forward local and bridge TCP mappings can be probed.
    expect(mountItem({ direction: 'forward' }).find('[data-action="proxy-item-test"]').exists()).toBe(true)
    expect(mountItem({ direction: 'reverse', targetKind: 'bridge', deviceId: 'b', host: '1.2.3.4', port: 22 })
      .find('[data-action="proxy-item-test"]').exists()).toBe(true)
    // Serial has no TCP target; a local reverse target lives behind a client.
    expect(mountItem({
      protocol: 'serial', direction: 'reverse', targetKind: 'bridge', deviceId: 'b', port: 0, host: '',
      serial: { port: '/dev/ttyUSB0', baud: 115200, dataBits: 8, parity: 'none', stopBits: 1, flow: 'none', keepSecs: 60 },
    }).find('[data-action="proxy-item-test"]').exists()).toBe(false)
    expect(mountItem({ direction: 'reverse', targetKind: 'local', host: '127.0.0.1', port: 3000 })
      .find('[data-action="proxy-item-test"]').exists()).toBe(false)
    // Disabled mappings do not offer Test either.
    expect(mountItem({ direction: 'forward', enabled: false }).find('[data-action="proxy-item-test"]').exists()).toBe(false)
  })

  it('emits reconnect from the per-mapping reconnect action', async () => {
    const w = mountItem({ localPort: 5173 })
    await w.find('[data-action="proxy-item-reconnect"]').trigger('click')
    expect(w.emitted('reconnect')![0]).toEqual([5173])
  })

  describe('source badge', () => {
    it('marks an auto-created mapping so a later disappearance is not a mystery', () => {
      const wrapper = mountItem({ source: 'auto' })
      const badge = wrapper.find('.port-source')
      expect(badge.exists()).toBe(true)
      expect(badge.text()).toBe('自动')
      expect(badge.attributes('title')).toContain('30 分钟')
    })

    it('does not badge a manual mapping', () => {
      const wrapper = mountItem({ source: 'manual' })
      expect(wrapper.find('.port-source').exists()).toBe(false)
    })

    it('treats an absent source as manual', () => {
      const wrapper = mountItem({})
      expect(wrapper.find('.port-source').exists()).toBe(false)
    })
  })
})
