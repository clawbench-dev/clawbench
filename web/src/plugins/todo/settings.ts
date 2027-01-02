import type { CategoryEntry } from '@/components/settings/settingsFieldMap'

/** 待办自己的设置页：功能状态一行 + 已完成待办的自动清理；总开关在「功能编排」里。 */
export default [
    { type: 'item', spec: { labelKey: 'settings.items.featureStatusTodo', descriptionKey: 'settings.items.todoStatusDesc', key: 'todoEnabledStatus', type: 'info', source: 'server', statusFeature: 'todo.enabled', sectionHeader: 'settings.items.featureStatusSection' } },
    // 开关 + 天数（照任务执行记录 / 上传文件的保留清理）：0 天会跟「关掉」分不清。
    { type: 'item', spec: { labelKey: 'settings.items.todoRetentionEnabled', descriptionKey: 'settings.items.todoRetentionEnabledDesc', key: 'todo.retention_enabled', type: 'switch', source: 'server', sectionHeader: 'settings.items.todoRetentionSection' } },
    { type: 'item', spec: { labelKey: 'settings.items.todoRetentionDays', descriptionKey: 'settings.items.todoRetentionDaysDesc', key: 'todo.retention_days', type: 'number', source: 'server', min: 1, max: 3650, disableUnless: { key: 'todo.retention_enabled', value: true }, sectionHeader: 'settings.items.todoRetentionSection' } },
] satisfies CategoryEntry[]
