import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { reactive } from 'vue'
import FlowSettingsPanel from '@/components/workflow/FlowSettingsPanel.vue'
import type { WorkflowGraphSettings } from '@/components/workflow/api'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string, p?: Record<string, unknown>) => (p ? `${key}:${JSON.stringify(p)}` : key) }) }
})
vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({
    getServerValue: (path: string) => ({ 'workflow.concurrency': 3, 'workflow.run_timeout_min': 120 } as Record<string, unknown>)[path],
  }),
}))

function mountPanel(init: WorkflowGraphSettings = {}, scope: 'project' | 'global' = 'project') {
  const settings = reactive<WorkflowGraphSettings>({ ...init })
  const wrapper = mount(FlowSettingsPanel, { props: { settings, readonly: false, scope } })
  return { wrapper, settings }
}

describe('FlowSettingsPanel', () => {
  it('shows the auto-approve switch and the four flow-level numbers', () => {
    const { wrapper } = mountPanel()
    const inputs = wrapper.findAll('input[type="number"]')
    expect(inputs.length).toBe(4)
    expect(wrapper.text()).toContain('workflow.canvas.autoApprove')
    expect(wrapper.text()).toContain('workflow.settings.runTimeoutMin')
    expect(wrapper.text()).toContain('workflow.settings.concurrency')
    expect(wrapper.text()).toContain('workflow.settings.defaultTimeoutSec')
    expect(wrapper.text()).toContain('workflow.settings.defaultMaxLoops')
  })

  it('leaves blank fields empty and shows the global value as the placeholder', () => {
    const { wrapper } = mountPanel()
    const inputs = wrapper.findAll('input[type="number"]')
    expect((inputs[0].element as HTMLInputElement).value).toBe('')
    expect(inputs[0].attributes('placeholder')).toBe('120')
    expect(inputs[1].attributes('placeholder')).toBe('3')
  })

  it('writes a number back onto the settings object and emits change', async () => {
    const { wrapper, settings } = mountPanel()
    const inputs = wrapper.findAll('input[type="number"]')
    await inputs[0].setValue('240')
    await inputs[1].setValue('5')
    await inputs[2].setValue('900')
    await inputs[3].setValue('7')
    expect(settings.runTimeoutMin).toBe(240)
    expect(settings.concurrency).toBe(5)
    expect(settings.defaultTimeoutSec).toBe(900)
    expect(settings.defaultMaxLoops).toBe(7)
    expect(wrapper.emitted('change')?.length).toBeGreaterThan(0)
  })

  it('treats an emptied box as 0 (follow the global default)', async () => {
    const { wrapper, settings } = mountPanel({ runTimeoutMin: 240 })
    await wrapper.findAll('input[type="number"]')[0].setValue('')
    expect(settings.runTimeoutMin).toBe(0)
  })

  // 作用域原在画布标题栏的胶囊，搬进了这个面板：点一下 emit toggle-scope，
  // 项目级 / 全局级两态都照 ScopeBadge 的同一枚形状展示。
  it('carries the project/global scope badge and emits toggle-scope', async () => {
    const { wrapper } = mountPanel({}, 'global')
    const badge = wrapper.find('[data-role="workflow-scope-toggle"]')
    expect(badge.exists()).toBe(true)
    expect(badge.classes()).toContain('is-global')
    await badge.trigger('click')
    expect(wrapper.emitted('toggle-scope')).toHaveLength(1)
    wrapper.unmount()
  })

  it('hides the scope row in snapshot mode (the snapshot carries no scope)', () => {
    const settings = reactive<WorkflowGraphSettings>({})
    const withScope = mount(FlowSettingsPanel, { props: { settings, readonly: true, scope: 'project' } })
    expect(withScope.find('[data-role="workflow-scope-toggle"]').exists()).toBe(true)
    const hidden = mount(FlowSettingsPanel, { props: { settings, readonly: true, scope: 'project', hideScope: true } })
    expect(hidden.find('[data-role="workflow-scope-toggle"]').exists()).toBe(false)
    // 其余配置项照旧显示（只读）
    expect(hidden.findAll('input[type="number"]').length).toBe(4)
    expect((hidden.find('input[type="number"]').element as HTMLInputElement).disabled).toBe(true)
  })

  it('shows the saved values and toggles auto-approve', async () => {
    const { wrapper, settings } = mountPanel({ autoApprove: true, concurrency: 5 })
    expect((wrapper.findAll('input[type="number"]')[1].element as HTMLInputElement).value).toBe('5')
    await wrapper.findComponent({ name: 'SwitchControl' }).vm.$emit('update:modelValue', false)
    expect(settings.autoApprove).toBe(false)
  })
})
