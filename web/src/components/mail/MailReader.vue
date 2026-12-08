<template>
  <div class="mail-reader">
    <div class="mail-reader__head">
      <Mail :size="14" class="panel-header-icon" />
      <button class="mail-icon-btn" :title="t('mail.reader.back')" @click="emit('back')">
        <ArrowLeft />
      </button>
      <div class="mail-reader__title" :title="detail?.subject">{{ detail?.subject || t('mail.list.noSubject') }}</div>
      <button class="mail-icon-btn" :title="detail?.flagged ? t('mail.reader.unstar') : t('mail.reader.star')"
        :disabled="busy" @click="toggleFlagged">
        <Star :class="{ 'is-on': detail?.flagged }" />
      </button>
    </div>

    <!-- One icon row, matching every other quote entry point. ActionBar shows the
         labels when the pane can hold them and lets the row scroll (drag + edge
         fades) when it cannot, so no action is ever unreachable. -->
    <ActionBar
      ref="actionsRef"
      class="mail-reader__actions"
      mode="scroll"
      size="bar"
    >
      <button class="mail-icon-btn" :title="t('mail.reader.reply')" :aria-label="t('mail.reader.reply')"
        :disabled="busy" @click="emit('reply', 'reply')">
        <Reply />
        <span class="action-label">{{ t('mail.reader.reply') }}</span>
      </button>
      <button class="mail-icon-btn" :title="t('mail.reader.replyAll')" :aria-label="t('mail.reader.replyAll')"
        :disabled="busy" @click="emit('reply', 'replyAll')">
        <ReplyAll />
        <span class="action-label">{{ t('mail.reader.replyAll') }}</span>
      </button>
      <button class="mail-icon-btn" :title="t('mail.reader.forward')" :aria-label="t('mail.reader.forward')"
        :disabled="busy" @click="emit('reply', 'forward')">
        <Forward />
        <span class="action-label">{{ t('mail.reader.forward') }}</span>
      </button>
      <!-- Quote this email into a conversation. It goes through the SAME quote
           bar as a commit / task / issue, so it can carry an annotation and be
           sent to another session; the card jumps back here via `mailId`. -->
      <button class="mail-icon-btn" :title="t('mail.reader.quoteToChat')" :aria-label="t('mail.reader.quoteToChat')"
        @click="quoteToChat">
        <MessageSquare />
        <span class="action-label">{{ t('mail.reader.quoteToChat') }}</span>
      </button>
      <!-- Translate the body with the summary model. The menu picks the target
           language; the result is cached server-side per (mail, language). -->
      <button ref="translateBtnRef" class="mail-icon-btn" :title="t('mail.reader.translate')"
        :aria-label="t('mail.reader.translate')" :disabled="busy || translating" @click="showTranslateMenu = true">
        <LoadingIndicator v-if="translating" size="sm" inline />
        <Languages v-else />
        <span class="action-label">{{ t('mail.reader.translate') }}</span>
      </button>
      <span class="mail-reader__spacer" />
      <button class="mail-icon-btn" :title="detail?.seen ? t('mail.reader.markUnread') : t('mail.reader.markRead')"
        :aria-label="detail?.seen ? t('mail.reader.markUnread') : t('mail.reader.markRead')"
        :disabled="busy" @click="toggleSeen">
        <Mail v-if="detail?.seen" />
        <MailOpen v-else />
        <span class="action-label">{{ detail?.seen ? t('mail.reader.markUnread') : t('mail.reader.markRead') }}</span>
      </button>
      <button class="mail-icon-btn is-danger" :title="t('mail.reader.delete')"
        :aria-label="t('mail.reader.delete')" :disabled="busy" @click="remove">
        <Trash2 />
        <span class="action-label">{{ t('mail.reader.delete') }}</span>
      </button>
    </ActionBar>

    <PopupMenu v-model:show="showTranslateMenu" :target-element="translateBtnRef" :menu-items-count="TRANSLATE_LANGS.length">
      <div
        v-for="lang in TRANSLATE_LANGS"
        :key="lang.code"
        class="mail-lang-item"
        :class="{ 'is-current': translation?.targetLang === lang.code }"
        @click="chooseLang(lang.code)"
      >
        {{ lang.label }}
      </div>
    </PopupMenu>

    <div class="mail-reader__meta">
      <div class="mail-reader__from">
        <!-- Same sender colour as the list row, so the message the user just
             clicked keeps its identity instead of turning grey on open. -->
        <span class="mail-reader__avatar" :style="{ '--mail-hue': senderHue }" aria-hidden="true">{{ senderInitial }}</span>
        <span class="mail-reader__name">{{ detail ? mailSenderLabel(detail) : '' }}</span>
        <span class="mail-reader__addr">{{ detail?.fromAddr }}</span>
      </div>
      <div class="mail-reader__time">{{ sentAtLabel }}</div>
      <div v-if="detail?.to?.length" class="mail-reader__recipients">
        <span class="mail-reader__meta-label">{{ t('mail.reader.to') }}</span>
        {{ detail.to.map((a) => a.addr).join(', ') }}
      </div>
      <div v-if="detail?.cc?.length" class="mail-reader__recipients">
        <span class="mail-reader__meta-label">{{ t('mail.reader.cc') }}</span>
        {{ detail.cc.map((a) => a.addr).join(', ') }}
      </div>
    </div>

    <div class="mail-reader__body">
      <div v-if="loading" class="mail-reader__loading">
        <LoadingIndicator size="sm" inline />
      </div>
      <EmptyState v-else-if="error" :icon="TriangleAlert" :title="t('mail.reader.errorTitle')" :desc="error" />
      <template v-else-if="detail">
        <div v-if="showImagesBar" class="mail-reader__images">
          <span>{{ t('mail.reader.imagesBlocked') }}</span>
          <button class="mail-chip" @click="allowRemoteImages = true">{{ t('mail.reader.showImages') }}</button>
        </div>
        <!-- Translation exists: switch between the original body and the
             translated one. The original stays the default so the reader never
             silently replaces what the sender wrote. -->
        <div v-if="translation" class="mail-reader__translate-bar">
          <button class="mail-chip" :class="{ 'is-active': !showTranslated }"
            @click="showTranslated = false">{{ t('mail.reader.original') }}</button>
          <button class="mail-chip" :class="{ 'is-active': showTranslated }"
            @click="showTranslated = true">{{ t('mail.reader.translation') }}</button>
          <span class="mail-reader__translate-lang">{{ langLabel(translation.targetLang) }}</span>
          <span class="mail-reader__spacer" />
          <button class="mail-chip" :disabled="translating"
            @click="translate(translation.targetLang, true)">{{ t('mail.reader.retranslate') }}</button>
        </div>
        <div v-bind="quoteRegionAttrs" class="mail-reader__body-region">
          <pre v-if="showTranslated && translation && !translation.bodyHtml" class="mail-reader__text">{{ translation.body }}</pre>
          <iframe
            v-else-if="docSource"
            ref="bodyFrameRef"
            class="mail-reader__frame"
            sandbox="allow-same-origin allow-popups allow-popups-to-escape-sandbox"
            referrerpolicy="no-referrer"
            :srcdoc="docSource"
            @load="attachQuoteBridge"
          />
          <pre v-else-if="detail.bodyText" class="mail-reader__text">{{ detail.bodyText }}</pre>
          <EmptyState
            v-else
            :icon="MailOpen"
            :title="t('mail.reader.noBody')"
            :desc="t('mail.reader.noBodyDesc')"
          />
        </div>
      </template>
    </div>

    <div v-if="attachments.length > 0" class="mail-reader__attachments">
      <div class="mail-reader__attachments-title">{{ t('mail.reader.attachments', { n: attachments.length }) }}</div>
      <div v-for="a in attachments" :key="a.id" class="mail-attachment-row">
        <a
          class="mail-attachment"
          :href="`/api/mail/messages/${a.messageId}/attachments/${a.id}`"
          :download="a.filename"
        >
          <component
            :is="attachmentIcon(a)"
            class="mail-attachment__icon"
            :class="`is-${mailAttachmentKind(a.filename, a.contentType)}`"
          />
          <span class="mail-attachment__name">{{ a.filename }}</span>
          <span class="mail-attachment__size">{{ formatMailSize(a.size) }}</span>
        </a>
        <!-- Add the attachment to the chat input. The bytes are re-uploaded
             into the project's uploads directory: chat attachments are
             validated to live inside the project, and the mail store is not
             inside it. -->
        <button
          class="mail-attachment__chat"
          :title="t('mail.reader.attachToChat')"
          :aria-label="t('mail.reader.attachToChat')"
          :disabled="attachingId === a.id"
          @click="attachToChat(a)"
        >
          <LoadingIndicator v-if="attachingId === a.id" size="sm" inline />
          <MessageSquarePlus v-else :size="14" />
        </button>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch, type Component } from 'vue'
