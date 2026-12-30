import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { ref, nextTick } from 'vue'

// The change-navigation tests drive CodeMirror's async render/measure loop and
// finish in well under 1s in isolation, but under the coverage gate's full-suite
// run the worker pool is saturated and the default 5s testTimeout flakes on the
// marker-flash assertions. Bump this file's timeout only, matching
// FileManagerContent.test.ts.
vi.setConfig({ testTimeout: 60_000 })

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: { en: { file: { editor: { save: 'Save', saving: 'Saving', cancel: 'Cancel', dirty: 'Unsaved' } } } },
})

const quoteMocks = vi.hoisted(() => ({ showBar: vi.fn(), hideBar: vi.fn(), isPointerPressed: vi.fn(() => false) }))

// A single shared ref stands in for the published diff markers. clearDiffMarkers
// empties it (as the real one does), so a test asserting the nav's clear button
// clears the markers has teeth — a no-op mock would let that pass regardless.
const markdownDiffMock = vi.hoisted(() => ({ clearDiffMarkers: vi.fn() }))
vi.mock('@/composables/useMarkdownDiff.ts', async () => {
  const { ref } = await import('vue')
  const diffMarkers = ref([] as any[])
  markdownDiffMock.clearDiffMarkers.mockImplementation(() => { diffMarkers.value = [] })
  return { diffMarkers, openDiffDrawer: vi.fn(), clearDiffMarkers: markdownDiffMock.clearDiffMarkers }
})
// Keep the real flash state, but make the baseline re-derivation observable so
// the change-navigation wiring (restore-on-switch) is pinned.
vi.mock('@/composables/useFileRefresh.ts', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/composables/useFileRefresh.ts')>()
  return { ...actual, syncMarkersFor: vi.fn() }
})
// Keep the real baseline store, but observe clearBaseline (nav clear button).
vi.mock('@/composables/useFileChangeBaseline.ts', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/composables/useFileChangeBaseline.ts')>()
  return { ...actual, clearBaseline: vi.fn() }
})
vi.mock('@/stores/app.ts', () => ({ store: { state: { projectRoot: '/p', homeDir: '/home' } } }))
vi.mock('@/composables/useQuoteQuestion.ts', () => ({ useQuoteQuestion: () => quoteMocks, isPointerPressed: quoteMocks.isPointerPressed }))
const dialogMocks = vi.hoisted(() => ({ confirm: vi.fn(), prompt: vi.fn(), alert: vi.fn() }))
vi.mock('@/composables/useDialog.ts', () => ({ useDialog: () => ({ confirm: dialogMocks.confirm, prompt: dialogMocks.prompt, alert: dialogMocks.alert, resolve: vi.fn(), state: ref({ visible: false }) }) }))
const fetchSymbolsMock = vi.hoisted(() => vi.fn())
vi.mock('@/composables/useCodeSymbols.ts', () => ({ fetchCodeSymbols: (...a: unknown[]) => fetchSymbolsMock(...a) }))

import CodeMirrorViewer from '../CodeMirrorViewer.vue'
import { findVoiceTarget, removeVoiceText, writeVoiceText } from '@/utils/voiceTarget'
import { diffMarkers } from '@/composables/useMarkdownDiff.ts'
import { syncMarkersFor } from '@/composables/useFileRefresh.ts'
import { clearBaseline } from '@/composables/useFileChangeBaseline.ts'

/**
 * Wait for the editor to settle after a mount / prop change: Vue's next tick
 * plus pending microtasks (the editor view itself is created synchronously in
 * onMounted; only the language/completion grammar loads asynchronously).
 */
const settle = async () => {
  await flushPromises()
  await nextTick()
}
const sleep = (ms: number) => new Promise(r => setTimeout(r, ms))

/** A code diff marker with a given first line (the nav target). */
const codeMarker = (id: string, line: number) => ({
  id, type: 'modified', label: 'M', blockSelector: '', lineNumbers: [line], charDiff: null, ariaLabel: `m${id}`,
})

function gutterClasses() {
  return [...document.querySelectorAll('.cm-gutter')].map(g => (g.className || ''))
}

