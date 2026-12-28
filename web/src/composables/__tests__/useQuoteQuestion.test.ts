import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { defineComponent, h, nextTick } from 'vue'
import { mount, flushPromises } from '@vue/test-utils'

// Mock useSessionIdentity before importing the module under test.
//
// The module under test imports both the composable and the module-level
// accessors (getSessionId/getSessionTitle), so all three must be provided —
// a whitelist that omits one makes the whole file fail to load.
const mockSendMessage = vi.fn()
// The active-session path delivers through the shared enqueue bridge. It is a
// spy (not a bare `async () => true`) so the tests can assert the PAYLOAD — a
// path that "did not open the picker" while dropping the card would otherwise
// pass.
const mockEnqueueToSession = vi.fn(async () => true)
const mockSessionState = vi.hoisted(() => ({ sessionId: '', sessionTitle: '' }))
// A real ref, not a bare `{ value }`: the composable watches it to drop the
// native-menu snapshot on session change, and a plain object would not be
// reactive (the watcher would never fire).
const mockRefs = vi.hoisted(() => ({ currentSessionId: null as unknown as { value: string } }))
vi.mock('@/composables/useSessionIdentity', async () => {
  const { ref } = await import('vue')
  const currentSessionId = ref('')
  mockRefs.currentSessionId = currentSessionId
  return {
    useSessionIdentity: () => ({
      sendMessage: mockSendMessage,
      currentSessionId,
      // The active-session path delivers through the shared enqueue bridge.
      // Without it, dispatchToTarget would throw and fall back to the picker.
      enqueueToSession: mockEnqueueToSession,
    }),
    getSessionId: () => mockSessionState.sessionId,
    getSessionTitle: () => mockSessionState.sessionTitle,
    // The quote bar is suppressed in a read-only session (archived / task
    // execution); these tests run against a writable one.
    currentSessionReadOnly: { value: false },
  }
})

// Mock useToast
const mockToastShow = vi.fn()
vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: mockToastShow }),
}))

// Mock useLocale
vi.mock('@/composables/useLocale', () => ({
  gt: (key: string, params?: Record<string, string>) => key + (params ? JSON.stringify(params) : ''),
}))

// Mock useWideScreenLayout: force narrow-screen so selection-collapse tests
// exercise the narrow-mode quote-bar behavior. jsdom defaults to a 1024px-wide
// viewport, which the real singleton treats as wide-screen (isWideScreen=true),
// and the wide-screen branch hides the bar on selection collapse — the opposite
// of what these tests assert.
const mockLayout = vi.hoisted(() => ({ isWideScreen: false, chatCollapsed: false }))
vi.mock('@/composables/useWideScreenLayout', () => ({
  useWideScreenLayout: () => ({
    isWideScreen: { value: mockLayout.isWideScreen },
    chatCollapsed: { value: mockLayout.chatCollapsed },
  }),
  isChatPanelVisible: () => true,
}))

// The "搜索文件" action opens the SAME drawer a dashed (verified-missing) path
// opens. Mock it so the assertion is on the PATH HANDED OVER — the contract with
// the dashed-path flow — rather than on that drawer's own rendering.
const mockOpenInertPathPicker = vi.hoisted(() => vi.fn())
vi.mock('@/composables/useInertPathPicker.ts', () => ({
  openInertPathPicker: mockOpenInertPathPicker,
  deriveSearchQuery: (p: string | null | undefined) => (p ?? '').trim(),
}))

// Keep real quoteQuestionUtils for selectionchange tests (closestElement, getLineInfo, getFileInfo)

// Import the real useChatContext (not mocked) — it's a singleton
import { useChatContext } from '../useChatContext.ts'
import { consumePendingChatInput, _resetChatInputInjectionForTesting } from '@/utils/chatInputInjection.ts'
import { useQuoteQuestion, isPointerPressed } from '../useQuoteQuestion.ts'
import type { QuoteData } from '../useChatContext.ts'
import { cancelTarget, usePendingTarget } from '../useConversationTarget.ts'
import { locatorOf } from '@/utils/quoteItem.ts'
import { _setPlatformForTest, _resetPlatformForTest } from '@/composables/usePlatformDetect'

/**
 * A meeting record's quote payload, as `useMeetingHistory().buildQuote` produces
 * it: the card names the record and carries its text, with the token as the
 * jump target. It exists because a meeting has no path or URL to reference.
 */
const MEETING_QUOTE: QuoteData = {
  text: '决策：下周一发布',
  filePath: 'Meeting · Standup · 11-01 09:00',
  language: 'meeting',
  startLine: 0,
  endLine: 0,
  sourceKind: 'meeting',
  locators: { meeting: 'tok-1' },
}

