<template>
  <SearchBar
    ref="sbRef"
    :open="open"
    :can-nav="canNav"
    :match-text="countText"
    :model-value="query"
    :case-sensitive="caseSensitive"
    :regexp="regexp"
    :whole-word="wholeWord"
    :labels="labels"
    @input="onQueryInput"
    @prev="goPrev"
    @next="goNext"
    @close="close"
    @enter="onEnter"
    @escape="close"
    @case-change="(v) => setOption('caseSensitive', v)"
    @regexp-change="(v) => setOption('regexp', v)"
    @word-change="(v) => setOption('wholeWord', v)"
  />
</template>

<script setup lang="ts">
import { ref, computed, watch, nextTick, onBeforeUnmount } from 'vue'
import { flashElement } from '@/utils/domFlash'
import { useI18n } from 'vue-i18n'
import SearchBar, { type SearchBarLabels } from '@/components/common/SearchBar.vue'
import {
    SEARCH_MARK_ACTIVE_CLASS,
    SEARCH_MARK_CLASS,
    buildSearchRegex,
    clearSearchHighlights,
    collectTextMatches,
    matchRange,
    setSearchHighlights,
    unwrapSearchMarks,
    wrapTextMatch,
    type TextMatch,
} from '@/utils/documentSearch.ts'

/**
 * Inline find bar for a RENDERED preview — markdown body, or the HTML preview
 * iframe's own document.
 *
 * The two differ only in which document the text nodes live in, so the search
 * engine itself lives in utils/documentSearch.ts (shared, document-agnostic)
 * and this component only owns the bar, the active-match navigation and the
 * scroll/flash feedback.
 *
 * `iframe` (optional) selects the previewed document: the match walk, the
 * `<mark>` wrapping and the scroll all happen inside it. Without it the bar
 * searches `container` in the host document, which is the markdown case.
 */

const { t } = useI18n()

// Localized labels, matching the CodeMirror panel (see CodeMirrorViewer's
// searchPhrases) so both search UIs read the same language.
const labels = computed<SearchBarLabels>(() => ({
    find: t('file.editor.searchPanel.find'),
    replace: t('file.editor.searchPanel.replace'),
    previous: t('file.editor.searchPanel.previous'),
    next: t('file.editor.searchPanel.next'),
    matchCase: t('file.editor.searchPanel.matchCase'),
    regexp: t('file.editor.searchPanel.regexp'),
    byWord: t('file.editor.searchPanel.byWord'),
    replaceAction: t('file.editor.searchPanel.replaceAction'),
    replaceAll: t('file.editor.searchPanel.replaceAll'),
    close: t('file.editor.searchPanel.close'),
}))

const props = defineProps<{
    open: boolean
    // Optional scoped container. When set, search/highlight operations are
    // confined to it. Without it we fall back to the first global
    // .markdown-body (legacy behavior — wrong when multiple such containers
    // coexist on the page, e.g. file preview + SessionSearchDrawer).
    container?: HTMLElement | null
    /**
     * Search inside this iframe's document instead of the host document.
     *
     * A rendered HTML preview loads its content into a sandboxed same-origin
     * iframe, so its text nodes belong to a DIFFERENT document: the host's
     * TreeWalker cannot reach them, and a Range created by the host document
     * cannot span them (surroundContents throws). Passing the element here is
     * what makes find work in that preview at all.
     *
     * Takes precedence over `container`.
     */
    iframe?: HTMLIFrameElement | null
}>()
const emit = defineEmits(['close'])

const sbRef = ref<InstanceType<typeof SearchBar> | null>(null)
const query = ref('')
const caseSensitive = ref(false)
const regexp = ref(false)
const wholeWord = ref(false)

// Active match index (0-based) within matches list.
const activeIndex = ref(0)

const matches = ref<TextMatch[]>([])

/** A match's Range, for the highlight registry (built once per match). */
const ranges = ref<Range[]>([])

// Fallback path only (documents without the Highlight API): every highlighted
// <mark>, one per match, parallel to `matches`.
const marks = ref<HTMLElement[]>([])

/**
 * The node the search walks, or null.
 *
 * In iframe mode this is the previewed document's <body>: its text nodes live
 * there, and the marks must be created by THAT document. Reached lazily on every
 * call (not cached) because the iframe reloads — a cached body would point at a
 * detached document after any content change.
 */
function searchRoot(): Element | null {
    if (!props.iframe) {
        return props.container ?? document.querySelector('.markdown-body')
    }
    try {
        const doc = props.iframe.contentDocument
        return doc?.body ?? doc?.documentElement ?? null
    } catch {
        // Cross-origin (sandbox lost allow-same-origin) — not searchable.
        return null
    }
}

