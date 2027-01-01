<template>
  <div class="forge-detail">
    <!-- Standard drill-down header: var(--header-height) with a round icon
         button, matching every other detail page. -->
    <div class="forge-detail-header">
      <div class="forge-detail-leading">
        <span v-if="headerIcon" class="panel-header-icon" aria-hidden="true"><component :is="headerIcon" :size="16" /></span>
        <button class="forge-back" @click="emit('back')">
          <ChevronLeft :size="18" />
          <span>{{ t('forge.detail.back') }}</span>
        </button>
      </div>
      <div class="forge-detail-actions">
        <!-- Re-read the item and its comments in place. Visible even in the
             error state: there it retries the initial load instead. -->
        <button
          class="icon-btn icon-btn--lg refresh-spin"
          :class="{ 'refresh-spin--active': refreshBusy }"
          :title="t('common.refresh')"
          :aria-label="t('common.refresh')"
          :disabled="refreshBusy"
          @click="onRefresh"
        >
          <RefreshCw :size="15" />
        </button>
        <!-- Translate the body with the summary model. The target is the
             interface language (no picker); the result keeps the markdown
             layout. -->
        <button
          v-if="detail.item.value"
          ref="translateBtnRef"
          class="icon-btn icon-btn--lg"
          :title="t('forge.detail.translate')"
          :aria-label="t('forge.detail.translate')"
          :disabled="bodyTranslating"
          @click="translateToUiLang()"
        >
          <LoadingIndicator v-if="bodyTranslating" size="sm" inline />
          <Languages v-else :size="15" />
        </button>
        <button
          v-if="detail.item.value"
          class="icon-btn icon-btn--lg"
          :title="t('forge.detail.quote')"
          :aria-label="t('forge.detail.quote')"
          @mousedown.prevent
          @click="onQuote"
        >
          <MessageSquare :size="15" />
        </button>
        <a
          v-if="detail.item.value"
          class="icon-btn icon-btn--lg"
          :href="detail.item.value.url"
          target="_blank"
          rel="noopener noreferrer"
          :title="t('forge.detail.openBrowser')"
        >
          <ExternalLink :size="15" />
        </a>
      </div>
    </div>

    <div v-if="detail.loading.value && !detail.item.value" class="forge-loading forge-loading--skeleton">
      <PanelSkeleton variant="text" :rows="10" :label="t('forge.loading')" />
    </div>

    <div v-else-if="detail.error.value" class="forge-error-card">
      <AlertCircle :size="18" class="forge-error-icon" />
      <div class="forge-error-text">
        <div class="forge-error-title">{{ t('forge.error.generic') }}</div>
        <div class="forge-error-body">{{ detail.error.value.message }}</div>
      </div>
    </div>

    <template v-else-if="detail.item.value">
      <!-- `data-quote-source` labels text selected inside this region so the
           quote pipeline can tag the fence with the issue/PR identity. It is
           deliberately NOT `data-file-path`: that attribute marks a markdown
           body as an attachable file and would grow "add to chat" buttons on
           every code block in the issue body. -->
      <div
        ref="bodyRef"
        class="forge-detail-body"
        :data-quote-source="quoteSourceLabel"
        :data-quote-language="detail.item.value.type"
        :data-quote-url="detail.item.value.url"
        @click="handleContentClick"
      >
        <!-- Title + meta -->
        <div class="forge-detail-title-row">
          <span class="forge-state-dot" :class="`state-${detail.item.value.state}`"></span>
          <div class="forge-detail-title-main">
            <h2 class="forge-detail-title">{{ displayedTitle }}</h2>
            <div class="forge-detail-meta">
              <span class="forge-detail-number">#{{ detail.item.value.number }}</span>
              <span class="forge-meta-sep">·</span>
              <span>{{ detail.item.value.author }}</span>
              <span class="forge-meta-sep">·</span>
              <span>{{ formatTime(detail.item.value.createdAt) }}</span>
              <span class="forge-state-badge" :class="`state-${detail.item.value.state}`">
                {{ t(`forge.state.${stateKey(detail.item.value.state)}`) }}
              </span>
            </div>
          </div>
        </div>

        <!-- Translation exists: switch between the original body and the
             translated one. The translation keeps the markdown layout, so
             headings, lists, tables and code blocks stay where they were. -->
        <div v-if="hasTranslation" class="forge-translate-bar">
          <button
            class="forge-translate-chip"
            :class="{ 'is-active': !showBodyTranslation }"
            @click="showBodyTranslation = false"
          >{{ t('forge.detail.original') }}</button>
          <button
            class="forge-translate-chip"
            :class="{ 'is-active': showBodyTranslation }"
            @click="showBodyTranslation = true"
          >{{ t('forge.detail.translation') }}</button>
          <span class="forge-translate-lang">{{ langLabel(translateLang) }}</span>
          <span class="forge-translate-spacer" />
          <button
            class="forge-translate-chip"
            :disabled="bodyTranslating"
            @click="retranslate"
          >{{ t('forge.detail.retranslate') }}</button>
        </div>

        <!-- Body rendered through the shared markdown pipeline -->
        <div
          v-if="detail.item.value.body"
          class="forge-detail-content markdown-body"
        ><RichTextBlock :html="renderedBody" /></div>

        <!-- CI: the change's pipelines. Change requests only — an issue has no
             branch and therefore no CI. Collapsed by default and fetched on
             first expand, because the list costs an upstream request that most
             PR opens do not need. -->
        <div v-if="detail.item.value.type === 'pr'" class="forge-item-ci">
          <button class="forge-item-ci-header" @click="toggleCi">
            <ChevronRight :size="14" class="forge-item-ci-chevron" :class="{ open: ciOpen }" />
            <Activity :size="14" />
            <span class="forge-item-ci-title">{{ t('forge.detail.ci') }}</span>
            <!-- The count is only known once loaded; showing "0" before the
                 fetch would claim the change has no CI. -->
            <span v-if="ci.loaded.value && ci.pipelines.value.length" class="forge-item-ci-count">
              {{ ci.pipelines.value.length }}
            </span>
          </button>

          <div v-if="ciOpen" class="forge-item-ci-body">
            <div v-if="ci.error.value" class="forge-item-ci-error">
              {{ t('forge.error.generic') }}
            </div>
            <div v-else-if="ci.loading.value" class="forge-item-ci-loading">
              <LoadingIndicator size="sm" :label="t('forge.loading')" />
            </div>
            <div v-else-if="!ci.pipelines.value.length" class="forge-item-ci-empty">
              {{ t('forge.detail.ciEmpty') }}
            </div>
            <template v-else>
              <button
                v-for="run in ci.pipelines.value"
                :key="run.id"
                class="forge-item-ci-row"
                :title="run.name"
                @click="emit('open-pipeline', run.id)"
              >
                <span class="forge-state-dot" :class="`pipeline-${run.status}`"></span>
                <span class="forge-item-ci-name">{{ run.name }}</span>
                <span class="forge-item-ci-meta">
                  <!-- GitLab's MR-pipeline endpoint reports no duration or
                       timestamp, so those cells are simply absent there rather
                       than rendered as a misleading zero. -->
                  <span v-if="run.ref" class="forge-item-ci-ref">{{ run.ref }}</span>
                  <span v-if="run.updatedAt">{{ formatTime(run.updatedAt) }}</span>
                </span>
                <ChevronRight :size="13" class="forge-item-ci-row-chevron" />
              </button>
            </template>
          </div>
        </div>

        <!-- Comments -->
        <div class="forge-comments">
          <div v-if="detail.comments.value.length" class="forge-comments-title">
            <MessageSquare :size="14" />
            <span>{{ detail.comments.value.length }}</span>
          </div>
          <button
            v-if="detail.hasMoreComments.value"
            class="forge-load-more-comments"
            :disabled="detail.loadingComments.value"
            @click="detail.loadOlderComments()"
          >
            {{ detail.loadingComments.value ? t('forge.loading') : t('forge.detail.loadOlder') }}
          </button>
          <div v-for="c in detail.comments.value" :key="c.id" class="forge-comment">
            <div class="forge-comment-meta">
              <span class="forge-comment-author">{{ c.author }}</span>
              <span class="forge-comment-time">{{ formatTime(c.createdAt) }}</span>
              <span class="forge-translate-spacer" />
              <!-- One comment at a time: translating a whole thread up front
                   would spend a model call per reply. -->
              <button
                class="forge-comment-translate"
                :class="{ 'is-on': showCommentTranslation[c.id] }"
                :title="commentTranslateTitle(c.id)"
                :aria-label="commentTranslateTitle(c.id)"
                :disabled="!!commentTranslating[c.id]"
                @click="translateComment(c)"
              >
                <LoadingIndicator v-if="commentTranslating[c.id]" size="sm" inline />
                <Languages v-else :size="12" />
              </button>
            </div>
            <!-- The comment body carries its OWN quote source so a selection
                 here points at this exact comment, not just the issue. The
                 anchor differs per platform (GitHub `#issuecomment-<id>`,
                 GitLab `#note_<id>`), which is why it is built here rather
                 than hard-coded. -->
            <div
              class="forge-comment-body markdown-body"
              :data-quote-source="commentQuoteLabel(c)"
              :data-quote-language="detail.item.value.type"
              :data-quote-url="commentUrl(c)"
            ><RichTextBlock :html="renderComment(c)" /></div>
          </div>
        </div>
      </div>

    </template>

    <!-- Floating code preview for annotated file paths (same card as chat/task). -->
    <CodeLinkPreview v-if="codeLinkPreview.enabled.value" :preview="codeLinkPreview" />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch, nextTick, type Component } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  ChevronLeft, ChevronRight, ExternalLink, MessageSquare, AlertCircle, Activity, Languages,
  RefreshCw,
} from 'lucide-vue-next'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import { useForgeDetail, useForgeItemPipelines } from '@/composables/useForge'
import { renderMarkdownHtml } from '@/composables/useMarkdownRenderer'
import { useFilePathAnnotation } from '@/composables/useFilePathAnnotation'
import { verifyCommitHashes } from '@/composables/useCommitHashAnnotation'
import { useCodeLinkPreview, handleVerifiedFilePathClick } from '@/composables/useCodeLinkPreview'
import { handleCommitAnnotationClick } from '@/composables/useCommitDetailPopover'
import { useLocalhostUrlClickHandler } from '@/composables/useLocalhostAnnotation'
import { handleCodeBlockClick, handleTableBlockClick } from '@/composables/useCodeBlockHeader'
import { useDoubleClickCopy } from '@/composables/useDoubleClickCopy'
import { useQuoteQuestion } from '@/composables/useQuoteQuestion'
import { getQuoteSource } from '@/utils/quoteQuestionUtils'
import CodeLinkPreview from '@/components/file/CodeLinkPreview.vue'
import { appLog } from '@/utils/appLog'
import RichTextBlock from '@/components/chat/RichTextBlock.vue'
import { apiPost } from '@/utils/api'
import { TRANSLATE_TIMEOUT_MS } from '@/utils/apiTimeouts'
import { NATIVE_LANG_LABELS } from '@/utils/textLanguage'
import { useToast } from '@/composables/useToast'
import { SUPPORTED_LOCALES } from '@/i18n/locales.ts'

