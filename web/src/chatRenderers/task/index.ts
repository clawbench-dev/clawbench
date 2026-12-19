// task family — the scheduled-task management tools TaskCreate / TaskUpdate /
// TaskList / TaskGet / TaskStop / TaskOutput (one key-value summary view).
//
// Moved verbatim out of utils/renderToolDetail.ts; the emitted HTML is pinned
// byte for byte by utils/__tests__/renderGolden.test.ts.

import type { RenderDecl } from '@/utils/renderModuleTypes.ts'
import type { ToolInput } from '@/utils/toolRenderKit.ts'
import { escapeHtml } from '@/utils/html.ts'
import { gt } from '@/composables/useLocale'

/**
 * Render a Task management tool input with a key-value summary.
 * Used for TaskCreate, TaskUpdate, TaskList, TaskGet, TaskStop, TaskOutput.
 */
function renderTaskTool(input: ToolInput): string {
  let html = '<div class="task-tool-view">'

  // Show the most relevant fields based on what's present
  const fields: { key: string; label: string; format?: 'code' | 'text' }[] = [
    { key: 'subject', label: gt('tool.task.subject') },
    { key: 'description', label: gt('tool.task.description') },
    { key: 'taskId', label: 'ID', format: 'code' },
    { key: 'task_id', label: 'ID', format: 'code' },
    { key: 'name', label: gt('tool.task.name') },
    { key: 'cron', label: gt('tool.task.cron'), format: 'code' },
    { key: 'prompt', label: gt('tool.task.prompt') },
    { key: 'agent', label: gt('tool.task.agent') },
    { key: 'agent_id', label: gt('tool.task.agent') },
    { key: 'status', label: gt('tool.task.status') },
    { key: 'owner', label: gt('tool.task.owner') },
    { key: 'activeForm', label: gt('tool.task.activeForm') },
  ]

  let hasContent = false
  for (const f of fields) {
    const val = input[f.key]
    if (val !== undefined && val !== null && val !== '') {
      hasContent = true
      const display = typeof val === 'string' ? val : JSON.stringify(val)
      const truncated = display.length > 200 ? display.substring(0, 200) + '…' : display
      html += '<div class="task-tool-field">'
      html += `<span class="task-field-label">${escapeHtml(f.label)}</span>`
      if (f.format === 'code') {
        html += `<code class="task-field-value">${escapeHtml(truncated)}</code>`
      } else {
        html += `<span class="task-field-value">${escapeHtml(truncated)}</span>`
      }
      html += '</div>'
    }
  }

  if (!hasContent) {
    html += `<div class="task-tool-empty">${escapeHtml(gt('tool.task.noDetails'))}</div>`
  }

  html += '</div>'
  return html
}

const decls: RenderDecl[] = [
  {
    bindings: [
      'tool:TaskCreate',
      'tool:TaskUpdate',
      'tool:TaskList',
      'tool:TaskGet',
      'tool:TaskStop',
      'tool:TaskOutput',
    ],
    presentation: 'expand',
    renderInput: renderTaskTool,
  },
]

export default decls
