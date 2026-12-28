import { ref, computed, watch, onMounted, onUnmounted } from 'vue'
import { useSessionIdentity, getSessionId, getSessionTitle, currentSessionReadOnly } from '@/composables/useSessionIdentity.ts'
import { closestElement, getLineInfo, getFileInfo, getQuoteSource, messageIdFromKey } from '@/utils/quoteQuestionUtils.ts'
import { buildMessageQuote } from '@/utils/quoteItem.ts'
import { useChatContext } from '@/composables/useChatContext.ts'
import type { QuoteData } from '@/composables/useChatContext.ts'
import { requestTarget, mintPendingQuoteId } from '@/composables/useConversationTarget.ts'
import type { PendingQuote } from '@/composables/useConversationTarget.ts'
import { usePlatformDetect } from '@/composables/usePlatformDetect'
import { getNative } from '@/utils/clawbenchNative'
import { openInertPathPicker } from '@/composables/useInertPathPicker.ts'
import { unionRectOfRects } from '@/utils/selectionAnchor.ts'
import { appLog } from '@/utils/appLog'
import { getLastOverlayScopeTarget } from '@/composables/overlayScope'

/** Surface that currently owns the quote bar, used to scope automatic dismissal. */
export type QuoteBarSource =
  | 'chat'
  | 'code'
  | 'terminal'
  | 'file'
  | 'openapi'
  | 'html'
  | 'mail'
  | 'inspect'
  | 'selection'

interface ShowBarOptions {
  delay?: number
  anchor?: DOMRect | null
  suppressBar?: boolean
  anchorEl?: Element | null
  source?: QuoteBarSource
}

const TAG = 'QuoteQuestion'

/**
 * Context for the "composer" flow: an entry point (e.g. the forge issue/PR
 * detail header, or the file browser header) opens the quote bar with NO quote
 * and only an attachment, so the user can type immediately and optionally
 * select text to quote.
 *
 * Exactly one attachment source is expected:
 * - `url` + `label`  — an external address (issue/PR), attached as a URL entry;
 * - `filePath`       — a local file, attached as a file entry;
 * - `quote`          — a payload the caller already built.
 *
 * `quote` exists because a meeting record has no locator the card can carry:
 * its content lives behind a token and has to be FETCHED (minutes, else
 * transcript) before the card means anything. `buildComposerQuote` is
 * synchronous, so the caller that can await does the fetch and hands the
 * finished payload over instead of a path/address.
 *
 * There is no `onAdd` navigation callback any more: committing always goes
 * through the session picker, whose "add and open" button is what reveals the
 * chat panel. A caller-side "switch to chat" would fight that choice — the user
 * may well have picked "add and stay".
 */
export interface QuoteComposerContext {
  url?: string
  filePath?: string
  quote?: QuoteData
  label: string
  /**
   * A short preview of the quoted content, shown above the input.
   *
   * Only meaningful together with `quote`, and only when the caller has content
   * that reads well as a snippet (a chat message). It is deliberately NOT the
   * live `quoteData`: that ref is the chat draft's active quote, and parking a
   * hidden copy there resurfaces as a phantom card after a session switch (see
   * `lastSelectionQuote`). This is display-only — the card is built from
   * `quote` on commit.
   */
  previewText?: string
}

/**
 * The attachment the composer is *about* to add, shown as a chip inside the
 * bar. It is deliberately not part of the chat context yet — see openComposer.
 */
export interface ComposerAttachment {
  kind: 'url' | 'file' | 'quote'
  label: string
  url?: string
  path?: string
  /** Read-only preview of the quoted content (see `previewText`). */
  text?: string
}

// Module-level singleton: bar visibility state shared across all consumers.
// The active selection stays separate from staged quotes so dismissing a
// selection never discards snippets the user already added to the chat draft.
const {
  quoteData,
  setQuoteData,
} = useChatContext()
const barVisible = ref(false)
const barPinned = ref(false)  // When pinned, selection loss won't auto-hide the bar
/** Surface that opened the visible bar; null for legacy untagged callers. */
const barSource = ref<QuoteBarSource | null>(null)
/** Source of a showBar still waiting out its delay, so a tagged hide cannot cancel it. */
let pendingShowSource: QuoteBarSource | null = null
/** Bumped on every schedule/cancel so a superseded delayed show can never apply. */
let showGeneration = 0
const sheetOpen = ref(false)
/**
 * Identity line the collapsed bar shows above its actions.
 *
 * Only the HTML element inspector sets it (`section.hero > h2.title · 640×48`).
 * A text selection has no such line — its snippet is the identity — so the line
 * stays null for every other quote.
 */
const inspectContext = ref<string | null>(null)
/**
 * "Select parent" for the element inspector, installed by whichever preview
 * owns the inspected document. Null outside inspect mode.
 */
let inspectParentHandler: (() => void) | null = null
// Bounding rect of the selection the bar is currently about, used to float the
// toolbar next to the text (issue #544). Null when there is no DOM selection
// behind the bar — entry-point composers, terminal/CodeMirror selections that
// live outside the global selection, and the OpenAPI preview's iframe — in
// which case the bar falls back to its pinned top position.
const anchorRect = ref<DOMRect | null>(null)
/**
 * The element the selection lives in, i.e. the surface whose scrolling would
 * move the anchor.
 *
 * `onScroll` dismisses the bar because a scroll under a floating anchor leaves
 * it pointing at nothing. That is only true of the container that HOLDS the
 * selection: a scroll in an unrelated pane — the chat transcript auto-following
 * a reply that is streaming in, a background list — moves neither the selected
 * text nor the anchor, so it must not take the bar away from the user.
 *
 * Null when the source cannot be identified (a terminal/CodeMirror selection
 * pushed through `showBar` without one); those keep the old "any scroll
 * dismisses" behaviour, which is the safe direction.
 */
const quoteAnchorEl = ref<Element | null>(null)
/**
 * The control a floating surface is attached to, when it is NOT a text
 * selection (the message meta bar's 引用问答 opens the bar next to its own
 * button).
 *
 * Held so the bar can FOLLOW that button: the chat transcript auto-scrolls
 * while a reply streams, and a bar left at the old rect would drift away from
 * the control it belongs to. `quoteAnchorEl` cannot serve here — it answers a
 * different question (whose scroll invalidates the anchor).
 */
const followAnchorEl = ref<Element | null>(null)
// Non-null while the bar was opened by an entry point rather than by a text
// selection. In this mode the bar is useful even with no quote.
const composerContext = ref<QuoteComposerContext | null>(null)
const composerMode = computed(() => composerContext.value !== null)

/**
 * Snapshot of the last DOM-selection quote the bar was about, used by the
 * Android native selection menu (see handleNativeSelectionAction).
 *
 * The native side taps its menu item and only then calls into JS, by which time
 * the action mode has finished and the WebView's DOM selection is gone — so
 * `window.getSelection()` alone would come back empty. This holds the derived
 * QuoteData from the last evaluation.
 *
 * Deliberately a SEPARATE ref rather than keeping `quoteData` alive with the bar
 * hidden: `quoteData` is the live staged quote that the chat draft snapshots
 * and restores (`liveStagedEmpty` / `snapshotAttachments` in useChatContext),
 * so parking a hidden quote there would resurface as a phantom card after a
 * session switch. Cleared wherever the bar is genuinely dismissed.
 */
const lastSelectionQuote = ref<QuoteData | null>(null)

/**
 * Bumped when something outside the component (the Android native menu) asks
 * for the comment input to open. The component owns `expanded`, so it watches
 * this counter and expands itself; a counter rather than a boolean so two
 * consecutive requests both register.
 */
const expandRequest = ref(0)

