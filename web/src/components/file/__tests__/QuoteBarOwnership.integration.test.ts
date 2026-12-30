import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { nextTick, ref } from 'vue'

const mockSessionState = vi.hoisted(() => ({ sessionId: '', sessionTitle: '' }))
const mockRefs = vi.hoisted(() => ({ currentSessionId: null as unknown as { value: string } }))
vi.mock('@/composables/useSessionIdentity', async () => {
  const { ref } = await import('vue')
  const currentSessionId = ref('')
  mockRefs.currentSessionId = currentSessionId
  return {
    useSessionIdentity: () => ({
      sendMessage: vi.fn(),
      currentSessionId,
      enqueueToSession: vi.fn(async () => true),
    }),
    getSessionId: () => mockSessionState.sessionId,
    getSessionTitle: () => mockSessionState.sessionTitle,
  }
})
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: vi.fn() }) }))
vi.mock('@/composables/useLocale', () => ({ gt: (key: string) => key }))
vi.mock('@/composables/useWideScreenLayout', () => ({
  useWideScreenLayout: () => ({
    isWideScreen: { value: true },
    chatCollapsed: { value: false },
  }),
  isChatPanelVisible: () => true,
}))
vi.mock('@/composables/useInertPathPicker.ts', () => ({
  openInertPathPicker: vi.fn(),
  deriveSearchQuery: (p: string | null | undefined) => (p ?? '').trim(),
}))
const markdownDiffMock = vi.hoisted(() => ({ clearDiffMarkers: vi.fn() }))
vi.mock('@/composables/useMarkdownDiff.ts', async () => {
  const { ref } = await import('vue')
  const diffMarkers = ref([] as any[])
  markdownDiffMock.clearDiffMarkers.mockImplementation(() => { diffMarkers.value = [] })
  return { diffMarkers, openDiffDrawer: vi.fn(), clearDiffMarkers: markdownDiffMock.clearDiffMarkers }
})
vi.mock('@/composables/useFileRefresh.ts', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/composables/useFileRefresh.ts')>()
  return { ...actual, syncMarkersFor: vi.fn() }
})
vi.mock('@/composables/useFileChangeBaseline.ts', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/composables/useFileChangeBaseline.ts')>()
  return { ...actual, clearBaseline: vi.fn() }
})
vi.mock('@/stores/app.ts', () => ({ store: { state: { projectRoot: '/p', homeDir: '/home' } } }))
vi.mock('@/composables/useDialog.ts', () => ({
  useDialog: () => ({
    confirm: vi.fn(),
    prompt: vi.fn(),
    alert: vi.fn(),
    resolve: vi.fn(),
    state: ref({ visible: false }),
  }),
}))
vi.mock('@/composables/useCodeSymbols.ts', () => ({ fetchCodeSymbols: vi.fn(async () => null) }))

import CodeMirrorViewer from '../CodeMirrorViewer.vue'
import { useQuoteQuestion } from '@/composables/useQuoteQuestion.ts'
import { useChatContext } from '@/composables/useChatContext.ts'
import { useHtmlInspect } from '@/composables/useHtmlInspect.ts'

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: { en: { file: { editor: { save: 'Save', saving: 'Saving', cancel: 'Cancel', dirty: 'Unsaved' } } } },
})

describe('quote bar source ownership integration', () => {
  beforeEach(() => {
    document.body.innerHTML = ''
    const qq = useQuoteQuestion()
    qq.closeSheet()
    useChatContext().clearAll()
    mockSessionState.sessionId = 'sess-1'
    mockSessionState.sessionTitle = 'My Session'
  })

  afterEach(() => {
    const sel = window.getSelection()
    if (sel) sel.removeAllRanges()
  })

  it('a CodeMirror pointerup with an empty selection does not close a chat quote bar', async () => {
    const cm = mount(CodeMirrorViewer, {
      props: { content: 'const a = 1\nconst b = 2\n', language: 'javascript' },
      global: { plugins: [i18n] },
      attachTo: document.body,
    })
    await vi.waitFor(() => {
      expect(cm.find('.cm-content').exists()).toBe(true)
    })

    // The user selects text in chat and presses the 讨论/引用 action; at that
    // moment the code viewer's own selection is empty and it receives the same
    // document pointerup.
    const qq = useQuoteQuestion()
    qq.showBar(
      {
        text: 'chat selected', filePath: 'My Session', language: '',
        startLine: 0, endLine: 0, sourceKind: 'message',
      },
      { delay: 0, source: 'chat' },
    )
    await vi.waitFor(() => {
      expect(qq.visible.value).toBe(true)
    })

    document.dispatchEvent(new Event('pointerup'))
    expect(qq.visible.value).toBe(true)
    expect(qq.quoteData.value?.text).toBe('chat selected')

    // The release schedules a deferred selection re-check (120ms). With no DOM
    // selection in this test it then closes the bar; wait for that to settle so
    // the timer cannot fire inside the NEXT test and hide its bar.
    await vi.waitFor(() => {
      expect(qq.visible.value).toBe(false)
    })

    cm.unmount()
  })

  it('leaving HTML inspect mode does not close a chat quote bar', async () => {
    const iframe = document.createElement('iframe')
    document.body.appendChild(iframe)
    const active = ref(false)
    const qq = useQuoteQuestion()
    useHtmlInspect({
      active,
      iframe: () => iframe as HTMLIFrameElement,
      filePath: () => '/p/a.html',
      bar: () => qq as any,
    })
    active.value = true
    await nextTick()

    qq.showBar(
      {
        text: 'chat selected 2', filePath: 'My Session', language: '',
        startLine: 0, endLine: 0, sourceKind: 'message',
      },
      { delay: 0, source: 'chat' },
    )
    await vi.waitFor(() => {
      expect(qq.visible.value).toBe(true)
    })

    active.value = false
    await nextTick()
    await flushPromises()
    expect(qq.visible.value).toBe(true)
    expect(qq.quoteData.value?.text).toBe('chat selected 2')
  })
})
