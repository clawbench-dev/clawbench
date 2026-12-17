<template>
  <ModalDialog :open="open" :title="t('sessionShare.title')" :z-index="2500" @close="$emit('close')">
    <div class="session-share-dialog-body">
      <template v-if="loading">
        <PanelSkeleton class="session-share-dialog-skeleton" variant="text" :rows="4" :label="t('common.loading')" />
      </template>

      <template v-else-if="loadError">
        <div class="session-share-dialog-error">{{ loadError }}</div>
      </template>

      <template v-else-if="messages.length === 0">
        <div class="session-share-dialog-hint">{{ t('sessionShare.empty') }}</div>
      </template>

      <template v-else>
        <!-- Info notice: same visual language as the file share dialog -->
        <div class="share-notice share-notice-info">
          <Info :size="15" class="share-notice-icon" />
          <div class="share-notice-content">
            <span class="share-notice-text">{{ linkUrl ? t('sessionShare.active') : t('sessionShare.explain') }}</span>
            <div class="share-notice-divider" />
            <span class="share-notice-warning">{{ t('sessionShare.securityHint') }}</span>
          </div>
        </div>

        <ShareSecurityFields
          v-if="!linkUrl"
          v-model:password="password"
          v-model:ttl-days="ttlDays"
          mode="create"
          :default-ttl-days="defaultTtlDays"
        />
        <div v-else-if="hasPassword || expiresAt" class="share-dialog-security-status">
          <Lock v-if="hasPassword" :size="12" />
          <span v-if="hasPassword">{{ t('shareSecurity.statusPasswordSet') }}</span>
          <span v-if="expiresAt">{{ t('shareSecurity.statusExpires', { time: formatExpiry(expiresAt) }) }}</span>
        </div>

        <!-- Link bar (only once a link exists) -->
        <!-- Link bar (only once a link exists). The address list replaces the
             old single input so a colleague on another subnet can pick an
             address that reaches them. -->
        <div v-if="linkUrl" class="share-dialog-link-bar">
          <ShareAddressList :links="shareLinks">
            <template #trailing>
              <button
                class="share-dialog-link-btn"
                :title="t('sessionShare.regenerateTip')"
                :aria-label="t('sessionShare.regenerateTip')"
                :disabled="creating"
                @click="regenerateLink"
              >
                <LoadingIndicator v-if="creating" size="sm" inline class="share-dialog-spin" />
                <RefreshCw v-else :size="14" />
              </button>
            </template>
          </ShareAddressList>
        </div>

        <!-- Creation error: shown regardless of whether a link already exists,
             since a failed FIRST creation has no link bar to attach it to. -->
        <div v-if="errorMsg" class="share-dialog-error">{{ errorMsg }}</div>

        <!-- Selection toolbar. Hidden once a link exists: the selection is
             frozen into the link, so offering checkboxes / "deselect all"
             would promise an edit that does nothing. -->
        <div class="session-share-dialog-toolbar">
          <button v-if="!readOnly" class="fbtn session-share-dialog-toggle" @click="toggleAll">
            {{ allSelected ? t('sessionShare.deselectAll') : t('sessionShare.selectAll') }}
          </button>
          <span v-else class="session-share-dialog-locked">
            {{ t('sessionShare.selectionLocked') }}
          </span>
          <span class="session-share-dialog-count">
            <template v-if="readOnly">
              {{ t('sessionShare.includedCount', { count: includedCount }) }}
            </template>
            <template v-else>
              {{ t('sessionShare.selectedCount', { selected: selectedIds.size, total: selectableCount }) }}
            </template>
          </span>
        </div>

        <!-- Message list: every message is listed, in-flight ones disabled -->
        <div class="session-share-dialog-list" ref="listRef">
          <label
            v-for="m in messages"
            :key="m.id"
            class="session-share-dialog-row"
            :class="{
              'is-unselectable': !readOnly && !isSelectable(m),
              'is-checked': rowChecked(m),
              'is-readonly': readOnly,
            }"
          >
            <input
              v-if="!readOnly"
              type="checkbox"
              class="session-share-dialog-check"
              :checked="selectedIds.has(m.id)"
              :disabled="!isSelectable(m)"
              @change="toggleOne(m)"
            />
            <span
              class="session-share-dialog-role"
              :class="'role-' + m.role"
              :title="roleLabel(m.role)"
              :aria-label="roleLabel(m.role)"
            >
              <AgentIcon v-if="m.role === 'assistant' && speakerFor(m)" :backend="speakerFor(m).backend" :name="speakerFor(m).name" :avatar="speakerFor(m).avatar" size="md" />
              <Bot v-else-if="m.role === 'assistant'" :size="16" />
              <Megaphone v-else-if="m.role === 'system'" :size="16" />
              <User v-else :size="16" />
            </span>
            <span class="session-share-dialog-preview" :title="m.preview">{{ m.preview || '—' }}</span>
            <span v-if="!readOnly && !isSelectable(m)" class="session-share-dialog-flag">
              {{ t('sessionShare.generatingCannotShare') }}
            </span>
            <span v-else class="session-share-dialog-time">{{ relativeTime(m.createdAt) }}</span>
          </label>
        </div>

        <!-- Truncation hint: the dialog always lists everything, but the share
             link is what carries the full conversation. -->
        <div v-if="messages.length > previewLimit" class="session-share-dialog-more">
          {{ t('sessionShare.viewFullInLink') }}
        </div>
      </template>
    </div>

    <template #footer>
      <template v-if="loading || loadError || messages.length === 0">
        <span />
      </template>
      <template v-else-if="!linkUrl">
        <button class="fbtn fbtn-primary" :disabled="creating || selectedIds.size === 0" @click="createLink">
          <Link2 :size="14" />
          {{ creating ? t('common.loading') : t('sessionShare.generate') }}
        </button>
      </template>
      <template v-else>
        <a
          class="fbtn"
          :href="linkUrl"
          target="_blank"
          rel="noopener noreferrer"
          :title="t('sessionShare.openPage')"
          @click.prevent="openExternalUrl(linkUrl)"
        >
          <ExternalLink :size="14" />
          {{ t('sessionShare.openPage') }}
        </a>
        <button class="fbtn fbtn-danger" @click="revokeLink">
          <Trash2 :size="14" />
          {{ t('sessionShare.revoke') }}
        </button>
      </template>
    </template>
  </ModalDialog>
