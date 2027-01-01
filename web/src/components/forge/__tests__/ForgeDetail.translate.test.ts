import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { ref, nextTick } from 'vue'

/**
 * Translation of an issue/PR body and its comments.
 *
 * The point of these tests is that the translation is a per-text operation:
 * the body is translated once when a language is picked, and each comment only
 * when its own button is pressed — translating a whole thread up front would
 * spend a model call per reply.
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

vi.mock('@/composables/useForge', () => ({
  useForgeDetail: () => mockDetail,
  useForgeItemPipelines: () => ({
    pipelines: ref([]),
    loading: ref(false),
    error: ref(null),
    loaded: ref(false),
    load: vi.fn(),
    reset: vi.fn(),
  }),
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
  // Echo the markdown so the test can tell which text is on screen.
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

function comment(overrides: Record<string, unknown> = {}) {
  return {
    id: 1, author: 'alice', body: 'Comment text',
    createdAt: '2026-09-14T12:00:00Z', url: 'https://github.com/acme/widgets/pull/455#issuecomment-1',
    ...overrides,
  }
}

function mountDetail() {
  return mount(ForgeDetail, { props: { type: 'pr', number: 455 } })
}

describe('ForgeDetail translation', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockDetail.item.value = null
    mockDetail.comments.value = []
    mockDetail.loading.value = false
    apiPost.mockReset()
  })

  it('translates the title and body, then switches both back', async () => {
    mockDetail.item.value = item({ body: 'Hello body' })
    apiPost.mockImplementation(async (_url: string, body: { text: string }) => ({
      translation: { text: `译:${body.text}` },
    }))

    const w = mountDetail()
    await nextTick()

    const translateBtn = w.findAll('.forge-detail-actions .icon-btn').find((b) => b.attributes('title') === 'forge.detail.translate')
    expect(translateBtn).toBeTruthy()
    await translateBtn!.trigger('click')
    await nextTick()

    // No language picker: the target is the interface language (this test's
    // i18n locale is `zh`).
    expect(w.findAll('.forge-lang-item')).toHaveLength(0)

    // A foreign issue is unreadable from the title alone, so both go together.
    expect(apiPost).toHaveBeenCalledWith('/api/ai/translate', {
      text: 'Fix the thing', targetLang: 'zh', refresh: false,
    }, { timeoutMs: 1_800_000 })
    expect(apiPost).toHaveBeenCalledWith('/api/ai/translate', {
      text: 'Hello body', targetLang: 'zh', refresh: false,
    }, { timeoutMs: 1_800_000 })
    expect(w.find('.forge-detail-title').text()).toBe('译:Fix the thing')
    expect(w.find('.forge-detail-content').text()).toContain('译:Hello body')

    // The bar offers the original, and switching back is local (no new call).
    const chips = w.findAll('.forge-translate-chip')
    await chips[0].trigger('click')
    expect(w.find('.forge-detail-title').text()).toBe('Fix the thing')
    expect(w.find('.forge-detail-content').text()).toContain('Hello body')
    expect(apiPost).toHaveBeenCalledTimes(2)
  })

  it('translates a title-only item', async () => {
    mockDetail.item.value = item({ body: '' })
    apiPost.mockResolvedValue({ translation: { text: '标题译文' } })

    const w = mountDetail()
    await nextTick()
    await w.findAll('.forge-detail-actions .icon-btn').find((b) => b.attributes('title') === 'forge.detail.translate')!.trigger('click')
    await nextTick()

    expect(apiPost).toHaveBeenCalledTimes(1)
    expect(w.find('.forge-detail-title').text()).toBe('标题译文')
    expect(w.find('.forge-translate-bar').exists()).toBe(true)
  })

  it('translates one comment at a time and toggles it', async () => {
    mockDetail.item.value = item()
    mockDetail.comments.value = [comment()]
    apiPost.mockResolvedValue({ translation: { text: '评论译文' } })

    const w = mountDetail()
    await nextTick()

    expect(w.find('.forge-comment-body').text()).toContain('Comment text')
    await w.find('.forge-comment-translate').trigger('click')
    await nextTick()

    // No language picked yet: the interface language is the target.
    expect(apiPost).toHaveBeenCalledWith('/api/ai/translate', {
      text: 'Comment text', targetLang: 'zh', refresh: false,
    }, { timeoutMs: 1_800_000 })
    expect(w.find('.forge-comment-body').text()).toContain('评论译文')

    await w.find('.forge-comment-translate').trigger('click')
    expect(w.find('.forge-comment-body').text()).toContain('Comment text')
    expect(apiPost).toHaveBeenCalledTimes(1)
  })

  it('does not translate comments when the body is translated', async () => {
    mockDetail.item.value = item({ body: 'Hello body' })
    mockDetail.comments.value = [comment()]
    apiPost.mockResolvedValue({ translation: { text: '译文' } })

    const w = mountDetail()
    await nextTick()
    await w.findAll('.forge-detail-actions .icon-btn').find((b) => b.attributes('title') === 'forge.detail.translate')!.trigger('click')
    await nextTick()

    // Title + body, and no call for the comment.
    expect(apiPost).toHaveBeenCalledTimes(2)
    expect(w.find('.forge-comment-body').text()).toContain('Comment text')
  })

  it('shows the server message when translation fails', async () => {
    mockDetail.item.value = item({ body: 'Hello body' })
    apiPost.mockRejectedValue(new Error('还没有配置通用辅助模型'))

    const w = mountDetail()
    await nextTick()
    await w.findAll('.forge-detail-actions .icon-btn').find((b) => b.attributes('title') === 'forge.detail.translate')!.trigger('click')
    await nextTick()

    expect(toastShow).toHaveBeenCalledWith('还没有配置通用辅助模型', { type: 'error', icon: 'warning' })
    expect(w.find('.forge-translate-bar').exists()).toBe(false)
  })
})
