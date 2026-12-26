import { ListTodo } from 'lucide-vue-next'
import { store } from '@/stores/app'
import { useTodos } from '@/composables/useTodos'
import type { DockPlugin } from '@/composables/dockPluginTypes'

const { loadTodos } = useTodos()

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
  panel: {
    load: () => import('@/components/todo/TodoPanel.vue'),
  },
  deeplinks: [
    {
      // 引用卡「跳转到来源」/ 通知点进来：切到待办页签并展开那一条。
      event: 'clawbench-open-todo',
      handler: (detail, ctx) => {
        ctx.switchTab('todo')
        const todoId = Number((detail as { todoId?: unknown } | undefined)?.todoId)
        if (todoId > 0) {
          window.dispatchEvent(new CustomEvent('clawbench-todo-focus', { detail: { todoId } }))
        }
      },
    },
  ],
} satisfies DockPlugin