</template>

<script setup>
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Bot, ExternalLink, Info, Link2, Lock, Megaphone, RefreshCw, Trash2, User } from 'lucide-vue-next'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import ModalDialog from '@/components/common/ModalDialog.vue'
import AgentIcon from '@/components/common/AgentIcon.vue'
import { makeSpeakerResolver } from '@/utils/speakerIdentity'
import { useDialog } from '@/composables/useDialog'
import { useToast } from '@/composables/useToast.ts'
import { copyText } from '@/utils/clipboard.ts'
import { openExternalUrl } from '@/utils/externalLink'
import { formatRelativeTime } from '@/utils/format.ts'
import { appLog } from '@/utils/appLog'
import { useSessionShare } from '@/composables/useSessionShare'
import { emitShareChanged } from '@/composables/useShareEvents'
// Shared notice + link-bar chrome. Imported (not global) so only the two share
// dialogs load it; see the file header for why it cannot be scoped.
import '@/assets/share-dialog.css'
import ShareAddressList from '@/components/common/ShareAddressList.vue'
import ShareSecurityFields from '@/components/share/ShareSecurityFields.vue'
import { buildShareLinks } from '@/composables/useShareLinks'
import { serverConfig } from '@/composables/useSettingsConfig'

const TAG = 'SessionShareDialog'

/** How many trailing messages the preview hint mentions (Qwen-style). */
const previewLimit = 10

const props = defineProps({
  open: Boolean,
  sessionId: { type: String, default: '' },
})

defineEmits(['close'])

