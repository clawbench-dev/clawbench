import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { h, ref, nextTick } from 'vue'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'
import type { MemoryEntry, MemoryHistoryGroup } from '@/plugins/selfimprove/types'

/**
 * 记忆历史弹窗：列表分组、选中版本显示条目、回退调用与结果。
 *
 * v1 只有「整份回退」，所以这里钉的是：回退前必须先确认（说明整份替换）、
 * 失败要就地显示原因且不关弹窗、成功要通知父组件刷新。
 */

vi.mock('lucide-vue-next', () => {
  const stub = (name: string) => ({ name, props: ['size'], render: () => h('span') })
  return Object.fromEntries(
    ['ChevronDown', 'Folder', 'Globe', 'LoaderCircle', 'RotateCcw', 'X', 'AlertTriangle']
      .map((n) => [n, stub(n)]),
  )
})

const fetchedHistory = ref<MemoryHistoryGroup[]>([])
const snapshotEntries = ref<MemoryEntry[]>([])
const fetchMemoryHistory = vi.fn()
const fetchMemorySnapshot = vi.fn()
const revertMemory = vi.fn()

vi.mock('@/plugins/selfimprove/store', () => ({
  fetchMemoryHistory: () => fetchMemoryHistory(),
  fetchMemorySnapshot: (...a: unknown[]) => fetchMemorySnapshot(...a),
  revertMemory: (...a: unknown[]) => revertMemory(...a),
}))

const toastShow = vi.fn()
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: toastShow }) }))
const confirm = vi.fn().mockResolvedValue(true)
vi.mock('@/composables/useDialog', () => ({ useDialog: () => ({ confirm }) }))
vi.mock('@/utils/appLog', () => ({ appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() } }))

// The shell is teleported to <body>; stub it to render inline so the test can
// find content without touching document.body.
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

import MemoryHistoryDialog from '../MemoryHistoryDialog.vue'

const i18n = createI18n({ legacy: false, locale: 'zh', messages: { zh, en } })

function entry(over: Partial<MemoryEntry>): MemoryEntry {
  return {
    id: 'm1', scope: 'project', kind: 'fact', subject: '产物目录', content: '输出到 .clawbench-web',
    sources: [], confidence: 'fact', status: 'applied', version: 1, confirmed_count: 0,
    created_at: '2026-12-14T03:10:00Z', updated_at: '2026-12-14T03:10:00Z', ...over,
  }
}

function history(): MemoryHistoryGroup[] {
  return [
    {
      scope: 'global', projectId: 0,
      versions: [
        // No `current` on the wire (server contract); the newest is the live one.
        { id: 'g2', at: '2026-12-20T03:10:00Z', summary: '3 条', kind: 'snapshot' },
        { id: 'g1', at: '2026-12-14T03:10:00Z', summary: '2 条', kind: 'snapshot' },
      ],
    },
    {
      scope: 'project', projectId: 1,
      versions: [{ id: 'p1', at: '2026-12-15T03:10:00Z', summary: '1 条', kind: 'snapshot' }],
    },
  ]
}

function mountDialog(open = true) {
  return mount(MemoryHistoryDialog, { props: { open }, global: { plugins: [i18n] } })
}

beforeEach(() => {
  vi.clearAllMocks()
  fetchedHistory.value = history()
  snapshotEntries.value = [entry({ id: 'e1', subject: '沟通偏好', content: '先给结论' })]
  fetchMemoryHistory.mockImplementation(() => Promise.resolve(fetchedHistory.value))
  fetchMemorySnapshot.mockImplementation(() => Promise.resolve(snapshotEntries.value))
  // mockReset, not just clearAllMocks: an unresolved Once queue from another
  // case would leak into this one.
  revertMemory.mockReset()
  revertMemory.mockResolvedValue(undefined)
  confirm.mockReset()
  confirm.mockResolvedValue(true)
})