const TAG = 'ForgeDetail'
const props = defineProps<{
  type: 'issue' | 'pr'
  number: number
  /** Section glyph (GitHub / GitLab), owned by the panel that hosts this view. */
  headerIcon?: Component
}>()
const emit = defineEmits<{
  (e: 'back'): void
  (e: 'quote', payload: { item: { type: 'issue' | 'pr'; number: number; title: string; url: string; slug: string } }): void
  /** Open one of the item's CI runs. The host owns navigation. */
  (e: 'open-pipeline', runId: number): void
}>()

const { t, locale } = useI18n()
const detail = useForgeDetail()
const toast = useToast()

/**
 * The change request's CI runs, for the collapsible section.
 *
 * Fetched on FIRST EXPAND, not with the item: it costs an upstream request and
 * most PR opens never look at CI. `ciOpen` is the UI state; the composable
 * caches the result so collapsing and re-expanding does not re-request.
 */
const ci = useForgeItemPipelines()
const ciOpen = ref(false)

function toggleCi() {
  ciOpen.value = !ciOpen.value
  if (ciOpen.value) void ci.load(props.type, props.number)
}

/** The header's refresh button spins for the initial retry too. */
const refreshBusy = computed(() => detail.loading.value || detail.refreshing.value)

async function onRefresh() {
  if (refreshBusy.value) return
  // Nothing on screen yet (the load failed): a refresh is a retry.
  if (!detail.item.value) {
    void detail.open(props.type, props.number)
    return
  }
  const ok = await detail.refresh()
  if (!ok) {
    toast.show(t('forge.detail.refreshFailed'), { type: 'error', icon: 'warning' })
    return
  }
  // An expanded CI section is its own cached request; keep it in step.
  if (ciOpen.value && props.type === 'pr') void ci.load(props.type, props.number, true)
}