/**
 * Text to translate in the bottom sheet (TranslateSheet).
 *
 * Shared by both entry points: the Android native selection menu (which cannot
 * host content) and the desktop floating toolbar's 翻译 button. The request,
 * busy state, language chips and copy button live in the sheet, so the toolbar
 * never grows and its anchored position stays put.
 *
 * A ref rather than a boolean: the sheet reads the text directly, and clearing
 * it on close is what marks the request as handled.
 */
const nativeTranslateText = ref('')
/** Panel/column the translation selection came from; null = global. */
const nativeTranslateScopeTarget = ref<HTMLElement | null>(null)

/**
 * Whether this host supplies its own selection menu.
 *
 * Read LAZILY, not at module scope: usePlatformDetect() latches its axes on
 * first call and derives them from useAppMode(), which App.vue initializes
 * during setup. This module's top-level code runs at IMPORT time — before that
 * setup — so calling it here would latch `isAndroidApp = false` forever and the
 * native-menu behaviour would silently never engage.
 *
 * Android draws its OWN text-selection menu, so the in-page bar is suppressed
 * for DOM selections (see evaluateSelection) and the native menu drives the
 * actions instead.
 */
function nativeSelectionHost(): boolean {
  const platform = usePlatformDetect()
  return platform.isAndroidApp.value ||
    (platform.isHarmonyApp.value && getNative()?.getCapabilities?.().selectionMenu === true)
}

/**
 * The quote target the composer is about, derived from its context.
 *
 * This is only a *preview*: nothing is staged until the user commits (see
 * buildComposerQuote). Keeping it out of the chat context until then is the
 * whole point — the chat input renders its cards straight from stagedQuotes, so
 * staging on open put the file/issue in the chat the moment the button was
 * clicked, and dismissing the bar left it behind.
 */
const composerAttachment = computed<ComposerAttachment | null>(() => {
  const ctx = composerContext.value
  if (!ctx) return null
  if (ctx.url) return { kind: 'url', label: ctx.label, url: ctx.url }
  if (ctx.filePath) return { kind: 'file', label: ctx.label, path: ctx.filePath }
  if (ctx.quote) {
    return {
      kind: 'quote',
      label: ctx.label,
      // A chat message has no path or address, so the snippet IS the only thing
      // that tells the user which message they are quoting.
      ...(ctx.previewText ? { text: ctx.previewText } : {}),
    }
  }
  return null
})

let debounceTimer: ReturnType<typeof setTimeout> | null = null
let pointerReleaseTimer: ReturnType<typeof setTimeout> | null = null
/**
 * Pending `showBar` delay (issue #572). Held so a dismissal can CANCEL it: a
 * show queued before the user started dragging would otherwise fire with the
 * button still down, surfacing the bar mid-drag — the very defect being fixed.
 */
let showTimer: ReturnType<typeof setTimeout> | null = null
/**
 * 我们自己主动收起工具条时还留在页面上的那段选区文字。
 *
 * 点「翻译」→ hideBar() 收起工具条并弹底部面板，但选区还在，所以下一次检查
 * （指针抬起后 120ms 那次、以及任何 selectionchange）会判定「有选区」并把
 * 条重新显示出来 —— 用户看到的就是工具条没关掉 / 闪一下又回来。
 *
 * 记住被收起的那段文字而不是用一个一次性开关：同一段选区一直跳过，选区被
 * 清空或换成别的文字就失效，这样不会吞掉之后新选的文字。
 */
let suppressedSelectionText: string | null = null

/**
 * Rect the floating toolbar should attach to: the BOUNDING BOX of the whole
 * selection (issue #572).
 *
 * The rule itself lives in `utils/selectionAnchor.ts` because a preview iframe
 * needs the SAME rule over its own (differently-origined) rects; two copies is
 * exactly how the host path got the union while the iframe path kept the last
 * box. See that module for why the union is required.
 *
 * Returns null when the selection has no laid-out boxes (e.g. a collapsed
 * range), letting the caller fall back to the pinned top position.
 *
 * The rect is stored RAW (zoom-scaled): conversion to pre-zoom `position:fixed`
 * space happens in computeSelectionToolbarStyle, so both sides of that
 * comparison stay in one space.
 */
function selectionAnchorRect(sel: Selection): DOMRect | null {
  if (sel.rangeCount === 0) return null
  const rects = sel.getRangeAt(0).getClientRects()
  if (!rects.length) return null
  const u = unionRectOfRects(rects)
  if (!u) return null
  return new DOMRect(u.left, u.top, u.right - u.left, u.bottom - u.top)
}

/**
 * The rect of a plain element, in the same raw (zoom-scaled) space as
 * `selectionAnchorRect` — so `computeSelectionToolbarStyle` normalises both the
 * same way.
 *
 * Used when a floating surface is anchored to the CONTROL that opened it rather
 * than to a text selection (the message meta bar's 引用问答).
 */
function rectOfElement(el: Element): DOMRect | null {
  const r = el.getBoundingClientRect()
  if (r.width === 0 && r.height === 0) return null
  return new DOMRect(r.left, r.top, r.width, r.height)
}

// Active pointer (mouse/touch) tracking. Browsers fire selectionchange while the
// user is still dragging, so a debounced evaluation can run mid-drag and surface
// the bar before the pointer is released — on desktop the bar then auto-expands
// and focuses its input, stealing focus and cutting the selection short. While
// any pointer button is held the bar is held back; pointerup re-runs the check.
let pointerCount = 0

/**
 * Window without any pointer activity after which the drag guard self-heals.
 *
 * Needed because a mobile native selection UI can swallow the matching
 * pointerup/touchend, which would leave the guard held forever and block the
 * bar from ever appearing.
 */
const POINTER_STUCK_MS = 700

/**
 * Absolute ceiling on how long a single press may hold the guard, however busy
 * the pointer looks.
 *
 * The liveness signal is only evidence, not proof: a programmatic scroll (the
 * chat list following a streaming reply, a smooth-scroll animation) keeps
 * refreshing it, so if a release really was swallowed the guard could be
 * extended indefinitely and the bar would never appear at all. Past this
 * ceiling the guard is dropped regardless — a swallowed release then costs one
 * spurious bar, instead of a permanently dead one.
 */
const POINTER_GUARD_MAX_MS = 5000

/**
 * When the current press began. Anchors `POINTER_GUARD_MAX_MS`; 0 while idle.
 */
let guardStartedAt = 0

/**
 * Timestamp of the last event that PROVED a button is still pressed — a
 * `pointerdown`, a `pointermove` carrying a pressed button, or a scroll (which
 * is what auto-scroll at the viewport edge looks like while the pointer holds
 * still).
 *
 * The self-heal timer consults it before dropping the guard (issue #572):
 * dragging across a long paragraph takes far longer than the window, and the
 * old unconditional reset released the guard mid-drag, surfacing the toolbar
 * over the text being selected at a fixed time after the drag started. A live
 * drag keeps refreshing this, so the timer only fires once the pointer has
 * genuinely gone quiet.
 */
let lastPointerActivity = 0

