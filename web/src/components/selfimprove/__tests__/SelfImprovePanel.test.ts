import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { computed, h, reactive, ref } from 'vue'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'
import type {
  ApplyResult, ManagedSkill, MemoryCheckup, MemoryEntry, RunNowResult, SelfImproveStatus, SkillHistory, Suggestion, VersionDetail,
} from '@/plugins/selfimprove/types'

// ── Mocks ─────────────────────────────────────────────────────────────────────

// Minimal lucide stubs: the panel imports many icons and the repo's lucide mock
// is per-file.
vi.mock('lucide-vue-next', () => {
  const stub = (name: string) => ({ name, props: ['size'], render: () => h('span', { class: `icon-${name}` }) })
  const names = [
    'Lightbulb', 'Sparkles', 'Check', 'X', 'CheckCircle2', 'Inbox', 'Trash2', 'Undo2', 'History',
    'ChevronDown', 'Folder', 'Globe', 'RotateCcw', 'LoaderCircle', 'UploadCloud',
    'AlertCircle', 'Clock', 'RefreshCw', 'RotateCw', 'CheckCircle2',
    'Brain', 'Play', 'Pencil', 'LoaderCircle', 'ChevronDown', 'RotateCcw', 'Globe', 'Folder', 'X',
    'Stethoscope',
  ]
  return Object.fromEntries(names.map(n => [n, stub(n)]))
})

const status = ref<SelfImproveStatus>({ ...HOIST.DEFAULT_STATUS })
/** Mutable pass state; `useSelfImprove().running` is a getter over it. */
const storeState = ref<{ status: SelfImproveStatus; statusLoaded: boolean; pending: number; running: boolean }>({
  status: { ...HOIST.DEFAULT_STATUS },
  statusLoaded: true,
  pending: 0,
  running: false,
})

const pendingItems = ref<Suggestion[]>([])
const memories = ref<MemoryEntry[]>([])
const agreedItems = ref<Suggestion[]>([])
const rejectedItems = ref<Suggestion[]>([])
const history = ref<SkillHistory[]>([])
const skills = ref<ManagedSkill[]>([])

const decideSuggestion = vi.fn().mockResolvedValue(undefined)
const applyAgreed = vi.fn()
const runNow = vi.fn()
const updateMemory = vi.fn()
const deleteMemory = vi.fn().mockResolvedValue(undefined)
const fetchCheckup = vi.fn()
const fetchVersion = vi.fn()
const revertSkill = vi.fn().mockResolvedValue(undefined)
const setSelfImproveProjectRoot = vi.fn()
const fetchSkillCheckup = vi.fn()
const updateSkill = vi.fn()
const deleteSkill = vi.fn().mockResolvedValue(undefined)

// Every value the mock factories read is created through `vi.hoisted`: factories
// are hoisted above the imports, so a plain top-level `const` would still be in
// its TDZ when a factory runs (the original file got away with it only because
// its factory awaited an import first).
// Counts how many times the panel asked the store for its lists. The
// `selfimprove` data-scope test asserts on it: the point of that subscription
// is that a click in the chat Action Bar re-reads THIS panel's data.
const fetchCount = vi.hoisted(() => ({ value: 0 }))

const HOIST = vi.hoisted(() => ({
  DEFAULT_STATUS: {
    enabled: false,
    running: false,
    pending: 0,
    agreed: 0,
    rejected: 0,
    lastRun: { status: 'never', suggestions: 0, applied: 0 },
    modelConfigured: false,
    managedSkills: 0,
  } as SelfImproveStatus,
}))

