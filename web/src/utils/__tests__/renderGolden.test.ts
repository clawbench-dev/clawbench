import { describe, expect, it, vi } from 'vitest'
import { readWebFile, writeWebFile } from '@/testUtils/readWebFile'
import i18n from '@/i18n'

// Same mock as renderToolDetail.test.ts: `useAppMode` is a composable whose
// value decides whether localhost URLs inside tool output are annotated, and a
// few cases below pin both sides of that gate.
// `vi.hoisted` is required: `vi.mock` is hoisted above ordinary const
// declarations, so a plain `ref(false)` would still be in the TDZ.
const mockIsAppMode = vi.hoisted(() => {
  // eslint-disable-next-line @typescript-eslint/no-require-imports
  const { ref } = require('vue')
  return ref(false)
})
vi.mock('@/composables/useAppMode.ts', () => ({
  useAppMode: () => ({ isAppMode: mockIsAppMode, isDesktopApp: { value: false } }),
}))

import { formatToolInput, formatToolOutput } from '@/utils/renderToolDetail.ts'
import { store } from '@/stores/app.ts'

/**
 * Byte-for-byte golden comparison of tool-detail rendering.
 *
 * Why this exists: the 40+ tool renderers were moved out of
 * `utils/renderToolDetail.ts` into `web/src/chatRenderers/<family>/index.ts`.
 * The interaction layer finds its targets with `querySelector` over `v-html`
 * markup, so a moved attribute or a changed space is a silent "the button does
 * nothing" bug — every behavioural test still passes. This fixture freezes the
 * exact HTML string of `formatToolInput` / `formatToolOutput` for every
 * built-in tool BEFORE the move and compares after it.
 *
 * Regenerate (only when a renderer's markup is intentionally changed):
 *   UPDATE_RENDER_GOLDEN=1 npx vitest run web/src/utils/__tests__/renderGolden.test.ts
 */

const FIXTURE_REL = 'src/utils/__tests__/renderGolden.fixture.json'

/** Fixed project/home roots so path resolution is deterministic. */
const PROJECT_ROOT = '/golden/project'
const HOME_DIR = '/golden/home'

/** Every tool name registered in utils/renderToolDetail.ts. */
const BUILTIN_TOOLS = [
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
] as const

interface GoldenCase {
  id: string
  kind: 'input' | 'output'
  tool: string | undefined
  /** input cases: the tool input; output cases: forwarded as ToolOutputCtx.input. */
  input?: unknown
  blockCtx?: { done?: boolean; status?: string; output?: string; askKey?: string }
  output?: string
  annotate?: boolean
  appMode?: boolean
}

const CASES: GoldenCase[] = []

function addInput(id: string, tool: string | undefined, input: unknown, blockCtx?: GoldenCase['blockCtx'], appMode?: boolean) {
  CASES.push({ id: `input/${id}`, kind: 'input', tool, input, blockCtx, appMode })
}

function addOutput(
  id: string,
  tool: string,
  output: string,
  extra: { input?: unknown; annotate?: boolean; appMode?: boolean } = {},
) {
  CASES.push({ id: `output/${id}`, kind: 'output', tool, output, ...extra })
}

// ── fileEdit ──
addInput('Edit:basic', 'Edit', {
  file_path: 'src/app.ts',
  old_string: 'const a = 1\nconst b = 2',
  new_string: 'const a = 3\nconst b = 2',
})
addInput('Edit:replace-all-empty-old', 'Edit', {
  file_path: 'lib/x.ts',
  old_string: '',
  new_string: 'x = 1',
  replace_all: true,
})
addInput('Edit:special-chars', 'Edit', {
  file_path: 'lib/<weird>&"path.ts',
  old_string: 'a < b && c > d',
  new_string: '   \n  indented "line"  \n',
})
addInput('Edit:empty', 'Edit', {})
addInput('MultiEdit:basic', 'MultiEdit', {
  file_path: '/golden/project/src/m.ts',
  old_string: 'old',
  new_string: 'new',
})
addInput('NotebookEdit:cell', 'NotebookEdit', {
  file_path: 'nb/analysis.ipynb',
  cell_index: 2,
  new_source: 'print("hi")\n1 + 1',
})
addInput('NotebookEdit:no-cell-no-source', 'NotebookEdit', { file_path: 'nb/empty.ipynb' })

