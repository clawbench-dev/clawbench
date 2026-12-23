import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { reactive, ref } from 'vue'
import zh from '@/i18n/locales/zh'

/**
 * Port mapping panel — the merged "Bridges / Mappings" page.
 *
 * The panel owns two tabs: bridges (from GET /api/connections/devices, with
 * per-bridge LAN scans) and mappings (from the usePortForward composable). These
 * tests pin the contract the design fixes:
 *   - the tab bar is always present, bridges is the default;
 *   - bridge cards expand and only standalone (connector) bridges can be revoked;
 *   - the scan drawer groups by device, shows mapped chips disabled and prefills
 *     the add-mapping form on a click;
 *   - the add/edit form submits targetKind/deviceId/serial per mapping kind;
 *   - tunnel banners ignore bridge mappings.
 */

// ── usePortForward mock ───────────────────────────────────────────────────
const state = {
  ports: ref<any[]>([]),
  detectedPorts: ref<any[]>([]),
  loading: ref(false),
  refreshing: ref(false),
  sshInfo: ref<any>(null),
  sshInfoResolved: ref(true),
  tunnelStatus: ref<'unknown' | 'ok' | 'disconnected' | 'degraded'>('ok'),
  tunnelChecking: ref(false),
  tunnelError: ref(''),
  tunnelErrorType: ref(''),
  activeTransport: ref('h2'),
  transportAllowsH2: ref(true),
  connectingPorts: ref(new Set<number>()),
  localReachable: ref(new Map<number, boolean>()),
  scanning: ref(false),
  hasScanned: ref(true),
  scanError: ref(''),
  lanInterfaces: ref<any[]>([]),
  lanSubnet: ref(''),
  lanDevices: ref<any[]>([]),
  lanScanning: ref(false),
  lanScanError: ref(''),
  lanScanTruncated: ref(false),
  lanScanSupported: ref(false),
}

const mockRegisterPort = vi.fn()
const mockUpdatePort = vi.fn()
const mockUnregisterPort = vi.fn()
const mockUnregisterAll = vi.fn()
const mockSetPortEnabled = vi.fn()
const mockRefresh = vi.fn(async () => {})
const mockOpenPortWithCheck = vi.fn(async () => {})
const mockDetectPorts = vi.fn(async () => {})
const mockRescanPorts = vi.fn(async () => {})
const mockScanLan = vi.fn(async () => {})
const mockLoadLanInterfaces = vi.fn(async () => {})

vi.mock('@/composables/usePortForward.ts', () => ({
  usePortForward: () => ({
    ...state,
    registerPort: mockRegisterPort,
    updatePort: mockUpdatePort,
    unregisterPort: mockUnregisterPort,
    unregisterAllPorts: mockUnregisterAll,
    setPortEnabled: mockSetPortEnabled,
    detectPorts: mockDetectPorts,
    rescanPorts: mockRescanPorts,
    checkTunnelHealth: vi.fn(),
    refreshPortForward: mockRefresh,
    transportAnnotation: () => '',
    openPortWithCheck: mockOpenPortWithCheck,
    loadLanInterfaces: mockLoadLanInterfaces,
    setLanSubnet: vi.fn(),
    scanLan: mockScanLan,
  }),
}))

// ── API mock ──────────────────────────────────────────────────────────────
const apiGet = vi.fn()
const apiPost = vi.fn()
const apiDelete = vi.fn()
vi.mock('@/utils/api', () => ({
  apiGet: (...args: unknown[]) => apiGet(...args),
  apiPost: (...args: unknown[]) => apiPost(...args),
  apiDelete: (...args: unknown[]) => apiDelete(...args),
  apiPut: vi.fn(),
}))

const openExternalUrl = vi.fn()
vi.mock('@/utils/externalLink', () => ({
  openExternalUrl: (...args: unknown[]) => openExternalUrl(...args),
}))

// ── UI services ───────────────────────────────────────────────────────────
const mockConfirm = vi.fn()
vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({ state: ref({ visible: false }), confirm: mockConfirm, prompt: vi.fn(), alert: vi.fn(), resolve: vi.fn() }),
}))