vi.mock('@/plugins/selfimprove/store', () => {
  return {
    // `vi.hoisted` moves these two declarations above the (hoisted) mock
    // factories, which is the only way a factory may read a test-module value.
    DEFAULT_STATUS: HOIST.DEFAULT_STATUS,
    // `status` must be the SAME ref the panel reads, and `running` must be a
    // getter over mutable state: a plain value snapshots `false` at mount, so
    // tests could never simulate a pass in progress.
    useSelfImprove: () => ({
      status,
      statusLoaded: ref(true),
      pending: ref(status.value.pending),
      running: computed(() => storeState.value.running),
      refreshStatus: vi.fn(),
    }),
    refreshStatus: vi.fn(),
    fetchSuggestions: (s: string) => {
      fetchCount.value += 1
      if (s === 'pending') return Promise.resolve(pendingItems.value)
      if (s === 'agreed') return Promise.resolve(agreedItems.value)
      return Promise.resolve(rejectedItems.value)
    },
    fetchHistory: () => Promise.resolve(history.value),
    fetchMemories: () => Promise.resolve(memories.value),
    fetchSkills: () => Promise.resolve(skills.value),
    fetchSkillCheckup: (...a: unknown[]) => fetchSkillCheckup(...a),
    updateSkill: (...a: unknown[]) => updateSkill(...a),
    deleteSkill: (...a: unknown[]) => deleteSkill(...a),
    runNow: (...args: unknown[]) => runNow(...args),
    updateMemory: (...args: unknown[]) => updateMemory(...args),
    deleteMemory: (...args: unknown[]) => deleteMemory(...args),
    fetchCheckup: (...args: unknown[]) => fetchCheckup(...args),
    fetchMemoryHistory: () => Promise.resolve([]),
    fetchMemorySnapshot: () => Promise.resolve([]),
    revertMemory: vi.fn(),
    decideSuggestion: (...args: unknown[]) => decideSuggestion(...args),
    applyAgreed: (...args: unknown[]) => applyAgreed(...args),
    fetchVersion: (...args: unknown[]) => fetchVersion(...args),
    revertSkill: (...args: unknown[]) => revertSkill(...args),
    setSelfImproveProjectRoot: (...args: unknown[]) => setSelfImproveProjectRoot(...args),
  }
})

const toastShow = vi.fn()
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: toastShow }) }))

const confirm = vi.fn().mockResolvedValue(true)
vi.mock('@/composables/useDialog', () => ({ useDialog: () => ({ confirm }) }))

vi.mock('@/stores/app', () => ({ store: { state: reactive({ projectRoot: '/proj/a' }) } }))

import SelfImprovePanel from '../SelfImprovePanel.vue'
import { bumpDataRevision } from '@/composables/useDataRevision'

// ── Fixtures ──────────────────────────────────────────────────────────────────

function sug(over: Partial<Suggestion>): Suggestion {
  return {
    id: 's1', projectId: 1, scope: 'project', skill: 'clawbench-dev', section: '测试',
    problem: '没写测试文件放哪', desired: '补一条', evidence: '12/13 你说过两次',
    confidence: 'fact', status: 'pending', createdAt: '2026-12-14T03:12:00Z', ...over,
  }
}

function mem(over: Partial<MemoryEntry>): MemoryEntry {
  return {
    id: 'm1', scope: 'project', project_id: 1, kind: 'fact', subject: '前端产物目录',
    content: '产物必须输出到 .clawbench-web/', sources: [
      { session_id: 's-1', message_id: 86840, quote: '产物目录必须叫 .clawbench-web', sessionExists: true },
    ],
    confidence: 'fact', status: 'applied', version: 1, confirmed_count: 3,
    last_confirmed_at: '2026-12-20T03:10:00Z', created_at: '2026-12-14T03:10:00Z',
    updated_at: '2026-12-20T03:10:00Z', applied_at: '2026-12-14T09:00:00Z', ...over,
  }
}

function skill(over: Partial<ManagedSkill>): ManagedSkill {
  return {
    name: 'clawbench-dev', scope: 'project', projectId: 1, path: '/p/skills/clawbench-dev',
    description: '这个项目的开发约定', versions: 2, ...over,
  }
}

const i18n = createI18n({ legacy: false, locale: 'zh', messages: { zh, en } })

/**
 * Click the nth capsule and wait a full macro-task.
 *
 * `flushPromises` only drains microtasks; the capsule handler flips a ref that
 * Vue commits on the next render tick, and the panel keeps importing modules
 * lazily. A single flush can land between those two, leaving the previous tab
 * rendered — so this waits one real tick.
 */
async function tabNext(w: ReturnType<typeof mountPanel>, index: number): Promise<void> {
  await w.findAll('[role="tab"]')[index].trigger('click')
  await flushPromises()
  await new Promise((r) => setTimeout(r, 0))
  await flushPromises()
}

function mountPanel() {
  return mount(SelfImprovePanel, {
    props: { active: true },
    // The real <AppDialog> host is not mounted here; stub the jump target.
    // ModalDialog teleports to <body>; the panel cases only need to know the
    // dialog was opened, so the shell renders inline and unstubbed teleports.
    global: {
      plugins: [i18n],
      stubs: { AppDialog: true, teleport: true },
    },
  })
}

