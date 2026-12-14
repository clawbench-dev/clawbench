import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { h, ref } from 'vue'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'
import type { SkillHistory, VersionDetail } from '@/plugins/selfimprove/types'

/**
 * 技能历史弹窗：版本时间线、diff / 全文切换、退回。
 *
 * 这两个用例原来长在 SelfImprovePanel 里（那时历史还是内联展开的时间线）。
 * 技能历史挪进弹窗之后它们跟着搬过来：测的东西没变，只是组件变了一个。
 */

vi.mock('lucide-vue-next', () => {
  const stub = (name: string) => ({ name, props: ['size'], render: () => h('span') })
  return Object.fromEntries(
    ['ChevronDown', 'Folder', 'Globe', 'LoaderCircle', 'RotateCcw', 'X', 'AlertTriangle']
      .map((n) => [n, stub(n)]),
  )
})

const fetchedHistory = ref<SkillHistory[]>([])
const fetchHistory = vi.fn()
const fetchVersion = vi.fn()
const revertSkill = vi.fn().mockResolvedValue(undefined)

vi.mock('@/plugins/selfimprove/store', () => ({
  fetchHistory: () => fetchHistory(),
  fetchVersion: (...a: unknown[]) => fetchVersion(...a),
  revertSkill: (...a: unknown[]) => revertSkill(...a),
}))

const toastShow = vi.fn()
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: toastShow }) }))
const confirm = vi.fn().mockResolvedValue(true)
vi.mock('@/composables/useDialog', () => ({ useDialog: () => ({ confirm }) }))
vi.mock('@/utils/appLog', () => ({ appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() } }))

vi.mock('@/components/common/ModalDialog.vue', () => ({
  default: {
    name: 'ModalDialog',
    props: ['open', 'title', 'zIndex', 'size'],
    emits: ['close'],
    template: '<div v-if="open" class="modal"><slot /></div>',
  },
}))
vi.mock('@/components/common/PanelSkeleton.vue', () => ({
  default: { name: 'PanelSkeleton', template: '<div class="skeleton" />' },
}))

import SkillHistoryDialog from '../SkillHistoryDialog.vue'

const i18n = createI18n({ legacy: false, locale: 'zh', messages: { zh, en } })

function skillHistory(over: Partial<SkillHistory> = {}): SkillHistory {
  return {
    name: 'clawbench-dev', scope: 'project', projectId: 1, path: '/p', latestAt: '2026-12-14T03:12:00Z',
    versions: [
      { id: 'v2', at: '2026-12-14T03:12:00Z', summary: '补了测试规则', kind: 'apply' },
      { id: 'v1', at: '2026-12-11T02:40:00Z', summary: '最初创建', kind: 'apply' },
    ],
    ...over,
  }
}

function mountDialog(skill = 'clawbench-dev', enabled = true) {
  return mount(SkillHistoryDialog, {
    props: { open: true, skill, enabled },
    global: { plugins: [i18n], stubs: { teleport: true } },
  })
}

beforeEach(() => {
  vi.clearAllMocks()
  fetchedHistory.value = [skillHistory()]
  fetchHistory.mockImplementation(() => Promise.resolve(fetchedHistory.value))
  confirm.mockResolvedValue(true)
})

describe('SkillHistoryDialog', () => {
  it('渲染 diff 行（add/del/ctx 各自 class），头部有「退回上一版」', async () => {
    const detail: VersionDetail = {
      version: fetchedHistory.value[0].versions[0],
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

    const w = mountDialog()
    await flushPromises()

    // 过去版本 ⇒ 头部有「退回上一版」。
    expect(w.find('[data-action="revert-latest"]').exists()).toBe(true)
    expect(w.text()).toContain('每次改动都会自动存一版')

    await w.find('[data-version-id="v2"] .sh-row__head').trigger('click')
    await flushPromises()
    expect(fetchVersion).toHaveBeenCalledWith('clawbench-dev', 'v2')

    const diffLines = w.findAll('.diff-line')
    expect(diffLines.map((d) => d.classes().join(' '))).toEqual([
      expect.stringContaining('diff-line--ctx'),
      expect.stringContaining('diff-line--add'),
      expect.stringContaining('diff-line--del'),
    ])
    expect(w.text()).toContain('这一版多出来的')
  })

  it('没有上一版时直接显示全文并说明是最早一版', async () => {
    fetchedHistory.value = [skillHistory({
      name: 'x', scope: 'global', projectId: 0,
      versions: [{ id: 'v1', at: '2026-12-14T00:00:00Z', summary: '最初创建', kind: 'apply' }],
    })]
    fetchVersion.mockResolvedValue({
      version: fetchedHistory.value[0].versions[0],
      content: '只有这一版的内容',
      previousContent: '',
      previousVersion: null,
      diff: [],
    } satisfies VersionDetail)

    const w = mountDialog('x')
    await flushPromises()
    expect(w.find('[data-action="revert-latest"]').exists()).toBe(false)

    await w.find('[data-version-id="v1"] .sh-row__head').trigger('click')
    await flushPromises()
    expect(w.text()).toContain('最早的一版')
    expect(w.find('.sh-diff.is-plain').text()).toContain('只有这一版的内容')
  })

  it('退回要二次确认，成功后通知父组件并关闭', async () => {
    fetchVersion.mockResolvedValue({
      version: fetchedHistory.value[0].versions[0],
      content: '全文', previousContent: '旧全文',
      previousVersion: { id: 'v1', at: '2026-12-11T02:40:00Z' },
      diff: [],
    } satisfies VersionDetail)

    const w = mountDialog()
    await flushPromises()
    await w.find('[data-action="revert-latest"]').trigger('click')
    await flushPromises()

    expect(confirm).toHaveBeenCalled()
    expect(revertSkill).toHaveBeenCalledWith('clawbench-dev', 'v1')
    expect(w.emitted('reverted')).toBeTruthy()
    expect(w.emitted('close')).toBeTruthy()
  })

  it('退回失败时留在弹窗里说原因', async () => {
    revertSkill.mockRejectedValueOnce(new Error('版本已清理'))
    fetchVersion.mockResolvedValue({
      version: fetchedHistory.value[0].versions[0],
      content: '全文', previousContent: '旧全文',
      previousVersion: { id: 'v1', at: '2026-12-11T02:40:00Z' },
      diff: [],
    } satisfies VersionDetail)

    const w = mountDialog()
    await flushPromises()
    await w.find('[data-action="revert-latest"]').trigger('click')
    await flushPromises()

    expect(w.find('[data-revert-error]').text()).toContain('版本已清理')
  })

  it('技能没有历史记录时给出空态', async () => {
    fetchedHistory.value = []
    const w = mountDialog()
    await flushPromises()
    expect(w.text()).toContain('没有')
    expect(w.find('[data-version-id]').exists()).toBe(false)
  })
})