function evaluateSelection() {
  const sel = window.getSelection()
  if (!sel || sel.isCollapsed || !sel.toString().trim()) {
    // The selection is gone: any "ignore this selection" state is stale now.
    suppressedSelectionText = null
    // In composer mode the bar stays open (it was opened deliberately, not by a
    // selection) and an already-captured quote survives — otherwise deselecting
    // would silently discard the snippet the user picked.
    if (composerContext.value) return
    // Drop only the active selection. Staged quotes remain in the chat draft.
    if (!barPinned.value) {
      barVisible.value = false
      barSource.value = null
      setQuoteData(null)
      anchorRect.value = null
    }
    return
  }

  // The pointer is still pressed — the selection is mid-drag and not final yet.
  if (pointerCount > 0) return

  // CodeMirror viewers (CodeMirrorViewer) manage their own selection + quote
  // bar via an internal selection listener. This DOM selection is only a
  // shadow of CM's internal one, so skip it — otherwise it would hide/show
  // the bar in parallel with the editor's own handler.
  if (closestElement(sel.anchorNode, '.cm-editor')) return

  // Chat chrome is not message content. The meta bar (timestamps, copy/speak
  // buttons), tool pills, card strips and attachment chips all live inside
  // .chat-message, so without this a selection that merely brushes a button
  // label or a filename would offer to quote it.
  //
  // Scoped to CHAT on purpose: in a file preview, `button`/`a` also match real
  // content (a link inside a markdown body), and excluding those there would
  // silently stop offering the bar for ordinary prose.
  const chatMsg = closestElement(sel.anchorNode, '.chat-message')
  if (chatMsg && closestElement(sel.anchorNode, '.chat-meta-bar, button, a, .chat-file-attachment, .chat-tool-call, .chat-card-strip')) {
    if (!barPinned.value && !composerContext.value) {
      barVisible.value = false
      barSource.value = null
      anchorRect.value = null
      // A different, non-quotable selection supersedes the snapshot — without
      // this, tapping the Android menu item here would quote the PREVIOUS
      // selection's text.
      lastSelectionQuote.value = null
    }
    return
  }

  // A READ-ONLY session (archived conversation, or a task execution's own
  // scheduled session) has no composer: quoting would either fail (archived →
  // 403) or silently write a message into a session the user cannot type in
  // (scheduled is an active row, so the queue endpoint accepts it). No bar.
  if (currentSessionReadOnly.value) {
    suppressedSelectionText = null
    if (!barPinned.value && !composerContext.value) {
      barVisible.value = false
      barSource.value = null
      anchorRect.value = null
      lastSelectionQuote.value = null
    }
    return
  }

  // Only selections inside quotable content (see quotableContainer) are ours.
  const container = quotableContainer(sel)
  if (!container) {
    suppressedSelectionText = null
    if (!barPinned.value && !composerContext.value) {
      barVisible.value = false
      barSource.value = null
      anchorRect.value = null
      lastSelectionQuote.value = null
    }
    return
  }

  const derived = deriveQuoteData(sel, container)
  if (!derived) {
    suppressedSelectionText = null
    if (!barPinned.value && !composerContext.value) {
      barVisible.value = false
      barSource.value = null
      anchorRect.value = null
      lastSelectionQuote.value = null
    }
    return
  }

  // We deliberately hid the bar for THIS selection (翻译 → bottom sheet). The
  // delayed pointerup check / selectionchange still sees the same text and
  // would put the bar straight back. Keep it hidden until the selection is
  // cleared or replaced — a new selection must show normally.
  if (suppressedSelectionText !== null) {
    if (derived.text === suppressedSelectionText) {
      barVisible.value = false
      barSource.value = null
      setQuoteData(null)
      anchorRect.value = null
      lastSelectionQuote.value = null
      return
    }
    suppressedSelectionText = null
  }

  // Capture where the selection sits so the bar can float next to it. Done once
  // here — every quotable branch below (labelled source, chat message, file)
  // surfaces the same bar and wants the same anchor.
  anchorRect.value = selectionAnchorRect(sel)
  // A live selection supersedes a control the bar was following (see
  // `followAnchorEl`): the anchor is now the text, not the button.
  followAnchorEl.value = null
  // ...and which surface it belongs to, so a scroll elsewhere cannot dismiss it.
  quoteAnchorEl.value = container

  // Remember it for the Android native selection menu: by the time that menu's
  // item is tapped the DOM selection is already gone, so this is the only copy.
  lastSelectionQuote.value = derived

  const nextSource = quoteBarSourceForContainer(container)
  // A live DOM selection from another surface supersedes a delayed showBar
  // still waiting out its delay (e.g. a markdown double-click). Leaving that
  // timer alive would overwrite this newer bar 400ms later with the old quote
  // and its old source.
  if (pendingShowSource !== null && pendingShowSource !== nextSource) cancelPendingShow()
  barSource.value = nextSource
  setQuoteData(derived)
  // Android shows its OWN selection menu (Copy / Select all / our 引用 · 评论),
  // so the in-page floating bar would be a duplicate — and it sits UNDER that
  // system window anyway. Keep the quote data (the native menu's action needs
  // it) but do not surface the bar.
  //
  // Only THIS path is suppressed. Terminal / CodeMirror / OpenAPI-iframe
  // selections reach the bar through showBar() and have no native menu, so they
  // must keep it.
  if (nativeSelectionHost()) {
    barVisible.value = false
    barSource.value = null
    return
  }
  barVisible.value = true
}

/**
 * Turn a DOM selection into the QuoteData the bar (and the AI prompt) needs,
 * or null when the selection is not quotable content.
 *
 * Pure derivation: it neither mutates nor reads module state, so the Android
 * native path (handleNativeSelectionAction) can reuse it for a selection that
 * is still live, and it is directly unit-testable. `container` is passed in
 * rather than re-derived so the caller's whitelist decision is the only one.
 */
function deriveQuoteData(sel: Selection, container: HTMLElement): QuoteData | null {
  const text = sel.toString().trim()
  if (!text) return null

  // A labelled non-file source (an issue/PR body, a commit, a task, a CI run)
  // supplies the quote's identity. It has no meaningful file line numbers, so
  // those stay 0 — appending ":0" would be noise in the fence header.
  //
  // The locator attributes on the same region are what make the quote
  // addressable: the label is a human-readable name, so without them neither
  // the jump handler nor the AI can find the origin.
  const source = getQuoteSource(container)
  if (source) {
    return {
      text,
      filePath: source.label,
      language: source.language,
      startLine: 0,
      endLine: 0,
      sourceKind: source.url ? 'url' : 'file',
      ...(source.url ? { url: source.url } : {}),
      // The whole bag, copied as-is. `getQuoteSource` collects every
      // `data-quote-*` attribute, so a region that declares a NEW locator needs
      // no change here — and, crucially, nothing can be silently forgotten on
      // the way out (the meeting token used to be read from the region but not
      // copied, so selecting minutes produced a card with no way back).
      ...(Object.keys(source.locators).length ? { locators: source.locators } : {}),
    }
  }

  // A selection inside a chat message has no file and no line numbers; it is
  // attributed to the message it came from so the quote can be traced back.
  // Optimistic messages have no DB id — the quote is still valid, just not
  // addressable later.
  //
  // The session id/name are attached too: a message id alone is only unique
  // within its session, so without them the quote could not be reopened from
  // another project or after a reload.
  //
  // Built by the SAME builder as the meta-bar "quote this message" button, so
  // quoting a snippet and quoting the whole message produce the same kind of
  // card. They used to be written separately and had drifted (the button's path
  // had no session id at all).
  const msgEl = container.closest('.chat-message')
  if (msgEl) {
    const messageId = messageIdFromKey(msgEl.getAttribute('data-msg-key'))
    return buildMessageQuote(
      text,
      { id: getSessionId(), title: getSessionTitle() },
      messageId,
    )
  }

  const { filePath, language } = getFileInfo(container)
  const { startLine, endLine } = getLineInfo(sel)

  // No file path means no addressable source (e.g. a git diff whose container
  // carried no file name). Tag it explicitly: leaving sourceKind unset would
  // make the client infer 'message' and the drawer would call it a chat quote.
  return {
    text,
    filePath,
    language,
    startLine,
    endLine,
    ...(filePath ? {} : { sourceKind: 'selection' as const }),
  }
}

