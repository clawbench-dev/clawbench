import { describe, it, expect, vi, beforeEach } from 'vitest'
import { ref } from 'vue'
import { mount } from '@vue/test-utils'
import SystemResourcesPanel from '../../common/SystemResourcesPanel.vue'

const mockStartPolling = vi.fn()
const mockStopPolling = vi.fn()
const mockResources = ref({
  cpu: { percent: 45.2, core_count: 4 },
  memory: { used: 8 * 1024 * 1024 * 1024, total: 16 * 1024 * 1024 * 1024, percent: 50.0 },
  disk: { used: 100 * 1024 * 1024 * 1024, total: 500 * 1024 * 1024 * 1024, percent: 20.0 },
  disk_io: { read_rate: 1024 * 1024 * 5, write_rate: 1024 * 1024 * 2 },
  network: { upload_rate: 1024 * 100, download_rate: 1024 * 500 },
  load: { load1: 1.5, load5: 1.2, load15: 1.0 },
  errors: null,
})

vi.mock('@/composables/useSystemResources', () => ({
  useSystemResources: () => ({
    resources: mockResources,
    startPolling: mockStartPolling,
    stopPolling: mockStopPolling,
  }),
}))

const mockHasHeaderUsageSpace = ref(false)
vi.mock('@/composables/useWideScreenLayout', () => ({
  useWideScreenLayout: () => ({
    isWideScreen: ref(false),
    hasHeaderUsageSpace: mockHasHeaderUsageSpace,
    leftTab: ref('chat'),
    activePane: ref('chat'),
  }),
}))

const mockSelected = ref<unknown>(null)
const mockEnabled = ref<unknown[]>([])
const mockLoaded = ref(true)
const mockLoad = vi.fn()
vi.mock('@/composables/useUsageMonitors', () => ({
  useUsageMonitors: () => ({
    enabledMonitors: mockEnabled,
    selected: mockSelected,
    loaded: mockLoaded,
    load: mockLoad,
  }),
  useMonitorRotation: () => ({ current: mockSelected, index: ref(0) }),
}))

vi.mock('vue-i18n', async (importOriginal) => ({
  ...(await importOriginal<typeof import('vue-i18n')>()),
  useI18n: () => ({ t: (key: string) => key }),
}))

function mountPanel(props?: { showServerSwitch?: boolean; wsStatus?: string }) {
  return mount(SystemResourcesPanel, {
    props,
    global: {
      stubs: {
        Cpu: true, Activity: true, MemoryStick: true, Database: true,
        HardDriveDownload: true, HardDriveUpload: true, CloudDownload: true,
        CloudUpload: true, Server: true, ArrowLeftRight: true, WifiOff: true,
        LoaderCircle: true, Gauge: true, ChevronRight: true,
      },
    },
  })
}

describe('SystemResourcesPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockResources.value = {
      cpu: { percent: 45.2, core_count: 4 },
      memory: { used: 8 * 1024 * 1024 * 1024, total: 16 * 1024 * 1024 * 1024, percent: 50.0 },
      disk: { used: 100 * 1024 * 1024 * 1024, total: 500 * 1024 * 1024 * 1024, percent: 20.0 },
      disk_io: { read_rate: 1024 * 1024 * 5, write_rate: 1024 * 1024 * 2 },
      network: { upload_rate: 1024 * 100, download_rate: 1024 * 500 },
      load: { load1: 1.5, load5: 1.2, load15: 1.0 },
      errors: null,
    }
    mockHasHeaderUsageSpace.value = false
    mockLoaded.value = true
    mockSelected.value = null
    mockEnabled.value = []
  })

  it('renders machine health rows', () => {
    const wrapper = mountPanel()
    expect(wrapper.text()).toContain('systemResources.cpu')
    expect(wrapper.text()).toContain('systemResources.memory')
    expect(wrapper.text()).toContain('45.2%')
  })

  it('hides the usage row when the header can show the capsule', () => {
    mockHasHeaderUsageSpace.value = true
    mockSelected.value = { id: 1, name: 'Claude Code', provider: 'claude', snapshot: null }
    const wrapper = mountPanel()
    expect(wrapper.find('.usage-row').exists()).toBe(false)
  })

  it('shows only the windows the source reported when the header has no room', () => {
    mockSelected.value = {
      id: 1, name: 'Claude Code', provider: 'claude',
      snapshot: {
        monitorId: 1,
        windows: {
          '5h': { usedPercent: 42, resetsAt: '2099-01-01T00:00:00Z' },
          week: { usedPercent: 71, resetsAt: '2099-01-06T00:00:00Z' },
          month: null,
        },
      },
    }
    const wrapper = mountPanel()
    const row = wrapper.get('.usage-row')
    expect(row.text()).toContain('Claude Code')
    expect(row.text()).toContain('usageMonitor.window5h')
    expect(row.text()).toContain('usageMonitor.windowWeek')
    // The month window is null — no "not provided" row, just the two real ones.
    expect(row.text()).not.toContain('usageMonitor.windowMonth')
    expect(row.text()).toContain('42%')
    expect(row.text()).toContain('71%')
    expect(row.findAll('.usage-window-row')).toHaveLength(2)
  })

  it('shows a setup placeholder when no monitor is configured', () => {
    const wrapper = mountPanel()
    expect(wrapper.get('.usage-row').text()).toContain('usageMonitor.setupHint')
  })

  it('emits open-usage-settings when the usage row is clicked', async () => {
    const wrapper = mountPanel()
    await wrapper.get('.usage-row').trigger('click')
    expect(wrapper.emitted('open-usage-settings')).toHaveLength(1)
  })
})