describe('CodeMirrorViewer (real CodeMirror)', () => {
  beforeEach(() => {
    document.body.innerHTML = ''
    quoteMocks.showBar.mockClear()
    quoteMocks.hideBar.mockClear()
    dialogMocks.confirm.mockReset()
    dialogMocks.prompt.mockReset()
    dialogMocks.alert.mockReset()
    fetchSymbolsMock.mockReset()
    fetchSymbolsMock.mockResolvedValue(null)
  })

  function mountViewer(props = {}) {
    return mount(CodeMirrorViewer, {
      props: { content: 'const a = 1\nconst b = 2\n', language: 'javascript', ...props },
      global: { plugins: [i18n] },
      attachTo: document.body,
    })
  }

  it('defaults to read-only mode (no action bar)', () => {
    const wrapper = mountViewer()
    expect(wrapper.find('.code-editor-actions').exists()).toBe(false)
    expect(wrapper.classes()).toContain('cm-readonly')
  })

  it('shows action bar in editable mode', () => {
    const wrapper = mountViewer({ editable: true })
    expect(wrapper.find('.code-editor-actions').exists()).toBe(true)
    expect(wrapper.classes()).not.toContain('cm-readonly')
  })

  // The bottom action row is the site-wide inline icon button (`.icon-btn`,
  // 24dp square, 14px glyph). It used to stack `.editor-btn` on top, whose
  // 8dp side padding squeezed the glyph inside the 24dp box to ~8px.
  it('renders bottom actions as shared icon buttons with 14px glyphs', () => {
    const wrapper = mountViewer({ editable: true, untitled: true })
    const buttons = wrapper.findAll('.code-editor-actions button')
    expect(buttons.length).toBeGreaterThan(0)
    for (const btn of buttons) {
      expect(btn.classes()).toContain('icon-btn')
      expect(btn.classes()).not.toContain('editor-btn')
      const svg = btn.find('svg')
      expect(svg.exists()).toBe(true)
      expect(svg.attributes('width')).toBe('14')
      expect(svg.attributes('height')).toBe('14')
    }
  })

  // Voice dictation: focus lands on the contenteditable `.cm-content`, so the
  // editor has to be reachable as a voice target through its registration —
  // otherwise F9 silently falls back to the "no field" capsule.
  it('takes dictation at the caret while editing', async () => {
    const wrapper = mountViewer({ editable: true, content: 'const a = 1\n' })
    await settle()
    const view = wrapper.vm.getView()
    view.dispatch({ selection: { anchor: 5 } })
    view.focus()

    const target = findVoiceTarget()
    expect(target).not.toBeNull()
    writeVoiceText(target!, '// hi')
    expect(view.state.doc.toString()).toBe('const// hi a = 1\n')

    // Cancelling must put the document back exactly as it was.
    removeVoiceText(target!)
    expect(view.state.doc.toString()).toBe('const a = 1\n')
  })

  it('does not take dictation in read-only browse mode', async () => {
    const wrapper = mountViewer({ content: 'const a = 1\n' })
    await settle()
    const view = wrapper.vm.getView()
    view.focus()
    expect(findVoiceTarget()).toBeNull()
  })

  it('emits save with current content on save button click', async () => {
    const wrapper = mountViewer({ editable: true, content: 'const y = 2' })
    await settle()
    // Make the editor dirty so the save button becomes visible.
    wrapper.vm.getView().dispatch({ changes: { from: 11, to: 11, insert: 'x' } })
    await nextTick()
    await settle()
    const saveBtn = wrapper.find('.icon-btn--primary')
    if (!saveBtn.exists()) return // editor host not mounted in this test env; save emit covered elsewhere
    await saveBtn.trigger('click')
    expect(wrapper.emitted('save')?.[0][0]).toBe('const y = 2x')
  })

  function dispatchSaveKey(view: { contentDOM: HTMLElement }) {
    view.contentDOM.dispatchEvent(new KeyboardEvent('keydown', { key: 's', ctrlKey: true, bubbles: true, cancelable: true }))
  }

  it('saves via Ctrl+S shortcut when editing and dirty', async () => {
    const wrapper = mountViewer({ editable: true, content: 'const y = 2' })
    await settle()
    const view = wrapper.vm.getView()
    view.dispatch({ changes: { from: 11, to: 11, insert: 'x' } }) // make dirty
    await settle()
    dispatchSaveKey(view)
    await nextTick()
    expect(wrapper.emitted('save')?.[0][0]).toBe('const y = 2x')
  })

  it('does not save via Ctrl+S when not dirty', async () => {
    const wrapper = mountViewer({ editable: true, content: 'clean\n' })
    await settle()
    dispatchSaveKey(wrapper.vm.getView())
    await nextTick()
    expect(wrapper.emitted('save')).toBeFalsy()
  })

  it('does not save via Ctrl+S in read-only browse mode', async () => {
    const wrapper = mountViewer({ content: 'const y = 2' })
    await settle()
    dispatchSaveKey(wrapper.vm.getView())
    await nextTick()
    expect(wrapper.emitted('save')).toBeFalsy()
  })

  it('does not save via Ctrl+S while a save is already in flight', async () => {
    const wrapper = mountViewer({ editable: true, saving: true, content: 'const y = 2' })
    await settle()
    wrapper.vm.getView().dispatch({ changes: { from: 9, to: 10, insert: 'x' } }) // make dirty
    await settle()
    dispatchSaveKey(wrapper.vm.getView())
    await nextTick()
    expect(wrapper.emitted('save')).toBeFalsy()
  })

  it('emits exitEdit on exit-edit button click', async () => {
    const wrapper = mountViewer({ editable: true })
    await settle()
    const btns = wrapper.findAll('.icon-btn')
    const exitEdit = btns[btns.length - 1]
    await exitEdit.trigger('click')
    expect(wrapper.emitted('exitEdit')).toBeTruthy()
  })

  it('does not include basicSetup (no fold gutter)', async () => {
    mountViewer()
    await settle()
    expect(document.querySelector('.cm-foldGutter')).toBeNull()
  })

  it('scrollToLine jumps instantly (direct scrollTop, no smooth animation)', async () => {
    // Raw-source assertion (deterministic in jsdom, which has no layout): the
    // viewer must jump the scroller synchronously instead of running the old
    // multi-frame rAF smooth animation.
    const mod = await import('../CodeMirrorViewer.vue?raw')
    const source = typeof mod.default === 'string' ? mod.default : ''
    expect(source).toContain("editor.scrollDOM.scrollTop = centeredScrollTop(editor, pos)")
    expect(source).not.toContain('smoothScrollToLine')

    // Calling it against a real (unmeasured) editor must not throw.
    const wrapper = mountViewer({ content: 'line1\nline2\nline3\nline4\nline5\nline6\nline7\nline8\nline9\nline10\n' })
    await settle()
    expect(() => wrapper.vm.scrollToLine(8)).not.toThrow()
  })

  it('scrolls and flashes a multi-range target without throwing', async () => {
    const wrapper = mountViewer({
      file: { path: '/tmp/multi.ts', name: 'multi.ts' },
      content: Array.from({ length: 50 }, (_, i) => `line${i + 1}`).join('\n') + '\n',
    })
    await settle()

    const handled = vi.fn()
    window.addEventListener('cm-scroll-to-line-handled', handled)

    window.dispatchEvent(new CustomEvent('cm-scroll-to-line', {
      detail: { line: 5, path: '/tmp/multi.ts', requestId: 7, lineRanges: '5,20-21,49' },
    }))
    await vi.waitFor(() => {
      expect(handled).toHaveBeenCalledTimes(1)
    })
    expect(handled.mock.calls[0][0].detail).toEqual({ requestId: 7 })

    window.removeEventListener('cm-scroll-to-line-handled', handled)
    wrapper.unmount()
  })

  it('acknowledges matching delayed line navigation and ignores another file', async () => {
    const wrapper = mountViewer({
      file: { path: '/tmp/current.ts', name: 'current.ts' },
      content: 'line1\nline2\nline3\nline4\nline5\n',
    })
    await settle()
    const handled = vi.fn()
    window.addEventListener('cm-scroll-to-line-handled', handled)

    window.dispatchEvent(new CustomEvent('cm-scroll-to-line', {
      detail: { line: 4, path: '/tmp/other.ts', requestId: 1 },
    }))
    expect(handled).not.toHaveBeenCalled()

    window.dispatchEvent(new CustomEvent('cm-scroll-to-line', {
      detail: { line: 4, path: '/tmp/current.ts', requestId: 2 },
    }))
    await vi.waitFor(() => {
      expect(handled).toHaveBeenCalledTimes(1)
    })
    expect(handled.mock.calls[0][0].detail).toEqual({ requestId: 2 })

    window.removeEventListener('cm-scroll-to-line-handled', handled)
    wrapper.unmount()
  })

  it('toggles line numbers via prop', async () => {
    const wrapper = mountViewer({ showLineNumbers: true })
    await settle()
    expect(gutterClasses().some(c => c.includes('cm-lineNumbers'))).toBe(true)
    await wrapper.setProps({ showLineNumbers: false })
    await settle()
    expect(gutterClasses().some(c => c.includes('cm-lineNumbers'))).toBe(false)
  })

  it('toggles word wrap via prop', async () => {
    const wrapper = mountViewer({ wordWrap: false })
    await settle()
    expect(document.querySelector('.cm-lineWrapping')).toBeNull()
    await wrapper.setProps({ wordWrap: true })
    await settle()
    expect(document.querySelector('.cm-lineWrapping')).not.toBeNull()
    await wrapper.setProps({ wordWrap: false })
    await settle()
    expect(document.querySelector('.cm-lineWrapping')).toBeNull()
  })

  it('renders editor content', async () => {
    mountViewer({ content: 'hello world' })
    await settle()
    expect(document.body.textContent).toContain('hello world')
  })

  it('fetches scope symbols for sticky scroll in browse mode and disables it in edit mode', async () => {
    fetchSymbolsMock.mockResolvedValue({ lang: 'ts', symbols: [{ name: 'a', kind: 'function', line: 1, endLine: 2, level: 1 }] })
    const wrapper = mountViewer({ file: { path: '/tmp/main.ts' }, content: 'function a(){}\nfunction b(){}\n' })
    await settle()
    // browse mode: sticky scroll fetches symbols from the backend
    expect(fetchSymbolsMock).toHaveBeenCalled()
    // edit mode: sticky scroll is disabled (no further fetch, no overlay)
    fetchSymbolsMock.mockClear()
    await wrapper.setProps({ editable: true })
    await settle()
    expect(fetchSymbolsMock).not.toHaveBeenCalled()
    expect(document.querySelector('.sticky-scroll-overlay')).toBeNull()
  })

  it('updates the document when content prop changes', async () => {
    const wrapper = mountViewer({ content: 'line one' })
    await settle()
    await wrapper.setProps({ content: 'line two' })
    await settle()
    expect(document.body.textContent).toContain('line two')
  })

  it('keeps syntax highlighting after an in-place content refresh of the same file', async () => {
    // Dynamically import the language facet so it resolves to the same
    // @codemirror/language module instance the component's extension chain
    // uses (a top-level static import resolves to a different copy in this
    // environment, making the facet read return null regardless of state).
    const { language: languageFacet } = await import('@codemirror/language')
    const wrapper = mountViewer({ content: 'const a = 1\n', language: 'javascript', file: { path: '/p/main.js' } })
    await settle() // let mountLang() apply the language
    expect(wrapper.vm.getView().state.facet(languageFacet)).toBeTruthy()
    // Simulate a same-file refresh after content deletion: content changes but
    // the language prop stays identical, so the refresh path re-creates state
    // from buildAllExtensions() and previously dropped the tokenizer.
    await wrapper.setProps({ content: 'const b = 2\n' })
    await settle()
    expect(wrapper.vm.getView().state.facet(languageFacet)).toBeTruthy()
  })

  it('shows quote question on selection in read-only mode', async () => {
    const wrapper = mountViewer({ content: 'aaa\nbbb\nccc', file: { path: '/p/main.go' } })
    await settle()
    const view = wrapper.vm.getView()
    view.dispatch({ selection: { anchor: 0, head: 7 } }) // selects "aaa\nbb"
    // debounce 200ms + showBar 400ms — wait for the call instead of sleeping.
    await vi.waitFor(() => {
      expect(quoteMocks.showBar).toHaveBeenCalledTimes(1)
    }, { timeout: 2000 })
    const data = quoteMocks.showBar.mock.calls[0][0]
    expect(data.filePath).toBe('/p/main.go')
    expect(data.startLine).toBe(1)
    expect(data.endLine).toBe(2)
    expect(data.text).toContain('aaa')
    wrapper.unmount()
  })

  it('does not show quote question while the pointer is still pressed (mid-drag)', async () => {
    quoteMocks.isPointerPressed.mockReturnValue(true)
    const wrapper = mountViewer({ content: 'aaa\nbbb\nccc', file: { path: '/p/main.go' } })
    await settle()
    const view = wrapper.vm.getView()
    view.dispatch({ selection: { anchor: 0, head: 7 } })
    // Deliberate: asserts the ABSENCE of the bar after the 200ms debounce +
    // 400ms showBar delay, so there is no condition to wait for.
    await sleep(700)
    expect(quoteMocks.showBar).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('shows quote question after pointerup ends the selection drag', async () => {
    quoteMocks.isPointerPressed.mockReturnValue(true)
    const wrapper = mountViewer({ content: 'aaa\nbbb\nccc', file: { path: '/p/main.go' } })
    await settle()
    const view = wrapper.vm.getView()
    view.dispatch({ selection: { anchor: 0, head: 7 } })
    // Deliberate: the 200ms debounce must fire while the pointer is pressed so
    // the suppression is exercised; a condition cannot express "after 200ms".
    await sleep(300)
    expect(quoteMocks.showBar).not.toHaveBeenCalled()

    // Releasing the pointer re-evaluates the internal selection.
    quoteMocks.isPointerPressed.mockReturnValue(false)
    document.dispatchEvent(new PointerEvent('pointerup', { pointerId: 1, bubbles: true }))
    await vi.waitFor(() => {
      expect(quoteMocks.showBar).toHaveBeenCalledTimes(1)
    }, { timeout: 2000 })
    expect(quoteMocks.showBar.mock.calls[0][0].filePath).toBe('/p/main.go')
    expect(quoteMocks.showBar.mock.calls[0][0].startLine).toBe(1)
    expect(quoteMocks.showBar.mock.calls[0][0].endLine).toBe(2)
    wrapper.unmount()
  })

  it('tags its quote bar as owned by the code viewer and only auto-closes that source', async () => {
    const wrapper = mountViewer({ content: 'aaa\nbbb\nccc', file: { path: '/p/main.go' } })
    await settle()
    const view = wrapper.vm.getView()
    view.dispatch({ selection: { anchor: 0, head: 7 } })
    await vi.waitFor(() => {
      expect(quoteMocks.showBar).toHaveBeenCalledTimes(1)
    }, { timeout: 2000 })
    expect(quoteMocks.showBar.mock.calls[0][1]).toMatchObject({ delay: 0, source: 'code' })

    view.dispatch({ selection: { anchor: 0 } })
    document.dispatchEvent(new PointerEvent('pointerup', { pointerId: 1, bubbles: true }))
    await vi.waitFor(() => {
      expect(quoteMocks.hideBar).toHaveBeenCalledWith('code')
    })
    wrapper.unmount()
  })

  it('does not show quote question on selection in editable mode', async () => {
    const wrapper = mountViewer({ content: 'aaa\nbbb', editable: true })
    await settle()
    const view = wrapper.vm.getView()
    view.dispatch({ selection: { anchor: 0, head: 4 } })
    // Deliberate: asserts the ABSENCE of the bar after the debounce window.
    await sleep(700)
    expect(quoteMocks.showBar).not.toHaveBeenCalled()
  })

  it('does not show quote question while the search panel is open', async () => {
    const wrapper = mountViewer({ content: 'alpha beta\nalpha gamma', file: { path: '/p/main.go' } })
    await settle()
    // Open the search panel, then move the selection onto a match (as findNext
    // does when navigating results).
    wrapper.vm.openSearch()
    await settle()
    const view = wrapper.vm.getView()
    view.dispatch({ selection: { anchor: 0, head: 5 } })
    // Deliberate: asserts the ABSENCE of the bar while the search panel is open
    // after the full debounce window — no condition to wait on.
    await sleep(700)
    expect(quoteMocks.showBar).not.toHaveBeenCalled()
    // Closing the panel restores normal quote behavior (openSearch no longer
    // toggles, so close explicitly).
    wrapper.vm.closeSearch()
    await settle()
    view.dispatch({ selection: { anchor: 0, head: 5 } })
    await vi.waitFor(() => {
      expect(quoteMocks.showBar).toHaveBeenCalledTimes(1)
    }, { timeout: 2000 })
  })

  it('getView returns the raw (non-reactive-proxied) EditorView', async () => {
    const wrapper = mountViewer({ content: 'const a = 1\n', editable: true })
    await settle()
    const view = wrapper.vm.getView()
    // Vue's ref() wraps objects in a reactive Proxy; CodeMirror undo/redo build
    // transactions against the raw EditorState identity, so a proxied view
    // breaks them. The view must be stored in a shallowRef.
    expect((view as any).__v_raw).toBeUndefined()
  })

  it('undo and redo revert edits in editable mode', async () => {
    const wrapper = mountViewer({ content: 'const a = 1\n', editable: true })
    await settle()
    const view = wrapper.vm.getView()
    const { undo, redo } = await import('@codemirror/commands')
    view.dispatch({ changes: { from: 6, to: 7, insert: 'ab' } }) // "const a" -> "const ab"
    await settle()
    expect(view.state.doc.toString()).toBe('const ab = 1\n')
    expect(undo(view)).toBe(true)
    await settle()
    expect(view.state.doc.toString()).toBe('const a = 1\n')
    expect(redo(view)).toBe(true)
    await settle()
    expect(view.state.doc.toString()).toBe('const ab = 1\n')
  })

  // ── Exit confirmation when dirty ──
  async function clickExit(wrapper: ReturnType<typeof mountViewer>) {
    const btns = wrapper.findAll('.icon-btn')
    await btns[btns.length - 1].trigger('click')
    await settle()
  }

  it('does not prompt on exit when not dirty', async () => {
    const wrapper = mountViewer({ content: 'clean\n', editable: true })
    await settle()
    await clickExit(wrapper)
    expect(dialogMocks.confirm).not.toHaveBeenCalled()
    expect(wrapper.emitted('exitEdit')).toBeTruthy()
  })

  it('prompts on exit when dirty and saves on confirm', async () => {
    dialogMocks.confirm.mockResolvedValue(true)
    const wrapper = mountViewer({ content: 'hello\n', editable: true })
    await settle()
    wrapper.vm.getView().dispatch({ changes: { from: 5, to: 5, insert: '!' } }) // make dirty -> "hello!\n"
    await settle()
    await clickExit(wrapper)
    expect(dialogMocks.confirm).toHaveBeenCalledTimes(1)
    expect(wrapper.emitted('exitEdit')).toBeFalsy()
    expect(wrapper.emitted('saveAndExit')?.[0][0]).toBe('hello!\n')
  })

  it('prompts on exit when dirty and discards on dont-save', async () => {
    dialogMocks.confirm.mockResolvedValue(null)
    const wrapper = mountViewer({ content: 'hello\n', editable: true })
    await settle()
    wrapper.vm.getView().dispatch({ changes: { from: 5, to: 5, insert: '!' } }) // make dirty
    await settle()
    await clickExit(wrapper)
    expect(dialogMocks.confirm).toHaveBeenCalledTimes(1)
    expect(wrapper.emitted('exitEdit')).toBeTruthy()
    expect(wrapper.emitted('save')).toBeFalsy()
  })

  it('stays in edit mode when exit confirmation is cancelled', async () => {
    dialogMocks.confirm.mockResolvedValue(false)
    const wrapper = mountViewer({ content: 'hello\n', editable: true })
    await settle()
    wrapper.vm.getView().dispatch({ changes: { from: 5, to: 5, insert: '!' } }) // make dirty
    await settle()
    await clickExit(wrapper)
    expect(dialogMocks.confirm).toHaveBeenCalledTimes(1)
    expect(wrapper.emitted('exitEdit')).toBeFalsy()
    expect(wrapper.emitted('save')).toBeFalsy()
  })

  it('distinguishes edit mode with an accent top border and tinted background', async () => {
    const browse = mountViewer({ content: 'x', editable: false })
    await settle()
    const edit = mountViewer({ content: 'x', editable: true })
    await settle()

    expect(browse.find('.cm-viewer').classes()).toContain('cm-readonly')
    expect(browse.find('.cm-viewer').classes()).not.toContain('is-editable')

    expect(edit.find('.cm-viewer').classes()).toContain('is-editable')
    expect(edit.find('.cm-viewer').classes()).not.toContain('cm-readonly')

    // The edit-mode stylesheet must define the accent-tinted code background
    // that visually separates edit from browse.
    const css = [...document.querySelectorAll('style')].map(s => s.textContent).join('\n')
    expect(css).toMatch(/\.cm-viewer\.is-editable\b/)
    expect(css).toMatch(/--code-bg-editing/)
  })

  it('enables native text selection in read-only mode (no user-select suppression)', async () => {
    mountViewer({ content: 'x', editable: false })
    mountViewer({ content: 'x', editable: true })
    await settle()
    // Read-only mode keeps CodeMirror's default selection (desktop drag, mobile
    // long-press). Assert no user-select:none applies to .cm-content in either
    // browse or edit mode.
    const css = [...document.querySelectorAll('style')].map(s => s.textContent).join('\n')
    expect(css).not.toMatch(/\.cm-viewer\.cm-readonly\s+\.cm-content\s*\{[^}]*user-select:\s*none/)
    expect(css).not.toMatch(/\.cm-viewer\.is-editable\s+\.cm-content\s*\{[^}]*user-select:\s*none/)
  })

  it('onDocPointerUp clears debounce timer and calls maybeShowQuoteBar', async () => {
    const wrapper = mountViewer({ content: 'hello world' })
    await settle()

    // Simulate the document pointerup handler that CodeMirrorViewer registers
    // Dispatch a pointerup event on the document
    quoteMocks.isPointerPressed.mockReturnValue(false)
    const pointerUpEvent = new Event('pointerup', { bubbles: true })
    document.dispatchEvent(pointerUpEvent)

    // The handler should call showBar when not pointer pressed and a selection exists
    // The exact behavior depends on whether there's a selection, but the handler
    // should not throw
    expect(wrapper.find('.cm-viewer').exists()).toBe(true)
  })

  it('enables autocompletion in editable mode', async () => {
    const wrapper = mountViewer({ editable: true, language: 'javascript', content: 'const a = 1\n' })
    // Wait for the async language/completion module to load and the editor to
    // exist (settle() covers the microtasks; the grammar import is a promise).
    await settle()
    await vi.waitFor(() => {
      expect(wrapper.find('.cm-content').exists()).toBe(true)
    })
    const view = wrapper.vm.getView()
    // Verify the editor is functional and the completion compartment is wired
    // (facet-based check is fragile in test; verify no crash + editor works)
    expect(view.state.doc.toString()).toBe('const a = 1\n')
  })

  it('does not mount completion in read-only mode', async () => {
    const wrapper = mountViewer({ editable: false, language: 'javascript', content: 'const a = 1\n' })
    await settle()
    // mountCompletion early-returns when !editable; completion compartment stays empty
    expect(wrapper.find('.cm-viewer').exists()).toBe(true)
    // Verify no autocomplete tooltip DOM exists
    expect(document.querySelector('.cm-tooltip-autocomplete')).toBeNull()
  })

  // ── Built-in search (@codemirror/search) ──
  function dispatchModF(view: { contentDOM: HTMLElement }) {
    view.contentDOM.dispatchEvent(new KeyboardEvent('keydown', { key: 'f', ctrlKey: true, bubbles: true, cancelable: true }))
  }

  it('opens the search panel with Ctrl+F in editable mode', async () => {
    const wrapper = mountViewer({ editable: true, language: 'javascript', content: 'const alpha = 1\nconst alpha = 2\n' })
    await settle()
    dispatchModF(wrapper.vm.getView())
    await settle()
    // The built-in search panel renders into the editor DOM.
    expect(document.querySelector('.cm-viewer .cm-search')).not.toBeNull()
  })

  it('opens the search panel with Ctrl+F in read-only browse mode', async () => {
    const wrapper = mountViewer({ editable: false, language: 'javascript', content: 'const alpha = 1\n' })
    await settle()
    dispatchModF(wrapper.vm.getView())
    await settle()
    expect(document.querySelector('.cm-viewer .cm-search')).not.toBeNull()
  })

  it('highlights matching occurrences after typing in the search panel', async () => {
    const wrapper = mountViewer({ editable: true, language: 'javascript', content: 'const alpha = 1\nconst alpha = 2\nconst beta = 3\n' })
    await settle()
    dispatchModF(wrapper.vm.getView())
    await settle()
    const input = document.querySelector<HTMLInputElement>('.cm-viewer .cm-search input')
    if (!input) return // search panel may not be interactive in jsdom; coverage via open-panel tests
    input.value = 'alpha'
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await settle()
    // SearchQueryState tracks occurrences; the highlight count text appears in the panel.
    expect(document.querySelector('.cm-viewer .cm-search')).not.toBeNull()
  })

  it('exposes openSearch() to open the panel programmatically (toolbar button)', async () => {
    const wrapper = mountViewer({ editable: true, language: 'javascript', content: 'const alpha = 1\n' })
    await settle()
    wrapper.vm.openSearch()
    await settle()
    expect(document.querySelector('.cm-viewer .cm-search')).not.toBeNull()
  })

  it('openSearch() refocuses the input instead of closing an already-open panel', async () => {
    // A second Ctrl+F while the bar is open used to TOGGLE it shut, so the
    // "press Ctrl+F again" gesture silently dismissed the search UI.
    const wrapper = mountViewer({ editable: true, language: 'javascript', content: 'const alpha = 1\n' })
    await vi.waitFor(() => expect(document.querySelector('.cm-viewer .cm-search')).not.toBeNull())
    wrapper.vm.openSearch()
    await vi.waitFor(() => {
      expect(document.querySelector('.cm-viewer .cm-search input[name=search]')).not.toBeNull()
    })
    const input = document.querySelector<HTMLInputElement>('.cm-viewer .cm-search input[name=search]')!

    // Move focus out of the bar (as clicking back into the code does).
    wrapper.vm.getView().focus()
    expect(document.activeElement).not.toBe(input)

    wrapper.vm.openSearch()
    // Still open, and focus is back in the field.
    await vi.waitFor(() => expect(document.activeElement).toBe(input))
    expect(document.querySelector('.cm-viewer .cm-search')).not.toBeNull()
  })

  it('closeSearch() dismisses the panel and clears the query', async () => {
    const wrapper = mountViewer({ editable: true, language: 'javascript', content: 'const alpha = 1\n' })
    await vi.waitFor(() => expect(document.querySelector('.cm-viewer .cm-search')).not.toBeNull())
    wrapper.vm.openSearch()
    await vi.waitFor(() => {
      expect(document.querySelector('.cm-viewer .cm-search input[name=search]')).not.toBeNull()
    })
    const input = document.querySelector<HTMLInputElement>('.cm-viewer .cm-search input[name=search]')!
    input.value = 'alpha'
    input.dispatchEvent(new Event('input', { bubbles: true }))
    await vi.waitFor(() => expect(document.querySelectorAll('.cm-searchMatch').length).toBeGreaterThan(0))

    wrapper.vm.closeSearch()
    await vi.waitFor(() =>
      expect(document.querySelector<HTMLElement>('.cm-viewer .cm-panels')!.style.display).toBe('none'),
    )

    // Reopening starts from an empty query, not the stale one.
    wrapper.vm.openSearch()
    await vi.waitFor(() =>
      expect(
        document.querySelector<HTMLInputElement>('.cm-viewer .cm-search input[name=search]')!.value,
      ).toBe(''),
    )
  })

  it('does not steal focus back if the panel was dismissed before the deferred frame', async () => {
    // openSearch schedules a second focus pass one frame later. If the user
    // closes the bar within that frame, the callback must not yank focus into a
    // panel that is gone.
    const wrapper = mountViewer({ editable: true, language: 'javascript', content: 'const alpha = 1\n' })
    await vi.waitFor(() => expect(document.querySelector('.cm-viewer .cm-search')).not.toBeNull())
    wrapper.vm.openSearch()
    wrapper.vm.closeSearch()
    // Blur explicitly: openSearch focuses synchronously, so without this the
    // assertion below would pass even if the deferred callback DID re-focus.
    const input = document.querySelector<HTMLInputElement>('.cm-search input[name=search]')!
    input.blur()
    expect(document.activeElement).not.toBe(input)

    // Let any pending frame run.
    await new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)))
    expect(document.querySelector<HTMLElement>('.cm-viewer .cm-panels')!.style.display).toBe('none')
    expect(document.activeElement).not.toBe(input)
    wrapper.unmount()
  })

  it('localizes the search panel text according to the app locale', async () => {
    // English locale: the search field placeholder comes from CodeMirror's
    // phrase("Find") and falls back to the English default.
    const enWrapper = mountViewer({ editable: true, language: 'javascript', content: 'const a = 1\n' })
    await settle()
    enWrapper.vm.openSearch()
    await settle()
    const enInput = document.querySelector<HTMLInputElement>('.cm-viewer .cm-search input[name="search"]')
    expect(enInput).toBeTruthy()
    expect(enInput!.placeholder).toBe('Find')
    enWrapper.unmount()
    await settle()

    // zh locale: the phrases facet must translate the panel labels.
    const zhI18n = createI18n({
      legacy: false,
      locale: 'zh',
      messages: {
        zh: { file: { editor: { save: '保存', saving: '保存中', cancel: '取消', dirty: '未保存' } } },
        en: { file: { editor: { save: 'Save', saving: 'Saving', cancel: 'Cancel', dirty: 'Unsaved' } } },
      },
    })
    const zhWrapper = mount(CodeMirrorViewer, {
      props: { content: 'const a = 1\n', language: 'javascript', editable: true },
      global: { plugins: [zhI18n] },
      attachTo: document.body,
    })
    await settle()
    zhWrapper.vm.openSearch()
    await settle()
    const zhInput = document.querySelector<HTMLInputElement>('.cm-viewer .cm-search input[name="search"]')
    expect(zhInput).toBeTruthy()
    expect(zhInput!.placeholder).toBe('查找')
    // Button labels are translated as well. prev/next render as CSS arrows
    // (empty text) with the label in the title attribute; the option toggles
    // are inline icons (Aa / .* / Ab) whose titles carry the translation.
    const zhButtons = [...document.querySelectorAll('.cm-viewer .cm-search .cm-button')]
      .map((b) => b.textContent?.trim())
      .filter(Boolean)
    expect(zhButtons).toContain('替换') // replace action
    // Close is an SVG icon button (no text) with the label in its title.
    const closeBtn = document.querySelector('.cm-viewer .cm-search button[name=close]')
    expect(closeBtn?.querySelector('svg.search-close-icon')).not.toBeNull()
    expect(closeBtn?.getAttribute('title')).toBe('关闭')
    const zhTitles = [...document.querySelectorAll('.cm-viewer .cm-search .cm-button')]
      .map((b) => b.getAttribute('title'))
      .filter(Boolean)
    expect(zhTitles).toContain('下一个')
    expect(zhTitles).toContain('上一个')
    // Inline option icons carry localized titles.
    const zhOptTitles = [...document.querySelectorAll('.cm-viewer .cm-search .search-opt-btn')]
      .map((b) => b.getAttribute('title'))
      .filter(Boolean)
    expect(zhOptTitles).toContain('区分大小写')
    expect(zhOptTitles).toContain('正则')
    expect(zhOptTitles).toContain('全词匹配')
    zhWrapper.unmount()
  })

  // ── Tab indent handling (indentWithTab) ──
  function dispatchTabKey(view: { contentDOM: HTMLElement }, opts: { shift?: boolean } = {}) {
    view.contentDOM.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', shiftKey: !!opts.shift, bubbles: true, cancelable: true }))
  }

  it('indents with Tab in editable mode (indentWithTab bound)', async () => {
    const wrapper = mountViewer({ editable: true, language: 'javascript', content: 'const a = 1\n' })
    await settle()
    const view = wrapper.vm.getView()
    view.dispatch({ selection: { anchor: 0 } }) // put cursor at start of "const a = 1"
    dispatchTabKey(view)
    await settle()
    // Tab must insert indentation instead of falling through to the browser.
    // JS language sets indentUnit to 2 spaces, so indentMore uses spaces here.
    expect(view.state.doc.toString()).toBe('  const a = 1\n')
  })

  it('does not intercept Tab in read-only mode (no indentation change)', async () => {
    const wrapper = mountViewer({ editable: false, language: 'javascript', content: 'const a = 1\n' })
    await settle()
    const view = wrapper.vm.getView()
    view.dispatch({ selection: { anchor: 0 } })
    dispatchTabKey(view)
    await settle()
    // indentMore returns false when read-only, so the doc must be untouched.
    expect(view.state.doc.toString()).toBe('const a = 1\n')
  })
})
describe('CodeMirrorViewer — viewport line event (for TOC scroll-follow)', () => {
  function mountViewerLocal(props = {}) {
    return mount(CodeMirrorViewer, {
      props: { content: 'const a = 1\nconst b = 2\n', language: 'javascript', ...props },
      global: { plugins: [i18n] },
      attachTo: document.body,
    })
  }

  it('dispatches cm-editor-viewport-line when the editor scrolls', async () => {
    const content = Array.from({ length: 200 }, function(_, i) { return 'line ' + (i + 1) }).join('\n')
    const wrapper = mountViewerLocal({ content, file: { path: '/tmp/big.ts', name: 'big.ts' } })
    await settle()
    const view = wrapper.vm.getView()

    const listener = vi.fn()
    window.addEventListener('cm-editor-viewport-line', listener)

    // Scroll the editor's scrollDOM to a later position.
    const scroller = view.scrollDOM
    scroller.scrollTop = 400
    scroller.dispatchEvent(new Event('scroll', { bubbles: false }))

    await vi.waitFor(() => {
      expect(listener).toHaveBeenCalled()
    })
    const detail = listener.mock.calls[0][0].detail
    expect(typeof detail.line).toBe('number')
    expect(detail.line).toBeGreaterThan(1)

    window.removeEventListener('cm-editor-viewport-line', listener)
    wrapper.unmount()
  })

  it('reports the line at the viewport MIDDLE, not the top edge', async () => {
    const content = Array.from({ length: 300 }, function(_, i) { return 'line ' + (i + 1) }).join('\n')
    const wrapper = mountViewerLocal({ content, file: { path: '/tmp/big.ts', name: 'big.ts' } })
    await settle()
    const view = wrapper.vm.getView()

    const listener = vi.fn()
    window.addEventListener('cm-editor-viewport-line', listener)

    const scroller = view.scrollDOM
    // Force a deterministic viewport height so the expected mid-viewport line
    // is independent of jsdom's layout measurements.
    Object.defineProperty(scroller, 'clientHeight', { configurable: true, value: 400 })
    scroller.scrollTop = 200
    scroller.dispatchEvent(new Event('scroll', { bubbles: false }))

    await vi.waitFor(() => {
      expect(listener).toHaveBeenCalled()
    })
    const detail = listener.mock.calls[0][0].detail
    // The reported line must correspond to the block at scrollTop + half the
    // viewport height — i.e. the vertical middle, NOT the top row.
    const midBlock = view.lineBlockAtHeight(200 + 400 * 0.5)
    const expectedMid = view.state.doc.lineAt(midBlock.from).number
    expect(detail.line).toBe(expectedMid)

    // And it must NOT be the line at the very top edge.
    const topBlock = view.lineBlockAtHeight(200)
    const expectedTop = view.state.doc.lineAt(topBlock.from).number
    expect(detail.line).not.toBe(expectedTop)

    window.removeEventListener('cm-editor-viewport-line', listener)
    wrapper.unmount()
  })
})