const { t } = useI18n()
const dialog = useDialog()
const toast = useToast()
const { markShared, markUnshared } = useSessionShare()

const loading = ref(false)
const creating = ref(false)
const loadError = ref('')
const errorMsg = ref('')
const linkUrl = ref('')
/** Every address this share can be opened on; linkUrl is the primary. */
const shareLinks = ref([])
const password = ref('')
const ttlDays = ref('')
const hasPassword = ref(false)
const expiresAt = ref('')
const messages = ref([])
const selectedIds = ref(new Set())
// Ids frozen into the existing share link, or null when unknown (no link, or a
// server that does not report them yet). Only a KNOWN frozen selection turns
// the list read-only — guessing one would misreport what the link carries.
const sharedIds = ref(null)

// Speaker identities shipped with the status response, so each row shows the
// real agent icon (group members included) instead of a generic Bot. The dialog
// is self-contained — it opens for arbitrary sessions — so the roster travels
// in the response rather than coming from a current-session composable.
const sessionAgent = ref(null)
const speakers = ref(null)
const resolveSpeaker = computed(() => makeSpeakerResolver(sessionAgent.value, speakers.value))

/** A message is shareable only once finalized (streaming excluded). */
function isSelectable(m) {
  return !m.streaming
}

/** Speaker identity for one message row (null → the template renders Bot). */
function speakerFor(m) {
  if (!m || m.role !== 'assistant') return null
  return resolveSpeaker.value(m.agentId || '') || null
}

/** Accessible role label for a row's icon chip (icon-only, so it lives here). */
function roleLabel(role) {
  if (role === 'assistant') return t('sessionShare.roleAssistant')
  if (role === 'system') return t('sessionShare.roleSystem')
  return t('sessionShare.roleUser')
}

const defaultTtlDays = computed(() => Number(serverConfig.value['share.link_ttl_days'] ?? 0) || 0)

function formatExpiry(iso) {
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? iso : d.toLocaleString()
}

const selectableCount = computed(() => messages.value.filter(isSelectable).length)
const allSelected = computed(() => {
  const selectable = messages.value.filter(isSelectable)
  return selectable.length > 0 && selectable.every((m) => selectedIds.value.has(m.id))
})

/** How many listed messages the existing link actually carries. */
const includedCount = computed(() => messages.value.filter((m) => sharedIds.value?.has(m.id)).length)

/**
 * Read-only once the frozen selection of the existing link is known: the
 * selection lives in the link, so checkboxes and "deselect all" would promise
 * an edit that cannot take effect.
 */
const readOnly = computed(() => !!linkUrl.value && sharedIds.value !== null)

/**
 * Whether a row reads as included. In read-only mode the frozen selection is
 * the truth; otherwise it is the pending one.
 */
function rowChecked(m) {
  return (readOnly.value ? sharedIds.value : selectedIds.value).has(m.id)
}

function relativeTime(iso) {
  return iso ? formatRelativeTime(iso) : ''
}

function toggleOne(m) {
  if (!isSelectable(m)) return
  const next = new Set(selectedIds.value)
  if (next.has(m.id)) next.delete(m.id)
  else next.add(m.id)
  selectedIds.value = next
}

function toggleAll() {
  if (allSelected.value) {
    selectedIds.value = new Set()
    return
  }
  selectedIds.value = new Set(messages.value.filter(isSelectable).map((m) => m.id))
}

/**
 * Resolve every address for a share path. `window.location.origin` only knows
 * the ONE address this browser used; on a multi-homed machine a colleague may
 * be on another subnet and unable to open it.
 */
async function setLinksForPath(path) {
  shareLinks.value = await buildShareLinks(path)
  linkUrl.value = shareLinks.value[0]?.url ?? ''
}

