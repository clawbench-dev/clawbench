// skill family — Skill, SkillManage, save_memory, DeepThink, LSP, ImageGen.
//
// Moved verbatim out of utils/renderToolDetail.ts; the emitted HTML is pinned
// byte for byte by utils/__tests__/renderGolden.test.ts.

import type { RenderDecl } from '@/utils/renderModuleTypes.ts'
import type { ToolInput } from '@/utils/toolRenderKit.ts'
import { escapeHtml } from '@/utils/html.ts'
import { resolveFilePath, fileOpenButtonHtml } from '@/composables/useFilePathAnnotation.ts'
import { store } from '@/stores/app.ts'
import { renderMarkdown } from '@/composables/useMarkdownRenderer.ts'
import { ANNOTATION_SKIP_ATTR } from '@/utils/annotationScope.ts'
import {
  mountHtmlOutput,
  mountHtmlInput,
  str,
  subagentTitle,
  collectInputAnnotations,
  collectOutputAnnotations,
  renderCodeOutput,
  renderMarkdownOutput,
} from '@/utils/toolRenderKit.ts'
import { Brain, Camera, Save, Sparkles } from 'lucide-vue-next'
import { localizedToolName } from '@/utils/toolNames.ts'

/**
 * Render Skill tool input as a skill call view.
 * Shows skill name + optional arguments (full content).
 */
function renderSkillCall(input: ToolInput): string {
  const skill = str(input.skill) || str(input.command)
  const args = input.args || input.arguments || ''

  let html = '<div class="skill-call-view">'

  // Skill name
  html += '<div class="skill-call-header">'
  html += '<span class="skill-call-icon">✨</span>'
  html += `<span class="skill-call-name">${escapeHtml(skill)}</span>`
  html += '</div>'

  // Arguments (if present, full content)
  if (args) {
    const argStr = typeof args === 'string' ? args : JSON.stringify(args, null, 2)
    html += `<div class="skill-call-args">${escapeHtml(argStr)}</div>`
  }

  html += '</div>'
  return html
}

/**
 * Render SkillManage tool input as a skill management card.
 */
function renderSkillManage(input: ToolInput): string {
  const action = str(input.action) || str(input.operation)
  const skill = str(input.skill) || str(input.name)

  let html = '<div class="skill-manage-view">'
  html += '<span class="skill-manage-icon">⚡</span>'
  if (action) {
    html += `<span class="skill-manage-action">${escapeHtml(action)}</span>`
  }
  if (skill) {
    html += `<span class="skill-manage-name">${escapeHtml(skill)}</span>`
  }
  html += '</div>'
  return html
}

/**
 * Render save_memory tool input as a key-value card.
 */
function renderSaveMemory(input: ToolInput): string {
  const key = str(input.key) || str(input.name)
  const value = str(input.value) || str(input.content)

  let html = '<div class="save-memory-view">'
  html += '<span class="save-memory-icon">💾</span>'
  if (key) {
    html += `<span class="save-memory-key">${escapeHtml(key)}</span>`
  }
  if (value) {
    const truncated = value.length > 200 ? value.substring(0, 200) + '…' : value
    html += `<div class="save-memory-value">${escapeHtml(truncated)}</div>`
  }
  html += '</div>'
  return html
}

/**
 * Render DeepThink tool input with agent-call layout.
 * Shows subagent_type badge + description + markdown-rendered prompt.
 * Falls back to topic/query for backward compatibility with older messages.
 */
function renderDeepThink(input: ToolInput): string {
  const description = str(input.description) || str(input.topic)
  const prompt = str(input.prompt) || str(input.query)
  const subagentType = str(input.subagent_type) || str(input.mode)

  let html = '<div class="deep-think-view">'

  if (!description && !prompt) {
    html += '<div class="deep-think-thinking">🧠 Thinking...</div>'
  } else {
    html += '<div class="agent-call-header">'
    if (subagentType) {
      html += `<span class="agent-type-badge">${escapeHtml(subagentType)}</span>`
    }
    if (description) {
      html += `<span class="agent-call-desc">${escapeHtml(description)}</span>`
    }
    html += '</div>'

    if (prompt) {
      const { html: rendered, detectedPaths, detectedSHAs } = renderMarkdown(prompt, { sanitize: true, wrapTables: false })
      collectInputAnnotations(detectedPaths, detectedSHAs)
      html += `<div class="agent-call-prompt">${rendered}</div>`
    }
  }

  html += '</div>'
  return html
}

