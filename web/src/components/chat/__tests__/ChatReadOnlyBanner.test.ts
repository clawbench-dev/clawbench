import { describe, it, expect, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import ChatReadOnlyBanner from '../ChatReadOnlyBanner.vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string, params?: Record<string, unknown>) => (params ? `${key}:${JSON.stringify(params)}` : key) }),
}))

vi.mock('lucide-vue-next', () => {
  const stub = (name: string) => ({ name, template: '<svg />' })
  return { Archive: stub('Archive'), Clock: stub('Clock') }
})

describe('ChatReadOnlyBanner', () => {
  it('定时任务执行：显示任务名与第 N 次执行', () => {
    const wrapper = mount(ChatReadOnlyBanner, {
      props: { mode: 'scheduled', taskName: '每日备份', seq: 3 },
    })
    expect(wrapper.text()).toContain('每日备份')
    expect(wrapper.text()).toContain('chat.readOnly.executionNo')
    expect(wrapper.find('[data-role="chat-readonly-banner"]').attributes('data-mode')).toBe('scheduled')
  })

  it('归档会话：显示「已归档」与只读提示，模式为 archived', () => {
    const wrapper = mount(ChatReadOnlyBanner, { props: { mode: 'archived' } })
    expect(wrapper.text()).toContain('chat.readOnly.archivedTitle')
    expect(wrapper.text()).toContain('chat.readOnly.archivedHint')
    expect(wrapper.find('[data-role="chat-readonly-banner"]').attributes('data-mode')).toBe('archived')
  })

  it('「第 N 次执行」用的是任务内序号，不是全局执行 id', () => {
    const wrapper = mount(ChatReadOnlyBanner, { props: { mode: 'scheduled', taskName: 'T', seq: 2 } })
    expect(wrapper.text()).toContain('"id":2')
    // seq 为 0（缺数据）时不显示序号，避免出现「第 0 次执行」
    const noSeq = mount(ChatReadOnlyBanner, { props: { mode: 'scheduled', taskName: 'T', seq: 0 } })
    expect(noSeq.text()).not.toContain('chat.readOnly.executionNo')
  })

  it('没有任务名：回落到「定时任务执行」占位文案', () => {
    const wrapper = mount(ChatReadOnlyBanner, { props: { mode: 'scheduled', taskName: '' } })
    expect(wrapper.text()).toContain('chat.readOnly.taskTitleUnnamed')
  })

  it('按钮不在顶部条里：继续对话 / 返回任务 / 恢复会话全在底部 ChatReadOnlyFooter', () => {
    const wrapper = mount(ChatReadOnlyBanner, { props: { mode: 'scheduled', taskName: 'T', seq: 1 } })
    expect(wrapper.find('button').exists()).toBe(false)
    const archived = mount(ChatReadOnlyBanner, { props: { mode: 'archived' } })
    expect(archived.find('button').exists()).toBe(false)
  })
})
