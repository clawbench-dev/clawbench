import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { computed, h, reactive, ref } from 'vue'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'
import type {
  DeletedSkill, ManagedSkill, MemoryEntry, RunNowResult, SelfImproveStatus,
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
    'Brain', 'Play', 'Pencil', 'LoaderCircle', 'ChevronDown', 'RotateCcw', 'Globe', 'Folder', 'X', 'Square',
    'Stethoscope', 'FileText', 'Pin', 'PinOff',
  ]
  return Object.fromEntries(names.map(n => [n, stub(n)]))
})

const status = ref<SelfImproveStatus>({ ...HOIST.DEFAULT_STATUS })
/** Mutable pass state; `useSelfImprove().running` is a getter over it. */
const storeState = ref<{ status: SelfImproveStatus; statusLoaded: boolean; running: boolean }>({
  status: { ...HOIST.DEFAULT_STATUS },
  statusLoaded: true,
  running: false,
})
const statusLoaded = ref(true)

const memories = ref<MemoryEntry[]>([])
const skills = ref<ManagedSkill[]>([])
const deletedSkills = ref<DeletedSkill[]>([])
/** 注入后的占用大小（服务端算好的），面板只显示。 */
const injectSize = ref({ chars: 0, tokens: 0 })

const runNow = vi.fn()
const stopRun = vi.fn().mockResolvedValue({ stopped: true })
const moveMemoryScope = vi.fn()
const setMemoryPinned = vi.fn()
const moveSkillScope = vi.fn()
const updateMemory = vi.fn()
const deleteMemory = vi.fn().mockResolvedValue(undefined)
const setSelfImproveProjectRoot = vi.fn()
const deleteSkill = vi.fn().mockResolvedValue(undefined)
const restoreMemory = vi.fn().mockResolvedValue(undefined)
const restoreDeletedSkill = vi.fn().mockResolvedValue(undefined)
const clearDeletedMemory = vi.fn().mockResolvedValue(undefined)
const clearDeletedSkills = vi.fn().mockResolvedValue(undefined)
const purgeDeletedMemory = vi.fn().mockResolvedValue(undefined)
const purgeDeletedSkill = vi.fn().mockResolvedValue(undefined)
const fetchStatusStrict = vi.fn()
/** Queue of one-shot overrides for the next `fetchMemories` call (stale response cases). */
const nextMemories: Array<() => Promise<MemoryEntry[]>> = []

// Every value the mock factories read is created through `vi.hoisted`: factories
// are hoisted above the imports, so a plain top-level `const` would still be in
// its TDZ when a factory runs (the original file got away with it only because
// its factory awaited an import first).
// Counts how many times the panel asked the store for its lists. The
// `selfimprove` data-scope test asserts on it: the point of that subscription
// is that a click in the chat Action Bar re-reads THIS panel's data.
const fetchCount = vi.hoisted(() => ({ memories: 0, skills: 0, deletedSkills: 0 }))

const HOIST = vi.hoisted(() => ({
  DEFAULT_STATUS: {
    enabled: false,
    running: false,
    lastRun: { status: 'never', suggestions: 0, applied: 0 },
    modelConfigured: false,
    managedSkills: 0,
    progress: null,
    // 服务端总是返回这个字段；夹具里的「可以停」让它默认成立。
    canStop: true,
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
      statusLoaded,
      running: computed(() => storeState.value.running),
      refreshStatus: vi.fn(),
    }),
    refreshStatus: vi.fn(),
    fetchStatusStrict: async (...a: unknown[]) => fetchStatusStrict(...a),
    fetchMemories: () => {
      fetchCount.memories += 1
      const next = nextMemories.shift()
      return next ? next() : Promise.resolve(memories.value)
    },
    fetchSkills: () => { fetchCount.skills += 1; return Promise.resolve(skills.value) },
    fetchDeletedSkills: () => { fetchCount.deletedSkills += 1; return Promise.resolve(deletedSkills.value) },
    restoreMemory: (...args: unknown[]) => restoreMemory(...args),
    restoreDeletedSkill: (...args: unknown[]) => restoreDeletedSkill(...args),
    clearDeletedMemory: (...args: unknown[]) => clearDeletedMemory(...args),
    clearDeletedSkills: (...args: unknown[]) => clearDeletedSkills(...args),
    purgeDeletedMemory: (...args: unknown[]) => purgeDeletedMemory(...args),
    purgeDeletedSkill: (...args: unknown[]) => purgeDeletedSkill(...args),
    deleteSkill: (...a: unknown[]) => deleteSkill(...a),
    runNow: (...args: unknown[]) => runNow(...args),
    stopRun: (...args: unknown[]) => stopRun(...args),
    moveMemoryScope: (...args: unknown[]) => moveMemoryScope(...args),
    setMemoryPinned: (...args: unknown[]) => setMemoryPinned(...args),
    moveSkillScope: (...args: unknown[]) => moveSkillScope(...args),
    updateMemory: (...args: unknown[]) => updateMemory(...args),
    deleteMemory: (...args: unknown[]) => deleteMemory(...args),
    setSelfImproveProjectRoot: (...args: unknown[]) => setSelfImproveProjectRoot(...args),
    useMemoryInjectSize: () => injectSize,
  }
})

const toastShow = vi.fn()
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: toastShow }) }))

const confirm = vi.fn().mockResolvedValue(true)
vi.mock('@/composables/useDialog', () => ({ useDialog: () => ({ confirm }) }))

vi.mock('@/stores/app', () => ({ store: { state: reactive({ projectRoot: '/proj/a' }) } }))

const openFilePath = vi.fn().mockResolvedValue(true)
vi.mock('@/composables/useFilePathAnnotation', () => ({ openFilePath: (...a: unknown[]) => openFilePath(...a) }))

import SelfImprovePanel from '../SelfImprovePanel.vue'
import { bumpDataRevision, resetDataRevisionForTest } from '@/composables/useDataRevision'

// ── Fixtures ──────────────────────────────────────────────────────────────────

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
    description: '这个项目的开发约定', ...over,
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
  // clearAllMocks 也清掉了这些默认返回值：补回它们。
  stopRun.mockResolvedValue({ stopped: true })
  // The revision bus is global: a bump in an earlier case would otherwise be
  // seen by the panels mounted in this one.
  resetDataRevisionForTest()
  status.value = { ...HOIST.DEFAULT_STATUS, enabled: true, modelConfigured: true, pending: 40, maxSessions: 20 }
  skills.value = []
  memories.value = []
  deletedSkills.value = []
  injectSize.value = { chars: 0, tokens: 0 }
  storeState.value.running = false
  statusLoaded.value = true
  nextMemories.length = 0
  fetchStatusStrict.mockReset()
  fetchStatusStrict.mockResolvedValue({ ok: true, status: status.value })
})


