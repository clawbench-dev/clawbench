import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { defineComponent } from 'vue'
import UsageMeterPopover from '@/components/common/UsageMeterPopover.vue'
import { __resetUsageMonitorsForTest, useUsageMonitors } from '@/composables/useUsageMonitors'

const mockApiGet = vi.fn()
vi.mock('@/utils/api', () => ({
  apiGet: (...args: unknown[]) => mockApiGet(...args),
  apiPost: vi.fn(),
  apiPut: vi.fn(),
  apiDelete: vi.fn(),
}))
vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))
vi.mock('@/components/common/PopupMenu.vue', () => ({
  default: defineComponent({
    props: ['show'],
    template: '<div class="popup-stub"><slot /></div>',
  }),
}))
const mockSetPendingSettingsCategory = vi.fn()
vi.mock('@/composables/useSettingsNavigation', () => ({
  setPendingSettingsCategory: (id: string) => mockSetPendingSettingsCategory(id),
}))
vi.mock('@/composables/useGlobalEvents', () => ({
  useGlobalEvents: () => ({ onEvent: () => () => {} }),
}))

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: { zh: {} },
  missingWarn: false,
  fallbackWarn: false,
})

const monitors = [
  {
    id: 1, name: 'Claude Code', provider: 'claude', intervalSeconds: 60, timeoutSeconds: 10,
    enabled: true, notifyThreshold: 80, notifyExhausted: true, hasSecret: false,
    snapshot: {
      monitorId: 1, plan: 'Claude Max', account: '个人', fetchedAt: new Date().toISOString(),
      windows: {
        '5h': { usedPercent: 42, used: 420, limit: 1000, remaining: 580, unit: 'credits', resetsAt: '2099-01-01T00:00:00Z' },
        week: { usedPercent: 71, resetsAt: '2099-01-06T00:00:00Z' },
        month: null,
      },
      extras: [{ label: 'Opus 周窗口', usedPercent: 82 }],
    },
  },
  {
    id: 2, name: 'OpenCode Go', provider: 'opencode-go', intervalSeconds: 60, timeoutSeconds: 10,
    enabled: true, notifyThreshold: 80, notifyExhausted: true, hasSecret: false,
    snapshot: {
      monitorId: 2, fetchedAt: new Date().toISOString(),
      windows: {
        '5h': { usedPercent: 18, resetsAt: '2099-01-01T00:00:00Z' },
        week: { usedPercent: 43, resetsAt: '2099-01-06T00:00:00Z' },
        month: { usedPercent: 21, resetsAt: '2099-01-20T00:00:00Z' },
      },
    },
  },
]

const mockSwitchTab = vi.fn()

function mountPopover() {
  return mount(UsageMeterPopover, {
    global: {
      plugins: [i18n],
      provide: { switchTab: mockSwitchTab },
    },
  })
}

describe('UsageMeterPopover — provider usage monitors', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    __resetUsageMonitorsForTest()
    mockApiGet.mockResolvedValue({ monitors, providers: [] })
  })

  it('shows the selected monitor and its tightest window in the capsule', async () => {
    const wrapper = mountPopover()
    await flushPromises()
    const capsule = wrapper.get('.um-capsule')
    expect(capsule.text()).toContain('Claude Code')
    expect(capsule.text()).toContain('71%')
  })

  it('shows credits quantity, missing window reason and extra warning in the popover', async () => {
    const wrapper = mountPopover()
    await flushPromises()
    const pop = wrapper.get('.um-pop')
    expect(pop.text()).toContain('420 / 1,000 credits')
    expect(pop.find('.um-pop-win.missing').exists()).toBe(true)
    expect(pop.text()).toContain('Opus 周窗口')
  })

  it('switches monitors from the popover chips', async () => {
    const wrapper = mountPopover()
    await flushPromises()
    const chip = wrapper.findAll('.um-pop-chip').find((c) => c.text().includes('OpenCode Go'))
    await chip!.trigger('click')
    expect(useUsageMonitors().selected.value?.id).toBe(2)
    expect(wrapper.get('.um-capsule').text()).toContain('OpenCode Go')
  })

  it('renders the placeholder when no monitor is configured and opens settings', async () => {
    mockApiGet.mockResolvedValue({ monitors: [], providers: [] })
    const wrapper = mountPopover()
    await flushPromises()
    const placeholder = wrapper.get('.um-capsule.is-off')
    await placeholder.trigger('click')
    expect(mockSetPendingSettingsCategory).toHaveBeenCalledWith('usageMeter')
    expect(mockSwitchTab).toHaveBeenCalledWith('settings')
  })
})