/**
 * The container a selection is quotable in, or null.
 *
 * The chat selector must be `.chat-message .msg-content-wrapper`, NOT bare
 * `.chat-message`: the row also contains the meta bar, so the wider selector
 * would surface the bar for selections in the timestamp/action area (the
 * chrome guard in evaluateSelection catches the buttons, but the wrapper is the
 * precise content boundary).
 *
 * This stays a WHITELIST on purpose: "quote what I selected" is only useful
 * where the selection is content. An allow-list keeps the bar out of settings,
 * session lists and other chrome, where a quote would carry no meaning and the
 * drawer could only show a generic label.
 *
 * `[data-quotable]` is the opt-in for everything the list cannot know about —
 * a new panel's own content. Presence turns it on, EXCEPT `="false"`, which
 * turns it off: a Vue `:data-quotable="flag"` renders "false" rather than
 * removing the attribute, and a boolean binding that keeps the region quotable
 * after being switched off is a trap. Pair it with `data-quote-source` (and any
 * `data-quote-*` locators) so the card has a label and a way back; without them
 * the quote is still valid, just anonymous.
 */
function quotableContainer(sel: Selection): HTMLElement | null {
  // The visual Markdown editor shares .markdown-body with the preview for
  // typography, but owns its selection UI (formatting and link editing).
  if (closestElement(sel.anchorNode, '.md-editor-host') || closestElement(sel.focusNode, '.md-editor-host')) return null

  // `.transcript` and `.live-chat` are the meeting's own content: the minutes
  // and the chat are text the user may want to quote, and the meeting body
  // carries the token that makes the quote addressable.
  //
  // `.mail-reader__body-region` is a mail body. A rich body's selection is read
  // by the frame bridge (`iframeSelectionQuote.ts`); this entry covers the
  // plain-text body and a drag that starts outside the frame, both of which
  // land on the wrapper carrying the `data-quote-*` identity.
  return closestElement(sel.anchorNode, '.raw-content-pre, .markdown-body, .office-preview-body, .chat-message .msg-content-wrapper, .git-diff-scroll, .transcript, .live-chat, .mail-reader__body-region, [data-quotable]:not([data-quotable="false"])')
}

/** Which surface a DOM selection belongs to, for source-scoped dismissal. */
function quoteBarSourceForContainer(container: HTMLElement): QuoteBarSource {
  if (container.closest('.chat-message')) return 'chat'
  if (container.closest('.mail-reader__body-region')) return 'mail'
  if (container.closest('.raw-content-pre, .markdown-body, .office-preview-body, .pdf-text-layer')) return 'file'
  return 'selection'
}

function onSelectionChange() {
  if (debounceTimer) clearTimeout(debounceTimer)
  debounceTimer = setTimeout(evaluateSelection, 150)
}

function onPointerDown() {
  // A press supersedes any show still waiting out its delay. `showBar` can be
  // called with the default 400ms delay (double-click-to-quote paths); if the
  // user starts a new drag inside that window the timer would fire with the
  // button down, surfacing the PREVIOUS selection's bar mid-drag — the very
  // defect issue #572 is about. The dismissal paths already cancel it; a press
  // is the one non-dismissal that must too.
  cancelPendingShow()
  pointerCount++
  lastPointerActivity = Date.now()
  if (guardStartedAt === 0) guardStartedAt = lastPointerActivity
  // Safety net: mobile native selection UI can swallow the matching pointerup/
  // touchend, which would leave the guard held forever and block the quote bar
  // from appearing. Release it after a short window so a settling selection can
  // still surface the bar (the collapsed bar no longer steals focus mid-drag).
  armStuckTimer()
}

/**
 * (Re)arm the self-heal timer that drops a guard whose release event was
 * swallowed.
 *
 * It only drops the guard once the pointer has been quiet for the whole window.
 * A drag in progress keeps refreshing `lastPointerActivity`, so a busy pointer
 * just re-arms the timer — that is what keeps a long sweep from surfacing the
 * bar mid-drag (issue #572).
 */
function armStuckTimer() {
  if (pointerReleaseTimer) clearTimeout(pointerReleaseTimer)
  pointerReleaseTimer = setTimeout(() => {
    pointerReleaseTimer = null
    const busy = Date.now() - lastPointerActivity < POINTER_STUCK_MS
    const overCeiling = guardStartedAt > 0 && Date.now() - guardStartedAt >= POINTER_GUARD_MAX_MS
    if (pointerCount > 0 && busy && !overCeiling) {
      armStuckTimer()
      return
    }
    pointerCount = 0
    guardStartedAt = 0
    // Re-evaluate: a selection that settled while the guard was stuck can now
    // surface the bar.
    if (debounceTimer) {
      clearTimeout(debounceTimer)
      debounceTimer = null
    }
    debounceTimer = setTimeout(evaluateSelection, 0)
  }, POINTER_STUCK_MS)
}

/**
 * Cancel a `showBar` that is still waiting out its delay.
 *
 * Every dismissal path needs this: a show queued before the user started
 * dragging (or before another surface took over) would otherwise fire later and
 * surface a bar nobody asked for — with the button possibly still down, which is
 * exactly the mid-drag bar issue #572 is about.
 */
function cancelPendingShow() {
  showGeneration++
  if (showTimer) {
    clearTimeout(showTimer)
    showTimer = null
  }
  pendingShowSource = null
}

/**
 * Take back a bar the self-heal timer surfaced, when it turns out the pointer is
 * still down (issue #572).
 *
 * The timer cannot tell a swallowed release from a user who simply paused
 * mid-drag, so it may show the bar over text that is still being selected. The
 * next event that PROVES the button is down has to undo that — otherwise the bar
 * stays on top of the selection for the rest of the drag, which is exactly the
 * reported flicker. Pinned bars (the expanded composer) are left alone.
 */
function retractBarForDrag() {
  if (!barVisible.value || barPinned.value || composerContext.value) return
  cancelPendingShow()
  barVisible.value = false
  barSource.value = null
  setQuoteData(null)
  anchorRect.value = null
  // Same reason as every other dismissal path: the snapshot belongs to the
  // selection this drag has just superseded, and the Android menu would quote it.
  lastSelectionQuote.value = null
}

/**
 * A pointer is moving (issue #572).
 *
 * Two facts live in this handler, and both are needed:
 *
 *  - `buttons !== 0` proves a drag is in progress. It refreshes
 *    `lastPointerActivity` so the self-heal timer keeps re-arming instead of
 *    releasing the guard part-way through a long sweep, and it re-arms the guard
 *    if the timer already dropped it (a long pause before the drag began). The
 *    bar the timer may have surfaced is retracted at the same time.
 *  - `buttons === 0` while the guard is up means the MOUSE button came up without
 *    a `pointerup` reaching us. Releasing here is immediate and precise, instead
 *    of waiting for a quiet window that a slow selection would never satisfy.
 *    Restricted to mouse: touch/pen drags report `buttons` inconsistently across
 *    engines, and treating a 0 there as "released" would surface the bar in the
 *    middle of every touch selection.
 *
 * Only ever raises the count to 1 (never increments), so the release paths stay
 * balanced.
 */
function onPointerMove(e: PointerEvent) {
  if (e.buttons === 0) {
    if (pointerCount > 0 && e.pointerType === 'mouse') releasePointer()
    return
  }
  lastPointerActivity = Date.now()
  if (pointerCount === 0) pointerCount = 1
  if (guardStartedAt === 0) guardStartedAt = lastPointerActivity
  // Unconditional: re-arming is idempotent (it clears the old timer first) and
  // it is what keeps a SECOND finger's drag alive — `releasePointer` cancels the
  // timer on every release, so a press that is still held would otherwise be
  // left without one and could never self-heal.
  armStuckTimer()
  retractBarForDrag()
}