const mockToastShow = vi.fn()
vi.mock('@/composables/useToast.ts', () => ({
  useToast: () => ({ show: mockToastShow, dismiss: vi.fn() }),
}))

vi.mock('@/composables/useTabDrawer.ts', () => ({
  useTabDrawer: () => ({ effectiveOpen: ref(true), open: vi.fn(), close: vi.fn() }),
}))

const platform = { native: ref(false), android: ref(false), web: ref(true) }
vi.mock('@/composables/usePlatformDetect.ts', async () => {
  const { ref: r } = await import('vue')
  return {
    usePlatformDetect: () => ({
      isElectron: r(false),
      isAndroidApp: platform.android,
      isWebApp: platform.web,
      isNativeApp: platform.native,
      isTouchPrimary: r(false),
    }),
    isWindowsUA: false,
    isMacDesktopUA: false,
    isLinuxDesktopUA: false,
  }
})

vi.mock('@/utils/clawbenchNative', () => ({
  getNative: () => undefined,
}))

vi.mock('@/utils/portForwardUtils.ts', async () => {
  const actual = await vi.importActual<typeof import('@/utils/portForwardUtils.ts')>('@/utils/portForwardUtils.ts')
  return { ...actual, sshInstallHint: () => null }
})

vi.mock('@/utils/clipboard', () => ({ copyText: vi.fn((_t: string, ok?: () => void) => ok?.()) }))

vi.mock('lucide-vue-next', () => {
  const stub = (name: string) => ({ name, template: `<span class="${name}" />` })
  const names = [
    'XCircle', 'AlertTriangle', 'Info', 'Plus', 'Search', 'Lock', 'Smartphone', 'ChevronDown',
    'Cable', 'Server', 'CircleAlert', 'Settings', 'Trash2', 'Pencil', 'Copy', 'Check',
    'Link2', 'Network', 'RefreshCw', 'RotateCw', 'RotateCcw', 'Box', 'ExternalLink',
  ]
  return Object.fromEntries(names.map(n => [n, stub(n)]))
})

import ProxyPanelContent from '@/components/proxy/ProxyPanelContent.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: { zh },
  missingWarn: false,
  fallbackWarn: false,
})

const bridges = [
  { id: 'br-conn', name: '办公室开发机', kind: 'connector', platform: 'linux', capabilities: ['tcp_probe', 'lan_scan', 'tcp_stream', 'serial'], online: true, revoked: false, generation: 1 },
  { id: 'dev-native', name: '我的手机', kind: 'native', platform: 'android', capabilities: ['tcp_probe', 'lan_scan', 'serial'], online: false, revoked: false, generation: 1, localId: 'l-1' },
]

const forwardMapping = { localPort: 5173, port: 5173, host: '', name: 'Vite', protocol: 'http', direction: 'forward', targetKind: 'local', active: true, enabled: true }
const bridgeMapping = { localPort: 8080, port: 22, host: '192.168.1.50', name: '办公室 SSH', protocol: 'ssh', direction: 'reverse', targetKind: 'bridge', deviceId: 'br-conn', active: true, enabled: true }
const serialMapping = {
  localPort: 8081, port: 0, host: '', name: 'Arduino 串口', protocol: 'serial', direction: 'reverse', targetKind: 'bridge', deviceId: 'br-conn',
  serial: { port: '/dev/ttyUSB0', baud: 115200, dataBits: 8, parity: 'none', stopBits: 1, flow: 'none', keepSecs: 60 },
  active: true, enabled: true,
}

function mountPanel() {
  return mount(ProxyPanelContent, {
    props: { active: true },
    global: {
      plugins: [i18n],
      stubs: {
        ActionBar: { template: '<div class="ab"><slot /></div>' },
        ModalDialog: { props: ['open'], template: '<div v-if="open" class="modal-stub"><slot name="header" /><slot /><slot name="footer" /></div>' },
        BottomSheet: { props: ['open'], template: '<div v-if="open" class="sheet-stub"><slot name="header" /><slot /></div>' },
        PanelSkeleton: true,
        RefreshButton: { template: '<button class="rb" />' },
        CopyButton: { template: '<button class="copy-btn-stub" />' },
        EmptyState: { props: ['title', 'desc'], template: '<div class="empty-state"><slot name="action" /></div>' },
      },
    },
  })
}

