// agent family — sub-agent delegation and the codex / team collaboration tools:
// Agent, Task, wait, SendMessage, ComputerUse, TeamCreate, TeamDelete.
//
// Moved verbatim out of utils/renderToolDetail.ts; the emitted HTML is pinned
// byte for byte by utils/__tests__/renderGolden.test.ts.

import type { RenderDecl } from '@/utils/renderModuleTypes.ts'
import type { ToolInput } from '@/utils/toolRenderKit.ts'
import { escapeHtml } from '@/utils/html.ts'
import { renderMarkdown } from '@/composables/useMarkdownRenderer.ts'
import { gt } from '@/composables/useLocale.ts'
import { ANNOTATION_SKIP_ATTR } from '@/utils/annotationScope.ts'
import {
  mountHtmlOutput,
  mountHtmlInput,
  str,
  subagentTitle,
  collectInputAnnotations,
  renderMarkdownOutput,
} from '@/utils/toolRenderKit.ts'
import { Bot, Monitor, Send, Users, Wrench } from 'lucide-vue-next'
import { localizedToolName } from '@/utils/toolNames.ts'
import { bareModelId } from '@/utils/modelSelection.ts'
import { formatModelIdForDisplay } from '@/utils/modelDisplay.ts'

/**
 * Render Agent tool input as a sub-agent call view.
 * Shows agent type badge + description + full markdown-rendered prompt.
 */
function renderAgentCall(input: ToolInput): string {
  // Codex sub-agent lifecycle control frames (Start/Complete/Interact/Interrupt
  // subagent) carry { activityKind, agentPath, agentThreadId } instead of the
  // claude-style { subagent_type, description, prompt }. Without this branch the
  // detail view renders empty — only the title pill (name + summary) was shown.
  const activity = str(input.activityKind)
  if (activity) {
    return renderCodexAgentActivity(input, activity)
  }

  const description = str(input.description)
  const prompt = str(input.prompt)
  // OpenCode 2.x names the sub-agent in `agent` (v1/Claude use `subagent_type`).
  const subagentType = str(input.subagent_type) || str(input.mode) || str(input.agent)
  // The built-in agent's task tool takes an optional `model`: the delegation
  // model this sub-task runs on. Shown as a badge so the detail says which
  // model the child used; absent means the child ran on the parent's model.
  const model = str(input.model)

  let html = '<div class="agent-call-view">'

  // Type badge + description
  html += '<div class="agent-call-header">'
  if (subagentType) {
    html += `<span class="agent-type-badge">${escapeHtml(subagentType)}</span>`
  }
  if (model) {
    const label = formatModelIdForDisplay(bareModelId(model))
    html += `<span class="agent-model-badge" title="${escapeHtml(label)}">${escapeHtml(gt('tool.agent.model'))} ${escapeHtml(label)}</span>`
  }
  if (description) {
    html += `<span class="agent-call-desc">${escapeHtml(description)}</span>`
  }
  html += '</div>'

  // Prompt (full content, markdown rendered)
  if (prompt) {
    const { html: rendered, detectedPaths, detectedSHAs } = renderMarkdown(prompt, {
      sanitize: true,
      wrapTables: false,
    })
    collectInputAnnotations(detectedPaths, detectedSHAs)
    html += `<div class="agent-call-prompt">${rendered}</div>`
  }

  html += '</div>'
  return html
}

/** Human-readable label for a codex sub-agent lifecycle activity kind. */
const CODEX_AGENT_ACTIVITY_LABELS: Record<string, string> = {
  started: 'started',
  interacted: 'interacted',
  interrupted: 'interrupted',
  completed: 'completed',
}

/**
 * Render a codex sub-agent lifecycle control frame (Start/Complete/Interact/
 * Interrupt subagent). These are ACP control frames, not ordinary delegation
 * calls: they carry { activityKind, agentPath, agentThreadId } and the sub-agent
 * runs in a separate thread whose content is not on the parent wire.
 */
function renderCodexAgentActivity(input: ToolInput, activity: string): string {
  const label = CODEX_AGENT_ACTIVITY_LABELS[activity] || activity
  const path = str(input.agentPath)
  const threadId = str(input.agentThreadId)
  const basename = path.split('/').filter(Boolean).pop() || path

  let html = '<div class="agent-call-view codex-agent-activity">'
  html += '<div class="agent-call-header">'
  html += `<span class="agent-type-badge codex-activity-badge">${escapeHtml(label)}</span>`
  if (basename) {
    html += `<span class="agent-call-desc">${escapeHtml(basename)}</span>`
  }
  html += '</div>'

  // The agent path is an opaque sub-agent identifier, not a file on disk, and
  // the thread id is a UUID — its hex segments look like abbreviated SHAs to
  // the commit annotator, which split one UUID into two pending chips.
  if (path) {
    html += `<div class="codex-agent-path" ${ANNOTATION_SKIP_ATTR}><span class="codex-agent-path-label">agent</span><code>${escapeHtml(path)}</code></div>`
  }
  if (threadId) {
    html += `<div class="codex-agent-thread" ${ANNOTATION_SKIP_ATTR}><span class="codex-agent-path-label">thread</span><code>${escapeHtml(threadId)}</code></div>`
  }

  html += '</div>'
  return html
}

/**
 * Render a codex collaboration `wait` tool input.
 * The parent thread blocks until a child agent's mailbox has activity
 * (or timeout); the tool itself carries no child reference.
 */