// A different item must not inherit the previous one's runs.
watch(() => [props.type, props.number] as const, () => {
  ci.reset()
  ciOpen.value = false
  // A different item must not inherit the previous one's translations.
  bodyTranslation.value = null
  titleTranslation.value = ''
  translateLang.value = ''
  showBodyTranslation.value = false
  commentTranslations.value = {}
  showCommentTranslation.value = {}
})
// ── Translating the item ──────────────────────────────────────
// The body and each comment are translated on demand. Translations are kept
// per item while it is open; the server caches by content hash, so reopening
// the thread does not pay for the same text again.
const translateBtnRef = ref<HTMLElement | null>(null)
const bodyTranslating = ref(false)
/** Target language of the current translation (title + body share it). */
const translateLang = ref('')
const titleTranslation = ref<string>('')
const bodyTranslation = ref<{ lang: string; text: string } | null>(null)
/** True while the translated view (title and body together) is on screen. */
const showBodyTranslation = ref(false)
const commentTranslations = ref<Record<number, { lang: string; text: string }>>({})
const showCommentTranslation = ref<Record<number, boolean>>({})
const commentTranslating = ref<Record<number, boolean>>({})

function langLabel(code: string): string {
  // Native names: the chip names a language inside a translation, so it must
  // not read as an English string on a Chinese reader's screen.
  return NATIVE_LANG_LABELS[code] ?? SUPPORTED_LOCALES.find((l) => l.code === code)?.label ?? code
}