import { useI18n } from 'vue-i18n'
import { mailAttachmentKind, mailHue, mailInitial } from '@/utils/mailColors'
import { ArrowLeft, Forward, FileArchive, FileImage, FileSpreadsheet, FileText, Languages, Mail, MailOpen, MessageSquare, MessageSquarePlus, Paperclip, Reply, ReplyAll, Star, Trash2, TriangleAlert } from 'lucide-vue-next'
import EmptyState from '@/components/common/EmptyState.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import PopupMenu from '@/components/common/PopupMenu.vue'
import { apiGet, apiPost } from '@/utils/api'
import { appLog } from '@/utils/appLog'
import { buildMailDocument, hasRemoteImages } from '@/utils/mailHtml'
import {
  mailFullTimestamp,
  formatMailSize,
  mailErrorMessage,
  mailSenderLabel,
  type MailAttachment,
  type MailMessage,
  type MailMessageDetail,
  type MailTranslation,
} from '@/utils/mailTypes'
import { refreshMailUnread } from '@/composables/useMailUnread'
import ActionBar from '@/components/common/ActionBar.vue'
import { useQuoteQuestion, makeIframeQuoteShowHandler } from '@/composables/useQuoteQuestion'
import { attachIframeSelectionQuoteBridge, resolveIframeWindow } from '@/utils/iframeSelectionQuote.ts'
import { useFileUpload } from '@/composables/useFileUpload'
import { useToast } from '@/composables/useToast'
import { buildMailQuote, mailQuoteLabel } from '@/utils/mailQuote'
import { localConfig } from '@/composables/useSettingsConfig'
import { SUPPORTED_LOCALES } from '@/i18n/locales'

