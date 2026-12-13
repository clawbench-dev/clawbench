import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { ref } from 'vue'

/**
 * The transport row in the port-forwarding panel.
 *
 * The h2 stream tunnel and the SSH tunnel are indistinguishable from the UI's
 * point of view — same ports, same URLs — so the panel surfaces which wire
 * carries them. The value is the SERVER's configured transport (every client
 * follows it), so the row is meaningful in web mode too. An empty value (config
 * not loaded) renders no row rather than a made-up label.
 */

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      common: { loading: '加载中', cancel: '取消', confirm: '确定' },
      proxy: {
        title: '端口映射',
        noPorts: '暂无端口',
        emptyHint: '提示',
        addPort: '添加端口',
        editPort: '编辑端口',
        protocolLabel: '协议',
        directionLabel: '方向',
        directionForward: '服务器 → 本地',
        directionReverse: '本地 → 服务器',
        directionForwardHint: '在本机访问服务器上的服务（ssh -L）',
        directionReverseHint: '把本机服务暴露到服务器（ssh -R）',
        portLabelForward: '服务器端口',
        portLabelReverse: '本机端口',
        hostLabelForward: '目标主机（可选）',
        hostLabelReverse: '本机目标主机（可选）',
        namePlaceholder: '名称（可选）',
        scanTitle: '端口扫描',
        rescan: '重新扫描',
        scanInProgress: '正在扫描...',
        scanNoResults: '未检测到可转发的端口',
        scanFailed: '扫描失败',
        scanCount: '扫描到 {count} 个端口',
        copyServerAddress: '复制服务器侧地址',
        transportLabel: '传输方式',
        transportSsh: 'SSH',
        transportH2: 'HTTP/2',
      },
    },
  },
})

// Mutable per test: app mode gates the transport row (web mode has no tunnel).
const isAppMode = ref(true)
const activeTransport = ref('')

vi.mock('@/composables/usePortForward.ts', () => ({
  usePortForward: () => ({
    ports: ref([]),
    detectedPorts: ref([]),
    loading: ref(false),
    refreshing: ref(false),
    isAppMode,
    sshInfo: ref(null),
    tunnelStatus: ref('unknown'),
    tunnelChecking: ref(false),
    tunnelError: ref(''),
    tunnelErrorType: ref(''),
    activeTransport,
    connectingPorts: ref(new Set()),
    localReachable: ref(new Map()),
    scanning: ref(false),
    hasScanned: ref(true),
    scanError: ref(''),
    registerPort: vi.fn(),
    updatePort: vi.fn(),
    unregisterPort: vi.fn(),
    unregisterAllPorts: vi.fn(),
    setPortEnabled: vi.fn(),
    detectPorts: vi.fn(),
    rescanPorts: vi.fn(),
    checkTunnelHealth: vi.fn(),
    refreshPortForward: vi.fn(),
    openPortWithCheck: vi.fn(),
    openInExternalBrowser: vi.fn(),
    copyServerAddress: vi.fn(),
    reconnectPort: vi.fn(),
  }),
}))

vi.mock('@/composables/useTabDrawer.ts', () => ({
  useTabDrawer: () => ({ effectiveOpen: ref(false), open: vi.fn(), close: vi.fn() }),
}))

vi.mock('@/composables/useToast.ts', () => ({
  useToast: () => ({ show: vi.fn(), dismiss: vi.fn() }),
}))

// The component reads the host axes through usePlatformDetect, not useAppMode.
// Deriving them from `isAppMode` per call keeps each test's platform setup
// meaningful (the real composable snapshots the first call behind a guard).
// Real refs, not bare `{ value }` objects: the template binds `isNativeApp`
// directly, and only a real ref is auto-unwrapped there — a plain object is
// always truthy and would keep the row mounted in web mode.
vi.mock('@/composables/usePlatformDetect.ts', async () => {
  const { ref } = await import('vue')
  return {
    usePlatformDetect: () => ({
      isElectron: ref(false),
      isAndroidApp: ref(isAppMode.value),
      isWebApp: ref(!isAppMode.value),
      isNativeApp: ref(isAppMode.value),
      isTouchPrimary: ref(false),
    }),
    isWindowsUA: false,
    isMacDesktopUA: false,
    isLinuxDesktopUA: false,
  }
})

