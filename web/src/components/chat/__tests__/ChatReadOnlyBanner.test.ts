import { describe, it, expect, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import ChatReadOnlyBanner from '../ChatReadOnlyBanner.vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string, params?: Record<string, unknown>) => (params ? `${key}:${JSON.stringify(params)}` : key) }),
}))

vi.mock('lucide-vue-next', () => {
  const stub = (name: string) => ({ name, template: '<svg />' })
  return { Archive: stub('Archive'), ArrowLeft: stub('ArrowLeft'), Clock: stub('Clock'), RotateCcw: stub('RotateCcw') }
})

describe('ChatReadOnlyBanner', () => {
  it('定时任务执行：显示任务名与「返回任务」，点了发 back-to-task', async () => {
    const wrapper = mount(ChatReadOnlyBanner, {
      props: { mode: 'scheduled', taskName: '每日备份', taskId: 7, seq: 3 },
    })
    expect(wrapper.text()).toContain('每日备份')
    expect(wrapper.text()).toContain('chat.readOnly.executionNo')
    const btn = wrapper.find('[data-action="chat-readonly-back-to-task"]')
    expect(btn.exists()).toBe(true)
    await btn.trigger('click')
    expect(wrapper.emitted('back-to-task')).toBeTruthy()
    expect(wrapper.find('[data-action="chat-readonly-resume"]').exists()).toBe(false)
  })

  it('归档会话：显示「已归档」与「恢复会话」，点了发 resume', async () => {
    const wrapper = mount(ChatReadOnlyBanner, { props: { mode: 'archived' } })
    expect(wrapper.text()).toContain('chat.readOnly.archivedTitle')
    const btn = wrapper.find('[data-action="chat-readonly-resume"]')
    expect(btn.exists()).toBe(true)
    await btn.trigger('click')
    expect(wrapper.emitted('resume')).toBeTruthy()
    expect(wrapper.find('[data-action="chat-readonly-back-to-task"]').exists()).toBe(false)
  })

  it('归档会话恢复中：按钮禁用', () => {
    const wrapper = mount(ChatReadOnlyBanner, { props: { mode: 'archived', resuming: true } })
    expect(wrapper.find('[data-action="chat-readonly-resume"]').attributes('disabled')).toBeDefined()
  })

  it('定时任务没有任务 id：不显示「返回任务」', () => {
    const wrapper = mount(ChatReadOnlyBanner, { props: { mode: 'scheduled', taskName: '', taskId: 0 } })
    expect(wrapper.find('[data-action="chat-readonly-back-to-task"]').exists()).toBe(false)
  })

  it('「第 N 次执行」用的是任务内序号，不是全局执行 id', async () => {
    const wrapper = mount(ChatReadOnlyBanner, { props: { mode: 'scheduled', taskName: 'T', taskId: 7, seq: 2 } })
    expect(wrapper.text()).toContain('"id":2')
    // seq 为 0（缺数据）时不显示序号，避免出现「第 0 次执行」
    const noSeq = mount(ChatReadOnlyBanner, { props: { mode: 'scheduled', taskName: 'T', taskId: 7, seq: 0 } })
    expect(noSeq.text()).not.toContain('chat.readOnly.executionNo')
  })
})
