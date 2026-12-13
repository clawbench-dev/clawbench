import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { h, reactive, ref } from 'vue'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'
import { DEFAULT_STATUS } from '@/plugins/selfimprove/store'
import type {
  ApplyResult, SelfImproveStatus, SkillHistory, Suggestion, VersionDetail,
} from '@/plugins/selfimprove/types'

// ── Mocks ─────────────────────────────────────────────────────────────────────

// Minimal lucide stubs: the panel imports many icons and the repo's lucide mock
// is per-file.
vi.mock('lucide-vue-next', () => {
  const stub = (name: string) => ({ name, props: ['size'], render: () => h('span', { class: `icon-${name}` }) })
  const names = [
    'Sparkles', 'Check', 'X', 'CheckCircle2', 'Inbox', 'Trash2', 'Undo2', 'History',
    'ChevronDown', 'Folder', 'Globe', 'RotateCcw', 'LoaderCircle', 'UploadCloud',
    'AlertCircle', 'Clock', 'RefreshCw', 'RotateCw', 'CheckCircle2',
  ]
  return Object.fromEntries(names.map(n => [n, stub(n)]))
})

const status = ref<SelfImproveStatus>({ ...DEFAULT_STATUS })

const pendingItems = ref<Suggestion[]>([])
const agreedItems = ref<Suggestion[]>([])
const rejectedItems = ref<Suggestion[]>([])
const history = ref<SkillHistory[]>([])

const decideSuggestion = vi.fn().mockResolvedValue(undefined)
const applyAgreed = vi.fn()
const fetchVersion = vi.fn()
const revertSkill = vi.fn().mockResolvedValue(undefined)
const setSelfImproveProjectRoot = vi.fn()

vi.mock('@/plugins/selfimprove/store', async () => {
  const { DEFAULT_STATUS } = await import('@/plugins/selfimprove/store')
  return {
    DEFAULT_STATUS,
    useSelfImprove: () => ({ status, statusLoaded: ref(true), pending: ref(status.value.pending), refreshStatus: vi.fn() }),
    refreshStatus: vi.fn(),
    fetchSuggestions: (s: string) => {
      if (s === 'pending') return Promise.resolve(pendingItems.value)
      if (s === 'agreed') return Promise.resolve(agreedItems.value)
      return Promise.resolve(rejectedItems.value)
    },
    fetchHistory: () => Promise.resolve(history.value),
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

// ── Fixtures ──────────────────────────────────────────────────────────────────

function sug(over: Partial<Suggestion>): Suggestion {
  return {
    id: 's1', projectId: 1, scope: 'project', skill: 'clawbench-dev', section: '测试',
    problem: '没写测试文件放哪', desired: '补一条', evidence: '12/13 你说过两次',
    confidence: 'fact', status: 'pending', createdAt: '2026-12-14T03:12:00Z', ...over,
  }
}

const i18n = createI18n({ legacy: false, locale: 'zh', messages: { zh, en } })

function mountPanel() {
  return mount(SelfImprovePanel, { props: { active: true }, global: { plugins: [i18n] } })
}

beforeEach(() => {
  vi.clearAllMocks()
  status.value = { ...DEFAULT_STATUS, enabled: true, pending: 2, agreed: 1, rejected: 1 }
  pendingItems.value = [sug({ id: 'p1' }), sug({ id: 'p2', confidence: 'guess' })]
  agreedItems.value = [sug({ id: 'a1', status: 'agreed' })]
  rejectedItems.value = [sug({ id: 'r1', status: 'rejected', rejectReason: '没有证据' })]
  history.value = []
})

// ── Tests ─────────────────────────────────────────────────────────────────────

describe('SelfImprovePanel', () => {
  it('四个胶囊显示 status 接口的计数', async () => {
    const w = mountPanel()
    await flushPromises()
    const tabs = w.findAll('[role="tab"]').map(t => t.text())
    expect(tabs[0]).toContain('待审 2')
    expect(tabs[1]).toContain('已同意 1')
    expect(tabs[2]).toContain('已拒绝 1')
    expect(tabs[3]).toBe('历史')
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

  it('历史 tab 渲染 diff 行（add/del/ctx 各自 class）', async () => {
    history.value = [{
      name: 'clawbench-dev', scope: 'project', projectId: 1, path: '/p', latestAt: '2026-12-14T03:12:00Z',
      versions: [
        { id: 'v2', at: '2026-12-14T03:12:00Z', summary: '补了测试规则', kind: 'apply', current: true },
        { id: 'v1', at: '2026-12-11T02:40:00Z', summary: '最初创建', kind: 'apply' },
      ],
    }]
    const detail: VersionDetail = {
      version: history.value[0].versions[0],
      content: '全文',
      previousContent: '旧全文',
      previousVersion: { id: 'v1', at: '2026-12-11T02:40:00Z' },
      diff: [
        { type: 'ctx', text: '上下文' },
        { type: 'add', text: '新增的行' },
        { type: 'del', text: '删掉的行' },
      ],
    }
    fetchVersion.mockResolvedValue(detail)

    const w = mountPanel()
    await flushPromises()
    await w.findAll('[role="tab"]')[3].trigger('click')
    await flushPromises()

    // Group header offers "退回上一版" (there is a previous version).
    expect(w.find('[data-action="revert-latest"]').exists()).toBe(true)
    // The retention footnote is always present.
    expect(w.text()).toContain('历史只保留最近 30 天')

    await w.find('[data-version-id="v2"] .si-timeline__line').trigger('click')
    await flushPromises()
    expect(fetchVersion).toHaveBeenCalledWith('clawbench-dev', 'v2')

    const diffLines = w.findAll('.diff-line')
    expect(diffLines.map(d => d.classes().join(' '))).toEqual([
      expect.stringContaining('diff-line--ctx'),
      expect.stringContaining('diff-line--add'),
      expect.stringContaining('diff-line--del'),
    ])
    expect(w.text()).toContain('这一版多出来的')
  })

  it('没有上一版时直接显示全文并说明是最早一版', async () => {
    history.value = [{
      name: 'x', scope: 'global', projectId: 0, path: '/x', latestAt: '2026-12-14T00:00:00Z',
      versions: [{ id: 'v1', at: '2026-12-14T00:00:00Z', summary: '最初创建', kind: 'apply', current: true }],
    }]
    fetchVersion.mockResolvedValue({
      version: history.value[0].versions[0],
      content: '只有这一版的内容',
      previousContent: '',
      previousVersion: null,
      diff: [],
    } satisfies VersionDetail)

    const w = mountPanel()
    await flushPromises()
    await w.findAll('[role="tab"]')[3].trigger('click')
    await flushPromises()
    // No previous version ⇒ no "退回上一版" in the header.
    expect(w.find('[data-action="revert-latest"]').exists()).toBe(false)

    await w.find('[data-version-id="v1"] .si-timeline__line').trigger('click')
    await flushPromises()
    expect(w.text()).toContain('最早的一版')
    expect(w.find('.si-diff.is-plain').text()).toContain('只有这一版的内容')
  })

  it('未开启时显示提示与「去设置」，点击发 open-settings', async () => {
    status.value = { ...DEFAULT_STATUS, enabled: false }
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
      ...DEFAULT_STATUS, enabled: true,
      lastRun: { status: 'failed', suggestions: 0, applied: 0, error: '模型超时', at: '2026-12-14T03:12:00Z' },
    }
    const w = mountPanel()
    await flushPromises()
    const line = w.find('[data-last-run-status="failed"]')
    expect(line.exists()).toBe(true)
    expect(line.text()).toContain('模型超时')
  })
})
