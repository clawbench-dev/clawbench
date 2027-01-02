import { describe, it, expect, vi, beforeEach } from 'vitest'
import { ref } from 'vue'
import { mount, flushPromises } from '@vue/test-utils'
import UsageMonitorsSetting from '@/components/settings/UsageMonitorsSetting.vue'

const monitors = ref([
  {
    id: 1, name: 'Claude Code', provider: 'claude', intervalSeconds: 60, timeoutSeconds: 10,
    enabled: true, notifyThreshold: 80, notifyExhausted: true, hasSecret: false, isDefault: false,
    snapshot: {
      monitorId: 1, plan: 'Claude Max',
      windows: { '5h': { usedPercent: 38 }, week: { usedPercent: 71 }, month: null },
    },
  },
])
const providers = ref([
  { id: 'claude', name: 'Claude Code', detected: true, requiresKey: false, hint: 'detected' },
  { id: 'glm', name: 'GLM', detected: false, requiresKey: true, hint: 'need key' },
  { id: 'command', name: 'Custom command', detected: false, requiresKey: false },
])
const loaded = ref(true)
const mockCreate = vi.fn().mockResolvedValue({ id: 2, name: 'New', provider: 'command' })
const mockUpdate = vi.fn().mockResolvedValue({})
const mockDelete = vi.fn().mockResolvedValue(undefined)
const mockTest = vi.fn().mockResolvedValue({ ok: true, snapshot: { monitorId: 0, windows: { '5h': { usedPercent: 10 }, week: null, month: null } } })
const mockSetDefault = vi.fn().mockResolvedValue(undefined)

vi.mock('@/composables/useUsageMonitors', () => ({
  useUsageMonitors: () => ({
    monitors, providers, loaded,
    load: vi.fn(),
    createMonitor: mockCreate,
    updateMonitor: mockUpdate,
    deleteMonitor: mockDelete,
    testMonitor: mockTest,
    setDefaultMonitor: mockSetDefault,
  }),
}))
const mockConfirm = vi.fn().mockResolvedValue(true)
vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({ confirm: mockConfirm }),
}))
vi.mock('vue-i18n', async (importOriginal) => ({
  ...(await importOriginal<typeof import('vue-i18n')>()),
  useI18n: () => ({ t: (key: string, params?: Record<string, unknown>) => params ? `${key}:${JSON.stringify(params)}` : key }),
}))

describe('UsageMonitorsSetting', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    document.body.innerHTML = ''
  })

  it('lists configured monitors with window summaries', () => {
    const wrapper = mount(UsageMonitorsSetting)
    expect(wrapper.text()).toContain('Claude Code')
    expect(wrapper.text()).toContain('38%')
    expect(wrapper.text()).toContain('71%')
    expect(wrapper.text()).toContain('usageMonitor.shortMonth —')
  })

  it('opens the add drawer and creates a command monitor', async () => {
    const wrapper = mount(UsageMonitorsSetting, { attachTo: document.body })
    await wrapper.get('[data-action="add-usage-monitor"]').trigger('click')
    await flushPromises()
    const drawer = document.body.querySelector('.bs-panel')
    expect(drawer).toBeTruthy()
    const cmdOption = Array.from(document.body.querySelectorAll('[data-provider]')).find((el) => el.getAttribute('data-provider') === 'command') as HTMLElement
    cmdOption.click()
    await flushPromises()
    const commandInput = document.body.querySelector('[data-field="command"]') as HTMLTextAreaElement
    expect(commandInput).toBeTruthy()
    commandInput.value = 'echo "{}"'
    commandInput.dispatchEvent(new Event('input'))
    const nameInput = document.body.querySelector('[data-field="name"]') as HTMLInputElement
    nameInput.value = 'My command'
    nameInput.dispatchEvent(new Event('input'))
    await flushPromises()
    const save = document.body.querySelector('[data-action="save-monitor"]') as HTMLButtonElement
    save.click()
    await flushPromises()
    expect(mockCreate).toHaveBeenCalledTimes(1)
    expect(mockCreate.mock.calls[0][0]).toMatchObject({ name: 'My command', provider: 'command', command: 'echo "{}"' })
    wrapper.unmount()
  })

  it('marks a monitor as the default from the row star', async () => {
    const wrapper = mount(UsageMonitorsSetting)
    await wrapper.get('[data-action="default-monitor-1"]').trigger('click')
    await flushPromises()
    expect(mockSetDefault).toHaveBeenCalledWith(1, true)
  })

  it('asks for confirmation in the in-app dialog before deleting', async () => {
    const wrapper = mount(UsageMonitorsSetting)
    await wrapper.get('[data-action="delete-monitor-1"]').trigger('click')
    await flushPromises()
    expect(mockConfirm).toHaveBeenCalledWith('usageMonitor.deleteConfirm:{"name":"Claude Code"}', { dangerous: true })
    expect(mockDelete).toHaveBeenCalledWith(1)
  })

  it('does not delete when the confirmation is declined', async () => {
    mockConfirm.mockResolvedValueOnce(false)
    const wrapper = mount(UsageMonitorsSetting)
    await wrapper.get('[data-action="delete-monitor-1"]').trigger('click')
    await flushPromises()
    expect(mockDelete).not.toHaveBeenCalled()
  })

  it('toggles a monitor through updateMonitor', async () => {
    const wrapper = mount(UsageMonitorsSetting)
    await wrapper.get('[data-action="toggle-monitor-1"]').trigger('click')
    expect(mockUpdate).toHaveBeenCalledWith(1, expect.objectContaining({ enabled: false }))
  })
  it('prefills the display name and explains a missing name instead of sending', async () => {
    const wrapper = mount(UsageMonitorsSetting, { attachTo: document.body })
    await wrapper.get('[data-action="add-usage-monitor"]').trigger('click')
    await flushPromises()
    const nameInput = document.body.querySelector('[data-field="name"]') as HTMLInputElement
    expect(nameInput.value).toBeTruthy()
    nameInput.value = '   '
    nameInput.dispatchEvent(new Event('input'))
    await flushPromises()
    const save = document.body.querySelector('[data-action="save-monitor"]') as HTMLButtonElement
    save.click()
    await flushPromises()
    expect(mockCreate).not.toHaveBeenCalled()
    expect(document.body.textContent).toContain('usageMonitor.nameRequired')
    wrapper.unmount()
  })

})
