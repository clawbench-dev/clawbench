import type { CategoryEntry } from '@/components/settings/settingsFieldMap'

/** 待办自己的设置页：只有一行功能状态，开关在「功能编排」里。 */
export default [
    { type: 'item', spec: { labelKey: 'settings.items.featureStatusTodo', descriptionKey: 'settings.items.todoStatusDesc', key: 'todoEnabledStatus', type: 'info', source: 'server', statusFeature: 'todo.enabled', sectionHeader: 'settings.items.featureStatusSection' } },
] satisfies CategoryEntry[]