/** The target language of a translation: the interface's own language. There
 *  is no picker any more — the reader is already reading it. */
function uiLang(): string {
  return (locale.value as string) || 'en'
}

/** The language a comment translates into: the one picked for the body, or the
 *  interface language when the user has not picked one yet. */
function commentTargetLang(): string {
  return translateLang.value || uiLang()
}

async function requestTranslation(text: string, lang: string, refresh = false): Promise<string> {
  const data = await apiPost<{ translation: { text: string } }>('/api/ai/translate', {
    text,
    targetLang: lang,
    refresh,
  }, { timeoutMs: TRANSLATE_TIMEOUT_MS })
  return data.translation.text
}

function translateFailed(err: unknown): void {
  appLog.w(TAG, 'translate failed', err)
  const message = err instanceof Error && err.message ? err.message : t('forge.detail.translateFailed')
  toast.show(message, { type: 'error', icon: 'warning' })
}

/** The header's translate button: one click, straight to the interface
 *  language. */
function translateToUiLang(): void {
  void translateBody(uiLang())
}

const hasTranslation = computed(() => !!titleTranslation.value || !!bodyTranslation.value)

/** The title follows the same 原文/译文 switch as the body. */
const displayedTitle = computed(() => {
  const it = detail.item.value
  if (!it) return ''
  return showBodyTranslation.value && titleTranslation.value ? titleTranslation.value : it.title
})