const props = defineProps<{ messageId: number }>()
const emit = defineEmits<{
  back: []
  reply: [mode: 'reply' | 'replyAll' | 'forward']
  deleted: []
  updated: [msg: MailMessage]
}>()

const { t } = useI18n()
const detail = ref<MailMessageDetail | null>(null)
const loading = ref(false)
const error = ref('')
const busy = ref(false)
/** Per-message override: the reader pressed "Show images" on this message. */
const allowRemoteImages = ref(false)

/**
 * Whether this message may load remote images right now.
 *
 * The default comes from 设置 → 邮件 → 邮件阅读 (`mailLoadRemoteImages`, on out of
 * the box). Keeping it as a computed rather than seeding the ref means flipping
 * the switch takes effect on the message already on screen instead of the next
 * one. The per-message override only ever adds permission — turning the global
 * switch off still blocks a message the user had not explicitly allowed.
 */
const imagesAllowed = computed(
  () => localConfig.mailLoadRemoteImages !== false || allowRemoteImages.value,
)

const attachments = computed(() => (detail.value?.attachments ?? []).filter((a: MailAttachment) => !a.inline))
const senderHue = computed(() => mailHue(detail.value?.fromAddr || detail.value?.fromName || ''))
const senderInitial = computed(() => mailInitial(detail.value?.fromName ?? '', detail.value?.fromAddr ?? ''))

/**
 * One glyph per attachment type.
 *
 * A paperclip for everything made a six-file mail look like six copies of the
 * same thing; the type is what the user is actually looking for ("where is the
 * PDF"). `other` keeps the neutral paperclip so an unknown file is not
 * mislabelled as a document.
 */
