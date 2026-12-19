import { describe, expect, it } from 'vitest'
import {
  formatToolInput,
  formatToolOutput,
  shouldAutoExpandTool,
} from '@/utils/renderToolDetail.ts'
import {
  parseToolName,
  resolveToolDecl,
  bareToolNameOfBinding,
  isAutoExpandTool,
  renderDecls,
  defaultPresentation,
  presentationOf,
} from '@/utils/renderModule.ts'

/**
 * The render-module registry (`utils/renderModule.ts`) and the declarations in
 * `web/src/chatRenderers/*`.
 *
 * The HTML itself is pinned by `renderGolden.test.ts`; what is pinned HERE is
 * the lookup layer — which is where a tool name coming from an agent can do
 * damage: `TOOL_RENDERERS['constructor']` resolved to `Object` and was called as
 * a renderer before the tables became Maps.
 */

/** Every tool name a built-in declaration must cover (the 45 registrations the
 *  per-tool table used to hold, one per line). */
const BUILTIN_TOOL_NAMES = [
  'Edit', 'MultiEdit', 'NotebookEdit',
  'Bash', 'PowerShell', 'Git',
  'Read', 'Write', 'LS',
  'Grep', 'Glob',
  'WebSearch', 'WebFetch',
  'Agent', 'Task', 'wait', 'SendMessage', 'ComputerUse', 'TeamCreate', 'TeamDelete',
  'TaskCreate', 'TaskUpdate', 'TaskList', 'TaskGet', 'TaskStop', 'TaskOutput',
  'EnterPlanMode', 'ExitPlanMode', 'EnterWorktree', 'LeaveWorktree',
  'Skill', 'SkillManage', 'save_memory', 'DeepThink', 'LSP', 'ImageGen',
  'AskUserQuestion', 'PermissionApproval',
  'Monitor', 'TodoWrite', 'TodoRead', 'StructuredOutput', 'WeChatReply', 'WeComReply',
  'ViewImage',
]

describe('render declarations are discovered from the family directories', () => {
  it('every built-in tool resolves to a declaration that renders its input', () => {
    for (const name of BUILTIN_TOOL_NAMES) {
      const decl = resolveToolDecl(name)
      expect(decl, `${name} has no render declaration`).toBeDefined()
      expect(typeof decl?.renderInput, `${name} declaration renders no input`).toBe('function')
    }
  })

  it('covers exactly the built-in tools, with no duplicate binding', () => {
    const seen: string[] = []
    for (const decl of renderDecls()) {
      for (const binding of decl.bindings) seen.push(binding.toLowerCase())
    }
    expect(new Set(seen).size, 'a binding is declared twice').toBe(seen.length)
    expect(seen.sort()).toEqual(BUILTIN_TOOL_NAMES.map(n => `tool:${n.toLowerCase()}`).sort())
  })
})

describe('resolveToolDecl', () => {
  it('is case-insensitive, like the table it replaces', () => {
    expect(resolveToolDecl('edit')).toBe(resolveToolDecl('Edit'))
    expect(resolveToolDecl('EDIT')).toBe(resolveToolDecl('Edit'))
    expect(resolveToolDecl('SKILLMANAGE')).toBe(resolveToolDecl('SkillManage'))
  })

  it('returns undefined for an unknown tool', () => {
    expect(resolveToolDecl('NoSuchTool')).toBeUndefined()
    expect(resolveToolDecl('')).toBeUndefined()
  })

  it('never resolves an MCP-namespaced name to a built-in declaration', () => {
    // A server exposing a tool called `Bash` must not be drawn by the built-in
    // Bash renderer (design: 「解析与优先级」rule 1).
    expect(resolveToolDecl('mcp__acme__Bash')).toBeUndefined()
    expect(resolveToolDecl('Bash (acme MCP Server)')).toBeUndefined()
  })
})