/** What the real store does to its `running` flag. */
function setRunning(on: boolean): void {
  storeState.value.running = on
}

// ── Tests ─────────────────────────────────────────────────────────────────────

describe('SelfImprovePanel', () => {
  it('记忆页签显示注入后的占用大小（字数 + 估算 token）', async () => {
    memories.value = [mem({ id: 'm1' })]
    injectSize.value = { chars: 512, tokens: 180 }
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 0)
    const el = w.find('[data-memory-inject-size]')
    expect(el.exists()).toBe(true)
    expect(el.text()).toContain('512')
    expect(el.text()).toContain('180')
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
    expect(w.findAll('[role="tab"]')[0].text()).toBe('记忆 1')
    await tabNext(w, 0)
    expect(w.find('[data-memory-id="m1"]').exists()).toBe(true)
    expect(w.find('[data-memory-id="m2"]').exists()).toBe(false)
    expect(w.find('[data-memory-id="m3"]').exists()).toBe(false)
  })

  it('已删除的记忆进回收站，带「谁删的」标签和原因', async () => {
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

  it('清空已删除的记忆：先二次确认，再调 clearDeletedMemory', async () => {
    memories.value = [
      mem({ id: 'w1', status: 'deleted', archived_at: '2026-12-18T00:00:00Z', deleted_by: 'ai' }),
    ]
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 0)

    // 点「清空」→ 先弹确认；拒绝的话什么都不做
    confirm.mockResolvedValueOnce(false)
    await w.find('[data-action="clear-deleted-memory"]').trigger('click')
    await flushPromises()
    expect(confirm).toHaveBeenCalled()
    expect(clearDeletedMemory).not.toHaveBeenCalled()

    confirm.mockResolvedValueOnce(true)
    await w.find('[data-action="clear-deleted-memory"]').trigger('click')
    await flushPromises()
    expect(clearDeletedMemory).toHaveBeenCalled()
  })

  it('清空已删除的技能：先二次确认，再调 clearDeletedSkills', async () => {
    deletedSkills.value = [{
      name: 'old-skill', scope: 'project', projectId: 1,
      deletedAt: '2026-12-18T00:00:00Z', deletedBy: 'user', description: '旧做法',
    }]
    skills.value = []
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 1)

    confirm.mockResolvedValueOnce(true)
    await w.find('[data-action="clear-deleted-skill"]').trigger('click')
    await flushPromises()
    expect(confirm).toHaveBeenCalled()
    expect(clearDeletedSkills).toHaveBeenCalled()
  })

  it('已删除的技能也进回收站，可以恢复', async () => {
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

  it('技能 tab 列出托管技能，按作用域分组（历史已下线）', async () => {
    skills.value = [skill({ name: 'clawbench-dev' }), skill({ name: 'release', scope: 'global' })]

    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 1)

    // The tab lists skills, grouped by scope the same way the memory tab groups
    // entries: 全局 first, then 本项目.
    const cards = w.findAll('[data-skill]')
    expect(cards.map(c => c.attributes('data-skill'))).toEqual(['release', 'clawbench-dev'])
    expect(w.text()).toContain('这个项目的开发约定')
    // 历史功能已下线：卡片上没有「看历史」入口。
    expect(w.find('[data-action="open-skill-history"]').exists()).toBe(false)
  })

  it('没有托管技能时给出空态', async () => {
    skills.value = []
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 1)
    expect(w.text()).toContain('还没有托管技能')
    expect(w.find('[data-skill]').exists()).toBe(false)
  })

  it('技能按「全局 / 本项目」分组', async () => {
    skills.value = [
      skill({ name: 'global-one', scope: 'global' }),
      skill({ name: 'proj-one' }),
    ]
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 1)

    const scopes = w.findAll('[data-skill-scope]').map((g) => g.attributes('data-skill-scope'))
    expect(scopes).toEqual(['global', 'project'])
    // 历史已下线：卡片上不再有「N 版 / 最近改动」这类行。
    expect(w.find('[data-skill="global-one"]').text()).not.toContain('最近改动')
  })

  it('技能卡只读：点卡片或「打开」走文件查看器打开 SKILL.md，没有内联编辑', async () => {
    skills.value = [skill({ name: 'clawbench-dev', description: '旧简介', path: '/data/self-improve/skills/p1/clawbench-dev/SKILL.md' })]
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 1)

    // 没有内联编辑入口
    expect(w.find('[data-action="edit-skill"]').exists()).toBe(false)
    expect(w.find('[data-skill-desc-input]').exists()).toBe(false)
    expect(w.find('[data-skill-name-input]').exists()).toBe(false)

    await w.find('[data-action="open-skill"]').trigger('click')
    await flushPromises()
    expect(openFilePath).toHaveBeenCalledWith('/data/self-improve/skills/p1/clawbench-dev/SKILL.md', undefined, undefined, 'selfimprove')

    openFilePath.mockClear()
    await w.find('[data-skill="clawbench-dev"] .si-card__body').trigger('click')
    await flushPromises()
    expect(openFilePath).toHaveBeenCalledTimes(1)
  })

  it('项目级技能卡显示作用域胶囊「项目级」，点它调用 moveSkillScope(name, global)', async () => {
    skills.value = [skill({ name: 'clawbench-dev', scope: 'project' })]
    moveSkillScope.mockResolvedValue(skill({ name: 'clawbench-dev', scope: 'global' }))
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 1)
    const btn = w.find('[data-skill="clawbench-dev"] [data-action="move-skill-scope"]')
    expect(btn.exists()).toBe(true)
    expect(btn.text()).toContain('项目级')
    await btn.trigger('click')
    await flushPromises()
    expect(moveSkillScope).toHaveBeenCalledWith('clawbench-dev', 'global')
  })

  it('全局级技能卡显示作用域胶囊「全局级」，点它调用 moveSkillScope(name, project)', async () => {
    skills.value = [skill({ name: 'release', scope: 'global' })]
    moveSkillScope.mockResolvedValue(skill({ name: 'release', scope: 'project' }))
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 1)
    const btn = w.find('[data-skill="release"] [data-action="move-skill-scope"]')
    expect(btn.exists()).toBe(true)
    expect(btn.text()).toContain('全局级')
    await btn.trigger('click')
    await flushPromises()
    expect(moveSkillScope).toHaveBeenCalledWith('release', 'project')
  })

  it('技能升降失败时给出失败原因（不静默）', async () => {
    skills.value = [skill({ name: 'clawbench-dev', scope: 'project' })]
    moveSkillScope.mockRejectedValue(new Error('目标作用域里已经有同名技能'))
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 1)
    await w.find('[data-skill="clawbench-dev"] [data-action="move-skill-scope"]').trigger('click')
    await flushPromises()
    expect(toastShow).toHaveBeenCalledWith(expect.stringContaining('改为全局级失败'), expect.anything())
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

  it('记忆页签顶部没有「历史」「体检」入口（两个功能都已下线）', async () => {
    memories.value = [mem({ id: 'm1' })]
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 0)
    expect(w.find('[data-action="open-memory-history"]').exists()).toBe(false)
    expect(w.find('[data-action="open-checkup"]').exists()).toBe(false)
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

  it('图钉按钮钉住 / 取消钉住', async () => {
    memories.value = [mem({ id: 'm1' })]
    setMemoryPinned.mockResolvedValue(mem({ id: 'm1', pinned: true }))
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 0)

    await w.find('[data-memory-id="m1"] [data-action="pin-memory"]').trigger('click')
    await flushPromises()
    expect(setMemoryPinned).toHaveBeenCalledWith('m1', true)

    memories.value = [mem({ id: 'm1', pinned: true })]
    setMemoryPinned.mockResolvedValue(mem({ id: 'm1', pinned: false }))
    const w2 = mountPanel()
    await flushPromises()
    await tabNext(w2, 0)
    expect(w2.find('[data-memory-id="m1"] [data-memory-pinned]').exists()).toBe(true)
    await w2.find('[data-memory-id="m1"] [data-action="pin-memory"]').trigger('click')
    await flushPromises()
    expect(setMemoryPinned).toHaveBeenLastCalledWith('m1', false)
  })

  it('钉住的记忆：显示徽标，用户仍可删除', async () => {
    memories.value = [mem({ id: 'm1', pinned: true })]
    confirm.mockResolvedValueOnce(true)
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 0)

    expect(w.find('[data-memory-id="m1"] [data-memory-pinned]').exists()).toBe(true)
    const del = w.find('[data-memory-id="m1"] [data-action="delete-memory"]')
    expect(del.attributes('disabled')).toBeUndefined()
    await del.trigger('click')
    await flushPromises()
    expect(confirm).toHaveBeenCalled()
    expect(deleteMemory).toHaveBeenCalledWith('m1')
  })

  // The real runNow resolves only after the server's pass ends (minutes), so the