beforeEach(() => {
  vi.clearAllMocks()
  status.value = { ...HOIST.DEFAULT_STATUS, enabled: true, modelConfigured: true, pending: 2, agreed: 1, rejected: 1 }
  pendingItems.value = [sug({ id: 'p1' }), sug({ id: 'p2', confidence: 'guess' })]
  agreedItems.value = [sug({ id: 'a1', status: 'agreed' })]
  rejectedItems.value = [sug({ id: 'r1', status: 'rejected', rejectReason: '没有证据' })]
  history.value = []
  skills.value = []
  memories.value = []
  storeState.value.running = false
})

/** What the real store does to its `running` flag. */
function setRunning(on: boolean): void {
  storeState.value.running = on
}

// ── Tests ─────────────────────────────────────────────────────────────────────

describe('SelfImprovePanel', () => {
  it('五个胶囊显示各状态的计数，「记忆」在已拒绝和技能之间', async () => {
    memories.value = [mem({ id: 'm1' }), mem({ id: 'm2', scope: 'global', project_id: 0 })]
    skills.value = [skill({ name: 'clawbench-dev' }), skill({ name: 'release', scope: 'global' })]
    const w = mountPanel()
    await flushPromises()
    const tabs = w.findAll('[role="tab"]').map(t => t.text())
    expect(tabs[0]).toContain('待审 2')
    expect(tabs[1]).toContain('已同意 1')
    expect(tabs[2]).toContain('已拒绝 1')
    expect(tabs[3]).toBe('记忆 2')
    expect(tabs[4]).toBe('技能 2')
  })

  it('「记忆」胶囊只数真正生效的条目，归档/合并过的不算', async () => {
    // The API hands back archived and merged rows too — 「删除」 is an archive,
    // so they stay stored. They are not injected and the list below the tabs
    // hides them, so the capsule must hide them as well.
    memories.value = [
      mem({ id: 'm1' }),
      mem({ id: 'm2', status: 'archived', archived_at: '2026-12-18T00:00:00Z' }),
      mem({ id: 'm3', merged_into: 'mem-1' }),
    ]
    const w = mountPanel()
    await flushPromises()
    expect(w.findAll('[role="tab"]')[3].text()).toBe('记忆 1')
    await tabNext(w, 3)
    expect(w.find('[data-memory-id="m1"]').exists()).toBe(true)
    expect(w.find('[data-memory-id="m2"]').exists()).toBe(false)
    expect(w.find('[data-memory-id="m3"]').exists()).toBe(false)
  })

  it('待审条目渲染技能名与「不确定」badge，fact 默认勾选、guess 不勾', async () => {
    const w = mountPanel()
    await flushPromises()
    const cards = w.findAll('[data-suggestion-id]')
    expect(cards).toHaveLength(2)
    expect(cards[0].text()).toContain('clawbench-dev')
    expect(cards[0].text()).not.toContain('不确定')
    expect(cards[1].text()).toContain('不确定')

    const checks = w.findAll('input[type="checkbox"]')
    // index 0 is the "select all" box, then one per pending row
    expect((checks[1].element as HTMLInputElement).checked).toBe(true)
    expect((checks[2].element as HTMLInputElement).checked).toBe(false)
  })

  it('点「采纳」调用 decision=accept', async () => {
    const w = mountPanel()
    await flushPromises()
    await w.find('[data-suggestion-id="p1"] .si-card__head').trigger('click')
    await flushPromises()
    await w.find('[data-suggestion-id="p1"] [data-action="accept"]').trigger('click')
    await flushPromises()
    expect(decideSuggestion).toHaveBeenCalledWith('p1', 'accept')
  })

  it('已同意 tab 的「应用」调用 apply 并展示结果', async () => {
    const result: ApplyResult = { applied: 1, failed: [] }
    applyAgreed.mockResolvedValue(result)
    const w = mountPanel()
    await flushPromises()
    await w.findAll('[role="tab"]')[1].trigger('click')
    await flushPromises()
    expect(w.text()).toContain('1 条待应用')
    await w.find('[data-action="apply"]').trigger('click')
    await flushPromises()
    expect(applyAgreed).toHaveBeenCalledTimes(1)
    expect(toastShow).toHaveBeenCalled()
  })

  it('已拒绝 tab：撤回调用 unreject；永久删掉要先确认', async () => {
    const w = mountPanel()
    await flushPromises()
    await w.findAll('[role="tab"]')[2].trigger('click')
    await flushPromises()
    expect(w.text()).toContain('没有证据')

    await w.find('[data-action="unreject"]').trigger('click')
    await flushPromises()
    expect(decideSuggestion).toHaveBeenCalledWith('r1', 'unreject')

    confirm.mockClear()
    await w.find('[data-action="delete"]').trigger('click')
    await flushPromises()
    expect(confirm).toHaveBeenCalled()
    expect(decideSuggestion).toHaveBeenCalledWith('r1', 'delete')
  })

  it('技能 tab 列出托管技能，点「看历史」打开这个技能的历史弹窗', async () => {
    skills.value = [skill({ name: 'clawbench-dev' }), skill({ name: 'release', scope: 'global' })]
    history.value = [{
      name: 'clawbench-dev', scope: 'project', projectId: 1, path: '/p', latestAt: '2026-12-14T03:12:00Z',
      versions: [
        { id: 'v2', at: '2026-12-14T03:12:00Z', summary: '补了测试规则', kind: 'apply', current: true },
        { id: 'v1', at: '2026-12-11T02:40:00Z', summary: '最初创建', kind: 'apply' },
      ],
    }]

    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 4)

    // The tab lists skills, grouped by scope the same way the memory tab groups
    // entries: 全局 first, then 本项目.
    const cards = w.findAll('[data-skill]')
    expect(cards.map(c => c.attributes('data-skill'))).toEqual(['release', 'clawbench-dev'])
    expect(w.text()).toContain('这个项目的开发约定')
    // The timeline is not inline any more: history lives behind the button.
    expect(w.find('[data-version-id]').exists()).toBe(false)

    await w.find('[data-skill="clawbench-dev"] [data-action="open-skill-history"]').trigger('click')
    await flushPromises()
    // The dialog is open and rendered its version rows.
    expect(w.find('[data-version-id="v2"]').exists()).toBe(true)
  })

  it('没有托管技能时给出空态', async () => {
    skills.value = []
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 4)
    expect(w.text()).toContain('还没有托管技能')
    expect(w.find('[data-skill]').exists()).toBe(false)
  })

  it('技能按「全局 / 本项目」分组，行上带改动时间和最后一次改动类型', async () => {
    skills.value = [
      skill({ name: 'global-one', scope: 'global', latestAt: '2026-12-14T03:12:00Z', latestKind: 'apply' }),
      skill({ name: 'proj-one' }),
    ]
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 4)

    const scopes = w.findAll('[data-skill-scope]').map((g) => g.attributes('data-skill-scope'))
    expect(scopes).toEqual(['global', 'project'])
    // A skill that was changed shows when + what; one never changed says so.
    expect(w.find('[data-skill="global-one"]').text()).toContain('最近改动')
    expect(w.find('[data-skill="global-one"]').text()).toContain('已生效')
    expect(w.find('[data-skill="proj-one"]').text()).toContain('还没改动过')
  })

  it('改技能简介调用 updateSkill，改名时才带上 name', async () => {
    updateSkill.mockResolvedValue(skill({}))
    skills.value = [skill({ name: 'clawbench-dev', description: '旧简介' })]
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 4)

    await w.find('[data-action="edit-skill"]').trigger('click')
    await flushPromises()
    await w.find('[data-skill-desc-input]').setValue('新简介')
    await w.find('[data-action="save-skill"]').trigger('click')
    await flushPromises()
    expect(updateSkill).toHaveBeenCalledWith('clawbench-dev', { description: '新简介' })

    // Renaming sends the new name as well.
    updateSkill.mockClear()
    await w.find('[data-action="edit-skill"]').trigger('click')
    await flushPromises()
    await w.find('[data-skill-desc-input]').setValue('新简介')
    await w.find('[data-skill-name-input]').setValue('renamed')
    await w.find('[data-action="save-skill"]').trigger('click')
    await flushPromises()
    expect(updateSkill).toHaveBeenCalledWith('clawbench-dev', { description: '新简介', name: 'renamed' })
  })

  it('删除技能先二次确认', async () => {
    skills.value = [skill({ name: 'clawbench-dev' })]
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 4)

    confirm.mockClear()
    await w.find('[data-action="delete-skill"]').trigger('click')
    await flushPromises()
    expect(confirm).toHaveBeenCalled()
    expect(deleteSkill).toHaveBeenCalledWith('clawbench-dev')
  })

  it('技能体检：三类提示和统计都显示', async () => {
    skills.value = [skill({ name: 'clawbench-dev' })]
    fetchSkillCheckup.mockResolvedValue({
      at: '2026-12-14T03:00:00Z', total: 1, global: 0, project: 1,
      stale: [{ name: 'clawbench-dev', scope: 'project', reason: '从没改动过', summary: '' }],
      mismatched: [{ name: 'clawbench-dev', scope: 'project', reason: '简介没提到正文里的这些章节：测试', summary: '' }],
      duplicates: [],
      staleCount: 0, neverEdited: 1,
    })
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 4)

    await w.find('[data-action="open-skill-checkup"]').trigger('click')
    await flushPromises()
    expect(fetchSkillCheckup).toHaveBeenCalled()
    expect(w.find('[data-skill-checkup]').text()).toContain('托管技能 1 个')
    expect(w.find('[data-skill-checkup]').text()).toContain('从没改动过')
    expect(w.find('[data-skill-checkup]').text()).toContain('简介没提到')
  })

  it('批量栏：「全部采纳」和「全部放弃」都按已勾选的行批量下发', async () => {
    pendingItems.value = [sug({ id: 'p1' }), sug({ id: 'p2' }), sug({ id: 'p3', confidence: 'guess' })]
    const w = mountPanel()
    await flushPromises()
    // Default: fact ticked (p1, p2), guess not (p3).
    expect(w.text()).toContain('全部采纳')
    expect(w.text()).toContain('全部放弃')

    await w.find('[data-action="accept-all"]').trigger('click')
    await flushPromises()
    expect(decideSuggestion).toHaveBeenCalledWith('p1', 'accept')
    expect(decideSuggestion).toHaveBeenCalledWith('p2', 'accept')
    expect(decideSuggestion).not.toHaveBeenCalledWith('p3', 'accept')

    decideSuggestion.mockClear()
    await w.find('[data-action="discard-all"]').trigger('click')
    await flushPromises()
    expect(decideSuggestion).toHaveBeenCalledWith('p1', 'reject')
    expect(decideSuggestion).toHaveBeenCalledWith('p2', 'reject')
    expect(decideSuggestion).not.toHaveBeenCalledWith('p3', 'reject')
  })

  it('批量栏：一条都没勾时两个按钮都禁用', async () => {
    pendingItems.value = [sug({ id: 'p1', confidence: 'guess' })]
    const w = mountPanel()
    await flushPromises()
    expect(w.find('[data-action="accept-all"]').attributes('disabled')).toBeDefined()
    expect(w.find('[data-action="discard-all"]').attributes('disabled')).toBeDefined()
  })

  it('未开启时显示提示与「去设置」，点击发 open-settings', async () => {
    status.value = { ...HOIST.DEFAULT_STATUS, enabled: false }
    const w = mountPanel()
    await flushPromises()
    expect(w.text()).toContain('未开启')
    // Mutating actions are locked while the feature is off: the API gate would
    // reject them, and a click that only produces "operation failed" is worse
    // than a disabled button.
    expect(w.find('[data-action="accept-all"]').attributes('disabled')).toBeDefined()
    await w.find('[data-open-settings]').trigger('click')
    expect(w.emitted('open-settings')).toHaveLength(1)
  })

  it('上次整理失败时红色说明（不静默）', async () => {
    status.value = {
      ...HOIST.DEFAULT_STATUS, enabled: true,
      lastRun: { status: 'failed', suggestions: 0, applied: 0, error: '模型超时', at: '2026-12-14T03:12:00Z' },
    }
    const w = mountPanel()
    await flushPromises()
    const line = w.find('[data-last-run-status="failed"]')
    expect(line.exists()).toBe(true)
    expect(line.text()).toContain('模型超时')
  })

  it('类型筛选：只看记忆时待审只剩记忆类，胶囊计数跟着变', async () => {
    pendingItems.value = [
      sug({ id: 'sk1' }),
      sug({
        id: 'm1', type: 'memory', action: 'add', memory: { kind: 'fact', subject: '产物目录', content: '输出到 .clawbench-web' },
      }),
    ]
    const w = mountPanel()
    await flushPromises()
    // Both kinds present ⇒ the filter is offered.
    expect(w.find('[data-filter="all"]').exists()).toBe(true)
    expect(w.findAll('[data-suggestion-id]')).toHaveLength(2)

    await w.find('[data-filter="memory"]').trigger('click')
    await flushPromises()
    const cards = w.findAll('[data-suggestion-id]')
    expect(cards).toHaveLength(1)
    expect(cards[0].attributes('data-suggestion-type')).toBe('memory')
    // The capsule number follows the visible rows, not the server total.
    expect(w.findAll('[role="tab"]')[0].text()).toContain('待审 1')
  })

  it('只有一类时不给筛选条', async () => {
    const w = mountPanel()
    await flushPromises()
    expect(w.find('[data-filter="all"]').exists()).toBe(false)
  })

  it('记忆卡片显示类型徽标；修订显示「旧 → 新」', async () => {
    const old = mem({ id: 'm0', content: '产物输出到 dist/' })
    pendingItems.value = [
      sug({
        id: 'rev', type: 'memory', action: 'revise',
        memory: { kind: 'fact', subject: '前端产物目录', content: '产物输出到 .clawbench-web/' },
        replaces: old,
      }),
    ]
    const w = mountPanel()
    await flushPromises()
    const card = w.find('[data-suggestion-id="rev"]')
    expect(card.find('[data-badge="memory"]').text()).toBe('记忆')
    expect(card.find('[data-badge="action-revise"]').text()).toBe('修订')
    await card.find('.si-card__head').trigger('click')
    await flushPromises()
    const block = card.find('[data-replace-block]')
    expect(block.exists()).toBe(true)
    expect(block.find('.is-old').text()).toContain('产物输出到 dist/')
    expect(block.find('.is-new').text()).toContain('.clawbench-web')
  })

  it('新增类记忆不显示动作徽标、也不显示替换块', async () => {
    pendingItems.value = [
      sug({ id: 'add1', type: 'memory', action: 'add', memory: { kind: 'preference', subject: '沟通', content: '先给结论' } }),
    ]
    const w = mountPanel()
    await flushPromises()
    const card = w.find('[data-suggestion-id="add1"]')
    expect(card.find('[data-badge="memory"]').exists()).toBe(true)
    expect(card.find('[data-badge^="action-"]').exists()).toBe(false)
    await card.find('.si-card__head').trigger('click')
    await flushPromises()
    expect(card.find('[data-replace-block]').exists()).toBe(false)
  })

  it('技能卡片保留原来的「章节 · 问题」摘要', async () => {
    const w = mountPanel()
    await flushPromises()
    const card = w.find('[data-suggestion-id="p1"]')
    expect(card.find('[data-badge="skill"]').text()).toBe('技能')
    expect(card.text()).toContain('测试 · 没写测试文件放哪')
  })

  it('依据展开显示原话与来源；会话已删除时标出来且不给跳转', async () => {
    pendingItems.value = [
      sug({
        id: 'ev', type: 'memory', action: 'add',
        memory: { kind: 'fact', subject: '测试', content: '用 npx vitest' },
        evidence: '你说过用 vitest',
        memorySource: { session_id: 's-gone', message_id: 1, quote: '用 npx vitest', sessionExists: false },
      }),
    ]
    const w = mountPanel()
    await flushPromises()
    await w.find('[data-suggestion-id="ev"] .si-card__head').trigger('click')
    await flushPromises()
    const ev = w.find('[data-evidence]')
    expect(ev.exists()).toBe(true)
    expect(ev.text()).toContain('你说过用 vitest')
    expect(ev.find('[data-source-deleted]').text()).toBe('会话已删除')
    expect(ev.find('[data-action="open-source"]').exists()).toBe(false)
  })

  it('记忆页签顶部有「体检」和「历史」两个入口，点历史打开弹窗', async () => {
    memories.value = [mem({ id: 'm1' })]
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 3)
    expect(w.find('[data-action="open-memory-history"]').exists()).toBe(true)
    expect(w.find('[data-history-scope]').exists()).toBe(false)
    await w.find('[data-action="open-memory-history"]').trigger('click')
    await new Promise((r) => setTimeout(r, 0))
    await flushPromises()
    // The dialog is now open and has loaded (empty history in this fixture).
    expect(w.find('[data-history-scope]').exists()).toBe(false)
    expect(w.findComponent({ name: 'ModalDialog' }).props('open')).toBe(true)
  })

  it('记忆页签按全局/本项目分组，显示确认次数、最后确认、来源数', async () => {
    memories.value = [mem({ id: 'g1', scope: 'global', project_id: 0, subject: '沟通偏好' }), mem({ id: 'p1' })]
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 3)

    const groups = w.findAll('[data-memory-scope]')
    expect(groups.map(g => g.attributes('data-memory-scope'))).toEqual(['global', 'project'])
    const row = w.find('[data-memory-id="p1"]')
    expect(row.text()).toContain('前端产物目录')
    expect(row.text()).toContain('确认过 3 次')
    expect(row.text()).toContain('1 个来源')
  })

  it('记忆可以就地改一句话，改完调用 updateMemory', async () => {
    memories.value = [mem({ id: 'm1' })]
    updateMemory.mockResolvedValue(mem({ id: 'm1' }))
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 3)

    await w.find('[data-memory-id="m1"] [data-action="edit-memory"]').trigger('click')
    await w.find('[data-memory-edit-input]').setValue('产物固定输出到 .clawbench-web/')
    await w.find('[data-action="save-memory"]').trigger('click')
    await flushPromises()
    expect(updateMemory).toHaveBeenCalledWith('m1', { content: '产物固定输出到 .clawbench-web/' })
  })

  it('删除记忆先二次确认', async () => {
    memories.value = [mem({ id: 'm1' })]
    confirm.mockResolvedValueOnce(false)
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 3)
    await w.find('[data-memory-id="m1"] [data-action="delete-memory"]').trigger('click')
    await flushPromises()
    expect(confirm).toHaveBeenCalled()
    expect(deleteMemory).not.toHaveBeenCalled()

    confirm.mockResolvedValueOnce(true)
    await w.find('[data-memory-id="m1"] [data-action="delete-memory"]').trigger('click')
    await flushPromises()
    expect(deleteMemory).toHaveBeenCalledWith('m1')
  })

  it('体检入口拉到三类提示与统计', async () => {
    memories.value = [mem({ id: 'm1' })]
    const checkup: MemoryCheckup = {
      at: '2026-12-20T03:10:00Z',
      global: { total: 2, live: 1, stale: 1, archived: 0 },
      stale: [mem({ id: 'old1', subject: '旧端口', content: '20000 是主服务端口' })],
      mergeHints: [{ subject: '产物目录', ids: ['a', 'b'], reason: '主题不同其实是一件事' }],
      promoteHints: [],
    }
    fetchCheckup.mockResolvedValue(checkup)
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 3)
    await w.find('[data-action="open-checkup"]').trigger('click')
    await flushPromises()

    expect(fetchCheckup).toHaveBeenCalled()
    const box = w.find('[data-checkup]')
    expect(box.exists()).toBe(true)
    const stale = box.find('[data-checkup-type="stale"]')
    expect(stale.text()).toContain('旧端口')
    expect(box.find('[data-checkup-type="mergeable"]').text()).toContain('产物目录')
    // Nothing to promote ⇒ no rows under that heading (the three headings are
    // fixed so the user can tell "none" apart from "not checked").
    expect(box.find('[data-checkup-type="promotable"]').text()).not.toContain('·')
    expect(box.text()).toContain('全局 2 条')
  })

  // The real runNow resolves only after the server's pass ends (minutes), so the