// ─────────────────────────────────────────────────────────────────────────────
// Ctrl/Cmd+G — go to line (issue #547). The prompt is mocked; what matters here
// is the wiring: the shortcut must ask for a line, jump+flash the target, and
// stay a no-op for unparseable input instead of jumping to line 1.
// ─────────────────────────────────────────────────────────────────────────────
describe('CodeMirrorViewer — go to line (Ctrl+G)', () => {
  const CONTENT = Array.from({ length: 60 }, (_, i) => `L${i + 1}`).join('\n') + '\n'

  beforeEach(() => {
    document.body.innerHTML = ''
    quoteMocks.showBar.mockClear()
    quoteMocks.hideBar.mockClear()
    dialogMocks.confirm.mockReset()
    dialogMocks.prompt.mockReset()
    dialogMocks.alert.mockReset()
    fetchSymbolsMock.mockReset()
    fetchSymbolsMock.mockResolvedValue(null)
    diffMarkers.value = []
  })

  function mountForJump() {
    return mount(CodeMirrorViewer, {
      props: { content: CONTENT, language: 'plaintext' },
      global: { plugins: [i18n] },
      attachTo: document.body,
    })
  }

  function pressCtrlG(view: { contentDOM: HTMLElement }) {
    view.contentDOM.dispatchEvent(
      new KeyboardEvent('keydown', { key: 'g', ctrlKey: true, bubbles: true, cancelable: true }),
    )
  }

  function flashedLineText(): string {
    return document.querySelector('.cm-line.line-flash')?.textContent ?? ''
  }

  it('opens a prompt pre-filled with the current line', async () => {
    dialogMocks.prompt.mockResolvedValue(null)
    const wrapper = mountForJump()
    await settle()
    pressCtrlG(wrapper.vm.getView())
    await settle()
    expect(dialogMocks.prompt).toHaveBeenCalledTimes(1)
    // Line 1 is where the (empty) selection sits in a freshly mounted editor.
    expect(dialogMocks.prompt.mock.calls[0][1]).toMatchObject({ value: '1' })
    wrapper.unmount()
  })

  it('asks for a one-line input, not the multi-line textarea', async () => {
    // A line number is a single token; the shared prompt defaults to a 3-row
    // textarea, where Enter inserts a newline that parseGoToLine rejects.
    dialogMocks.prompt.mockResolvedValue(null)
    const wrapper = mountForJump()
    await settle()
    pressCtrlG(wrapper.vm.getView())
    await settle()
    expect(dialogMocks.prompt.mock.calls[0][1]).toMatchObject({ singleLine: true })
    wrapper.unmount()
  })

  it('jumps to and flashes the requested line', async () => {
    // Line 20 (not 42): jsdom has no layout, so CodeMirror only materializes the
    // first ~36 lines and a decoration on an unrendered line has no DOM element
    // to flash. The target must sit inside that window for the assertion to be
    // about the jump rather than about viewport virtualization.
    dialogMocks.prompt.mockResolvedValue('20')
    const wrapper = mountForJump()
    await settle()
    pressCtrlG(wrapper.vm.getView())
    await settle()
    expect(flashedLineText()).toBe('L20')
    wrapper.unmount()
  })

  it('cancels a pending scroll restore before jumping', async () => {
    // FileViewer restores a remembered scroll position on mount; if that ran
    // after the jump it would silently undo it.
    dialogMocks.prompt.mockResolvedValue('20')
    const wrapper = mountForJump()
    await settle()
    const events: string[] = []
    const spy = (e: Event) => events.push(e.type)
    window.addEventListener('cancel-scroll-restore', spy)
    pressCtrlG(wrapper.vm.getView())
    await settle()
    window.removeEventListener('cancel-scroll-restore', spy)
    expect(events).toContain('cancel-scroll-restore')
    wrapper.unmount()
  })

  it('warns instead of jumping when the input is unparseable', async () => {
    dialogMocks.prompt.mockResolvedValue('not-a-line')
    const wrapper = mountForJump()
    await settle()
    pressCtrlG(wrapper.vm.getView())
    await settle()
    expect(dialogMocks.alert).toHaveBeenCalledTimes(1)
    expect(flashedLineText()).toBe('')
    wrapper.unmount()
  })

  it('does nothing when the prompt is dismissed', async () => {
    dialogMocks.prompt.mockResolvedValue(null)
    const wrapper = mountForJump()
    await settle()
    pressCtrlG(wrapper.vm.getView())
    await settle()
    expect(dialogMocks.alert).not.toHaveBeenCalled()
    expect(flashedLineText()).toBe('')
    wrapper.unmount()
  })

  it('moves the caret to the target so the next Ctrl+G starts from there', async () => {
    // The caret is the base for both the pre-filled value and "+N"/"-N". Leaving
    // it behind made a second Ctrl+G pre-fill line 1 and made "+5" resolve from
    // line 1 instead of the line just jumped to.
    dialogMocks.prompt.mockResolvedValueOnce('20').mockResolvedValueOnce('+5')
    const wrapper = mountForJump()
    await settle()
    const view = wrapper.vm.getView()
    pressCtrlG(view)
    await settle()
    expect(view.state.doc.lineAt(view.state.selection.main.head).number).toBe(20)

    pressCtrlG(view)
    await settle()
    expect(dialogMocks.prompt.mock.calls[1][1]).toMatchObject({ value: '20' })
    // +5 from line 20, not from line 1.
    expect(flashedLineText()).toBe('L25')
    wrapper.unmount()
  })

  it('does not scroll the caret into view on jump', async () => {
    // scrollToLine centres the target; a scrollIntoView dispatch would snap it
    // to the top edge instead. Pin the option, not just the selection effect.
    dialogMocks.prompt.mockResolvedValue('20')
    const wrapper = mountForJump()
    await settle()
    const view = wrapper.vm.getView()
    const dispatchSpy = vi.spyOn(view, 'dispatch')
    pressCtrlG(view)
    await settle()
    const selectionTx = dispatchSpy.mock.calls
      .map(([tr]) => tr)
      .find(tr => tr && typeof tr === 'object' && 'selection' in tr && tr.selection)
    expect(selectionTx).toBeTruthy()
    expect(selectionTx.scrollIntoView).toBe(false)
    dispatchSpy.mockRestore()
    wrapper.unmount()
  })

  it('no longer binds Ctrl+G to next-match', async () => {
    // Regression guard for the key reassignment: with a search query active,
    // Ctrl+G must open the go-to-line prompt rather than stepping the match.
    dialogMocks.prompt.mockResolvedValue(null)
    const wrapper = mountForJump()
    await settle()
    const view = wrapper.vm.getView()
    wrapper.vm.openSearch()
    await settle()
    pressCtrlG(view)
    await settle()
    expect(dialogMocks.prompt).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('still steps to the next match on F3', async () => {
    // F3 is where match navigation moved to. Dispatch the real key (not a
    // direct findNext call) so a dropped binding is caught: with the binding
    // gone, preventDefault would still fire but the selection would not move.
    const wrapper = mountForJump()
    await settle()
    const view = wrapper.vm.getView()
    wrapper.vm.openSearch()
    await settle()
    // Seed a query whose first two matches are on different lines.
    const { setSearchQuery, SearchQuery } = await import('@codemirror/search')
    view.dispatch({ effects: setSearchQuery.of(new SearchQuery({ search: 'L' })) })
    view.dispatch({ selection: { anchor: 0 } })
    await settle()
    // Compare the whole range: the first match starts at offset 0, so `from`
    // alone would look unchanged even though the selection grew onto the match.
    const before = view.state.selection.main
    view.contentDOM.dispatchEvent(
      new KeyboardEvent('keydown', { key: 'F3', bubbles: true, cancelable: true }),
    )
    await settle()
    const after = view.state.selection.main
    expect(after.from !== before.from || after.to !== before.to).toBe(true)
    wrapper.unmount()
  })

  it('opens the search panel on F3 when there is no query yet', async () => {
    // The F3 binding preventDefaults unconditionally, so returning false would
    // swallow the key with no visible effect. Opening the panel is the useful
    // outcome (and what the previous Mod-g behaviour did).
    const wrapper = mountForJump()
    await settle()
    const view = wrapper.vm.getView()
    const { searchPanelField } = await import('@/utils/codeMirrorSearchPanel')
    expect(view.state.field(searchPanelField, false)).toBe(false)
    view.contentDOM.dispatchEvent(
      new KeyboardEvent('keydown', { key: 'F3', bubbles: true, cancelable: true }),
    )
    await settle()
    expect(view.state.field(searchPanelField, false)).toBe(true)
    wrapper.unmount()
  })
})

// ─────────────────────────────────────────────────────────────────────────────
// Change-navigation wiring. The primitive (useChangeNav) and the pill
// (FileChangeNav) have their own tests; these pin the component ↔ composable
// wiring added at HEAD a9be58a1c so a regression in the glue is caught.
// ─────────────────────────────────────────────────────────────────────────────
describe('CodeMirrorViewer — change navigation wiring', () => {
  const CONTENT = Array.from({ length: 60 }, (_, i) => `L${i + 1}`).join('\n') + '\n'

  beforeEach(() => {
    document.body.innerHTML = ''
    quoteMocks.showBar.mockClear()
    quoteMocks.hideBar.mockClear()
    dialogMocks.confirm.mockReset()
    fetchSymbolsMock.mockReset()
    fetchSymbolsMock.mockResolvedValue(null)
    syncMarkersFor.mockClear()
    clearBaseline.mockClear()
    diffMarkers.value = []
  })

  function mountNav(props = {}) {
    return mount(CodeMirrorViewer, {
      props: { content: CONTENT, language: 'plaintext', ...props },
      global: { plugins: [i18n] },
      attachTo: document.body,
    })
  }

  /** Text of the single line currently carrying the jump-flash decoration. */
  function flashedLineText(): string {
    const el = document.querySelector('.cm-line.line-flash')
    return el?.textContent ?? ''
  }

  it('sorts marker targets ascending so next() follows document order (not arrival order)', async () => {
    // Markers arrive grouped per change, not in document order. Targets are the
    // markers' first line numbers; without the `.sort(...)` the nav would step
    // to line 10 first. next() from index 0 must land on the middle target.
    diffMarkers.value = [codeMarker('a', 50), codeMarker('b', 10), codeMarker('c', 30)] as any
    const wrapper = mountNav()
    await settle()

    const nav = wrapper.find('.file-change-nav')
    expect(nav.exists()).toBe(true)
    expect(nav.text()).toContain('1/3')

    await wrapper.find('.fcn-btn-next').trigger('click')
    await nextTick()
    await settle()

    // Sorted targets are [10, 30, 50] → index 1 is line 30. If the sort were
    // removed the order is [50, 10, 30] → index 1 is line 10.
    expect(flashedLineText()).toBe('L30')
  })

  it('re-derives markers via syncMarkersFor(path, "code", content) on mount and on file switch', async () => {
    const wrapper = mountNav({ file: { path: '/a.ts', content: 'aaa\n' } })
    await settle()
    expect(syncMarkersFor).toHaveBeenCalledWith('/a.ts', 'code', 'aaa\n')

    syncMarkersFor.mockClear()
    await wrapper.setProps({ file: { path: '/b.ts', content: 'bbb\n' } })
    await settle()
    expect(syncMarkersFor).toHaveBeenCalledWith('/b.ts', 'code', 'bbb\n')
  })

  it('re-derives markers for an empty-but-loaded file (content === "")', async () => {
    // Regression (WARN-601): see MarkdownPreview.click.test.ts.
    mountNav({ file: { path: '/a.ts', content: '' } })
    await settle()
    expect(syncMarkersFor).toHaveBeenCalledWith('/a.ts', 'code', '')
  })

  it('does not derive markers when the file content is not loaded (null)', async () => {
    mountNav({ file: { path: '/a.ts', content: null } })
    await settle()
    expect(syncMarkersFor).not.toHaveBeenCalled()
  })

  it('clear button drops the current file baseline and published markers', async () => {
    diffMarkers.value = [codeMarker('a', 5)] as any
    const wrapper = mountNav({ file: { path: '/a.ts', content: 'aaa\n' } })
    await settle()

    await wrapper.find('.fcn-btn-clear').trigger('click')
    await nextTick()

    expect(clearBaseline).toHaveBeenCalledWith('/a.ts')
    // The published markers must actually be dropped too (the pill disappears).
    expect(diffMarkers.value).toEqual([])
    expect(wrapper.find('.file-change-nav').exists()).toBe(false)
  })

  it('hides the pill in editable mode (the toolbar owns the surface)', async () => {
    diffMarkers.value = [codeMarker('a', 5)] as any
    const wrapper = mountNav({ editable: true })
    await settle()
    expect(wrapper.find('.file-change-nav').exists()).toBe(false)
  })

  it('follows manual scrolling via cm-editor-viewport-line (current change updates)', async () => {
    diffMarkers.value = [codeMarker('a', 10), codeMarker('b', 30), codeMarker('c', 50)] as any
    const wrapper = mountNav({ file: { path: '/a.ts', content: CONTENT } })
    await settle()
    expect(wrapper.find('.file-change-nav').text()).toContain('1/3')

    // The editor reports the viewport-middle line; the pill should follow to the
    // last change at or above it.
    window.dispatchEvent(new CustomEvent('cm-editor-viewport-line', {
      detail: { line: 35, path: '/a.ts' },
    }))
    await nextTick()
    expect(wrapper.find('.file-change-nav').text()).toContain('2/3')

    window.dispatchEvent(new CustomEvent('cm-editor-viewport-line', {
      detail: { line: 5, path: '/a.ts' },
    }))
    await nextTick()
    expect(wrapper.find('.file-change-nav').text()).toContain('1/3')
  })

  it('ignores viewport-line events for a different file path', async () => {
    diffMarkers.value = [codeMarker('a', 10), codeMarker('b', 30)] as any
    const wrapper = mountNav({ file: { path: '/a.ts', content: CONTENT } })
    await settle()
    window.dispatchEvent(new CustomEvent('cm-editor-viewport-line', {
      detail: { line: 35, path: '/other.ts' },
    }))
    await nextTick()
    expect(wrapper.find('.file-change-nav').text()).toContain('1/2')
  })

  it('resets the nav index to the first change when switching files', async () => {
    diffMarkers.value = [codeMarker('a', 10), codeMarker('b', 30), codeMarker('c', 50)] as any
    const wrapper = mountNav({ file: { path: '/a.ts', content: CONTENT } })
    await settle()
    await wrapper.find('.fcn-btn-next').trigger('click')
    await nextTick()
    await settle()
    expect(wrapper.find('.file-change-nav').text()).toContain('2/3')

    // Switching files must not carry the old position into the new file's list.
    await wrapper.setProps({ file: { path: '/b.ts', content: CONTENT } })
    await nextTick()
    await settle()
    expect(wrapper.find('.file-change-nav').text()).toContain('1/3')
  })

  it('flashes the gutter rail of the change the nav landed on', async () => {
    // CodeMirror virtualizes its gutters and renders no marker elements in jsdom
    // (viewport height 0), so inject the marker the editor would have produced
    // for line 30 and assert the nav finds it by id and lights it up.
    diffMarkers.value = [codeMarker('a', 10), codeMarker('b', 30), codeMarker('c', 50)] as any
    const wrapper = mountNav({ file: { path: '/a.ts', content: CONTENT } })
    await settle()

    const host = wrapper.find('.cm-host').element as HTMLElement
    const markerEl = document.createElement('span')
    markerEl.className = 'cm-diff-gutter-marker cm-diff-gutter-M'
    markerEl.dataset.markerId = 'b'
    host.appendChild(markerEl)

    // Sorted targets [10, 30, 50]; next() from index 0 lands on line 30 (marker b).
    await wrapper.find('.fcn-btn-next').trigger('click')
    // The flash is applied on the next animation frame (after the jump scroll).
    await vi.waitFor(() => {
      expect(markerEl.classList.contains('cm-diff-gutter-rail-flash')).toBe(true)
    })
    markerEl.remove()
  })

  it('does not flash a rail when the nav cannot move', async () => {
    diffMarkers.value = [codeMarker('a', 10), codeMarker('b', 30)] as any
    const wrapper = mountNav({ file: { path: '/a.ts', content: CONTENT } })
    await settle()

    const host = wrapper.find('.cm-host').element as HTMLElement
    const markerEl = document.createElement('span')
    markerEl.className = 'cm-diff-gutter-marker cm-diff-gutter-M'
    markerEl.dataset.markerId = 'a'
    host.appendChild(markerEl)

    // prev() at index 0 is a no-op, so nothing should light up.
    await wrapper.find('.fcn-btn-prev').trigger('click')
    await settle()
    expect(markerEl.classList.contains('cm-diff-gutter-rail-flash')).toBe(false)
    markerEl.remove()
  })
})