// ── bash ──
addInput('Bash:full', 'Bash', {
  command: 'ls -la "$HOME" && echo <x>|cat',
  description: 'List <files> & dirs',
  workdir: '/golden/project/sub',
  timeout: 30000,
  run_in_background: true,
})
addInput('Bash:dir-path-alias', 'Bash', { command: 'pwd', dir_path: '~/work', is_background: true })
addInput('Bash:empty', 'Bash', {})
addInput('PowerShell:basic', 'PowerShell', { command: 'Get-ChildItem -Path .' })
addInput('Git:status', 'Git', { command: 'status', args: '--short' })
addInput('Git:object-args', 'Git', { subcommand: 'log', args: { n: 5 } })
addInput('Git:empty', 'Git', {})
addOutput('Bash:appmode-localhost', 'Bash',
  'total 8\ndrwxr-xr-x 2 root root 4096 Jan 1 00:00 .\nvisit http://localhost:3000/x?y=1&z=2 now',
  { appMode: true })
addOutput('Bash:plain', 'Bash', 'ok & <done>')
addOutput('Git:output', 'Git', ' M src/app.ts')
addOutput('PowerShell:output', 'PowerShell', 'Mode  LastWriteTime  Name')

// ── fileRead ──
addInput('Read:content-offset', 'Read', {
  file_path: 'src/app.ts',
  content: 'line one\n\tindented "two"\n',
  offset: 10,
  limit: 20,
})
addInput('Read:path-alias-output', 'Read', { path: 'docs/readme.md' }, { output: '# hello\n\nbody' })
addInput('Read:empty', 'Read', {})
addInput('Write:basic', 'Write', { file_path: 'out/new.txt', content: 'hello\nworld' })
addInput('Write:empty', 'Write', {})
addInput('LS:path', 'LS', { path: 'src' })
addInput('LS:dir-path-alias', 'LS', { dir_path: '/outside/dir' })
addInput('LS:empty', 'LS', {})
addOutput('Read:output', 'Read', 'file contents\nline2')
addOutput('Write:short-status', 'Write', 'ok')
addOutput('Edit:long-status', 'Edit', 'applied 3 changes to src/app.ts and reformatted the file')
addOutput('MultiEdit:short-status', 'MultiEdit', 'ok')
addOutput('NotebookEdit:short-status', 'NotebookEdit', 'cell updated')
addOutput('LS:output', 'LS', 'app.ts\nmain.ts')

// ── fileSearch ──
addInput('Grep:full', 'Grep', {
  pattern: 'TODO|FIXME',
  path: './src',
  output_mode: 'content',
  glob: '*.ts',
  '-i': true,
  '-C': '3',
})
addInput('Grep:alt-keys', 'Grep', {
  pattern: 'a<b>&c',
  '-A': '2',
  '-B': '1',
  include_pattern: '*.go',
  case_sensitive: false,
})
addInput('Grep:empty', 'Grep', {})
addInput('Glob:case-sensitive', 'Glob', { pattern: '**/*.go', path: 'internal', case_sensitive: true })
addInput('Glob:case-insensitive', 'Glob', { pattern: '*.ts', case_sensitive: false })
addInput('Glob:empty', 'Glob', {})
addOutput('Grep:output', 'Grep', 'src/app.ts:12: TODO: fix')
addOutput('Glob:output', 'Glob', 'internal/a.go\ninternal/b.go')

// ── web ──
addInput('WebSearch:full', 'WebSearch', {
  query: 'clawbench <test> & "docs"',
  topic: 'news',
  allowed_domains: ['a.com', 'b.com'],
  blocked_domains: ['c.com'],
})
addInput('WebSearch:empty', 'WebSearch', {})
addInput('WebFetch:full', 'WebFetch', {
  url: 'https://example.com/x?a=1&b=2',
  prompt: 'summarize',
  format: 'markdown',
  timeout: 15000,
})
addInput('WebFetch:localhost-url', 'WebFetch', { url: 'http://localhost:8123/health', prompt: 'check' })
addInput('WebFetch:not-a-url', 'WebFetch', { prompt: 'what is this?' })
addInput('WebFetch:empty', 'WebFetch', {})
addOutput('WebSearch:output', 'WebSearch', '1. result one\n2. result two')
addOutput('WebFetch:output', 'WebFetch', '# Title\n\nbody text')