function releasePointer() {
  if (pointerReleaseTimer) {
    clearTimeout(pointerReleaseTimer)
    pointerReleaseTimer = null
  }
  if (pointerCount > 0) pointerCount--
  if (pointerCount === 0) {
    guardStartedAt = 0
    // Re-run the check, but deferred: on touch the final selection often settles
    // only after the pointer is released, so an immediate evaluate can see an
    // empty/collapsed selection and hide the bar (and, by clearing the debounce
    // timer, leave it hidden). On desktop the selection is already final, so the
    // short delay is harmless.
    if (debounceTimer) {
      clearTimeout(debounceTimer)
      debounceTimer = null
    }
    debounceTimer = setTimeout(evaluateSelection, 120)
  }
}

function onPointerUp() {
  releasePointer()
}

/**
 * Hide the floating bar when the page scrolls.
 *
 * The toolbar is `position: fixed` and anchored to the selection's on-screen
 * rect, so once the text scrolls away the bar would sit next to unrelated
 * content (issue #544 requires it to disappear on scroll). Skipped while the
 * bar is pinned — clicking an action pins it (see onRowPointerDown / expand),
 * which covers the expanded input: the user must be able to scroll the page
 * without their half-typed comment vanishing. Scrolls originating INSIDE the
 * bar (the textarea's own scrollbar) are ignored for the same reason.
 *
 * Registered in the capture phase so it sees scrolls from any scrollable
 * ancestor (the markdown body, the chat list, …), which do not bubble.
 */
function onScroll(e: Event) {
  // Scrolling while a pointer is still held is PROOF the drag is alive: this is
  // what auto-scroll at the edge of the viewport looks like — the pointer sits
  // still while the content moves under it. Without this the self-heal timer
  // sees a quiet pointer, drops the guard, surfaces the bar, and the very next
  // scroll event hides it again — the reported flicker (issue #572). Must come
  // BEFORE the `barVisible` early return, which is false for most of a drag.
  if (pointerCount > 0) lastPointerActivity = Date.now()

  if (!barVisible.value) return
  // The bar is attached to a BUTTON (a message's 引用问答), not to text: the
  // button moves whenever the transcript scrolls — which it does on its own
  // while a reply streams — so re-measure instead of dismissing. Dismissing here
  // would close the bar the user is typing into, one frame after opening it.
  if (followAnchorEl.value) {
    const rect = rectOfElement(followAnchorEl.value)
    if (rect) anchorRect.value = rect
    return
  }
  if (barPinned.value || composerContext.value) return
  const target = e.target
  if (target instanceof Element && target.closest('.quote-question-bar')) return
  // A scroll only invalidates the anchor if it moves the quoted content.
  // `document` (the viewport itself) always qualifies — the anchor is viewport
  // space — and so does any scrollable between the viewport and the selection.
  // A scroll in an UNRELATED container (the chat transcript following a stream
  // while the user reads a file preview) does not move the selection, and
  // dismissing then takes the bar away mid-interaction.
  if (target instanceof Element && quoteAnchorEl.value && !scrollMovesSurface(target, quoteAnchorEl.value)) return
  barVisible.value = false
  barSource.value = null
  setQuoteData(null)
  anchorRect.value = null
  lastSelectionQuote.value = null
}

/**
 * Whether a scroll on `scrolled` moves the content `source` lives in.
 *
 * True when `scrolled` IS the source, contains it (an ancestor scrollable —
 * the transcript scrolling under a quoted message, the preview pane under an
 * iframe), or is inside it (a scrollable nested in the quoted region).
 */
function scrollMovesSurface(scrolled: Element, source: Element): boolean {
  return scrolled === source || scrolled.contains(source) || source.contains(scrolled)
}

/** True while any pointer button is held (used to gate mid-drag selection UI). */
export function isPointerPressed() {
  return pointerCount > 0
}

// Global listener management
let listenerCount = 0

/** Reset the bar pinned state (for use when quoteData is cleared externally). */
export function resetQuotePin() {
  barPinned.value = false
}

/** True when the host draws its own selection menu (Android shell). */
export function isNativeSelectionShell(): boolean {
  return nativeSelectionHost()
}

/** The `showBar` shape the iframe bridge helper needs (structural — no import cycle). */
type ShowBarFn = (data: QuoteData, opts?: ShowBarOptions) => void

/**
 * Build the `show` callback a preview iframe's quote bridge needs.
 *
 * Every iframe host (the full-screen HTML preview, the inline quick preview, the
 * OpenAPI/Swagger docs) needs the SAME three decisions, and each is easy to
 * forget in a copy:
 *
 *   - pass the mapped `anchor` through, or the bar falls back to its pinned top
 *     position, far from the text the user just selected;
 *   - `delay: 0`, because the bridge's own debounce has already coalesced the
 *     selection;
 *   - `suppressBar` on Android, where the system's selection menu is the visible
 *     affordance and an in-page bar on top of it would be a duplicate (the quote
 *     is still recorded for that menu's action to read back).
 *
 * They were three hand-written copies and one of them (OpenApiPreview) silently
 * missed `anchor` and `suppressBar` — the reported "menu pops up at the top"
 * defect survived there. Callers now share this factory, so a fourth host
 * cannot drift.
 */
export function makeIframeQuoteShowHandler(
  showBar: ShowBarFn,
  source?: QuoteBarSource,
): (data: QuoteData, anchor: DOMRect | null, sourceEl: Element | null) => void {
  return (data, anchor, sourceEl) => showBar(data, {
    delay: 0,
    anchor,
    anchorEl: sourceEl,
    suppressBar: isNativeSelectionShell(),
    source,
  })
}

