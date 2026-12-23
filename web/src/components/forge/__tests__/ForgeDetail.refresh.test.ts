import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { ref, nextTick } from 'vue'

/**
 * The refresh button in the issue/PR drill-down header.
 *
 * Its contract is "re-read in place": the page that is already on screen must
 * stay while the request is in flight (a refresh is not a navigation), an
 * expanded CI section must follow, and a failed refresh must not blank what
 * the reader was looking at.
 */

const mockDetail = {
  item: ref<unknown>(null),
  comments: ref<unknown[]>([]),
  loading: ref(false),
  loadingComments: ref(false),
  refreshing: ref(false),
  error: ref<unknown>(null),
  hasMoreComments: ref(false),
  open: vi.fn(),
  loadOlderComments: vi.fn(),
  refresh: vi.fn(),
  close: vi.fn(),
}

const mockItemPipelines = {
  pipelines: ref<unknown[]>([]),
  loading: ref(false),
  error: ref<unknown>(null),
  loaded: ref(false),
  load: vi.fn(),
  reset: vi.fn(),
}

vi.mock('@/composables/useForge', () => ({
  useForgeDetail: () => mockDetail,
  useForgeItemPipelines: () => mockItemPipelines,
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key,
      locale: ref('zh'),
    }),
  }
})

vi.mock('lucide-vue-next', () => {
  const stub = (name: string) => ({ name, template: `<svg data-icon="${name}" />` })
  return {
    ChevronLeft: stub('ChevronLeft'),
    ChevronRight: stub('ChevronRight'),
    ExternalLink: stub('ExternalLink'),
    MessageSquare: stub('MessageSquare'),
    AlertCircle: stub('AlertCircle'),
    Activity: stub('Activity'),
    Languages: stub('Languages'),
    RefreshCw: stub('RefreshCw'),
  }
})

vi.mock('@/composables/useMarkdownRenderer', () => ({
  renderMarkdownHtml: (md: string) => `<p>${md}</p>`,
}))

const apiPost = vi.fn()
vi.mock('@/utils/api', () => ({
  apiPost: (...args: unknown[]) => apiPost(...args),
}))

const toastShow = vi.hoisted(() => vi.fn())
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: toastShow }) }))

vi.mock('@/composables/useFilePathAnnotation', () => ({
  registerWorktreeCacheClearter: () => {},
  useFilePathAnnotation: () => ({
    verifyFilePaths: vi.fn(),
    openFilePath: vi.fn(),
    readLineTargetFromEl: () => null,
  }),
}))
vi.mock('@/composables/useCommitHashAnnotation', () => ({ verifyCommitHashes: vi.fn() }))
vi.mock('@/composables/useCodeLinkPreview', () => ({
  useCodeLinkPreview: () => ({ enabled: ref(false) }),
  handleVerifiedFilePathClick: vi.fn(),
}))
vi.mock('@/composables/useLocalhostAnnotation', () => ({
  useLocalhostUrlClickHandler: () => ({ handleLocalhostUrlClick: vi.fn() }),
}))
vi.mock('@/composables/useCodeBlockHeader', () => ({
  handleCodeBlockClick: vi.fn(),
  handleTableBlockClick: vi.fn(),
}))
vi.mock('@/composables/useDoubleClickCopy', () => ({ useDoubleClickCopy: () => ({ handleDblClick: vi.fn() }) }))
vi.mock('@/composables/useQuoteQuestion', () => ({ useQuoteQuestion: () => ({}) }))
vi.mock('@/utils/quoteQuestionUtils', () => ({ getQuoteSource: () => '' }))
vi.mock('@/components/common/LoadingIndicator.vue', () => ({
  default: { name: 'LoadingIndicator', template: '<div class="loading-stub" />' },
}))
vi.mock('@/components/common/PopupMenu.vue', () => ({
  default: {
    name: 'PopupMenu',
    props: ['show', 'targetElement', 'menuItemsCount'],
    template: '<div class="popup-stub" v-if="show"><slot /></div>',
  },
}))
vi.mock('@/components/file/CodeLinkPreview.vue', () => ({
  default: { name: 'CodeLinkPreview', template: '<div class="code-preview-stub" />' },
}))
vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