function renderWaitCall(input: ToolInput): string {
  const sender = str(input.senderThreadId)
  const status = str(input.status)
  const agentStates = input.agentsStates
  const hasAgents = typeof agentStates === 'object' && agentStates !== null && Object.keys(agentStates as Record<string, unknown>).length > 0

  let html = '<div class="wait-call-view">'
  html += '<div class="wait-call-header">'
  html += '<span class="wait-call-label">wait</span>'
  if (status) {
    html += `<span class="wait-call-status">${escapeHtml(status)}</span>`
  }
  html += '</div>'
  if (hasAgents) {
    html += '<div class="wait-call-agents">waiting for sub-agent</div>'
  }
  // Same as the codex lifecycle frames: a thread id is a UUID, and its hex
  // segments would otherwise be split into abbreviated-commit chips.
  if (sender) {
    html += `<div class="wait-call-sender" ${ANNOTATION_SKIP_ATTR}><span class="codex-agent-path-label">thread</span><code>${escapeHtml(sender)}</code></div>`
  }
  html += '</div>'
  return html
}

/**
 * Render SendMessage tool input as a message card.
 */
function renderSendMessage(input: ToolInput): string {
  const recipient = str(input.recipient)
  const content = str(input.content) || str(input.message)

  let html = '<div class="send-message-view">'
  html += '<div class="send-message-header">'
  html += '<span class="send-message-icon">💬</span>'
  if (recipient) {
    html += `<span class="send-message-recipient">${escapeHtml(gt('tool.sendMessage.to'))} ${escapeHtml(recipient)}</span>`
  }
  html += '</div>'
  if (content) {
    const truncated = content.length > 300 ? content.substring(0, 300) + '…' : content
    html += `<div class="send-message-content">${escapeHtml(truncated)}</div>`
  }
  html += '</div>'
  return html
}

/**
 * Render ComputerUse tool input as a computer action view.
 */
function renderComputerUse(input: ToolInput): string {
  const action = str(input.action)
  const description = str(input.description) || str(input.text)

  let html = '<div class="computer-use-view">'
  html += '<div class="computer-use-header">'
  html += '<span class="computer-use-icon">🖥️</span>'
  if (action) {
    html += `<span class="computer-use-action">${escapeHtml(action)}</span>`
  }
  html += '</div>'
  if (description) {
    const truncated = description.length > 200 ? description.substring(0, 200) + '…' : description
    html += `<div class="computer-use-desc">${escapeHtml(truncated)}</div>`
  }
  html += '</div>'
  return html
}

/**
 * Render team management tools (TeamCreate/TeamDelete) as a simple card.
 */
function renderTeamTool(input: ToolInput): string {
  const name = str(input.name) || str(input.team_name)

  let html = '<div class="team-tool-view">'
  html += '<span class="team-tool-icon">👥</span>'
  if (name) {
    html += `<span class="team-tool-name">${escapeHtml(name)}</span>`
  }
  html += '</div>'
  return html
}

/**
 * Display-name rule for the Agent-family delegation tools: the sub-agent type
 * when the call names one, otherwise the tool's own localized label. Codex
 * sub-agent lifecycle frames carry no subagent_type — their child name came
 * from the backend's `display_name` (agentPath basename / activityKind), so
 * the declared title reproduces it now that a declared title outranks
 * `block.display_name` (design: 「覆盖顺序」).
 */
function agentTitle(input?: ToolInput): string {
  const sub = subagentTitle(input)
  if (sub) return sub
  const activity = str(input?.activityKind)
  if (activity) {
    const agentPath = str(input?.agentPath)
    const base = agentPath.split('/').filter(Boolean).pop()
    return base || activity
  }
  return localizedToolName('Agent')
}

function taskTitle(input?: ToolInput): string {
  return subagentTitle(input) || localizedToolName('Task')
}

const decls: RenderDecl[] = [
  {
    bindings: ['tool:Agent'],
    presentation: 'expand',
    icon: Bot,
    category: 'agent',
    title: agentTitle,
    mount: mountHtmlInput(renderAgentCall),
    mountOutput: mountHtmlOutput(renderMarkdownOutput),
  },
  {
    // ACP's generic Task delegates the same way as Agent, but its result is not
    // a markdown report — no output renderer, so it keeps the smart fallback.
    bindings: ['tool:Task'],
    presentation: 'expand',
    icon: Bot,
    category: 'agent',
    title: taskTitle,
    mount: mountHtmlInput(renderAgentCall),
  },
  {
    bindings: ['tool:wait'],
    presentation: 'expand',
    // Codex's collaboration wait has no icon of its own in the built-in table
    // (see utils/toolNames.ts) — the generic wrench, same look it always had.
    icon: Wrench,
    category: 'fallback',
    title: () => localizedToolName('wait'),
    mount: mountHtmlInput(renderWaitCall),
  },
  {
    bindings: ['tool:SendMessage'],
    presentation: 'expand',
    icon: Send,
    category: 'agent',
    title: () => localizedToolName('SendMessage'),
    mount: mountHtmlInput(renderSendMessage),
    mountOutput: mountHtmlOutput(renderMarkdownOutput),
  },
  {
    bindings: ['tool:ComputerUse'],
    presentation: 'expand',
    icon: Monitor,
    category: 'agent',
    title: () => localizedToolName('ComputerUse'),
    mount: mountHtmlInput(renderComputerUse),
  },
  {
    bindings: ['tool:TeamCreate'],
    presentation: 'expand',
    icon: Users,
    category: 'agent',
    title: () => localizedToolName('TeamCreate'),
    mount: mountHtmlInput(renderTeamTool),
  },
  {
    bindings: ['tool:TeamDelete'],
    presentation: 'expand',
    icon: Users,
    category: 'agent',
    title: () => localizedToolName('TeamDelete'),
    mount: mountHtmlInput(renderTeamTool),
  },
]

export default decls