const ATTACHMENT_ICON: Record<string, Component> = {
  image: FileImage,
  pdf: FileText,
  archive: FileArchive,
  sheet: FileSpreadsheet,
  doc: FileText,
  other: Paperclip,
}

function attachmentIcon(a: MailAttachment): Component {
  return ATTACHMENT_ICON[mailAttachmentKind(a.filename, a.contentType)] ?? Paperclip
}

// ── Action-row labels ─────────────────────────────────────────
// Same rule as the chat action bar (shared composable): labels are always in the
// DOM and shown only when the row proves it can hold them. Falling back to
// icons-only is better than overflowing a strip whose scrollbar is hidden.
const actionsRef = ref<{ measure: () => void } | null>(null)

defineExpose({ measureActionLabels: () => actionsRef.value?.measure() })

// ── Handing this email to the chat ─────────────────────────────
const quoteQuestion = useQuoteQuestion()
const { uploadAndAttach } = useFileUpload()
const toast = useToast()

/** Attachment currently being copied into the chat (0 = none). */
const attachingId = ref(0)

/**
 * Quote this email into a conversation.
 *
 * Same payload shape as every other entry point (label + sourceKind + locator),
 * so the card gets the mail icon and its "jump to source" works. The BODY is
 * inlined because the AI has no way to fetch an email from `mail: <id>` — the
 * id exists for the client's jump, and the label alone tells the model nothing
 * it can read.
 *
 * It opens the shared quote bar (composer mode) rather than staging directly:
 * the user almost always wants to say WHY they are quoting a mail, and the bar
 * is also where a different destination session is chosen.
 */
function quoteToChat(): void {
  const d = detail.value
  if (!d) return
  // One shared builder: dropping a mail row on the chat produces the same card.
  const quote = buildMailQuote(d, t('mail.list.noSubject'))
  quoteQuestion.openComposer({ quote, label: quote.filePath })
}

// ── Translating the body ──────────────────────────────────────
/** Target languages are the languages the UI ships with: the reader must not
 *  offer a translation the rest of the interface cannot be read in. */
const TRANSLATE_LANGS = SUPPORTED_LOCALES

const translateBtnRef = ref<HTMLElement | null>(null)
const showTranslateMenu = ref(false)
const translating = ref(false)
/** The current translation, or null when the mail has not been translated. */
const translation = ref<MailTranslation | null>(null)
/** Which body is on screen once a translation exists. */
const showTranslated = ref(false)

function langLabel(code: string): string {
  return TRANSLATE_LANGS.find((l) => l.code === code)?.label ?? code
}

function chooseLang(code: string): void {
  void translate(code)
}

/**
 * Translate the body into `code`.
 *
 * `refresh` re-runs the model even when the server already has this language
 * cached (the bar's "retranslate"). The server caches per (mail, language), so
 * picking a language the user already translated is instant.
 */
async function translate(code: string, refresh = false): Promise<void> {
  const d = detail.value
  if (!d || translating.value) return
  translating.value = true
  try {
    const data = await apiPost<{ translation: MailTranslation }>(
      `/api/mail/messages/${d.id}/translate`,
      { targetLang: code, refresh },
    )
    // The user may have moved to another mail while the model was working; a
    // late answer must not land on the new message.
    if (detail.value?.id !== d.id) return
    translation.value = data.translation
    showTranslated.value = true
  } catch (e) {
    appLog.w('MailReader', 'translate failed', e)
    toast.show(mailErrorMessage(e, t), { type: 'error', icon: 'warning' })
  } finally {
    translating.value = false
  }
}

/**
 * Show the translation this mail already has, if any.
 *
 * Translations are cached server-side per (mail, language). Restoring the most
 * recent one means reopening a mail lands on the translated body the reader saw
 * last time, without another model call; the bar still offers the original.
 */