describe('prototype names never reach a renderer', () => {
  const names = ['constructor', '__proto__', 'toString', 'hasOwnProperty', 'valueOf']

  it('falls back to the JSON view instead of calling a prototype member', () => {
    for (const name of names) {
      expect(resolveToolDecl(name), `${name} must not resolve`).toBeUndefined()
      const html = formatToolInput({ a: 1 }, name)
      expect(html, `${name} must render through the JSON fallback`).toContain('tool-json-body')
    }
  })

  it('does not throw for output either', () => {
    for (const name of names) {
      expect(formatToolOutput('ok', name)).toContain('tool-output')
    }
  })
})

describe('parseToolName', () => {
  it('splits the mcp__<server>__<tool> shape', () => {
    expect(parseToolName('mcp__acme__deploy')).toEqual({ server: 'acme', tool: 'deploy' })
    // The tool half may contain the separator itself.
    expect(parseToolName('mcp__acme__a__b')).toEqual({ server: 'acme', tool: 'a__b' })
  })

  it('splits the Qoder "<tool> (<server> MCP Server)" shape', () => {
    expect(parseToolName('deploy (acme MCP Server)')).toEqual({ server: 'acme', tool: 'deploy' })
    expect(parseToolName('deploy(acme MCP Server)')).toEqual({ server: 'acme', tool: 'deploy' })
  })

  it('returns null for a bare tool name', () => {
    expect(parseToolName('Bash')).toBeNull()
    expect(parseToolName('')).toBeNull()
  })

  it('does not guess the server of a malformed prefixed name', () => {
    expect(parseToolName('mcp__Bash')).toBeNull()
    expect(parseToolName('mcp____tool')).toBeNull()
  })
})

describe('bareToolNameOfBinding', () => {
  it('returns the tool name of a built-in binding', () => {
    expect(bareToolNameOfBinding('tool:Edit')).toBe('Edit')
    expect(bareToolNameOfBinding('tool:save_memory')).toBe('save_memory')
  })

  it('ignores server-scoped and card bindings', () => {
    expect(bareToolNameOfBinding('tool:acme/deploy')).toBeUndefined()
    expect(bareToolNameOfBinding('tool:acme/*')).toBeUndefined()
    expect(bareToolNameOfBinding('card:scheduled-task')).toBeUndefined()
    expect(bareToolNameOfBinding('tool:')).toBeUndefined()
  })
})

describe('auto-expand', () => {
  it('is declared by exactly the two inline cards', () => {
    expect(shouldAutoExpandTool('AskUserQuestion')).toBe(true)
    expect(shouldAutoExpandTool('PermissionApproval')).toBe(true)
    expect(isAutoExpandTool('askuserquestion')).toBe(true)
  })

  it('is false for ordinary tools and unknown names', () => {
    for (const name of ['Bash', 'Edit', 'Grep', 'NoSuchTool', 'constructor']) {
      expect(shouldAutoExpandTool(name), `${name} must not auto-expand`).toBe(false)
    }
  })
})

describe('presentationOf', () => {
  it('缺省值按绑定类型给：卡片 inline，工具 expand', () => {
    expect(defaultPresentation('card:todo')).toBe('inline')
    expect(defaultPresentation('tool:acme/deploy')).toBe('expand')
    expect(defaultPresentation('tool:Bash')).toBe('expand')
  })

  it('声明写了的按声明来（两个内联卡是 inline）', () => {
    expect(presentationOf('tool:AskUserQuestion')).toBe('inline')
    expect(presentationOf('tool:PermissionApproval')).toBe('inline')
    // Every other built-in tool leaves the presentation unset → its kind's default.
    expect(presentationOf('tool:Edit')).toBe('expand')
    expect(presentationOf('tool:Bash')).toBe('expand')
  })

  it('未声明与未知绑定退回绑定类型的缺省值', () => {
    expect(presentationOf('card:whatever')).toBe('inline')
    expect(presentationOf('tool:acme/deploy')).toBe('expand')
    expect(presentationOf('tool:acme/*')).toBe('expand')
    expect(presentationOf('')).toBe('expand')
  })
})