watch(() => props.open, async (val) => {
    if (val) {
        activeIndex.value = 0
        await nextTick()
        sbRef.value?.focus()
        if (query.value) onInput()
    } else {
        clearHighlights()
    }
})

/**
 * Re-run the search when the previewed document is REPLACED.
 *
 * The HTML preview reloads its iframe whenever the file changes on disk (an
 * fsnotify refresh or an AI edit bumps the cache-buster — see FileViewer's
 * `htmlPreviewTimestamp`). A reload is a NEW document: every `<mark>` we wrapped
 * is destroyed with the old one, but `matches`/`marks` still hold the old
 * arrays. The counter kept showing "2/5" while every mark was detached, so
 * "next" silently did nothing (`jumpTo` bails on `!mark.isConnected`) — no
 * error, just a dead button. Content that shrank also left `activeIndex` past
 * the end of the new list.
 *
 * `load` fires on the iframe element for both the initial navigation and every
 * reload, which is exactly the granularity needed. Re-running with the current
 * query keeps the user's search alive across a refresh instead of clearing it.
 */
function onIframeLoad() {
    if (!props.open || !query.value) return
    // The new document is not necessarily laid out yet; re-running synchronously
    // in the load handler can walk a body that is still empty.
    void nextTick(() => {
        if (!props.open || !query.value) return
        activeIndex.value = 0
        applyHighlights()
    })
}

watch(() => props.iframe, (iframe, prev) => {
    prev?.removeEventListener('load', onIframeLoad)
    iframe?.addEventListener('load', onIframeLoad)
}, { immediate: true })

onBeforeUnmount(() => {
    props.iframe?.removeEventListener('load', onIframeLoad)
})

function setOption(key: 'caseSensitive' | 'regexp' | 'wholeWord', value: boolean) {
    if (key === 'caseSensitive') caseSensitive.value = value
    else if (key === 'regexp') regexp.value = value
    else wholeWord.value = value
    onInput()
}

function onEnter(shiftKey: boolean) {
    if (shiftKey) goPrev()
    else goNext()
}

function onQueryInput(value: string) {
    query.value = value
    activeIndex.value = 0
    onInput()
}

function collectMatches(q: string): TextMatch[] {
    const root = searchRoot()
    if (!root || !q.trim()) return []
    return collectTextMatches(root, buildSearchRegex(q, {
        caseSensitive: caseSensitive.value,
        regexp: regexp.value,
        wholeWord: wholeWord.value,
    }))
}

// ── Match highlighting ──────────────────────────────────────────────────────
//
// Preferred: the CSS Custom Highlight API (setSearchHighlights). It paints
// match rectangles from Ranges WITHOUT mutating the tree, so re-running the
// search between keystrokes is a walk + a registry set — measured 23ms where
// the <mark> path took 2258ms (see documentSearch.ts for the numbers).
//
// Fallback (no Highlight API, e.g. older Safari): wrap every match in a
// <mark class="md-search-match">. Reverse document order keeps the offsets of
// earlier matches valid while later ones split their text node. Scoped to the
// resolved root only — never globally, so a sibling .markdown-body
// (SessionSearchDrawer, TaskOverviewTab, …) can't be touched.
//
// ::highlight() failed to render inside the file overlay's `isolation: isolate`
// stacking context in an older Chromium (the reason the mark path was chosen
// originally); verified rendering again in the current target browser before
// the switch (2026-12: Chromium 141).
function unwrapAllMarks() {
    const root = searchRoot()
    if (root) unwrapSearchMarks(root, SEARCH_MARK_CLASS)
    marks.value = []
}

function applyHighlights() {
    const q = query.value
    matches.value = q.trim() ? collectMatches(q) : []
    ranges.value = matches.value.map(matchRange)

    const root = searchRoot()
    const doc = root ? (root.ownerDocument ?? document) : document
    if (setSearchHighlights(doc, ranges.value, ranges.value[activeIndex.value] ?? null)) {
        // Registry path: nothing was wrapped, so there is nothing to unwrap.
        marks.value = []
        applyActive()
        return
    }

    // Fallback: reset the DOM to its pre-mark state, then wrap back-to-front.
    unwrapAllMarks()
    const newMarks: (HTMLElement | null)[] = []
    for (let i = matches.value.length - 1; i >= 0; i--) {
        const mark = wrapTextMatch(matches.value[i], SEARCH_MARK_CLASS)
        newMarks.unshift(mark)
    }
    marks.value = newMarks.filter((m): m is HTMLElement => m !== null)
    applyActive()
}