async function restoreTranslation(gen: number, id: number): Promise<void> {
  try {
    const data = await apiGet<{ translation: MailTranslation | null }>(
      `/api/mail/messages/${id}/translate`,
    )
    // A late answer must not land on a different mail.
    if (gen !== generation || detail.value?.id !== id) return
    if (!data.translation) return
    translation.value = data.translation
    showTranslated.value = true
  } catch (e) {
    // Restoring is an optimisation: a failure here must not disturb the reader.
    appLog.w('MailReader', 'restore translation failed', e)
  }
}

// ── Selecting the body ─────────────────────────────────────────
const bodyFrameRef = ref<HTMLIFrameElement | null>(null)

/**
 * Surface the shared quote bar for text selected INSIDE the body frame.
 *
 * The body is its own document, so a selection in it never fires the host's
 * `selectionchange` and the global handler cannot see it. The frame is sandboxed
 * WITHOUT `allow-scripts` (utils/mailHtml.ts — that omission is what stops a
 * payload DOMPurify missed from running), but `allow-same-origin` still lets the
 * host read the document: a parent listener on the frame's `selectionchange`
 * fires normally, which is exactly what this bridge does.
 *
 * The identity is the MESSAGE, not a path: the card must carry `sourceKind:
 * 'mail'` plus the `mail` locator so it renders with the mail icon and its
 * "jump to source" re-opens this email. The label is the same `主题 · 发件人` the
 * whole-message button uses, so a snippet quote and a full quote are
 * recognisably the same mail in the transcript.
 */
let disposeQuoteBridge: (() => void) | null = null

async function attachQuoteBridge(): Promise<void> {
  // Re-copying the frame's document (`srcdoc` changes when the message or the
  // image permission changes) fires `load` again, and a disposed bridge must
  // never stay attached to the dead document — always dispose before attaching.
  disposeQuoteBridge?.()
  disposeQuoteBridge = null
  if (!detail.value) return
  const win = await resolveIframeWindow(() => bodyFrameRef.value)
  if (!win) return
  disposeQuoteBridge = attachIframeSelectionQuoteBridge({
    win,
    filePath: () => {
      const d = detail.value
      return d ? mailQuoteLabel(d, t('mail.list.noSubject')) : ''
    },
    identity: () => {
      const d = detail.value
      if (!d) return {}
      return { sourceKind: 'mail', locators: { mail: String(d.id) } }
    },
    // Shared with every other framed preview: maps the frame's anchor into host
    // coordinates, shows immediately, and suppresses the in-page bar on Android
    // (the system menu is the affordance there).
    show: makeIframeQuoteShowHandler(quoteQuestion.showBar),
    hide: () => quoteQuestion.hideBar(),
  })
}

/**
 * The plain-text body is a `<pre>` in the HOST document, so it never reaches the
 * frame bridge. Mark the region with `data-quote-*` and let the host's own
 * selection handler attribute it: `data-quote-language="mail"` renders the mail
 * icon, and the `mail` locator makes "jump to source" re-open this email.
 *
 * The wrapper also covers a drag that starts outside the frame (the margins);
 * a rich body's actual text selection is handled by the bridge above.
 */
const quoteRegionAttrs = computed(() => {
  const d = detail.value
  if (!d) return {}
  return {
    'data-quote-source': mailQuoteLabel(d, t('mail.list.noSubject')),
    'data-quote-language': 'mail',
    'data-quote-mail': String(d.id),
  }
})

/**
 * Add one attachment to the chat input.
 *
 * The bytes are re-fetched and uploaded into the project's uploads directory
 * instead of referencing the mail store path: chat attachments are validated to
 * live inside the project, and `{data-dir}/mail/attachments/...` is not inside
 * it. Going through `uploadAndAttach` also means the normal size limit, progress
 * chip and dedupe apply, exactly as if the file had been dropped in.
 */