// ── agent ──
addInput('Agent:basic', 'Agent', {
  subagent_type: 'Explore',
  description: 'Find things',
  prompt: '# Task\n\nSearch for `foo` in src/app.ts and report.',
})
addInput('Agent:activity-frame', 'Agent', {
  activityKind: 'completed',
  agentPath: 'sub/deepagent',
  agentThreadId: '11223344-5566-7788-99aa-bbccddeeff00',
})
addInput('Agent:activity-unknown-kind', 'Agent', { activityKind: 'weird', agentPath: '/', agentThreadId: '' })
addInput('Agent:mode-and-agent-keys', 'Agent', { mode: 'opencode2', description: '', prompt: '' })
addInput('Agent:empty', 'Agent', {})
addInput('Task:generic-acp', 'Task', { description: 'Sub task', prompt: 'do it' })
addInput('wait:pending-agents', 'wait', {
  senderThreadId: 'aabbccdd-eeff-0011-2233-445566778899',
  status: 'pending',
  agentsStates: { child1: { status: 'running' } },
})
addInput('wait:empty', 'wait', {})
addInput('SendMessage:truncated', 'SendMessage', {
  recipient: 'agent-2',
  content: 'hello '.repeat(60),
})
addInput('SendMessage:message-key', 'SendMessage', { message: 'short' })
addInput('ComputerUse:truncated', 'ComputerUse', { action: 'click', description: 'x'.repeat(250) })
addInput('ComputerUse:text-key', 'ComputerUse', { action: '', text: 'type this' })
addInput('TeamCreate:name', 'TeamCreate', { name: 'reviewers' })
addInput('TeamDelete:team-name', 'TeamDelete', { team_name: 'reviewers' })
addOutput('Agent:markdown', 'Agent', '## Done\n\nSee `src/app.md` for details.')
addOutput('SendMessage:markdown', 'SendMessage', '**sent** to agent-2')
addOutput('Task:smart-json', 'Task', '{ "a": 1, "b": [2, 3] }')
addOutput('wait:smart-text', 'wait', 'waiting')
addOutput('ComputerUse:smart-text', 'ComputerUse', 'clicked')
addOutput('TeamCreate:smart-text', 'TeamCreate', 'created')
addOutput('TeamDelete:smart-text', 'TeamDelete', 'deleted')

// ── task ──
addInput('TaskCreate:full', 'TaskCreate', {
  subject: 'Fix bug',
  description: 'd'.repeat(250),
  taskId: '42',
  status: 'pending',
})
addInput('TaskUpdate:snake-keys', 'TaskUpdate', {
  task_id: '7',
  name: 'n',
  cron: '0 * * * *',
  prompt: 'p',
  agent: 'a',
  agent_id: 'x',
  owner: 'me',
  activeForm: 'working',
})
addInput('TaskList:empty', 'TaskList', {})
addInput('TaskGet:future-field', 'TaskGet', { future_field: { nested: true } })
addInput('TaskStop:task-id', 'TaskStop', { taskId: '9' })
addInput('TaskOutput:task-id', 'TaskOutput', { taskId: '9' })
addOutput('TaskCreate:no-renderer', 'TaskCreate', '{"id":42,"status":"created"}')
addOutput('TaskUpdate:smart-text', 'TaskUpdate', 'updated')
addOutput('TaskList:smart-json', 'TaskList', '[]')
addOutput('TaskGet:smart-text', 'TaskGet', 'got')
addOutput('TaskStop:smart-text', 'TaskStop', 'stopped')
addOutput('TaskOutput:smart-text', 'TaskOutput', 'out')