// hook flips `running` right away. Each case below drives that same sequence:
// click the enabled button (which opens the limit dialog), confirm the dialog,
// then wait for the mocked store to resolve.
  async function clickRun(w: ReturnType<typeof mountPanel>): Promise<void> {
    const btn = w.find('[data-action="run-now"]')
    await btn.trigger('click')
    await flushPromises()
    // The dialog must be open now; confirm it with the default limit.
    const confirm = w.find('[data-action="confirm-run"]')
    expect(confirm.exists()).toBe(true)
    await confirm.trigger('click')
    await flushPromises()
  }

  it('「现在处理一遍」先弹框选量级，确认后才开始', async () => {
    status.value = {
      ...HOIST.DEFAULT_STATUS, enabled: true, modelConfigured: true,
      pending: 40, maxSessions: 20,
    }
    runNow.mockResolvedValue({ run: { status: 'ok', suggestions: 3, applied: 0, at: '2026-12-20T03:10:00Z' }, added: 3 } satisfies RunNowResult)
    const w = mountPanel()
    await flushPromises()
    await w.find('[data-action="run-now"]').trigger('click')
    await flushPromises()
    // 弹框打开了，默认值是设置里的量。
    const input = w.find('[data-run-limit-input]')
    expect(input.exists()).toBe(true)
    expect((input.element as HTMLInputElement).value).toBe('20')
    // 直接点确认（等价于用户按默认值开始）。
    await w.find('[data-action="confirm-run"]').trigger('click')
    await flushPromises()
    expect(runNow).toHaveBeenCalledWith(20)
    expect(w.find('[data-run-notice]').text()).toContain('提出 3 条')
  })

  it('弹框里改大量级（不超过待整理总数）后按它执行', async () => {
    status.value = {
      ...HOIST.DEFAULT_STATUS, enabled: true, modelConfigured: true,
      pending: 60, maxSessions: 20,
    }
    runNow.mockResolvedValue({ run: { status: 'ok', suggestions: 0, applied: 0 }, added: 0 } satisfies RunNowResult)
    const w = mountPanel()
    await flushPromises()
    await w.find('[data-action="run-now"]').trigger('click')
    await flushPromises()
    await w.find('[data-run-limit-input]').setValue('50')
    await w.find('[data-action="confirm-run"]').trigger('click')
    await flushPromises()
    expect(runNow).toHaveBeenCalledWith(50)
    expect(w.find('[data-run-notice]').text()).toContain('没有新的建议')
  })

  it('弹框的上限是待整理总数，超出的输入无法确认', async () => {
    status.value = {
      ...HOIST.DEFAULT_STATUS, enabled: true, modelConfigured: true,
      pending: 10, maxSessions: 20, countsKnown: true,
    }
    const w = mountPanel()
    await flushPromises()
    await w.find('[data-action="run-now"]').trigger('click')
    await flushPromises()
    // 快捷项里有「全部 10」。
    expect(w.text()).toContain('全部 10')
    await w.find('[data-run-limit-input]').setValue('99')
    expect(w.find('[data-action="confirm-run"]').attributes('disabled')).toBeDefined()
    // 「现在处理一遍」本身没被调过：确认被挡住了。
    expect(runNow).not.toHaveBeenCalled()
  })

  it('没有待整理会话时点「现在处理一遍」不弹框，直接说明没有要处理的', async () => {
    status.value = {
      ...HOIST.DEFAULT_STATUS, enabled: true, modelConfigured: true,
      pending: 0, maxSessions: 20, countsKnown: true,
    }
    const w = mountPanel()
    await flushPromises()
    await w.find('[data-action="run-now"]').trigger('click')
    await flushPromises()
    expect(w.find('[data-run-limit-input]').exists()).toBe(false)
    expect(w.find('[data-run-notice]').text()).toContain('没有待整理的会话')
  })

  it('计数读不到时不谎报「没有待整理」，照样弹框交给服务端判断', async () => {
    status.value = {
      ...HOIST.DEFAULT_STATUS, enabled: true, modelConfigured: true,
      pending: 0, maxSessions: 20, countsKnown: false,
    }
    const w = mountPanel()
    await flushPromises()
    await w.find('[data-action="run-now"]').trigger('click')
    await flushPromises()
    expect(w.find('[data-run-limit-input]').exists()).toBe(true)
    expect(w.text()).not.toContain('没有待整理的会话')
    // 上限没被假的 0 卡死（能改到比默认值大）。
    await w.find('[data-run-limit-input]').setValue('50')
    expect(w.find('[data-action="confirm-run"]').attributes('disabled')).toBeUndefined()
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

  it('运行中底部按钮变成「停止」并显示秒表', async () => {
    setRunning(true)
    const w = mountPanel()
    await flushPromises()
    // 运行中不再显示「现在处理一遍」，而是「停止」。
    expect(w.find('[data-action="run-now"]').exists()).toBe(false)
    const stop = w.find('[data-action="stop-run"]')
    expect(stop.exists()).toBe(true)
    // 秒表里必须有数字：面板中途打开（定时那趟在跑）时不能只印一个空的「停止 」。
    expect(w.find('[data-run-elapsed]').text()).toMatch(/\d+:\d{2}/)
    expect(stop.text()).toContain('停止')
  })

  it('中途打开面板时秒表接上服务端给的本轮开始时刻（不是从 0:00 重数）', async () => {
    // 服务端说这一轮 3 分 20 秒前就开始了。
    status.value = {
      ...status.value,
      progress: { total: 20, done: 3, startedAt: new Date(Date.now() - 200_000).toISOString() },
    }
    setRunning(true)
    const w = mountPanel()
    await flushPromises()
    const elapsed = w.find('[data-run-elapsed]').text()
    const m = /(\d+):(\d{2})/.exec(elapsed)
    expect(m).not.toBeNull()
    // 至少 3 分钟：接上了服务端的 startedAt，而不是从 0:00 数。
    expect(Number(m![1])).toBeGreaterThanOrEqual(3)
  })

  it('点「停止」调用 stopRun', async () => {
    stopRun.mockResolvedValue({ stopped: true })
    setRunning(true)
    const w = mountPanel()
    await flushPromises()
    await w.find('[data-action="stop-run"]').trigger('click')
    await flushPromises()
    expect(stopRun).toHaveBeenCalled()
  })

  it('一轮被手动停掉后说「已停止，剩下的留到下次」，不是「没有新建议」', async () => {
    runNow.mockResolvedValue({
      run: { status: 'ok', suggestions: 0, applied: 0, stopped: true }, added: 0,
    } satisfies RunNowResult)
    const w = mountPanel()
    await flushPromises()
    await clickRun(w)
    const notice = w.find('[data-run-notice]')
    expect(notice.text()).toContain('已停止')
    expect(notice.text()).not.toContain('没有新的建议')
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
      // Earlier cases' panels are still alive on this shared, global bus, so
      // the case counts per-call rather than a global total: each fetch the
      // panel issued is tallied as a group of one memory + one skills + one
      // deleted-skills read.
      const w = mountPanel()
      await flushPromises()
      // First load: each of the three lists is read, and in lockstep (every
      // loadAll issues all three together, none is skipped or doubled).
      expect(fetchCount.memories).toBe(fetchCount.skills)
      expect(fetchCount.memories).toBe(fetchCount.deletedSkills)
      expect(fetchCount.memories).toBeGreaterThan(0)
      const before = { ...fetchCount }

      bumpDataRevision('selfimprove')
      await flushPromises()

      // The refresh re-reads memory + skills + deleted skills: each count
      // moves by the same positive amount (one full loadAll per open panel).
      expect(fetchCount.memories).toBeGreaterThan(before.memories)
      expect(fetchCount.memories - before.memories).toBe(fetchCount.skills - before.skills)
      expect(fetchCount.memories - before.memories).toBe(fetchCount.deletedSkills - before.deletedSkills)
      w.unmount()
    })

    it('面板不在屏幕上时不发请求', async () => {
      const hidden = mount(SelfImprovePanel, {
        props: { active: false },
        global: { plugins: [i18n], stubs: { AppDialog: true, teleport: true } },
      })
      await flushPromises()
      const before = fetchCount.memories

      bumpDataRevision('selfimprove')
      await flushPromises()
      // Sanity: the same signal DOES reach a panel that is on screen, so the
      // zero-delta above is the `active` guard and not a dead subscription.
      const w = mountPanel()
      await flushPromises()
      expect(fetchCount.memories - before).toBeGreaterThan(0)
      expect(fetchCount.skills - before).toBe(fetchCount.memories - before)
      expect(fetchCount.deletedSkills - before).toBe(fetchCount.memories - before)
      w.unmount()
      hidden.unmount()
    })

    it('别的范围的通知不会让它重读', async () => {
      const w = mountPanel()
      await flushPromises()
      const before = { ...fetchCount }

      bumpDataRevision('project', 'files', 'tasks')
      await flushPromises()

      expect(fetchCount).toEqual(before)
      w.unmount()
    })
  })
})