async function attachToChat(a: MailAttachment): Promise<void> {
  if (attachingId.value) return
  attachingId.value = a.id
  try {
    const res = await fetch(`/api/mail/messages/${a.messageId}/attachments/${a.id}`)
    if (!res.ok) throw new Error(`HTTP ${res.status}`)
    const blob = await res.blob()
    const file = new File([blob], a.filename, { type: a.contentType || blob.type || 'application/octet-stream' })
    await uploadAndAttach([file])
  } catch (e) {
    appLog.w('MailReader', 'attach to chat failed', e)
    toast.show(t('mail.reader.attachFailed'), { type: 'error', icon: 'warning' })
  } finally {
    attachingId.value = 0
  }
}
const sentAtLabel = computed(() =>
  detail.value ? mailFullTimestamp(detail.value.sentAt) : '',
)
/**
 * The HTML the pane is showing right now: the translated markup when the
 * translated view is active and the translation kept it, otherwise the
 * original. A plain-text translation has no markup, so the original HTML must
 * not leak through behind it.
 */
const activeHtml = computed(() => {
  if (showTranslated.value && translation.value?.bodyHtml) return translation.value.bodyHtml
  if (showTranslated.value && translation.value) return ''
  return detail.value?.bodyHtml ?? ''
})
const showImagesBar = computed(
  () => !!activeHtml.value && hasRemoteImages(activeHtml.value) && !imagesAllowed.value,
)
const docSource = computed(() => {
  if (!activeHtml.value) return ''
  return buildMailDocument(activeHtml.value, { allowRemoteImages: imagesAllowed.value })
})

let generation = 0

async function load(): Promise<void> {
  const gen = ++generation
  loading.value = true
  error.value = ''
  // The override is per message: moving to another mail re-applies the
  // configured default instead of carrying the previous message's answer.
  allowRemoteImages.value = false
  // Translations are per message too: a stale translation must never be shown
  // under a different mail's subject.
  translation.value = null
  showTranslated.value = false
  showTranslateMenu.value = false
  try {
    const data = await apiGet<{ message: MailMessageDetail }>(`/api/mail/messages/${props.messageId}`)
    if (gen !== generation) return
    detail.value = data.message
    // Opening marks it read on the server. Tell the list as well: in the wide
    // layout the row stays on screen next to the reader, and patching it is
    // the only thing that drops its unread styling without a full reload.
    emit('updated', data.message)
    // Same for the dock badge and the folder counters.
    void refreshMailUnread()
    // Bring back the translation this mail already has (see the function).
    void restoreTranslation(gen, data.message.id)
  } catch (e) {
    if (gen !== generation) return
    appLog.w('MailReader', 'load failed', e)
    error.value = mailErrorMessage(e, t)
  } finally {
    if (gen === generation) loading.value = false
  }
}

watch(() => props.messageId, load, { immediate: true })

onBeforeUnmount(() => {
  disposeQuoteBridge?.()
  disposeQuoteBridge = null
})

async function patchFlags(body: { seen?: boolean; flagged?: boolean }): Promise<void> {
  if (!detail.value) return
  busy.value = true
  try {
    const data = await apiPost<{ message: MailMessage }>(`/api/mail/messages/${detail.value.id}/flags`, body)
    detail.value = { ...detail.value, ...data.message }
    emit('updated', data.message)
    void refreshMailUnread()
  } catch (e) {
    appLog.w('MailReader', 'flag update failed', e)
  } finally {
    busy.value = false
  }
}

function toggleFlagged(): void {
  void patchFlags({ flagged: !detail.value?.flagged })
}

function toggleSeen(): void {
  void patchFlags({ seen: !detail.value?.seen })
}

async function remove(): Promise<void> {
  if (!detail.value) return
  busy.value = true
  try {
    await apiPost(`/api/mail/messages/${detail.value.id}/delete`, {})
    void refreshMailUnread()
    emit('deleted')
  } catch (e) {
    appLog.w('MailReader', 'delete failed', e)
    error.value = mailErrorMessage(e, t)
  } finally {
    busy.value = false
  }
}
</script>