export function useQuoteQuestion() {
  const sessionIdentity = useSessionIdentity()

  onMounted(() => {
    listenerCount++
    if (listenerCount === 1) {
      document.addEventListener('selectionchange', onSelectionChange)
      document.addEventListener('pointerdown', onPointerDown)
      // Drag liveness (issue #572): a long sweep must keep the guard up, so the
      // self-heal timer is refreshed by every move with a button still pressed.
      document.addEventListener('pointermove', onPointerMove)
      document.addEventListener('pointerup', onPointerUp)
      document.addEventListener('pointercancel', onPointerUp)
      document.addEventListener('touchend', onPointerUp)
      document.addEventListener('touchcancel', onPointerUp)
      // Capture phase: scrolls on inner containers do not bubble to document.
      document.addEventListener('scroll', onScroll, true)
    }
  })

  onUnmounted(() => {
    listenerCount--
    if (listenerCount === 0) {
      document.removeEventListener('selectionchange', onSelectionChange)
      document.removeEventListener('pointerdown', onPointerDown)
      document.removeEventListener('pointermove', onPointerMove)
      document.removeEventListener('pointerup', onPointerUp)
      document.removeEventListener('pointercancel', onPointerUp)
      document.removeEventListener('touchend', onPointerUp)
      document.removeEventListener('touchcancel', onPointerUp)
      document.removeEventListener('scroll', onScroll, true)
      pointerCount = 0
      // 模块级状态，留到下一个实例身上会默默吞掉它的第一次选区。
      suppressedSelectionText = null
      if (pointerReleaseTimer) {
        clearTimeout(pointerReleaseTimer)
        pointerReleaseTimer = null
      }
    }
  })

  /**
   * Drop the snapshot when the session changes.
   *
   * `lastSelectionQuote` is module-level and deliberately survives a selection
   * collapse (the Android menu's action mode clears the selection before JS is
   * called). But it must not survive a SESSION switch: the text belonged to the
   * previous session's message/file, and on Android the bar never became
   * visible so none of the dismissal paths ran. Without this, tapping 引用 right
   * after switching would quote text from the session the user just left.
   */
  watch(() => sessionIdentity.currentSessionId.value, () => {
    lastSelectionQuote.value = null
  })

  function closeSheet() {
    const sel = window.getSelection()
    if (sel) sel.removeAllRanges()
    cancelPendingShow()
    barVisible.value = false
    barPinned.value = false
    composerContext.value = null
    barSource.value = null
    setQuoteData(null)
    anchorRect.value = null
    followAnchorEl.value = null
    lastSelectionQuote.value = null
    // closeSheet 会把选区清掉，用不上那个抑制状态；但它也是「清场」入口
    // （测试、切会话），所以不能给下一次留下一个没用掉的标记。
    suppressedSelectionText = null
    resetInspectContext()
  }

  /**
   * Open the bar from an entry point with NO quote (e.g. the issue/PR detail
   * header). The bar previews the attachment as a chip; nothing reaches the chat
   * context until the user commits (send or the add button), so dismissing the
   * bar leaves the chat input untouched.
   *
   * `anchorEl` is the control that opened it. When given, the bar floats next to
   * that button instead of parking at the pinned top position — the same
   * treatment a text selection gets (issue #544). Without it the bar can appear
   * far from the button the user just pressed (a message's 引用问答 sits at the
   * bottom of the transcript, while the pinned position is the top of the page).
   * The rect is measured NOW: opening the bar can scroll or reflow the host, and
   * the anchor has to be where the button was when it was pressed.
   */
  function openComposer(ctx: QuoteComposerContext, opts: { anchorEl?: Element | null } = {}) {
    if (!ctx?.url && !ctx?.filePath && !ctx?.quote) return
    composerContext.value = ctx
    barSource.value = null
    // A live selection carries over (select-then-click); otherwise start empty
    // so the full body is never quoted by default.
    const sel = window.getSelection()
    const live = sel && !sel.isCollapsed && sel.toString().trim()
    if (live) {
      anchorRect.value = selectionAnchorRect(sel)
      quoteAnchorEl.value = closestElement(sel.anchorNode, '*')
    } else {
      setQuoteData(null)
      // No selection behind the bar: attach it to the opening control when the
      // caller named one, else keep the pinned top position (a stale anchor from
      // an earlier selection must not drag it off).
      const anchorEl = opts.anchorEl ?? null
      anchorRect.value = anchorEl ? rectOfElement(anchorEl) : null
      quoteAnchorEl.value = anchorEl
      followAnchorEl.value = anchorEl
    }
    barVisible.value = true
    barPinned.value = true
  }

  /**
   * Build the quote payload the composer's target produces, without staging it.
   *
   * Every entry point (file browser, issue/PR detail, CI run) behaves exactly
   * like quoting a text selection: it produces ONE quote card referencing the
   * object, with the typed text as its annotation. It does NOT add a separate
   * file/URL attachment chip, and does not inject the text into the chat input.
   *
   * The selection, when there is one, becomes the card's quoted content; with
   * no selection the card references the whole object (empty text), which the
   * prompt renders as a path/address for the AI to read.
   *
   * Split from the staging so the session picker can hold the payload while the
   * user chooses a destination — and so both delivery paths (live input vs.
   * another session's draft) build the identical card.
   */
  function buildComposerQuote(ctx: QuoteComposerContext | null, note = ''): PendingQuote | null {
    if (!ctx) return null
    const selection = quoteData.value
    if (selection) {
      // The user selected part of the object: that snippet is the content, and
      // it already carries the source label/lines/address.
      return { ...selection, note, id: '' }
    }
    // A payload the caller built ahead of time (meeting records: the content
    // has to be fetched, which this function cannot do).
    if (ctx.quote) return { ...ctx.quote, note, id: '' }
    // No selection: reference the whole object.
    return {
      text: '',
      filePath: ctx.filePath || ctx.label,
      language: '',
      startLine: 0,
      endLine: 0,
      sourceKind: ctx.url ? 'url' : 'file',
      ...(ctx.url ? { url: ctx.url } : {}),
      note,
      id: '',
    }
  }

  /**
   * Tear down the composer's visible state (bar + pending target).
   *
   * Mirrors the old inline sequence in the commit paths. Note it is NOT
   * `hideBar()`: that one deliberately refuses to touch `composerContext` (the
   * editor fires a selectionchange on click, and clearing it there made the
   * commit a silent no-op).
   */
  function clearComposerState() {
    composerContext.value = null
    barSource.value = null
    setQuoteData(null)
    cancelPendingShow()
    barVisible.value = false
    barPinned.value = false
    anchorRect.value = null
    followAnchorEl.value = null
    lastSelectionQuote.value = null
  }

  /** Close the composer without touching unrelated staged quotes. */
  function hideComposer() {
    if (!composerContext.value) return
    composerContext.value = null
    cancelPendingShow()
    barVisible.value = false
    barPinned.value = false
    barSource.value = null
    setQuoteData(null)
    anchorRect.value = null
    followAnchorEl.value = null
    lastSelectionQuote.value = null
  }

  function pinBar() {
    // Pin the bar so it survives selection loss (e.g. after clicking a button)
    barPinned.value = true
  }

  function unpinBar() {
    barPinned.value = false
  }

  /**
   * Programmatically hide the quote bar (used by CodeMirror-based viewers whose
   * selection is internal and never reaches the global selectionchange handler).
   *
   * Only the SELECTION half is torn down. An entry-point-opened composer (file
   * browser / issue / CI run) has no selection to lose and is still in use: the
   * editor fires a selectionchange the moment the user clicks into the bar or
   * types, and clearing composerContext here made the commit a no-op — the
   * button appeared to do nothing at all. The composer is dismissed by its own
   * paths (commit, Escape, click outside, or hideComposer).
   */
  function hideBar(source?: QuoteBarSource) {
    if (composerContext.value) return
    if (source !== undefined) {
      const ownsVisible = barVisible.value && barSource.value === source
      const ownsPending = showTimer !== null && pendingShowSource === source
      if (!ownsVisible && !ownsPending) return
      if (!ownsVisible) {
        cancelPendingShow()
        return
      }
    }
    // Capture the still-live selection BEFORE tearing the quote down: it is
    // what the next selection check must recognise and skip (翻译 → sheet).
    const live = window.getSelection()
    suppressedSelectionText = live && !live.isCollapsed
      ? live.toString().trim() || null
      : null
    cancelPendingShow()
    barVisible.value = false
    barPinned.value = false
    barSource.value = null
    setQuoteData(null)
    anchorRect.value = null
    followAnchorEl.value = null
    lastSelectionQuote.value = null
    resetInspectContext()
  }

  /** Drop the element-inspector identity line and its parent handler. */
  function resetInspectContext() {
    inspectContext.value = null
    inspectParentHandler = null
  }

  /**
   * Show the bar for an element picked in the HTML preview's inspect mode.
   *
   * Differs from a text selection in two ways:
   *   - there is no DOM selection to lose, so the bar is PINNED. Without that
   *     the very next selectionchange (the user clicking the bar itself) would
   *     hide it;
   *   - it carries an identity line (`section.hero > h2.title · 640×48`) and a
   *     "select parent" action, both driven by the inspector that owns the
   *     document.
   *
   * `onSelectParent` is called when that action is pressed; the inspector then
   * climbs one level and calls back into this same path with the parent's
   * payload, so the bar and the highlighted box always agree.
   */
  function showInspectBar(
    data: QuoteData,
    opts: {
      anchor: DOMRect | null
      anchorEl: Element | null
      contextLabel: string
      onSelectParent: () => void
    },
  ) {
    inspectContext.value = opts.contextLabel
    inspectParentHandler = opts.onSelectParent
    showBar(data, { delay: 0, anchor: opts.anchor, anchorEl: opts.anchorEl, source: 'inspect' })
    pinBar()
  }

  /** Move a pinned element bar when the inspected element moves. */
  function updateInspectAnchor(rect: DOMRect | null) {
    if (!barVisible.value) return
    anchorRect.value = rect
  }

  /** The bar's "select parent" action (no-op outside inspect mode). */
  function selectInspectParent() {
    inspectParentHandler?.()
  }

  /**
   * Tear down the element bar.
   *
   * Called when inspect mode ends (toggle off, Esc, file switch) and when the
   * bar closes by any of its own paths. `hideBar` also drops the pin and the
   * payload, so nothing is left for the next quote to inherit.
   */
  function clearInspect() {
    resetInspectContext()
    if (barVisible.value) hideBar('inspect')
  }

  /**
   * 编程式显示引用问答栏（不依赖 selectionchange 事件）。
   * 默认延迟 400ms 显示，避免双击的 pointerdown 事件触发"点击外部关闭"
   * （markdown 预览双击复制依赖此延迟）。传 { delay: 0 } 可立即显示
   * （代码模式拖选无 pointerdown 干扰）。
   *
   * `anchor` is the selection's rect in HOST viewport coordinates, supplied by
   * callers whose selection is not in the host document — an iframe reports its
   * rects in its OWN viewport, so it must map them first (see
   * mapIframeRectToHost). Without it the bar can only pin to the top of the
   * page, far from the text the user just selected.
   *
   * The host selection is still read as a fallback, and it must be read
   * SYNCHRONOUSLY before the delay: by the time the timeout runs the selection
   * may already be cleared (the double-click that triggered this collapses it),
   * and a cleared selection has no rect to measure.
   *
   * `suppressBar` keeps the quote but hides the bar. Android uses it for
   * selections made in a surface that ALSO gets the system's own selection
   * menu (an iframe): the native menu is the visible affordance there, and an
   * in-page bar on top of it would be a duplicate — but the quote still has to
   * be recorded, because that menu's action reads it back
   * (handleNativeSelectionAction).
   */
  function showBar(
    data: QuoteData,
    opts: ShowBarOptions = {},
  ) {
    const sel = window.getSelection()
    const liveHostSelection = sel && !sel.isCollapsed && sel.toString().trim() ? sel : null
    const rect = opts.anchor !== undefined
      ? opts.anchor
      : (liveHostSelection ? selectionAnchorRect(liveHostSelection) : null)
    // The surface whose scroll would move this anchor. A caller that measured a
    // selection in ANOTHER document (the preview iframe) has to name it — the
    // host selection is empty there — otherwise every scroll in the app is
    // treated as relevant (see `onScroll`).
    const sourceEl = opts.anchorEl ?? (liveHostSelection ? closestElement(liveHostSelection.anchorNode, '*') : null)
    const suppress = opts.suppressBar === true
    if (suppress) {
      // The native menu's action runs AFTER the action mode has dismissed and
      // cleared the selection, so this snapshot is the only copy left.
      lastSelectionQuote.value = data
    }
    // Held so a dismissal can cancel it (issue #572): a show queued before the
    // user started dragging would otherwise fire with the button still down.
    if (showTimer) clearTimeout(showTimer)
    const generation = ++showGeneration
    pendingShowSource = opts.source ?? null
    showTimer = setTimeout(() => {
      showTimer = null
      pendingShowSource = null
      if (generation !== showGeneration) return
      barSource.value = opts.source ?? null
      if (suppress) {
        // The bar is hidden because the OS draws its own menu, so NOTHING on
        // screen would explain a quote card appearing in the composer. Writing
        // `quoteData` here did exactly that: on Android, merely selecting text
        // inside a preview (then dismissing the system menu) left a stray quote
        // card above the input. The snapshot in `lastSelectionQuote` is enough —
        // `handleNativeSelectionAction` writes `quoteData` itself when the user
        // actually picks an action from that menu.
        anchorRect.value = rect
        quoteAnchorEl.value = sourceEl
        followAnchorEl.value = null
        return
      }
      setQuoteData(data)
      barVisible.value = true
      anchorRect.value = rect
      quoteAnchorEl.value = sourceEl
      // A selection supersedes any control the bar was following: this anchor
      // is the text itself, and the follow path would overwrite it on the next
      // scroll with the old button's rect.
      followAnchorEl.value = null
    }, opts.delay ?? 400)
  }

  /**
   * Handle an action tapped in the Android native text-selection menu.
   *
   * The native side sends only the action name — the text is read here, because
   * this side also knows the quote's identity (file path, line range, session /
   * message ids), which a bare string would lose.
   *
   * The DOM selection is usually ALREADY GONE by the time this runs: the native
   * menu dismisses its action mode (which clears the selection) before the JS
   * call arrives. So the live selection is only a best-effort first try, and
   * `lastSelectionQuote` — snapshotted while the selection was still live — is
   * the reliable source.
   *
   * Called via window.__clawbenchSelectionAction (installed in App.vue).
   */
  function handleNativeSelectionAction(action: string) {
    if (action !== 'quote' && action !== 'comment' && action !== 'search-file'
      && action !== 'translate') {
      appLog.w(TAG, 'native selection action: unknown action', action)
      return
    }

    // Prefer a live selection (it may still be intact), else the snapshot.
    let data: QuoteData | null = null
    const sel = window.getSelection()
    if (sel && !sel.isCollapsed && sel.toString().trim()) {
      const container = quotableContainer(sel)
      if (container) data = deriveQuoteData(sel, container)
    }
    if (!data) data = lastSelectionQuote.value

    if (!data) {
      // Nothing quotable to act on — e.g. the selection was in a region the
      // whitelist rejects, or it was cleared before we were called.
      appLog.w(TAG, 'native selection action with no quotable selection', action)
      return
    }

    // "搜索文件" treats the selected TEXT as a path and opens the filename
    // search drawer — the SAME drawer tapping a dashed (verified-missing) path
    // opens — but available for any string, including one the renderer never
    // annotated.
    //
    // It deliberately does NOT touch the quote state: no card is staged, the
    // bar is not pinned, and the selection is not adopted as a quote. The user
    // asked to navigate, not to quote.
    if (action === 'search-file') {
      openSelectionAsFile(data.text)
      return
    }

    // "翻译" opens the shared bottom sheet (same as the desktop toolbar's
    // translate button): there is no inline place to show the answer.
    if (action === 'translate') {
      nativeTranslateScopeTarget.value = getLastOverlayScopeTarget()
      nativeTranslateText.value = data.text || ''
      return
    }

    // Adopt it as the active quote so both actions below see it. `quote` reads
    // quoteData; `comment` renders it in the expanded bar.
    setQuoteData(data)
    lastSelectionQuote.value = data
    // The native menu's action mode is already gone, so nothing else will
    // re-evaluate and hide the bar out from under the action.
    barPinned.value = true

    if (action === 'quote') {
      // Same commit as tapping 引用 in the in-page toolbar: deliver the card to
      // the active conversation.
      //
      // The native menu has NO long-press: this item is a single tap and there
      // is no second gesture available on it, so cross-conversation delivery is
      // not reachable from here. It is reachable via 讨论, which opens the
      // in-page bar — and that bar's commit buttons DO support long-press
      // ("send to another conversation"). Keeping 引用 one-tap for the 99% case
      // and leaving the detour to 讨论 is the deliberate trade-off; the
      // alternative (making 引用 open a picker) reinstates exactly the friction
      // issue #560 removed.
      addToConversation('')
      return
    }

    // comment → surface the bar and ask the component to open its input.
    barVisible.value = true
    expandRequest.value++
  }

  /**
   * Open the filename-search picker for the selected text.
   *
   * This is the "搜索文件" entry from the native selection menu, and it opens
   * EXACTLY the same drawer as clicking a dashed (verified-missing) path:
   * `InertPathPicker`. Delegating to `openInertPathPicker` is deliberate — that
   * drawer already owns the candidate list, the line-range hand-off and the
   * "open at line" behaviour, so re-implementing a picker here would guarantee
   * the two entry points drift.
   *
   * The drawer searches by BASENAME (`deriveSearchQuery` strips the directory
   * and any `:42` line suffix), which is what makes an arbitrary selected
   * string work: a chat message often shows only a partial path, and the file
   * usually lives under a different prefix.
   */
  function openSelectionAsFile(raw: string): void {
    const candidate = pickPathLikeToken(raw)
    if (!candidate) return
    openInertPathPicker({ path: candidate })
  }

  /**
   * Choose the most path-like token in a selection.
   *
   * A selection often carries surrounding prose ("see src/a.ts", "in
   * `config.yaml`"). Taking the FIRST token would search for "see" — a word that
   * matches hundreds of files. So prefer a token that looks like a path (a
   * separator, an extension, or a dot-prefixed name), and fall back to the whole
   * trimmed text only when no token looks like one (a bare filename such as
   * "main" is still a legitimate query).
   *
   * Longest wins among path-like tokens: in "src/a.ts or src/b.ts" either is
   * acceptable, but in "a and web/src/long/name.ts" the specific one is what the
   * user pointed at.
   */
  function pickPathLikeToken(raw: string): string {
    const text = raw.trim()
    if (!text) return ''
    // Strip wrapping punctuation a selection may carry: a leading backtick,
    // quote, paren, bracket or brace, and a trailing one plus sentence
    // punctuation ("see src/a.ts.").
    const LEAD = /^[`'"([{]+/
    const TRAIL = /[`'")},.;:\]]+$/
    const tokens = text
      .split(/\s+/)
      .map(t => t.replace(LEAD, '').replace(TRAIL, ''))
      .filter(Boolean)
    if (tokens.length === 0) return ''
    const pathLike = tokens.filter(t => /[/\\]/.test(t) || /\.[A-Za-z0-9]{1,10}$/.test(t))
    if (pathLike.length === 0) return tokens[0]
    return pathLike.reduce((a, b) => (b.length > a.length ? b : a))
  }

  /**
   * Commit the current quote (or composer target) as a card.
   *
   * The destination is the conversation the user is working in — a comment on
   * what you are reading belongs there, and asking "which conversation?" on
   * every single comment is the friction this removed (issue #560). When there
   * is no active session at all, `requestTarget` falls back to the picker.
   *
   * `pickTarget` forces the picker for THIS commit. It is what the long-press /
   * right-click entry sets: cross-session delivery is still reachable, it just
   * stops occupying the primary path.
   */
  function addToConversation(note = '', opts: { pickTarget?: boolean } = {}) {
    // Normalise the annotation once, at capture. It used to be trimmed by
    // addStagedQuote on the way into the draft; now the pending request is the
    // intermediate representation, so trimming has to happen here or the
    // picker would show (and deliver) surrounding whitespace.
    const trimmedNote = note.trim()
    const deliverOpts = opts.pickTarget ? {} : { deliverTo: 'active' as const }
    if (composerContext.value) {
      const ctx = composerContext.value
      // Build the card BEFORE clearing composerContext/quoteData — the builder
      // reads both (the target from ctx, any selection from quoteData), so
      // clearing first would silently produce no card at all.
      const quote = buildComposerQuote(ctx, trimmedNote)
      if (!quote) return

      // The user committed: the target becomes a quote card whose annotation is
      // whatever they typed. Nothing is injected into the chat input and no
      // separate attachment chip is created — this is the same "one card"
      // interaction as quoting a selection.
      //
      // The card is NOT staged locally: requestTarget delivers it (active
      // session, or the session the user picks).
      requestTarget({
        mode: 'add',
        quotes: [{ ...quote, id: mintPendingQuoteId() }],
        attachments: [],
        text: '',
      }, deliverOpts)

      clearComposerState()
      return
    }

    if (!quoteData.value) return
    const quote = quoteData.value
    const sel = window.getSelection()
    if (sel) sel.removeAllRanges()

    requestTarget({
      mode: 'add',
      quotes: [{ ...quote, note: trimmedNote, id: mintPendingQuoteId() }],
      attachments: [],
      text: '',
    }, deliverOpts)

    setQuoteData(null)
    barVisible.value = false
    barSource.value = null
    barPinned.value = false
    anchorRect.value = null
    lastSelectionQuote.value = null
  }

  /**
   * Send from composer mode. Unlike the file-quote flow this works with NO
   * quote: the message is then just the user's input, carrying the URL
   * attachment that openComposer added.
   *
   * The typed text stays the MESSAGE (it is the user's question); the quote
   * rides along as a card. Only the "+" button folds the text into the card as
   * an annotation — "send" means send now.
   *
   * The destination is the conversation the user is working in (issue #560),
   * same as the add path; `pickTarget` (long-press) forces the picker.
   */
  async function sendComposerMessage(userMessage: string, opts: { pickTarget?: boolean } = {}) {
    const input = userMessage.trim()
    // "Send" means send now, and a message needs text: the send button is
    // disabled on empty input, so this only guards a programmatic call. (The
    // "+" button is the way to stage the card and keep typing.)
    if (!input) return

    const ctx = composerContext.value
    // Build the card BEFORE clearing anything: the builder reads both
    // composerContext (the target) and quoteData (any selection), so clearing
    // first would silently produce no card.
    const quote = buildComposerQuote(ctx, '')
    const pendingQuotes = quote ? [{ ...quote, id: mintPendingQuoteId() }] : []

    requestTarget(
      { mode: 'send', quotes: pendingQuotes, attachments: [], text: input },
      opts.pickTarget ? {} : { deliverTo: 'active' },
    )
    clearComposerState()
  }

  async function sendMessage(userMessage: string, opts: { pickTarget?: boolean } = {}) {
    if (composerContext.value) return sendComposerMessage(userMessage, opts)
    if (!quoteData.value || !userMessage.trim()) return

    const q = quoteData.value

    requestTarget({
      mode: 'send',
      quotes: [{ ...q, note: '', id: mintPendingQuoteId() }],
      attachments: [],
      text: userMessage.trim(),
    }, opts.pickTarget ? {} : { deliverTo: 'active' })

    // The bar is dismissed so it cannot float above the picker (--z-quote-bar
    // is above the dialog). The payload lives in the pending request now.
    barVisible.value = false
    barPinned.value = false
    barSource.value = null
    setQuoteData(null)
    anchorRect.value = null
    lastSelectionQuote.value = null
    const sel = window.getSelection()
    if (sel) sel.removeAllRanges()
  }

  return {
    visible: barVisible,
    quoteData,
    anchorRect,
    sheetOpen,
    composerMode,
    composerAttachment,
    // Bumped by the Android native menu to ask the bar to open its input.
    expandRequest,
    // Selection text to translate in the bottom sheet (set by the toolbar's
    // 翻译 button and the Android native menu; clearing it closes the sheet).
    nativeTranslateText,
    nativeTranslateScopeTarget,
    openSheet: () => { sheetOpen.value = true },
    closeSheet,
    openComposer,
    hideComposer,
    pinBar,
    unpinBar,
    showBar,
    hideBar,
    // Element inspector (HTML preview): identity line, parent action, anchor
    // updates while the preview scrolls.
    inspectContext,
    showInspectBar,
    updateInspectAnchor,
    selectInspectParent,
    clearInspect,
    addToConversation,
    sendMessage,
    // Entry point for window.__clawbenchSelectionAction (installed in App.vue).
    handleNativeSelectionAction,
  }
}
