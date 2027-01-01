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

// 宽屏时「返回任务」不显示（任务页就在左边）；这个 composable 在其它组件
// 测试里也是这么 mock 的。
const layout = { isWideScreen: false }
vi.mock('@/composables/useWideScreenLayout', async () => {
  // 真组件返回的是 ref（模板里自动解包、脚本里读 .value），mock 也要给 ref，
  // 否则脚本里的 isWideScreen.value 恒为 undefined（被当成窄屏）。
  const { computed } = await import('vue')
  return {
    useWideScreenLayout: () => ({ isWideScreen: computed(() => layout.isWideScreen) }),
  }
})

vi.mock('@/components/chat/SessionListPill.vue', () => ({
  default: { name: 'SessionListPill', props: ['chatUnreadCount', 'chatRunning', 'showLabel', 'size'], emits: ['open'], template: '<button data-role="stub-session-list-pill" @click="$emit(\'open\')" />' },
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

  it('执行还在跑（canContinue=false）：按钮仍在，但禁用灰显，原因走 v-tip', () => {
    const wrapper = mount(ChatReadOnlyFooter, {
      props: { mode: 'scheduled', taskId: 7, canContinue: false },
    })
    const cont = wrapper.find('[data-action="chat-readonly-continue"]')
    expect(cont.exists()).toBe(true)
    expect(cont.attributes('disabled')).toBeDefined()
    expect(cont.text()).toContain('task.exec.continueConversation')
    // 禁用原因挂在包装 span 的 v-tip 上（禁用按钮自己会吞掉指针事件）
    const anchor = cont.element.parentElement as HTMLElement
    expect((anchor as any)._tipState.explicitText).toBe('task.exec.continueWhileRunning')
    expect(wrapper.find('[data-action="chat-readonly-back-to-task"]').exists()).toBe(true)
  })

  it('执行中按钮禁用：点了不发 continue 事件', async () => {
    const wrapper = mount(ChatReadOnlyFooter, {
      props: { mode: 'scheduled', taskId: 7, canContinue: false },
    })
    await wrapper.find('[data-action="chat-readonly-continue"]').trigger('click')
    expect(wrapper.emitted('continue')).toBeFalsy()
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

  it('宽屏且侧栏展开：底栏照常渲染（「继续对话」常驻，执行中只是禁用）', () => {
    layout.isWideScreen = true
    try {
      const wrapper = mount(ChatReadOnlyFooter, {
        props: { mode: 'scheduled', taskId: 7, canContinue: false },
      })
      expect(wrapper.find('[data-role="chat-readonly-footer"]').exists()).toBe(true)
      expect(wrapper.find('[data-action="chat-readonly-continue"]').exists()).toBe(true)
      expect(wrapper.find('[data-action="chat-readonly-back-to-task"]').exists()).toBe(false)
    } finally {
      layout.isWideScreen = false
    }
  })

  it('左侧永远有会话列表胶囊（窄屏上这就是唯一的会话列表入口），点了发 open-session-list', async () => {
    const wrapper = mount(ChatReadOnlyFooter, { props: { mode: 'scheduled', taskId: 7, canContinue: true } })
    const pill = wrapper.find('[data-role="stub-session-list-pill"]')
    expect(pill.exists()).toBe(true)
    // 跟旁边那一排 `.fbtn--lg` 命令对齐尺寸（风格仍是胶囊自己的中性款）。
    expect(wrapper.findComponent({ name: 'SessionListPill' }).props('size')).toBe('lg')
    await pill.trigger('click')
    expect(wrapper.emitted('open-session-list')).toBeTruthy()
  })
})
