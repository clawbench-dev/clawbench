// task family — the scheduled-task management tools TaskCreate / TaskUpdate /
// TaskList / TaskGet / TaskStop / TaskOutput (one key-value summary view).
//
// Moved verbatim out of utils/renderToolDetail.ts; the emitted HTML is pinned
// byte for byte by utils/__tests__/renderGolden.test.ts.

import type { RenderDecl, ToolSummaryBlock } from '@/utils/renderModuleTypes.ts'
import type { ToolInput } from '@/utils/toolRenderKit.ts'
import { mountHtmlInput } from '@/utils/toolRenderKit.ts'
import { escapeHtml } from '@/utils/html.ts'
import { gt } from '@/composables/useLocale'
import { CircleDot, FileText, ListChecks, Pencil, Plus, Target } from 'lucide-vue-next'
import { localizedToolName } from '@/utils/toolNames.ts'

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

/**
 * Mirror the Go ExtractSummary TaskUpdate special case (internal/ai/tool_meta.go):
 * TaskUpdate input is {status, taskId} with no subject/description, so derive a
 * deterministic "#<taskId> · <status>" label. Optional subject/description
 * overrides still win.
 */
function taskUpdateSummary(block: ToolSummaryBlock): string {
  const input = block.input
  if (!input || typeof input !== 'object' || Array.isArray(input)) return ''
  const subject = input.subject
  const description = input.description
  if (typeof subject === 'string' && subject) return subject
  if (typeof description === 'string' && description) return description
  const taskId = input.taskId
  const status = input.status
  if (typeof taskId === 'string' && taskId) {
    if (typeof status === 'string' && status) return `#${taskId} · ${status}`
    return `#${taskId}`
  }
  return ''
}

const decls: RenderDecl[] = [
  {
    bindings: ['tool:TaskCreate'],
    presentation: 'expand',
    icon: Plus,
    category: 'task',
    title: () => localizedToolName('TaskCreate'),
    mount: mountHtmlInput(renderTaskTool),
  },
  {
    bindings: ['tool:TaskUpdate'],
    presentation: 'expand',
    icon: Pencil,
    category: 'task',
    title: () => localizedToolName('TaskUpdate'),
    summary: taskUpdateSummary,
    mount: mountHtmlInput(renderTaskTool),
  },
  {
    bindings: ['tool:TaskList'],
    presentation: 'expand',
    icon: ListChecks,
    category: 'task',
    title: () => localizedToolName('TaskList'),
    mount: mountHtmlInput(renderTaskTool),
  },
  {
    bindings: ['tool:TaskGet'],
    presentation: 'expand',
    icon: CircleDot,
    category: 'task',
    title: () => localizedToolName('TaskGet'),
    mount: mountHtmlInput(renderTaskTool),
  },
  {
    bindings: ['tool:TaskStop'],
    presentation: 'expand',
    icon: Target,
    category: 'task',
    title: () => localizedToolName('TaskStop'),
    mount: mountHtmlInput(renderTaskTool),
  },
  {
    bindings: ['tool:TaskOutput'],
    presentation: 'expand',
    icon: FileText,
    category: 'task',
    title: () => localizedToolName('TaskOutput'),
    mount: mountHtmlInput(renderTaskTool),
  },
]

export default decls