async function loadStatus() {
  if (!props.sessionId) return
  loading.value = true
  loadError.value = ''
  errorMsg.value = ''
  linkUrl.value = ''
  sharedIds.value = null
  password.value = ''
  ttlDays.value = ''
  hasPassword.value = false
  expiresAt.value = ''
  try {
    const resp = await fetch(`/api/share/session?session_id=${encodeURIComponent(props.sessionId)}`)
    if (!resp.ok) throw new Error(resp.statusText)
    const data = await resp.json()
    messages.value = Array.isArray(data.messages) ? data.messages : []
    sessionAgent.value = data.sessionAgent || null
    speakers.value = data.speakers || null
    // Default: everything selectable is checked. In-flight messages can never be
    // selected, so they are excluded from the default rather than silently
    // dropped at submit time.
    selectedIds.value = new Set(messages.value.filter(isSelectable).map((m) => m.id))
    // A server that predates this field sends nothing; keep the list editable
    // rather than claiming the link carries zero messages.
    sharedIds.value = Array.isArray(data.selectedIds) ? new Set(data.selectedIds) : null
    if (data.path) {
      hasPassword.value = data.hasPassword === true
      expiresAt.value = typeof data.expiresAt === 'string' ? data.expiresAt : ''
      await setLinksForPath(data.path)
    }
    // Reconcile this session's badge with the server, which is authoritative.
    if (data.path) markShared(props.sessionId)
    else markUnshared(props.sessionId)
  } catch (err) {
    appLog.w(TAG, 'failed to load share status', err)
    loadError.value = t('sessionShare.loadFailed')
  } finally {
    loading.value = false
  }
}

async function createLink() {
  errorMsg.value = ''
  const ttlRaw = ttlDays.value.trim()
  if (ttlRaw !== '' && (!Number.isInteger(Number(ttlRaw)) || Number(ttlRaw) < 0)) {
    errorMsg.value = t('shareSecurity.ttlInvalid')
    return
  }
  // Regenerating keeps the existing selection: the list is read-only while a
  // link exists, so sending the (unused) pending set would silently widen the
  // share to every message.
  const ids = sharedIds.value ? [...sharedIds.value] : [...selectedIds.value]
  const body = {
    sessionId: props.sessionId,
    messageIds: ids,
  }
  if (password.value) body.password = password.value
  if (ttlRaw !== '') body.ttlDays = Number(ttlRaw)
  creating.value = true
  try {
    const resp = await fetch('/api/share/session', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    })
    if (!resp.ok) {
      const err = await resp.json().catch(() => ({}))
      throw new Error(err.error || resp.statusText)
    }
    const data = await resp.json()
    hasPassword.value = data.hasPassword === true
    expiresAt.value = typeof data.expiresAt === 'string' ? data.expiresAt : ''
    await setLinksForPath(data.path)
    // Freeze what was just sent: the list switches to read-only and highlights
    // exactly the ids the new link carries.
    sharedIds.value = new Set(ids)
    markShared(props.sessionId)
    // The 分享 tab may be open on the other half of a wide screen. It cannot
    // see this dialog, and it has no way to poll for it — tell it.
    emitShareChanged('session')
    // Auto-copy the freshly created link — the common next step is pasting it
    // somewhere. Silent: the link is already visible in the field above, and
    // this path has no button to flash a check on.
    if (linkUrl.value) copyText(linkUrl.value)
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : String(err)
  } finally {
    creating.value = false
  }
}

async function regenerateLink() {
  // Rotating the token invalidates the old link — confirm before acting.
  const confirmed = await dialog.confirm(t('sessionShare.confirmRegenerate'), { dangerous: true })
  if (!confirmed) return
  await createLink()
}

async function revokeLink() {
  const confirmed = await dialog.confirm(t('sessionShare.confirmRevoke'), { dangerous: true })
  if (!confirmed) return
  errorMsg.value = ''
  try {
    const resp = await fetch(`/api/share/session?session_id=${encodeURIComponent(props.sessionId)}`, { method: 'DELETE' })
    if (!resp.ok) throw new Error(resp.statusText)
    linkUrl.value = ''
    password.value = ''
    ttlDays.value = ''
    hasPassword.value = false
    expiresAt.value = ''
    // Back to the editable list: start from "everything selectable is checked",
    // the same default the dialog opens with.
    sharedIds.value = null
    selectedIds.value = new Set(messages.value.filter(isSelectable).map((m) => m.id))
    markUnshared(props.sessionId)
    emitShareChanged('session')
    toast.show(t('sessionShare.revoked'), { icon: 'link', type: 'success', duration: 2000 })
  } catch (err) {
    errorMsg.value = err instanceof Error ? err.message : String(err)
  }
}

