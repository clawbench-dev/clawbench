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
// Markdown 渲染管线很重（还有 DOMPurify / KaTeX），这里只钉「路由」：传了内容就渲染。
vi.mock('@/composables/useMarkdownRenderer', () => ({
  renderMarkdownHtml: (text: string, opts?: { skipEnhancements?: boolean }) =>
    `<p class="md-out" data-skip="${String(opts?.skipEnhancements)}">${text}</p>`,
}))
// 预览用的编辑器（脚本那排）桩掉，只留 v-model/语言契约。
vi.mock('@/components/task/TaskScriptEditor.vue', () => ({
  default: defineComponent({
    name: 'TaskScriptEditor',
    props: { modelValue: String, language: String, placeholder: String, disabled: Boolean },
    template: '<div class="tse-stub">{{ modelValue }}</div>',
  }),
}))
// 抽屉桩：把 toolbar / below 插槽和保存事件露出来。
vi.mock('@/components/common/CodeEditorModal.vue', () => ({
  default: defineComponent({
    name: 'CodeEditorModal',
    props: { open: Boolean, modelValue: String, language: String, title: String },
    emits: ['close', 'save'],
    template: `<div class="cem-stub" :data-open="String(open)" :data-lang="language">
      <slot name="toolbar" />
      <button type="button" data-action="stub-insert" @click="$emit('x')">i</button>
      {{ modelValue }}
      <slot name="below" />
    </div>`,
  }),
}))

function mountPromptInspector(prompt = '# 标题\n\n正文 **粗体**', readonly = false) {
  const node = {
    id: 'n1',
    type: 'agent',
    name: '步骤一',
    x: 0,
    y: 0,
    agentId: 'a1',
    model: '',
    prompt,
    allowQuestion: false,
    maxRetries: 0,
    retryDelaySec: 2,
    timeoutSec: 1800,
    confirm: { enabled: false },
  }
  const wrapper = mount(NodeInspector, {
    props: { node, prevNodes: [{ id: 'n0', name: '准备' }], readonly },
  })
  return { wrapper, node }
}

describe('NodeInspector prompt field (markdown preview + drawer editor)', () => {
  it('renders the prompt as Markdown by default (no plain textarea)', () => {
    const { wrapper } = mountPromptInspector()
    const preview = wrapper.find('[data-role="workflow-prompt-preview"]')
    expect(preview.exists()).toBe(true)
    const md = preview.find('.markdown-body')
    expect(md.exists()).toBe(true)
    expect(md.find('.md-out').text()).toContain('# 标题')
    // 渲染走的是共享 Markdown 管线，且跳过文件路径等增强
    expect(md.find('.md-out').attributes('data-skip')).toBe('true')
    // 面板里不再有直接编辑提示词的 textarea
    expect(wrapper.find('textarea.wf-textarea-prompt').exists()).toBe(false)
  })

  it('shows a click-to-edit hint when the prompt is empty', () => {
    const { wrapper } = mountPromptInspector('')
    const preview = wrapper.find('[data-role="workflow-prompt-preview"]')
    expect(preview.find('.wf-prompt-empty').text()).toBe('workflow.node.promptClickToEdit')
    expect(preview.find('.markdown-body').exists()).toBe(false)
  })

  it('opens the editor drawer on click with the markdown language and writes the draft back', async () => {
    const { wrapper, node } = mountPromptInspector()
    const drawer = wrapper.findAllComponents({ name: 'CodeEditorModal' })
      .find((c) => c.props('language') === 'markdown')!
    expect(drawer.props('open')).toBe(false)

    await wrapper.find('[data-role="workflow-prompt-preview"]').trigger('click')
    expect(drawer.props('open')).toBe(true)
    expect(drawer.props('modelValue')).toBe('# 标题\n\n正文 **粗体**')

    await drawer.vm.$emit('save', '# 改过')
    await flushPromises()
    expect(node.prompt).toBe('# 改过')
  })

  it('does not open the drawer while the panel is read-only', async () => {
    const { wrapper } = mountPromptInspector('x', true)
    const drawer = wrapper.findAllComponents({ name: 'CodeEditorModal' })
      .find((c) => c.props('language') === 'markdown')!
    await wrapper.find('[data-role="workflow-prompt-preview"]').trigger('click')
    expect(drawer.props('open')).toBe(false)
  })

  it('lists the insertable variables in the drawer toolbar and inserts at the cursor', async () => {
    const { wrapper, node } = mountPromptInspector('开头 {{prev}}')
    // 面板里没有变量清单，只在抽屉工具栏里
    expect(wrapper.findAll('.wf-var-row').length).toBeGreaterThan(0)
    const rows = wrapper.findAll('.wf-var-row')
    expect(rows.map((r) => r.find('.wf-var-token').text())).toEqual([
      '{{input}}', '{{prev}}', '{{step:n0}}', '{{now}}', '{{round}}', '{{trigger}}', '{{project.path}}',
    ])
    expect(rows[1].classes()).toContain('is-used')
    expect(rows[0].classes()).not.toContain('is-used')
    // 每行的说明走项目自己的气泡（v-tip），不是浏览器原生 title。
    expect(rows[0].attributes('data-tip')).toBe('workflow.node.varInputHint')
    expect(rows[0].attributes('title')).toBeUndefined()
    // 插入走的是抽屉暴露的 insertText（光标处插入）
    const drawer = wrapper.findAllComponents({ name: 'CodeEditorModal' })
      .find((c) => c.props('language') === 'markdown')!
    const insertText = vi.fn()
    ;(drawer.vm as unknown as { insertText: typeof insertText }).insertText = insertText
    await rows[0].find('.wf-var-insert').trigger('click')
    expect(insertText).toHaveBeenCalled()
  })

  it('opens a help dialog by clicking anywhere on a variable row, while Insert only inserts', async () => {
    const { wrapper } = mountPromptInspector('写法 {{step:n0}}')
    const rows = wrapper.findAll('.wf-var-row')
    // 整行就是帮助入口（原生 button 语义的 role="button"），行内不再单独放问号
    expect(rows.every((r) => r.attributes('data-action') === 'workflow-var-help')).toBe(true)
    expect(wrapper.find('.wf-var-help').exists()).toBe(false)
    const help = wrapper.findAllComponents({ name: 'PromptVarHelpDialog' })
    expect(help.length).toBe(1)
    expect(help[0].props('open')).toBe(false)

    await rows[2].trigger('click')
    expect(help[0].props('open')).toBe(true)
    expect((help[0].props('row') as { kind: string; name: string })).toMatchObject({ kind: 'step', name: '准备' })

    await help[0].vm.$emit('close')
    expect(help[0].props('open')).toBe(false)
  })

  it('keeps the Insert button from opening the help dialog', async () => {
    const { wrapper } = mountPromptInspector('开头 {{prev}}')
    const help = wrapper.findAllComponents({ name: 'PromptVarHelpDialog' })[0]
    const drawer = wrapper.findAllComponents({ name: 'CodeEditorModal' })
      .find((c) => c.props('language') === 'markdown')!
    const insertText = vi.fn()
    ;(drawer.vm as unknown as { insertText: typeof insertText }).insertText = insertText

    await wrapper.findAll('.wf-var-row')[0].find('.wf-var-insert').trigger('click')
    expect(insertText).toHaveBeenCalled()
    expect(help.props('open')).toBe(false)
  })
})
