import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { ref, nextTick } from 'vue'

/**
 * 扫描抽屉的「局域网设备」段。
 *
 * 两个重点：网页端不能扫（按钮置灰 + 说明，不是点了才报错）；扫到的设备点进去
 * 必须预填**反向**映射——正向映射的 host 是服务端去拨号，客户端内网的设备填
 * 进去会注册成功、永远不通，而界面会说「添加成功」。
 */

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      common: { refresh: '刷新', cancel: '取消', confirm: '确定', loading: '加载中' },
      proxy: {
        scanTitle: '端口扫描',
        rescan: '重新扫描',
        scanInProgress: '正在扫描服务器上的端口...',
        scanNoResults: '未检测到可转发的端口',
        scanFailed: '扫描失败——无法连接到服务端',
        scanCount: '扫描到 {count} 个端口',
        scanTabServer: '服务器本机',
        scanTabLan: '局域网设备',
        lanScanUnsupported: '仅桌面 / 手机客户端可用',
        lanScanNoInterfaces: '没有可扫描的网卡',
        lanScanScanning: '正在扫描局域网设备...',
        lanScanNoDevices: '网段里没扫到设备',
        lanScanDeviceCount: '扫到 {count} 台设备',
        lanScanTruncated: '结果不完整',
        lanInterfaceLabel: '网段',
        lanScanRescan: '重新扫描局域网',
        lanMapped: '已映射',
        directionLabel: '方向',
        protocolLabel: '协议',
        directionForward: '正向',
        directionReverse: '反向',
        directionForwardHint: '',
        directionReverseHint: '',
        reverseHostHint: '反向映射由你的设备去访问这个地址',
        portLabelForward: '端口',
        portLabelReverse: '端口',
        hostLabelForward: '主机',
        hostLabelReverse: '主机',
        namePlaceholder: '名称',
        addPort: '添加端口',
        editPort: '编辑端口',
      },
    },
  },
})

const lanState = {
  lanInterfaces: ref<any[]>([]),
  lanSubnet: ref(''),
  lanDevices: ref<any[]>([]),
  lanScanning: ref(false),
  lanScanError: ref(''),
  lanScanTruncated: ref(false),
  lanScanSupported: ref(true),
}

const mockLoadLanInterfaces = vi.fn()
const mockSetLanSubnet = vi.fn()
const mockScanLan = vi.fn()
const mockRegisterPort = vi.fn()

vi.mock('@/composables/usePortForward.ts', () => ({
  usePortForward: () => ({
    ports: ref([{ port: 3000, localPort: 3000, host: '127.0.0.1', name: 'dev', protocol: 'http', direction: 'forward', active: true, enabled: true }]),
    detectedPorts: ref([]),
    loading: ref(false),
    refreshing: ref(false),
    isAppMode: ref(false),
    sshInfo: ref(null),
    tunnelStatus: ref('unknown'),
    tunnelChecking: ref(false),
    tunnelError: ref(''),
    tunnelErrorType: ref(''),
    activeTransport: ref(''),
    connectingPorts: ref(new Set()),
    localReachable: ref(new Map()),
    scanning: ref(false),
    hasScanned: ref(true),
    scanError: ref(''),
    registerPort: mockRegisterPort,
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
    reconnectPort: vi.fn(),
    lanInterfaces: lanState.lanInterfaces,
    lanSubnet: lanState.lanSubnet,
    lanDevices: lanState.lanDevices,
    lanScanning: lanState.lanScanning,
    lanScanError: lanState.lanScanError,
    lanScanTruncated: lanState.lanScanTruncated,
    lanScanSupported: lanState.lanScanSupported,
    loadLanInterfaces: mockLoadLanInterfaces,
    setLanSubnet: mockSetLanSubnet,
    scanLan: mockScanLan,
  }),
}))

vi.mock('@/composables/useTabDrawer.ts', () => ({
  useTabDrawer: () => ({ effectiveOpen: ref(true), open: vi.fn(), close: vi.fn() }),
}))

vi.mock('@/composables/useToast.ts', () => ({
  useToast: () => ({ show: vi.fn(), dismiss: vi.fn() }),
}))

vi.mock('@/composables/usePlatformDetect.ts', async () => {
  const { ref } = await import('vue')
  return {
    usePlatformDetect: () => ({
      isElectron: ref(false),
      isAndroidApp: ref(false),
      isWebApp: ref(true),
      isNativeApp: ref(false),
      isTouchPrimary: ref(false),
    }),
    isWindowsUA: false,
    isMacDesktopUA: false,
    isLinuxDesktopUA: false,
  }
})

vi.mock('@/utils/portForwardUtils.ts', async () => {
  const actual = await vi.importActual<typeof import('@/utils/portForwardUtils.ts')>('@/utils/portForwardUtils.ts')
  return { sshInstallHint: () => null, portForwardUnavailable: actual.portForwardUnavailable }
})

vi.mock('lucide-vue-next', () => {
  const stub = (name: string) => ({ name, template: `<span class="${name}" />` })
  return {
    XCircle: stub('i-xcircle'),
    AlertTriangle: stub('i-alert'),
    Info: stub('i-info'),
    Plus: stub('i-plus'),
    Search: stub('i-search'),
    Lock: stub('i-lock'),
    Smartphone: stub('i-phone'),
    ChevronDown: stub('i-chevron'),
    Cable: stub('i-cable'),
    Server: stub('i-server'),
    CircleAlert: stub('i-circle-alert'),
    Settings: stub('i-settings'),
    Trash2: stub('i-trash'),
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
        ModalDialog: { template: '<div class="modal"><slot name="header" /><slot /><slot name="footer" /></div>' },
        BottomSheet: { template: '<div class="bs"><slot name="header" /><slot /></div>' },
        RefreshButton: { template: '<button class="rb" />' },
        CopyButton: true,
        PanelSkeleton: true,
        EmptyState: true,
        ActionBar: { template: '<div><slot /></div>' },
      },
    },
  })
}