describe('useQuoteQuestion', () => {
  let ctx: ReturnType<typeof useChatContext>

  beforeEach(() => {
    ctx = useChatContext()
    cancelTarget()
    // Fully reset module-level singleton state via closeSheet
    const qq = useQuoteQuestion()
    qq.closeSheet()
    qq.sheetOpen.value = false
    ctx.clearAll()

    mockSendMessage.mockReset()
    mockEnqueueToSession.mockClear()
    mockEnqueueToSession.mockResolvedValue(true)
    mockToastShow.mockReset()
    // Session identity is module-level in the mock: a test that switches it on
    // must not leak the "there is an active conversation" state into the next
    // one (several cases assert the no-session picker fallback).
    mockRefs.currentSessionId.value = ''
    // Reset explicitly: it is a hoisted mock, so `vi.clearAllMocks` in another
    // suite does not necessarily cover it, and a stale call from a previous
    // test would satisfy a `toHaveBeenCalledWith` for the wrong argument.
    mockOpenInertPathPicker.mockClear()
    _resetChatInputInjectionForTesting()
    // Reset the platform axes so an Android test cannot leak into the next one.
    _resetPlatformForTest()
    vi.useFakeTimers()
  })

  afterEach(() => {
    // Clean up DOM first, then flush pending timers while fake timers are still
    // active. jsdom's removeAllRanges() schedules an async selectionchange via
    // setTimeout; draining it here keeps that event from leaking into the next
    // test as a real timer (which races the listener and flakes assertions).
    document.body.innerHTML = ''
    const sel = window.getSelection()
    if (sel) sel.removeAllRanges()
    vi.runAllTimers()
    vi.useRealTimers()
  })

  describe('pinBar', () => {
    it('sets barPinned to true so bar survives selection loss', () => {
      // Need a mounted component so the selectionchange listener is registered
      const TestComponent = defineComponent({
        setup() { useQuoteQuestion(); return () => h('div') },
      })
      const wrapper = mount(TestComponent)

      const qq = useQuoteQuestion()
      qq.pinBar()

      qq.showBar({ text: 'hello', filePath: '/a.ts', language: 'ts', startLine: 1, endLine: 3 })
      vi.advanceTimersByTime(400)
      expect(qq.visible.value).toBe(true)

      // Collapse selection — bar should remain visible because pinned
      const sel = window.getSelection()
      sel?.removeAllRanges()
      // Suppress the jsdom async selectionchange from removeAllRanges
      vi.advanceTimersByTime(0)

      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)
      expect(qq.visible.value).toBe(true)

      wrapper.unmount()
    })
  })

  describe('unpinBar', () => {
    it('sets barPinned to false so selection loss hides bar', () => {
      // Need a mounted component so the selectionchange listener is registered
      const TestComponent = defineComponent({
        setup() { useQuoteQuestion(); return () => h('div') },
      })
      const wrapper = mount(TestComponent)

      const qq = useQuoteQuestion()
      qq.pinBar()
      qq.showBar({ text: 'hello', filePath: '/a.ts', language: 'ts', startLine: 1, endLine: 3 })
      vi.advanceTimersByTime(400)
      expect(qq.visible.value).toBe(true)

      qq.unpinBar()

      // Collapse selection — bar should hide now (unpinned)
      const sel = window.getSelection()
      sel?.removeAllRanges()
      vi.advanceTimersByTime(0)

      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)
      expect(qq.visible.value).toBe(false)

      wrapper.unmount()
    })
  })

  describe('element inspect bar', () => {
    const INSPECT_QUOTE: QuoteData = {
      text: '来源：web/index.html\n元素：body > section.hero > h2.title',
      filePath: 'web/index.html',
      language: 'html',
      startLine: 0,
      endLine: 0,
      sourceKind: 'file',
    }

    it('shows a pinned bar with the identity line and routes select-parent', () => {
      const TestComponent = defineComponent({
        setup() { useQuoteQuestion(); return () => h('div') },
      })
      const wrapper = mount(TestComponent)
      const qq = useQuoteQuestion()
      const onParent = vi.fn()

      qq.showInspectBar(INSPECT_QUOTE, {
        anchor: new DOMRect(0, 0, 100, 1),
        anchorEl: document.body,
        contextLabel: 'h2.title · 640×48',
        onSelectParent: onParent,
      })
      vi.advanceTimersByTime(0)

      expect(qq.visible.value).toBe(true)
      expect(qq.quoteData.value?.text).toBe(INSPECT_QUOTE.text)
      expect(qq.inspectContext.value).toBe('h2.title · 640×48')

      // Pinned: an empty selection must not dismiss it (that is exactly what a
      // click inside the previewed document produces).
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)
      expect(qq.visible.value).toBe(true)

      qq.selectInspectParent()
      expect(onParent).toHaveBeenCalledTimes(1)

      // The bar follows the element while the preview (or its frame) scrolls.
      const next = new DOMRect(0, 50, 100, 1)
      qq.updateInspectAnchor(next)
      expect(qq.anchorRect.value).toBe(next)

      qq.clearInspect()
      expect(qq.visible.value).toBe(false)
      expect(qq.inspectContext.value).toBeNull()
      // A second clear is harmless.
      qq.clearInspect()

      wrapper.unmount()
    })

    it('ignores anchor updates while the bar is hidden', () => {
      const qq = useQuoteQuestion()
      qq.updateInspectAnchor(new DOMRect(0, 10, 10, 1))
      expect(qq.anchorRect.value).toBeNull()
      // No parent handler installed: the action is a no-op, not a crash.
      expect(() => qq.selectInspectParent()).not.toThrow()
    })

    it('does not dismiss a chat selection bar when inspect mode ends', () => {
      const TestComponent = defineComponent({
        setup() { useQuoteQuestion(); return () => h('div') },
      })
      const wrapper = mount(TestComponent)
      const qq = useQuoteQuestion()
      qq.showBar(
        { text: 'chat selection', filePath: 'Session A', language: '', startLine: 0, endLine: 0, sourceKind: 'message' },
        { delay: 0, source: 'chat' },
      )
      vi.advanceTimersByTime(0)
      expect(qq.visible.value).toBe(true)

      qq.clearInspect()

      expect(qq.visible.value).toBe(true)
      expect(qq.quoteData.value?.text).toBe('chat selection')
      wrapper.unmount()
    })
  })

  describe('showBar', () => {
    it('sets quoteData and makes bar visible after 400ms delay', () => {
      const qq = useQuoteQuestion()
      const data: QuoteData = { text: 'selected text', filePath: '/foo.ts', language: 'typescript', startLine: 1, endLine: 5 }
      qq.showBar(data)

      // Not yet visible (setTimeout 400ms)
      expect(qq.visible.value).toBe(false)
      expect(ctx.quoteData.value).toBeNull()

      vi.advanceTimersByTime(400)

      expect(qq.visible.value).toBe(true)
      expect(ctx.quoteData.value).toEqual(data)
    })

    it('does not show bar before 400ms', () => {
      const qq = useQuoteQuestion()
      const data: QuoteData = { text: 'text', filePath: '', language: '', startLine: 0, endLine: 0 }
      qq.showBar(data)

      vi.advanceTimersByTime(399)
      expect(qq.visible.value).toBe(false)

      vi.advanceTimersByTime(1)
      expect(qq.visible.value).toBe(true)
    })
  })

  describe('hideBar', () => {
    it('hides the bar and clears quoteData immediately', () => {
      const qq = useQuoteQuestion()
      qq.showBar({ text: 'hello', filePath: '/a.ts', language: 'ts', startLine: 1, endLine: 3 })
      vi.advanceTimersByTime(400)
      qq.pinBar()
      expect(qq.visible.value).toBe(true)
      expect(ctx.quoteData.value).not.toBeNull()

      qq.hideBar()
      expect(qq.visible.value).toBe(false)
      expect(ctx.quoteData.value).toBeNull()
    })

    it('a source-tagged hideBar ignores a bar owned by another surface', () => {
      const qq = useQuoteQuestion()
      const data: QuoteData = {
        text: 'chat selection', filePath: 'Session A', language: '', startLine: 0, endLine: 0, sourceKind: 'message',
      }
      qq.showBar(data, { delay: 0, source: 'chat' })
      vi.advanceTimersByTime(0)
      expect(qq.visible.value).toBe(true)

      // A file viewer whose own CodeMirror selection is empty must not clear a
      // quote the user made in chat.
      qq.hideBar('code')

      expect(qq.visible.value).toBe(true)
      expect(qq.quoteData.value).toEqual(data)

      // Its own surface can still dismiss it.
      qq.hideBar('chat')
      expect(qq.visible.value).toBe(false)
      expect(qq.quoteData.value).toBeNull()
    })

    it('a source-tagged hideBar does not cancel a pending show from another surface', () => {
      const qq = useQuoteQuestion()
      qq.showBar(
        { text: 'chat selection', filePath: 'Session A', language: '', startLine: 0, endLine: 0, sourceKind: 'message' },
        { delay: 400, source: 'chat' },
      )
      qq.hideBar('code')
      vi.advanceTimersByTime(400)
      expect(qq.visible.value).toBe(true)
      expect(qq.quoteData.value?.text).toBe('chat selection')
    })
  })

  describe('hiding the bar for a live selection (翻译 → bottom sheet)', () => {
    function mountWithComposable() {
      const TestComponent = defineComponent({
        setup() { useQuoteQuestion(); return () => h('div') },
      })
      return mount(TestComponent)
    }

    /** Create a quotable DOM selection and return its container. */
    function selectInMarkdown(text: string) {
      const container = document.createElement('div')
      container.className = 'markdown-body'
      container.setAttribute('data-file-path', '/a.md')
      const span = document.createElement('span')
      span.textContent = text
      container.appendChild(span)
      document.body.appendChild(container)
      const range = document.createRange()
      range.selectNodeContents(span)
      const sel = window.getSelection()
      sel?.removeAllRanges()
      vi.advanceTimersByTime(0)
      sel?.addRange(range)
      vi.advanceTimersByTime(0)
      return container
    }

    function runSelectionCheck() {
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)
    }

    it('keeps the bar hidden when the same selection is checked again after hideBar', () => {
      const wrapper = mountWithComposable()
      selectInMarkdown('build failed on main')
      runSelectionCheck()
      const qq = useQuoteQuestion()
      expect(qq.visible.value).toBe(true)

      // 翻译: hand the text to the sheet and dismiss the toolbar.
      qq.hideBar()
      expect(qq.visible.value).toBe(false)

      // The delayed pointerup check / selectionchange still sees the text.
      runSelectionCheck()
      expect(qq.visible.value, 'the same selection must not bring the bar back').toBe(false)
      expect(ctx.quoteData.value).toBeNull()

      wrapper.unmount()
    })

    it('shows the bar again for a different selection after hideBar', () => {
      const wrapper = mountWithComposable()
      const container = selectInMarkdown('build failed on main')
      runSelectionCheck()
      const qq = useQuoteQuestion()
      qq.hideBar()

      // The user picks another snippet (no empty-selection check in between).
      const span = document.createElement('span')
      span.textContent = 'another sentence'
      container.appendChild(span)
      const range = document.createRange()
      range.selectNodeContents(span)
      const sel = window.getSelection()
      sel?.removeAllRanges()
      sel?.addRange(range)
      runSelectionCheck()

      expect(qq.visible.value).toBe(true)
      expect(qq.quoteData.value?.text).toBe('another sentence')

      wrapper.unmount()
    })

    it('does not swallow the next selection after the hidden one was cleared', () => {
      // Regression: the old one-shot boolean stayed armed when the selection
      // vanished before the delayed check ran, eating the NEXT selection's bar.
      const wrapper = mountWithComposable()
      selectInMarkdown('build failed on main')
      runSelectionCheck()
      const qq = useQuoteQuestion()
      qq.hideBar()

      // Selection cleared (click outside) before the next check.
      window.getSelection()?.removeAllRanges()
      vi.advanceTimersByTime(0)
      runSelectionCheck()
      expect(qq.visible.value).toBe(false)

      // A fresh selection must show the bar normally.
      selectInMarkdown('another sentence')
      runSelectionCheck()
      expect(qq.visible.value).toBe(true)
      expect(qq.quoteData.value?.text).toBe('another sentence')

      wrapper.unmount()
    })
  })

  describe('scroll dismissal (issue #544)', () => {
    function mountWithComposable() {
      const TestComponent = defineComponent({
        setup() { useQuoteQuestion(); return () => h('div') },
      })
      return mount(TestComponent)
    }

    it('hides the floating bar when the page scrolls', () => {
      const wrapper = mountWithComposable()
      const qq = useQuoteQuestion()
      qq.showBar({ text: 'hello', filePath: '/a.ts', language: 'ts', startLine: 1, endLine: 3 })
      vi.advanceTimersByTime(400)
      expect(qq.visible.value).toBe(true)

      // Capture-phase document listener catches scrolls on any inner container.
      document.dispatchEvent(new Event('scroll'))
      expect(qq.visible.value).toBe(false)
      expect(ctx.quoteData.value).toBeNull()

      wrapper.unmount()
    })

    it('keeps the bar while it is pinned (user is typing a comment)', () => {
      const wrapper = mountWithComposable()
      const qq = useQuoteQuestion()
      qq.showBar({ text: 'hello', filePath: '/a.ts', language: 'ts', startLine: 1, endLine: 3 })
      vi.advanceTimersByTime(400)
      qq.pinBar()

      document.dispatchEvent(new Event('scroll'))
      expect(qq.visible.value).toBe(true)

      wrapper.unmount()
    })

    it('ignores a scroll that originates inside the bar itself', () => {
      const wrapper = mountWithComposable()
      const qq = useQuoteQuestion()
      qq.showBar({ text: 'hello', filePath: '/a.ts', language: 'ts', startLine: 1, endLine: 3 })
      vi.advanceTimersByTime(400)
      expect(qq.visible.value).toBe(true)

      // The textarea's own scrollbar must not dismiss the bar.
      const bar = document.createElement('div')
      bar.className = 'quote-question-bar'
      const inner = document.createElement('textarea')
      bar.appendChild(inner)
      document.body.appendChild(bar)
      inner.dispatchEvent(new Event('scroll', { bubbles: true }))
      expect(qq.visible.value).toBe(true)

      wrapper.unmount()
    })

    /**
     * The bar floats over a selection; only a scroll that MOVES that selection
     * leaves it pointing at nothing. The chat transcript auto-follows a reply
     * that is streaming in from a background session, and that used to take the
     * bar away while the user was selecting text in a file preview (observed as
     * the e2e selection test losing the bar mid-click on firefox).
     */
    it('keeps the bar when an unrelated pane scrolls', () => {
      const wrapper = mountWithComposable()
      const preview = document.createElement('div')
      const frame = document.createElement('iframe')
      preview.appendChild(frame)
      const transcript = document.createElement('div')
      const row = document.createElement('div')
      transcript.appendChild(row)
      document.body.append(preview, transcript)
      // try/finally: a failed assertion here must not leak the mounted component
      // (its listeners keep `listenerCount` above 0 and break the unmount test).
      try {
        const qq = useQuoteQuestion()
        // The quote came from the preview frame, so the preview is its surface.
        qq.showBar(
          { text: 'hello', filePath: '/a.html', language: '', startLine: 0, endLine: 0 },
          { anchor: new DOMRect(0, 0, 10, 10), anchorEl: frame },
        )
        vi.advanceTimersByTime(400)
        expect(qq.visible.value).toBe(true)

        transcript.dispatchEvent(new Event('scroll'))
        expect(qq.visible.value).toBe(true)
      } finally {
        wrapper.unmount()
        preview.remove()
        transcript.remove()
      }
    })

    it('dismisses when the surface holding the selection scrolls', () => {
      const wrapper = mountWithComposable()
      // Same shape as the chat transcript: the quoted row scrolls with it.
      const transcript = document.createElement('div')
      const row = document.createElement('div')
      transcript.appendChild(row)
      document.body.appendChild(transcript)
      try {
        const qq = useQuoteQuestion()
        qq.showBar(
          { text: 'hello', filePath: '/a.ts', language: 'ts', startLine: 1, endLine: 3 },
          { anchor: new DOMRect(0, 0, 10, 10), anchorEl: row },
        )
        vi.advanceTimersByTime(400)
        expect(qq.visible.value).toBe(true)

        transcript.dispatchEvent(new Event('scroll'))
        expect(qq.visible.value).toBe(false)
      } finally {
        wrapper.unmount()
        transcript.remove()
      }
    })
  })

  describe('closeSheet', () => {
    it('clears visible, pinned, and quoteData', () => {
      const qq = useQuoteQuestion()

      qq.showBar({ text: 'hello', filePath: '/a.ts', language: 'ts', startLine: 1, endLine: 3 })
      vi.advanceTimersByTime(400)
      qq.pinBar()
      expect(qq.visible.value).toBe(true)

      qq.closeSheet()

      expect(qq.visible.value).toBe(false)
      expect(ctx.quoteData.value).toBeNull()
    })

    it('clears window selection', () => {
      const qq = useQuoteQuestion()
      // Create a DOM with a selection
      const div = document.createElement('div')
      div.textContent = 'some text'
      document.body.appendChild(div)

      const range = document.createRange()
      range.selectNodeContents(div)
      const sel = window.getSelection()
      sel?.addRange(range)
      expect(sel?.toString()).toBeTruthy()

      qq.closeSheet()

      const selAfter = window.getSelection()
      expect(selAfter?.toString()).toBe('')
    })
  })

  describe('openSheet', () => {
    it('sets sheetOpen to true', () => {
      const qq = useQuoteQuestion()
      expect(qq.sheetOpen.value).toBe(false)

      qq.openSheet()

      expect(qq.sheetOpen.value).toBe(true)
    })

    it('can be opened after being closed', () => {
      const qq = useQuoteQuestion()
      qq.openSheet()
      expect(qq.sheetOpen.value).toBe(true)

      qq.closeSheet()
      // closeSheet does NOT close the sheet — it clears selection and bar state
      // sheetOpen is independent
      expect(qq.sheetOpen.value).toBe(true)

      // Manually reset and reopen
      qq.sheetOpen.value = false
      qq.openSheet()
      expect(qq.sheetOpen.value).toBe(true)
    })
  })

  describe('sendMessage', () => {
    it('does nothing when quoteData is null', async () => {
      const qq = useQuoteQuestion()

      ctx.setQuoteData(null)
      await qq.sendMessage('hello')

      expect(mockSendMessage).not.toHaveBeenCalled()
    })

    it('does nothing when message is empty', async () => {
      const qq = useQuoteQuestion()

      ctx.setQuoteData({ text: 'some quote', filePath: '/a.ts', language: 'ts', startLine: 1, endLine: 3 })
      await qq.sendMessage('   ')

      expect(mockSendMessage).not.toHaveBeenCalled()
    })

    // ── The picker owns the destination ──
    // A send never goes out from here: it is snapshotted for the picker, and
    // confirmTarget performs it for whichever session the user picks.

    it('holds the send for the picker instead of sending', async () => {
      const qq = useQuoteQuestion()
      qq.showBar({ text: 'some code', filePath: '/src/foo.ts', language: 'typescript', startLine: 10, endLine: 20 })
      vi.advanceTimersByTime(400)

      await qq.sendMessage('explain this')

      // Nothing was sent — the user has not picked a destination yet.
      expect(mockSendMessage).not.toHaveBeenCalled()
      const { pickerOpen, pending } = usePendingTarget()
      expect(pickerOpen.value).toBe(true)
      expect(pending.value?.mode).toBe('send')
      expect(pending.value?.text).toBe('explain this')
      expect(pending.value?.quotes[0].filePath).toBe('/src/foo.ts')
      // Nothing leaks into the current session's input.
      expect(ctx.stagedQuotes.value).toHaveLength(0)
      expect(qq.visible.value).toBe(false)
    })

    it('does not send even when the chat panel is on screen', async () => {
      // The picker is unconditional — there is no "panel visible ⇒ current
      // session" shortcut any more, so the send is still held.
      mockLayout.isWideScreen = false
      const qq = useQuoteQuestion()
      qq.showBar({ text: 'code', filePath: '/a.ts', language: 'ts', startLine: 1, endLine: 1 })
      vi.advanceTimersByTime(400)

      await qq.sendMessage('hi')

      expect(mockSendMessage).not.toHaveBeenCalled()
      expect(usePendingTarget().pickerOpen.value).toBe(true)
    })

    it('carries the message text and the quote together in the pending request', async () => {
      const qq = useQuoteQuestion()
      qq.showBar({ text: 'some code', filePath: '/src/foo.ts', language: 'typescript', startLine: 10, endLine: 20 })
      vi.advanceTimersByTime(400)

      await qq.sendMessage('explain this')

      const { pending } = usePendingTarget()
      expect(pending.value?.text).toBe('explain this')
      expect(pending.value?.quotes).toHaveLength(1)
      expect(pending.value?.quotes[0]).toMatchObject({
        text: 'some code', filePath: '/src/foo.ts', startLine: 10, endLine: 20,
      })
    })

    it('dismisses the bar and clears the active quote so it cannot float above the picker', async () => {
      const qq = useQuoteQuestion()
      qq.showBar({ text: 'some code', filePath: '/src/bar.ts', language: 'typescript', startLine: 10, endLine: 20 })
      vi.advanceTimersByTime(400)

      await qq.sendMessage('explain this')

      expect(qq.visible.value).toBe(false)
      expect(ctx.quoteData.value).toBeNull()
      // The payload lives in the pending request, not the live draft.
      expect(ctx.stagedQuotes.value).toHaveLength(0)
    })

    it('snapshots only the active selection, not previously staged quotes', async () => {
      // A staged quote belongs to the CURRENT session's draft. The send's
      // destination is unknown, so only the active selection rides along.
      const qq = useQuoteQuestion()
      ctx.addStagedQuote(
        { text: 'first()', filePath: '/first.ts', language: 'ts', startLine: 1, endLine: 2 },
        'Review this first',
      )
      ctx.setQuoteData({ text: 'second()', filePath: '/second.ts', language: 'ts', startLine: 8, endLine: 8 })

      await qq.sendMessage('Compare them')

      const { pending } = usePendingTarget()
      expect(pending.value?.quotes.map(q => q.text)).toEqual(['second()'])
    })
  })

  describe('addToConversation', () => {
    it('stages into the active conversation without a dialog', async () => {
      mockRefs.currentSessionId.value = 's-active'
      const qq = useQuoteQuestion()
      ctx.setQuoteData({ text: 'selected', filePath: '/a.ts', language: 'ts', startLine: 3, endLine: 4 })

      qq.addToConversation('')
      // Delivery is async (it awaits target resolution) — let it land.
      await flushPromises()

      // A comment on what the user is reading lands in the conversation they
      // are in (issue #560): one step, no picker.
      const { pickerOpen } = usePendingTarget()
      expect(pickerOpen.value).toBe(false)
      expect(ctx.stagedQuotes.value).toHaveLength(1)
      expect(ctx.stagedQuotes.value[0].filePath).toBe('/a.ts')
      expect(ctx.stagedQuotes.value[0].note).toBe('')
      // The bar is dismissed either way.
      expect(qq.visible.value).toBe(false)
      expect(ctx.quoteData.value).toBeNull()
      mockRefs.currentSessionId.value = ''
    })

    it('stores entered text as the quote annotation', async () => {
      mockRefs.currentSessionId.value = 's-active'
      const qq = useQuoteQuestion()
      ctx.setQuoteData({ text: 'selected', filePath: '/a.ts', language: 'ts', startLine: 3, endLine: 4 })

      qq.addToConversation('  Why is this needed?  ')
      await flushPromises()

      expect(ctx.stagedQuotes.value[0].note).toBe('Why is this needed?')
      mockRefs.currentSessionId.value = ''
    })

    it('falls back to the picker when there is no active session', () => {
      // Fresh install / nothing loaded yet: the picker is the only way to
      // answer "where should this go?" (it also offers "create a session").
      mockRefs.currentSessionId.value = ''
      const qq = useQuoteQuestion()
      ctx.setQuoteData({ text: 'selected', filePath: '/a.ts', language: 'ts', startLine: 3, endLine: 4 })

      qq.addToConversation('')

      expect(usePendingTarget().pickerOpen.value).toBe(true)
      expect(ctx.stagedQuotes.value).toHaveLength(0)
      cancelTarget()
    })

    it('opens the picker on an explicit long-press commit', () => {
      // The secondary gesture: cross-conversation delivery is still available,
      // it just stops occupying the primary path.
      mockRefs.currentSessionId.value = 's-active'
      const qq = useQuoteQuestion()
      ctx.setQuoteData({ text: 'selected', filePath: '/a.ts', language: 'ts', startLine: 3, endLine: 4 })

      qq.addToConversation('', { pickTarget: true })

      expect(usePendingTarget().pickerOpen.value).toBe(true)
      expect(ctx.stagedQuotes.value).toHaveLength(0)
      cancelTarget()
      mockRefs.currentSessionId.value = ''
    })
  })

  describe('composer mode (opened from an entry point, no quote)', () => {
    it('opens with no quote and does NOT touch the chat attachments', () => {
      const qq = useQuoteQuestion()
      qq.openComposer({ url: 'https://github.com/acme/widgets/issues/7', label: 'acme/widgets#7' })

      expect(qq.composerMode.value).toBe(true)
      expect(qq.visible.value).toBe(true)
      // Crucially NOT the full body: nothing is quoted until the user selects.
      expect(ctx.quoteData.value).toBeNull()
      // And crucially not in the chat input either: the attachment is only
      // previewed in the bar until the user commits. Attaching on open put the
      // chip in the main chat input the moment the button was clicked, and
      // dismissing the bar left it behind.
      expect(ctx.attachedFiles.value).toHaveLength(0)
    })

    it('previews the issue/PR URL as a chip in the bar', () => {
      const qq = useQuoteQuestion()
      qq.openComposer({ url: 'https://github.com/acme/widgets/issues/7', label: 'acme/widgets#7' })

      expect(qq.composerAttachment.value).toEqual({
        kind: 'url', label: 'acme/widgets#7', url: 'https://github.com/acme/widgets/issues/7',
      })
    })

    it('previews a local file when the composer is opened with filePath', () => {
      // The file browser header opens the same composer, but its attachment is a
      // local file rather than an external URL.
      const qq = useQuoteQuestion()
      qq.openComposer({ filePath: '/proj/src/main.ts', label: 'main.ts' })

      expect(qq.composerMode.value).toBe(true)
      expect(qq.visible.value).toBe(true)
      expect(qq.composerAttachment.value).toEqual({
        kind: 'file', label: 'main.ts', path: '/proj/src/main.ts',
      })
      expect(ctx.attachedFiles.value).toHaveLength(0)
    })

    /**
     * Opening next to the CONTROL that was pressed, instead of at the pinned top
     * position.
     *
     * A message's 引用问答 sits at the bottom of the transcript; the pinned
     * position is the top of the page, so the bar appeared far from the button.
     * The caller hands over the pressed element.
     */
    describe('anchored to the opening control', () => {
      /**
       * Mount a host so the module's scroll listener is actually registered.
       *
       * `useQuoteQuestion` attaches its document listeners in `onMounted` and
       * detaches them when the last consumer unmounts. Without a mount, a
       * dispatched `scroll` reaches nobody and the two scroll tests below would
       * pass no matter what the handler does.
       */
      function mountHost() {
        const Host = defineComponent({
          setup() { useQuoteQuestion(); return () => h('div') },
        })
        return mount(Host)
      }

      /** A real element in the document, with a measurable rect. */
      function makeButton(): HTMLElement {
        const el = document.createElement('button')
        el.textContent = '引用问答'
        document.body.appendChild(el)
        // jsdom lays nothing out, so the rect is stubbed. Values are in the same
        // (raw, zoom-scaled) space a real getBoundingClientRect returns.
        el.getBoundingClientRect = () => ({
          left: 120, top: 300, right: 160, bottom: 320, width: 40, height: 20,
          x: 120, y: 300, toJSON: () => ({}),
        }) as DOMRect
        return el
      }

      it('takes the button rect as the anchor', () => {
        const qq = useQuoteQuestion()
        const btn = makeButton()

        qq.openComposer({ quote: MEETING_QUOTE, label: '引用问答' }, { anchorEl: btn })

        expect(qq.anchorRect.value).toMatchObject({ left: 120, top: 300, width: 40, height: 20 })
        expect(qq.visible.value).toBe(true)
      })

      it('keeps the pinned top position when no button is named', () => {
        // The older entry points (file header, issue detail) pass no element;
        // they must not start floating next to a stale anchor.
        const qq = useQuoteQuestion()

        qq.openComposer({ quote: MEETING_QUOTE, label: '引用问答' })

        expect(qq.anchorRect.value).toBeNull()
      })

      it('follows the button when the transcript scrolls instead of dismissing', () => {
        // The chat list auto-scrolls while a reply streams. Dismissing on scroll
        // (the selection rule) would close the bar one frame after it opened.
        const wrapper = mountHost()
        const qq = useQuoteQuestion()
        const btn = makeButton()
        qq.openComposer({ quote: MEETING_QUOTE, label: '引用问答' }, { anchorEl: btn })

        // The transcript scrolls: the button is now higher on screen.
        btn.getBoundingClientRect = () => ({
          left: 120, top: 100, right: 160, bottom: 120, width: 40, height: 20,
          x: 120, y: 100, toJSON: () => ({}),
        }) as DOMRect
        document.dispatchEvent(new Event('scroll'))

        expect(qq.visible.value).toBe(true)
        expect(qq.anchorRect.value).toMatchObject({ top: 100 })
        wrapper.unmount()
      })

      it('stops following once it is dismissed', () => {
        // A leftover follow target would re-anchor the NEXT bar (a text
        // selection) to a button from an unrelated interaction.
        const wrapper = mountHost()
        const qq = useQuoteQuestion()
        const btn = makeButton()
        qq.openComposer({ quote: MEETING_QUOTE, label: '引用问答' }, { anchorEl: btn })
        qq.hideComposer()

        qq.showBar({ text: 'hello', filePath: '/a.ts', language: 'ts', startLine: 1, endLine: 3 })
        vi.advanceTimersByTime(400)
        const selectionAnchor = qq.anchorRect.value
        // The old button moves; the selection anchor must not follow it.
        btn.getBoundingClientRect = () => ({
          left: 0, top: 0, right: 1, bottom: 1, width: 1, height: 1,
          x: 0, y: 0, toJSON: () => ({}),
        }) as DOMRect
        document.dispatchEvent(new Event('scroll'))

        expect(qq.anchorRect.value).toEqual(selectionAnchor)
        wrapper.unmount()
      })
    })

    it('previews a pre-built payload when the composer is opened with one', () => {
      // A meeting record is addressed by token, so the card's content has to be
      // fetched before the bar can exist. The caller that awaited the fetch
      // hands the finished payload over; the bar still previews it as a chip and
      // still quotes nothing until the user commits.
      const qq = useQuoteQuestion()
      qq.openComposer({ quote: MEETING_QUOTE, label: 'Meeting · Standup · 11-01 09:00' })

      expect(qq.composerMode.value).toBe(true)
      expect(qq.visible.value).toBe(true)
      expect(qq.composerAttachment.value).toEqual({
        kind: 'quote', label: 'Meeting · Standup · 11-01 09:00',
      })
      expect(ctx.quoteData.value).toBeNull()
      expect(ctx.stagedQuotes.value).toHaveLength(0)
    })

    it('carries the payload text into the chip preview when given one', () => {
      // Quoting a chat message: the label names the source session, so the
      // snippet is the only thing that says WHICH message is being quoted.
      const qq = useQuoteQuestion()
      qq.openComposer({
        quote: { ...MEETING_QUOTE, sourceKind: 'message', text: 'the assistant reply' },
        label: '引用问答 · 每日构建',
        previewText: 'the assistant reply',
      })

      expect(qq.composerAttachment.value).toEqual({
        kind: 'quote', label: '引用问答 · 每日构建', text: 'the assistant reply',
      })
      // Still only a preview: nothing is staged until the user commits.
      expect(ctx.stagedQuotes.value).toHaveLength(0)
      expect(ctx.quoteData.value).toBeNull()
    })

    it('omits the chip preview when the caller has no snippet', () => {
      // A meeting card's text lives behind the token; the bar only names it.
      const qq = useQuoteQuestion()
      qq.openComposer({ quote: MEETING_QUOTE, label: 'Meeting · Standup · 11-01 09:00' })

      expect(qq.composerAttachment.value).not.toHaveProperty('text')
    })

    it('drops the previewed attachment when the composer is dismissed', () => {
      // Closing the bar must not leave anything in the chat input — that is the
      // regression this whole pending-attachment indirection exists to prevent.
      const qq = useQuoteQuestion()
      qq.openComposer({ url: 'https://github.com/acme/widgets/issues/7', label: 'acme/widgets#7' })

      qq.hideComposer()

      expect(qq.composerAttachment.value).toBeNull()
      expect(ctx.attachedFiles.value).toHaveLength(0)
    })

    it('ignores an open request with neither url nor filePath', () => {
      const qq = useQuoteQuestion()
      qq.openComposer({ label: 'nothing' })

      expect(qq.composerMode.value).toBe(false)
      expect(qq.visible.value).toBe(false)
      expect(qq.composerAttachment.value).toBeNull()
    })

    it('carries the whole-object issue card in the pending send', async () => {
      const qq = useQuoteQuestion()
      qq.openComposer({ url: 'https://github.com/acme/widgets/issues/7', label: 'acme/widgets#7' })

      await qq.sendMessage('why is this broken?')

      const { pending } = usePendingTarget()
      expect(pending.value?.text).toBe('why is this broken?')
      expect(pending.value?.quotes[0]).toMatchObject({
        sourceKind: 'url', url: 'https://github.com/acme/widgets/issues/7', filePath: 'acme/widgets#7',
        // Whole-object quote: no content, the AI reads the referenced issue.
        text: '',
      })
      // A card, not a separate attachment chip.
      expect(ctx.attachedFiles.value).toHaveLength(0)
      // Nothing staged locally — the picker owns delivery.
      expect(ctx.stagedQuotes.value).toHaveLength(0)
    })

    it('carries the quoted file as a card in the pending send', async () => {
      const qq = useQuoteQuestion()
      qq.openComposer({ filePath: '/proj/src/main.ts', label: 'main.ts' })

      await qq.sendMessage('explain this')

      const { pending } = usePendingTarget()
      expect(pending.value?.quotes[0]).toMatchObject({
        filePath: '/proj/src/main.ts', sourceKind: 'file', text: '',
      })
      // Not a separate file attachment.
      expect(ctx.attachedFiles.value).toHaveLength(0)
    })

    it('does not attach anything just by opening twice', () => {
      const qq = useQuoteQuestion()
      const ctxArg = { url: 'https://github.com/acme/widgets/issues/7', label: 'acme/widgets#7' }
      qq.openComposer(ctxArg)
      qq.openComposer(ctxArg)

      expect(ctx.attachedFiles.value).toHaveLength(0)
      expect(qq.composerAttachment.value?.label).toBe('acme/widgets#7')
    })

    it('sends the user input with no quote at all', async () => {
      // Regression: sendMessage used to early-return when quoteData was null,
      // which made the no-selection path impossible. The payload must still
      // carry the typed text.
      //
      // No active session here, so the picker is the fallback destination —
      // the payload is what this test is about.
      const qq = useQuoteQuestion()
      qq.openComposer({ url: 'https://github.com/acme/widgets/issues/7', label: 'acme/widgets#7' })

      await qq.sendMessage('why is this broken?')

      const { pickerOpen, pending } = usePendingTarget()
      expect(pickerOpen.value).toBe(true)
      expect(pending.value?.mode).toBe('send')
      expect(pending.value?.text).toBe('why is this broken?')
      // The composer card references the URL even with no selection.
      expect(pending.value?.quotes).toHaveLength(1)
      expect(pending.value?.quotes[0]).toMatchObject({
        sourceKind: 'url', url: 'https://github.com/acme/widgets/issues/7',
      })
      cancelTarget()
    })

    it('sends straight to the active conversation when there is one', async () => {
      // The comment path (issue #560): the URL card and the typed text go out
      // to the conversation being worked in, with no dialog in between.
      mockRefs.currentSessionId.value = 's-active'
      const qq = useQuoteQuestion()
      qq.openComposer({ url: 'https://github.com/acme/widgets/issues/7', label: 'acme/widgets#7' })

      await qq.sendMessage('why is this broken?')
      await flushPromises()

      expect(usePendingTarget().pickerOpen.value).toBe(false)
      expect(mockSendMessage).not.toHaveBeenCalled()
      // The payload really went out, to the active session, with the card.
      expect(mockEnqueueToSession).toHaveBeenCalledTimes(1)
      const [sessionId, text, entries] = mockEnqueueToSession.mock.calls[0]
      expect(sessionId).toBe('s-active')
      expect(text).toBe('why is this broken?')
      expect(entries).toEqual([expect.objectContaining({ path: 'acme/widgets#7', kind: 'quote' })])
      mockRefs.currentSessionId.value = ''
    })

    it('carries a selected snippet as the pending quote', async () => {
      const qq = useQuoteQuestion()
      qq.openComposer({ url: 'https://github.com/acme/widgets/issues/7', label: 'acme/widgets#7' })
      ctx.setQuoteData({ text: 'build failed', filePath: 'acme/widgets#7', language: 'issue', startLine: 0, endLine: 0 })

      await qq.sendMessage('why?')

      const { pending } = usePendingTarget()
      expect(pending.value?.text).toBe('why?')
      expect(pending.value?.quotes[0].text).toBe('build failed')
      cancelTarget()
    })

    it('does nothing when there is neither a quote nor input', async () => {
      const qq = useQuoteQuestion()
      qq.openComposer({ url: 'https://github.com/acme/widgets/issues/7', label: 'acme/widgets#7' })

      await qq.sendMessage('   ')

      expect(mockSendMessage).not.toHaveBeenCalled()
      expect(usePendingTarget().pickerOpen.value).toBe(false)
    })

    it('leaves composer mode after sending', async () => {
      const qq = useQuoteQuestion()
      qq.openComposer({ url: 'https://github.com/acme/widgets/issues/7', label: 'acme/widgets#7' })

      await qq.sendMessage('hi')

      expect(qq.composerMode.value).toBe(false)
      expect(qq.visible.value).toBe(false)
    })

    it('keeps the bar open when the selection is cleared', () => {
      // The bar was opened deliberately, so losing the selection must not close
      // it — otherwise deselecting discards the snippet the user just picked.
      const qq = useQuoteQuestion()
      qq.openComposer({ url: 'https://github.com/acme/widgets/issues/7', label: 'acme/widgets#7' })
      ctx.setQuoteData({ text: 'picked', filePath: 'acme/widgets#7', language: 'issue', startLine: 0, endLine: 0 })

      document.dispatchEvent(new Event('selectionchange'))
      vi.runAllTimers()

      expect(qq.visible.value).toBe(true)
      expect(ctx.quoteData.value).not.toBeNull()
    })

    describe('add to conversation', () => {
      it('opens the picker with the typed note as the quote annotation', () => {
        const qq = useQuoteQuestion()
        qq.openComposer({ url: 'https://github.com/acme/widgets/issues/7', label: 'acme/widgets#7' })
        ctx.setQuoteData({ text: 'build failed', filePath: 'acme/widgets#7', language: 'issue', startLine: 0, endLine: 0 })

        qq.addToConversation('please fix')

        // The typed text becomes the quote's ANNOTATION — one card, exactly
        // like the file browser / forge selection flow. Nothing is injected
        // into the chat input, and nothing is staged locally (the picker owns
        // the destination).
        expect(consumePendingChatInput()).toBeNull()
        expect(ctx.stagedQuotes.value).toHaveLength(0)
        const { pickerOpen, pending } = usePendingTarget()
        expect(pickerOpen.value).toBe(true)
        expect(pending.value?.quotes).toHaveLength(1)
        expect(pending.value?.quotes[0].note).toBe('please fix')
      })

      it('opens the picker with an empty note when nothing was typed', () => {
        const qq = useQuoteQuestion()
        qq.openComposer({ url: 'https://github.com/acme/widgets/issues/7', label: 'acme/widgets#7' })
        ctx.setQuoteData({ text: 'build failed', filePath: 'acme/widgets#7', language: 'issue', startLine: 0, endLine: 0 })

        qq.addToConversation('')

        expect(usePendingTarget().pending.value?.quotes[0].note).toBe('')
        expect(consumePendingChatInput()).toBeNull()
      })

      it('builds the card even with no selection (the object itself is quoted)', () => {
        // The card always exists (it references the file/issue itself), so the
        // typed text always has somewhere to go — it is the annotation.
        const qq = useQuoteQuestion()
        qq.openComposer({ url: 'https://github.com/acme/widgets/issues/7', label: 'acme/widgets#7' })

        qq.addToConversation('please fix')

        expect(consumePendingChatInput()).toBeNull()
        const { pending } = usePendingTarget()
        expect(pending.value?.quotes).toHaveLength(1)
        expect(pending.value?.quotes[0].note).toBe('please fix')
        expect(pending.value?.quotes[0].text).toBe('')
      })

      it('opens the picker with no quotes when there is no selection and no note', () => {
        const qq = useQuoteQuestion()
        qq.openComposer({ url: 'https://github.com/acme/widgets/issues/7', label: 'acme/widgets#7' })

        qq.addToConversation('')

        expect(consumePendingChatInput()).toBeNull()
        // No selection → buildComposerQuote still returns the whole-object card.
        expect(usePendingTarget().pickerOpen.value).toBe(true)
        expect(usePendingTarget().pending.value?.quotes[0].text).toBe('')
      })

      it('builds the quoted URL as a card in the pending request', () => {
        const qq = useQuoteQuestion()
        qq.openComposer({ url: 'https://github.com/acme/widgets/issues/7', label: 'acme/widgets#7' })

        qq.addToConversation('')

        const { pending } = usePendingTarget()
        expect(pending.value?.quotes[0]).toMatchObject({
          sourceKind: 'url', url: 'https://github.com/acme/widgets/issues/7', filePath: 'acme/widgets#7', text: '',
        })
        // A card, not a separate attachment chip.
        expect(ctx.attachedFiles.value).toHaveLength(0)
        expect(qq.composerAttachment.value).toBeNull()
      })

      it('builds the quoted file as a card in the pending request', () => {
        const qq = useQuoteQuestion()
        qq.openComposer({ filePath: '/proj/src/main.ts', label: 'main.ts' })

        qq.addToConversation('')

        const { pending } = usePendingTarget()
        expect(pending.value?.quotes[0]).toMatchObject({
          filePath: '/proj/src/main.ts', sourceKind: 'file', text: '',
        })
        expect(ctx.attachedFiles.value).toHaveLength(0)
      })

      it('carries a pre-built payload through as the card, note included', () => {
        // The meeting case: the payload is built by the caller (its text comes
        // from the record, not from a selection), so committing must keep it
        // verbatim — losing the text would send a card that says nothing.
        const qq = useQuoteQuestion()
        qq.openComposer({ quote: MEETING_QUOTE, label: 'Meeting · Standup · 11-01 09:00' })

        qq.addToConversation('  summarise the decisions  ')

        const { pending } = usePendingTarget()
        expect(pending.value?.quotes).toHaveLength(1)
        expect(pending.value?.quotes[0]).toMatchObject({
          ...MEETING_QUOTE,
          note: 'summarise the decisions',
        })
        // Still a card in the chat, never a separate attachment.
        expect(ctx.attachedFiles.value).toHaveLength(0)
        expect(qq.composerAttachment.value).toBeNull()
      })

      it('prefers a live selection over the pre-built payload', () => {
        // Select-then-click: the snippet the user picked is what they mean,
        // exactly as with the file / issue entry points.
        const qq = useQuoteQuestion()
        qq.openComposer({ quote: MEETING_QUOTE, label: 'Meeting · Standup · 11-01 09:00' })
        ctx.setQuoteData({
          text: 'picked line', filePath: 'Meeting · Standup · 11-01 09:00',
          language: 'meeting', startLine: 0, endLine: 0, locators: { meeting: 'tok-1' },
        })

        qq.addToConversation('')

        expect(usePendingTarget().pending.value?.quotes[0]).toMatchObject({
          text: 'picked line', locators: { meeting: 'tok-1' },
        })
      })
    })

    it('hideComposer closes without leaving composer mode latched', () => {
      const qq = useQuoteQuestion()
      qq.openComposer({ url: 'https://github.com/acme/widgets/issues/7', label: 'acme/widgets#7' })

      qq.hideComposer()

      expect(qq.composerMode.value).toBe(false)
      expect(qq.visible.value).toBe(false)
    })

    it('hideBar does NOT tear down an entry-point composer', () => {
      // CodeMirror viewers call hideBar() whenever their internal selection
      // becomes empty — which happens the moment the user clicks into the bar or
      // types. Clearing composerContext there made the commit a no-op, so the
      // quote button silently did nothing in the file browser.
      const qq = useQuoteQuestion()
      qq.openComposer({ filePath: '/proj/src/main.ts', label: 'main.ts' })

      qq.hideBar()

      expect(qq.composerMode.value).toBe(true)
      expect(qq.visible.value).toBe(true)

      // And the commit still works afterwards.
      qq.addToConversation('explain')
      const { pickerOpen, pending } = usePendingTarget()
      expect(pickerOpen.value).toBe(true)
      expect(pending.value?.quotes[0]).toMatchObject({
        filePath: '/proj/src/main.ts', note: 'explain',
      })
    })

    it('hideBar still hides a plain selection bar', () => {
      // The selection flow must keep its existing behaviour.
      const qq = useQuoteQuestion()
      qq.showBar({ text: 'code', filePath: '/a.ts', language: 'ts', startLine: 1, endLine: 2 }, { delay: 0 })
      vi.advanceTimersByTime(10)
      expect(qq.visible.value).toBe(true)

      qq.hideBar()

      expect(qq.visible.value).toBe(false)
      expect(ctx.quoteData.value).toBeNull()
    })
  })

  describe('selectionchange listener', () => {
    /** Mount a test component that calls useQuoteQuestion() so onMounted fires */
    function mountWithComposable() {
      const TestComponent = defineComponent({
        setup() {
          const qq = useQuoteQuestion()
          return { qq }
        },
        render() {
          return h('div')
        },
      })
      return mount(TestComponent)
    }

    /** Create a DOM element with a text selection, return the container */
    function createSelectionInContainer(containerClass: string, attrs: Record<string, string> = {}) {
      const container = document.createElement('div')
      container.className = containerClass
      for (const [k, v] of Object.entries(attrs)) {
        container.setAttribute(k, v)
      }
      const textNode = document.createElement('span')
      textNode.textContent = 'selected code text'
      container.appendChild(textNode)
      document.body.appendChild(container)

      // Create a selection within the container
      const range = document.createRange()
      range.selectNodeContents(textNode)
      const sel = window.getSelection()
      sel?.removeAllRanges()
      // Flush the jsdom async selectionchange from removeAllRanges
      vi.advanceTimersByTime(0)
      sel?.addRange(range)
      // Flush the jsdom async selectionchange from addRange
      vi.advanceTimersByTime(0)

      return container
    }

    it('shows bar when text is selected inside .office-preview-body', () => {
      const wrapper = mountWithComposable()
      createSelectionInContainer('office-preview-body', {
        'data-file-path': '/doc.xlsx',
      })

      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      expect(qq.visible.value).toBe(true)
      expect(ctx.quoteData.value).not.toBeNull()
      expect(ctx.quoteData.value?.text).toBe('selected code text')
      expect(ctx.quoteData.value?.filePath).toBe('/doc.xlsx')

      wrapper.unmount()
    })

    it('shows bar when text is selected inside a PDF text layer', () => {
      const wrapper = mountWithComposable()
      // The layer is both the quotable opt-in and the source of the file path.
      createSelectionInContainer('pdf-text-layer', {
        'data-quotable': '',
        'data-file-path': '/docs/manual.pdf',
      })

      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      expect(qq.visible.value).toBe(true)
      expect(ctx.quoteData.value?.text).toBe('selected code text')
      expect(ctx.quoteData.value?.filePath).toBe('/docs/manual.pdf')

      wrapper.unmount()
    })

    it('shows bar when text is selected inside .markdown-body', () => {
      const wrapper = mountWithComposable()
      createSelectionInContainer('markdown-body', {
        'data-file-path': '/readme.md',
      })

      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      expect(qq.visible.value).toBe(true)
      expect(ctx.quoteData.value?.text).toBe('selected code text')
      expect(ctx.quoteData.value?.filePath).toBe('/readme.md')

      wrapper.unmount()
    })

    it('leaves selected links in the visual Markdown editor to its formatting bar', () => {
      const wrapper = mountWithComposable()
      const qq = useQuoteQuestion()
      const preview = createSelectionInContainer('markdown-body', { 'data-file-path': '/readme.md' })
      vi.advanceTimersByTime(150)
      expect(qq.visible.value).toBe(true)

      const editor = document.createElement('div')
      editor.className = 'md-editor-host markdown-body'
      editor.innerHTML = '<div class="ProseMirror" contenteditable="true"><a href="https://example.com">Link</a></div>'
      document.body.appendChild(editor)
      const range = document.createRange()
      range.selectNodeContents(editor.querySelector('a')!)
      const selection = window.getSelection()
      selection?.removeAllRanges()
      selection?.addRange(range)
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      expect(qq.visible.value).toBe(false)

      wrapper.unmount()
      editor.remove()
      preview.remove()
    })

    it('shows bar when text is selected inside .raw-content-pre', () => {
      const wrapper = mountWithComposable()
      createSelectionInContainer('raw-content-pre', {
        'data-file-path': '/main.go',
        'data-language': 'go',
      })

      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      expect(qq.visible.value).toBe(true)
      expect(ctx.quoteData.value?.text).toBe('selected code text')
      expect(ctx.quoteData.value?.filePath).toBe('/main.go')
      expect(ctx.quoteData.value?.language).toBe('go')

      wrapper.unmount()
    })

    it('tags a chat selection as chat so another viewer cannot dismiss it', () => {
      const wrapper = mountWithComposable()
      const msg = document.createElement('div')
      msg.className = 'chat-message'
      msg.setAttribute('data-msg-key', 'db-7')
      const body = document.createElement('div')
      body.className = 'msg-content-wrapper'
      const text = document.createElement('span')
      text.textContent = 'chat quote text'
      body.appendChild(text)
      msg.appendChild(body)
      document.body.appendChild(msg)

      const range = document.createRange()
      range.selectNodeContents(text)
      const sel = window.getSelection()
      sel?.removeAllRanges()
      vi.advanceTimersByTime(0)
      sel?.addRange(range)
      vi.advanceTimersByTime(0)
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      expect(qq.visible.value).toBe(true)
      expect(ctx.quoteData.value?.sourceKind).toBe('message')

      // A file viewer whose own selection is empty asks to hide its own bar.
      qq.hideBar('code')
      expect(qq.visible.value).toBe(true)
      expect(ctx.quoteData.value?.text).toBe('chat quote text')

      qq.hideBar('chat')
      expect(qq.visible.value).toBe(false)
      wrapper.unmount()
    })

    it('tags a file-preview DOM selection as file and scopes hideBar to it', () => {
      const wrapper = mountWithComposable()
      createSelectionInContainer('markdown-body', { 'data-file-path': '/readme.md' })
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      expect(qq.visible.value).toBe(true)
      expect(ctx.quoteData.value?.filePath).toBe('/readme.md')

      qq.hideBar('code')
      expect(qq.visible.value).toBe(true)

      qq.hideBar('file')
      expect(qq.visible.value).toBe(false)
      wrapper.unmount()
    })

    it('a DOM selection from another surface cancels a pending viewer show', () => {
      const wrapper = mountWithComposable()
      const qq = useQuoteQuestion()
      qq.showBar(
        { text: 'code quote', filePath: '/main.go', language: 'go', startLine: 1, endLine: 1 },
        { delay: 400, source: 'code' },
      )

      const msg = document.createElement('div')
      msg.className = 'chat-message'
      msg.setAttribute('data-msg-key', 'db-8')
      const body = document.createElement('div')
      body.className = 'msg-content-wrapper'
      const text = document.createElement('span')
      text.textContent = 'chat quote text'
      body.appendChild(text)
      msg.appendChild(body)
      document.body.appendChild(msg)

      const range = document.createRange()
      range.selectNodeContents(text)
      const sel = window.getSelection()
      sel?.removeAllRanges()
      vi.advanceTimersByTime(0)
      sel?.addRange(range)
      vi.advanceTimersByTime(0)
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      expect(qq.visible.value).toBe(true)
      expect(ctx.quoteData.value?.text).toBe('chat quote text')

      // The delayed code show must not overwrite the newer chat selection.
      vi.advanceTimersByTime(400)
      expect(ctx.quoteData.value?.text).toBe('chat quote text')

      // The code viewer's own hide cannot close the chat bar either.
      qq.hideBar('code')
      expect(qq.visible.value).toBe(true)
      qq.hideBar('chat')
      expect(qq.visible.value).toBe(false)
      wrapper.unmount()
    })

    // A panel whose content is not one of the built-in preview classes opts in
    // with `data-quotable`; the identity attributes are what make the card
    // labelled and addressable, exactly as for the built-in regions.
    it('shows bar for a selection inside an opted-in [data-quotable] region', () => {
      const wrapper = mountWithComposable()
      createSelectionInContainer('plugin-card', {
        'data-quotable': '',
        'data-quote-source': 'Deploy log',
        'data-quote-language': 'deploy',
        'data-quote-deploy': 'd-42',
      })

      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      expect(qq.visible.value).toBe(true)
      expect(ctx.quoteData.value?.text).toBe('selected code text')
      expect(ctx.quoteData.value?.filePath).toBe('Deploy log')
      expect(ctx.quoteData.value?.locators).toEqual({ deploy: 'd-42' })

      wrapper.unmount()
    })

    // The opt-in must not turn every panel into quotable content: an unmarked
    // container stays out of the bar, which is why this is an attribute rather
    // than a blanket `div` rule.
    it('does not show the bar for an unmarked container', () => {
      const wrapper = mountWithComposable()
      createSelectionInContainer('plugin-card', { 'data-quote-source': 'Deploy log' })

      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      expect(qq.visible.value).toBe(false)

      wrapper.unmount()
    })

    // `:data-quotable="flag"` renders "false" rather than removing the
    // attribute, so an off switch has to be recognised — otherwise switching
    // the region off would leave it quotable.
    it('treats data-quotable="false" as off', () => {
      const wrapper = mountWithComposable()
      createSelectionInContainer('plugin-card', {
        'data-quotable': 'false',
        'data-quote-source': 'Deploy log',
      })

      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      expect(qq.visible.value).toBe(false)

      wrapper.unmount()
    })

    // The opt-in alone is enough to quote; the card is anonymous (a free-form
    // selection) until the author adds `data-quote-*`.
    it('quotes an opted-in region that carries no identity', () => {
      const wrapper = mountWithComposable()
      createSelectionInContainer('plugin-card', { 'data-quotable': '' })

      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      expect(qq.visible.value).toBe(true)
      expect(ctx.quoteData.value?.text).toBe('selected code text')
      expect(ctx.quoteData.value?.filePath).toBe('')
      expect(ctx.quoteData.value?.sourceKind).toBe('selection')

      wrapper.unmount()
    })

    // Git history diffs became quotable so a selected hunk can be sent to the
    // AI. The container carries `data-quote-source` (the file name), so the
    // quote is labelled with the file rather than falling back to a generic
    // "selected text" label.
    it('shows bar for a selection inside a git diff, labelled with the file', () => {
      const wrapper = mountWithComposable()
      createSelectionInContainer('git-diff-scroll', {
        'data-quote-source': 'src/main.go',
        'data-quote-language': 'diff',
      })

      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      expect(qq.visible.value).toBe(true)
      expect(ctx.quoteData.value?.filePath).toBe('src/main.go')
      expect(ctx.quoteData.value?.sourceKind).toBe('file')

      wrapper.unmount()
    })

    // Without a file name the diff is still quotable, but there is nothing to
    // open — so the kind must be 'selection', not the 'message' that inference
    // would produce for an entry with no path and no url.
    it('tags a diff selection with no file name as a free-form selection', () => {
      const wrapper = mountWithComposable()
      createSelectionInContainer('git-diff-scroll', { 'data-quote-source': '' })

      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      expect(qq.visible.value).toBe(true)
      expect(ctx.quoteData.value?.sourceKind).toBe('selection')

      wrapper.unmount()
    })

    // The terminal cannot rely on the DOM selection (xterm sets
    // `user-select: none`, so the browser reports a COLLAPSED selection there).
    // It pushes its selection in and pins it; the collapsed shadow must not
    // tear the bar down, which is what the pin protects against.
    it('keeps a pinned terminal quote alive through a collapsed xterm selectionchange', () => {
      const wrapper = mountWithComposable()
      const term = document.createElement('div')
      term.className = 'xterm'
      const inner = document.createElement('span')
      inner.textContent = 'terminal output'
      term.appendChild(inner)
      document.body.appendChild(term)

      // What updateSelectionFromTerm does: pin, then show.
      const qq = useQuoteQuestion()
      qq.pinBar()
      qq.showBar({ text: 'terminal output', filePath: '', language: '', startLine: 0, endLine: 0, sourceKind: 'selection' }, { delay: 0 })
      vi.advanceTimersByTime(10)
      expect(qq.visible.value).toBe(true)

      // The browser's collapsed shadow selection inside the terminal.
      const sel = window.getSelection()
      sel?.removeAllRanges()
      vi.advanceTimersByTime(0)
      const range = document.createRange()
      range.selectNodeContents(inner)
      range.collapse(true)
      sel?.addRange(range)
      vi.advanceTimersByTime(0)

      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      expect(qq.visible.value).toBe(true)
      expect(ctx.quoteData.value?.text).toBe('terminal output')

      wrapper.unmount()
    })

    // The pin is what protects the bar — NOT a container check. Without it a
    // collapsed selection would be read as "the user deselected" and hide the
    // bar. This guards the terminal integration's reliance on pinBar().
    it('hides an UNPINNED bar when a collapsed selection appears', () => {
      const wrapper = mountWithComposable()
      const qq = useQuoteQuestion()

      // A plain file-preview quote is never pinned.
      qq.showBar({ text: 'file code', filePath: '/a.ts', language: 'ts', startLine: 1, endLine: 2 }, { delay: 0 })
      vi.advanceTimersByTime(10)
      expect(qq.visible.value).toBe(true)

      const sel = window.getSelection()
      sel?.removeAllRanges()
      vi.advanceTimersByTime(0)

      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      expect(qq.visible.value).toBe(false)

      wrapper.unmount()
    })

    it('hides bar when no text is selected (selection collapsed)', () => {
      const wrapper = mountWithComposable()

      // First show the bar
      const qq = useQuoteQuestion()
      qq.showBar({ text: 'code', filePath: '/a.ts', language: 'ts', startLine: 1, endLine: 3 })
      vi.advanceTimersByTime(400)
      expect(qq.visible.value).toBe(true)

      // Collapse the selection
      const sel = window.getSelection()
      sel?.removeAllRanges()
      vi.advanceTimersByTime(0)

      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      expect(qq.visible.value).toBe(false)
      expect(ctx.quoteData.value).toBeNull()

      wrapper.unmount()
    })

    it('hides bar when selection is outside valid containers', () => {
      const wrapper = mountWithComposable()

      // Select text in a plain div (no valid container class)
      createSelectionInContainer('some-other-class')

      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      expect(qq.visible.value).toBe(false)
      expect(ctx.quoteData.value).toBeNull()

      wrapper.unmount()
    })

    describe('chat messages', () => {      /**
       * Build a chat message row: `.chat-message[data-msg-key]` >
       * `.msg-card` > `.msg-content-wrapper` > text. Mirrors ChatMessageItem's
       * real structure, including the meta bar sibling that must NOT be
       * quotable.
       */
      function createChatMessage(msgKey: string | null) {
        const row = document.createElement('div')
        row.className = 'chat-message assistant'
        if (msgKey) row.setAttribute('data-msg-key', msgKey)

        const card = document.createElement('div')
        card.className = 'msg-card'
        const wrapper = document.createElement('div')
        wrapper.className = 'msg-content-wrapper'
        const textNode = document.createElement('span')
        textNode.textContent = 'the assistant reply'
        wrapper.appendChild(textNode)
        card.appendChild(wrapper)

        // Meta bar lives OUTSIDE the content wrapper — a selection here must not
        // be treated as message content.
        const metaBar = document.createElement('div')
        metaBar.className = 'chat-meta-bar'
        const metaText = document.createElement('span')
        metaText.textContent = '2m ago'
        metaBar.appendChild(metaText)

        row.appendChild(card)
        row.appendChild(metaBar)
        document.body.appendChild(row)
        return { row, textNode, metaText }
      }

      function selectNode(node: Node) {
        const range = document.createRange()
        range.selectNodeContents(node)
        const sel = window.getSelection()
        sel?.removeAllRanges()
        vi.advanceTimersByTime(0)
        sel?.addRange(range)
        vi.advanceTimersByTime(0)
      }

      it('shows the bar for a selection inside a chat message', () => {
        const wrapper = mountWithComposable()
        const { textNode } = createChatMessage('db-42')
        selectNode(textNode)

        document.dispatchEvent(new Event('selectionchange'))
        vi.advanceTimersByTime(150)

        const qq = useQuoteQuestion()
        expect(qq.visible.value).toBe(true)
        expect(ctx.quoteData.value?.text).toBe('the assistant reply')

        wrapper.unmount()
      })

      it('attributes the quote to the message via data-msg-key', () => {
        const wrapper = mountWithComposable()
        const { textNode } = createChatMessage('db-42')
        selectNode(textNode)

        document.dispatchEvent(new Event('selectionchange'))
        vi.advanceTimersByTime(150)

        expect(locatorOf(ctx.quoteData.value, 'message')).toBe('42')
        expect(ctx.quoteData.value?.sourceKind).toBe('message')
        // A chat quote carries no line info.
        expect(ctx.quoteData.value?.startLine).toBe(0)

        wrapper.unmount()
      })

      // The label is the session title — that is what the user recognises — and
      // the session id travels SEPARATELY. Without the id the quote cannot be
      // reopened (a message id is only unique within its session).
      it('labels the quote with the session title and carries the session id', () => {
        mockSessionState.sessionId = 'f033de62-5b46-4f57-ab7b-99c527d37ab2'
        mockSessionState.sessionTitle = '在界面点创建定时任务按钮的时候'
        const wrapper = mountWithComposable()
        const { textNode } = createChatMessage('db-42')
        selectNode(textNode)

        document.dispatchEvent(new Event('selectionchange'))
        vi.advanceTimersByTime(150)

        expect(ctx.quoteData.value?.filePath).toBe('在界面点创建定时任务按钮的时候')
        expect(locatorOf(ctx.quoteData.value, 'session')).toBe('f033de62-5b46-4f57-ab7b-99c527d37ab2')
        // The id must NOT be folded into the label: the card shows the title,
        // and the id is what makes it addressable.
        expect(ctx.quoteData.value?.filePath).not.toContain('f033de62')

        wrapper.unmount()
      })

      // A session with no title yet must not render a blank card.
      it('falls back to the session id when the session has no title', () => {
        mockSessionState.sessionId = 'sess-abc'
        mockSessionState.sessionTitle = ''
        const wrapper = mountWithComposable()
        const { textNode } = createChatMessage('db-42')
        selectNode(textNode)

        document.dispatchEvent(new Event('selectionchange'))
        vi.advanceTimersByTime(150)

        expect(ctx.quoteData.value?.filePath).toBe('sess-abc')
        expect(locatorOf(ctx.quoteData.value, 'session')).toBe('sess-abc')

        wrapper.unmount()
      })

      it('quotes an optimistic message without a message id', () => {
        // Local messages have no data-msg-key. The quote is still valid; it just
        // cannot be addressed later.
        const wrapper = mountWithComposable()
        const { textNode } = createChatMessage(null)
        selectNode(textNode)

        document.dispatchEvent(new Event('selectionchange'))
        vi.advanceTimersByTime(150)

        expect(useQuoteQuestion().visible.value).toBe(true)
        expect(locatorOf(ctx.quoteData.value, 'message')).toBe('')

        wrapper.unmount()
      })

      it('does not quote the meta bar (timestamps, buttons)', () => {
        // The meta bar sits inside .chat-message but is chrome, not content.
        const wrapper = mountWithComposable()
        const { metaText } = createChatMessage('db-7')
        selectNode(metaText)

        document.dispatchEvent(new Event('selectionchange'))
        vi.advanceTimersByTime(150)

        expect(useQuoteQuestion().visible.value).toBe(false)
        expect(ctx.quoteData.value).toBeNull()

        wrapper.unmount()
      })

      it('does not quote a button inside a chat message', () => {
        const wrapper = mountWithComposable()
        const { row } = createChatMessage('db-7')
        const btn = document.createElement('button')
        btn.textContent = 'Copy'
        row.querySelector('.msg-content-wrapper')!.appendChild(btn)
        selectNode(btn)

        document.dispatchEvent(new Event('selectionchange'))
        vi.advanceTimersByTime(150)

        expect(useQuoteQuestion().visible.value).toBe(false)

        wrapper.unmount()
      })

      it('does not quote an attachment chip', () => {
        const wrapper = mountWithComposable()
        const { row } = createChatMessage('db-7')
        const chip = document.createElement('span')
        chip.className = 'chat-file-attachment'
        const chipText = document.createElement('span')
        chipText.textContent = 'a.go'
        chip.appendChild(chipText)
        row.querySelector('.msg-content-wrapper')!.appendChild(chip)
        selectNode(chipText)

        document.dispatchEvent(new Event('selectionchange'))
        vi.advanceTimersByTime(150)

        expect(useQuoteQuestion().visible.value).toBe(false)

        wrapper.unmount()
      })

      it('carries the forge url through so the quote can be opened', () => {
        const wrapper = mountWithComposable()
        const container = document.createElement('div')
        container.className = 'markdown-body'
        container.setAttribute('data-quote-source', 'acme/widgets#7')
        container.setAttribute('data-quote-language', 'issue')
        container.setAttribute('data-quote-url', 'https://github.com/acme/widgets/issues/7')
        const textNode = document.createElement('span')
        textNode.textContent = 'issue body'
        container.appendChild(textNode)
        document.body.appendChild(container)
        selectNode(textNode)

        document.dispatchEvent(new Event('selectionchange'))
        vi.advanceTimersByTime(150)

        expect(ctx.quoteData.value?.sourceKind).toBe('url')
        expect(ctx.quoteData.value?.url).toBe('https://github.com/acme/widgets/issues/7')

        wrapper.unmount()
      })

      it('carries the meeting token so a selection in a meeting can jump back', () => {
        // The token was READ from the region but never copied into the payload,
        // so a quote made by selecting minutes/transcript text had no way home:
        // the card rendered fine and "jump to source" did nothing.
        const wrapper = mountWithComposable()
        // The attributes live on the PANEL (an ancestor), exactly as in
        // MeetingStage — `closest()` only walks up, so putting them on a child
        // would test a shape that never occurs.
        const body = document.createElement('div')
        body.setAttribute('data-quote-source', '会议 · 产品评审会')
        body.setAttribute('data-quote-language', 'meeting')
        body.setAttribute('data-quote-meeting-token', 'tok-9')
        const container = document.createElement('div')
        container.className = 'transcript'
        const line = document.createElement('span')
        line.textContent = '决议：本季度聚焦稳定性'
        container.appendChild(line)
        body.appendChild(container)
        document.body.appendChild(body)
        selectNode(line)

        document.dispatchEvent(new Event('selectionchange'))
        vi.advanceTimersByTime(150)

        expect(locatorOf(ctx.quoteData.value, 'meeting')).toBe('tok-9')
        expect(ctx.quoteData.value?.filePath).toBe('会议 · 产品评审会')
        expect(ctx.quoteData.value?.language).toBe('meeting')

        wrapper.unmount()
      })

      it('quotes a selection inside the meeting chat', () => {
        // `.live-chat` is meeting content too — the whitelist used to cover only
        // file previews and chat messages, so the bar never appeared here.
        const wrapper = mountWithComposable()
        const container = document.createElement('div')
        container.className = 'live-chat'
        container.setAttribute('data-quote-source', '会议 · 产品评审会')
        container.setAttribute('data-quote-language', 'meeting')
        container.setAttribute('data-quote-meeting-token', 'tok-9')
        const msg = document.createElement('span')
        msg.textContent = '这段我同意'
        container.appendChild(msg)
        document.body.appendChild(container)
        selectNode(msg)

        document.dispatchEvent(new Event('selectionchange'))
        vi.advanceTimersByTime(150)

        expect(ctx.quoteData.value?.text).toBe('这段我同意')
        expect(locatorOf(ctx.quoteData.value, 'meeting')).toBe('tok-9')

        wrapper.unmount()
      })

      it('still quotes a link selection in a FILE preview (chrome guard is chat-scoped)', () => {
        // The chrome exclusion matches `a`, which in a file preview is real
        // content. Scoping it to .chat-message keeps ordinary prose quotable.
        const wrapper = mountWithComposable()
        const container = document.createElement('div')
        container.className = 'markdown-body'
        container.setAttribute('data-file-path', '/docs/readme.md')
        const link = document.createElement('a')
        link.textContent = 'see the guide'
        container.appendChild(link)
        document.body.appendChild(container)
        selectNode(link)

        document.dispatchEvent(new Event('selectionchange'))
        vi.advanceTimersByTime(150)

        expect(useQuoteQuestion().visible.value).toBe(true)
        expect(ctx.quoteData.value?.text).toBe('see the guide')
        expect(ctx.quoteData.value?.filePath).toBe('/docs/readme.md')

        wrapper.unmount()
      })
    })

    it('keeps bar visible when pinned even if selection is lost', () => {
      const wrapper = mountWithComposable()
      const qq = useQuoteQuestion()

      // Show bar and pin it
      qq.showBar({ text: 'pinned code', filePath: '/a.ts', language: 'ts', startLine: 1, endLine: 3 })
      vi.advanceTimersByTime(400)
      qq.pinBar()
      expect(qq.visible.value).toBe(true)

      // Collapse selection
      const sel = window.getSelection()
      sel?.removeAllRanges()
      vi.advanceTimersByTime(0)

      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      // Bar should still be visible because pinned
      expect(qq.visible.value).toBe(true)

      wrapper.unmount()
    })

    it('keeps bar visible when pinned even if selection moves outside valid container', () => {
      const wrapper = mountWithComposable()
      const qq = useQuoteQuestion()

      qq.showBar({ text: 'pinned code', filePath: '/a.ts', language: 'ts', startLine: 1, endLine: 3 })
      vi.advanceTimersByTime(400)
      qq.pinBar()

      // Select text outside any valid container
      createSelectionInContainer('outside-container')

      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      expect(qq.visible.value).toBe(true)

      wrapper.unmount()
    })

    it('debounces selectionchange events (150ms)', () => {
      const wrapper = mountWithComposable()

      createSelectionInContainer('markdown-body', {
        'data-file-path': '/debounce.md',
      })

      // Fire multiple rapid selectionchange events
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(50)
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(50)
      document.dispatchEvent(new Event('selectionchange'))

      // Only 100ms elapsed since first event — debounce timer (150ms) not yet expired
      // But the last event reset the timer, so only 0ms have passed on the latest timer
      // We need to advance 150ms from the last event
      const qq = useQuoteQuestion()
      // The last debounce timer hasn't fired yet (only 0ms since last event)
      expect(qq.visible.value).toBe(false)

      // Advance past debounce
      vi.advanceTimersByTime(150)

      expect(qq.visible.value).toBe(true)

      wrapper.unmount()
    })

    describe('pointer-drag guard', () => {
      // Track the mounted wrapper so it is always unmounted even when an
      // assertion fails mid-test (a leaked listener otherwise bleeds into the
      // next test and breaks listenerCount bookkeeping).
      let guardWrapper: ReturnType<typeof mountWithComposable> | null = null
      afterEach(() => {
        guardWrapper?.unmount()
        guardWrapper = null
      })

      it('does not show the bar while the pointer is still pressed (mid-drag)', () => {
        guardWrapper = mountWithComposable()
        createSelectionInContainer('markdown-body', { 'data-file-path': '/drag.md' })

        // User is still dragging: pointer down + selection built up so far.
        document.dispatchEvent(new PointerEvent('pointerdown', { pointerId: 1, bubbles: true }))
        document.dispatchEvent(new Event('selectionchange'))
        vi.advanceTimersByTime(150)

        const qq = useQuoteQuestion()
        expect(qq.visible.value).toBe(false)
        expect(ctx.quoteData.value).toBeNull()

        // Release so the pointer count does not leak into other tests.
        document.dispatchEvent(new PointerEvent('pointerup', { pointerId: 1, bubbles: true }))
      })

      it('suppresses a debounced evaluation that fires while the user pauses mid-drag', () => {
        guardWrapper = mountWithComposable()
        createSelectionInContainer('markdown-body', { 'data-file-path': '/drag.md' })

        document.dispatchEvent(new PointerEvent('pointerdown', { pointerId: 1, bubbles: true }))
        document.dispatchEvent(new Event('selectionchange'))
        vi.advanceTimersByTime(150) // debounce fires while dragging -> must be suppressed
        expect(useQuoteQuestion().visible.value).toBe(false)

        // Finishing the drag re-evaluates the final selection (deferred 120ms).
        document.dispatchEvent(new PointerEvent('pointerup', { pointerId: 1, bubbles: true }))
        vi.advanceTimersByTime(120)
        expect(useQuoteQuestion().visible.value).toBe(true)
        expect(ctx.quoteData.value?.text).toBe('selected code text')
      })

      it('shows the bar after pointerup even without a trailing selectionchange', () => {
        guardWrapper = mountWithComposable()
        createSelectionInContainer('markdown-body', { 'data-file-path': '/drag.md' })

        document.dispatchEvent(new PointerEvent('pointerdown', { pointerId: 1, bubbles: true }))
        document.dispatchEvent(new Event('selectionchange'))
        vi.advanceTimersByTime(150)
        expect(useQuoteQuestion().visible.value).toBe(false)

        document.dispatchEvent(new PointerEvent('pointerup', { pointerId: 1, bubbles: true }))
        vi.advanceTimersByTime(120)

        expect(useQuoteQuestion().visible.value).toBe(true)
        expect(ctx.quoteData.value?.text).toBe('selected code text')
      })

      it('shows the bar on mobile when the selection finalizes just after pointerup', () => {
        // Touch: at pointerup the browser has not registered the selection yet,
        // so an immediate evaluate would hide the bar. The deferred evaluate must
        // wait and pick up the selection once it settles.
        guardWrapper = mountWithComposable()
        // Selection is empty when the pointer is released (still settling).
        document.dispatchEvent(new PointerEvent('pointerdown', { pointerId: 1, bubbles: true }))
        document.dispatchEvent(new PointerEvent('pointerup', { pointerId: 1, bubbles: true }))

        // The final selection registers right after pointerup.
        createSelectionInContainer('markdown-body', { 'data-file-path': '/settle.md' })
        // The pointerup deferred evaluate may be rescheduled by the late
        // selectionchange; advance past the debounce so it runs.
        vi.advanceTimersByTime(200)

        expect(useQuoteQuestion().visible.value).toBe(true)
        expect(ctx.quoteData.value?.text).toBe('selected code text')
      })

      it('releases the guard on touchend when pointerup is swallowed (mobile)', () => {
        // Mobile native selection UI can swallow pointerup, leaving pointerCount
        // held. touchend still fires and must release the guard so the bar shows.
        guardWrapper = mountWithComposable()
        document.dispatchEvent(new PointerEvent('pointerdown', { pointerId: 1, bubbles: true }))
        createSelectionInContainer('markdown-body', { 'data-file-path': '/touch.md' })
        // No pointerup — it is swallowed by the native selection UI.
        document.dispatchEvent(new Event('touchend'))
        vi.advanceTimersByTime(120)

        expect(useQuoteQuestion().visible.value).toBe(true)
        expect(ctx.quoteData.value?.text).toBe('selected code text')
      })

      it('self-heals the guard when neither pointerup nor touchend fires', () => {
        // Worst case: both release events are swallowed. The 700ms safety timer
        // must drop the guard so a settling selection still surfaces the bar.
        guardWrapper = mountWithComposable()
        document.dispatchEvent(new PointerEvent('pointerdown', { pointerId: 1, bubbles: true }))
        createSelectionInContainer('markdown-body', { 'data-file-path': '/stale.md' })
        // Advance past the safety timer (no release event fired).
        vi.advanceTimersByTime(800)

        expect(useQuoteQuestion().visible.value).toBe(true)
        expect(ctx.quoteData.value?.text).toBe('selected code text')
      })

      /**
       * Issue #572: the safety timer used to fire unconditionally, so a drag
       * that lasted longer than 700ms — sweeping a long paragraph — had its
       * guard dropped mid-drag and the toolbar surfaced over the text the user
       * was still selecting. Live drags must keep the guard up.
       */
      it('keeps the guard up through a drag longer than the self-heal window', () => {
        guardWrapper = mountWithComposable()
        document.dispatchEvent(new PointerEvent('pointerdown', { pointerId: 1, buttons: 1, bubbles: true }))
        // The selection builds up as the sweep proceeds. Its selectionchange is
        // the ONLY one dispatched — deliberately: re-dispatching it every tick
        // would keep resetting the 150ms debounce and hide the defect, because
        // the evaluation would then never run mid-drag at all.
        createSelectionInContainer('markdown-body', { 'data-file-path': '/long.md' })

        // Sweep for 2s, moving every 100ms (a slow, deliberate selection).
        // Without pointermove refreshing the guard, the 700ms self-heal timer
        // drops it and the pending evaluate surfaces the bar over the text.
        for (let elapsed = 0; elapsed < 2000; elapsed += 100) {
          document.dispatchEvent(new PointerEvent('pointermove', { pointerId: 1, buttons: 1, bubbles: true }))
          vi.advanceTimersByTime(100)
          // Mid-drag: the guard is still up, so no bar and no quote staged.
          expect(isPointerPressed()).toBe(true)
          expect(useQuoteQuestion().visible.value).toBe(false)
          expect(ctx.quoteData.value).toBeNull()
        }

        // Releasing now surfaces the bar for the finished selection.
        document.dispatchEvent(new PointerEvent('pointerup', { pointerId: 1, bubbles: true }))
        vi.advanceTimersByTime(120)
        expect(isPointerPressed()).toBe(false)
        expect(useQuoteQuestion().visible.value).toBe(true)
        expect(ctx.quoteData.value?.text).toBe('selected code text')
      })

      it('keeps the guard up when the user pauses mid-drag and then resumes', () => {
        // The timer cannot know a button is still down, so a long pause before
        // starting to move must be repaired by the first pointermove — the bar
        // may not surface on a drag that is demonstrably still in progress.
        guardWrapper = mountWithComposable()
        document.dispatchEvent(new PointerEvent('pointerdown', { pointerId: 1, buttons: 1, bubbles: true }))
        // Hold still for longer than the self-heal window (no move to observe).
        vi.advanceTimersByTime(1000)
        // Now the drag actually starts and a selection appears.
        createSelectionInContainer('markdown-body', { 'data-file-path': '/pause.md' })
        document.dispatchEvent(new PointerEvent('pointermove', { pointerId: 1, buttons: 1, bubbles: true }))
        vi.advanceTimersByTime(150)

        expect(isPointerPressed()).toBe(true)
        expect(useQuoteQuestion().visible.value).toBe(false)

        document.dispatchEvent(new PointerEvent('pointerup', { pointerId: 1, bubbles: true }))
        vi.advanceTimersByTime(120)
        expect(useQuoteQuestion().visible.value).toBe(true)
      })

      it('ignores pointermove with no button pressed', () => {
        // A hovering pointer is not a drag: it must neither arm the guard nor
        // keep a stale one alive.
        guardWrapper = mountWithComposable()
        createSelectionInContainer('markdown-body', { 'data-file-path': '/hover.md' })

        document.dispatchEvent(new PointerEvent('pointermove', { pointerId: 1, buttons: 0, pointerType: 'mouse', bubbles: true }))
        document.dispatchEvent(new Event('selectionchange'))
        vi.advanceTimersByTime(150)

        expect(useQuoteQuestion().visible.value).toBe(true)
      })

      it('releases the guard on a button-less mouse move when pointerup was swallowed', () => {
        // The precise counterpart to the self-heal timer: a mouse move with no
        // button down proves the release happened, so the bar can surface at
        // once instead of waiting out a quiet window.
        guardWrapper = mountWithComposable()
        document.dispatchEvent(new PointerEvent('pointerdown', { pointerId: 1, buttons: 1, pointerType: 'mouse', bubbles: true }))
        createSelectionInContainer('markdown-body', { 'data-file-path': '/swallowed.md' })
        document.dispatchEvent(new PointerEvent('pointerup', { pointerId: 1, bubbles: true }))
        // Re-arm the guard as if the release never arrived.
        document.dispatchEvent(new PointerEvent('pointerdown', { pointerId: 1, buttons: 1, pointerType: 'mouse', bubbles: true }))
        expect(isPointerPressed()).toBe(true)

        document.dispatchEvent(new PointerEvent('pointermove', { pointerId: 1, buttons: 0, pointerType: 'mouse', bubbles: true }))
        expect(isPointerPressed()).toBe(false)

        vi.advanceTimersByTime(120)
        expect(useQuoteQuestion().visible.value).toBe(true)
      })

      it('treats a scroll during a drag as pointer activity (auto-scroll)', () => {
        // Dragging past the viewport edge scrolls the content under a pointer
        // that is not moving. That scroll is proof the drag is alive; without it
        // the self-heal timer would surface the bar, the next scroll would hide
        // it, and the two would alternate — the reported flicker.
        guardWrapper = mountWithComposable()
        document.dispatchEvent(new PointerEvent('pointerdown', { pointerId: 1, buttons: 1, bubbles: true }))
        createSelectionInContainer('markdown-body', { 'data-file-path': '/autoscroll.md' })

        // 2s of auto-scrolling with a stationary pointer.
        for (let elapsed = 0; elapsed < 2000; elapsed += 100) {
          document.dispatchEvent(new Event('scroll'))
          vi.advanceTimersByTime(100)
          expect(isPointerPressed()).toBe(true)
          expect(useQuoteQuestion().visible.value).toBe(false)
        }

        document.dispatchEvent(new PointerEvent('pointerup', { pointerId: 1, bubbles: true }))
        vi.advanceTimersByTime(120)
        expect(useQuoteQuestion().visible.value).toBe(true)
      })

      it('takes back a bar the self-heal timer surfaced once the drag resumes', () => {
        // The timer cannot distinguish a swallowed release from a user who
        // paused. If it guessed wrong and showed the bar over text that is still
        // being selected, the next move proving the button is down must retract
        // it — otherwise it covers the selection for the rest of the drag.
        guardWrapper = mountWithComposable()
        document.dispatchEvent(new PointerEvent('pointerdown', { pointerId: 1, buttons: 1, bubbles: true }))
        createSelectionInContainer('markdown-body', { 'data-file-path': '/retract.md' })

        // Pause longer than the window: the timer drops the guard and the bar
        // surfaces (this is the guess, not the desired end state).
        vi.advanceTimersByTime(800)
        expect(useQuoteQuestion().visible.value).toBe(true)

        // The user is in fact still dragging.
        document.dispatchEvent(new PointerEvent('pointermove', { pointerId: 1, buttons: 1, bubbles: true }))
        expect(isPointerPressed()).toBe(true)
        expect(useQuoteQuestion().visible.value).toBe(false)
        expect(ctx.quoteData.value).toBeNull()

        document.dispatchEvent(new PointerEvent('pointerup', { pointerId: 1, bubbles: true }))
        vi.advanceTimersByTime(120)
        expect(useQuoteQuestion().visible.value).toBe(true)
      })

      it('does not retract a PINNED bar (the expanded composer) while dragging', () => {
        // Retraction exists to protect an in-progress selection. A pinned bar is
        // the user's own surface — it is pinned precisely so page interaction
        // cannot take it away, and hiding it mid-drag would lose a half-typed
        // comment. The composer flow is covered by the same rule: openComposer
        // pins its bar, so it reaches this guard through `barPinned` rather than
        // the `composerContext` clause (which only matters if a path ever
        // unpins without clearing the context).
        guardWrapper = mountWithComposable()
        const qq = useQuoteQuestion()
        qq.showBar({ text: 'kept', filePath: '/p.md', language: '', startLine: 1, endLine: 1 }, { delay: 0 })
        vi.advanceTimersByTime(0)
        qq.pinBar()
        expect(qq.visible.value).toBe(true)

        document.dispatchEvent(new PointerEvent('pointerdown', { pointerId: 1, buttons: 1, bubbles: true }))
        document.dispatchEvent(new PointerEvent('pointermove', { pointerId: 1, buttons: 1, bubbles: true }))

        expect(qq.visible.value).toBe(true)
        expect(qq.quoteData.value?.text).toBe('kept')

        document.dispatchEvent(new PointerEvent('pointerup', { pointerId: 1, bubbles: true }))
      })

      it('leaves the bar alone when the pointer moves without a button after release', () => {
        // The common post-selection path: the bar is up and the user moves the
        // mouse toward it. `buttons` is 0, so this must neither retract the bar
        // nor touch the guard.
        guardWrapper = mountWithComposable()
        document.dispatchEvent(new PointerEvent('pointerdown', { pointerId: 1, buttons: 1, bubbles: true }))
        createSelectionInContainer('markdown-body', { 'data-file-path': '/toward.md' })
        document.dispatchEvent(new PointerEvent('pointerup', { pointerId: 1, bubbles: true }))
        vi.advanceTimersByTime(120)
        expect(useQuoteQuestion().visible.value).toBe(true)

        document.dispatchEvent(new PointerEvent('pointermove', { pointerId: 1, buttons: 0, pointerType: 'mouse', bubbles: true }))

        expect(useQuoteQuestion().visible.value).toBe(true)
        expect(ctx.quoteData.value?.text).toBe('selected code text')
      })

      it('drops the guard after the absolute ceiling even if scrolling keeps it busy', () => {
        // A release that was swallowed while something keeps scrolling
        // programmatically (a streaming chat list) must not hold the guard
        // forever: past the ceiling the bar is allowed to appear, which is a far
        // smaller failure than never appearing again.
        guardWrapper = mountWithComposable()
        document.dispatchEvent(new PointerEvent('pointerdown', { pointerId: 1, buttons: 1, bubbles: true }))
        createSelectionInContainer('markdown-body', { 'data-file-path': '/ceiling.md' })

        // 6s of continuous scroll (beyond the 5s ceiling).
        for (let elapsed = 0; elapsed < 6000; elapsed += 100) {
          document.dispatchEvent(new Event('scroll'))
          vi.advanceTimersByTime(100)
        }

        // The guard is gone — scrolling can no longer extend it.
        expect(isPointerPressed()).toBe(false)

        // With the drag over, the next selection settles into a visible bar
        // (asserted after the scrolling stops, since `onScroll` hides the bar by
        // design while content is moving).
        document.dispatchEvent(new Event('selectionchange'))
        vi.advanceTimersByTime(150)
        expect(useQuoteQuestion().visible.value).toBe(true)

        document.dispatchEvent(new PointerEvent('pointerup', { pointerId: 1, bubbles: true }))
      })

      it('cancels a pending showBar when the bar is dismissed before its delay', () => {
        // showBar defers by 400ms by default. A dismissal in that window must
        // cancel it, or the bar pops up afterwards with nobody asking for it.
        guardWrapper = mountWithComposable()
        const qq = useQuoteQuestion()
        qq.showBar({ text: 'late', filePath: '/late.md', language: '', startLine: 1, endLine: 1 })
        qq.hideBar()

        vi.advanceTimersByTime(500)

        expect(qq.visible.value).toBe(false)
        expect(ctx.quoteData.value).toBeNull()
      })

      it('cancels a pending showBar when a new drag starts', () => {
        // issue #572: a show queued before the user starts dragging would fire
        // with the button still down, surfacing the PREVIOUS selection's bar
        // over text that is currently being selected. Dismissal paths already
        // cancel it; a press is not a dismissal, so it must cancel explicitly.
        guardWrapper = mountWithComposable()
        const qq = useQuoteQuestion()
        qq.showBar({ text: 'stale', filePath: '/stale.md', language: '', startLine: 1, endLine: 1 })

        // A new drag begins well inside the 400ms window.
        document.dispatchEvent(new PointerEvent('pointerdown', { pointerId: 1, buttons: 1, bubbles: true }))
        document.dispatchEvent(new PointerEvent('pointermove', { pointerId: 1, buttons: 1, bubbles: true }))
        vi.advanceTimersByTime(450)

        // Neither the bar nor its payload may appear mid-drag.
        expect(isPointerPressed()).toBe(true)
        expect(qq.visible.value).toBe(false)
        expect(ctx.quoteData.value).toBeNull()

        document.dispatchEvent(new PointerEvent('pointerup', { pointerId: 1, bubbles: true }))
      })
    })

    it('removes listener when component unmounts (listenerCount goes to 0)', () => {
      const wrapper = mountWithComposable()

      // Selection in a valid container should work
      createSelectionInContainer('markdown-body', { 'data-file-path': '/test.md' })
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      expect(qq.visible.value).toBe(true)

      // Unmount — should remove the listener
      wrapper.unmount()

      // Reset state
      qq.closeSheet()
      expect(qq.visible.value).toBe(false)

      // Create a new selection and dispatch event — since listener is removed, bar should NOT appear
      document.body.innerHTML = ''
      createSelectionInContainer('markdown-body', { 'data-file-path': '/after-unmount.md' })
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      // State should remain unchanged (no listener to process it)
      expect(qq.visible.value).toBe(false)
    })

    /**
     * anchorRect drives the floating toolbar's position (issue #544). jsdom has
     * no layout, so getClientRects() returns an empty list for a real range —
     * we stub it to prove the composable captures the WHOLE selection's bounding
     * box (issue #572) and clears it again on every hide path.
     */
    describe('anchorRect (floating toolbar position)', () => {
      function stubRects(rects: DOMRect[]) {
        const proto = Range.prototype as unknown as { getClientRects: () => DOMRectList }
        // Indexable like a real DOMRectList (the composable iterates it by
        // index), not just array-like via `item()`.
        const list = {
          length: rects.length,
          item: (i: number) => rects[i] ?? null,
          ...Object.fromEntries(rects.map((r, i) => [i, r])),
        }
        vi.spyOn(proto, 'getClientRects').mockReturnValue(list as unknown as DOMRectList)
      }

      function fakeRect(top: number): DOMRect {
        return { top, bottom: top + 20, left: 100, right: 200, width: 100, height: 20, x: 100, y: top, toJSON: () => ({}) } as DOMRect
      }

      function boxRect(top: number, bottom: number, left: number, right: number): DOMRect {
        return {
          top, bottom, left, right,
          width: right - left, height: bottom - top,
          x: left, y: top, toJSON: () => ({}),
        } as DOMRect
      }

      afterEach(() => {
        vi.restoreAllMocks()
      })

      /**
       * The reported defect (issue #572): the anchor used to be the LAST line
       * box, which is the bottom line in DOCUMENT order regardless of drag
       * direction. Since the bar prefers to sit ABOVE its anchor, any
       * multi-line selection got a bar placed ON TOP of the lines above the
       * bottom one — i.e. covering the text the user had just selected. The
       * union is what makes "above" mean above the whole selection.
       */
      it('captures the bounding box of a multi-line selection, not the last line', () => {
        const wrapper = mountWithComposable()
        // Three line boxes (left edges differ, as real wrapped lines do).
        stubRects([
          boxRect(100, 120, 100, 300),
          boxRect(120, 140, 60, 320),
          boxRect(140, 160, 60, 180),
        ])
        createSelectionInContainer('markdown-body', { 'data-file-path': '/a.md' })

        document.dispatchEvent(new Event('selectionchange'))
        vi.advanceTimersByTime(150)

        const qq = useQuoteQuestion()
        expect(qq.visible.value).toBe(true)
        // Above the FIRST line (100), and wide enough to cover every line
        // (60..320) so the centring is on the selection, not on one line.
        expect(qq.anchorRect.value?.top).toBe(100)
        expect(qq.anchorRect.value?.bottom).toBe(160)
        expect(qq.anchorRect.value?.left).toBe(60)
        expect(qq.anchorRect.value?.right).toBe(320)

        wrapper.unmount()
      })

      it('is not the last line box, so the bar cannot land inside the selection', () => {
        // The defect's signature: the anchor's bottom edge sat at the LAST
        // line's bottom while the bar was placed ABOVE it — inside the text.
        // Whatever the implementation does, the anchor must span every line.
        const wrapper = mountWithComposable()
        stubRects([
          boxRect(100, 120, 60, 300),
          boxRect(120, 140, 60, 320),
          boxRect(140, 160, 60, 180),
        ])
        createSelectionInContainer('markdown-body', { 'data-file-path': '/a.md' })
        document.dispatchEvent(new Event('selectionchange'))
        vi.advanceTimersByTime(150)

        const anchor = useQuoteQuestion().anchorRect.value
        expect(anchor).not.toBeNull()
        // Height covers all three lines (3 × 20px), not just the last one.
        expect(anchor!.height).toBe(60)
        // The bar is placed above `top`, so `top` must be the FIRST line's top.
        expect(anchor!.top).toBe(100)

        wrapper.unmount()
      })

      it('ignores a zero-WIDTH caret box when computing the box', () => {
        // A range that ends at a line boundary reports a caret box there: zero
        // width but a FULL line height. Letting it into the union would stretch
        // the anchor one line down and drag `left` to the caret's column, which
        // is what the filter exists to prevent — so the fixture must be a real
        // caret (height > 0), not an all-zero box that no filter could change.
        const wrapper = mountWithComposable()
        stubRects([
          boxRect(100, 120, 60, 300),
          boxRect(120, 140, 60, 60), // caret at the start of the next line
        ])
        createSelectionInContainer('markdown-body', { 'data-file-path': '/a.md' })

        document.dispatchEvent(new Event('selectionchange'))
        vi.advanceTimersByTime(150)

        const qq = useQuoteQuestion()
        expect(qq.anchorRect.value?.top).toBe(100)
        expect(qq.anchorRect.value?.bottom).toBe(120)
        expect(qq.anchorRect.value?.left).toBe(60)
        expect(qq.anchorRect.value?.right).toBe(300)

        wrapper.unmount()
      })

      it('falls back to the raw box when every box is a caret', () => {
        // Degenerate but reachable: a range whose only boxes have no width. It
        // must still produce an anchor (the bar needs something to sit on)
        // rather than null, which would silently pin it to the page top.
        const wrapper = mountWithComposable()
        stubRects([boxRect(120, 140, 60, 60)])
        createSelectionInContainer('markdown-body', { 'data-file-path': '/caret.md' })

        document.dispatchEvent(new Event('selectionchange'))
        vi.advanceTimersByTime(150)

        const qq = useQuoteQuestion()
        expect(qq.anchorRect.value).not.toBeNull()
        expect(qq.anchorRect.value?.top).toBe(120)

        wrapper.unmount()
      })

      it('is cleared when the bar is hidden', () => {
        const wrapper = mountWithComposable()
        stubRects([fakeRect(100)])
        createSelectionInContainer('markdown-body', { 'data-file-path': '/a.md' })
        document.dispatchEvent(new Event('selectionchange'))
        vi.advanceTimersByTime(150)

        const qq = useQuoteQuestion()
        expect(qq.anchorRect.value).not.toBeNull()

        qq.hideBar()
        expect(qq.anchorRect.value).toBeNull()

        wrapper.unmount()
      })

      it('is cleared by closeSheet', () => {
        const wrapper = mountWithComposable()
        stubRects([fakeRect(100)])
        createSelectionInContainer('markdown-body', { 'data-file-path': '/a.md' })
        document.dispatchEvent(new Event('selectionchange'))
        vi.advanceTimersByTime(150)

        const qq = useQuoteQuestion()
        expect(qq.anchorRect.value).not.toBeNull()

        qq.closeSheet()
        expect(qq.anchorRect.value).toBeNull()

        wrapper.unmount()
      })

      it('stays null when the selection has no laid-out boxes', () => {
        // getClientRects() empty (e.g. a CodeMirror/terminal shadow selection
        // that the DOM cannot measure) → no anchor, so the bar keeps its pinned
        // top position instead of floating to a bogus spot.
        const wrapper = mountWithComposable()
        stubRects([])
        createSelectionInContainer('markdown-body', { 'data-file-path': '/a.md' })

        document.dispatchEvent(new Event('selectionchange'))
        vi.advanceTimersByTime(150)

        const qq = useQuoteQuestion()
        expect(qq.visible.value).toBe(true)
        expect(qq.anchorRect.value).toBeNull()

        wrapper.unmount()
      })

      /**
       * Programmatic callers whose selection is NOT in the host document (an
       * iframe reports its rects in its own viewport) must be able to supply the
       * anchor themselves. Without this the bar fell back to its pinned top
       * position — far from the text the user just selected inside the HTML
       * preview.
       */
      it('uses an explicitly supplied anchor instead of the host selection', () => {
        const wrapper = mountWithComposable()
        // The host selection is empty (an iframe selection is invisible here),
        // so a fallback read would yield null.
        stubRects([])
        const qq = useQuoteQuestion()
        const anchor = fakeRect(321)

        qq.showBar({ text: 'from iframe', filePath: '/p/a.html', language: '', startLine: 0, endLine: 0 },
          { delay: 0, anchor })
        vi.advanceTimersByTime(0)

        expect(qq.visible.value).toBe(true)
        expect(qq.anchorRect.value?.top).toBe(321)

        wrapper.unmount()
      })

      it('treats an explicit null anchor as "unmeasurable" rather than falling back', () => {
        // `anchor: null` must NOT be confused with "not supplied": a caller that
        // tried to measure and failed wants the pinned fallback, not a stale
        // host selection's rect.
        const wrapper = mountWithComposable()
        stubRects([fakeRect(100)])
        createSelectionInContainer('markdown-body', { 'data-file-path': '/a.md' })
        const qq = useQuoteQuestion()

        qq.showBar({ text: 'x', filePath: '/a.md', language: '', startLine: 1, endLine: 1 },
          { delay: 0, anchor: null })
        vi.advanceTimersByTime(0)

        expect(qq.anchorRect.value).toBeNull()

        wrapper.unmount()
      })

      /**
       * Android draws its OWN selection menu for text selected in a previewed
       * page, so the in-page bar would be a duplicate. The quote must still be
       * recorded — that menu's action reads it back after the selection is gone.
       */
      it('suppressBar keeps the quote OUT of the composer and the bar hidden', () => {
        // `quoteData` is what the composer renders as a quote card. On Android
        // the bar is suppressed because the OS draws its own menu, so nothing on
        // screen would explain a card appearing — writing quoteData here left a
        // stray card above the input for a selection the user never quoted.
        // The snapshot the native menu reads back is `lastSelectionQuote`, which
        // the next case covers behaviourally.
        const wrapper = mountWithComposable()
        const qq = useQuoteQuestion()

        qq.showBar({ text: 'android iframe', filePath: '/p/a.html', language: '', startLine: 0, endLine: 0 },
          { delay: 0, suppressBar: true })
        vi.advanceTimersByTime(0)

        expect(qq.visible.value).toBe(false)
        expect(qq.quoteData.value, 'a suppressed bar must not stage a composer card').toBeNull()

        wrapper.unmount()
      })

      it('suppressBar still hands the quote to the native menu action', () => {
        // The whole point of recording it: the native item runs after the action
        // mode cleared the DOM selection, so this snapshot is the only copy.
        const wrapper = mountWithComposable()
        const qq = useQuoteQuestion()

        qq.showBar({ text: 'android iframe', filePath: '/p/a.html', language: '', startLine: 0, endLine: 0 },
          { delay: 0, suppressBar: true })
        vi.advanceTimersByTime(0)

        qq.handleNativeSelectionAction('quote')
        expect(usePendingTarget().pending.value?.quotes[0].text).toBe('android iframe')

        wrapper.unmount()
      })
    })
  })

  /**
   * The Android native text-selection menu (ClawBenchWebView.java) calls
   * window.__clawbenchSelectionAction('quote'|'comment'), which App.vue routes
   * to handleNativeSelectionAction. The menu's action mode has already
   * dismissed by then, so the DOM selection is normally GONE — the snapshot
   * taken while it was live is the reliable source.
   */
  describe('handleNativeSelectionAction (Android native menu)', () => {
    function mountWithComposable() {
      const TestComponent = defineComponent({
        setup() { useQuoteQuestion(); return () => h('div') },
      })
      return mount(TestComponent)
    }

    /** Create a quotable DOM selection in a markdown body. */
    function selectInMarkdown(text = 'selected code text') {
      const container = document.createElement('div')
      container.className = 'markdown-body'
      container.setAttribute('data-file-path', '/a.md')
      const span = document.createElement('span')
      span.textContent = text
      container.appendChild(span)
      document.body.appendChild(container)

      const range = document.createRange()
      range.selectNodeContents(span)
      const sel = window.getSelection()
      sel?.removeAllRanges()
      vi.advanceTimersByTime(0)
      sel?.addRange(range)
      vi.advanceTimersByTime(0)
      return container
    }

    it('quote delivers to the active conversation, no dialog', async () => {
      mockRefs.currentSessionId.value = 's-active'
      const wrapper = mountWithComposable()
      selectInMarkdown()
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      qq.handleNativeSelectionAction('quote')
      await flushPromises()

      // The Android menu has no "hold for another session" gesture, so the
      // primary path (active conversation) is the only one it needs.
      expect(usePendingTarget().pickerOpen.value).toBe(false)
      expect(ctx.stagedQuotes.value).toHaveLength(1)
      expect(ctx.stagedQuotes.value[0].text).toBe('selected code text')

      mockRefs.currentSessionId.value = ''
      wrapper.unmount()
    })

    it('quote falls back to the picker with no active session', () => {
      const wrapper = mountWithComposable()
      selectInMarkdown()
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      qq.handleNativeSelectionAction('quote')

      const { pickerOpen, pending } = usePendingTarget()
      expect(pickerOpen.value).toBe(true)
      expect(pending.value?.quotes).toHaveLength(1)
      expect(pending.value?.quotes[0].text).toBe('selected code text')
      expect(ctx.stagedQuotes.value).toHaveLength(0)
      cancelTarget()

      wrapper.unmount()
    })

    it('comment surfaces the bar and asks it to open the input', () => {
      const wrapper = mountWithComposable()
      selectInMarkdown()
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      const before = qq.expandRequest.value
      qq.handleNativeSelectionAction('comment')

      expect(qq.visible.value).toBe(true)
      expect(qq.expandRequest.value).toBe(before + 1)

      wrapper.unmount()
    })

    /**
     * 引用 (native) is a single tap with no long-press of its own, so it always
     * delivers to the active conversation — it can never reach the picker.
     *
     * That is a deliberate trade-off, not an oversight: 讨论 opens the in-page
     * bar, and THAT bar's commit buttons carry the long-press. This test pins
     * the asymmetry so a future "fix" cannot quietly make 引用 open the picker
     * again (which would reinstate the #560 friction for the common case).
     */
    it('quote (native) always targets the active conversation, never the picker', async () => {
      mockRefs.currentSessionId.value = 's-active'
      const wrapper = mountWithComposable()
      selectInMarkdown()
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      qq.handleNativeSelectionAction('quote')
      // Delivery is async (it resolves the target before dispatching).
      await flushPromises()

      expect(usePendingTarget().pickerOpen.value).toBe(false)
      // It landed in the live draft instead.
      expect(ctx.stagedQuotes.value).toHaveLength(1)
      mockRefs.currentSessionId.value = ''
      wrapper.unmount()
    })

    it('falls back to the snapshot when the selection is already gone', () => {
      const wrapper = mountWithComposable()
      selectInMarkdown()
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      // The native action mode finished → the WebView cleared the selection
      // before calling into JS. This is the normal Android sequence.
      window.getSelection()?.removeAllRanges()
      vi.advanceTimersByTime(0)

      const qq = useQuoteQuestion()
      qq.handleNativeSelectionAction('quote')

      const { pending } = usePendingTarget()
      expect(pending.value?.quotes).toHaveLength(1)
      expect(pending.value?.quotes[0].text).toBe('selected code text')

      wrapper.unmount()
    })

    it('does nothing when there is neither a selection nor a snapshot', () => {
      const wrapper = mountWithComposable()
      const qq = useQuoteQuestion()

      qq.handleNativeSelectionAction('quote')

      expect(ctx.stagedQuotes.value).toHaveLength(0)
      expect(usePendingTarget().pickerOpen.value).toBe(false)
      expect(qq.visible.value).toBe(false)

      wrapper.unmount()
    })

    it('translate hands the selected text to the translation sheet', () => {
      const wrapper = mountWithComposable()
      selectInMarkdown('主分支上构建失败')
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      qq.handleNativeSelectionAction('translate')

      // The native menu is gone by now and has nowhere to draw the answer, so
      // the text lands in the sheet's input instead of the quote state.
      expect(qq.nativeTranslateText.value).toBe('主分支上构建失败')
      expect(ctx.stagedQuotes.value).toHaveLength(0)
      expect(usePendingTarget().pickerOpen.value).toBe(false)

      wrapper.unmount()
    })

    it('translate uses the snapshot when the selection already vanished', () => {
      const wrapper = mountWithComposable()
      selectInMarkdown('build failed on main')
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      // The normal Android order: the action mode finishes first.
      window.getSelection()?.removeAllRanges()
      vi.advanceTimersByTime(0)

      const qq = useQuoteQuestion()
      qq.handleNativeSelectionAction('translate')
      expect(qq.nativeTranslateText.value).toBe('build failed on main')

      wrapper.unmount()
    })

    it('translate does not open the comment composer', () => {
      const wrapper = mountWithComposable()
      selectInMarkdown('hello there')
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

       const qq = useQuoteQuestion()
      const wasVisible = qq.visible.value
      const before = qq.expandRequest.value

      qq.handleNativeSelectionAction('translate')
      expect(qq.expandRequest.value,
        'falling through would open the comment input').toBe(before)
      expect(qq.visible.value, 'the bar must not surface for 翻译').toBe(wasVisible)

      wrapper.unmount()
    })

    // ── search-file: reveal the selected text as a path ──

    it('search-file opens the same drawer a dashed path opens', () => {
      const wrapper = mountWithComposable()
      selectInMarkdown('src/utils/foo.ts')
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      qq.handleNativeSelectionAction('search-file')
      expect(mockOpenInertPathPicker).toHaveBeenCalledWith({ path: 'src/utils/foo.ts' })

      wrapper.unmount()
    })

    /**
     * The point of the entry: it works on an ARBITRARY selected string, not
     * only on text the markdown renderer happened to annotate. Nothing in this
     * fixture carries a path annotation.
     */
    it('search-file works on unannotated text', () => {
      const wrapper = mountWithComposable()
      selectInMarkdown('not/a/real/path/but/still/selectable.txt')
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      qq.handleNativeSelectionAction('search-file')
      expect(mockOpenInertPathPicker)
        .toHaveBeenCalledWith({ path: 'not/a/real/path/but/still/selectable.txt' })

      wrapper.unmount()
    })

    /**
     * search-file navigates; it must NOT fall through into the QUOTE flow.
     *
     * A missing `return` is only observable through the comment branch: the
     * code after our block adopts the selection as the active quote and then
     * bumps `expandRequest` to open the bar's comment input. (It does not reach
     * the picker — `action === 'quote'` is false, so the quote commit is
     * skipped.) Asserting the picker alone would therefore be a tautology that
     * passes with or without the `return`.
     */
    it('search-file does not open the comment composer', () => {
      const wrapper = mountWithComposable()
      selectInMarkdown('src/a.ts')
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      const before = qq.expandRequest.value

      qq.handleNativeSelectionAction('search-file')
      expect(mockOpenInertPathPicker).toHaveBeenCalled()

      expect(qq.expandRequest.value,
        'falling through would open the comment input').toBe(before)
      expect(usePendingTarget().pickerOpen.value).toBe(false)
      expect(ctx.stagedQuotes.value).toHaveLength(0)

      wrapper.unmount()
    })

    /**
     * A selection with prose around the path must search for the PATH, not for
     * the first word: "see" would match hundreds of files.
     */
    it('search-file picks the path-like token, not the first word', () => {
      const wrapper = mountWithComposable()
      selectInMarkdown('see src/a.ts for details')
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      qq.handleNativeSelectionAction('search-file')
      expect(mockOpenInertPathPicker).toHaveBeenCalledWith({ path: 'src/a.ts' })

      wrapper.unmount()
    })

    /** A bare filename is still a legitimate query when nothing looks like a path. */
    it('search-file falls back to the only token when nothing looks like a path', () => {
      const wrapper = mountWithComposable()
      selectInMarkdown('config.yaml')
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      qq.handleNativeSelectionAction('search-file')
      expect(mockOpenInertPathPicker).toHaveBeenCalledWith({ path: 'config.yaml' })

      wrapper.unmount()
    })

    /** Backticks/quotes a selection carries are stripped before searching. */
    it('search-file strips wrapping quotes and backticks', () => {
      const wrapper = mountWithComposable()
      selectInMarkdown('`lib/x.ts`')
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      qq.handleNativeSelectionAction('search-file')
      expect(mockOpenInertPathPicker).toHaveBeenCalledWith({ path: 'lib/x.ts' })

      wrapper.unmount()
    })

    it('search-file falls back to the snapshot when the selection is gone', () => {
      const wrapper = mountWithComposable()
      selectInMarkdown('lib/snapshot.ts')
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      // The native action mode cleared the DOM selection before calling in.
      window.getSelection()?.removeAllRanges()
      vi.advanceTimersByTime(0)

      const qq = useQuoteQuestion()
      qq.handleNativeSelectionAction('search-file')
      expect(mockOpenInertPathPicker).toHaveBeenCalledWith({ path: 'lib/snapshot.ts' })

      wrapper.unmount()
    })

    it('ignores an unknown action', () => {
      const wrapper = mountWithComposable()
      selectInMarkdown()
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      const before = qq.expandRequest.value
      qq.handleNativeSelectionAction('delete-everything')

      expect(ctx.stagedQuotes.value).toHaveLength(0)
      expect(qq.expandRequest.value).toBe(before)

      wrapper.unmount()
    })

    it('does not quote a stale selection from a non-quotable region', () => {
      const wrapper = mountWithComposable()
      // A selection in chrome (not a whitelisted container) is never captured,
      // so the snapshot stays empty and the action is a no-op.
      const container = document.createElement('div')
      container.className = 'some-chrome'
      const span = document.createElement('span')
      span.textContent = 'not content'
      container.appendChild(span)
      document.body.appendChild(container)
      const range = document.createRange()
      range.selectNodeContents(span)
      const sel = window.getSelection()
      sel?.removeAllRanges()
      vi.advanceTimersByTime(0)
      sel?.addRange(range)
      vi.advanceTimersByTime(0)
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      qq.handleNativeSelectionAction('quote')

      expect(ctx.stagedQuotes.value).toHaveLength(0)

      wrapper.unmount()
    })

    /**
     * The snapshot must be dropped on an explicit dismissal/commit — otherwise
     * a later native action would quote text the user already dealt with. (It
     * must NOT be dropped on plain selection-collapse, which is what the
     * "falls back to the snapshot" test above covers.)
     */
    it('is cleared by closeSheet so a later action cannot re-quote it', () => {
      const wrapper = mountWithComposable()
      selectInMarkdown()
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      qq.closeSheet()

      window.getSelection()?.removeAllRanges()
      vi.advanceTimersByTime(0)
      qq.handleNativeSelectionAction('quote')

      expect(ctx.stagedQuotes.value).toHaveLength(0)

      wrapper.unmount()
    })

    /**
     * On Android the bar never becomes visible, so none of the dismissal paths
     * run when the user simply switches sessions — the snapshot has to be
     * dropped by the session watcher or the next 引用 would quote the previous
     * session's text.
     */
    it('is cleared when the session changes', async () => {
      const wrapper = mountWithComposable()
      selectInMarkdown()
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      // Switch session: the watcher on currentSessionId fires.
      mockRefs.currentSessionId.value = 'other-session'
      await nextTick()

      const qq = useQuoteQuestion()
      window.getSelection()?.removeAllRanges()
      vi.advanceTimersByTime(0)
      qq.handleNativeSelectionAction('quote')

      expect(ctx.stagedQuotes.value).toHaveLength(0)

      mockRefs.currentSessionId.value = ''
      wrapper.unmount()
    })
  })

  /**
   * On Android the system draws its OWN selection menu, so the in-page bar
   * would be a duplicate — and it renders UNDER that system window anyway.
   * Only the DOM-selection path is suppressed; terminal / CodeMirror /
   * OpenAPI-iframe selections have no native menu and must keep the bar.
   */
  describe('Android suppresses the in-page bar for DOM selections', () => {
    function mountWithComposable() {
      const TestComponent = defineComponent({
        setup() { useQuoteQuestion(); return () => h('div') },
      })
      return mount(TestComponent)
    }

    function selectInMarkdown() {
      const container = document.createElement('div')
      container.className = 'markdown-body'
      container.setAttribute('data-file-path', '/a.md')
      const span = document.createElement('span')
      span.textContent = 'selected code text'
      container.appendChild(span)
      document.body.appendChild(container)
      const range = document.createRange()
      range.selectNodeContents(span)
      const sel = window.getSelection()
      sel?.removeAllRanges()
      vi.advanceTimersByTime(0)
      sel?.addRange(range)
      vi.advanceTimersByTime(0)
    }

    it('hides the bar but still records the quote for the native menu', () => {
      _setPlatformForTest({ isAndroidApp: true })
      const wrapper = mountWithComposable()
      selectInMarkdown()
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      const qq = useQuoteQuestion()
      expect(qq.visible.value).toBe(false)
      // The native menu needs the data even though the bar is hidden.
      expect(ctx.quoteData.value?.text).toBe('selected code text')

      // And the native action works off it.
      qq.handleNativeSelectionAction('quote')
      expect(usePendingTarget().pending.value?.quotes[0].text).toBe('selected code text')

      wrapper.unmount()
    })

    it('shows the bar on web (regression guard for the Android branch)', () => {
      _setPlatformForTest({ isAndroidApp: false })
      const wrapper = mountWithComposable()
      selectInMarkdown()
      document.dispatchEvent(new Event('selectionchange'))
      vi.advanceTimersByTime(150)

      expect(useQuoteQuestion().visible.value).toBe(true)

      wrapper.unmount()
    })

    it('still shows the bar on Android for a programmatic showBar (terminal/CodeMirror)', () => {
      // Terminal xterm / CodeMirror / OpenAPI iframe selections reach the bar
      // via showBar(), not evaluateSelection — there is no native menu for
      // them, so suppressing would remove their only entry point.
      _setPlatformForTest({ isAndroidApp: true })
      const wrapper = mountWithComposable()
      const qq = useQuoteQuestion()
      qq.showBar({ text: 'term text', filePath: '/proj', language: '', startLine: 0, endLine: 0 }, { delay: 0 })
      vi.advanceTimersByTime(0)

      expect(qq.visible.value).toBe(true)

      wrapper.unmount()
    })
  })
})
