import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { ref } from 'vue'

/**
 * Coverage for the header's bulk-delete button.
 *
 * The behaviours worth pinning are the ones a plain "calls the composable" test
 * would miss: the button must not appear when there is nothing to delete, the
 * confirmation must actually gate the deletion (cancelling deletes nothing), and
 * the panel must not offer it twice while the pass is running.
 */

const mockUnregisterAll = vi.fn()
const mockConfirm = vi.fn()

const mockPorts = ref<any[]>([])

vi.mock('@/composables/usePortForward.ts', () => ({
  usePortForward: () => ({
    ports: mockPorts,
    detectedPorts: ref([]),
    loading: ref(false),
    refreshing: ref(false),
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
    registerPort: vi.fn(),
    updatePort: vi.fn(),
    unregisterPort: vi.fn(),
    unregisterAllPorts: mockUnregisterAll,
    setPortEnabled: vi.fn(),
    detectPorts: vi.fn(),
    rescanPorts: vi.fn(),
    checkTunnelHealth: vi.fn(),
    refreshPortForward: vi.fn(),
    openPortWithCheck: vi.fn(),
    openInExternalBrowser: vi.fn(),
    reconnectPort: vi.fn(),
  }),
}))

vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({ state: ref({ visible: false }), confirm: mockConfirm, prompt: vi.fn(), alert: vi.fn(), resolve: vi.fn() }),
}))

vi.mock('@/composables/useTabDrawer.ts', () => ({
  useTabDrawer: () => ({ effectiveOpen: ref(false), open: vi.fn(), close: vi.fn() }),
}))

const mockToastShow = vi.fn()
vi.mock('@/composables/useToast.ts', () => ({
  useToast: () => ({ show: mockToastShow, dismiss: vi.fn() }),
}))

vi.mock('@/composables/usePlatformDetect.ts', async () => {
  const { ref: r } = await import('vue')
  return {
    usePlatformDetect: () => ({
      isElectron: r(false),
      isAndroidApp: r(false),
      isWebApp: r(true),
      isNativeApp: r(false),
      isTouchPrimary: r(false),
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
    XCircle: stub('i-xcircle'), AlertTriangle: stub('i-alert'), Info: stub('i-info'),
    Plus: stub('i-plus'), Search: stub('i-search'), Lock: stub('i-lock'),
    Smartphone: stub('i-phone'), ChevronDown: stub('i-chevron'),
    Cable: stub('i-cable'), Server: stub('i-server'), CircleAlert: stub('i-circle-alert'),
    Settings: stub('i-settings'), Trash2: stub('i-trash'),
  }
})

import ProxyPanelContent from '@/components/proxy/ProxyPanelContent.vue'

function mountPanel() {
  return mount(ProxyPanelContent, {
    props: { active: true },
    global: {
      plugins: [createI18n({
        legacy: false,
        locale: 'zh',
        messages: {
          zh: {
            common: { loading: '加载中', refresh: '刷新', delete: '删除' },
            nav: { portForward: '端口映射' },
            proxy: {
              addPort: '添加端口',
              noPorts: '暂无转发端口',
              emptyHint: '在浏览器或其他应用中直接访问服务器端口',
              clearAll: '全部删除',
              clearAllConfirm: '删除全部 {count} 个端口映射？此操作不可撤销。',
              clearAllFailed: '部分端口映射删除失败，请刷新后重试',
            },
          },
        },
      })],
      stubs: {
        ProxyPortItem: true,
        ModalDialog: { template: '<div><slot name="header" /><slot /></div>' },
        BottomSheet: { template: '<div class="bs"><slot name="header" /><slot /></div>' },
        EmptyState: { template: '<div class="empty" />' },
        PanelSkeleton: true,
        RefreshButton: true,
        CopyButton: true,
      },
    },
  })
}

describe('ProxyPanelContent clear-all', () => {
  beforeEach(() => {
    mockUnregisterAll.mockReset()
    mockConfirm.mockReset()
    mockToastShow.mockReset()
    mockPorts.value = [{ localPort: 3000, port: 3000, enabled: true }, { localPort: 5173, port: 5173, enabled: true }]
  })

  it('has no clear-all button when nothing is registered', () => {
    mockPorts.value = []
    const wrapper = mountPanel()
    expect(wrapper.find('[data-action="proxy-clear-all"]').exists()).toBe(false)
  })

  it('confirms with the count before deleting anything', async () => {
    mockConfirm.mockResolvedValue(false)
    const wrapper = mountPanel()

    await wrapper.find('[data-action="proxy-clear-all"]').trigger('click')

    expect(mockConfirm).toHaveBeenCalledTimes(1)
    expect(mockConfirm.mock.calls[0][0]).toContain('2')
    expect(mockConfirm.mock.calls[0][1]).toMatchObject({ dangerous: true })
    // Cancelling must delete nothing.
    expect(mockUnregisterAll).not.toHaveBeenCalled()
  })

  it('deletes every mapping once the confirmation is accepted', async () => {
    mockConfirm.mockResolvedValue(true)
    const wrapper = mountPanel()

    await wrapper.find('[data-action="proxy-clear-all"]').trigger('click')

    expect(mockUnregisterAll).toHaveBeenCalledTimes(1)
    expect(mockToastShow).not.toHaveBeenCalled()
  })

  it('reports a partial failure instead of staying silent', async () => {
    mockConfirm.mockResolvedValue(true)
    mockUnregisterAll.mockRejectedValue(new Error('1/2 failed'))
    const wrapper = mountPanel()

    await wrapper.find('[data-action="proxy-clear-all"]').trigger('click')

    expect(mockToastShow).toHaveBeenCalledTimes(1)
    expect(mockToastShow.mock.calls[0][0]).toBe('部分端口映射删除失败，请刷新后重试')
  })
})
