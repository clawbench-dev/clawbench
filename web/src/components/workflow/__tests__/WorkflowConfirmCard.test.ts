import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import zh from '@/i18n/locales/zh'

vi.mock('@/components/workflow/api', () => ({
  confirmNode: vi.fn(),
}))

import { confirmNode } from '@/components/workflow/api'
import WorkflowConfirmCard from '@/components/workflow/WorkflowConfirmCard.vue'

/**
 * Mock the vue-i18n COMPOSABLE, not `createI18n`: the real plugin's install
 * awaits an async devtools handshake, which the repo's leak detector reports as
 * an async leak in every test that installs it. `createI18n` and the rest stay
 * real: `@/i18n` initializes with it (pulled in through appLog's native bridge).
 */
vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      // Minimal vue-i18n interpolation: `{name}` / `{n}` only — enough for this card.
      t: (key: string, params?: Record<string, unknown>) => {
        const raw = key.split('.').reduce<unknown>((acc, k) => (acc as Record<string, unknown>)?.[k], zh)
        const text = typeof raw === 'string' ? raw : key
        return params ? text.replace(/\{(\w+)\}/g, (_m, name: string) => String(params[name] ?? '')) : text
      },
    }),
  }
})

const input = {
  runId: 'run-1',
  nodeId: 'n1',
  title: '评审完成',
  preview: '发现三个问题',
  rejectTargets: [{ id: 'n0', name: '执行' }, { id: 'n9', name: '准备' }],
}

function mountCard(props: Record<string, unknown> = {}) {
  return mount(WorkflowConfirmCard, {
    props: { input, output: '', ...props },
  })
}

describe('WorkflowConfirmCard', () => {
  beforeEach(() => {
    vi.mocked(confirmNode).mockReset()
    vi.mocked(confirmNode).mockResolvedValue(undefined)
  })

  // 没有上游专家步骤可打回时（比如入口节点），打回按钮不出现。
  it('hides the reject button when there is no upstream agent to send back to', () => {
    const wrapper = mountCard({ input: { ...input, rejectTargets: [] } })
    expect(wrapper.find('[data-action="workflow-confirm-reject"]').exists()).toBe(false)
    expect(wrapper.find('[data-action="workflow-confirm-approve"]').exists()).toBe(true)
  })

  it('approve submits immediately and reports the action', async () => {
    const wrapper = mountCard()
    await wrapper.find('[data-action="workflow-confirm-approve"]').trigger('click')
    await flushPromises()
    expect(confirmNode).toHaveBeenCalledWith('run-1', 'n1', 'approve', '', '')
    expect(wrapper.emitted('submitted')?.[0]).toEqual(['approve'])
  })

  it('abort submits immediately', async () => {
    const wrapper = mountCard()
    await wrapper.find('[data-action="workflow-confirm-abort"]').trigger('click')
    await flushPromises()
    expect(confirmNode).toHaveBeenCalledWith('run-1', 'n1', 'abort', '', '')
  })

  // 打回要当场选退回到哪一步（默认第一个候选）、填意见；
  // 选中的目标跟着提交走。
  it('reject picks a target and needs a comment before it can be sent', async () => {
    const wrapper = mountCard()
    await wrapper.find('[data-action="workflow-confirm-reject"]').trigger('click')
    const submit = wrapper.find('[data-action="workflow-confirm-reject-submit"]')
    expect(submit.attributes('disabled')).toBeDefined()
    // 默认选中第一个候选，目标选择器在弹层里能看到两个上游步骤。
    expect(wrapper.find('.menu-select').text()).toContain('执行')

    await wrapper.find('[data-role="workflow-confirm-comment"]').setValue('要补测试')
    expect(wrapper.find('[data-action="workflow-confirm-reject-submit"]').attributes('disabled')).toBeUndefined()
    await wrapper.find('[data-action="workflow-confirm-reject-submit"]').trigger('click')
    await flushPromises()
    expect(confirmNode).toHaveBeenCalledWith('run-1', 'n1', 'reject', '要补测试', 'n0')
  })

  // 选了另一个上游步骤就打回到那一步（不是配置里定死的）。
  it('sends back to the target the user picked', async () => {
    const wrapper = mountCard()
    await wrapper.find('[data-action="workflow-confirm-reject"]').trigger('click')
    await wrapper.find('.menu-select').trigger('click')
    const items = document.body.querySelectorAll('.menu-select-item')
    expect(items.length).toBe(2)
    ;(items[1] as HTMLElement).click()
    await wrapper.find('[data-role="workflow-confirm-comment"]').setValue('重来')
    await wrapper.find('[data-action="workflow-confirm-reject-submit"]').trigger('click')
    await flushPromises()
    expect(confirmNode).toHaveBeenCalledWith('run-1', 'n1', 'reject', '重来', 'n9')
    wrapper.unmount()
  })

  it('shows the handled state from output and hides the buttons', () => {
    const wrapper = mountCard({ output: { action: 'reject', comment: '不行' } })
    expect(wrapper.find('[data-action="workflow-confirm-approve"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('已打回')
    expect(wrapper.text()).toContain('不行')
  })

  // 落库的 output 是 JSON 字符串（工具块 output 字段是 string），刷新后从
  // 库里读回来的就是字符串；按对象解析会让卡片永远停在「等你确认」。
  it('reads the handled state from a JSON string output', () => {
    const wrapper = mountCard({ output: '{"action":"approve","comment":""}' })
    expect(wrapper.find('[data-action="workflow-confirm-approve"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('已通过')
  })

  it('keeps the card actionable when the submit fails', async () => {
    vi.mocked(confirmNode).mockRejectedValueOnce(new Error('boom'))
    const wrapper = mountCard()
    await wrapper.find('[data-action="workflow-confirm-approve"]').trigger('click')
    await flushPromises()
    expect(wrapper.emitted('submitted')).toBeUndefined()
    expect(wrapper.text()).toContain('提交失败')
    expect(wrapper.find('[data-action="workflow-confirm-approve"]').attributes('disabled')).toBeUndefined()
  })

  it('does not call the API in read-only mode', async () => {
    const wrapper = mountCard({ readOnly: true })
    await wrapper.find('[data-action="workflow-confirm-approve"]').trigger('click')
    await flushPromises()
    expect(confirmNode).not.toHaveBeenCalled()
  })

  it('renders nothing for input that cannot be answered', () => {
    const wrapper = mount(WorkflowConfirmCard, {
      props: { input: { nodeId: 'n1' }, output: '' },
    })
    expect(wrapper.find('[data-role="workflow-confirm-card"]').exists()).toBe(false)
  })
})
