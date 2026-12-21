import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

const terminalComponentPaths = [
  '../terminal/TerminalPanelContent.vue',
]

const readTerminalComponent = (path: string) => readFileSync(resolve(__dirname, path), 'utf8')
const readToolbarStyleBlock = (source: string) => {
  const start = source.indexOf('.terminal-toolbar {')
  const end = source.indexOf('</style>', start)

  return source.slice(start, end)
}

describe('TerminalPanel xterm selection defaults', () => {
  it('does not force xterm selection to line mode', () => {
    const source = readTerminalComponent('../terminal/TerminalPanelContent.vue')

    expect(source).not.toContain("selectionStyle: 'line'")
  })

  it('renders config-driven toolbar with all keys visible in gesture mode', () => {
    const source = readTerminalComponent('../terminal/TerminalPanelContent.vue')

    // Toolbar is config-driven: keys rendered via v-for over visibleKeys
    expect(source).toContain('v-for="def in visibleKeys"')
    // Modifier keys still use toggle behavior with active/locked classes
    expect(source).toContain('toolbarBtnClass(def)')
    // Click handler dispatches via terminalKeys.send() or toggleModifier()
    expect(source).toContain('handleToolbarKeyClick(def)')
    // Keys are never hidden by gesture mode — visibleKeys always returns every key
    expect(source).not.toContain('GESTURE_HIDDEN_KEYS')
    expect(source).toMatch(/const visibleKeys = computed\(\(\) => selectedKeys\.value\)/)
    // Gesture inputs surface an on-screen hint overlay instead of hiding keys
    expect(source).toContain('onGestureHint')
    expect(source).toContain('class="gesture-hint"')
  })

  // #780: the #772 widening was gated on `isDesktopApp`, true only in the Electron
  // shell. A desktop browser window (≥ 760px) stayed at 260, which was exactly
  // the #772 scenario. The gate must be the shared wide-screen signal alone.
  it('widens the quick-commands popup on a wide screen, not only in the desktop app', () => {
    const source = readTerminalComponent('../terminal/TerminalPanelContent.vue')

    expect(source).toContain('useWideScreenLayout')
    // Format-tolerant: any line that reads isWideScreen and picks 420/260 passes.
    expect(source).toMatch(
      /commandsMenuMaxWidth\s*=\s*computed\([\s\S]{0,160}?isWideScreen\.value[\s\S]{0,40}?420[\s\S]{0,40}?260/,
    )
    // And the old gate must not come back: isDesktopApp is false in a browser, so
    // OR-ing it in (or using it alone) silently re-breaks the wide browser case.
    expect(source).not.toMatch(/commandsMenuMaxWidth[\s\S]{0,120}isDesktopApp/)
  })

  it('shows the gesture method hint when clicking a gesture-backed key in gesture mode', () => {    const source = readTerminalComponent('../terminal/TerminalPanelContent.vue')

    // Gesture-backed keys map to i18n gesture-method labels (how to do it by gesture)
    expect(source).toContain('GESTURE_KEY_LABELS')
    expect(source).toContain("tab: 'gestureDoubleTap'")
    expect(source).toContain("arrow_up: 'gestureSwipeUp'")
    // handleToolbarKeyClick sends the key and, in gesture mode, shows the method hint
    expect(source).toContain('terminalKeys.send(def.id)')
    expect(source).toContain("gestures.mode.value === 'gesture'")
    expect(source).toContain("showGestureHint(t('terminal.' + labelKey))")
  })

  it('re-focuses the xterm textarea on blur to keep the soft keyboard open on tap', () => {
    const source = readTerminalComponent('../terminal/TerminalPanelContent.vue')

    // The Android WebView blurs the textarea before touchstart (uncancellable),
    // so the fix restores focus on blur instead of trying to preventDefault.
    expect(source).toContain("textareaEl.addEventListener('blur'")
    expect(source).toContain('shouldAutoRefocusTerminal(!!props.active, next, refocusCtx())')
    // Browse mode defers focus to stationary touchend on mobile, toolbar/tab bars
    // prevent focus loss on mobile mousedown, and buttons never pop the keyboard.
    expect(source).toContain('if (isTouchPrimary.value && !hasOverlayOpen()) focusTerminal()')
    expect(source).toContain('<div class="terminal-toolbar" @mousedown="onBarMouseDown">')
    expect(source).toContain('<div class="terminal-tab-bar" @mousedown="onBarMouseDown">')
    expect(source).toContain('function focusTerminalOnDesktop()')
    expect(source).toContain('tabManager.switchTab(tabId, { focus: !isTouchPrimary.value })')
    expect(source).not.toContain("document.addEventListener('pointerdown'")
    expect(source).not.toContain("document.addEventListener('touchstart'")
    // Only restores when focus fell to body/document (tap on the surface), and
    // defers focus() out of the blur dispatch via a microtask so the keyboard
    // never visibly collapses.
    expect(source).toContain('queueMicrotask(() => {')
    expect(source).toContain('ta.focus()')
  })

  it('does not focus the terminal input when cycling interaction modes', () => {
    const source = readTerminalComponent('../terminal/TerminalPanelContent.vue')
    const modeCycleStart = source.indexOf('function handleModeCycle()')
    const modeCycleEnd = source.indexOf('function getWsUrl', modeCycleStart)
    const modeCycleFn = source.slice(modeCycleStart, modeCycleEnd)

    expect(modeCycleFn).toContain('gestures.cycleMode()')
    expect(modeCycleFn).not.toMatch(/\bfocusTerminal\s*\(/)
  })

  it('provides a theme switcher button in the tab bar', () => {
    const source = readTerminalComponent('../terminal/TerminalPanelContent.vue')
    expect(source).toContain('PaletteIcon')
    expect(source).toContain('openThemeMenu')
    expect(source).toContain("t('terminal.theme')")
  })

  it('theme popup lists Follow App Theme + theme ids', () => {
    const source = readTerminalComponent('../terminal/TerminalPanelContent.vue')
    expect(source).toContain('themeFollowApp')
    expect(source).toContain('formatThemeName(id)')
    expect(source).toContain('THEME_IDS')
    // Theme search was intentionally removed (see commit 68c91379)
    expect(source).not.toContain('themeSearchPlaceholder')
    expect(source).not.toContain('filteredThemes')
  })

  it('keeps terminal virtual keys in a borderless, transparent overlay system', () => {
    for (const path of terminalComponentPaths) {
      const source = readTerminalComponent(path)
      const toolbarStyle = readToolbarStyleBlock(source)

      // Borderless: no border on buttons
      expect(toolbarStyle).toContain('border: none')
      // Transparent default background
      expect(toolbarStyle).toContain('background: transparent')
      // Hover/active use semi-transparent overlays
      expect(toolbarStyle).toContain('--toolbar-key-hover')
      expect(toolbarStyle).toContain('--toolbar-key-active')
      // Scroll fade instead of scrollbar
      expect(toolbarStyle).toContain('scrollbar-width: none')
      expect(toolbarStyle).toContain('scroll-fade')
      // No decorative masks or accent colors
      expect(toolbarStyle).not.toContain('var(--color-green)')
      expect(toolbarStyle).not.toContain('var(--color-yellow)')
      expect(toolbarStyle).not.toContain('var(--color-purple)')
    }
  })

  it('no longer renders its own floating copy bar', () => {
    const source = readTerminalComponent('../terminal/TerminalPanelContent.vue')

    // The bespoke copy bar was removed: the global quote bar now handles a
    // terminal selection, so the old bar (and its dead styles/state) must be
    // gone rather than left as an unreachable second entry point.
    expect(source).not.toContain('selection-copy-bar')
    expect(source).not.toContain('handleCopySelection')
    expect(source).not.toContain('handleDismissSelection')
    expect(source).not.toContain('autoCopyFailed')
  })

  it('feeds the terminal selection to the global quote bar', () => {
    const source = readTerminalComponent('../terminal/TerminalPanelContent.vue')

    // xterm sets `user-select: none`, so the browser reports a COLLAPSED
    // selection inside the terminal and the global selectionchange handler
    // never sees a terminal selection. The terminal therefore has to push its
    // own selection into the bar.
    expect(source).toContain("import { useQuoteQuestion } from '@/composables/useQuoteQuestion'")
    expect(source).toContain('const quoteQuestion = useQuoteQuestion()')

    const updateFn = source.slice(
      source.indexOf('function updateSelectionFromTerm'),
      source.indexOf('/** Read the real CSS cell height'),
    )
    expect(updateFn).toContain('quoteQuestion.showBar(')
    expect(updateFn).toContain("sourceKind: 'terminal'")
    expect(updateFn).toContain("source: 'terminal'")
    // An empty selection closes the bar rather than leaving a stale snippet.
    expect(updateFn).toContain("quoteQuestion.hideBar('terminal')")
    // PIN IS REQUIRED, not cosmetic: showBar does not pin, and the global
    // handler re-evaluates on pointerup (and on a 700ms safety timer) where it
    // sees the collapsed DOM selection and would hide the bar right after it
    // appeared. Asserted here because a behavioural test of the composable
    // cannot catch a missing pin at THIS call site.
    expect(updateFn).toContain('quoteQuestion.pinBar()')
    // The bar is shown immediately (delay 0): the settle debounce already
    // coalesces a touch drag, and a 400ms delay would make it feel broken.
    expect(updateFn).toContain('delay: 0')
    // The ANCHOR must be supplied at this call site. `showBar`'s own fallback
    // reads the host document's selection, which is always collapsed inside
    // xterm — so leaving it out pins the bar to the top of the page, far from
    // the selected output (the reported defect). A behavioural test of the
    // composable cannot catch a missing anchor here.
    expect(updateFn).toContain('anchor: terminalAnchor(term)')
    expect(updateFn).toContain('term.getSelectionPosition()')
    expect(updateFn).toContain('.xterm-screen')
    expect(source).toContain("import { terminalSelectionAnchor } from '@/utils/terminalSelectionAnchor'")
  })

  it('closes the quote bar when the terminal selection goes away', () => {
    const source = readTerminalComponent('../terminal/TerminalPanelContent.vue')

    // Two paths drop the xterm selection without going through
    // updateSelectionFromTerm: leaving selection gesture mode, and switching
    // tabs. Each must close the bar too, or it lingers over the new tab / mode
    // showing text that is no longer selected anywhere.
    const modeWatcher = source.slice(
      source.indexOf('watch(() => gestures.mode.value'),
      source.indexOf('// Re-bind gesture listeners'),
    )
    expect(modeWatcher).toContain("quoteQuestion.hideBar('terminal')")

    const tabWatcher = source.slice(
      source.indexOf('watch(activeTabId'),
      source.indexOf('const { isAndroidApp, isTouchPrimary } = usePlatformDetect()'),
    )
    expect(tabWatcher).toContain("quoteQuestion.hideBar('terminal')")
  })

  it('copies the selection automatically when copy-on-select is on', () => {
    const source = readTerminalComponent('../terminal/TerminalPanelContent.vue')

    // The setting defaults on, so the gate must be an explicit opt-out
    // (undefined/true => on) rather than a truthiness check that would leave
    // existing installs without the persisted key on the old behaviour.
    expect(source).toContain("localConfig.terminalCopyOnSelect !== false")
    // The selection-change handler feeds the auto-copy hook.
    expect(source).toContain('autoCopy.onSelectionChanged(text)')
    // Auto-copy must not clear the selection: the user still needs to see what
    // was copied, and the right-click menu operates on the live selection.
    const updateFn = source.slice(
      source.indexOf('function updateSelectionFromTerm'),
      source.indexOf('/** Read the real CSS cell height'),
    )
    expect(updateFn).not.toContain('clearSelection')
    // A pending copy from the previous tab must be dropped on tab switch.
    expect(source).toContain('autoCopy.dispose()')
  })

  it('pastes at the cursor with Shift+Insert', () => {
    const source = readTerminalComponent('../terminal/TerminalPanelContent.vue')

    // The chord is claimed in the same custom handler as the copy chord, and it
    // must preventDefault BEFORE handing off: where the browser's native
    // Shift+Insert paste does fire, letting both paths run would paste twice.
    expect(source).toContain('isPasteSelectionShortcut')
    const handler = source.slice(
      source.indexOf('term.attachCustomKeyEventHandler'),
      source.indexOf('onCloseSessionViaHttp'),
    )
    expect(handler).toContain('isPasteSelectionShortcut(ev, isMacDesktopUA)')
    expect(handler).toContain('ev.preventDefault()')
    expect(handler).toContain('void pasteIntoTerminal(term)')

    // The paste itself: the terminal's own selection first (traditional
    // Shift+Insert pastes "what is highlighted"), the clipboard as the fallback
    // when nothing is selected. `term.paste()` so xterm normalises line endings
    // / brackets the paste and nothing executes.
    const pasteFn = source.slice(
      source.indexOf('async function pasteIntoTerminal'),
      source.indexOf('// Quick commands'),
    )
    expect(pasteFn).toContain("term.getSelection() ?? ''")
    expect(pasteFn).toContain('await readClipboardText()')
    expect(pasteFn.indexOf('term.getSelection()')).toBeLessThan(pasteFn.indexOf('readClipboardText()'))
    expect(pasteFn).toContain('term.paste(selected)')
    expect(pasteFn).toContain('term.paste(text)')
    // A failed READ is surfaced, and a genuinely empty clipboard gets its own
    // message rather than being silently skipped — the two look identical to the
    // user otherwise, which is what made "paste does nothing" so hard to report.
    expect(pasteFn).toContain("t('terminal.clipboardReadFailed')")
    expect(pasteFn).toContain("t('terminal.clipboardEmpty')")
    // The read failure must be caught around the READ, not around the paste:
    // catching the paste too would swallow a paste error as a clipboard error.
    const tryBlock = pasteFn.slice(pasteFn.indexOf('try {'), pasteFn.indexOf('} catch'))
    expect(tryBlock).toContain('readClipboardText()')
    expect(tryBlock).not.toContain('term.paste')
  })

  it('provides a help button that opens the terminal help drawer', () => {
    const source = readTerminalComponent('../terminal/TerminalPanelContent.vue')

    // Help icon button wired to the help drawer
    expect(source).toContain('CircleHelp as CircleHelpIcon')
    expect(source).toContain('CircleHelpIcon :size="14"')
    expect(source).toContain('helpDrawer.open()')
    // Drawer rendered with the open binding
    expect(source).toContain('TerminalHelpDrawer')
    expect(source).toContain(':open="helpDrawer.effectiveOpen.value"')
    expect(source).toContain('@close="helpDrawer.close()"')
    expect(source).toContain("const helpDrawer = useTabDrawer('terminal')")
  })

  it('uploads dropped OS files into the shell live cwd', () => {
    const source = readTerminalComponent('../terminal/TerminalPanelContent.vue')

    // The drop listeners are bound as an object so the whole set can be omitted
    // on platforms where the server cannot resolve a live cwd — with no correct
    // target directory, intercepting the drop would upload into the wrong place.
    expect(source).toContain('v-on="terminalDropHandlers"')
    expect(source).toContain("if (cwdProbeSupported.value !== true) return {}")
    // The live cwd is fetched per-drag from the status endpoint, not from the
    // tab's launch directory (which goes stale after `cd`).
    expect(source).toContain('getSessionId: () => activeTab.value?.sessionId')
    expect(source).toContain('getFallbackDir: () => activeTab.value?.cwd')
    // Reuse the shared overlay + progress bar rather than bespoke markup.
    expect(source).toContain('<DropOverlay :visible="terminalFileDrop.dropActive.value"')
    // The label must be the terminal's own ("Drop to upload"), not the file
    // manager's `file.dropToUpload` ("Drop to upload to current folder"). The
    // file manager drops into the browsed directory; this drops into the
    // shell's live cwd, which the terminal never displays — so naming a
    // "current folder" is misleading. Both keys exist, so the literal-keys
    // guard cannot catch this swap; only an explicit assertion can.
    expect(source).toContain("t('chat.attach.dropToUpload')")
    expect(source).not.toContain("t('file.dropToUpload')")
    expect(source).toContain('<UploadProgressBar')
    expect(source).toContain('@cancel="cancelDirUpload"')
  })

  it('opens the shell current directory in the file manager from the bottom toolbar', () => {
    const source = readTerminalComponent('../terminal/TerminalPanelContent.vue')

    // ONE button, in the bottom toolbar, on both form factors: desktop has no
    // virtual keys, and the tab bar keeps only "+". Count the click bindings
    // rather than matching a fixed attribute order — the surrounding markup
    // gains hooks (e.g. data-action) over time and whitespace-based matching
    // silently rots.
    const clickBindings = source.match(/@click="openCurrentDirInFileManager"/g) ?? []
    expect(clickBindings).toHaveLength(1)

    // Reuses the shared directory-jump event rather than inventing a new emit,
    // and tags the source so Back returns to the terminal.
    expect(source).toContain("window.dispatchEvent(new CustomEvent('open-directory-from-context'")
    expect(source).toContain("source: 'terminal'")
    expect(source).toContain('FolderOpen as FolderOpenIcon')
  })

  it('resolves the cwd live on click instead of reading the stale tab record', () => {
    const source = readTerminalComponent('../terminal/TerminalPanelContent.vue')

    // A tab's `cwd` is written once from the one-shot WS status message at
    // connect time (the LAUNCH dir), so reading it made the button always open
    // the project root after a `cd`. It must be fetched on demand — the same
    // live source the drag-drop upload uses.
    expect(source).toContain('async function openCurrentDirInFileManager()')
    expect(source).toContain('await fetchTerminalCwd(activeTab.value?.sessionId)')
    expect(source).toContain("import { fetchTerminalCwd } from '@/utils/terminalCwd'")

    // Fallback chain: live value, else the launch dir — and never '' (which
    // would resolve to the project root, i.e. the bug being fixed).
    expect(source).toContain('const dir = live || activeTab.value?.cwd')
    expect(source).not.toContain('const dir = activeTab.value?.cwd')

    // The tab title comes from that same one-shot message, so refresh it too
    // when we happen to have the live value.
    expect(source).toContain('tabManager.updateTabCwd(activeTab.value.id, live)')
  })

  it('hides the open-directory button when the server cannot resolve a live cwd', () => {
    const source = readTerminalComponent('../terminal/TerminalPanelContent.vue')

    // Strict `=== true` (not a truthy check): the ref starts as null while the
    // status request is in flight, and a truthy gate would flash the button on
    // macOS before it disappears.
    //
    // The gate may carry a second condition after it (SSH tabs have no local
    // PTY, so the button is hidden for them too); the strict server check must
    // still be the FIRST half of the expression.
    const gates = source.match(/v-if="cwdProbeSupported === true\b/g) ?? []
    expect(gates).toHaveLength(1)

    // Guard against an empty cwd (tab not connected yet): dispatching '' would
    // navigate the file manager to the project root by accident.
    expect(source).toContain("if (!dir) {")
    expect(source).toContain("t('terminal.cwdUnavailable')")
  })

  it('dismisses the terminal theme picker when the panel becomes inactive', () => {
    const source = readTerminalComponent('../terminal/TerminalPanelContent.vue')

    // The theme picker is a PopupMenu teleported to <body> with a fixed
    // z-index, so the BottomSheet/v-show does not hide it and the dock buttons'
    // @click.stop blocks the document-level outside-click handler. The inactive
    // branch of the `props.active` watcher must therefore close it explicitly,
    // alongside the two menus that already were. Asserting the three together
    // keeps a future edit from dropping one of them again.
    const inactiveBranch = source.slice(
      source.indexOf('disableVolumeKeys()'),
      source.indexOf('viewport.stopWatching()'),
    )
    expect(inactiveBranch).toContain('showCommands.value = false')
    expect(inactiveBranch).toContain('showTabMenu.value = false')
    expect(inactiveBranch).toContain('themeMenuOpen.value = false')
  })

  it('clears the pending gesture hint timer on unmount', () => {
    const source = readTerminalComponent('../terminal/TerminalPanelContent.vue')

    // The hint is a 600ms one-shot that closes over `gestureHint`. Unmounting
    // inside that window left the callback to fire against a torn-down
    // instance (ISS-169). The teardown hook must clear it.
    //
    // Slice from the LAST `onBeforeUnmount` (the teardown hook that owns the
    // gesture machinery) to end of file. Two traps make a naive assertion pass
    // with the fix deleted: (1) `gestureHintTimer` is also cleared on every new
    // hint, so a whole-file `toContain` is satisfied by those sites; (2) the
    // file has TWO `onBeforeUnmount` hooks, and slicing from the first one would
    // still include both hint-clearing call sites above. Both must be excluded.
    const unmountHook = source.slice(source.lastIndexOf('onBeforeUnmount(() => {'))
    expect(unmountHook).toContain('clearTimeout(gestureHintTimer)')
    expect(unmountHook).toContain('gestureHintTimer = null')
  })
})
