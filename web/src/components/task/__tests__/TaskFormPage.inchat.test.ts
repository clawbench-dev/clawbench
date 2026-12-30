import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { ref } from 'vue'

// ── Mocks ──
// forgeEventLabels imports the real i18n singleton; stub it so the mock of
// vue-i18n below does not break createI18n.
vi.mock('@/i18n', () => ({
  default: { global: { t: (key: string) => key, locale: { value: 'zh' } } },
  // The form imports useTaskTab (to refresh the store after rotating a webhook
  // token), which pulls useSettingsConfig — its module-load migration reads
  // this key from the i18n module.
  STORAGE_KEY: 'clawbench-locale',
}))
vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key }),
}))

vi.mock('lucide-vue-next', () => {
  const stub = (name: string) => ({ name, props: ['size'], template: `<svg data-icon="${name}" />` })
  return {
    AlertTriangle: stub('AlertTriangle'),
    ChevronDown: stub('ChevronDown'),
    GitBranch: stub('GitBranch'),
    Info: stub('Info'),
    Save: stub('Save'),
    RefreshCw: stub('RefreshCw'),
  }
})

// Child components are irrelevant here: the subject is the execution-mode state
// machine (which agent the form ends up with).
const childStub = vi.hoisted(() => ({ template: '<div />' }))
vi.mock('@/components/task/TaskScriptEditor.vue', () => ({ default: childStub }))
vi.mock('@/components/task/TaskBreadcrumb.vue', () => ({ default: childStub }))
vi.mock('@/components/common/AgentIcon.vue', () => ({ default: childStub }))
vi.mock('@/components/common/AgentSelectorDrawer.vue', () => ({ default: childStub }))
vi.mock('@/components/common/LoadingIndicator.vue', () => ({ default: childStub }))
vi.mock('@/components/common/MenuSelect.vue', () => ({ default: childStub }))
vi.mock('@/components/common/ShareAddressList.vue', () => ({ default: childStub }))
vi.mock('@/composables/useShareLinks', () => ({ buildShareLinks: async () => [] }))

const agents = vi.hoisted(() => [
  { id: 'agent-own', name: 'MyAgent', backend: 'claude' },
  { id: 'agent-conv', name: 'ConvAgent', backend: 'claude' },
])
vi.mock('@/composables/useAgents', () => ({
  useAgents: () => ({
    agents: ref(agents),
    loadAgents: vi.fn(),
    getAgent: (id: string) => agents.find((a) => a.id === id),
    getAgentDefaultModelName: () => '',
  }),
}))

vi.mock('@/composables/useForgeBinding', () => ({
  useForgeBinding: () => ({
    boundRepo: { value: null },
    loading: { value: false },
    loadBoundRepo: vi.fn(),
    loadBoundRepoNow: vi.fn(),
  }),
}))

const mockApiGet = vi.hoisted(() => vi.fn())
vi.mock('@/utils/api', () => ({
  apiGet: (...args: unknown[]) => mockApiGet(...args),
  apiPost: vi.fn(),
  apiPut: vi.fn(),
}))

import TaskFormPage from '../TaskFormPage.vue'

const SESSIONS = {
  sessions: [
    { id: 'sess-1', title: '每日 AI 要闻', agentId: 'agent-conv', sessionType: 'chat' },
    { id: 'sess-group', title: '群聊', sessionType: 'group' },
  ],
}

/** Click the execution-mode card whose title is the given i18n key. */
function clickModeButton(wrapper: ReturnType<typeof mount>, labelKey: string) {
  const btn = wrapper
    .findAll('button.execution-mode-card')
    .find((b) => b.find('.execution-mode-title').text() === labelKey)
  if (!btn) throw new Error(`execution mode card ${labelKey} not found`)
  return btn.trigger('click')
}

async function mountForm(props: Record<string, unknown> = {}) {
  const wrapper = mount(TaskFormPage, {
    props: { mode: 'create', ...props },
    global: { stubs: { transition: false } },
  })
  await flushPromises()
  return wrapper
}

describe('TaskFormPage in-chat execution target', () => {
  beforeEach(() => {
    mockApiGet.mockReset()
    mockApiGet.mockResolvedValue(SESSIONS)
  })

  it('switching to in-chat adopts the conversation agent, and switching back restores the user pick', async () => {
    const wrapper = await mountForm()
    const vm = wrapper.vm as unknown as { form: Record<string, unknown> }
    // Start from an agent the user chose themselves.
    vm.form.agentId = 'agent-own'
    await flushPromises()

    await clickModeButton(wrapper, 'task.form.executionInChat')
    await flushPromises()
    expect(vm.form.targetSessionId).toBe('sess-1')
    expect(vm.form.agentId).toBe('agent-conv')

    await clickModeButton(wrapper, 'task.form.executionStandalone')
    await flushPromises()
    expect(vm.form.targetSessionId).toBe('')
    expect(vm.form.agentId).toBe('agent-own')
  })

  it('offers an archived conversation that is no longer in the list, instead of a blank picker', async () => {
    const wrapper = await mountForm({
      mode: 'edit',
      task: { id: 1, name: 'T', cronExpr: '0 8 * * *', agentId: 'agent-conv', prompt: 'p', targetSessionId: 'sess-archived' },
    })
    const vm = wrapper.vm as unknown as { targetSessionOptions: Array<{ value: string; label: string }> }
    const entry = vm.targetSessionOptions.find((o) => o.value === 'sess-archived')
    expect(entry?.label).toBe('task.form.targetSessionArchived')
    // The binding itself must survive the load: the archived id is not in the
    // fetched list, so a naive options rebuild would drop it.
    expect((wrapper.vm as unknown as { form: Record<string, unknown> }).form.targetSessionId).toBe('sess-archived')
  })
})