describe('MemoryHistoryDialog', () => {
  it('两组列出快照；服务端不标 current 时把每组最新一版当当前版本', async () => {
    const w = mountDialog()
    await flushPromises()

    const groups = w.findAll('[data-history-scope]')
    expect(groups.map((g) => g.attributes('data-history-scope'))).toEqual(['global', 'project'])

    const g2 = w.find('[data-version-id="g2"]')
    expect(g2.text()).toContain('3 条')
    expect(g2.text()).toContain('当前')
    expect(w.find('[data-version-id="g1"]').text()).not.toContain('当前')
    expect(w.find('[data-version-id="p1"]').attributes('data-version-scope')).toBe('project')
  })

  it('点一行展开该版本的条目（只读，一行一条）', async () => {
    const w = mountDialog()
    await flushPromises()

    await w.find('[data-version-id="g1"] .mh-row__head').trigger('click')
    await flushPromises()

    expect(fetchMemorySnapshot).toHaveBeenCalledWith('g1', 'global')
    const rows = w.findAll('[data-preview-id]')
    expect(rows).toHaveLength(1)
    expect(rows[0].text()).toContain('沟通偏好')
    expect(rows[0].text()).toContain('先给结论')
    // Read-only: no inputs in the preview.
    expect(w.find('[data-preview-id] input').exists()).toBe(false)
  })

  it('再点一次收起，不发第二个请求', async () => {
    const w = mountDialog()
    await flushPromises()
    await w.find('[data-version-id="g1"] .mh-row__head').trigger('click')
    await flushPromises()
    await w.find('[data-version-id="g1"] .mh-row__head').trigger('click')
    await flushPromises()
    expect(fetchMemorySnapshot).toHaveBeenCalledTimes(1)
    expect(w.find('[data-preview-id]').exists()).toBe(false)
  })

  it('回退：先二次确认，成功后 toast 并通知父组件', async () => {
    const w = mountDialog()
    await flushPromises()

    await w.find('[data-version-id="g1"] [data-action="revert-memory"]').trigger('click')
    console.log('POST', confirm.mock.calls.length, revertMemory.mock.calls.length)
    await new Promise((r) => setTimeout(r, 0))
    await flushPromises()
    console.log('POST2', confirm.mock.calls.length, revertMemory.mock.calls.length)

    expect(confirm).toHaveBeenCalledTimes(1)
    // The confirmation must say it replaces the WHOLE scope.
    expect(confirm.mock.calls[0][0]).toContain('整份替换')
    // Whole-scope, with the entry count in the confirmation.
    expect(confirm.mock.calls[0][0]).toContain('共 2 条')
    expect(revertMemory).toHaveBeenCalledWith('global', 'g1')
    expect(toastShow).toHaveBeenCalled()
    expect(w.emitted('reverted')).toHaveLength(1)
    // The component does NOT close itself: `open` is the parent's prop, so a
    // self-emitted `close` would fight the parent's state. The parent listens to
    // `reverted` and closes there (SelfImprovePanel wires both).
    expect(w.find('[data-history-scope]').exists()).toBe(true)
  })

  it('取消确认就不回退', async () => {
    confirm.mockResolvedValueOnce(false)
    const w = mountDialog()
    await flushPromises()
    await w.find('[data-version-id="g1"] [data-action="revert-memory"]').trigger('click')
    await flushPromises()
    expect(revertMemory).not.toHaveBeenCalled()
    expect(w.emitted('close')).toBeUndefined()
  })

  it('当前版本不给回退按钮', async () => {
    const w = mountDialog()
    await flushPromises()
    const btn = w.find('[data-version-id="g2"] [data-action="revert-memory"]')
    expect(btn.attributes('disabled')).toBeDefined()
  })

  it('回退失败（404/409）就地显示原因、不关闭弹窗', async () => {
    // The fixture marks each project snapshot as current; a current row offers
    // no revert, so make this one a past snapshot first.
    fetchedHistory.value = history().map((g) => ({
      ...g,
      versions: g.versions.map((v) => ({ ...v, current: false })),
    }))
    // `mockImplementationOnce`, NOT `mockRejectedValueOnce`: the latter leaves a
    // parent promise that vitest reports as pending, and the un-awaited
    // rejection then surfaces as an unhandled rejection at the wrong test.
    revertMemory.mockImplementationOnce(() => Promise.reject(new Error('快照已被清理')))
    const w = mountDialog()
    await flushPromises()

    await w.find('[data-version-id="p1"] [data-action="revert-memory"]').trigger('click')
    await new Promise((r) => setTimeout(r, 0))
    await flushPromises()

    expect(w.find('[data-revert-error]').text()).toContain('快照已被清理')
    expect(w.emitted('close')).toBeUndefined()
    expect(w.emitted('reverted')).toBeUndefined()
  })

  it('列表加载失败显示原因，不渲染分组', async () => {
    fetchMemoryHistory.mockRejectedValueOnce(new Error('接口不存在'))
    const w = mountDialog()
    await flushPromises()
    expect(w.find('.mh-error').text()).toContain('接口不存在')
    expect(w.find('[data-history-scope]').exists()).toBe(false)
  })

  it('打开时才拉历史，关闭时不拉', async () => {
    const w = mountDialog(false)
    await flushPromises()
    expect(fetchMemoryHistory).not.toHaveBeenCalled()

    await w.setProps({ open: true })
    await nextTick()
    await flushPromises()
    expect(fetchMemoryHistory).toHaveBeenCalledTimes(1)

    // Reopening reloads: the list may have changed while the dialog was away.
    await w.setProps({ open: false })
    await w.setProps({ open: true })
    await flushPromises()
    expect(fetchMemoryHistory).toHaveBeenCalledTimes(2)
  })
})