describe('SelfImprovePanel · 审查回归', () => {
  it('loadAll 丢弃过期响应：切项目后旧项目的列表不覆盖新项目', async () => {
    // First load of project A hangs until after project B's load returns.
    let releaseA: (v: MemoryEntry[]) => void = () => {}
    nextMemories.push(() => new Promise<MemoryEntry[]>((r) => { releaseA = r }))
    memories.value = [mem({ id: 'b-mem', subject: 'B 项目' })]
    skills.value = [skill({ name: 'b-skill' })]

    const w = mountPanel()
    await flushPromises()
    // Project switches while A's read is still in flight: a second load runs.
    const { store } = await import('@/stores/app')
    ;(store.state as { projectRoot: string }).projectRoot = '/proj/b'
    await flushPromises()

    // Now A answers late with a row of its own.
    releaseA([mem({ id: 'a-mem', subject: 'A 项目' })])
    await flushPromises()

    await tabNext(w, 0)
    expect(w.find('[data-memory-id="a-mem"]').exists()).toBe(false)
    expect(w.find('[data-memory-id="b-mem"]').exists()).toBe(true)
    w.unmount()
  })

  it('刷新后正在编辑的记忆仍在 ⇒ 保留草稿', async () => {
    memories.value = [mem({ id: 'm1', content: '旧的一句话' })]
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 0)
    await w.find('[data-memory-id="m1"] [data-action="edit-memory"]').trigger('click')
    await w.find('[data-memory-edit-input]').setValue('我正在改的一句话')

    bumpDataRevision('selfimprove')
    await flushPromises()

    const input = w.find('[data-memory-edit-input]')
    expect(input.exists()).toBe(true)
    expect((input.element as HTMLTextAreaElement).value).toBe('我正在改的一句话')
    expect(toastShow).not.toHaveBeenCalledWith(expect.stringContaining('已退出编辑'), expect.anything())
    w.unmount()
  })

  it('刷新后正在编辑的条目已不存在 ⇒ 退出编辑并提示（不静默丢失）', async () => {
    memories.value = [mem({ id: 'm1' })]
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 0)
    await w.find('[data-memory-id="m1"] [data-action="edit-memory"]').trigger('click')
    await w.find('[data-memory-edit-input]').setValue('改了一半的一句话')
    expect(w.find('[data-memory-edit-input]').exists()).toBe(true)

    // The entry disappears on the server (deleted elsewhere); the refresh sees it gone.
    memories.value = []
    bumpDataRevision('selfimprove')
    await flushPromises()

    expect(w.find('[data-memory-edit-input]').exists()).toBe(false)
    expect(toastShow).toHaveBeenCalledWith(expect.stringContaining('已退出编辑'), expect.anything())
    w.unmount()
  })

  it('status 读取失败时不显示「未开启」假象，而是显示加载失败', async () => {
    // Enabled on the server; the status read fails so the panel does not
    // know that — it must not render "not enabled" as if it knew.
    status.value = { ...HOIST.DEFAULT_STATUS, enabled: false }
    statusLoaded.value = false
    fetchStatusStrict.mockResolvedValue({ ok: false })
    const w = mountPanel()
    await flushPromises()
    expect(fetchStatusStrict).toHaveBeenCalled()
    expect(w.find('[data-status-error]').exists()).toBe(true)
    expect(w.find('[data-open-settings]').exists()).toBe(false)
    expect(w.text()).not.toContain('未开启')
    w.unmount()
  })

  it('页签面板带 role=tabpanel，按钮 aria-controls 指向它', async () => {
    const w = mountPanel()
    await flushPromises()
    const tab = w.find('[role="tab"][data-tab="memory"]')
    expect(tab.attributes('aria-controls')).toBe('si-tabpanel-memory')
    expect(w.find('#si-tabpanel-memory').attributes('role')).toBe('tabpanel')
    w.unmount()
  })

  it('「现在处理一遍」失败时不显示「没有新建议」', async () => {
    runNow.mockResolvedValue({
      run: { status: 'failed', suggestions: 0, applied: 0, error: '模型超时' }, added: 0,
    } satisfies RunNowResult)
    const w = mountPanel()
    await flushPromises()
    await w.find('[data-action="run-now"]').trigger('click')
    await flushPromises()
    await w.find('[data-action="confirm-run"]').trigger('click')
    await flushPromises()
    const notice = w.find('[data-run-notice]')
    expect(notice.classes()).toContain('is-error')
    expect(notice.text()).not.toContain('没有新的建议')
    w.unmount()
  })

  it('回收站标题在窄屏可换行（si-memgroup__title 允许折行）', async () => {
    const { readFileSync } = await import('node:fs')
    const { resolve } = await import('node:path')
    const src = readFileSync(resolve(__dirname, '../SelfImprovePanel.vue'), 'utf-8')
    const rule = src.slice(src.indexOf('.si-memgroup__title {'), src.indexOf('}', src.indexOf('.si-memgroup__title {')))
    expect(rule).toContain('flex-wrap: wrap')
  })

  it('点整张记忆卡片进入编辑，正在编辑时再点不冲掉草稿', async () => {
    memories.value = [mem({ id: 'm1', content: '旧的一句话' })]
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 0)

    // Clicking the card body (not the pencil) opens the inline editor.
    await w.find('[data-memory-id="m1"] .si-card__body').trigger('click')
    await flushPromises()
    const input = w.find('[data-memory-edit-input]')
    expect(input.exists()).toBe(true)
    await input.setValue('改了一半')

    // Clicking the same card again must keep the draft — re-entering the edit
    // would reset it to the stored sentence.
    await w.find('[data-memory-id="m1"]').trigger('click')
    await flushPromises()
    expect((w.find('[data-memory-edit-input]').element as HTMLTextAreaElement).value).toBe('改了一半')
  })

  it('点整张技能卡片打开 SKILL.md 查看器', async () => {
    skills.value = [skill({ name: 'clawbench-dev', description: '旧简介', path: '/data/self-improve/skills/p1/clawbench-dev/SKILL.md' })]
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 1)
    openFilePath.mockClear()
    await w.find('[data-skill="clawbench-dev"] .si-card__body').trigger('click')
    await flushPromises()
    expect(openFilePath).toHaveBeenCalledWith('/data/self-improve/skills/p1/clawbench-dev/SKILL.md', undefined, undefined, 'selfimprove')
  })

  it('点分组标题折叠 / 展开该组的列表', async () => {
    memories.value = [mem({ id: 'm1' }), mem({ id: 'g1', scope: 'global', project_id: 0, subject: '沟通偏好' })]
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 0)

    const globalGroup = w.find('[data-memory-scope="global"]')
    const toggle = globalGroup.find('.si-memgroup__toggle')
    expect(toggle.attributes('aria-expanded')).toBe('true')
    expect(globalGroup.find('ul').attributes('style') ?? '').not.toContain('display: none')

    await toggle.trigger('click')
    expect(toggle.attributes('aria-expanded')).toBe('false')
    expect(globalGroup.find('ul').attributes('style')).toContain('display: none')
    // The other group is untouched: collapsing one scope is not a global toggle.
    expect(w.find('[data-memory-scope="project"] ul').attributes('style') ?? '').not.toContain('display: none')

    await toggle.trigger('click')
    expect(globalGroup.find('ul').attributes('style') ?? '').not.toContain('display: none')
  })
})