<style scoped>
.mail-reader {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-height: 0;
}
.mail-reader__head {
  display: flex;
  align-items: center;
  gap: var(--space-2, 4px);
  /* Same row geometry as the list toolbar it was opened from: the shared
     panel-header rule owns height / surface / divider (both layouts), and the
     vertical padding is gone so it cannot grow the row. */
  height: var(--header-height);
  padding: 0 var(--space-3, 6px);
  border-bottom: 1px solid var(--border-color);
  flex-shrink: 0;
}
.mail-reader__title {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--font-size-md, 14px);
  font-weight: 600;
  color: var(--text-primary);
}
.mail-reader__actions {
  height: var(--toolbar-row-height);
  padding: 0 var(--space-3, 6px);
  border-bottom: 1px solid var(--border-color);
  flex-shrink: 0;
}
.mail-reader__spacer {
  flex: 1;
}
.mail-chip {
  flex: none;
  padding: calc(3 * var(--dp)) calc(8 * var(--dp));
  font-size: var(--font-size-xs, 11px);
  color: var(--text-secondary);
  background: var(--bg-tertiary);
  border: none;
  border-radius: var(--radius-sm, 4px);
  cursor: pointer;
  white-space: nowrap;
}
.mail-chip:hover:not(:disabled) {
  background: var(--bg-hover, rgba(128, 128, 128, 0.12));
}
.mail-chip:disabled {
  opacity: 0.5;
  cursor: default;
}
/* "原文 / 译文": the active one is tinted with the accent so the body's
   provenance is obvious at a glance. */
