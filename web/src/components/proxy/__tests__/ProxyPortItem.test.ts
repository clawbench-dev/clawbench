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
    Check: stub('icon-check'),
    Copy: stub('icon-copy'),
    Pencil: stub('icon-pencil'),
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
      protocol: 'http',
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
  it('renders the local port, protocol badge and direction', () => {
    const w = mountItem({ protocol: 'https' })
    expect(w.find('.port-number').text()).toBe('8080')
    expect(w.find('.port-protocol').text()).toBe('HTTPS')
    expect(w.find('.port-target-line').text()).toContain('服务器 → 本机')
  })

  it('shows a reverse mapping with the local-client peer', () => {
    const w = mountItem({ direction: 'reverse', host: '127.0.0.1', port: 3000 })
    expect(w.find('.port-target-line').text()).toContain('反向')
    expect(w.find('.port-target-line').text()).toContain('经 本机客户端')
    expect(w.find('.port-target-line').text()).toContain('127.0.0.1:3000')
  })

  it('shows the bridge name and marks an offline bridge as the peer', () => {
    const w = mountItem({
      direction: 'reverse', targetKind: 'bridge', deviceId: 'br-1', bridgeName: '办公室', bridgeOnline: false,
      host: '192.168.1.50', port: 22, active: false,
    })
    expect(w.find('.port-target-line').text()).toContain('经 办公室')
    // The offline marker rides on the target line, not in a second tag row.
    expect(w.find('.port-target-line').text()).toContain('离线')
    expect(w.find('.port-state-text').text()).toBe('对端离线')
    expect(w.classes()).toContain('offline')
    // One state readout only: no duplicate "对端离线" pill.
    expect(w.findAll('.port-tags').length).toBe(0)
  })

  it('shows the state exactly once (no duplicate pill in a tag row)', () => {
    const w = mountItem({ active: true, direction: 'reverse', targetKind: 'bridge', deviceId: 'b', host: '1.1.1.1', port: 22 })
    expect(w.text().split('可用').length - 1).toBe(1)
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
    expect(w.find('.port-target-line').text()).toContain('/dev/ttyUSB0')
    expect(w.find('.port-target-line').text()).toContain('115200 8N1')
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

  it('emits toggleEnabled with the inverted value', async () => {
    const w = mountItem({ localPort: 8080, enabled: true })
    await w.find('.toggle-switch').trigger('click')
    expect(w.emitted('toggleEnabled')![0]).toEqual([8080, false])

    const off = mountItem({ localPort: 8080, enabled: false })
    await off.find('.toggle-switch').trigger('click')
    expect(off.emitted('toggleEnabled')![0]).toEqual([8080, true])
  })

  it('status reflects the local probe, active flag and bridge offline state', () => {
    expect(mountItem({ active: true }).find('.port-state-text').text()).toBe('可用')
    expect(mountItem({ active: false }).find('.port-state-text').text()).toBe('未连通')
    expect(mountItem({ withTunnelReady: true, tunnelReady: false } as any).find('.port-state-text').text()).toBe('未连通')
    expect(mountItem({ enabled: false }).find('.port-state-text').text()).toBe('已停用')
    expect(mountItem({ targetKind: 'bridge', direction: 'reverse', deviceId: 'b', bridgeOnline: false, active: false })
      .find('.port-state-text').text()).toBe('对端离线')
  })

  it('hides the open action and disables the switch for a disabled mapping', () => {
    const w = mountItem({ enabled: false })
    expect(w.find('[data-action="proxy-item-open"]').exists()).toBe(false)
    expect(w.find('.proxy-port-item').classes()).toContain('disabled')
  })

  it('emits test / edit / remove', async () => {
    const w = mountItem({ localPort: 8080 })
    await w.find('[data-action="proxy-item-test"]').trigger('click')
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
})