/**
 * Translate the title AND the body in one go: a foreign issue is unreadable
 * from the title alone, and the bar switches both together.
 */
async function translateBody(lang: string, refresh = false): Promise<void> {
  const it = detail.item.value
  if (!it || bodyTranslating.value) return
  if (!it.title && !it.body) return
  bodyTranslating.value = true
  try {
    const [title, body] = await Promise.all([
      it.title ? requestTranslation(it.title, lang, refresh) : Promise.resolve(''),
      it.body ? requestTranslation(it.body, lang, refresh) : Promise.resolve(''),
    ])
    titleTranslation.value = title
    if (body) bodyTranslation.value = { lang, text: body }
    translateLang.value = lang
    showBodyTranslation.value = true
  } catch (err) {
    translateFailed(err)
  } finally {
    bodyTranslating.value = false
  }
}

function retranslate(): void {
  if (translateLang.value) void translateBody(translateLang.value, true)
}

function commentTranslateTitle(id: number): string {
  if (!commentTranslations.value[id]) return t('forge.detail.translate')
  return showCommentTranslation.value[id] ? t('forge.detail.original') : t('forge.detail.translation')
}

/**
 * First click translates the comment; later clicks switch between the
 * translation and the original.
 */
async function translateComment(c: { id: number; body: string }): Promise<void> {
  if (commentTranslations.value[c.id]) {
    showCommentTranslation.value[c.id] = !showCommentTranslation.value[c.id]
    return
  }
  if (!c.body || commentTranslating.value[c.id]) return
  commentTranslating.value[c.id] = true
  try {
    const lang = commentTargetLang()
    const text = await requestTranslation(c.body, lang)
    commentTranslations.value[c.id] = { lang, text }
    showCommentTranslation.value[c.id] = true
  } catch (err) {
    translateFailed(err)
  } finally {
    commentTranslating.value[c.id] = false
  }
}

const { verifyFilePaths, openFilePath, readLineTargetFromEl } = useFilePathAnnotation()
const { handleLocalhostUrlClick } = useLocalhostUrlClickHandler()

// The detail body renders outside every container that runs path verification
// (chat verifies against #aiChatMessages, tasks against their own refs), so
// annotations produced by the shared markdown pipeline were never checked
// against disk — an issue body mentioning a path that does not exist (an
// example, or a file in another repository) kept a live-looking but dead chip,
// and there was no click handler to open even a real one. This component now
// owns both halves: verifyAnnotations() below, and handleContentClick().
const bodyRef = ref<HTMLElement | null>(null)
const codeLinkPreview = useCodeLinkPreview({ containerRef: bodyRef, source: 'forge' })

// Same double-click-to-copy + quote-reply pipeline as the markdown preview:
// a double-click copies the block and opens the shared quote bar so the user
// can turn the copied text into a chat message without re-selecting it.
//
// No `lineSelector`: the detail body is *rendered* markdown (the `.code-line`
// rows only exist in CodeMirror's raw view), so every double-click resolves to
// a block element. Issue/PR text has no file line numbers, so both line fields
// stay 0 and the quote fence carries no `:N` suffix — matching the selection
// path in useQuoteQuestion, which tags a `data-quote-source` region the same way.
const quoteQuestion = useQuoteQuestion()
const { handleDblClick } = useDoubleClickCopy({
  onCopy(target, text) {
    const el = target as HTMLElement | null
    // Reuse the selection path's label resolution: it walks up to the nearest
    // `[data-quote-source]` region (the issue/PR body) and reads its identity,
    // including the address so the quote can offer a real jump-to-source.
    const source = el ? getQuoteSource(el) : null
    quoteQuestion.showBar({
      text,
      filePath: source?.label || '',
      language: source?.language || '',
      startLine: 0,
      endLine: 0,
      sourceKind: source?.url ? 'url' : 'file',
      ...(source?.url ? { url: source.url } : {}),
    })
  },
})

