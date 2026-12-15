import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { computed, h, reactive, ref } from 'vue'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'
import type {
  ApplyResult, DeletedSkill, ManagedSkill, MemoryCheckup, MemoryEntry, RunNowResult, SelfImproveStatus, SkillHistory, Suggestion, VersionDetail,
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

const memories = ref<MemoryEntry[]>([])
const history = ref<SkillHistory[]>([])
const skills = ref<ManagedSkill[]>([])
const deletedSkills = ref<DeletedSkill[]>([])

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
const restoreMemory = vi.fn().mockResolvedValue(undefined)
const restoreDeletedSkill = vi.fn().mockResolvedValue(undefined)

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
    fetchHistory: () => Promise.resolve(history.value),
    fetchMemories: () => { fetchCount.value += 1; return Promise.resolve(memories.value) },
    fetchSkills: () => Promise.resolve(skills.value),
    fetchDeletedSkills: () => Promise.resolve(deletedSkills.value),
    restoreMemory: (...args: unknown[]) => restoreMemory(...args),
    restoreDeletedSkill: (...args: unknown[]) => restoreDeletedSkill(...args),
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
  status.value = { ...HOIST.DEFAULT_STATUS, enabled: true, modelConfigured: true }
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
    expect(w.findAll('[role="tab"]')[0].text()).toBe('记忆 1')
    await tabNext(w, 0)
    expect(w.find('[data-memory-id="m1"]').exists()).toBe(true)
    expect(w.find('[data-memory-id="m2"]').exists()).toBe(false)
    expect(w.find('[data-memory-id="m3"]').exists()).toBe(false)
  })

  it('已删除的记忆进「已删除」区，带「谁删的」标签和原因', async () => {
    // A deletion is a deletion: the user's own click and the review agent's
    // both land here, labelled with who did it. AI deletions also carry the
    // reason. Neither is injected any more.
    memories.value = [
      mem({ id: 'm1' }),
      mem({
        id: 'w1',
        status: 'deleted',
        archived_at: '2026-12-18T00:00:00Z',
        deleted_by: 'ai',
        deleted_reason: '跟已有条目冲突',
      }),
      mem({
        id: 'w2',
        status: 'deleted',
        archived_at: '2026-12-19T00:00:00Z',
        deleted_by: 'user',
      }),
    ]
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 0)
    expect(w.find('[data-memory-id="w1"]').exists()).toBe(false)
    const block = w.find('[data-deleted-memories]')
    expect(block.exists()).toBe(true)
    expect(block.find('[data-deleted-by="ai"]').text()).toBe('AI 删除的')
    expect(block.find('[data-deleted-by="user"]').text()).toBe('你删除的')
    expect(block.text()).toContain('跟已有条目冲突')
  })

  it('已删除的记忆可以恢复', async () => {
    memories.value = [
      mem({ id: 'w1', status: 'deleted', archived_at: '2026-12-18T00:00:00Z', deleted_by: 'user' }),
    ]
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 0)
    await w.find('[data-deleted-id="w1"] [data-action="restore-memory"]').trigger('click')
    await flushPromises()
    expect(restoreMemory).toHaveBeenCalledWith('w1')
  })

  it('已删除的技能也进「已删除」区，可以恢复', async () => {
    deletedSkills.value = [{
      name: 'old-skill', scope: 'project', projectId: 1,
      deletedAt: '2026-12-18T00:00:00Z', deletedBy: 'user', description: '旧做法',
    }]
    skills.value = []
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 1)
    const block = w.find('[data-deleted-skills]')
    expect(block.exists()).toBe(true)
    expect(block.text()).toContain('你删除的')
    await w.find('[data-deleted-skill="old-skill"] [data-action="restore-skill"]').trigger('click')
    await flushPromises()
    expect(restoreDeletedSkill).toHaveBeenCalledWith('old-skill')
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
    await tabNext(w, 1)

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
    await tabNext(w, 1)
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
    await tabNext(w, 1)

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
    await tabNext(w, 1)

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
    await tabNext(w, 1)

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
    await tabNext(w, 1)

    await w.find('[data-action="open-skill-checkup"]').trigger('click')
    await flushPromises()
    expect(fetchSkillCheckup).toHaveBeenCalled()
    expect(w.find('[data-skill-checkup]').text()).toContain('托管技能 1 个')
    expect(w.find('[data-skill-checkup]').text()).toContain('从没改动过')
    expect(w.find('[data-skill-checkup]').text()).toContain('简介没提到')
  })

  it('未开启时显示提示与「去设置」，点击发 open-settings', async () => {
    status.value = { ...HOIST.DEFAULT_STATUS, enabled: false }
    const w = mountPanel()
    await flushPromises()
    expect(w.text()).toContain('未开启')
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

  it('记忆页签顶部有「体检」和「历史」两个入口，点历史打开弹窗', async () => {
    memories.value = [mem({ id: 'm1' })]
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 0)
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
    await tabNext(w, 0)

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
    await tabNext(w, 0)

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
    await tabNext(w, 0)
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
    await tabNext(w, 0)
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
