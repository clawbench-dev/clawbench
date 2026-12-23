// misc family — the tools that do not belong to a bigger family:
// Monitor, TodoWrite, TodoRead, StructuredOutput, WeChatReply, WeComReply.
//
// Moved verbatim out of utils/renderToolDetail.ts; the emitted HTML is pinned
// byte for byte by utils/__tests__/renderGolden.test.ts.

import type { RenderDecl } from '@/utils/renderModuleTypes.ts'
import type { ToolInput } from '@/utils/toolRenderKit.ts'
import { highlightCode } from '@/utils/globals.ts'
import { escapeHtml } from '@/utils/html.ts'
import { gt } from '@/composables/useLocale'
import {
  mountHtmlOutput,
  mountHtmlInput,
  renderJsonFallback,
  str,
  renderCodeOutput,
  renderStatusOutput,
} from '@/utils/toolRenderKit.ts'
import { FileText, ListChecks, ListTodo, MessageSquare, Minimize2, Monitor } from 'lucide-vue-next'
import { localizedToolName } from '@/utils/toolNames.ts'

/**
 * Render chat reply tools (WeChatReply/WeComReply) as a message card.
 */
function renderChatReply(input: ToolInput): string {
  const message = str(input.message) || str(input.content)
  const recipient = str(input.recipient) || str(input.user)

  let html = '<div class="chat-reply-view">'
  html += '<div class="chat-reply-header">'
  html += '<span class="chat-reply-icon">💬</span>'
  if (recipient) {
    html += `<span class="chat-reply-recipient">${escapeHtml(recipient)}</span>`
  }
  html += '</div>'
  if (message) {
    const truncated = message.length > 300 ? message.substring(0, 300) + '…' : message
    html += `<div class="chat-reply-message">${escapeHtml(truncated)}</div>`
  }
  html += '</div>'
  return html
}

/**
 * Render StructuredOutput tool input as a schema preview.
 */
function renderStructuredOutput(input: ToolInput): string {
  const prompt = str(input.prompt) || str(input.instruction)

  let html = '<div class="structured-output-view">'
  html += '<span class="structured-output-icon">📋</span>'
  if (prompt) {
    const truncated = prompt.length > 200 ? prompt.substring(0, 200) + '…' : prompt
    html += `<span class="structured-output-prompt">${escapeHtml(truncated)}</span>`
  }
  html += '</div>'
  return html
}

/**
 * Render Monitor tool input as a monitor view.
 */
function renderMonitor(input: ToolInput): string {
  const command = str(input.command)
  const target = str(input.target)

  let html = '<div class="monitor-view">'
  html += '<span class="monitor-icon">📡</span>'
  if (target) {
    html += `<span class="monitor-target">${escapeHtml(target)}</span>`
  }
  if (command) {
    html += '<div class="monitor-command-body">'
    html += '<span class="bash-prompt">$</span>'
    try {
      html += highlightCode(command, 'bash')
    } catch {
      html += escapeHtml(command)
    }
    html += '</div>'
  }
  html += '</div>'
  return html
}

/**
 * Render TodoWrite tool input as a structured task list.
 * Shows todo items with their status.
 */
function renderTodoWrite(input: ToolInput): string {
  const todos = Array.isArray(input.todos) ? input.todos as Array<Record<string, unknown>> : []

  let html = '<div class="todo-write-view">'

  if (todos.length > 0) {
    html += '<div class="todo-write-list">'
    for (const todo of todos) {
      const content = str(todo.content)
      const status = str(todo.status)
      const isActive = status === 'in_progress'
      const isDone = status === 'completed'
      let icon = '○'
      let cls = 'todo-pending'
      if (isDone) { icon = '✓'; cls = 'todo-done' }
      else if (isActive) { icon = '►'; cls = 'todo-active' }
      html += `<div class="todo-item ${cls}">`
      html += `<span class="todo-icon">${icon}</span>`
      html += `<span class="todo-content">${escapeHtml(content)}</span>`
      html += '</div>'
    }
    html += '</div>'
  }

  html += '</div>'
  return html
}

/**
 * Render TodoRead tool input as a task read view.
 */
function renderTodoRead(_input: ToolInput): string {
  let html = '<div class="todo-read-view">'
  html += `<span class="todo-read-icon">📋</span>`
  html += `<span class="todo-read-label">${escapeHtml(gt('tool.todoRead.label'))}</span>`
  html += '</div>'
  return html
}

const decls: RenderDecl[] = [
  {
    bindings: ['tool:Monitor'],
    presentation: 'expand',
    icon: Monitor,
    category: 'bash',
    title: () => localizedToolName('Monitor'),
    mount: mountHtmlInput(renderMonitor),
    mountOutput: mountHtmlOutput(renderCodeOutput),
  },
  {
    bindings: ['tool:TodoWrite'],
    presentation: 'expand',
    icon: ListTodo,
    category: 'task',
    title: () => localizedToolName('TodoWrite'),
    mount: mountHtmlInput(renderTodoWrite),
    mountOutput: mountHtmlOutput(renderStatusOutput),
  },
  {
    bindings: ['tool:TodoRead'],
    presentation: 'expand',
    icon: ListChecks,
    category: 'task',
    title: () => localizedToolName('TodoRead'),
    mount: mountHtmlInput(renderTodoRead),
    mountOutput: mountHtmlOutput(renderCodeOutput),
  },
  {
    bindings: ['tool:StructuredOutput'],
    presentation: 'expand',
    icon: FileText,
    category: 'file',
    title: () => localizedToolName('StructuredOutput'),
    mount: mountHtmlInput(renderStructuredOutput),
  },
  {
    bindings: ['tool:WeChatReply'],
    presentation: 'expand',
    icon: MessageSquare,
    category: 'agent',
    title: () => localizedToolName('WeChatReply'),
    mount: mountHtmlInput(renderChatReply),
  },
  {
    bindings: ['tool:WeComReply'],
    presentation: 'expand',
    icon: MessageSquare,
    category: 'agent',
    title: () => localizedToolName('WeComReply'),
    mount: mountHtmlInput(renderChatReply),
  },
  {
    // Context compaction is reported as a kind=think pseudo-tool by the ACP
    // adapters. Without its own declaration it falls through to the kind
    // table and renders as "DeepThink".
    bindings: ['tool:ContextCompaction'],
    presentation: 'expand',
    icon: Minimize2,
    category: 'task',
    title: () => localizedToolName('ContextCompaction'),
    mount: mountHtmlInput(renderJsonFallback),
    mountOutput: mountHtmlOutput(renderCodeOutput),
  },
]

export default decls