onMounted(() => {
  void detail.open(props.type, props.number)
})

// Re-render and re-verify whenever the loaded item or its comments change.
// renderId guards against a slow verification pass from a previous item
// mutating the container after the user has moved on.
//
// `loading` MUST be a dependency. The detail body only exists once loading is
// false (the template shows a spinner branch while it is true), and `open()`
// sets item/comments *before* clearing loading. Watching only item/comments
// therefore fired while bodyRef was still null — verifyAnnotations() bailed on
// its `if (!el) return` guard — and nothing ran again when the body finally
// mounted, so no path in an issue/PR body was ever verified and every
// annotation stayed data-path-type-less and unclickable.
let renderId = 0
watch(
  () => [detail.item.value, detail.comments.value, detail.loading.value] as const,
  async () => {
    const id = ++renderId
    await nextTick()
    if (id !== renderId) return
    verifyAnnotations()
  },
  { immediate: true },
)

function verifyAnnotations() {
  const el = bodyRef.value
  if (!el) return
  // Collect what the pipeline actually annotated rather than re-deriving from
  // the body text: the annotation step resolves paths (baseDir, ~, Windows
  // separators) in ways a second parse here would have to duplicate.
  const paths = [...el.querySelectorAll('.chat-file-open-btn[data-file-path]')]
    .map(btn => btn.getAttribute('data-file-path'))
    .filter((p): p is string => !!p)
  if (paths.length > 0) void verifyFilePaths([...new Set(paths)], el)

  const shas = [...el.querySelectorAll('.chat-commit-open-btn[data-commit-sha], .chat-commit-hash-pending[data-commit-sha]')]
    .map(node => node.getAttribute('data-commit-sha'))
    .filter((s): s is string => !!s)
  if (shas.length > 0) void verifyCommitHashes([...new Set(shas)], el)
}

function handleContentClick(event: MouseEvent) {
  // Code / table block header buttons (copy, wrap).
  if (handleCodeBlockClick(event)) return
  if (handleTableBlockClick(event)) return

  // localhost URLs are App-mode only; a no-op on the web.
  if (handleLocalhostUrlClick(event)) return

  // Verified file paths open the code link preview, matching chat/task.
  if (handleVerifiedFilePathClick(event, codeLinkPreview)) return

  const target = event.target as HTMLElement | null

  // Commit annotation: chip → detail card, git button → commit files.
  if (handleCommitAnnotationClick(event)) return

  const btn = target?.closest<HTMLElement>('.chat-file-open-btn[data-file-path]')
  const dirEl = target?.closest<HTMLElement>('.chat-file-path[data-file-path][data-path-type="dir"]')
  const linkOrBtn = btn || dirEl
  if (linkOrBtn) {
    event.preventDefault()
    event.stopPropagation()
    codeLinkPreview.close()
    const { filePath, lineStart, lineEnd, lineRanges } = readLineTargetFromEl(linkOrBtn)
    if (!filePath) return
    if (lineRanges) void openFilePath(filePath, lineStart, lineEnd, 'forge', lineRanges)
    else void openFilePath(filePath, lineStart, lineEnd, 'forge')
    return
  }

  // Double-click on a paragraph/heading/etc. copies it and offers the quote
  // bar. Last in the chain so every interactive target above wins the click
  // first — handleDblClick also resolves anchor clicks, but those are already
  // consumed by the file-path / commit handlers above.
  handleDblClick(event)
}

const renderedBody = computed(() => {
  const body = detail.item.value?.body ?? ''
  if (!body) return ''
  if (showBodyTranslation.value && bodyTranslation.value) {
    return renderMarkdownHtml(bodyTranslation.value.text)
  }
  return renderMarkdownHtml(body)
})