import ForgeDetail from '@/components/forge/ForgeDetail.vue'

function item(overrides: Record<string, unknown> = {}) {
  return {
    platform: 'github', host: 'github.com', owner: 'acme', repo: 'widgets',
    type: 'pr', number: 455, title: 'Fix the thing', body: '',
    state: 'open', author: 'octocat', commentCount: 0,
    url: 'https://github.com/acme/widgets/pull/455',
    createdAt: '2026-09-14T10:00:00Z', updatedAt: '2026-09-14T11:00:00Z',
    slug: 'acme/widgets', sourceBranch: 'feat/x',
    ...overrides,
  }
}

function mountDetail() {
  return mount(ForgeDetail, { props: { type: 'pr', number: 455 } })
}

function refreshBtn(w: ReturnType<typeof mountDetail>) {
  return w.findAll('.forge-detail-actions button')
    .find((b) => b.attributes('title') === 'common.refresh')
}

describe('ForgeDetail refresh', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockDetail.item.value = null
    mockDetail.comments.value = []
    mockDetail.loading.value = false
    mockDetail.refreshing.value = false
    mockDetail.refresh.mockResolvedValue(true)
    mockItemPipelines.loaded.value = false
  })

  it('refreshes in place, not by reopening', async () => {
    mockDetail.item.value = item()
    const w = mountDetail()
    await nextTick()

    const btn = refreshBtn(w)
    expect(btn).toBeTruthy()
    await btn!.trigger('click')
    await nextTick()

    expect(mockDetail.refresh).toHaveBeenCalledTimes(1)
    // open() blanks the item behind a skeleton; refresh must stay in place.
    expect(mockDetail.open).toHaveBeenCalledTimes(1)
  })

  it('retries the initial load when nothing is on screen', async () => {
    // The load failed: item is null, so the only useful action is to re-open.
    mockDetail.error.value = null
    const w = mountDetail()
    await nextTick()

    await refreshBtn(w)!.trigger('click')
    await nextTick()

    expect(mockDetail.open).toHaveBeenCalledTimes(2)
    expect(mockDetail.refresh).not.toHaveBeenCalled()
  })

  it('reports a failed refresh without blanking the page', async () => {
    mockDetail.item.value = item()
    mockDetail.refresh.mockResolvedValue(false)
    const w = mountDetail()
    await nextTick()

    await refreshBtn(w)!.trigger('click')
    await nextTick()

    expect(toastShow).toHaveBeenCalledWith('forge.detail.refreshFailed', { type: 'error', icon: 'warning' })
    // The issue is still on screen.
    expect(w.find('.forge-detail-title').text()).toBe('Fix the thing')
  })

  it('spins and disables while a refresh is in flight', async () => {
    mockDetail.item.value = item()
    mockDetail.refreshing.value = true
    const w = mountDetail()
    await nextTick()

    const btn = refreshBtn(w)!
    expect(btn.classes()).toContain('refresh-spin--active')
    expect(btn.attributes('disabled')).toBeDefined()

    await btn.trigger('click')
    expect(mockDetail.refresh).not.toHaveBeenCalled()
  })

  it('refreshes an already-expanded CI section too', async () => {
    mockDetail.item.value = item()
    const w = mountDetail()
    await nextTick()

    // Expand CI: the first load happens here (lazy).
    await w.find('.forge-item-ci-header').trigger('click')
    await nextTick()
    expect(mockItemPipelines.load).toHaveBeenCalledTimes(1)

    await refreshBtn(w)!.trigger('click')
    await nextTick()

    // force=true so the cached run list is re-requested.
    expect(mockItemPipelines.load).toHaveBeenLastCalledWith('pr', 455, true)
  })
})