vi.mock('@/utils/portForwardUtils.ts', async () => {
  // Keep the REAL portForwardUnavailable: the panel's banner gate now uses it,
  // and the banner tests must exercise the shipped predicate rather than a
  // stub that could silently disagree with it.
  const actual = await vi.importActual<typeof import('@/utils/portForwardUtils.ts')>('@/utils/portForwardUtils.ts')
  return { sshInstallHint: () => null, portForwardUnavailable: actual.portForwardUnavailable }
})

vi.mock('lucide-vue-next', () => {
  const stub = (name: string) => ({ name, template: `<span class="${name}" />` })
  return {
    XCircle: stub('i-xcircle'), AlertTriangle: stub('i-alert'), Info: stub('i-info'),
    Plus: stub('i-plus'), Search: stub('i-search'), Lock: stub('i-lock'),
    Copy: stub('i-copy'), Smartphone: stub('i-phone'), ChevronDown: stub('i-chevron'),
    Cable: stub('i-cable'), Server: stub('i-server'), CircleAlert: stub('i-circle-alert'),
    Settings: stub('i-settings'), Trash2: stub('i-trash'),
  }
})

import ProxyPanelContent from '@/components/proxy/ProxyPanelContent.vue'

function mountPanel() {
  return mount(ProxyPanelContent, {
    props: { show: true },
    global: {
      plugins: [i18n],
      stubs: {
        ProxyPortItem: true,
        ModalDialog: { template: '<div><slot name="header" /><slot /></div>' },
        BottomSheet: { template: '<div class="bs"><slot name="header" /><slot /></div>' },
        LoadingIndicator: true,
        RefreshButton: { template: '<button class="rb" />' },
      },
    },
  })
}

describe('ProxyPanelContent transport row', () => {
  beforeEach(() => {
    isAppMode.value = true
    activeTransport.value = ''
  })

  it('labels the SSH transport', () => {
    activeTransport.value = 'ssh'
    const wrapper = mountPanel()

    expect(wrapper.find('.tunnel-transport').exists()).toBe(true)
    expect(wrapper.find('.tunnel-transport-key').text()).toBe('传输方式')
    expect(wrapper.find('.tunnel-transport-value').text()).toBe('SSH')
  })

  it('labels the HTTP/2 transport', () => {
    activeTransport.value = 'h2'
    const wrapper = mountPanel()

    expect(wrapper.find('.tunnel-transport-value').text()).toBe('HTTP/2')
  })

  it('hides the row for a value it cannot label (there is no automatic mode)', () => {
    // The retired 'both' preference is no longer a possible wire, and a future
    // value this client does not know must not be rendered as a made-up label.
    // Anything but a concrete 'ssh' / 'h2' hides the row.
    activeTransport.value = 'both'
    const wrapper = mountPanel()

    expect(wrapper.find('.tunnel-transport').exists()).toBe(false)
  })

  it('hides the row when the host cannot report a transport', () => {
    // Android / older Electron: both optional bridge methods are absent, so
    // activeTransport stays ''. A placeholder here would be a lie.
    activeTransport.value = ''
    const wrapper = mountPanel()

    expect(wrapper.find('.tunnel-transport').exists()).toBe(false)
  })

  it('shows the server-configured transport in web mode too', () => {
    // The transport is a server setting now (the clients follow it), so the row
    // is not a client-tunnel artifact: a browser can and should show which wire
    // the server carries the forwards over.
    isAppMode.value = false
    activeTransport.value = 'h2'
    const wrapper = mountPanel()

    expect(wrapper.find('.tunnel-transport').exists()).toBe(true)
    expect(wrapper.find('.tunnel-transport-value').text()).toBe('HTTP/2')
  })
})