watch(() => props.open, (isOpen) => {
  if (isOpen) void loadStatus()
}, { immediate: true })
</script>

<style scoped>
.session-share-dialog-body {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  /* Same body padding as SessionTagDialog — .modal-body itself has none. */
  padding: var(--space-6) var(--space-7);
  min-height: calc(200 * var(--dp));
}

.share-dialog-security-status {
  display: flex;
  align-items: center;
  gap: var(--space-2, 4px);
  flex-wrap: wrap;
  font-size: var(--font-size-xs, 12px);
  color: var(--text-secondary);
}

.session-share-dialog-hint,
.session-share-dialog-error {
  padding: calc(24 * var(--dp)) 0;
  text-align: center;
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}

/* First load: preview the summary blocks instead of a one-line "loading". */
.session-share-dialog-skeleton {
  padding: var(--space-2) 0;
}

.session-share-dialog-error {
  color: var(--color-red);
}

.session-share-dialog-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
}

.session-share-dialog-count {
  font-size: var(--font-size-xs, 12px);
  color: var(--text-muted, #656d76);
}

/* Sits on the shared .fbtn pill; only the size is dial-specific, since the
   toolbar is a compact inline row rather than a dialog footer. */
.session-share-dialog-toggle {
  height: calc(26 * var(--dp));
  padding: 0 var(--space-5);
  font-size: var(--font-size-xs, 12px);
}

/* Read-only notice in place of the select-all button: the selection is baked
   into the link, so the toolbar states that fact instead of offering an edit
   that cannot take effect. Matches the toggle's line box so the toolbar does
   not change height between the two states. */
.session-share-dialog-locked {
  display: inline-flex;
  align-items: center;
  height: calc(26 * var(--dp));
  font-size: var(--font-size-xs, 12px);
  color: var(--text-muted, #656d76);
}

/* ── Message list ──
   The scroll region, so the dialog height stays bounded on a long conversation
   and the footer actions remain reachable. A bordered card on the dialog
   surface, matching how every other list in the app is framed. */
.session-share-dialog-list {
  max-height: calc(320 * var(--dp));
  overflow-y: auto;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  background: var(--bg-primary);
}

/* ── Row ──
   Dense by design: ~7px vertical padding keeps roughly nine rows visible in the
   320px window, the same density as before the restyle. */
.session-share-dialog-row {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  padding: calc(7 * var(--dp)) var(--space-5);
  cursor: pointer;
  /* Separator derived from the theme border rather than a second, undefined
     token: the previous `--border-color-subtle` was declared nowhere, so every
     theme silently fell through to its light-only #eaeef2 fallback. */
  border-bottom: 1px solid color-mix(in srgb, var(--border-color) 45%, transparent);
  transition: background var(--duration-fast);
}

.session-share-dialog-row:last-child {
  border-bottom: none;
}

/* Selected rows carry the accent wash the session list uses for its active
   row, dialled down to 7% because many rows are selected at once — the point
   is to show what is included, not to shout. */
.session-share-dialog-row.is-checked {
  background: color-mix(in srgb, var(--accent-color) 7%, transparent);
}

@media (hover: hover) {
  .session-share-dialog-row:not(.is-unselectable):hover {
    background: color-mix(in srgb, var(--text-primary) 5%, transparent);
  }
  /* A checked row keeps its accent identity while hovered (more specific than
     the plain hover rule above, so it wins). */
  .session-share-dialog-row.is-checked:not(.is-unselectable):hover {
    background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  }
  /* Read-only rows have no action attached, so they must not offer a hover
     affordance that implies one. */
  .session-share-dialog-row.is-readonly:hover {
    background: transparent;
  }
  .session-share-dialog-row.is-readonly.is-checked:hover {
    background: color-mix(in srgb, var(--accent-color) 7%, transparent);
  }
}

.session-share-dialog-row.is-unselectable {
  cursor: default;
}

/* Read-only (a link exists): no checkbox, nothing to click. */
.session-share-dialog-row.is-readonly {
  cursor: default;
}

/* An in-flight turn cannot be shared yet: mute its text rather than fading the
   whole row, so the reason flag stays legible. Mirrors the muted-placeholder
   treatment in UserMsgIndexDrawer. */
.session-share-dialog-row.is-unselectable .session-share-dialog-preview {
  color: var(--text-muted);
  font-style: italic;
}

/* ── Checkbox ──
   Native checkbox chrome is drawn by the OS and ignores the theme entirely, so
   it is replaced with the app's standard custom box (same construction as
   QuickCommandEditModal / the settings toggles). */
.session-share-dialog-check {
  flex-shrink: 0;
  -webkit-appearance: none;
  appearance: none;
  width: calc(15 * var(--dp));
  height: calc(15 * var(--dp));
  margin: 0;
  border: 1.5px solid color-mix(in srgb, var(--text-secondary) 55%, transparent);
  border-radius: var(--radius-xs);
  background: var(--bg-primary);
  cursor: pointer;
  position: relative;
  transition: background var(--duration-base), border-color var(--duration-base);
}

.session-share-dialog-check:checked {
  background: var(--accent-color);
  border-color: var(--accent-color);
}

.session-share-dialog-check:checked::after {
  content: '';
  position: absolute;
  left: calc(3.5 * var(--dp));
  top: 0.5px;
  width: calc(4 * var(--dp));
  height: calc(8 * var(--dp));
  border: solid #fff;
  border-width: 0 1.5px 1.5px 0;
  transform: rotate(45deg);
}

.session-share-dialog-check:disabled {
  cursor: default;
  opacity: var(--opacity-muted);
}

.session-share-dialog-check:focus-visible {
  outline: 2px solid var(--focus-ring);
  outline-offset: 1px;
}

/* ── Role tag ──
   Icon-only square, tinted from a theme colour, no hardcoded palette.
   Identical construction to the conversation-index drawer's .msg-role-tag so
   the two message lists read as one family. The role name lives in
   title/aria-label since no text is rendered. */
.session-share-dialog-role {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  width: calc(20 * var(--dp));
  height: calc(20 * var(--dp));
  border-radius: var(--radius-sm);
  border: 1px solid transparent;
}

.session-share-dialog-role.role-user {
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  border-color: color-mix(in srgb, var(--accent-color) 24%, transparent);
}

.session-share-dialog-role.role-assistant {
  color: var(--text-secondary);
  background: color-mix(in srgb, var(--text-secondary) 12%, transparent);
  border-color: color-mix(in srgb, var(--text-secondary) 24%, transparent);
}

/* System rows (group membership events) use the neutral muted tone and the
   shared Megaphone glyph, matching the in-app system pill and the index chip. */
.session-share-dialog-role.role-system {
  color: var(--text-muted);
  background: color-mix(in srgb, var(--text-muted) 12%, transparent);
  border-color: color-mix(in srgb, var(--text-muted) 24%, transparent);
}

.session-share-dialog-preview {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--font-size-sm);
  color: var(--text-primary);
}

/* An excluded row reads as secondary. This is what makes the selection legible
   at a glance, since every row starts checked. */
.session-share-dialog-row:not(.is-checked) .session-share-dialog-preview {
  color: var(--text-muted);
}

/* Tabular figures so the timestamps form a clean right edge down the list. */
.session-share-dialog-time,
.session-share-dialog-flag {
  flex-shrink: 0;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  font-variant-numeric: tabular-nums;
}

.session-share-dialog-flag {
  color: var(--color-yellow);
  font-variant-numeric: normal;
}

.session-share-dialog-more {
  text-align: center;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}
</style>