.mail-chip.is-active {
  color: var(--accent-color, #0066cc);
  background: color-mix(in srgb, var(--accent-color, #0066cc) 14%, transparent);
}
.mail-reader__translate-bar {
  display: flex;
  align-items: center;
  gap: var(--space-2, 4px);
  padding: var(--space-2, 4px) var(--space-3, 6px);
  border-bottom: 1px solid var(--border-color);
  flex-shrink: 0;
}
.mail-reader__translate-lang {
  font-size: var(--font-size-xs, 11px);
  color: var(--text-hint);
}
.mail-lang-item {
  padding: calc(5 * var(--dp)) calc(10 * var(--dp));
  font-size: var(--font-size-sm, 12px);
  color: var(--text-primary);
  cursor: pointer;
  white-space: nowrap;
}
.mail-lang-item:hover {
  background: var(--bg-hover, rgba(128, 128, 128, 0.12));
}
.mail-lang-item.is-current {
  color: var(--accent-color, #0066cc);
}
.mail-reader__meta {
  display: flex;
  flex-direction: column;
  gap: calc(1 * var(--dp));
  padding: var(--space-2, 4px) var(--space-3, 6px);
  border-bottom: 1px solid var(--border-color);
  flex-shrink: 0;
}
.mail-reader__from {
  display: flex;
  align-items: center;
  gap: var(--space-2, 4px);
  min-width: 0;
}
.mail-reader__avatar {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
  width: calc(22 * var(--dp));
  height: calc(22 * var(--dp));
  margin-right: calc(2 * var(--dp));
  border-radius: var(--radius-full);
  background: color-mix(in srgb, var(--mail-hue, var(--accent-color)) 18%, transparent);
  color: var(--mail-hue, var(--accent-color));
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  line-height: 1;
}
.mail-reader__name {
  font-size: var(--font-size-sm, 12px);
  color: var(--text-primary);
  font-weight: 600;
}
.mail-reader__addr {
  font-size: var(--font-size-xs, 11px);
  color: var(--text-hint);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.mail-reader__time {
  font-size: var(--font-size-xs, 11px);
  color: var(--text-hint);
}
.mail-reader__recipients {
  font-size: var(--font-size-xs, 11px);
  color: var(--text-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.mail-reader__meta-label {
  color: var(--text-hint);
}
.mail-reader__body {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}
.mail-reader__loading {
  display: flex;
  justify-content: center;
  padding: var(--space-6, 16px);
}
.mail-reader__images {
  display: flex;
  align-items: center;
  gap: var(--space-2, 4px);
  padding: var(--space-2, 4px) var(--space-3, 6px);
  font-size: var(--font-size-xs, 11px);
  color: var(--text-secondary);
  background: var(--bg-tertiary);
  flex-shrink: 0;
}
/* The quotable region (see quoteRegionAttrs). It is a plain wrapper so a drag
   over a FRAMED body selects this element instead of dead-ending inside a
   document the host cannot read: the frame takes no pointer events, so the
   selection starts on the wrapper and the host's own handler attributes it. */
.mail-reader__body-region {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}
.mail-reader__frame {
  flex: 1;
  width: 100%;
  min-height: 0;
  border: none;
  background: #fff;
  /* Pointer events stay ON: the body must remain selectable, copyable and
     clickable (links). A rich body's selection is read by the bridge above
     through `allow-same-origin`; the wrapper only covers the plain-text body
     and drags that start outside the frame. */
}
.mail-reader__text {
  flex: 1;
  margin: 0;
  padding: var(--space-3, 6px);
  overflow: auto;
  font-family: inherit;
  font-size: var(--font-size-sm, 12px);
  line-height: 1.65;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  color: var(--text-primary);
}
.mail-reader__attachments {
  display: flex;
  flex-direction: column;
  gap: var(--space-1, 2px);
  padding: var(--space-2, 4px) var(--space-3, 6px);
  border-top: 1px solid var(--border-color);
  max-height: calc(140 * var(--dp));
  overflow-y: auto;
  flex-shrink: 0;
}
.mail-reader__attachments-title {
  font-size: var(--font-size-xs, 11px);
  color: var(--text-hint);
}
.mail-attachment-row {
  display: flex;
  align-items: center;
  gap: var(--space-1, 2px);
  min-width: 0;
}
.mail-attachment {
  display: flex;
  flex: 1;
  min-width: 0;
  align-items: center;
  gap: var(--space-2, 4px);
  padding: calc(3 * var(--dp)) calc(6 * var(--dp));
  font-size: var(--font-size-sm, 12px);
  color: var(--text-primary);
  text-decoration: none;
  border-radius: var(--radius-sm, 4px);
}
.mail-attachment:hover {
  background: var(--bg-hover, rgba(128, 128, 128, 0.12));
}
.mail-attachment__icon {
  width: calc(12 * var(--dp));
  height: calc(12 * var(--dp));
  color: var(--text-hint);
  flex: none;
}
/* Type colours come from the theme's status tokens, so they follow all 36
   themes. Hues are spread on purpose: image / archive / sheet / doc must not
   all land in the same warm corner of the palette. */
.mail-attachment__icon.is-image { color: var(--color-purple); }
.mail-attachment__icon.is-pdf { color: var(--color-red); }
.mail-attachment__icon.is-archive { color: var(--color-orange); }
.mail-attachment__icon.is-sheet { color: var(--color-green); }
.mail-attachment__icon.is-doc { color: var(--color-info); }
.mail-attachment__name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.mail-attachment__size {
  flex: none;
  font-size: var(--font-size-xs, 11px);
  color: var(--text-hint);
}
/* "Add to chat" sits at the row's right edge, outside the download link (a
   button inside an <a> is invalid HTML and would also trigger the download). */
.mail-attachment__chat {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex: none;
  width: calc(24 * var(--dp));
  height: calc(24 * var(--dp));
  padding: 0;
  border: none;
  border-radius: var(--radius-sm, 4px);
  background: transparent;
  color: var(--text-hint);
  cursor: pointer;
  transition: color var(--duration-base), background var(--duration-base);
}
.mail-attachment__chat:hover {
  color: var(--accent-color, #0066cc);
  background: color-mix(in srgb, var(--accent-color, #0066cc) 12%, transparent);
}
.mail-attachment__chat:disabled {
  cursor: default;
  opacity: var(--opacity-muted, 0.6);
}
/* Size, radius, colour and hover come from the shared ActionBar row rules
   (size="bar"); this block keeps only what is specific to the mail reader. */
.mail-icon-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  border: none;
  /* Needed by the back/star buttons in the head row, which are NOT inside an
     ActionBar and so do not get the shared transparent background. */
  background: none;
  cursor: pointer;
  flex: none;
}
.mail-icon-btn:disabled {
  opacity: 0.5;
  cursor: default;
}


.mail-icon-btn :deep(svg) {
  width: calc(15 * var(--dp));
  height: calc(15 * var(--dp));
}
.mail-icon-btn :deep(svg.is-on) {
  color: var(--color-orange);
  fill: currentColor;
}
</style>