// Comments carry the same annotations, so they render through the pipeline too;
// verification runs once per comment render via the shared watcher above.
function renderComment(c: { id: number; body: string }): string {
  try {
    const translated = commentTranslations.value[c.id]
    const body = showCommentTranslation.value[c.id] && translated ? translated.text : (c.body || '')
    return renderMarkdownHtml(body)
  } catch (err) {
    appLog.w(TAG, 'render comment failed', err)
    return ''
  }
}

/**
 * Label quoted text with the issue/PR it came from, e.g. "acme/widgets#123".
 * Empty when no item is loaded, which makes getQuoteSource() treat the region
 * as unlabelled and fall back to normal file handling.
 */
const quoteSourceLabel = computed(() => {
  const it = detail.item.value
  if (!it) return ''
  return `${it.slug}#${it.number}`
})

/**
 * Build the deep link to one comment.
 *
 * The anchor fragment differs per platform, so this cannot be hard-coded:
 * GitHub uses `#issuecomment-<id>` (and the comment id is a global one, not the
 * per-issue index), GitLab uses `#note_<id>`. Without the fragment the link
 * opens the issue, which is what the item-level url already does — so the
 * fragment is the whole point.
 *
 * Falls back to the item url when there is nothing to anchor to, rather than
 * emitting a link that goes nowhere.
 */
function commentUrl(c: { id: number }): string {
  const it = detail.item.value
  if (!it) return ''
  const base = it.url
  if (!base || !c?.id) return base
  const fragment = it.platform === 'gitlab' ? `#note_${c.id}` : `#issuecomment-${c.id}`
  return `${base}${fragment}`
}

/** Label a quoted comment with its item AND author, e.g. "acme/w#3 · alice". */
function commentQuoteLabel(c: { author: string }): string {
  const base = quoteSourceLabel.value
  if (!base) return ''
  return c?.author ? `${base} · ${c.author}` : base
}

function onQuote() {
  const it = detail.item.value
  if (!it) return
  emit('quote', {
    item: { type: it.type, number: it.number, title: it.title, url: it.url, slug: it.slug },
  })
}

// Map the normalized state to its i18n key. "merged" only exists under
// forge.state; open/closed are shared with the list filter labels.
function stateKey(state: string): string {
  return state === 'merged' ? 'merged' : state === 'closed' ? 'closed' : 'open'
}

function formatTime(iso: string): string {
  if (!iso) return ''
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  return d.toLocaleString()
}
</script>

<style scoped>
/* ── Translation ── */
.forge-translate-bar {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  margin-top: calc(10 * var(--dp));
  flex-wrap: wrap;
}
.forge-translate-chip {
  padding: calc(3 * var(--dp)) calc(8 * var(--dp));
  border: none;
  border-radius: var(--radius-sm, 4px);
  background: var(--bg-tertiary);
  color: var(--text-secondary);
  font-size: var(--font-size-xs, 11px);
  cursor: pointer;
  white-space: nowrap;
}
.forge-translate-chip.is-active {
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
}
.forge-translate-chip:disabled {
  opacity: 0.5;
  cursor: default;
}
.forge-translate-lang {
  font-size: var(--font-size-xs, 11px);
  color: var(--text-hint);
}
.forge-translate-spacer {
  flex: 1;
}
.forge-comment-translate {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
  width: calc(22 * var(--dp));
  height: calc(22 * var(--dp));
  padding: 0;
  border: none;
  border-radius: var(--radius-sm, 4px);
  background: transparent;
  color: var(--text-hint);
  cursor: pointer;
  transition: color var(--duration-base), background var(--duration-base);
}
.forge-comment-translate:hover:not(:disabled) {
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
}
.forge-comment-translate.is-on {
  color: var(--accent-color);
}
.forge-comment-translate:disabled {
  cursor: default;
  opacity: var(--opacity-muted);
}

.forge-detail-content {
  margin-top: calc(14 * var(--dp));
  padding-bottom: calc(14 * var(--dp));
  border-bottom: 1px solid var(--border-color);
}

