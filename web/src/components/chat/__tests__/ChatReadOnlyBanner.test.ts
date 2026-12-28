import { describe, it, expect, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import ChatReadOnlyBanner from '../ChatReadOnlyBanner.vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string, params?: Record<string, unknown>) => (params ? `${key}:${JSON.stringify(params)}` : key) }),
}))

// format.ts 走 i18n 单例（createI18n），本文件的 vue-i18n 是精简 mock，直接桩掉格式化函数。
vi.mock('@/utils/format.ts', () => ({
  formatDateTime: (v: string) => `DT(${v})`,
}))

vi.mock('lucide-vue-next', () => {
  const stub = (name: string) => ({ name, template: '<svg />' })
  return { Archive: stub('Archive'), Clock: stub('Clock') }
})

describe('ChatReadOnlyBanner', () => {
  it('定时任务执行：显示任务名与实际执行时间', () => {
    const wrapper = mount(ChatReadOnlyBanner, {
      props: { mode: 'scheduled', taskName: '每日备份', at: '2026-12-01 09:30:00' },
    })
    expect(wrapper.text()).toContain('每日备份')
    const time = wrapper.find('[data-role="chat-readonly-time"]')
    expect(time.exists()).toBe(true)
    expect(time.text()).toBe('DT(2026-12-01 09:30:00)')
    expect(wrapper.find('[data-role="chat-readonly-banner"]').attributes('data-mode')).toBe('scheduled')
  })

  it('归档会话：显示「已归档」与只读提示，模式为 archived', () => {
    const wrapper = mount(ChatReadOnlyBanner, { props: { mode: 'archived' } })
    expect(wrapper.text()).toContain('chat.readOnly.archivedTitle')
    expect(wrapper.text()).toContain('chat.readOnly.archivedHint')
    expect(wrapper.find('[data-role="chat-readonly-banner"]').attributes('data-mode')).toBe('archived')
  })

  it('没有执行时间（缺数据）：不显示时间那一格', () => {
    const wrapper = mount(ChatReadOnlyBanner, { props: { mode: 'scheduled', taskName: 'T', at: '' } })
    expect(wrapper.find('[data-role="chat-readonly-time"]').exists()).toBe(false)
    // 不再出现「第 N 次执行」这类序号文案
    expect(wrapper.text()).not.toContain('第')
  })

  it('没有任务名：回落到「定时任务执行」占位文案', () => {
    const wrapper = mount(ChatReadOnlyBanner, { props: { mode: 'scheduled', taskName: '' } })
    expect(wrapper.text()).toContain('chat.readOnly.taskTitleUnnamed')
  })

  it('按钮不在顶部条里：继续对话 / 返回任务 / 恢复会话全在底部 ChatReadOnlyFooter', () => {
    const wrapper = mount(ChatReadOnlyBanner, { props: { mode: 'scheduled', taskName: 'T', at: '2026-12-01 09:30:00' } })
    expect(wrapper.find('button').exists()).toBe(false)
    const archived = mount(ChatReadOnlyBanner, { props: { mode: 'archived' } })
    expect(archived.find('button').exists()).toBe(false)
  })
})