// Toggle the active match's emphasis. Registry path: repaint the two registry
// entries (a Highlight object is immutable, so the active one must be rebuilt).
// Fallback path: flip the class on the parallel <mark>.
function applyActive() {
    const root = searchRoot()
    if (setSearchHighlights(root?.ownerDocument ?? document, ranges.value, ranges.value[activeIndex.value] ?? null)) {
        return
    }
    marks.value.forEach((mark, i) => {
        mark.classList.toggle(SEARCH_MARK_ACTIVE_CLASS, i === activeIndex.value)
    })
}

function onInput() {
    activeIndex.value = 0
    applyHighlights()
}

// Clear all highlights (registry entries dropped + any fallback marks unwrapped).
function clearHighlights() {
    unwrapAllMarks()
    clearSearchHighlights(searchRoot()?.ownerDocument ?? document)
    matches.value = []
    ranges.value = []
    marks.value = []
}

const canNav = computed(() => matches.value.length > 0)

const countText = computed(() => {
    if (!query.value.trim()) return ''
    if (matches.value.length === 0) return '0/0'
    return `${activeIndex.value + 1}/${matches.value.length}`
})

/**
 * Scroll to (and flash) the match at `index`.
 *
 * Registry path: the active Range's start node — a coordinate-only highlight
 * paints but cannot be scrolled to.
 *
 * Fallback path: the wrapped <mark>. Re-adding the flash class to it would be
 * wrong: `mark.md-search-match-active` is a STATIC background and the flash
 * animation paints the non-active colour, so the match the user just navigated
 * to would dim for the whole blink. A throwaway flash layer is wrapped around
 * the match instead — it inherits the match colours, disappears when the blink
 * ends, and any flash still running on the now-detached match is cleaned up by
 * domFlash on its own timer.
 */
function revealMatch(index: number) {
    const range = ranges.value[index]
    if (!range) return
    const root = searchRoot()
    const node = range.startContainer
    const el = (node.nodeType === Node.ELEMENT_NODE ? node : node.parentElement) as HTMLElement | null
    el?.scrollIntoView({ behavior: 'auto', block: 'center' })
    // Registry path carries no element to animate; the repainted active entry
    // is the feedback.
    if (setSearchHighlights(root?.ownerDocument ?? document, ranges.value, range) || !root) return

    // Re-collect the match: the offsets in `matches` were taken before the
    // fallback wrapped every hit, so they no longer point at the live text.
    // A fresh walk over the (already wrapped) container is safe — marks hold
    // their own text nodes.
    const [live] = collectMatches(query.value).slice(index, index + 1)
    if (!live) return
    const flash = wrapTextMatch(live, 'search-match-flash')
    if (!flash) return
    flashElement(flash, { className: 'search-match-flash' })
}

function goNext() {
    if (!matches.value.length) return
    activeIndex.value = (activeIndex.value + 1) % matches.value.length
    applyActive()
    revealMatch(activeIndex.value)
}

function goPrev() {
    if (!matches.value.length) return
    activeIndex.value = (activeIndex.value - 1 + matches.value.length) % matches.value.length
    applyActive()
    revealMatch(activeIndex.value)
}

// ── Jump: instant center scroll + match-text flash ──────────────────────────

onBeforeUnmount(() => {
    clearHighlights()
})

function close() {
    clearHighlights()
    emit('close')
}

defineExpose({
    focus() {
        sbRef.value?.focus()
    },
})
</script>

<style>
/* Match highlighting (global — the ranges live inside .markdown-body, outside
   this component's scoped styles). Two mechanisms, same colours:
   - ::highlight() for the registry path (setSearchHighlights);
   - mark.md-search-match for the fallback path (documents without the API).
   The opacity values mirror the CodeMirror .cm-searchMatch /
   .cm-searchMatch-selected styles in search-bar.css so every search UI looks
   identical. ::highlight() accepts only a handful of properties — background
   and colour are the portable pair. */
.markdown-body::highlight(cb-search-match) {
  background-color: color-mix(in srgb, var(--accent-color, #4a90d9) 28%, transparent);
  color: inherit;
}
.markdown-body::highlight(cb-search-match-active) {
  background-color: color-mix(in srgb, var(--accent-color, #4a90d9) 55%, transparent);
  color: inherit;
}
.markdown-body mark.md-search-match {
  background: color-mix(in srgb, var(--accent-color, #4a90d9) 28%, transparent);
  color: inherit;
  padding: 0;
}
.markdown-body mark.md-search-match-active {
  background: color-mix(in srgb, var(--accent-color, #4a90d9) 55%, transparent);
}
/* Fallback path's throwaway flash layer (see revealMatch): the rule in
   search-bar.css only animates `.markdown-body mark.md-search-match-active`,
   which would repaint the active match in the NON-active colour for the whole
   blink. This layer sits inside the match, so transparent is what preserves
   the colour underneath. */
.markdown-body mark.search-match-flash {
  background: transparent;
  color: inherit;
  padding: 0;
}
</style>
