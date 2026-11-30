import { onBeforeUnmount, shallowRef, watch, type Ref } from 'vue'
import { attachHtmlInspector, type HtmlInspector, type HtmlElementSelection } from '@/utils/htmlInspect'
import type { QuoteData } from '@/composables/useChatContext'

/**
 * The slice of the quote bar the inspector drives.
 *
 * Structural rather than the composable's full return type: the inline quick
 * preview loads that module lazily (see HtmlPreviewBody), so it can only hand
 * this object over AFTER the user turns the mode on.
 */
export interface HtmlInspectBar {
  visible: Ref<boolean>
  showInspectBar: (
    data: QuoteData,
    opts: {
      anchor: DOMRect | null
      anchorEl: Element | null
      contextLabel: string
      onSelectParent: () => void
    },
  ) => void
  updateInspectAnchor: (rect: DOMRect | null) => void
  clearInspect: () => void
}

export interface UseHtmlInspectOptions {
  /** Two-way: the toolbar toggle owns it, the bar closing sets it back to false. */
  active: Ref<boolean>
  iframe: () => HTMLIFrameElement | null
  filePath: () => string
  /**
   * Resolve the quote bar. Async because the quick-preview card deliberately
   * imports that module on first use; may return null when it cannot load.
   */
  bar: () => Promise<HtmlInspectBar | null> | HtmlInspectBar | null
  /** One-time "click an element to quote it" hint. */
  onHint?: () => void
}

/**
 * Wire the element inspector of an HTML preview to the shared quote bar.
 *
 * Both preview hosts (the full-screen viewer and the inline card/sheet) own an
 * iframe and a toggle; everything else — the in-document listeners, the bar's
 * identity line, the parent action, and the rule that closing the bar ends the
 * mode — is the same. Keeping it here is what stops the two hosts from drifting.
 *
 * Lifecycle rules:
 *   - turning the toggle on attaches to the CURRENT document; turning it off
 *     (or Esc, or a file switch) detaches and clears the bar;
 *   - the bar closing by any of its own paths (X, outside click, 引用, 讨论)
 *     turns the mode off, so the next click does not silently re-quote;
 *   - a reload replaces the document under the inspector, so the host calls
 *     `onDocumentLoad` and the mode ends there too.
 */
/**
 * One hint per app session, shared by both preview hosts: the full-screen
 * viewer and the inline card are the same feature, and repeating the tip in
 * each would read as a bug.
 */
let inspectHintShown = false

export function useHtmlInspect(opts: UseHtmlInspectOptions) {
  let inspector: HtmlInspector | null = null
  const barRef = shallowRef<HtmlInspectBar | null>(null)
  /** Guards an async attach that resolves after the user turned the mode off. */
  let attachToken = 0
  /** Whether the bar has actually been on screen during this activation. */
  let barWasVisible = false
  async function enter() {
    const token = ++attachToken
    const iframe = opts.iframe()
    const win = iframe?.contentWindow
    if (!win) {
      opts.active.value = false
      return
    }
    const bar = await opts.bar()
    if (!bar || token !== attachToken || !opts.active.value) return

    barRef.value = bar
    barWasVisible = false
    inspector?.dispose()
    inspector = attachHtmlInspector(win, opts.filePath, {
      onSelect(selection: HtmlElementSelection) {
        bar.showInspectBar(selection.quote, {
          anchor: selection.anchor,
          anchorEl: iframe,
          contextLabel: selection.contextLabel,
          onSelectParent: () => inspector?.selectParent(),
        })
        barWasVisible = true
      },
      onAnchor(rect) {
        bar.updateInspectAnchor(rect)
      },
      onExit() {
        opts.active.value = false
      },
    })
    if (!inspectHintShown) {
      inspectHintShown = true
      opts.onHint?.()
    }
  }
  function exit() {
    attachToken++
    inspector?.dispose()
    inspector = null
    const bar = barRef.value
    barRef.value = null
    barWasVisible = false
    bar?.clearInspect()
  }

  watch(opts.active, (on) => {
    if (on) void enter()
    else exit()
  })

  // The bar closes on its own (X, outside click, a committed quote/discussion):
  // that ends inspect mode, not just the bar.
  watch(
    () => barRef.value?.visible.value ?? false,
    (visible) => {
      if (visible) {
        barWasVisible = true
        return
      }
      if (barWasVisible && opts.active.value) opts.active.value = false
    },
  )

  // A different file is a different document; the selected element is gone.
  watch(
    () => opts.filePath(),
    () => {
      if (opts.active.value) opts.active.value = false
    },
  )

  /**
   * Esc while focus is in the HOST (right after pressing the toolbar toggle).
   *
   * The in-document listener cannot see that keydown, and the bar's own Esc only
   * exists while the bar is up. `active` is checked first so this never steals
   * Escape from a dialog opened on top.
   */
  function onHostKeyDown(e: KeyboardEvent) {
    if (!opts.active.value || e.key !== 'Escape') return
    e.preventDefault()
    opts.active.value = false
  }

  /**
   * Keep the bar on the element when the FRAME moves.
   *
   * A scroll inside the preview document is reported by the inspector itself.
   * What it cannot see is the host scrolling the frame ELEMENT — the quick card
   * scrolls its whole body — which moves the element on screen while the
   * document stays put. The bar is `position: fixed`, so it would be left behind.
   */
  let anchorFrame = 0
  function refreshAnchorSoon() {
    if (!inspector || anchorFrame) return
    if (typeof requestAnimationFrame !== 'function') {
      inspector.refreshAnchor()
      return
    }
    anchorFrame = requestAnimationFrame(() => {
      anchorFrame = 0
      inspector?.refreshAnchor()
    })
  }

  watch(
    opts.active,
    (on) => {
      if (on) {
        document.addEventListener('keydown', onHostKeyDown, true)
        document.addEventListener('scroll', refreshAnchorSoon, true)
        window.addEventListener('resize', refreshAnchorSoon)
      } else {
        document.removeEventListener('keydown', onHostKeyDown, true)
        document.removeEventListener('scroll', refreshAnchorSoon, true)
        window.removeEventListener('resize', refreshAnchorSoon)
      }
    },
    { immediate: true },
  )

  onBeforeUnmount(() => {
    document.removeEventListener('keydown', onHostKeyDown, true)
    document.removeEventListener('scroll', refreshAnchorSoon, true)
    window.removeEventListener('resize', refreshAnchorSoon)
    if (anchorFrame) cancelAnimationFrame(anchorFrame)
    anchorFrame = 0
    exit()
  })

  return {
    /** Call from the iframe's `load`: a real reload ends the mode. */
    onDocumentLoad() {
      if (inspector) opts.active.value = false
    },
  }
}
