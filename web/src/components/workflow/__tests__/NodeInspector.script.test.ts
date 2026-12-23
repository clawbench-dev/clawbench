import { describe, expect, it, vi } from 'vitest'
import { computed, ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent } from 'vue'
import NodeInspector from '@/components/workflow/NodeInspector.vue'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  const t = (key: string, params?: Record<string, unknown>) =>
    params ? `${key}(${Object.values(params).join(',')})` : key
  return { ...actual, useI18n: () => ({ t }) }
})

vi.mock('@/composables/useAgents', () => ({
  useAgents: () => ({
    selectableAgents: ref([]),
    getAgentModels: () => [],
    getAgentBackend: () => 'claude',
    getAgent: () => null,
    getAgentThinkingEffortLevelsIncludingACP: () => [],
    getAgentAvailableModes: () => [],
    getDefaultModelId: () => '',
    getEffectiveThinkingEffortForModel: () => '',
    getEffectiveModeId: () => '',
  }),
}))
vi.mock('@/composables/useSettingsConfig', () => ({ useSettingsConfig: () => ({ getServerValue: () => [] }) }))
vi.mock('@/composables/useAgentSkills', () => ({
  useAgentSkills: () => ({
    builtin: computed(() => []), rows: ref([]), projectPath: ref(''), loaded: ref(true),
    loading: ref(false), saving: ref(false), error: ref(''), selectedCount: ref(0), toggle: vi.fn(),
  }),
}))
vi.mock('@/composables/useAgentKb', () => ({
  useAgentKb: () => ({
    rows: ref([]), projectPath: ref(''), loaded: ref(true), loading: ref(false),
    saving: ref(false), error: ref(''), selectedCount: ref(0), toggle: vi.fn(), bulk: vi.fn(),
  }),
}))

// 预览用的是真 CodeMirror，太重；桩掉只留 v-model/语言契约。
vi.mock('@/components/task/TaskScriptEditor.vue', () => ({
  default: defineComponent({
    name: 'TaskScriptEditor',
    props: { modelValue: String, language: String, placeholder: String, disabled: Boolean },
    template: '<div class="tse-stub" :data-lang="language" :data-disabled="String(disabled)">{{ modelValue }}</div>',
  }),
}))
vi.mock('@/components/common/CodeEditorModal.vue', () => ({
  default: defineComponent({
    name: 'CodeEditorModal',
    props: { open: Boolean, modelValue: String, language: String, title: String },
    emits: ['close', 'save'],
    template: '<div class="cem-stub" :data-open="String(open)" :data-lang="language">{{ modelValue }}</div>',
  }),
}))
function makeScriptNode(extra: Record<string, unknown> = {}) {
  return {
    id: 's1',
    type: 'script',
    name: '脚本 1',
    x: 0,
    y: 0,
    scriptLanguage: 'shell',
    script: 'echo hi',
    allowQuestion: false,
    maxRetries: 0,
    retryDelaySec: 2,
    timeoutSec: 900,
    confirm: { enabled: false, rejectTo: '', maxReworks: 2 },
    ...extra,
  }
}

function mountInspector(extra: Record<string, unknown> = {}, readonly = false) {
  const node = makeScriptNode(extra)
  const wrapper = mount(NodeInspector, {
    props: { node, upstreamAgents: [], prevNodes: [], readonly },
  })
  return { wrapper, node }
}

describe('NodeInspector script step', () => {
  it('uses the shared .seg segmented control (not a full-width tab row)', () => {
    const { wrapper } = mountInspector()
    const seg = wrapper.find('.seg')
    expect(seg.exists()).toBe(true)
    expect(seg.findAll('.seg-btn').map((b) => b.text())).toEqual(['Shell', 'Python'])
    // 页头小页签只剩「基础 / 高级」那一排；语言不再用 SegmentedTabs
    expect(wrapper.findAll('.segmented-tab').map((b) => b.text())).toEqual([
      'workflow.node.basicTab',
      'workflow.node.advancedTab',
    ])
  })

  it('marks the active language and writes it back on click', async () => {
    const { wrapper, node } = mountInspector()
    expect(wrapper.findAll('.seg-btn')[0].classes()).toContain('active')
    await wrapper.findAll('.seg-btn')[1].trigger('click')
    expect(node.scriptLanguage).toBe('python')
    expect(wrapper.findAll('.seg-btn')[1].classes()).toContain('active')
    // 预览的语言跟着切换
    expect(wrapper.find('.tse-stub').attributes('data-lang')).toBe('python')
  })

  it('shows the script in a read-only highlighted preview with a click-to-edit hint', () => {
    const { wrapper } = mountInspector()
    const preview = wrapper.find('[data-role="workflow-script-preview"]')
    expect(preview.exists()).toBe(true)
    expect(wrapper.find('.tse-stub').attributes('data-disabled')).toBe('true')
    expect(wrapper.find('.tse-stub').text()).toBe('echo hi')
    expect(preview.attributes('title')).toBe('workflow.node.scriptEditTitle')
  })

  it('opens the edit modal on click and writes the saved draft back into the node', async () => {
    const { wrapper, node } = mountInspector()
    const modal = wrapper.findComponent({ name: 'CodeEditorModal' })
    expect(modal.props('open')).toBe(false)
    await wrapper.find('[data-role="workflow-script-preview"]').trigger('click')
    expect(modal.props('open')).toBe(true)
    expect(modal.props('modelValue')).toBe('echo hi')
    await modal.vm.$emit('save', 'echo edited')
    expect(node.script).toBe('echo edited')
  })

  it('does not open the editor when the panel is read-only', async () => {
    const { wrapper } = mountInspector({}, true)
    await wrapper.find('[data-role="workflow-script-preview"]').trigger('click')
    expect(wrapper.findComponent({ name: 'CodeEditorModal' }).props('open')).toBe(false)
  })
})
