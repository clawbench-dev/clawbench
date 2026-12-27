import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { reactive, ref } from 'vue'
import zh from '@/i18n/locales/zh'

/**
 * Port mapping panel — the "Server / Bridges / Mappings" page.
 *
 * The panel owns four tabs: mappings (from the usePortForward composable,
 * default), server (one always-on card that scans the server host's ports via
 * GET /api/proxy/detect and the server's own subnet via
 * POST /api/proxy/lan-scan {where:'server'}), clients (native entries from
 * GET /api/connections/devices) and bridges (standalone connector entries from
 * the same endpoint, with per-bridge LAN scans). These tests pin the contract:
 *   - the tab bar is always present and lands on mappings;
 *   - the server card shows scan results only; its two scan buttons sit in the
 *     fixed footer of the server tab, and the mappings tab has no scan entry;
 *   - clients and bridges are two separate tabs split on `kind`, bridge cards
 *     are always expanded and any device can be deleted;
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
const apiPut = vi.fn()
vi.mock('@/utils/api', () => ({
  apiGet: (...args: unknown[]) => apiGet(...args),
  apiPost: (...args: unknown[]) => apiPost(...args),
  apiDelete: (...args: unknown[]) => apiDelete(...args),
  apiPut: (...args: unknown[]) => apiPut(...args),
}))

const openExternalUrl = vi.fn()
vi.mock('@/utils/externalLink', () => ({
  openExternalUrl: (...args: unknown[]) => openExternalUrl(...args),
}))

// ── UI services ───────────────────────────────────────────────────────────
const mockConfirm = vi.fn()
const mockPrompt = vi.fn()
vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({ state: ref({ visible: false }), confirm: mockConfirm, prompt: mockPrompt, alert: vi.fn(), resolve: vi.fn() }),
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
    'ArrowRight', 'XCircle', 'AlertTriangle', 'Info', 'Plus', 'Search', 'Lock', 'Smartphone', 'ChevronDown',
    'Cable', 'Server', 'CircleAlert', 'Settings', 'Trash2', 'Pencil', 'Copy', 'Check',
    'Link2', 'Link', 'Network', 'RefreshCw', 'RotateCw', 'RotateCcw', 'Box', 'ExternalLink',
    'Router', 'Monitor', 'Layers', 'ScanSearch', 'Radar', 'PlugZap',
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
  { id: 'br-conn', name: '办公室开发机', kind: 'connector', platform: 'linux', capabilities: ['tcp_probe', 'lan_scan', 'port_scan', 'tcp_stream', 'serial'], online: true, revoked: false, generation: 1 },
  { id: 'dev-native', name: '我的手机', kind: 'native', platform: 'android', capabilities: ['tcp_probe', 'lan_scan', 'serial'], online: false, revoked: false, generation: 1, localId: 'l-1' },
]

const SERVER_IFACES = [
  { name: 'eth0', ip: '192.168.1.5', cidr: '192.168.1.0/24', default: true },
  { name: 'docker0', ip: '172.17.0.1', cidr: '172.17.0.0/16', default: false },
]

const forwardMapping = { localPort: 5173, port: 5173, host: '', name: 'Vite', protocol: 'tcp', detectedProtocol: 'http', direction: 'forward', targetKind: 'local', active: true, enabled: true }
const bridgeMapping = { localPort: 8080, port: 22, host: '192.168.1.50', name: '办公室 SSH', protocol: 'tcp', detectedProtocol: 'ssh', direction: 'reverse', targetKind: 'bridge', deviceId: 'br-conn', active: true, enabled: true }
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

async function openClientsTab(wrapper: ReturnType<typeof mountPanel>) {
  await wrapper.find('[data-tab="clients"]').trigger('click')
  await flushPromises()
}

async function openBridgesTab(wrapper: ReturnType<typeof mountPanel>) {
  await wrapper.find('[data-tab="bridges"]').trigger('click')
  await flushPromises()
}

async function openMapsTab(wrapper: ReturnType<typeof mountPanel>) {
  await wrapper.find('[data-tab="maps"]').trigger('click')
  await flushPromises()
}

/**
 * Pick a device in the merged "桥接设备" picker. The picker's rows live in a
 * teleported MenuSelect popup, so a real click goes through the trigger first;
 * the stub-free panel test opens it by clicking the trigger button, then the row.
 */
async function pickDevice(wrapper: ReturnType<typeof mountPanel>, deviceId: string) {
  const trigger = wrapper.find('[data-role="device"] .menu-select')
  if (trigger.exists()) await trigger.trigger('click')
  await flushPromises()
  const row = document.body.querySelector(`.map-device-option[data-device-id="${deviceId}"]`) as HTMLElement | null
  if (row) {
    row.click()
  } else {
    const inTree = wrapper.find(`[data-role="device"] .map-device-option[data-device-id="${deviceId}"]`)
    if (inTree.exists()) await inTree.trigger('click')
  }
  await flushPromises()
}