// ── plan ──
addInput('EnterPlanMode:mode', 'EnterPlanMode', { mode: 'plan' })
addInput('ExitPlanMode:mode-id', 'ExitPlanMode', { mode_id: 'default' })
addInput('ExitPlanMode:empty', 'ExitPlanMode', {})
addInput('EnterWorktree:path', 'EnterWorktree', { path: '/golden/project/wt' })
addInput('LeaveWorktree:worktree-path', 'LeaveWorktree', { worktree_path: '~/wt2' })
addInput('LeaveWorktree:empty', 'LeaveWorktree', {})
addOutput('EnterPlanMode:smart-text', 'EnterPlanMode', 'switched')
addOutput('ExitPlanMode:smart-text', 'ExitPlanMode', 'exited')
addOutput('EnterWorktree:smart-text', 'EnterWorktree', 'in worktree')
addOutput('LeaveWorktree:smart-text', 'LeaveWorktree', 'left')

// ── skill ──
addInput('Skill:string-args', 'Skill', { skill: 'pdf', args: '--pages 1-3' })
addInput('Skill:object-args', 'Skill', { command: 'x', arguments: { a: 1 } })
addInput('Skill:empty', 'Skill', {})
addInput('SkillManage:action-skill', 'SkillManage', { action: 'install', skill: 'my-skill' })
addInput('SkillManage:operation-name', 'SkillManage', { operation: 'remove', name: 'other' })
addInput('save_memory:truncated', 'save_memory', { key: 'k', value: 'v'.repeat(210) })
addInput('save_memory:empty', 'save_memory', {})
addInput('DeepThink:full', 'DeepThink', {
  description: 'think hard',
  prompt: '**bold** text and `code`',
  subagent_type: 'deep',
})
addInput('DeepThink:empty', 'DeepThink', {})
addInput('ImageGen:full', 'ImageGen', { prompt: 'a cat', size: '1024x1024' })
addInput('ImageGen:truncated', 'ImageGen', { description: 'd'.repeat(210) })
addInput('LSP:method-path', 'LSP', { method: 'textDocument/definition', file_path: 'src/app.ts' })
addInput('LSP:path-alias', 'LSP', { method: '', path: 'src/other.ts' })
addInput('LSP:empty', 'LSP', {})
addOutput('Skill:markdown', 'Skill', '## skill\n\nloaded')
addOutput('SkillManage:markdown', 'SkillManage', 'installed')
addOutput('DeepThink:wrapped', 'DeepThink', '<task_result>\n**done**\n</task_result>')
addOutput('DeepThink:task-wrapper', 'DeepThink', '<task id="1">\nplain result\n</task>')
addOutput('LSP:output', 'LSP', 'src/app.ts:1:1')
addOutput('save_memory:smart-text', 'save_memory', 'saved')
addOutput('ImageGen:smart-text', 'ImageGen', 'generated')

// ── question ──
addInput('AskUserQuestion:single', 'AskUserQuestion', {
  questions: [{
    header: 'Mode',
    question: 'Which mode?',
    multiSelect: false,
    options: [{ label: 'Fast', description: 'quick' }, { label: 'Slow' }],
  }],
})
addInput('AskUserQuestion:multi-keys', 'AskUserQuestion', {
  questions: [{
    header: 'H <b>',
    question: 'Q & "quoted"?',
    multiSelect: true,
    key: 'field1',
    customKey: 'field1_other',
    options: [{ label: 'A', value: 'a' }, { label: 'B', value: 'b' }],
  }],
}, { askKey: 'session-1|call-2' })
addInput('AskUserQuestion:malformed-junk', 'AskUserQuestion', { questions: [{}] })
addInput('AskUserQuestion:malformed-fragment', 'AskUserQuestion', { junk: '<clawbench-ask-question>' })
addInput('AskUserQuestion:malformed-questions-str', 'AskUserQuestion', { questions: 'nope' })
addInput('AskUserQuestion:empty', 'AskUserQuestion', {})
addInput('AskUserQuestion:empty-array', 'AskUserQuestion', { questions: [] })
addInput('AskUserQuestion:answered-elicitation', 'AskUserQuestion', {
  elicitationId: 'e-1',
  questions: [{ key: 'field1', question: 'Pick', options: [{ label: 'A', value: 'a' }] }],
}, { done: true, status: 'success' })
addInput('AskUserQuestion:live-elicitation', 'AskUserQuestion', {
  elicitationId: 'e-2',
  questions: [{
    key: 'field1',
    customKey: 'field1_other',
    question: 'Pick',
    multiSelect: true,
    options: [{ label: 'A', value: 'a' }],
  }, { key: 'free', question: 'Anything else?' }],
}, { done: false })
addInput('AskUserQuestion:expired-elicitation', 'AskUserQuestion', {
  elicitationId: 'e-3',
  questions: [{ key: 'field1', question: 'Pick', options: [{ label: 'A', value: 'a' }] }],
}, { done: true, status: 'error' })
addOutput('AskUserQuestion:smart-text', 'AskUserQuestion', 'answered')

