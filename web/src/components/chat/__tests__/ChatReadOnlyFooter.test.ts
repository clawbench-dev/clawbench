import { describe, it, expect, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import ChatReadOnlyFooter from '../ChatReadOnlyFooter.vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string, params?: Record<string, unknown>) => (params ? `${key}:${JSON.stringify(params)}` : key) }),
}))

vi.mock('lucide-vue-next', () => {
  const stub = (name: string) => ({ name, template: '<svg />' })
  return { ArrowLeft: stub('ArrowLeft'), List: stub('List'), Trash2: stub('Trash2') }
})

// 会话列表胶囊自己隐藏（宽屏侧栏展开）的判据；这两个 composable 在其它
// 组件测试里也是这么 mock 的。
const layout = { isWideScreen: false }
const sidebar = { open: false }
vi.mock('@/composables/useWideScreenLayout', async () => {
  // 真组件返回的是 ref（模板里自动解包、脚本里读 .value），mock 也要给 ref，
  // 否则脚本里的 isWideScreen.value 恒为 undefined（被当成窄屏）。
  const { computed } = await import('vue')
  return {
    useWideScreenLayout: () => ({ isWideScreen: computed(() => layout.isWideScreen) }),
  }
})
vi.mock('@/composables/useSessionSidebar', async () => {
  // 同 useWideScreenLayout：真组件里的 open 是 ref，脚本里读 .value。
  const { computed } = await import('vue')
  return {
    useSessionSidebar: () => ({ open: computed(() => sidebar.open) }),
  }
})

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

  it('归档会话：还有「删除」按钮（危险色），点了发 destroy', async () => {
    const wrapper = mount(ChatReadOnlyFooter, { props: { mode: 'archived' } })
    const btn = wrapper.find('[data-action="chat-readonly-destroy"]')
    expect(btn.exists()).toBe(true)
    expect(btn.classes()).toContain('fbtn-danger')
    await btn.trigger('click')
    expect(wrapper.emitted('destroy')).toBeTruthy()
  })

  it('归档会话删除中：按钮禁用并显示加载文案', () => {
    const wrapper = mount(ChatReadOnlyFooter, { props: { mode: 'archived', destroying: true } })
    const btn = wrapper.find('[data-action="chat-readonly-destroy"]')
    expect(btn.attributes('disabled')).toBeDefined()
    expect(btn.text()).toContain('common.loading')
  })

  it('定时任务执行没有「删除」按钮（删它要回任务里删）', () => {
    const wrapper = mount(ChatReadOnlyFooter, {
      props: { mode: 'scheduled', taskId: 7, canContinue: true },
    })
    expect(wrapper.find('[data-action="chat-readonly-destroy"]').exists()).toBe(false)
  })

  it('宽屏：任务页就在左边，不显示「返回任务」（「继续对话」照常）', () => {
    layout.isWideScreen = true
    try {
      const wrapper = mount(ChatReadOnlyFooter, {
        props: { mode: 'scheduled', taskId: 7, canContinue: true },
      })
      expect(wrapper.find('[data-action="chat-readonly-back-to-task"]').exists()).toBe(false)
      expect(wrapper.find('[data-action="chat-readonly-continue"]').exists()).toBe(true)
    } finally {
      layout.isWideScreen = false
    }
  })

  it('宽屏且侧栏展开、又没有「继续对话」可下：整条底栏不渲染', () => {
    layout.isWideScreen = true
    sidebar.open = true
    try {
      const wrapper = mount(ChatReadOnlyFooter, {
        props: { mode: 'scheduled', taskId: 7, canContinue: false },
      })
      expect(wrapper.find('[data-role="chat-readonly-footer"]').exists()).toBe(false)
    } finally {
      layout.isWideScreen = false
      sidebar.open = false
    }
  })

  it('左侧永远有会话列表胶囊（窄屏上这就是唯一的会话列表入口），点了发 open-session-list', async () => {
    const wrapper = mount(ChatReadOnlyFooter, { props: { mode: 'scheduled', taskId: 7, canContinue: true } })
    const pill = wrapper.find('[data-role="stub-session-list-pill"]')
    expect(pill.exists()).toBe(true)
    await pill.trigger('click')
    expect(wrapper.emitted('open-session-list')).toBeTruthy()
  })
})