/* ── Comments ── */
.forge-comments {
  margin-top: calc(14 * var(--dp));
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
}
.forge-comments-title {
  display: flex;
  align-items: center;
  gap: calc(5 * var(--dp));
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-muted);
}
.forge-load-more-comments {
  align-self: center;
  padding: calc(5 * var(--dp)) calc(14 * var(--dp));
  border: 1px solid var(--border-color);
  border-radius: var(--radius-full);
  background: transparent;
  color: var(--accent-color);
  font-size: var(--font-size-sm);
  cursor: pointer;
  transition: border-color var(--duration-base) ease, background var(--duration-base) ease;
}
@media (hover: hover) {
  .forge-load-more-comments:hover:not(:disabled) {
    border-color: var(--accent-color);
    background: var(--bg-secondary);
  }
}
.forge-load-more-comments:disabled { opacity: var(--opacity-muted); cursor: not-allowed; }
.forge-comment {
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  overflow: hidden;
  background: var(--bg-secondary);
}
.forge-comment-meta {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  padding: calc(7 * var(--dp)) var(--space-6);
  border-bottom: 1px solid var(--border-color);
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}
.forge-comment-author { font-weight: var(--font-weight-semibold); color: var(--text-primary); }
.forge-comment-body {
  padding: var(--space-5) var(--space-6);
  background: var(--bg-primary);
}

/* ── CI section ──
   Collapsed by default: the list costs an upstream request, so it is fetched on
   first expand. The rows mirror the pipeline list's rows (state dot + name +
   meta) so a run looks the same wherever it appears. */
.forge-item-ci {
  margin: var(--space-4) var(--space-6) 0;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  overflow: hidden;
}
.forge-item-ci-header {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  width: 100%;
  padding: var(--space-4) var(--space-5);
  border: none;
  background: var(--bg-secondary);
  color: var(--text-primary);
  font-size: var(--font-size-md);
  text-align: left;
  cursor: pointer;
}
@media (hover: hover) {
  .forge-item-ci-header:hover {
    color: var(--accent-color);
  }
}
.forge-item-ci-chevron {
  flex-shrink: 0;
  transition: transform var(--duration-base) ease;
}
.forge-item-ci-chevron.open {
  transform: rotate(90deg);
}
.forge-item-ci-title {
  flex: 1;
  min-width: 0;
}
.forge-item-ci-count {
  flex-shrink: 0;
  color: var(--text-muted);
  font-size: var(--font-size-sm);
  font-variant-numeric: tabular-nums;
}
.forge-item-ci-body {
  border-top: 1px solid var(--border-color);
}
.forge-item-ci-row {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  width: 100%;
  padding: var(--space-4) var(--space-5);
  border: none;
  border-bottom: 1px solid var(--border-color);
  background: transparent;
  color: var(--text-primary);
  font-size: var(--font-size-sm);
  text-align: left;
  cursor: pointer;
}
.forge-item-ci-row:last-child {
  border-bottom: none;
}
@media (hover: hover) {
  .forge-item-ci-row:hover {
    background: var(--bg-secondary);
  }
  .forge-item-ci-row:hover .forge-item-ci-row-chevron {
    color: var(--accent-color);
  }
}
/* The dot is a status marker here, not a title-aligned bullet. */
.forge-item-ci-row .forge-state-dot {
  margin-top: 0;
}
.forge-item-ci-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.forge-item-ci-meta {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  flex-shrink: 0;
  color: var(--text-muted);
  font-size: var(--font-size-xs);
}
.forge-item-ci-row-chevron {
  flex-shrink: 0;
  color: var(--text-hint);
}
.forge-item-ci-empty,
.forge-item-ci-error {
  padding: var(--space-5);
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}
.forge-item-ci-error {
  color: var(--color-red);
}
.forge-item-ci-loading {
  padding: var(--space-5);
  display: flex;
  justify-content: center;
}

</style>