// ── permission ──
addInput('PermissionApproval:options', 'PermissionApproval', {
  toolName: 'Bash',
  toolInput: '{"command":"rm -rf /tmp/x"}',
  options: [
    { name: 'Allow once', kind: 'allow_once', optionId: 'o1' },
    { name: 'Always allow', kind: 'allow_always', optionId: 'o2' },
    { name: 'Deny', kind: 'reject_once', optionId: 'o3' },
  ],
  teamMember: { name: 'Alice', color: '#ff0000' },
})
addInput('PermissionApproval:responded-ok', 'PermissionApproval', {
  toolName: 'Write',
  toolInput: '{"file_path":"src/a.ts"}',
  options: [{ name: 'Allow', kind: 'allow_once', optionId: 'o1' }],
}, { done: true, status: 'success', output: 'approved' })
addInput('PermissionApproval:responded-denied', 'PermissionApproval', {
  toolName: 'Write',
  toolInput: '{"path":"src/a.ts"}',
}, { done: true, status: 'error', output: 'denied' })
addInput('PermissionApproval:auto-approved', 'PermissionApproval', {
  toolName: 'Read',
  toolInput: '{"file_path":"a.ts"}',
  autoApproved: true,
})
addInput('PermissionApproval:non-json-input', 'PermissionApproval', {
  toolName: 'Weird <tool>',
  toolInput: 'not json '.repeat(40),
})
addInput('PermissionApproval:team-member-no-color', 'PermissionApproval', {
  toolName: '',
  teamMember: { name: 'Bob' },
})
addInput('PermissionApproval:done-without-output', 'PermissionApproval', {
  toolName: 'Bash',
  options: [{ name: 'Allow', kind: 'allow_once', optionId: 'o1' }],
}, { done: true })
addInput('PermissionApproval:empty', 'PermissionApproval', {})
addOutput('PermissionApproval:smart-text', 'PermissionApproval', 'approved')

// ── misc ──
addInput('Monitor:full', 'Monitor', { command: 'tail -f app.log', target: 'app.log' })
addInput('Monitor:empty', 'Monitor', {})
addInput('TodoWrite:three-items', 'TodoWrite', {
  todos: [
    { content: 'one', status: 'completed' },
    { content: 'two', status: 'in_progress' },
    { content: 'three', status: 'pending' },
  ],
})
addInput('TodoWrite:empty', 'TodoWrite', {})
addInput('TodoRead:basic', 'TodoRead', {})
addInput('StructuredOutput:truncated', 'StructuredOutput', { prompt: 'p'.repeat(250) })
addInput('StructuredOutput:instruction', 'StructuredOutput', { instruction: 'fill <this>' })
addInput('WeChatReply:truncated', 'WeChatReply', { message: 'm'.repeat(320), recipient: 'user1' })
addInput('WeComReply:content-user', 'WeComReply', { content: 'hello', user: 'u2' })
addInput('WeChatReply:empty', 'WeChatReply', {})
addOutput('Monitor:output', 'Monitor', 'log line 1')
addOutput('TodoWrite:short-status', 'TodoWrite', 'ok')
addOutput('TodoRead:output', 'TodoRead', '[]')
addOutput('StructuredOutput:smart-json', 'StructuredOutput', '{ "result": "yes" }')
addOutput('WeChatReply:smart-text', 'WeChatReply', 'sent')
addOutput('WeComReply:smart-text', 'WeComReply', 'sent')

// ── image ──
addInput('ViewImage:image-path', 'ViewImage', { image_path: 'shots/a.png', query: 'what is this?' })
addInput('ViewImage:file-path-tilde', 'ViewImage', { file_path: '~/shot.svg', prompt: 'describe' })
addInput('ViewImage:path-key', 'ViewImage', { path: '/tmp/shot.jpg' })
addInput('ViewImage:empty', 'ViewImage', {})
addOutput('ViewImage:complete-data-url', 'ViewImage',
  '[{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA"}}]',
  { input: { image_path: 'shots/a.png' } })