async function openServerTab(wrapper: ReturnType<typeof mountPanel>) {
  await wrapper.find('[data-tab="server"]').trigger('click')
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
    apiGet.mockImplementation(async (url: string) => {
      if (url === '/api/connections/devices') return { devices: bridges }
      if (url === '/api/proxy/lan-interfaces') return { interfaces: SERVER_IFACES }
      return {}
    })
    mockDetectPorts.mockImplementation(async () => {
      const data = await apiGet<{ ports: any[] }>('/api/proxy/detect', { timeoutMs: 60_000 })
      state.detectedPorts.value = data?.ports || []
      state.scanError.value = ''
    })
    apiPost.mockImplementation(async (url: string) => {
      if (url === '/api/connections/devices/interfaces') return { ok: true, interfaces: SERVER_IFACES }
      return { ok: true, reachable: true, result: { devices: [] } }
    })
    apiDelete.mockResolvedValue({ ok: true })
    apiPut.mockResolvedValue({ device: { ...bridges[0], name: '机房那台电脑' } })
    mockConfirm.mockResolvedValue(true)
    mockPrompt.mockResolvedValue(null)
  })

  // ── Tabs ────────────────────────────────────────────────────────────────
  it('shows the four tabs with counts and lands on mappings by default', async () => {
    state.ports.value = [forwardMapping, bridgeMapping]
    const w = mountPanel()
    await flushPromises()

    expect(w.find('[data-tab="maps"]').classes()).toContain('active')
    expect(w.find('[data-tab="maps"]').text()).toContain('2')
    expect(w.find('[data-tab="clients"]').text()).toContain('1')
    expect(w.find('[data-tab="bridges"]').text()).toContain('1')
    const tabs = w.findAll('.panel-tab').map(t => t.attributes('data-tab'))
    expect(tabs).toEqual(['maps', 'server', 'clients', 'bridges'])
    expect(w.find('[data-pane="maps"]').exists()).toBe(true)
    expect(w.find('[data-pane="server"]').exists()).toBe(false)
    expect(w.find('[data-pane="clients"]').exists()).toBe(false)
    expect(w.find('[data-pane="bridges"]').exists()).toBe(false)
  })

  it('switches to the mappings tab', async () => {
    state.ports.value = [forwardMapping]
    const w = mountPanel()
    await flushPromises()
    await openMapsTab(w)
    expect(w.find('[data-pane="maps"]').exists()).toBe(true)
    expect(w.find('.proxy-port-item').exists()).toBe(true)
  })

  // ── Server card ─────────────────────────────────────────────────────────
  it('keeps the server card always open (no collapse) with its capabilities and two scan buttons', async () => {
    const w = mountPanel()
    await flushPromises()
    await openServerTab(w)
    expect(w.find('.srv-body').exists()).toBe(true)
    // No collapse affordance at all: the card header is not a button and has no chevron.
    expect(w.find('[data-action="server-toggle"]').exists()).toBe(false)
    expect(w.find('.srv-head').element.tagName).not.toBe('BUTTON')
    expect(w.find('.srv-chev').exists()).toBe(false)
    // The server icon sits at the far left of the header.
    const head = w.find('.srv-head').element as HTMLElement
    expect(head.firstElementChild?.className).toContain('srv-icon')
    expect(w.find('.srv-body').text()).toContain('扫描本机端口')
    expect(w.find('.srv-body').text()).toContain('局域网扫描')
    expect(w.find('[data-action="server-scan-ports"]').exists()).toBe(true)
    expect(w.find('[data-action="server-scan-lan"]').exists()).toBe(true)
    // The server card has no revoke / reconnect actions.
    expect(w.find('[data-action="server-revoke"]').exists()).toBe(false)
    expect(w.find('[data-action="server-reconnect"]').exists()).toBe(false)
  })

  it('scans the server host ports through GET /api/proxy/detect and opens the drawer', async () => {
    apiGet.mockImplementation(async (url: string) => {
      if (url === '/api/connections/devices') return { devices: bridges }
      if (url === '/api/proxy/detect') return { ports: [{ port: 5173, protocol: 'http', processName: 'vite' }] }
      return {}
    })
    const w = mountPanel()
    await flushPromises()
    await openServerTab(w)
    await w.find('[data-action="server-scan-ports"]').trigger('click')
    await flushPromises()
    expect(apiGet).toHaveBeenCalledWith('/api/proxy/detect', expect.anything())
    expect(w.find('.srv-summary').text()).toContain('1')
    await w.find('[data-action="server-view-ports"]').trigger('click')
    await flushPromises()
    // The drawer opens in server mode and lists the scanned port as a chip.
    expect(w.find('.scan-chip').text()).toContain('5173')
  })

  it('scans the server subnet through POST /api/proxy/lan-scan {where: server}', async () => {
    apiPost.mockImplementation(async (url: string) => {
      if (url === '/api/proxy/lan-scan') {
        return { subnet: '192.168.1.0/24', scanned: 254, truncated: false, elapsed_ms: 12, devices: [
          { ip: '192.168.1.20', ports: [{ port: 80, protocol: 'http' }, { port: 443, protocol: 'https' }] },
        ] }
      }
      return { ok: true }
    })
    const w = mountPanel()
    await flushPromises()
    await openServerTab(w)
    await w.find('[data-action="server-scan-lan"]').trigger('click')
    await flushPromises()
    // Nothing is probed until the user picks an interface.
    expect(apiPost).not.toHaveBeenCalledWith('/api/proxy/lan-scan', expect.anything(), expect.anything())
    expect(apiGet).toHaveBeenCalledWith('/api/proxy/lan-interfaces')
    const rows = w.findAll('[data-action="iface-pick"]')
    expect(rows.length).toBe(2)
    expect(rows[0].text()).toContain('eth0')
    expect(rows[0].text()).toContain('192.168.1.0/24')
    expect(rows[0].text()).toContain('默认')
    await rows[0].trigger('click')
    await flushPromises()
    expect(apiPost).toHaveBeenCalledWith('/api/proxy/lan-scan', { where: 'server', cidr: '192.168.1.0/24' }, expect.anything())
    expect(w.find('.srv-summary').text()).toContain('1 台设备')
    await w.find('[data-action="server-view-lan"]').trigger('click')
    await flushPromises()
    const chips = w.findAll('[data-action="scan-chip"]')
    expect(chips.length).toBe(2)
    await chips[0].trigger('click')
    await flushPromises()
    expect(w.find('.map-form').exists()).toBe(true)
    expect((w.find('[data-role="direction"]').element as HTMLSelectElement).value).toBe('reverse')
    expect((w.find('[data-role="host"]').element as HTMLInputElement).value).toBe('192.168.1.20')
    expect((w.find('[data-role="port"]').element as HTMLInputElement).value).toBe('80')
  })

  it('offers an "all interfaces" row in the picker that scans with an empty cidr', async () => {
    apiPost.mockImplementation(async (url: string, body: any) => {
      if (url === '/api/proxy/lan-scan') {
        return { subnet: '192.168.1.0/24', subnets: ['192.168.1.0/24', '172.17.0.0/16'], devices: [] }
      }
      return { ok: true }
    })
    const w = mountPanel()
    await flushPromises()
    await openServerTab(w)
    await w.find('[data-action="server-scan-lan"]').trigger('click')
    await flushPromises()
    const all = w.find('[data-action="iface-pick-all"]')
    expect(all.exists()).toBe(true)
    await all.trigger('click')
    await flushPromises()
    expect(apiPost).toHaveBeenCalledWith('/api/proxy/lan-scan', { where: 'server', cidr: '' }, expect.anything())
  })

  it('re-asks for the interface when the server has no scannable NIC (shows the empty hint)', async () => {
    apiGet.mockImplementation(async (url: string) => {
      if (url === '/api/connections/devices') return { devices: bridges }
      if (url === '/api/proxy/lan-interfaces') return { interfaces: [] }
      return {}
    })
    const w = mountPanel()
    await flushPromises()
    await openServerTab(w)
    await w.find('[data-action="server-scan-lan"]').trigger('click')
    await flushPromises()
    expect(w.find('[data-role="iface-empty"]').exists()).toBe(true)
    // No interface was picked, so nothing was probed.
    expect(apiPost).not.toHaveBeenCalledWith('/api/proxy/lan-scan', expect.anything(), expect.anything())
  })

  it('lists only forward mappings in the server card "used mappings" row', async () => {
    state.ports.value = [forwardMapping, bridgeMapping]
    const w = mountPanel()
    await flushPromises()
    await openServerTab(w)
    const used = w.find('.srv-used')
    expect(used.exists()).toBe(true)
    expect(used.text()).toContain('5173')
    expect(used.text()).not.toContain('8080')

    // Reverse-only mappings hide the row entirely.
    state.ports.value = [bridgeMapping]
    const w2 = mountPanel()
    await flushPromises()
    await openServerTab(w2)
    expect(w2.find('.srv-used').exists()).toBe(false)
  })

  it('removes the scan entry from the mappings tab', async () => {
    const w = mountPanel()
    await flushPromises()
    await openMapsTab(w)
    expect(w.find('[data-action="maps-scan"]').exists()).toBe(false)
    expect(w.find('[data-pane="maps"]').text()).not.toContain('扫描')
  })

  // ── Bridges ─────────────────────────────────────────────────────────────
  it('loads devices from /api/connections/devices and splits them into clients and bridges tabs', async () => {
    const w = mountPanel()
    await flushPromises()
    expect(apiGet).toHaveBeenCalledWith('/api/connections/devices')

    // Bridges tab: only the standalone connector.
    await openBridgesTab(w)
    const bridgeCards = w.findAll('.bridge-card')
    expect(bridgeCards).toHaveLength(1)
    expect(bridgeCards[0].text()).toContain('办公室开发机')

    // Clients tab: only the native client; no bridge add/download footer there.
    await openClientsTab(w)
    const clientCards = w.findAll('.bridge-card')
    expect(clientCards).toHaveLength(1)
    expect(clientCards[0].text()).toContain('我的手机')
    expect(w.find('.proxy-footer').exists()).toBe(false)
    expect(w.find('[data-pane="clients"] [data-action="bridge-add"]').exists()).toBe(false)
    expect(w.find('[data-pane="clients"] [data-action="bridge-empty-add"]').exists()).toBe(false)

    // Online/offline is a dot (green/red) whose words live in title + aria-label,
    // not a text pill in the card header.
    const clientHead = clientCards[0].find('.bridge-head')
    expect(clientHead.text()).not.toContain('在线')
    expect(clientHead.text()).not.toContain('离线')
    const clientDot = clientCards[0].find('.bridge-state-dot')
    expect(clientDot.classes()).not.toContain('on')
    expect(clientDot.attributes('title')).toBe('离线')
    expect(clientDot.attributes('aria-label')).toBe('离线')

    await openBridgesTab(w)
    const bridgeHead = w.findAll('.bridge-card')[0].find('.bridge-head')
    expect(bridgeHead.text()).not.toContain('在线')
    const bridgeDot = w.findAll('.bridge-card')[0].find('.bridge-state-dot')
    expect(bridgeDot.classes()).toContain('on')
    expect(bridgeDot.attributes('title')).toBe('在线')
    expect(bridgeDot.attributes('aria-label')).toBe('在线')

    // The old verbose kind label and the desktop/mobile text pills are gone.
    expect(clientCards[0].text()).not.toContain('自动 · 已连接客户端')
    expect(clientCards[0].text()).not.toContain('移动端')
    expect(clientCards[0].text()).not.toContain('桌面端')
    // Each card header starts with a type icon (far left), not a text label.
    const head = clientCards[0].find('.bridge-head').element as HTMLElement
    expect(head.firstElementChild?.className).toContain('bridge-icon')
    expect(head.querySelector('.bridge-dot')).toBeNull()
  })

  it('picks the card type icon from the bridge kind and platform, at the far left of the header', async () => {
    apiGet.mockImplementation(async (url: string) => {
      if (url === '/api/connections/devices') {
        return {
          devices: [
            { id: 'desk-1', name: '工作台', kind: 'native', platform: 'linux-x64', capabilities: ['tcp_probe'], online: true, revoked: false, generation: 1, localId: 'l-d' },
            { id: 'win-desk', name: 'Windows', kind: 'native', platform: 'win32-x64', capabilities: ['tcp_probe'], online: true, revoked: false, generation: 1, localId: 'l-w' },
            { id: 'phone-1', name: '手机', kind: 'native', platform: 'android-arm64', capabilities: ['tcp_probe'], online: true, revoked: false, generation: 1, localId: 'l-p' },
            { id: 'harmony-1', name: '鸿蒙机', kind: 'native', platform: 'harmonyos', capabilities: ['tcp_probe'], online: true, revoked: false, generation: 1, localId: 'l-h' },
            { id: 'conn-1', name: '独立机', kind: 'connector', platform: 'linux-amd64', capabilities: ['tcp_probe'], online: true, revoked: false, generation: 1 },
          ],
        }
      }
      return {}
    })
    const w = mountPanel()
    await flushPromises()
    // Native clients live in the clients tab: platform decides desktop vs mobile.
    await openClientsTab(w)
    const clientKind = (i: number) => w.findAll('.bridge-card')[i].find('.bridge-icon')
    expect(w.findAll('.bridge-card')).toHaveLength(4)
    expect(clientKind(0).attributes('data-kind')).toBe('desktop')
    expect(clientKind(0).find('.Monitor').exists()).toBe(true)
    expect(clientKind(1).attributes('data-kind')).toBe('desktop')
    expect(clientKind(2).attributes('data-kind')).toBe('mobile')
    expect(clientKind(2).find('.Smartphone').exists()).toBe(true)
    expect(clientKind(3).attributes('data-kind')).toBe('mobile')
    // A standalone connector lives in the bridges tab and is a router icon.
    await openBridgesTab(w)
    const bridgeIcon = w.findAll('.bridge-card')[0].find('.bridge-icon')
    expect(w.findAll('.bridge-card')).toHaveLength(1)
    expect(bridgeIcon.attributes('data-kind')).toBe('router')
    expect(bridgeIcon.find('.Router').exists()).toBe(true)
  })

  it('shows two separate tabs for clients and bridges', async () => {
    const w = mountPanel()
    await flushPromises()
    expect(w.find('[data-tab="clients"]').text()).toContain('客户端')
    expect(w.find('[data-tab="bridges"]').text()).toContain('桥接器')
    expect(w.find('[data-tab="bridges"]').text()).not.toContain('客户端')
  })

  it('shows capability bits in Chinese (localized) rather than raw identifiers', async () => {
    const w = mountPanel()
    await flushPromises()
    await openBridgesTab(w)
    const body = w.find('.bridge-body').text()
    expect(body).toContain('端口探测')
    expect(body).toContain('局域网扫描')
    expect(body).toContain('扫描本机端口')
    expect(body).toContain('端口转发')
    expect(body).toContain('串口')
    expect(body).not.toContain('tcp_probe')
    expect(body).not.toContain('lan_scan')
    expect(body).not.toContain('port_scan')
    expect(body).not.toContain('tcp_stream')
    // The raw identifier stays in the title tooltip.
    const pill = w.find('.bridge-body .bridge-pill.mono')
    expect(pill.attributes('title')).toBe('tcp_probe')
  })

  it('opens the bridge download page through the external-link helper', async () => {
    // A `target="_blank"` anchor is dropped by the Electron window and the
    // Android WebView, so the button must route through openExternalUrl.
    const opened: string[] = []
    vi.mocked(openExternalUrl).mockImplementation((url: string) => { opened.push(url) })
    const w = mountPanel()
    await flushPromises()
    await openBridgesTab(w)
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
    await openBridgesTab(w)
    expect(w.find('[data-pane="bridges"] .empty-state').exists()).toBe(true)
    // The explanation lives in the empty state, not in three stacked hints.
    expect(w.findAll('[data-pane="bridges"] .proxy-hint').length).toBe(0)
    expect(w.find('[data-action="bridge-empty-add"]').exists()).toBe(true)

    // Clients tab has its own empty state and no add button (auto-registered).
    await openClientsTab(w)
    expect(w.find('[data-pane="clients"] .empty-state').exists()).toBe(true)
    expect(w.find('[data-action="bridge-empty-add"]').exists()).toBe(false)
  })

  it('shows the full device id (CSS ellipsis, not a JS slice) with the same id in the title', async () => {
    const w = mountPanel()
    await flushPromises()
    await openBridgesTab(w)
    const id = w.find('.bridge-id')
    expect(id.text()).toBe('br-conn')
    expect(id.text()).not.toContain('…')
    expect(id.attributes('title')).toBe('br-conn')
  })

  it('puts the add-bridge and download buttons in a fixed footer, not above the list', async () => {
    const w = mountPanel()
    await flushPromises()
    await openBridgesTab(w)
    const footer = w.find('[data-pane="bridges"] + .proxy-footer, .proxy-footer')
    expect(footer.exists()).toBe(true)
    expect(footer.find('[data-action="bridge-add"]').exists()).toBe(true)
    expect(footer.find('[data-action="bridge-download"]').exists()).toBe(true)
    // Neither button sits inside the scrollable pane any more.
    expect(w.find('[data-pane="bridges"] [data-action="bridge-add"]').exists()).toBe(false)
    expect(w.find('[data-pane="bridges"] [data-action="bridge-download"]').exists()).toBe(false)
  })

  it('puts the add-mapping and clear-all buttons in a fixed footer, not above the list', async () => {
    const w = mountPanel()
    await flushPromises()
    await openMapsTab(w)
    const footer = w.find('.proxy-footer')
    expect(footer.exists()).toBe(true)
    expect(footer.find('[data-action="maps-add"]').exists()).toBe(true)
    expect(footer.find('[data-action="maps-clear-all"]').exists()).toBe(true)
    // Neither button sits inside the scrollable pane any more, and the empty
    // state does not repeat the add button the footer already shows.
    expect(w.find('[data-pane="maps"] [data-action="maps-add"]').exists()).toBe(false)
    expect(w.find('[data-pane="maps"] [data-action="maps-clear-all"]').exists()).toBe(false)
    expect(w.find('[data-pane="maps"] [data-action="proxy-empty-add"]').exists()).toBe(false)
  })

  it('puts the two server scan buttons in the card bottom action row, not in the tab footer', async () => {
    const w = mountPanel()
    await flushPromises()
    await openServerTab(w)
    const actions = w.find('[data-pane="server"] .srv-actions')
    expect(actions.exists()).toBe(true)
    expect(actions.find('[data-action="server-scan-ports"]').exists()).toBe(true)
    expect(actions.find('[data-action="server-scan-lan"]').exists()).toBe(true)
    // The server tab has no fixed footer; the buttons live inside the card.
    expect(w.find('.proxy-footer').exists()).toBe(false)
    expect(w.find('[data-pane="server"] .srv-scanbox').exists()).toBe(false)
    expect(w.find('[data-pane="server"]').text()).not.toContain('扫描 Clawbench 服务端')
  })

  it('renders the server card state as a dot with no text pill', async () => {
    const w = mountPanel()
    await flushPromises()
    await openServerTab(w)
    const head = w.find('.srv-head')
    expect(head.find('.srv-state-dot').exists()).toBe(true)
    expect(head.find('.srv-state-dot').attributes('title')).toBe('在线')
    expect(head.text()).not.toContain('在线')
    expect(head.text()).not.toContain('离线')
  })

  it('keeps bridge cards always open (no collapse affordance)', async () => {
    const w = mountPanel()
    await flushPromises()
    await openBridgesTab(w)
    expect(w.findAll('.bridge-body')).toHaveLength(1)
    expect(w.find('.bridge-body').text()).toContain('局域网扫描')
    // The header is a plain row: not a button, no chevron, clicking it does nothing.
    expect(w.find('[data-action="bridge-toggle"]').exists()).toBe(false)
    expect(w.find('.bridge-head').element.tagName).not.toBe('BUTTON')
    expect(w.find('.bridge-chev').exists()).toBe(false)
    await w.find('.bridge-head').trigger('click')
    expect(w.findAll('.bridge-body')).toHaveLength(1)
  })

  it('hides the "used mappings" row while this bridge has no mappings', async () => {
    // forwardMapping only (targetKind=local), so br-conn has none.
    const w = mountPanel()
    await flushPromises()
    await openBridgesTab(w)
    const body = w.find('.bridge-body')
    expect(body.find('.bridge-used').exists()).toBe(false)
    expect(body.text()).not.toContain('已有映射')
    expect(body.text()).not.toContain('还没有')

    // With a mapping pointing at the bridge the row comes back and lists it.
    state.ports.value = [bridgeMapping]
    const w2 = mountPanel()
    await flushPromises()
    await openBridgesTab(w2)
    const used = w2.find('.bridge-body .bridge-used')
    expect(used.exists()).toBe(true)
    expect(used.text()).toContain('8080')
  })

  it('renames a bridge through the dialog prompt and PUTs the new display name', async () => {
    mockPrompt.mockResolvedValue('  机房那台电脑  ')
    const w = mountPanel()
    await flushPromises()
    await openBridgesTab(w)

    const pencil = w.find('.bridge-head [data-action="bridge-rename"]')
    expect(pencil.exists()).toBe(true)
    await pencil.trigger('click')
    await flushPromises()

    expect(mockPrompt).toHaveBeenCalled()
    expect(apiPut).toHaveBeenCalledWith('/api/connections/devices', { device_id: 'br-conn', name: '机房那台电脑' })
    // The list reloads after a successful rename.
    expect(apiGet.mock.calls.filter(c => c[0] === '/api/connections/devices').length).toBeGreaterThanOrEqual(2)
    // The rename pencil lives in the header row; clicking it must not hide the body.
    expect(w.findAll('.bridge-body')).toHaveLength(1)
  })

  it('does not PUT when the rename prompt is cancelled or the name is unchanged', async () => {
    const w = mountPanel()
    await flushPromises()
    await openBridgesTab(w)
    await w.find('[data-action="bridge-rename"]').trigger('click')
    await flushPromises()
    expect(apiPut).not.toHaveBeenCalled()

    mockPrompt.mockResolvedValue('办公室开发机')
    await w.find('[data-action="bridge-rename"]').trigger('click')
    await flushPromises()
    expect(apiPut).not.toHaveBeenCalled()

    mockPrompt.mockResolvedValue('   ')
    await w.find('[data-action="bridge-rename"]').trigger('click')
    await flushPromises()
    expect(apiPut).not.toHaveBeenCalled()
  })

  it('drops the stale "cannot be revoked" sentence and hides reconnect while offline', async () => {
    const w = mountPanel()
    await flushPromises()
    await openBridgesTab(w)
    // Connector (online): reconnect shown, no stale sentence.
    const connBody = w.find('.bridge-body')
    expect(connBody.find('[data-action="bridge-reconnect"]').exists()).toBe(true)
    expect(connBody.text()).not.toContain('不可撤销')
    expect(connBody.text()).not.toContain('删不掉')

    // Native (offline, in the clients tab): no reconnect button and no stale sentence.
    await openClientsTab(w)
    const offlineBody = w.find('.bridge-body')
    expect(offlineBody.find('[data-action="bridge-reconnect"]').exists()).toBe(false)
    expect(offlineBody.text()).not.toContain('不可撤销')
  })

  it('puts the bridge scan buttons in the card bottom action row with no description block', async () => {
    const w = mountPanel()
    await flushPromises()
    await openBridgesTab(w)
    const body = w.find('.bridge-body')
    const actions = body.find('.bridge-actions')
    expect(actions.exists()).toBe(true)
    expect(actions.find('[data-action="bridge-scan-ports"]').exists()).toBe(true)
    expect(actions.find('[data-action="bridge-scan"]').exists()).toBe(true)
    expect(body.find('.bridge-scanbox').exists()).toBe(false)
    expect(body.text()).not.toContain('扫描这台桥接器')
  })

  it('disables scanning for an offline bridge and puts the reason in the tooltip', async () => {
    const w = mountPanel()
    await flushPromises()
    await openClientsTab(w)
    // The offline native client lives in the clients tab.
    const body = w.find('.bridge-body')
    expect(body.find('[data-action="bridge-scan"]').attributes('disabled')).toBeDefined()
    // No visible hint text any more — the reason rides on the v-tip wrapper.
    expect(body.text()).not.toContain('桥接器离线')
    const anchor = body.find('[data-action="bridge-scan"]').element.parentElement as HTMLElement
    expect((anchor as any)._tipState.explicitText).toBe('桥接器离线：扫描需要它在线。')
  })

  it('runs a bridge scan via POST /api/connections/scan and shows the summary', async () => {
    apiPost.mockImplementation(async (url: string) => {
      if (url === '/api/connections/devices/interfaces') return { ok: true, interfaces: SERVER_IFACES }
      if (url === '/api/connections/scan') {
        return { ok: true, result: { devices: [{ ip: '192.168.1.50', ports: [{ port: 22, protocol: 'ssh' }] }] } }
      }
      return { ok: true }
    })
    const w = mountPanel()
    await flushPromises()
    await openBridgesTab(w)
    await w.find('[data-action="bridge-scan"]').trigger('click')
    await flushPromises()
    // The device is asked which NICs it has; the scan waits for the pick.
    expect(apiPost).toHaveBeenCalledWith('/api/connections/devices/interfaces', { device_id: 'br-conn' })
    expect(apiPost).not.toHaveBeenCalledWith('/api/connections/scan', expect.anything())
    await w.findAll('[data-action="iface-pick"]')[0].trigger('click')
    await flushPromises()
    expect(apiPost).toHaveBeenCalledWith('/api/connections/scan', { device_id: 'br-conn', cidr: '192.168.1.0/24' })
    expect(w.find('.bridge-summary').text()).toContain('1')
    expect(w.find('[data-action="bridge-view-result"]').exists()).toBe(true)
  })

  it('offers the bridge own-ports scan only when the device declares port_scan', async () => {
    const w = mountPanel()
    await flushPromises()
    // Connector (online, declares port_scan): enabled in the bridges tab.
    await openBridgesTab(w)
    const connBody = w.find('.bridge-body')
    expect(connBody.find('[data-action="bridge-scan-ports"]').exists()).toBe(true)
    expect(connBody.find('[data-action="bridge-scan-ports"]').attributes('disabled')).toBeUndefined()
    // Native phone (no port_scan): disabled in the clients tab and the reason
    // lives in the tooltip instead of a visible hint line.
    await openClientsTab(w)
    const phoneBody = w.find('.bridge-body')
    expect(phoneBody.find('[data-action="bridge-scan-ports"]').attributes('disabled')).toBeDefined()
    expect(phoneBody.text()).not.toContain('不支持读取本机监听端口')
    const anchor = phoneBody.find('[data-action="bridge-scan-ports"]').element.parentElement as HTMLElement
    expect((anchor as any)._tipState.explicitText).toContain('不支持读取本机监听端口')
  })

  it('runs a bridge own-ports scan via POST /api/connections/devices/listen-ports', async () => {
    apiPost.mockImplementation(async (url: string) => {
      if (url === '/api/connections/devices/listen-ports') {
        return { ok: true, ports: [
          { port: 5173, protocol: 'http', processName: 'node' },
          { port: 22, protocol: 'other', processName: 'sshd' },
        ] }
      }
      return { ok: true }
    })
    state.ports.value = [bridgeMapping]
    const w = mountPanel()
    await flushPromises()
    await openBridgesTab(w)
    await w.find('[data-action="bridge-scan-ports"]').trigger('click')
    await flushPromises()
    expect(apiPost).toHaveBeenCalledWith('/api/connections/devices/listen-ports', { device_id: 'br-conn' }, expect.anything())
    expect(w.find('.bridge-body .bridge-summary').exists()).toBe(true)
    await w.find('[data-action="bridge-view-ports"]').trigger('click')
    await flushPromises()
    // Drawer: one group (the bridge), chips with process names, mapped port disabled.
    expect(w.findAll('.scan-group')).toHaveLength(1)
    expect(w.find('.scan-group').text()).toContain('办公室开发机')
    expect(w.find('.scan-chip').text()).toContain('5173')
    expect(w.find('.scan-chip').attributes('title')).toContain('node')
    await w.find('[data-action="scan-chip"]').trigger('click')
    await flushPromises()
    // Picking a chip prefills reverse + bridge + 127.0.0.1.
    expect(w.find('[data-role="host"]').element.value).toBe('127.0.0.1')
    expect(w.find('[data-role="port"]').element.value).toBe('5173')
  })

  it('lets every card be deleted after confirmation, native clients included', async () => {
    const w = mountPanel()
    await flushPromises()
    await openBridgesTab(w)
    const revoke = w.find('[data-action="bridge-revoke"]')
    expect(revoke.exists()).toBe(true)
    await revoke.trigger('click')
    await flushPromises()
    expect(apiDelete).toHaveBeenCalledWith('/api/connections/devices?device_id=br-conn')

    // Native client (clients tab): the same delete button is there.
    await openClientsTab(w)
    const nativeBody = w.find('.bridge-body')
    expect(nativeBody.find('[data-action="bridge-revoke"]').exists()).toBe(true)
    expect(nativeBody.text()).not.toContain('不可撤销')
  })

  it('warns that deleting a device also deletes its mappings, and lists them', async () => {
    state.ports.value = [bridgeMapping, serialMapping, forwardMapping]
    const w = mountPanel()
    await flushPromises()
    await openBridgesTab(w)
    await w.find('[data-action="bridge-revoke"]').trigger('click')
    await flushPromises()
    expect(mockConfirm).toHaveBeenCalled()
    const message = mockConfirm.mock.calls[0][0] as string
    expect(message).toContain('2 条映射')
    expect(message).toContain('8080')
    expect(message).toContain('办公室 SSH')
    expect(apiDelete).toHaveBeenCalledWith('/api/connections/devices?device_id=br-conn')
    // The success toast reports how many mappings went with it.
    const toastText = mockToastShow.mock.calls.map(c => String(c[0])).join('\n')
    expect(toastText).toContain('2 条映射')
  })

  it('deletes a native client the same way: lists its mappings, then removes both', async () => {
    state.ports.value = [
      { ...bridgeMapping, deviceId: 'dev-native', localPort: 8091, name: '手机串流' },
      bridgeMapping,
    ]
    const w = mountPanel()
    await flushPromises()
    await openClientsTab(w)
    await w.find('[data-action="bridge-revoke"]').trigger('click')
    await flushPromises()
    const message = mockConfirm.mock.calls[0][0] as string
    expect(message).toContain('客户端「我的手机」')
    expect(message).toContain('1 条映射')
    expect(message).toContain('手机串流')
    expect(message).not.toContain('8080')
    expect(apiDelete).toHaveBeenCalledWith('/api/connections/devices?device_id=dev-native')
    const toastText = mockToastShow.mock.calls.map(c => String(c[0])).join('\n')
    expect(toastText).toContain('1 条映射')
  })

  it('shows a mapping whose device is gone as offline, not green', async () => {
    // The device list loaded fine and no longer contains the mapping's device.
    state.ports.value = [{ ...bridgeMapping, deviceId: 'br-deleted', localPort: 8090 }]
    const w = mountPanel()
    await flushPromises()
    const row = w.find('.proxy-port-item')
    expect(row.exists()).toBe(true)
    expect(row.classes()).toContain('offline')
    expect(row.find('.port-status').classes()).toContain('offline')
  })

  it('reconnects a bridge through POST /api/connections/devices/reconnect', async () => {
    apiPost.mockImplementation(async (url: string) => {
      if (url === '/api/connections/devices/reconnect') return { status: 'ok', device_id: 'br-conn' }
      return { ok: true, reachable: true }
    })
    const w = mountPanel()
    await flushPromises()
    await openBridgesTab(w)
    const btn = w.find('[data-action="bridge-reconnect"]')
    expect(btn.exists()).toBe(true)
    // Icon-only refresh button: no text label, the hint rides in title/aria-label.
    expect(btn.text()).toBe('')
    expect(btn.find('.RefreshCw').exists()).toBe(true)
    expect(btn.attributes('title')).toContain('重新连上来')
    await btn.trigger('click')
    await flushPromises()
    expect(apiPost).toHaveBeenCalledWith('/api/connections/devices/reconnect', { device_id: 'br-conn' })

    // Offline native entry (clients tab): the reconnect button is hidden
    // (nothing to drop — it dials back by itself when it comes online).
    await openClientsTab(w)
    const nativeBody = w.find('.bridge-body')
    expect(nativeBody.find('[data-action="bridge-reconnect"]').exists()).toBe(false)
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
      3000, 'fixed port', 'tcp', '127.0.0.1', 'reverse',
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
    await openBridgesTab(w)
    await w.find('[data-action="bridge-add"]').trigger('click')
    await flushPromises()
    // Opening the dialog issues the code immediately — no second "generate"
    // button to press, and no duplicate one in the footer.
    expect(apiPost).toHaveBeenCalledWith('/api/connections/pairing-codes', {})
    expect(w.find('[data-action="pair-generate"]').exists()).toBe(false)
    expect(w.find('#pair-name').exists()).toBe(false)
    const code = w.find('[data-role="pair-code"]')
    expect(code.text()).toBe('ABCD-EFGH-IJKL-MNOP')
    expect(w.find('[data-role="pair-cmd"]').text()).toContain('clawbench-bridge pair --server')
    // No fingerprint in the response (plain HTTP): the command carries none
    // and the pin hint must stay hidden.
    expect(w.find('[data-role="pair-cmd"]').text()).not.toContain('--fingerprint')
    expect(w.find('[data-role="pair-fingerprint-hint"]').exists()).toBe(false)
    // Regenerating is the one remaining way to ask for another code.
    apiPost.mockClear()
    await w.find('[data-action="pair-regenerate"]').trigger('click')
    await flushPromises()
    expect(apiPost).toHaveBeenCalledWith('/api/connections/pairing-codes', {})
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
    await openBridgesTab(w)
    await w.find('[data-action="bridge-add"]').trigger('click')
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
    // bridge mapping: the bridge IS the target device, named with its state
    expect(items[1].text()).toContain('桥接器 · 办公室开发机（在线）')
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
    // The scheme comes from the server-probed service type, not the stored
    // protocol kind ('tcp').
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
    await pickDevice(w, 'br-conn')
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
    await pickDevice(w, 'br-conn')
    await flushPromises()

    const labels = w.findAll('[data-role="target"] option').map(o => o.text())
    expect(labels.some(l => l.includes('192.168.1.50:22'))).toBe(true)

    await w.find('[data-role="target"]').setValue('tcp|192.168.1.50|22')
    await flushPromises()
    expect(w.find('[data-role="host"]').exists()).toBe(false)
    expect(w.find('[data-role="serial-fields"]').exists()).toBe(false)
    expect((w.find('[data-role="protocol"]').element as HTMLSelectElement).value).toBe('tcp')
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
      3000, 'api', 'tcp', '10.0.0.5', 'forward',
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
      8080, 22, '192.168.1.50', '改名了', 'tcp', 'reverse',
      { targetKind: 'bridge', deviceId: 'br-conn', serial: null },
    )
  })

  // ── Scan drawer ─────────────────────────────────────────────────────────
  it('has no mode switcher inside the scan drawer: the opener decides the mode', async () => {
    apiGet.mockImplementation(async (url: string) => {
      if (url === '/api/connections/devices') return { devices: bridges }
      if (url === '/api/proxy/detect') return { ports: [{ port: 5173, protocol: 'http', processName: 'vite' }] }
      return {}
    })
    const w = mountPanel()
    await flushPromises()
    await openServerTab(w)
    await w.find('[data-action="server-scan-ports"]').trigger('click')
    await flushPromises()
    await w.find('[data-action="server-view-ports"]').trigger('click')
    await flushPromises()
    expect(w.find('[data-action="scan-segment-server"]').exists()).toBe(false)
    expect(w.find('[data-action="scan-segment-lan"]').exists()).toBe(false)
    expect(w.find('[data-role="scan-hint"]').text()).toContain('扫服务端本机')
  })

  it('marks already-mapped scan chips disabled and groups by device', async () => {
    apiPost.mockImplementation(async (url: string) => {
      if (url === '/api/connections/devices/interfaces') return { ok: true, interfaces: SERVER_IFACES }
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
    await openBridgesTab(w)
    await w.find('[data-action="bridge-scan"]').trigger('click')
    await flushPromises()
    await w.findAll('[data-action="iface-pick"]')[0].trigger('click')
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

  it('has no page-top tunnel error banner; the failure reason rides on the rows', async () => {
    platform.native.value = true
    platform.web.value = false
    state.tunnelStatus.value = 'disconnected'
    state.tunnelErrorType.value = 'auth'
    state.ports.value = [forwardMapping]
    state.sshInfo.value = { enabled: true, command: 'ssh -L' }
    const w = mountPanel()
    await flushPromises()
    // No banner at the top of the page any more.
    expect(w.find('.tunnel-banner.error').exists()).toBe(false)
    expect(w.find('.tunnel-banner.warning').exists()).toBe(false)
    // The reason is carried by each mapping row instead.
    const row = w.findComponent({ name: 'ProxyPortItem' })
    expect(row.props('tunnelReason')).toContain('SSH 认证失败')
  })

  it('passes no tunnel reason while the tunnel is healthy', async () => {
    platform.native.value = true
    platform.web.value = false
    state.tunnelStatus.value = 'ok'
    state.ports.value = [forwardMapping]
    const w = mountPanel()
    await flushPromises()
    expect(w.findComponent({ name: 'ProxyPortItem' }).props('tunnelReason')).toBe('')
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