/**
 * Render DeepThink tool output — strips <task>/<task_result> XML wrappers
 * and renders the markdown content from the sub-agent.
 */
function renderDeepThinkOutput(output: string): string {
  const result = output
    .replace(/^<task_result[^>]*>\n?/, '')
    .replace(/\n?<\/task_result>$/, '')
    .replace(/^<task[^>]*>\n?/, '')
    .replace(/\n?<\/task>$/, '')
    .trim()
  const { html, detectedPaths, detectedSHAs } = renderMarkdown(result, { sanitize: true, wrapTables: false })
  collectOutputAnnotations(detectedPaths, detectedSHAs)
  return `<div class="agent-call-prompt">${html}</div>`
}

/**
 * Render ImageGen tool input as an image generation card.
 */
function renderImageGen(input: ToolInput): string {
  const prompt = str(input.prompt) || str(input.description)
  const size = str(input.size)

  let html = '<div class="image-gen-view">'
  html += '<span class="image-gen-icon">🎨</span>'
  if (prompt) {
    const truncated = prompt.length > 200 ? prompt.substring(0, 200) + '…' : prompt
    html += `<span class="image-gen-prompt">${escapeHtml(truncated)}</span>`
  }
  if (size) {
    html += `<span class="image-gen-size">${escapeHtml(size)}</span>`
  }
  html += '</div>'
  return html
}

/**
 * Render LSP tool input as a language service card.
 */
function renderLSP(input: ToolInput): string {
  const method = str(input.method)
  const filePath = str(input.file_path) || str(input.path)

  let html = '<div class="lsp-view">'
  html += '<span class="lsp-icon">🔮</span>'
  if (method) {
    html += `<span class="lsp-method">${escapeHtml(method)}</span>`
  }
  if (filePath) {
    const projectRoot = store.state.projectRoot || ''
    const homeDir = store.state.homeDir || ''
    const resolvedPath = resolveFilePath(filePath, projectRoot, homeDir)
    const displayPath = resolvedPath || filePath.replace(/^\.\//, '')
    html += `<span class="lsp-file-path" ${ANNOTATION_SKIP_ATTR}>${escapeHtml(displayPath)}</span>`
    if (resolvedPath) {
      html += fileOpenButtonHtml(resolvedPath)
    }
  }
  html += '</div>'
  return html
}

const decls: RenderDecl[] = [
  {
    bindings: ['tool:Skill'],
    presentation: 'expand',
    icon: Sparkles,
    category: 'skill',
    title: () => localizedToolName('Skill'),
    mount: mountHtmlInput(renderSkillCall),
    mountOutput: mountHtmlOutput(renderMarkdownOutput),
  },
  {
    bindings: ['tool:SkillManage'],
    presentation: 'expand',
    icon: Sparkles,
    category: 'skill',
    title: () => localizedToolName('SkillManage'),
    mount: mountHtmlInput(renderSkillManage),
    mountOutput: mountHtmlOutput(renderMarkdownOutput),
  },
  {
    bindings: ['tool:save_memory'],
    presentation: 'expand',
    icon: Save,
    category: 'skill',
    title: () => localizedToolName('save_memory'),
    mount: mountHtmlInput(renderSaveMemory),
  },
  {
    bindings: ['tool:DeepThink'],
    presentation: 'expand',
    icon: Brain,
    category: 'skill',
    // The backend put the sub-agent type in `display_name` for DeepThink too;
    // keep showing it now that the declared title outranks display_name.
    title: (input) => subagentTitle(input) || localizedToolName('DeepThink'),
    mount: mountHtmlInput(renderDeepThink),
    mountOutput: mountHtmlOutput(renderDeepThinkOutput),
  },
  {
    bindings: ['tool:LSP'],
    presentation: 'expand',
    icon: Sparkles,
    category: 'skill',
    title: () => localizedToolName('LSP'),
    mount: mountHtmlInput(renderLSP),
    mountOutput: mountHtmlOutput(renderCodeOutput),
  },
  {
    bindings: ['tool:ImageGen'],
    presentation: 'expand',
    icon: Camera,
    category: 'skill',
    title: () => localizedToolName('ImageGen'),
    mount: mountHtmlInput(renderImageGen),
  },
]

export default decls