async function openLanSegment(wrapper: ReturnType<typeof mountPanel>) {
  const lanTab = wrapper.find('[data-action="scan-segment-lan"]')
  expect(lanTab.exists()).toBe(true)
  await lanTab.trigger('click')
  await nextTick()
  await nextTick()
}

describe('ProxyPanelContent 局域网设备段', () => {
  beforeEach(() => {
    lanState.lanInterfaces.value = [
      { name: 'eth0', ip: '192.168.1.5', cidr: '192.168.1.0/24', default: true },
    ]
    lanState.lanSubnet.value = '192.168.1.0/24'
    lanState.lanDevices.value = []
    lanState.lanScanning.value = false
    lanState.lanScanError.value = ''
    lanState.lanScanTruncated.value = false
    lanState.lanScanSupported.value = true
    mockLoadLanInterfaces.mockReset()
    mockLoadLanInterfaces.mockResolvedValue(undefined)
    mockSetLanSubnet.mockReset()
    mockScanLan.mockReset()
    mockRegisterPort.mockReset()
  })

  it('网页端（不支持）：局域网段置灰并写明原因', async () => {
    lanState.lanScanSupported.value = false
    const wrapper = mountPanel()
    const lanTab = wrapper.find('[data-action="scan-segment-lan"]')

    expect(lanTab.attributes('disabled')).toBeDefined()
    expect(lanTab.attributes('title')).toContain('仅桌面 / 手机客户端可用')

    // 点了也不切过去，也不会去读网卡。
    await lanTab.trigger('click')
    await nextTick()
    expect(mockLoadLanInterfaces).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('未检测到可转发的端口')
  })

  it('切到局域网段：先读网卡，再扫一遍', async () => {
    const wrapper = mountPanel()
    await openLanSegment(wrapper)

    expect(mockLoadLanInterfaces).toHaveBeenCalled()
    expect(mockScanLan).toHaveBeenCalled()
  })

  it('扫到设备：按 IP 分组列出端口与协议', async () => {
    lanState.lanDevices.value = [
      { ip: '192.168.1.10', ports: [{ port: 22, protocol: 'other' }, { port: 8080, protocol: 'http' }] },
    ]
    const wrapper = mountPanel()
    await openLanSegment(wrapper)
    await nextTick()

    expect(wrapper.text()).toContain('192.168.1.10')
    expect(wrapper.text()).toContain('8080')
    expect(wrapper.find('.lan-device').exists()).toBe(true)
  })

  it('结果不完整时写明只扫了一部分', async () => {
    lanState.lanDevices.value = [{ ip: '192.168.1.10', ports: [{ port: 8080, protocol: 'http' }] }]
    lanState.lanScanTruncated.value = true
    const wrapper = mountPanel()
    await openLanSegment(wrapper)
    await nextTick()

    expect(wrapper.find('.lan-scan-truncated').exists()).toBe(true)
  })

  it('已经映射过的设备+端口标「已映射」', async () => {
    lanState.lanDevices.value = [{ ip: '192.168.1.10', ports: [{ port: 8080, protocol: 'http' }] }]
    const wrapper = mountPanel()
    await openLanSegment(wrapper)
    await nextTick()

    // ports 里那条是正向 3000，不是 192.168.1.10:8080，所以不该有标记。
    expect(wrapper.find('.lan-mapped-tag').exists()).toBe(false)
  })

  it('点扫到的一条 → 表单预填反向映射（方向 reverse、主机是该设备 IP、端口是那个端口）', async () => {
    lanState.lanDevices.value = [{ ip: '192.168.1.10', ports: [{ port: 8080, protocol: 'http' }] }]
    const wrapper = mountPanel()
    await openLanSegment(wrapper)
    await nextTick()

    const item = wrapper.find('.lan-device .port-scan-item')
    expect(item.exists()).toBe(true)
    await item.trigger('click')
    await nextTick()
    await nextTick()

    const selects = wrapper.findAll('.port-add-content select')
    expect(selects.length).toBeGreaterThan(0)
    expect((selects[0].element as HTMLSelectElement).value).toBe('reverse')

    const inputs = wrapper.findAll('.port-add-content input')
    const values = inputs.map(i => (i.element as HTMLInputElement).value)
    expect(values).toContain('192.168.1.10')
    expect(values).toContain('8080')

    // 反向映射那句说明要出现：它解释「为什么这不是让本机浏览器点开的」。
    expect(wrapper.find('[data-hint="reverse-host"]').exists()).toBe(true)
  })

  it('扫码失败：给出错误与重试，不当成「没扫到设备」', async () => {
    lanState.lanScanError.value = '网段格式不对'
    const wrapper = mountPanel()
    await openLanSegment(wrapper)
    await nextTick()

    expect(wrapper.find('.port-scan-error').exists()).toBe(true)
    expect(wrapper.text()).toContain('网段格式不对')
    expect(wrapper.text()).not.toContain('网段里没扫到设备')
  })
})