async function openMapsTab(wrapper: ReturnType<typeof mountPanel>) {
  await wrapper.find('[data-tab="maps"]').trigger('click')
  await flushPromises()
}

describe('ProxyPanelContent — merged bridges/mappings page', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    state.ports.value = []
    state.detectedPorts.value = []
    state.loading.value = false
    state.tunnelStatus.value = 'ok'
    state.sshInfo.value = null
    state.lanDevices.value = []
    state.lanInterfaces.value = []
    state.lanSubnet.value = ''
    state.scanning.value = false
    state.lanScanSupported.value = false
    platform.native.value = false
    platform.web.value = true
    localStorage.removeItem('clawbench-proxy-bridges-expanded')
    apiGet.mockImplementation(async (url: string) => {
      if (url === '/api/connections/devices') return { devices: bridges }
      return {}
    })
    apiPost.mockResolvedValue({ ok: true, reachable: true, result: { devices: [] } })
    apiDelete.mockResolvedValue({ ok: true })
    mockConfirm.mockResolvedValue(true)
  })

  // ── Tabs ────────────────────────────────────────────────────────────────
  it('shows the two tabs with counts and lands on bridges by default', async () => {
    state.ports.value = [forwardMapping, bridgeMapping]
    const w = mountPanel()
    await flushPromises()

    expect(w.find('[data-tab="bridges"]').classes()).toContain('active')
    expect(w.find('[data-tab="bridges"]').text()).toContain('2')
    expect(w.find('[data-tab="maps"]').text()).toContain('2')
    expect(w.find('[data-pane="bridges"]').exists()).toBe(true)
    expect(w.find('[data-pane="maps"]').exists()).toBe(false)
  })

  it('switches to the mappings tab', async () => {
    state.ports.value = [forwardMapping]
    const w = mountPanel()
    await flushPromises()
    await openMapsTab(w)
    expect(w.find('[data-pane="maps"]').exists()).toBe(true)
    expect(w.find('.proxy-port-item').exists()).toBe(true)
  })

  // ── Bridges ─────────────────────────────────────────────────────────────
  it('loads bridges from /api/connections/devices and labels kind/online', async () => {
    const w = mountPanel()
    await flushPromises()
    expect(apiGet).toHaveBeenCalledWith('/api/connections/devices')
    const cards = w.findAll('.bridge-card')
    expect(cards).toHaveLength(2)
    const text = cards[0].text()
    expect(text).toContain('办公室开发机')
    expect(text).toContain('桥接器')
    expect(text).toContain('在线')
    expect(cards[1].text()).toContain('自动 · 已连接客户端')
    expect(cards[1].text()).toContain('离线')
  })

  it('opens the bridge download page through the external-link helper', async () => {
    // A `target="_blank"` anchor is dropped by the Electron window and the
    // Android WebView, so the button must route through openExternalUrl.
    const opened: string[] = []
    vi.mocked(openExternalUrl).mockImplementation((url: string) => { opened.push(url) })
    const w = mountPanel()
    await flushPromises()
    const btn = w.find('[data-action="bridge-download"]')
    expect(btn.exists()).toBe(true)
    await btn.trigger('click')
    expect(opened).toHaveLength(1)
    expect(opened[0]).toMatch(/^https?:\/\/[^/]+\/bridge\/$/)
    expect(opened[0].endsWith('/bridge/')).toBe(true)
    expect(w.find('a[href="/bridge/"]').exists()).toBe(false)
  })

  it('shows the empty state without a hint wall when there are no bridges', async () => {
    apiGet.mockImplementation(async (url: string) => {
      if (url === '/api/connections/devices') return { devices: [] }
      return {}
    })
    const w = mountPanel()
    await flushPromises()
    expect(w.find('[data-pane="bridges"] .empty-state').exists()).toBe(true)
    // The explanation lives in the empty state, not in three stacked hints.
    expect(w.findAll('[data-pane="bridges"] .proxy-hint').length).toBe(0)
    expect(w.find('[data-action="bridge-empty-add"]').exists()).toBe(true)
  })

  it('shortens the device id in the bridge header and keeps the full hash in the title', async () => {
    const w = mountPanel()
    await flushPromises()
    const id = w.find('.bridge-id')
    expect(id.text().length).toBeLessThan(16)
    expect(id.attributes('title')).toBe('br-conn')
  })

  it('expands a bridge card to show capabilities and its scan controls', async () => {
    const w = mountPanel()
    await flushPromises()
    expect(w.find('.bridge-body').exists()).toBe(false)
    await w.find('.bridge-head').trigger('click')
    expect(w.find('.bridge-body').exists()).toBe(true)
    expect(w.find('.bridge-body').text()).toContain('lan_scan')
  })

  it('disables scanning for an offline bridge and explains why', async () => {
    const w = mountPanel()
    await flushPromises()
    // Second card is the offline native one.
    await w.findAll('.bridge-head')[1].trigger('click')
    const body = w.findAll('.bridge-body')[0]
    expect(body.find('[data-action="bridge-scan"]').attributes('disabled')).toBeDefined()
    expect(body.text()).toContain('桥接器离线：扫描需要它在线。')
  })

  it('runs a bridge scan via POST /api/connections/scan and shows the summary', async () => {
    apiPost.mockImplementation(async (url: string) => {
      if (url === '/api/connections/scan') {
        return { ok: true, result: { devices: [{ ip: '192.168.1.50', ports: [{ port: 22, protocol: 'ssh' }] }] } }
      }
      return { ok: true }
    })
    const w = mountPanel()
    await flushPromises()
    await w.find('.bridge-head').trigger('click')
    await w.find('[data-action="bridge-scan"]').trigger('click')
    await flushPromises()
    expect(apiPost).toHaveBeenCalledWith('/api/connections/scan', { device_id: 'br-conn' })
    expect(w.find('.bridge-summary').text()).toContain('1')
    expect(w.find('[data-action="bridge-view-result"]').exists()).toBe(true)
  })

  it('lets standalone bridges be revoked after confirmation, and never native ones', async () => {
    const w = mountPanel()
    await flushPromises()
    await w.find('.bridge-head').trigger('click')
    const revoke = w.find('[data-action="bridge-revoke"]')
    expect(revoke.exists()).toBe(true)
    await revoke.trigger('click')
    await flushPromises()
    expect(apiDelete).toHaveBeenCalledWith('/api/connections/devices?device_id=br-conn')

    // Native bridge: no revoke button, explains it is not revocable.
    // The first card stayed expanded; the second body is the native one.
    await w.findAll('.bridge-head')[1].trigger('click')
    const nativeBody = w.findAll('.bridge-body')[1]
    expect(nativeBody.find('[data-action="bridge-revoke"]').exists()).toBe(false)
    expect(nativeBody.text()).toContain('不可撤销')
  })

  it('reconnects a bridge through POST /api/connections/devices/reconnect', async () => {
    apiPost.mockImplementation(async (url: string) => {
      if (url === '/api/connections/devices/reconnect') return { status: 'ok', device_id: 'br-conn' }
      return { ok: true, reachable: true }
    })
    const w = mountPanel()
    await flushPromises()
    await w.find('.bridge-head').trigger('click')
    const btn = w.find('[data-action="bridge-reconnect"]')
    expect(btn.exists()).toBe(true)
    await btn.trigger('click')
    await flushPromises()
    expect(apiPost).toHaveBeenCalledWith('/api/connections/devices/reconnect', { device_id: 'br-conn' })

    // Native entries also have Reconnect (offline → disabled) and no Revoke.
    await w.findAll('.bridge-head')[1].trigger('click')
    const nativeBody = w.findAll('.bridge-body')[1]
    const nativeReconnect = nativeBody.find('[data-action="bridge-reconnect"]')
    expect(nativeReconnect.exists()).toBe(true)
    expect(nativeReconnect.attributes('disabled')).toBeDefined()
    expect(nativeBody.find('[data-action="bridge-revoke"]').exists()).toBe(false)
  })

  it('sends an explicit server listening port for a reverse mapping when filled', async () => {
    mockRegisterPort.mockResolvedValue(9000)
    const w = mountPanel()
    await flushPromises()
    await openMapsTab(w)
    await w.find('[data-action="maps-add"]').trigger('click')
    await flushPromises()
    // Forward mappings do not expose the server listening port field.
    expect(w.find('[data-role="local-port"]').exists()).toBe(false)
    await w.find('[data-role="direction"]').setValue('reverse')
    await flushPromises()
    expect(w.find('[data-role="local-port"]').exists()).toBe(true)
    await w.find('[data-role="host"]').setValue('127.0.0.1')
    await w.find('[data-role="port"]').setValue('3000')
    await w.find('[data-role="local-port"]').setValue('9000')
    await w.find('[data-role="name"]').setValue('fixed port')
    await w.find('[data-action="proxy-save"]').trigger('click')
    await flushPromises()
    expect(mockRegisterPort).toHaveBeenCalledWith(
      3000, 'fixed port', 'http', '127.0.0.1', 'reverse',
      { targetKind: 'local', deviceId: '', serial: null, localPort: 9000 },
    )
  })

  it('generates a pairing code through POST /api/connections/pairing-codes with an empty body', async () => {
    apiPost.mockImplementation(async (url: string) => {
      if (url === '/api/connections/pairing-codes') return { code: 'ABCD-EFGH-IJKL-MNOP', expires_at: '2026-12-22T10:10:00Z' }
      return { ok: true }
    })
    const w = mountPanel()
    await flushPromises()
    await w.find('[data-action="bridge-add"]').trigger('click')
    await flushPromises()
    await w.find('[data-action="pair-generate"]').trigger('click')
    await flushPromises()
    expect(apiPost).toHaveBeenCalledWith('/api/connections/pairing-codes', {})
    const code = w.find('[data-role="pair-code"]')
    expect(code.text()).toBe('ABCD-EFGH-IJKL-MNOP')
    expect(w.find('[data-role="pair-cmd"]').text()).toContain('clawbench-bridge pair --server')
    // No fingerprint in the response (plain HTTP): the command carries none
    // and the pin hint must stay hidden.
    expect(w.find('[data-role="pair-cmd"]').text()).not.toContain('--fingerprint')
    expect(w.find('[data-role="pair-fingerprint-hint"]').exists()).toBe(false)
  })

  it('pins the server certificate in the pairing command when the server returns a fingerprint', async () => {
    const fp = 'AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99'
    apiPost.mockImplementation(async (url: string) => {
      if (url === '/api/connections/pairing-codes') {
        return { code: 'ABCD-EFGH-IJKL-MNOP', expires_at: '2026-12-22T10:10:00Z', fingerprint: fp }
      }
      return { ok: true }
    })
    const w = mountPanel()
    await flushPromises()
    await w.find('[data-action="bridge-add"]').trigger('click')
    await flushPromises()
    await w.find('[data-action="pair-generate"]').trigger('click')
    await flushPromises()
    const cmd = w.find('[data-role="pair-cmd"]').text()
    expect(cmd).toContain('clawbench-bridge pair --server')
    expect(cmd).toContain('--code ABCD-EFGH-IJKL-MNOP')
    expect(cmd).toContain(`--fingerprint "${fp}"`)
    expect(w.find('[data-role="pair-fingerprint-hint"]').exists()).toBe(true)
  })

  // ── Mappings list ───────────────────────────────────────────────────────
  it('renders mapping rows with peer, target and serial details', async () => {
    state.ports.value = [forwardMapping, bridgeMapping, serialMapping]
    const w = mountPanel()
    await flushPromises()
    await openMapsTab(w)
    const items = w.findAll('.proxy-port-item')
    expect(items).toHaveLength(3)
    // bridge mapping: bridge name + direction
    expect(items[1].text()).toContain('经 办公室开发机')
    expect(items[1].text()).toContain('192.168.1.50:22')
    // serial mapping: keeps-open tag and "open terminal" action
    expect(items[2].text()).toContain('独占 1 条 · 保持 60s')
    expect(items[2].find('[data-action="proxy-item-open"]').text()).toBe('开终端')
  })

  it('opens a serial mapping through the terminal event instead of a browser tab', async () => {
    state.ports.value = [serialMapping]
    const listener = vi.fn()
    window.addEventListener('clawbench-open-terminal-serial', listener)
    try {
      const w = mountPanel()
      await flushPromises()
      await openMapsTab(w)
      await w.find('[data-action="proxy-item-open"]').trigger('click')
      expect(listener).toHaveBeenCalledTimes(1)
      expect((listener.mock.calls[0][0] as CustomEvent).detail).toMatchObject({ localPort: 8081 })
      expect(mockOpenPortWithCheck).not.toHaveBeenCalled()
    } finally {
      window.removeEventListener('clawbench-open-terminal-serial', listener)
    }
  })

  it('opens a non-serial mapping through openPortWithCheck', async () => {
    state.ports.value = [forwardMapping]
    const w = mountPanel()
    await flushPromises()
    await openMapsTab(w)
    await w.find('[data-action="proxy-item-open"]').trigger('click')
    expect(mockOpenPortWithCheck).toHaveBeenCalledWith(5173, 'http', '')
  })

  it('tests a mapping by its local port and shows the verdict', async () => {
    state.ports.value = [forwardMapping]
    const w = mountPanel()
    await flushPromises()
    await openMapsTab(w)
    await w.find('[data-action="proxy-item-test"]').trigger('click')
    await flushPromises()
    expect(apiPost).toHaveBeenCalledWith('/api/connections/test', { local_port: 5173 })
    expect(mockToastShow).toHaveBeenCalledWith('TCP 可达', expect.objectContaining({ type: 'success' }))
  })

  it('clears all mappings only after confirmation', async () => {
    state.ports.value = [forwardMapping, bridgeMapping]
    mockConfirm.mockResolvedValue(false)
    const w = mountPanel()
    await flushPromises()
    await openMapsTab(w)
    await w.find('[data-action="maps-clear-all"]').trigger('click')
    expect(mockConfirm).toHaveBeenCalled()
    expect(mockUnregisterAll).not.toHaveBeenCalled()

    mockConfirm.mockResolvedValue(true)
    await w.find('[data-action="maps-clear-all"]').trigger('click')
    await flushPromises()
    expect(mockUnregisterAll).toHaveBeenCalledTimes(1)
  })

  it('asks for confirmation before deleting a mapping', async () => {
    state.ports.value = [forwardMapping]
    mockConfirm.mockResolvedValue(true)
    const w = mountPanel()
    await flushPromises()
    await openMapsTab(w)
    await w.find('[data-action="proxy-item-delete"]').trigger('click')
    await flushPromises()
    expect(mockConfirm).toHaveBeenCalled()
    expect(mockUnregisterPort).toHaveBeenCalledWith(5173)
  })

  // ── Add / edit form ─────────────────────────────────────────────────────
  it('submits a bridge mapping with targetKind, deviceId and serial fields', async () => {
    mockRegisterPort.mockResolvedValue(8080)
    const w = mountPanel()
    await flushPromises()
    await openMapsTab(w)
    await w.find('[data-action="maps-add"]').trigger('click')
    await flushPromises()

    expect(w.find('.map-form').exists()).toBe(true)
    // serial is not selectable until direction=reverse + peer=bridge
    expect(w.find('[data-role="protocol"] option[value="serial"]').attributes('disabled')).toBeDefined()

    await w.find('[data-role="direction"]').setValue('reverse')
    await w.find('[data-role="peer"]').setValue('bridge')
    await w.find('[data-role="bridge"]').setValue('br-conn')
    expect(w.find('[data-role="protocol"] option[value="serial"]').attributes('disabled')).toBeUndefined()
    await w.find('[data-role="protocol"]').setValue('serial')

    expect(w.find('[data-role="serial-fields"]').exists()).toBe(true)
    expect(w.find('[data-role="host"]').exists()).toBe(false)
    await w.find('[data-role="serial-port"]').setValue('/dev/ttyUSB0')
    await w.find('[data-role="baud"]').setValue('115200')
    await w.find('[data-role="keep-secs"]').setValue('60')
    await w.find('[data-role="name"]').setValue('Arduino')

    await w.find('[data-action="proxy-save"]').trigger('click')
    await flushPromises()

    expect(mockRegisterPort).toHaveBeenCalledWith(
      0, 'Arduino', 'serial', '', 'reverse',
      { targetKind: 'bridge', deviceId: 'br-conn', serial: expect.objectContaining({ port: '/dev/ttyUSB0', baud: 115200, keepSecs: 60 }) },
    )
  })

  it('offers existing bridge targets and fills the form from the chosen one', async () => {
    state.ports.value = [bridgeMapping]
    const w = mountPanel()
    await flushPromises()
    await openMapsTab(w)
    await w.find('[data-action="maps-add"]').trigger('click')
    await flushPromises()
    await w.find('[data-role="direction"]').setValue('reverse')
    await w.find('[data-role="peer"]').setValue('bridge')
    await w.find('[data-role="bridge"]').setValue('br-conn')
    await flushPromises()

    const labels = w.findAll('[data-role="target"] option').map(o => o.text())
    expect(labels.some(l => l.includes('192.168.1.50:22'))).toBe(true)

    await w.find('[data-role="target"]').setValue('ssh|192.168.1.50|22')
    await flushPromises()
    expect(w.find('[data-role="host"]').exists()).toBe(false)
    expect(w.find('[data-role="serial-fields"]').exists()).toBe(false)
    expect((w.find('[data-role="protocol"]').element as HTMLSelectElement).value).toBe('ssh')
  })

  it('submits a forward mapping with targetKind=local', async () => {
    mockRegisterPort.mockResolvedValue(3000)
    const w = mountPanel()
    await flushPromises()
    await openMapsTab(w)
    await w.find('[data-action="maps-add"]').trigger('click')
    await flushPromises()
    await w.find('[data-role="host"]').setValue('10.0.0.5')
    await w.find('[data-role="port"]').setValue('3000')
    await w.find('[data-role="name"]').setValue('api')
    await w.find('[data-action="proxy-save"]').trigger('click')
    await flushPromises()
    expect(mockRegisterPort).toHaveBeenCalledWith(
      3000, 'api', 'http', '10.0.0.5', 'forward',
      { targetKind: 'local', deviceId: '', serial: null },
    )
  })

  it('edits a mapping with PUT and locks the direction', async () => {
    state.ports.value = [bridgeMapping]
    mockUpdatePort.mockResolvedValue(undefined)
    const w = mountPanel()
    await flushPromises()
    await openMapsTab(w)
    await w.find('[data-action="proxy-item-edit"]').trigger('click')
    await flushPromises()
    expect(w.find('[data-role="direction"]').attributes('disabled')).toBeDefined()
    await w.find('[data-role="name"]').setValue('改名了')
    await w.find('[data-action="proxy-save"]').trigger('click')
    await flushPromises()
    expect(mockUpdatePort).toHaveBeenCalledWith(
      8080, 22, '192.168.1.50', '改名了', 'ssh', 'reverse',
      { targetKind: 'bridge', deviceId: 'br-conn', serial: null },
    )
  })

  // ── Scan drawer ─────────────────────────────────────────────────────────
  it('prefills a reverse local mapping from a LAN scan candidate', async () => {
    state.lanScanSupported.value = true
    state.lanInterfaces.value = [{ name: 'wlan0', ip: '192.168.1.10', cidr: '192.168.1.0/24' }]
    state.lanDevices.value = [{ ip: '192.168.1.20', ports: [{ port: 80, protocol: 'http' }, { port: 443, protocol: 'https' }] }]
    const w = mountPanel()
    await flushPromises()
    await openMapsTab(w)
    await w.find('[data-action="maps-scan"]').trigger('click')
    await flushPromises()
    // Server segment by default; switch to the LAN segment.
    await w.find('[data-action="scan-segment-lan"]').trigger('click')
    await flushPromises()
    // Only the first group is expanded by default.
    const chips = w.findAll('[data-action="scan-chip"]')
    expect(chips.length).toBe(2)
    await chips[0].trigger('click')
    await flushPromises()
    // The add form opened prefilled: reverse + local + host 192.168.1.20 + port 80.
    expect(w.find('.map-form').exists()).toBe(true)
    expect((w.find('[data-role="direction"]').element as HTMLSelectElement).value).toBe('reverse')
    expect((w.find('[data-role="host"]').element as HTMLInputElement).value).toBe('192.168.1.20')
    expect((w.find('[data-role="port"]').element as HTMLInputElement).value).toBe('80')
  })

  it('marks already-mapped scan chips disabled and groups by device', async () => {
    apiPost.mockImplementation(async (url: string) => {
      if (url === '/api/connections/scan') {
        return {
          ok: true,
          result: {
            devices: [
              { ip: '192.168.1.50', ports: [{ port: 22, protocol: 'ssh' }, { port: 80, protocol: 'http' }] },
              { ip: '192.168.1.51', ports: [{ port: 3000, protocol: 'http' }] },
            ],
          },
        }
      }
      return { ok: true }
    })
    state.ports.value = [bridgeMapping]
    const w = mountPanel()
    await flushPromises()
    await w.find('.bridge-head').trigger('click')
    await w.find('[data-action="bridge-scan"]').trigger('click')
    await flushPromises()
    await w.find('[data-action="bridge-view-result"]').trigger('click')
    await flushPromises()

    // Drawer shows groups; only the first is expanded.
    expect(w.findAll('.scan-group')).toHaveLength(2)
    expect(w.findAll('.scan-group-body')).toHaveLength(1)
    // Port 22 on 192.168.1.50 is already mapped by bridgeMapping → disabled chip.
    const chips = w.findAll('.scan-chip')
    const mapped = chips.find(c => c.text().includes('22'))
    expect(mapped?.attributes('disabled')).toBeDefined()
    expect(mapped?.classes()).toContain('mapped')
  })

  it('hides the tunnel banner when only bridge mappings exist', async () => {
    platform.native.value = true
    platform.web.value = false
    state.tunnelStatus.value = 'disconnected'
    state.ports.value = [bridgeMapping]
    state.sshInfo.value = { enabled: true, command: 'ssh -L' }
    const w = mountPanel()
    await flushPromises()
    expect(w.find('.tunnel-banner.error').exists()).toBe(false)

    state.ports.value = [forwardMapping]
    const w2 = mountPanel()
    await flushPromises()
    expect(w2.find('.tunnel-banner.error').exists()).toBe(true)
  })

  it('hides the transport row when the tunnel cannot carry forwards', async () => {
    state.sshInfo.value = { enabled: false }
    state.sshInfoResolved.value = true
    state.transportAllowsH2.value = false
    state.activeTransport.value = 'ssh'
    const w = mountPanel()
    await flushPromises()
    expect(w.find('.tunnel-transport').exists()).toBe(false)
  })

  it('renders the current transport as a tag inside the header, not in the scroll body', async () => {
    state.sshInfo.value = { enabled: true }
    state.sshInfoResolved.value = true
    state.transportAllowsH2.value = true
    state.activeTransport.value = 'h2'
    const w = mountPanel()
    await flushPromises()
    const tag = w.find('.proxy-header .proxy-header-leading .proxy-transport-tag')
    expect(tag.exists()).toBe(true)
    expect(tag.text()).toBe('HTTP/2')
    // Sits after the title, and no longer occupies its own body row.
    const leading = w.find('.proxy-header-leading')
    const children = Array.from(leading.element.children).map(el => el.className)
    expect(children.findIndex(c => c.includes('proxy-header-title')))
      .toBeLessThan(children.findIndex(c => c.includes('proxy-transport-tag')))
    expect(w.find('.proxy-scroll .tunnel-transport').exists()).toBe(false)
  })
})