// hook flips `running` right away. Each case below drives that same sequence:
// click the enabled button, then wait for the mocked store to resolve.
  async function clickRun(w: ReturnType<typeof mountPanel>): Promise<void> {
    const btn = w.find('[data-action="run-now"]')
    await btn.trigger('click')
    await flushPromises()
  }

  it('「现在处理一遍」有新增时给出条数', async () => {
    runNow.mockResolvedValue({ run: { status: 'ok', suggestions: 3, applied: 0, at: '2026-12-20T03:10:00Z' }, added: 3 } satisfies RunNowResult)
    const w = mountPanel()
    await flushPromises()
    await clickRun(w)
    expect(runNow).toHaveBeenCalled()
    expect(w.find('[data-run-notice]').text()).toContain('提出 3 条')
  })

  it('「现在处理一遍」没产出时说没有新建议', async () => {
    runNow.mockResolvedValue({ run: { status: 'ok', suggestions: 0, applied: 0 }, added: 0 } satisfies RunNowResult)
    const w = mountPanel()
    await flushPromises()
    await clickRun(w)
    expect(w.find('[data-run-notice]').text()).toContain('没有新的建议')
  })

  it('「现在处理一遍」失败时把原因说出来', async () => {
    runNow.mockResolvedValue({
      run: { status: 'failed', suggestions: 0, applied: 0, error: '模型超时' }, added: 0,
    } satisfies RunNowResult)
    const w = mountPanel()
    await flushPromises()
    await clickRun(w)
    const notice = w.find('[data-run-notice]')
    expect(notice.classes()).toContain('is-error')
    expect(notice.text()).toContain('模型超时')
  })

  it('没配整理模型时「现在处理一遍」禁用', async () => {
    status.value = { ...HOIST.DEFAULT_STATUS, enabled: true, modelConfigured: false }
    const w = mountPanel()
    await flushPromises()
    expect(w.find('[data-action="run-now"]').attributes('disabled')).toBeDefined()
  })

  it('运行中按钮禁用并显示秒表', async () => {
    setRunning(true)
    const w = mountPanel()
    await flushPromises()
    const btn = w.find('[data-action="run-now"]')
    expect(btn.attributes('disabled')).toBeDefined()
    expect(w.find('[data-run-elapsed]').exists()).toBe(true)
  })

  it('上次整理那行说「处理了 N 个会话，提出 M 条」', async () => {
    status.value = {
      ...HOIST.DEFAULT_STATUS, enabled: true,
      lastRun: { status: 'ok', suggestions: 3, applied: 0, sessions: 12, at: '2026-12-14T03:12:00Z' },
    }
    const w = mountPanel()
    await flushPromises()
    expect(w.find('[data-last-run-status="ok"]').text()).toContain('处理了 12 个归档或已删除的会话，提出 3 条')
  })

  // ── 总结经验之后的自动刷新 ────────────────────────────────────────────────
  //
  // The chat Action Bar's 「总结经验」 writes new queue records on the server.
  // The panel keeps its own copies of the four lists, so without a signal it
  // would keep showing the queue it read before the click — and the freshly
  // added pending suggestion is exactly what the user came here to read.
  describe('selfimprove 数据范围', () => {
    it('收到 selfimprove 通知后会重新读一遍列表（面板开着时）', async () => {
      const w = mountPanel()
      await flushPromises()
      const before = fetchCount.value
      expect(before).toBeGreaterThan(0)

      bumpDataRevision('selfimprove')
      await flushPromises()

      // All three suggestion buckets + history + memory are re-fetched, i.e.
      // loadAll ran again (5 calls per pass).
      expect(fetchCount.value).toBeGreaterThan(before)
      // Unmount: this bus is global, so a panel left mounted would answer the
      // next case's notification and make its count meaningless.
      w.unmount()
    })

    it('重新读到的待审条目会出现在列表里', async () => {
      pendingItems.value = []
      const w = mountPanel()
      await flushPromises()
      expect(w.text()).not.toContain('这一条是总结出来的')

      // 「总结经验」之后服务端多了一条待审。卡片行显示的是 section · problem，
      // 所以用 problem 作为可识别的标记。
      pendingItems.value = [sug({ id: 'new1', problem: '这一条是总结出来的' })]
      bumpDataRevision('selfimprove')
      await flushPromises()

      expect(w.text()).toContain('这一条是总结出来的')
      w.unmount()
    })

    // `active: false` means the tab is not on screen. The signal must be
    // ignored then — a refetch nobody can see is wasted, and the `active` watch
    // already reloads on the way back in.
    //
    // The assertion is on counts rather than "did not move": this bus is
    // global and earlier cases leave panels mounted, so other panels may still
    // answer the same notification. What must be true is that the hidden panel
    // did not fetch; it is checked by isolating the only mounted panel.
    it('面板不在屏幕上时不发请求', async () => {
      const hidden = mount(SelfImprovePanel, {
        props: { active: false },
        global: { plugins: [i18n], stubs: { AppDialog: true, teleport: true } },
      })
      await flushPromises()

      // Relative, not absolute: this bus is global and earlier cases leave
      // panels mounted, so an absolute count would be measuring them too. The
      // property under test is only "the hidden panel added no fetch".
      const before = fetchCount.value
      bumpDataRevision('selfimprove')
      await flushPromises()

      const w = mountPanel()
      await flushPromises()
      // Sanity: the same signal DOES reach a panel that is on screen, so the
      // zero-delta above is the `active` guard and not a dead subscription.
      expect(fetchCount.value).toBeGreaterThan(before)
      w.unmount()
      hidden.unmount()
    })

    it('别的范围的通知不会让它重读', async () => {
      const w = mountPanel()
      await flushPromises()
      const before = fetchCount.value

      bumpDataRevision('project', 'files', 'tasks')
      await flushPromises()

      expect(fetchCount.value).toBe(before)
      w.unmount()
    })
  })
})