// ── 视觉契约 ─────────────────────────────────────────────────────────────────
//
// The panel's cards used to be three stacked bands (subject / meta / a row of
// two text buttons), which is why the list read as flat strips. The row's
// actions are now icon-only buttons from the site-wide `.icon-btn` family
// (web/css/components.css), the destructive one wearing `.icon-btn--danger` —
// the same button language as the todo card and the workflow card — and the
// card's sentence gets a body slot of its own. jsdom has no CSS engine, so the
// shape is pinned by reading the source.
describe('SelfImprovePanel · 视觉契约', () => {
  async function panelSource(): Promise<string> {
    const { readFileSync } = await import('node:fs')
    const { resolve } = await import('node:path')
    return readFileSync(resolve(__dirname, '../SelfImprovePanel.vue'), 'utf-8')
  }

  it('每张卡片上的编辑 / 删除是纯图标按钮，且删除用共享的危险色', async () => {
    const src = await panelSource()
    // Both actions appear twice (memory tab + skill tab), and each of them
    // must be an icon-only button from the shared `.icon-btn` family — the
    // same one the todo card uses. Delete wears the shared `.icon-btn--danger`
    // (only the hover tint turns red, as on the todo card), not a local colour.
    expect(src.match(/class="icon-btn"\s*[^>]*data-action="edit-memory"/g) ?? []).toHaveLength(1)
    expect(src.match(/class="icon-btn icon-btn--danger"\s*[^>]*data-action="delete-(?:memory|skill)"/g) ?? []).toHaveLength(2)
    // 技能没有内联编辑：卡片上只有「打开」和「删除」
    expect(src).not.toContain('data-action="edit-skill"')
    expect(src).not.toContain('data-skill-desc-input')
    // No visible label left on them: the icon is the only thing in the button.
    expect(src).not.toMatch(/Pencil[^>]*\/>\s*\{\{ t\('selfImprove\.(?:memory|skill)\.edit'\)/)
    expect(src).not.toMatch(/Trash2[^>]*\/>\s*\{\{ t\('selfImprove\.(?:memory|skill)\.delete'\)/)
    // Icon-only buttons still have to name themselves for hover and for
    // screen readers — the title is the only explanation left.
    expect(src).toMatch(/:title="t\('selfImprove\.memory\.edit'\)"/)
    expect(src).toMatch(/:aria-label="t\('selfImprove\.memory\.delete'\)"/)
    // No local button shape may come back, and the bordered `.fbtn` pills are
    // gone from the cards entirely.
    expect(src).not.toContain('class="si-litebtn')
    expect(src).not.toMatch(/^\.icon-btn \{/m)
    expect(src).not.toMatch(/class="fbtn fbtn-icon/)
  })

  it('卡片正文有自己的槽位，整句不再被压成一行省略号', async () => {
    const src = await panelSource()
    expect(src).toContain('class="si-card__body"')
    // The old one-line slot is gone — it is what made every entry unreadable.
    expect(src).not.toContain('class="si-card__brief"')
  })

  it('计数条不再是又一块卡片（去掉底色与描边）', async () => {
    const src = await panelSource()
    const at = src.indexOf('.si-membar {')
    expect(at).toBeGreaterThan(-1)
    const rule = src.slice(at, src.indexOf('}', at))
    expect(rule).not.toMatch(/background:/)
    expect(rule).not.toMatch(/border:/)
  })

  it('回收站：恢复与清空也是纯图标按钮，清空用共享危险色', async () => {
    const src = await panelSource()
    // Restore is an icon-only button with no visible label on both deleted lists.
    expect(src.match(/class="icon-btn"\s*[^>]*data-action="restore-(?:memory|skill)"/g) ?? []).toHaveLength(2)
    // Clearing the whole deleted block is destructive: same shared danger button.
    expect(src.match(/class="icon-btn icon-btn--danger si-memgroup__clear"/g) ?? []).toHaveLength(2)
    expect(src).not.toMatch(/RotateCcw[^>]*\/>\s*\{\{ t\('selfImprove\.deleted\.restore'\)/)
    expect(src).not.toMatch(/Trash2[^>]*\/>\s*\{\{ t\('selfImprove\.deleted\.clear'\)/)
  })

  it('卡片底部是通栏细线隔开的 Footer，元信息靠左、操作靠右', async () => {
    const src = await panelSource()
    const at = src.indexOf('.si-card__foot {')
    expect(at).toBeGreaterThan(-1)
    const rule = src.slice(at, src.indexOf('}', at))
    expect(rule).toContain('border-top: 1px solid var(--border-color)')
    // The deleted rows get the same footer (line + right-aligned actions).
    expect(src.match(/class="si-card__foot"/g) ?? []).toHaveLength(4)
  })

  it('分组标题可折叠，并带一条把组头与列表分开的发丝线', async () => {
    const src = await panelSource()
    // Every group header (memory/skill scopes + both deleted sections) toggles.
    expect(src.match(/class="si-memgroup__toggle"/g) ?? []).toHaveLength(4)
    expect(src.match(/class="si-memgroup__rule"/g) ?? []).toHaveLength(4)
    // aria-expanded must reflect the state — a collapsed group that still says
    // "expanded" is a silent lie to a screen reader.
    expect(src.match(/:aria-expanded="!isCollapsed\(/g) ?? []).toHaveLength(4)
    // The list itself has to disappear with the toggle, not just the arrow.
    expect(src.match(/v-show="!isCollapsed\(/g) ?? []).toHaveLength(4)
  })

  it('页头标题用共享的标题字号，不是继承来的正文 15px', async () => {
    const { readFileSync } = await import('node:fs')
    const { resolve } = await import('node:path')
    const src = readFileSync(resolve(__dirname, '../SelfImprovePanel.vue'), 'utf-8')
    const at = src.indexOf('.si-breadcrumb {')
    expect(at).toBeGreaterThan(-1)
    const rule = src.slice(at, src.indexOf('}', at)).replace(/\/\*[\s\S]*?\*\//g, '')
    // Every other panel header title (.kb-title / .share-breadcrumb /
    // .forge-header-title / .settings-page__title) is --font-size-md + semibold.
    // Without a declaration this one inherited body's --font-size-xl (15px) and
    // read as a heading bigger than the headers of every other panel.
    expect(rule).toMatch(/font-size:\s*var\(--font-size-md\)/)
    expect(rule).toMatch(/font-weight:\s*var\(--font-weight-semibold\)/)
    expect(rule).not.toMatch(/--font-size-xl|--font-size-2xl/)
  })

  it('整张卡片可点进编辑，但正在编辑的那张不重置草稿', async () => {
    const src = await panelSource()
    expect(src).toMatch(/class="si-card si-card--click si-memory"/)
    expect(src).toMatch(/class="si-card si-card--click si-skill"/)
    // The guard lives in the handler so a second click on the card being
    // edited cannot wipe half-typed text.
    expect(src).toMatch(/function beginEditMemory\(m: MemoryEntry\): void \{\s*\n\s*if \(editingMemory\.value === m\.id\) return/)
    // The icon buttons and the editor must stop the click from bubbling back
    // into the card (otherwise "delete" would open the editor instead).
    for (const action of ['edit-memory', 'delete-memory', 'open-skill', 'delete-skill']) {
      expect(src).toMatch(new RegExp(`data-action="${action}"\\s*\\n\\s*@click\\.stop=`))
    }
  })

  it('整理进度：进度条在 header 里，接在 status 上；本轮细节留在正文', async () => {
    // The panel renders the progress block from the status aggregate's count
    // fields, and from `progress` while a pass is running. If any of them is
    // dropped from the binding the block silently reads 0 / 0.
    const src = await panelSource()
    expect(src).toMatch(/<WorkProgress/)
    expect(src).toMatch(/:pending="status\.pending \?\? 0"/)
    expect(src).toMatch(/:improved="status\.improved \?\? 0"/)
    expect(src).toMatch(/:counts-known="status\.countsKnown === true"/)
    expect(src).toMatch(/:progress="status\.progress \?\? null"/)
    // 进度条搬进 header：在 header 容器里、在页签之前。
    const headerAt = src.indexOf('class="list-header"')
    expect(headerAt).toBeGreaterThan(-1)
    expect(src.indexOf('<WorkProgress')).toBeGreaterThan(headerAt)
    expect(src.indexOf('<WorkProgress')).toBeLessThan(src.indexOf('class="si-tabs"'))
    // 本轮细节留在正文里（跑着时那行「本轮 3 / 12」）。
    expect(src).toMatch(/data-work-progress-pass/)
    expect(src).toMatch(/selfImprove\.progress\.passLine/)
  })

  it('计数读不到时进度块不显示（不拿 0 冒充「都整理完了」）', async () => {
    // countsKnown defaults to undefined in the fixture — the block must be
    // absent rather than showing "已整理 0 / 0".
    memories.value = [mem({ id: 'm1' })]
    const w = mountPanel()
    await flushPromises()
    expect(w.find('[data-work-progress]').exists()).toBe(false)
  })
})

// ── 记忆升降作用域 & 回收站样式 ────────────────────────────────────────────
describe('SelfImprovePanel · 改为全局级 / 改为项目级', () => {
  it('项目级卡片显示作用域胶囊「项目级」，点它调用 moveMemoryScope(id, global)', async () => {
    memories.value = [mem({ id: 'p1', scope: 'project' })]
    moveMemoryScope.mockResolvedValue(mem({ id: 'p1', scope: 'global' }))
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 0)
    const btn = w.find('[data-memory-id="p1"] [data-action="move-memory-scope"]')
    expect(btn.exists()).toBe(true)
    expect(btn.text()).toContain('项目级')
    await btn.trigger('click')
    await flushPromises()
    expect(moveMemoryScope).toHaveBeenCalledWith('p1', 'global')
  })

  it('全局级卡片显示作用域胶囊「全局级」，点它调用 moveMemoryScope(id, project)', async () => {
    memories.value = [mem({ id: 'g1', scope: 'global', project_id: 0, subject: '沟通偏好' })]
    moveMemoryScope.mockResolvedValue(mem({ id: 'g1', scope: 'project' }))
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 0)
    const btn = w.find('[data-memory-id="g1"] [data-action="move-memory-scope"]')
    expect(btn.exists()).toBe(true)
    expect(btn.text()).toContain('全局级')
    await btn.trigger('click')
    await flushPromises()
    expect(moveMemoryScope).toHaveBeenCalledWith('g1', 'project')
  })

  it('升降失败时给出失败原因（不静默）', async () => {
    memories.value = [mem({ id: 'p1', scope: 'project' })]
    moveMemoryScope.mockRejectedValue(new Error('conflict'))
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 0)
    await w.find('[data-memory-id="p1"] [data-action="move-memory-scope"]').trigger('click')
    await flushPromises()
    expect(toastShow).toHaveBeenCalledWith(expect.stringContaining('改为全局级失败'), expect.anything())
  })

  it('数量拆分：有全局记忆时显示「全局级 g 条 · 项目级 p 条」', async () => {
    memories.value = [
      mem({ id: 'g1', scope: 'global', project_id: 0, subject: '沟通偏好' }),
      mem({ id: 'p1', scope: 'project' }),
    ]
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 0)
    expect(w.text()).toContain('全局级 1 条 · 项目级 1 条')
  })
})

describe('SelfImprovePanel · 回收站样式区分（视觉契约）', () => {
  it('回收站卡片带 si-card--trash，容器是虚线斜纹的 si-trash', async () => {
    memories.value = [mem({ id: 'w1', status: 'deleted', archived_at: '2026-12-18T00:00:00Z', deleted_by: 'user' })]
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 0)
    const trash = w.find('[data-deleted-memories]')
    expect(trash.exists()).toBe(true)
    expect(trash.classes()).toContain('si-trash')
    expect(w.find('[data-deleted-id="w1"]').classes()).toContain('si-card--trash')
  })

  it('回收站容器虚线描边 + 斜纹底，卡片虚线 + 压暗 + 标题删除线', async () => {
    const { readFileSync } = await import('node:fs')
    const { resolve } = await import('node:path')
    const src = readFileSync(resolve(__dirname, '../SelfImprovePanel.vue'), 'utf-8')
    const trashRule = src.slice(src.indexOf('.si-trash {'), src.indexOf('}', src.indexOf('.si-trash {')))
    expect(trashRule).toMatch(/border:\s*1px dashed/)
    expect(trashRule).toMatch(/repeating-linear-gradient/)
    const cardRule = src.slice(src.indexOf('.si-card--trash {'), src.indexOf('}', src.indexOf('.si-card--trash {')))
    expect(cardRule).toMatch(/border-style:\s*dashed/)
    expect(cardRule).toMatch(/opacity/)
    const subjectRule = src.slice(
      src.indexOf('.si-card--trash .si-card__skill {'),
      src.indexOf('}', src.indexOf('.si-card--trash .si-card__skill {')),
    )
    expect(subjectRule).toMatch(/text-decoration:\s*line-through/)
  })
})

// ── 回收站卡片上的「彻底删除」按钮 ─────────────────────────────────────────
describe('SelfImprovePanel · 回收站单条彻底删除', () => {
  it('每条已删除的记忆都有一个删除图标按钮，点它先二次确认', async () => {
    memories.value = [
      mem({ id: 'w1', status: 'deleted', archived_at: '2026-12-18T00:00:00Z', deleted_by: 'user', subject: '要删的' }),
    ]
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 0)
    const btn = w.find('[data-deleted-id="w1"] [data-action="purge-memory"]')
    expect(btn.exists()).toBe(true)
    // 拒绝确认 → 什么都不做
    confirm.mockResolvedValueOnce(false)
    await btn.trigger('click')
    await flushPromises()
    expect(confirm).toHaveBeenCalled()
    expect(purgeDeletedMemory).not.toHaveBeenCalled()
    // 确认 → 调 purge，并把主题说出来
    confirm.mockResolvedValueOnce(true)
    await btn.trigger('click')
    await flushPromises()
    expect(purgeDeletedMemory).toHaveBeenCalledWith('w1')
    expect(confirm.mock.calls.at(-1)?.[0]).toContain('要删的')
  })

  it('每条已删除的技能也都有一个删除图标按钮，确认后调 purgeDeletedSkill', async () => {
    deletedSkills.value = [{
      name: 'old-skill', scope: 'project', projectId: 1,
      deletedAt: '2026-12-18T00:00:00Z', deletedBy: 'user', description: '旧做法',
    }]
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 1)
    const btn = w.find('[data-deleted-skill="old-skill"] [data-action="purge-skill"]')
    expect(btn.exists()).toBe(true)
    confirm.mockResolvedValueOnce(true)
    await btn.trigger('click')
    await flushPromises()
    expect(purgeDeletedSkill).toHaveBeenCalledWith('old-skill')
    expect(confirm.mock.calls.at(-1)?.[0]).toContain('old-skill')
  })

  it('彻底删除按钮是危险色的纯图标按钮（和恢复按钮同一档）', async () => {
    const { readFileSync } = await import('node:fs')
    const { resolve } = await import('node:path')
    const src = readFileSync(resolve(__dirname, '../SelfImprovePanel.vue'), 'utf-8')
    expect(src.match(/class="icon-btn icon-btn--danger"\s*[^>]*data-action="purge-(?:memory|skill)"/g) ?? []).toHaveLength(2)
    // 没有可见文字：图标是按钮里唯一的东西（title/aria-label 说明它）。
    expect(src).not.toMatch(/Trash2[^>]*\/>\s*\{\{ t\('selfImprove\.deleted\.purge'\)/)
    expect(src).toMatch(/:title="t\('selfImprove\.deleted\.purge'\)"/)
    expect(src).toMatch(/:aria-label="t\('selfImprove\.deleted\.purge'\)"/)
  })
})

describe('SelfImprovePanel · 排序方式切换', () => {
  it('记忆页签默认保持服务端顺序，切「最近添加」后新建的排到最前面', async () => {
    memories.value = [
      mem({ id: 'old', subject: '旧条目', created_at: '2026-01-01T00:00:00Z' }),
      mem({ id: 'new', subject: '新条目', created_at: '2026-12-20T00:00:00Z' }),
    ]
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 0)

    const order = () => w.findAll('[data-memory-id]').map((el) => el.attributes('data-memory-id'))
    expect(order()).toEqual(['old', 'new'])

    await w.find('[data-memory-sort="recent"]').trigger('click')
    await flushPromises()
    expect(order()).toEqual(['new', 'old'])
    // 切回默认顺序要还原（不是一次性排序）。
    await w.find('[data-memory-sort="default"]').trigger('click')
    await flushPromises()
    expect(order()).toEqual(['old', 'new'])
  })

  it('排序只在分组内生效，全局组仍在前', async () => {
    memories.value = [
      mem({ id: 'p-old', scope: 'project', created_at: '2026-01-01T00:00:00Z' }),
      mem({ id: 'g-new', scope: 'global', project_id: 0, created_at: '2026-12-20T00:00:00Z' }),
      mem({ id: 'p-new', scope: 'project', created_at: '2026-12-10T00:00:00Z' }),
    ]
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 0)
    await w.find('[data-memory-sort="recent"]').trigger('click')
    await flushPromises()

    expect(w.findAll('[data-memory-scope]').map((g) => g.attributes('data-memory-scope')))
      .toEqual(['global', 'project'])
    expect(w.findAll('[data-memory-id]').map((el) => el.attributes('data-memory-id')))
      .toEqual(['g-new', 'p-new', 'p-old'])
  })

  it('技能页签也有排序切换，按 SKILL.md 的改动时间排', async () => {
    skills.value = [
      skill({ name: 'older', updatedAt: '2026-01-01T00:00:00Z' }),
      skill({ name: 'newer', updatedAt: '2026-12-20T00:00:00Z' }),
    ]
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 1)

    const order = () => w.findAll('[data-skill]').map((el) => el.attributes('data-skill'))
    expect(order()).toEqual(['older', 'newer'])

    await w.find('[data-skill-sort="recent"]').trigger('click')
    await flushPromises()
    expect(order()).toEqual(['newer', 'older'])
  })

  it('两个页签的排序状态各自独立', async () => {
    memories.value = [mem({ id: 'm1' })]
    skills.value = [skill({ name: 's1' })]
    const w = mountPanel()
    await flushPromises()
    await tabNext(w, 0)
    await w.find('[data-memory-sort="recent"]').trigger('click')
    await flushPromises()
    await tabNext(w, 1)

    expect(w.find('[data-skill-sort="recent"]').classes()).not.toContain('active')
    expect(w.find('[data-skill-sort="default"]').classes()).toContain('active')
  })
})