addOutput('ViewImage:clipped-payload', 'ViewImage',
  '{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA',
  { input: { image_path: 'shots/a.png' } })
addOutput('ViewImage:no-input-svg', 'ViewImage',
  '[{"type":"image_url","image_url":{"url":"data:image/svg+xml;base64,AAAA"}}]',
  { input: {} })
addOutput('ViewImage:non-image-error', 'ViewImage', 'file not found: shots/a.png')
addOutput('ViewImage:empty-output', 'ViewImage', '   ')

// ── fallback paths (no renderer) ──
// NOTE: `constructor` / `__proto__` / `toString` are deliberately NOT frozen
// here. Plain-object lookup resolves them to prototype members, so today
// `formatToolInput` calls `Object`'s constructor (and throws); the registry
// lookup is being switched to `Map`, which makes them fall back to JSON like
// any other unknown name. That single, intended difference is pinned in
// utils/__tests__/renderModule.test.ts instead of the golden fixture.
addInput('Fallback:unknown-tool', 'UnknownTool', { a: 1, nested: { b: 'x' } })
addInput('Fallback:no-tool-name', undefined, { a: 1 })
addInput('Fallback:empty-object', 'UnknownTool', {})
addInput('Fallback:null-input', 'Edit', null)
addInput('Fallback:string-input', 'Edit', 'not an object')
addInput('Fallback:array-input', 'Edit', [1, 2, 3])
addOutput('Fallback:unknown-tool-json', 'UnknownTool', '{ "a": 1 }')
addOutput('Fallback:unknown-tool-plain', 'UnknownTool', 'plain text output')
addOutput('Fallback:unknown-tool-unparseable-json', 'UnknownTool', '{not json')
addOutput('Fallback:empty-output', 'UnknownTool', '')
addOutput('Fallback:annotate-off', 'UnknownTool', 'visit /golden/project/src/app.ts', { annotate: false })
addOutput('Fallback:annotate-on', 'UnknownTool', 'visit /golden/project/src/app.ts')

function renderCase(c: GoldenCase): string {
  mockIsAppMode.value = !!c.appMode
  if (c.kind === 'input') {
    return formatToolInput(c.input, c.tool, c.blockCtx)
  }
  return formatToolOutput(c.output ?? '', c.tool, {
    annotate: c.annotate ?? true,
    input: c.input as Record<string, unknown> | undefined,
  })
}

function renderFixture(): Record<string, string> {
  const out: Record<string, string> = {}
  for (const c of CASES) out[c.id] = renderCase(c)
  return out
}

describe('renderToolDetail golden HTML', () => {
  it('has a unique id per case', () => {
    const ids = CASES.map(c => c.id)
    expect(new Set(ids).size).toBe(ids.length)
  })

  it('covers every built-in tool, for both input and output', () => {
    const inputs = new Set(CASES.filter(c => c.kind === 'input').map(c => c.tool))
    const outputs = new Set(CASES.filter(c => c.kind === 'output').map(c => c.tool))
    for (const tool of BUILTIN_TOOLS) {
      expect(inputs.has(tool), `${tool} has no golden input case`).toBe(true)
      expect(outputs.has(tool), `${tool} has no golden output case`).toBe(true)
    }
  })

  it('matches the frozen fixture byte for byte', () => {
    // Pin everything the renderers read from the environment: the project/home
    // roots (path resolution) and the locale (every label goes through gt()).
    store.state.projectRoot = PROJECT_ROOT
    store.state.homeDir = HOME_DIR
    i18n.global.locale.value = 'en'

    const actual = renderFixture()
    if (process.env.UPDATE_RENDER_GOLDEN) {
      writeWebFile(FIXTURE_REL, JSON.stringify(actual, null, 2) + '\n')
      return
    }
    const expected = JSON.parse(readWebFile(FIXTURE_REL)) as Record<string, string>
    expect(Object.keys(actual).sort(), 'golden case list changed').toEqual(Object.keys(expected).sort())
    for (const id of Object.keys(actual)) {
      expect(actual[id], `golden mismatch for ${id}`).toBe(expected[id])
    }
  })
})
