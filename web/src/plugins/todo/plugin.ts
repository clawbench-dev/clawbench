import { ListTodo } from 'lucide-vue-next'
import { store } from '@/stores/app'
import { useTodos, parkTodoFocus } from '@/composables/useTodos'
import { useToast } from '@/composables/useToast'
import i18n from '@/i18n'
import type { DockPlugin } from '@/composables/dockPluginTypes'

const { loadTodos, loadOpenCount } = useTodos()

/** 待办：左栏页签 + 当前项目未完成条数角标 + 按需加载。 */
export default {
  id: 'todo',
  order: 52,
  titleKey: 'nav.todos',
  descriptionKey: 'settings.dockPlugins.desc.todo',
  group: 'project',
  closable: true,
  feature: 'todo.enabled',
  settingsCategory: 'todo',
  icon: ListTodo,
  settingsPage: {
    group: 'dockModules',
    icon: ListTodo,
    kind: 'flat',
  },
  badge: () => ({ count: store.state.todoOpenCount }),
  onEnter: () => {
    void loadTodos()
  },
  // 角标（当前项目未完成数）在功能可用期间一直跟着项目走：启动时拉一次，
  // 切项目时重拉。功能关掉/页签被藏时 useDockLifecycle 会停掉它。
  startBackground: () => {
    void loadOpenCount()
    let lastRoot = store.state.projectRoot
    const timer = setInterval(() => {
      if (store.state.projectRoot !== lastRoot) {
        lastRoot = store.state.projectRoot
        void loadOpenCount()
      }
    }, 1000)
    return () => clearInterval(timer)
  },
  panel: {
    load: () => import('@/components/todo/TodoPanel.vue'),
  },
  deeplinks: [
    {
      // 引用卡「跳转到来源」：切到待办页签并展开那一条。
      // 页签懒挂载，冷跳时面板还没挂监听，所以先 park 住，面板挂上后取走。
      event: 'clawbench-open-todo',
      handler: (detail, ctx) => {
        if (ctx.tabBlocked?.('todo')) {
          useToast().show(i18n.global.t('todo.tabHidden'), { type: 'info', duration: 3000 })
          return
        }
        const todoId = Number((detail as { todoId?: unknown } | undefined)?.todoId)
        if (todoId > 0) parkTodoFocus(todoId)
        ctx.switchTab('todo')
        if (todoId > 0) {
          window.dispatchEvent(new CustomEvent('clawbench-todo-focus', { detail: { todoId } }))
        }
      },
    },
  ],
} satisfies DockPlugin
