import { describe, it, expect, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import ChatReadOnlyFooter from '../ChatReadOnlyFooter.vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string, params?: Record<string, unknown>) => (params ? `${key}:${JSON.stringify(params)}` : key) }),
}))

vi.mock('lucide-vue-next', () => {
  const stub = (name: string) => ({ name, template: '<svg />' })
  return { ArrowLeft: stub('ArrowLeft'), List: stub('List') }
})

// 会话列表胶囊自己隐藏（宽屏侧栏展开）的判据；这两个 composable 在其它
// 组件测试里也是这么 mock 的。
const layout = { isWideScreen: false }
const sidebar = { open: false }
vi.mock('@/composables/useWideScreenLayout', () => ({
  useWideScreenLayout: () => layout,
}))
vi.mock('@/composables/useSessionSidebar', () => ({
  useSessionSidebar: () => sidebar,
}))

vi.mock('@/components/chat/SessionListPill.vue', () => ({
  default: { name: 'SessionListPill', props: ['chatUnreadCount', 'chatRunning', 'showLabel'], emits: ['open'], template: '<button data-role="stub-session-list-pill" @click="$emit(\'open\')" />' },
}))

describe('ChatReadOnlyFooter', () => {
  it('定时任务执行：显示「继续对话」与「返回任务」，点了各发事件', async () => {
    const wrapper = mount(ChatReadOnlyFooter, {
      props: { mode: 'scheduled', taskId: 7, canContinue: true },
    })
    const cont = wrapper.find('[data-action="chat-readonly-continue"]')
    const back = wrapper.find('[data-action="chat-readonly-back-to-task"]')
    expect(cont.exists()).toBe(true)
    expect(back.exists()).toBe(true)
    await cont.trigger('click')
    await back.trigger('click')
    expect(wrapper.emitted('continue')).toBeTruthy()
    expect(wrapper.emitted('back-to-task')).toBeTruthy()
    expect(wrapper.find('[data-action="chat-readonly-resume"]').exists()).toBe(false)
  })

  it('定时任务没有任务 id：不显示「返回任务」', () => {
    const wrapper = mount(ChatReadOnlyFooter, {
      props: { mode: 'scheduled', taskId: 0, canContinue: true },
    })
    expect(wrapper.find('[data-action="chat-readonly-back-to-task"]').exists()).toBe(false)
  })

  it('执行还在跑（canContinue=false）：不显示「继续对话」', () => {
    const wrapper = mount(ChatReadOnlyFooter, {
      props: { mode: 'scheduled', taskId: 7, canContinue: false },
    })
    expect(wrapper.find('[data-action="chat-readonly-continue"]').exists()).toBe(false)
    expect(wrapper.find('[data-action="chat-readonly-back-to-task"]').exists()).toBe(true)
  })

  it('继续中：按钮禁用并显示加载文案', () => {
    const wrapper = mount(ChatReadOnlyFooter, {
      props: { mode: 'scheduled', taskId: 7, canContinue: true, continuing: true },
    })
    const cont = wrapper.find('[data-action="chat-readonly-continue"]')
    expect(cont.attributes('disabled')).toBeDefined()
    expect(cont.text()).toContain('task.exec.continueConversationLoading')
  })

  it('归档会话：显示「恢复会话」，点了发 resume', async () => {
    const wrapper = mount(ChatReadOnlyFooter, { props: { mode: 'archived' } })
    const btn = wrapper.find('[data-action="chat-readonly-resume"]')
    expect(btn.exists()).toBe(true)
    expect(wrapper.find('[data-action="chat-readonly-continue"]').exists()).toBe(false)
    await btn.trigger('click')
    expect(wrapper.emitted('resume')).toBeTruthy()
  })

  it('归档会话恢复中：按钮禁用', () => {
    const wrapper = mount(ChatReadOnlyFooter, { props: { mode: 'archived', resuming: true } })
    expect(wrapper.find('[data-action="chat-readonly-resume"]').attributes('disabled')).toBeDefined()
  })

  it('左侧永远有会话列表胶囊（窄屏上这就是唯一的会话列表入口），点了发 open-session-list', async () => {
    const wrapper = mount(ChatReadOnlyFooter, { props: { mode: 'scheduled', taskId: 7, canContinue: true } })
    const pill = wrapper.find('[data-role="stub-session-list-pill"]')
    expect(pill.exists()).toBe(true)
    await pill.trigger('click')
    expect(wrapper.emitted('open-session-list')).toBeTruthy()
  })
})
