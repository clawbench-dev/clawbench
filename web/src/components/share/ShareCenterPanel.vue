<template>
  <div class="share-center">
    <!-- Header: breadcrumb + filters + refresh. The filters are chips rather
         than a dropdown because there are only four states and they are the
         main way to find a link again ("which conversations did I share?"). -->
    <div class="share-header">
      <div class="share-breadcrumb">
        <Share2 :size="14" class="panel-header-icon" />
        <span>{{ t('nav.share') }}</span>
        <span v-if="items.length > 0" class="share-count">{{ t('shareCenter.count', { count: items.length }) }}</span>
      </div>
      <ActionBar class="share-header-actions" mode="menu" align="end" size="header" v-tip>
        <!-- Both buttons carry ONLY `header-btn`: size, radius, colour, hover
             and press all come from the shared ActionBar row rules, and the
             bar decides whether the labels fit. Restating any of it here is
             how the refresh button ended up with a browser-drawn border while
             the button next to it had none. -->
        <RefreshButton
          class="header-btn"
          :loading="loading"
          :disabled="loading"
          :title="t('shareCenter.refresh')"
          @click="reload"
        >
        </RefreshButton>
        <button
          class="header-btn is-danger"
          :disabled="items.length === 0 || loading || clearing"
          :title="t('shareCenter.clearAllTip')"
          data-action="clear-all"
          @click="clearAll"
        >
          <Trash2 :size="14" />
        </button>
      </ActionBar>
    </div>

    <div class="share-filters" role="tablist">
      <button
        v-for="f in filters"
        :key="f.value"
        type="button"
        class="share-filter"
        :class="{ 'is-on': filter === f.value }"
        role="tab"
        :aria-selected="filter === f.value"
        :data-filter="f.value"
        @click="filter = f.value"
      >
        {{ t(f.labelKey) }}
        <span v-if="counts[f.value]" class="share-filter-count">{{ counts[f.value] }}</span>
      </button>
    </div>

    <div class="share-body">
      <div v-if="loading && items.length === 0" class="share-skeleton">
        <PanelSkeleton variant="list" :rows="8" :meta="true" :label="t('common.loading')" />
      </div>

      <div v-else-if="errorText" class="share-hint share-hint--error">
        <AlertTriangle class="empty-state__icon" />
        <span>{{ errorText }}</span>
        <button class="share-retry" type="button" @click="reload">{{ t('common.retry') }}</button>
      </div>

      <EmptyState
        v-else-if="visible.length === 0"
        :icon="Share2"
        :title="items.length === 0 ? t('shareCenter.empty') : t('shareCenter.emptyFiltered')"
        :desc="items.length === 0 ? t('shareCenter.emptyDesc') : t('shareCenter.emptyFilteredDesc')"
      />

      <div v-else class="share-list">
        <div
          v-for="item in visible"
          :key="item.key"
          class="share-row"
          :class="{ 'is-open': openKey === item.key, 'is-gone': item.sourceGone }"
          :data-share-key="item.key"
        >
          <button type="button" class="share-row-main" @click="toggle(item)">
            <span class="share-kind-icon" :class="`kind-${item.kind}`">
              <Folder v-if="item.kind === 'dir'" :size="15" />
              <FileText v-else-if="item.kind === 'file'" :size="15" />
              <MessageSquareShare v-else-if="item.kind === 'session'" :size="15" />
              <component :is="MEETING_ICON" v-else :size="15" />
            </span>
            <span class="share-row-text">
              <span class="share-row-name-line">
                <span class="share-row-name" :title="item.name">{{ item.name }}</span>
                <span v-if="item.sourceGone" class="share-badge share-badge--warn">
                  {{ t(item.goneLabelKey) }}
                </span>
                <span v-if="item.running" class="share-badge share-badge--live">
                  {{ t('shareCenter.meetingRunning') }}
                </span>
                <span v-if="isExpired(item)" class="share-badge share-badge--danger" data-badge="expired">
                  {{ t('shareCenter.expired') }}
                </span>
                <span v-if="item.hasPassword" class="share-badge share-badge--muted" data-badge="password">
                  <Lock :size="10" />
                  {{ t('shareCenter.hasPassword') }}
                </span>
                <!-- A finished meeting whose record is not published has a link
                     that only works while the meeting runs. Saying so on the row
                     is the difference between "shared" and "shared until I hang
                     up". -->
                <span
                  v-else-if="item.kind === 'meeting' && item.shareEnabled === false"
                  class="share-badge share-badge--muted"
                  :title="t('shareCenter.meetingPrivateHint')"
                >
                  {{ t('shareCenter.meetingPrivate') }}
                </span>
              </span>
              <!-- 第二层：类型 · 路径/消息数 · 分享于 -->
              <span class="share-row-meta">
                <span class="share-row-kind">{{ t(kindLabelKey(item)) }}</span>
                <template v-if="item.detail">
                  <span class="share-row-sep">·</span>
                  <span class="share-row-detail" :title="item.detail">{{ item.detail }}</span>
                </template>
                <template v-if="item.createdAt">
                  <span class="share-row-sep">·</span>
                  <span>{{ t('shareCenter.sharedAt', { time: relative(item.createdAt) }) }}</span>
                </template>
              </span>
              <!-- 第三层：有效期 / 访问次数 / 最近访问。窄屏自动折行，不再挤成一条。 -->
              <span class="share-row-facts" data-role="share-facts">
                <span class="share-fact" :class="expiryClass(item)">
                  <span class="share-fact__label">{{ t('shareCenter.factExpiry') }}</span>
                  <span class="share-fact__value">{{ expiryText(item) }}</span>
                </span>
                <span class="share-fact">
                  <span class="share-fact__label">{{ t('shareCenter.factViews') }}</span>
                  <span class="share-fact__value">{{ t('shareCenter.viewCount', { count: item.viewCount }) }}</span>
                </span>
                <span v-if="item.lastViewedAt" class="share-fact">
                  <span class="share-fact__label">{{ t('shareCenter.factLastViewed') }}</span>
                  <span class="share-fact__value">{{ formatDateTime(item.lastViewedAt) }}</span>
                </span>
              </span>
            </span>
            <ChevronDown :size="15" class="share-row-chevron" />
          </button>

          <!-- Expanded: the addresses and the actions. Only one row is open at
               a time — the address list is tall, and two open rows would push
               the actions of the first out of view. -->
          <div v-if="openKey === item.key" class="share-row-panel">
            <ShareAddressList :links="links" />

            <p v-if="item.kind === 'meeting'" class="share-panel-hint">
              <Info :size="12" />
              {{ item.shareEnabled ? t('shareCenter.meetingSharedHint') : t('shareCenter.meetingPrivateHint') }}
            </p>

            <div class="share-row-views" data-role="share-views">
              <div class="share-row-views-head">
                <span class="share-row-section-title">{{ t('shareCenter.viewsTitle') }}</span>
                <button
                  class="icon-btn"
                  type="button"
                  data-action="refresh-views"
                  :disabled="viewsLoading"
                  :title="t('shareCenter.refreshViews')"
                  :aria-label="t('shareCenter.refreshViews')"
                  @click="loadViews(item)"
                >
                  <RefreshCw :size="13" />
                </button>
              </div>
              <div v-if="viewsError" class="share-row-views-error">{{ viewsError }}</div>
              <div v-else-if="views.length === 0" class="share-row-views-empty">
                {{ t('shareCenter.noViews') }}
              </div>
              <ul v-else class="share-row-views-list">
                <li v-for="(v, i) in views" :key="i" class="share-row-view-item">
                  <span class="share-row-view-time">{{ formatDateTime(v.viewedAt) }}</span>
                  <span class="share-row-view-ip">{{ v.ip || '—' }}</span>
                  <span class="share-row-view-ua" :title="v.userAgent">{{ v.userAgent || '—' }}</span>
                </li>
              </ul>
            </div>

            <!-- No standalone "copy" button: the address field above already
                 carries one, and a second one two lines below it was the same
                 action twice. The share button degrades to copying on hosts
                 without a sheet, which is where the remaining copy lives.
                 普通行而不是 ActionBar：ActionBar 的 bar 模式把每个按钮钉成
                 24px 方块（.ab--bar 规则），带文字的按钮会被压扁重叠。 -->
            <div class="share-actions" role="toolbar">
              <!-- Open the THING, not the link: the file/folder in the viewer,
                   the conversation in chat, the meeting record in its panel.
                   Hidden for a row whose source is gone — the link still works
                   (which is why the row is listed and revocable), but there is
                   nothing left to land on. -->
              <button
                v-if="canOpenSource(item)"
                class="icon-btn"
                type="button"
                data-action="open-source"
                :title="t(sourceLabelKey(item))"
                :aria-label="t(sourceLabelKey(item))"
                @click="openSource(item)"
              >
                <Folder v-if="item.kind === 'dir'" :size="14" />
                <FileText v-else-if="item.kind === 'file'" :size="14" />
                <MessageSquareShare v-else-if="item.kind === 'session'" :size="14" />
                <component :is="MEETING_ICON" v-else :size="14" />
              </button>
              <button
                class="fbtn"
                type="button"
                data-action="open-page"
                :title="t('shareCenter.openPage')"
                :aria-label="t('shareCenter.openPage')"
                @click="openLink"
              >
                <ExternalLink :size="14" />
                {{ t('shareCenter.openPageShort') }}
              </button>
              <button
                class="fbtn"
                type="button"
                data-action="share-settings"
                :title="t('shareCenter.securityTitle')"
                :aria-label="t('shareCenter.securityTitle')"
                @click="openSecurity(item)"
              >
                <Lock :size="14" />
                {{ t('shareCenter.securityTitle') }}
              </button>
              <!-- The page link and the file itself are two different URLs, and
                   "I want to download it directly" is a different intent from
                   "open the preview". File shares only: a folder has no single
                   file and a conversation/meeting has nothing to download.

                   Also hidden when 设置 → 分享中心 → 允许下载 is off: the direct
                   endpoint answers 403 in that state, so copying the address
                   would hand out a link that cannot work. The share PAGE stays
                   openable — the switch governs the bytes, not the preview. -->
              <button
                v-if="item.kind === 'file' && !item.sourceGone && allowDownload && !item.hasPassword"
                class="icon-btn"
                type="button"
                data-action="copy-direct"
                :title="t('shareCenter.copyDirectLink')"
                :aria-label="t('shareCenter.copyDirectLink')"
                @click="copyDirectLink(item)"
              >
                <Download :size="14" />
              </button>
              <!-- 只有真有系统分享面板的宿主（安卓/鸿蒙/手机浏览器）才给这个按钮。
                   桌面和普通浏览器没有面板，点它等于复制链接 —— 地址栏右边已经有一个
                   复制按钮，再来一个就是同一个动作两遍。 -->
              <button
                v-if="canShare"
                class="icon-btn"
                type="button"
                :title="t('shareCenter.shareTo')"
                :aria-label="t('shareCenter.shareTo')"
                data-action="share-to"
                @click="shareTo(item)"
              >
                <Share2 :size="14" />
              </button>
              <button
                class="fbtn"
                type="button"
                data-action="mail"
                :title="t('shareCenter.mail')"
                :aria-label="t('shareCenter.mail')"
                @click="sendByMail(item)"
              >
                <Mail :size="14" />
                {{ t('shareCenter.mail') }}
              </button>
              <!-- Meetings have no "revoke": the link IS the record. Unpublishing
                   is the closest thing, and it only affects the post-meeting
                   link — a running room stays joinable. -->
              <button
                class="fbtn fbtn-danger"
                type="button"
                data-action="revoke"
                :title="t('shareCenter.revoke')"
                :aria-label="t('shareCenter.revoke')"
                @click="revokeOne(item)"
              >
                <Trash2 :size="14" />
                {{ t('shareCenter.revoke') }}
              </button>
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- 访问设置弹框：密码与过期天数不再常驻展开面板，点「访问设置」才弹出来。
         打开时把当前状态放在顶部一行，改完保存即可。 -->
    <ModalDialog
      :open="securityOpen"
      :title="t('shareCenter.securityTitle')"
      :z-index="2500"
      @close="closeSecurity"
    >
      <div class="share-security-dialog">
        <div class="share-security-dialog__sub">{{ securityItem?.name || '' }}</div>
        <div class="share-security-dialog__state" data-role="security-state">
          <span>
            <span class="share-state-dot" :class="{ 'is-off': !securityItem?.hasPassword }">●</span>
            {{ securityItem?.hasPassword ? t('shareSecurity.statusPasswordSet') : t('shareSecurity.passwordUnset') }}
          </span>
          <span>
            <span class="share-state-dot" :class="{ 'is-off': !securityItem?.expiresAt }">●</span>
            {{ securityItem?.expiresAt ? t('shareSecurity.statusExpires', { time: formatDateTime(securityItem.expiresAt) }) : t('shareSecurity.statusNever') }}
          </span>
        </div>
        <ShareSecurityFields
          v-model:password="editPassword"
          v-model:ttl-days="editTtlDays"
          v-model:clear-password="editClearPassword"
          mode="edit"
          :has-password="securityItem?.hasPassword"
        />
      </div>
      <template #footer>
        <button class="fbtn" type="button" data-action="cancel-settings" @click="closeSecurity">
          {{ t('common.cancel') }}
        </button>
        <button
          class="fbtn fbtn-primary"
          type="button"
          data-action="save-settings"
          :disabled="savingSettings"
          @click="saveSettings"
        >
          {{ savingSettings ? t('common.loading') : t('common.confirm') }}
        </button>
      </template>
    </ModalDialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  AlertTriangle,
  ChevronDown,
  Download,
  ExternalLink,
  FileText,
  Folder,
  Info,
  Lock,
  Mail,
  MessageSquareShare,
  RefreshCw,
  Share2,
  Trash2,
} from 'lucide-vue-next'
import ActionBar from '@/components/common/ActionBar.vue'
import ModalDialog from '@/components/common/ModalDialog.vue'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import RefreshButton from '@/components/common/RefreshButton.vue'
import ShareAddressList from '@/components/common/ShareAddressList.vue'
import ShareSecurityFields from '@/components/share/ShareSecurityFields.vue'
// 动作条用的是共享的 .fbtn 药丸按钮：样式表要自己导入，不能指望祖先组件恰好导入过。
import '@/assets/modal-footer-btn.css'
import { useDialog } from '@/composables/useDialog'
import { useToast } from '@/composables/useToast'
import { useShareCenter, type ShareItem } from '@/composables/useShareCenter'
import { useFeatureFlags } from '@/composables/useFeatureFlags'
import { onShareChanged } from '@/composables/useShareEvents'
import { openFilePath } from '@/composables/useFilePathAnnotation'
import type { ShareLink } from '@/composables/useShareLinks'
import { directDownloadUrl } from '@/composables/useShareLinks'
import { openExternalUrl } from '@/utils/externalLink'
import { copyText } from '@/utils/clipboard'
import { formatRelativeTime } from '@/utils/format'
import { appLog } from '@/utils/appLog'
import { MEETING_ICON } from '@/utils/meetingIcon'
import { serverConfig } from '@/composables/useSettingsConfig'
import { useMailCompose } from '@/composables/useMailCompose'
import { builtInMailAvailable, openSystemMail, shareCapability, shareLink } from '@/utils/shareActions'

const TAG = 'ShareCenterPanel'

const props = defineProps<{ active?: boolean }>()

const { t } = useI18n()
const dialog = useDialog()
const toast = useToast()
const mail = useMailCompose()
const center = useShareCenter()

// 设置 → 分享中心 → 允许下载. Off means the direct endpoint refuses (403), so
// the "copy direct link" action is hidden; the share page itself still opens.
const { shareAllowDownload: allowDownload } = useFeatureFlags()

const { items, loading, errors } = center

type FilterValue = 'all' | 'file' | 'session' | 'meeting'
const filter = ref<FilterValue>('all')

const filters: Array<{ value: FilterValue; labelKey: string }> = [
  { value: 'all', labelKey: 'shareCenter.filterAll' },
  { value: 'file', labelKey: 'shareCenter.filterFile' },
  { value: 'session', labelKey: 'shareCenter.filterSession' },
  { value: 'meeting', labelKey: 'shareCenter.filterMeeting' },
]

/** Files and folders share one filter: both are "a path on disk". */
function matchesFilter(item: ShareItem, f: FilterValue): boolean {
  if (f === 'all') return true
  if (f === 'file') return item.kind === 'file' || item.kind === 'dir'
  return item.kind === f
}

const visible = computed(() => items.value.filter((i) => matchesFilter(i, filter.value)))

const counts = computed<Record<FilterValue, number>>(() => {
  const out: Record<FilterValue, number> = { all: items.value.length, file: 0, session: 0, meeting: 0 }
  for (const i of items.value) {
    if (i.kind === 'file' || i.kind === 'dir') out.file += 1
    else if (i.kind === 'session') out.session += 1
    else out.meeting += 1
  }
  return out
})

/**
 * Which lists failed. Shown only when NOTHING loaded: a partial failure with
 * rows on screen is already visible as missing rows, and an error banner on top
 * of a working list reads as "the whole panel is broken".
 */
const errorText = computed(() => {
  if (items.value.length > 0) return ''
  const kinds: string[] = []
  if (errors.value.files) kinds.push(t('shareCenter.filterFile'))
  if (errors.value.sessions) kinds.push(t('shareCenter.filterSession'))
  if (errors.value.meetings) kinds.push(t('shareCenter.filterMeeting'))
  if (kinds.length === 0) return ''
  if (kinds.length === 3) return t('shareCenter.loadFailed')
  return t('shareCenter.partialFailed', { kinds: kinds.join(' / ') })
})

// Unsubscribe handle for the "a share changed elsewhere" notification.
let offShareChanged: (() => void) | null = null

const openKey = ref('')
const links = ref<ShareLink[]>([])
let linksGen = 0

// 访问设置弹框：密码/过期天数不再常驻展开面板，点「访问设置」才打开。
const securityOpen = ref(false)
const securityItem = ref<ShareItem | null>(null)
const editPassword = ref('')
const editTtlDays = ref('')
const editClearPassword = ref(false)
const savingSettings = ref(false)
const views = ref<Array<{ viewedAt: string; ip: string; userAgent: string }>>([])
const viewsLoading = ref(false)
const viewsError = ref('')
let viewsGen = 0

function formatDateTime(iso: string): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

function apiKind(item: ShareItem): string {
  return item.kind === 'dir' ? 'file' : item.kind
}

/** 链接是否已过期（会议未发布时 expiresAt 为空，不算过期）。 */
function isExpired(item: ShareItem): boolean {
  if (!item.expiresAt) return false
  const at = Date.parse(item.expiresAt)
  return !Number.isNaN(at) && at <= Date.now()
}

/** 有效期的展示文案：永久 / 已过期 / 到期时间（剩 N 天）。 */
function expiryText(item: ShareItem): string {
  if (!item.expiresAt) return t('shareCenter.neverExpires')
  const at = Date.parse(item.expiresAt)
  if (Number.isNaN(at)) return formatDateTime(item.expiresAt)
  if (at <= Date.now()) {
    return t('shareCenter.expiredAt', { time: formatDateTime(item.expiresAt) })
  }
  const days = Math.max(1, Math.ceil((at - Date.now()) / 86400000))
  return t('shareCenter.expiresIn', { time: formatDateTime(item.expiresAt), days })
}

function expiryClass(item: ShareItem): Record<string, boolean> {
  if (!item.expiresAt) return {}
  return isExpired(item) ? { 'share-fact--danger': true } : {}
}

/** 打开某一行的访问设置弹框（先清掉上一次的输入）。 */
function openSecurity(item: ShareItem): void {
  securityItem.value = item
  editPassword.value = ''
  editTtlDays.value = ''
  editClearPassword.value = false
  securityOpen.value = true
}

function closeSecurity(): void {
  if (savingSettings.value) return
  securityOpen.value = false
  securityItem.value = null
  editPassword.value = ''
  editTtlDays.value = ''
  editClearPassword.value = false
}

function resetRowEditor(): void {
  editPassword.value = ''
  editTtlDays.value = ''
  editClearPassword.value = false
  views.value = []
  viewsError.value = ''
  viewsLoading.value = false
  viewsGen++
}

const canShare = computed(() => shareCapability() === 'sheet')

function kindLabelKey(item: ShareItem): string {
  switch (item.kind) {
    case 'dir': return 'shareCenter.kindDir'
    case 'file': return 'shareCenter.kindFile'
    case 'session': return 'shareCenter.kindSession'
    default: return 'shareCenter.kindMeeting'
  }
}

/** Button label for opening the source — "open file" / "open folder" / …. */
function sourceLabelKey(item: ShareItem): string {
  switch (item.kind) {
    case 'dir': return 'shareCenter.openDir'
    case 'file': return 'shareCenter.openFile'
    case 'session': return 'shareCenter.openSession'
    default: return 'shareCenter.openMeeting'
  }
}

/**
 * Whether the row still has something to open.
 *
 * `sourceGone` covers both a deleted file and an archived conversation. An
 * archived session is deliberately NOT addressable by id (its share is a frozen
 * snapshot), so "open" there would switch to chat and load nothing.
 */
function canOpenSource(item: ShareItem): boolean {
  if (item.sourceGone) return false
  if (item.kind === 'file' || item.kind === 'dir') return !!item.detail
  if (item.kind === 'session') return !!item.sourceId
  return !!item.token
}

/**
 * Open what the link points at, in the screen that owns it.
 *
 * Files and folders go through `openFilePath` — the same primitive a chat path
 * annotation uses, so a folder opens in the file manager and a file in the
 * viewer, and `share` is recorded as the jump origin so Back returns here.
 * Conversations and meetings have their own deep-link events, already handled
 * by App.vue (tab switch) and by the panel that owns the view.
 */
function openSource(item: ShareItem): void {
  if (!canOpenSource(item)) return
  switch (item.kind) {
    case 'file':
    case 'dir':
      void openFilePath(item.detail, undefined, undefined, 'share')
      return
    case 'session':
      // No `projectPath`: this list is already scoped to the project cookie, so
      // the target is always in the project that is open.
      window.dispatchEvent(new CustomEvent('clawbench-open-session', {
        detail: { sessionId: item.sourceId },
      }))
      return
    case 'meeting':
      // The record token IS the meeting's identity and its share token. The
      // meeting panel owns the list/detail/stage state and sets its own view.
      window.dispatchEvent(new CustomEvent('clawbench-open-meeting', {
        detail: { token: item.token },
      }))
      return
  }
}

function relative(iso: string): string {
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? '' : formatRelativeTime(iso)
}

async function reload(): Promise<void> {
  await center.load()
  // The open row's address list belongs to the previous data set; rebuild it so
  // a revoked row cannot keep showing a live link.
  const stillThere = items.value.find((i) => i.key === openKey.value)
  if (!stillThere) {
    openKey.value = ''
    links.value = []
    resetRowEditor()
    return
  }
  await loadLinks(stillThere)
  void loadViews(stillThere)
}

async function loadLinks(item: ShareItem): Promise<void> {
  const gen = ++linksGen
  try {
    const all = await center.linksFor(item)
    if (gen !== linksGen) return
    links.value = all
  } catch (e) {
    appLog.w(TAG, 'build share links failed', e)
    if (gen !== linksGen) return
    links.value = []
  }
}

function toggle(item: ShareItem): void {
  resetRowEditor()
  if (openKey.value === item.key) {
    openKey.value = ''
    links.value = []
    return
  }
  openKey.value = item.key
  links.value = []
  void loadLinks(item)
  void loadViews(item)
}

async function loadViews(item: ShareItem): Promise<void> {
  const gen = ++viewsGen
  viewsLoading.value = true
  viewsError.value = ''
  try {
    const url = `/api/share/views?kind=${encodeURIComponent(apiKind(item))}&token=${encodeURIComponent(item.token)}`
    const resp = await fetch(url, { credentials: 'same-origin' })
    if (!resp.ok) throw new Error(resp.statusText)
    const data = await resp.json()
    if (gen !== viewsGen) return
    views.value = Array.isArray(data.views) ? data.views : []
  } catch (e) {
    if (gen !== viewsGen) return
    appLog.w(TAG, 'load share views failed', e)
    views.value = []
    viewsError.value = t('shareCenter.viewsFailed')
  } finally {
    if (gen === viewsGen) viewsLoading.value = false
  }
}

async function saveSettings(): Promise<void> {
  const item = securityItem.value
  if (!item) return
  const ttlRaw = editTtlDays.value.trim()
  if (ttlRaw !== '' && (!Number.isInteger(Number(ttlRaw)) || Number(ttlRaw) < 0)) {
    toast.show(t('shareSecurity.ttlInvalid'), { icon: 'warning', type: 'error', duration: 2500 })
    return
  }
  const body: Record<string, unknown> = { kind: apiKind(item), token: item.token }
  if (editClearPassword.value) {
    body.password = ''
  } else if (editPassword.value) {
    body.password = editPassword.value
  }
  if (ttlRaw !== '') body.ttlDays = Number(ttlRaw)
  if (!('password' in body) && !('ttlDays' in body)) {
    toast.show(t('shareCenter.nothingToSave'), { icon: 'info', type: 'info', duration: 1800 })
    return
  }
  savingSettings.value = true
  try {
    const resp = await fetch('/api/share/settings', {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      credentials: 'same-origin',
      body: JSON.stringify(body),
    })
    if (!resp.ok) {
      const err = await resp.json().catch(() => ({}))
      throw new Error(err.error || resp.statusText)
    }
    // 先解锁再关弹框：closeSecurity 在保存中会拒绝关闭（防误触丢输入）。
    savingSettings.value = false
    closeSecurity()
    toast.show(t('shareCenter.settingsSaved'), { icon: 'link', type: 'success', duration: 2000 })
    await reload()
  } catch (e) {
    appLog.w(TAG, 'save share settings failed', e)
    toast.show(e instanceof Error ? e.message : String(e), { icon: 'warning', type: 'error', duration: 3000 })
  } finally {
    savingSettings.value = false
  }
}

function primaryUrl(): string {
  return links.value[0]?.url ?? ''
}

function openLink(): void {
  const url = primaryUrl()
  if (!url) return
  openExternalUrl(url)
}

async function shareTo(item: ShareItem): Promise<void> {
  const url = primaryUrl()
  if (!url) return
  const result = await shareLink(url, item.name)
  // On hosts without a share sheet the action degrades to copying — say which
  // one happened instead of claiming a sheet was shown.
  toast.show(t(result === 'shared' ? 'shareCenter.shareTo' : 'shareCenter.copied'), {
    icon: 'link',
    type: 'success',
    duration: 1800,
  })
}

/**
 * Copy the file's DIRECT download URL, not the share page.
 *
 * Built from the row's primary address, so it lands on the same host as the
 * page link the user can actually open. The server endpoint takes the token
 * alone; no cookie is needed.
 */
function copyDirectLink(item: ShareItem): void {
  const url = directDownloadUrl(primaryUrl(), item.token)
  if (!url) return
  copyText(url, () => {
    toast.show(t('shareCenter.directCopied'), { icon: 'link', type: 'success', duration: 1800 })
  })
}

/**
 * Send the link by email.
 *
 * The built-in client wins when it is available: it keeps the user inside the
 * app and the message actually goes out from their configured mailbox. When no
 * mailbox is configured (or the feature is switched off server-side) the system
 * mail app takes over — a `mailto:` URL, which every host can hand to the OS.
 */
async function sendByMail(item: ShareItem): Promise<void> {
  const url = primaryUrl()
  if (!url) return
  const subject = t('shareCenter.mailSubject', { name: item.name })
  const body = t('shareCenter.mailBody', { url })

  if (builtInMailAvailable(serverConfig.value as Record<string, unknown>)) {
    const opened = await mail.compose(subject, body)
    if (opened) return
  }
  openSystemMail(subject, body)
}

async function revokeOne(item: ShareItem): Promise<void> {
  const confirmed = await dialog.confirm(
    t(item.kind === 'meeting' ? 'shareCenter.confirmRevokeMeeting' : 'shareCenter.confirmRevoke', { name: item.name }),
    { dangerous: true },
  )
  if (!confirmed) return
  try {
    await center.revoke(item)
    toast.show(
      t(item.kind === 'meeting' ? 'shareCenter.revokedMeeting' : 'shareCenter.revoked'),
      { icon: 'link', type: 'success', duration: 2200 },
    )
    if (openKey.value === item.key) {
      openKey.value = ''
      links.value = []
    }
  } catch (e) {
    appLog.w(TAG, 'revoke failed', e)
    toast.show(e instanceof Error ? e.message : String(e), { icon: 'warning', type: 'error', duration: 3000 })
  }
}

const clearing = ref(false)

async function clearAll(): Promise<void> {
  const confirmed = await dialog.confirm(
    t('shareCenter.confirmClearAll', { count: items.value.length }),
    { dangerous: true },
  )
  if (!confirmed) return
  clearing.value = true
  try {
    await center.revokeAll()
    openKey.value = ''
    links.value = []
    toast.show(t('shareCenter.cleared'), { icon: 'link', type: 'success', duration: 2200 })
  } catch (e) {
    appLog.w(TAG, 'clear-all failed', e)
    toast.show(e instanceof Error ? e.message : String(e), { icon: 'warning', type: 'error', duration: 3000 })
  } finally {
    clearing.value = false
  }
}

onMounted(() => {
  void center.load()
  // Shares are created from three other screens (a file's toolbar, a
  // conversation's dialog, a meeting's result page). Re-activating the tab
  // covers "share it, then come look", but not having this tab open on the
  // other half of a wide screen while the share is made — there the list stayed
  // stale until the user switched away and back. The emit closes that gap.
  //
  // `reload()` rather than `load()`: it also rebuilds the open row's address
  // list, so a regenerated link is never shown as the old one.
  offShareChanged = onShareChanged(() => {
    if (props.active) void reload()
  })
})

onBeforeUnmount(() => {
  offShareChanged?.()
})

// Re-entering the tab refreshes: links are created from three other screens, so
// a list loaded once would go stale the moment the user shares something else.
watch(
  () => props.active,
  (active) => {
    if (active) void reload()
  },
)
</script>

<style scoped>
.share-center {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}

.share-header {
  display: flex;
  align-items: center;
  height: var(--header-height);
  padding: 0 var(--space-2) 0 var(--space-6);
  flex-shrink: 0;
  background: var(--bg-primary);
  border-bottom: 1px solid var(--border-color, #e5e5e5);
  gap: var(--space-3);
}

.share-breadcrumb {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
  white-space: nowrap;
}


.share-count {
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-normal);
  color: var(--text-muted);
  font-variant-numeric: tabular-nums;
}

/* Wider than its content so the ActionBar can decide whether the labels fit. */
.share-header-actions {
  flex: 1 1 auto;
}

/* Only what the shared ActionBar row rules do NOT set. Size, radius, colour,
   hover and press all come from `.ab--header button` in css/components.css
   (size="header"); restating them here is what made the refresh button and the
   clear button disagree about having a border. */
.header-btn {
  border: none;
  cursor: pointer;
  display: flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  gap: var(--space-2);
}

.header-btn:disabled {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
}

/* ── Filters ── */
.share-filters {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-3) var(--space-6);
  flex-shrink: 0;
  overflow-x: auto;
  scrollbar-width: none;
  border-bottom: 1px solid var(--border-color, #e5e5e5);
}

.share-filters::-webkit-scrollbar {
  display: none;
}

.share-filter {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  flex-shrink: 0;
  height: calc(26 * var(--dp));
  padding: 0 var(--space-4);
  border: 1px solid var(--border-color, #d0d7de);
  border-radius: var(--radius-full);
  background: transparent;
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
  cursor: pointer;
  transition: background var(--duration-fast), color var(--duration-fast), border-color var(--duration-fast);
}

.share-filter.is-on {
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  border-color: color-mix(in srgb, var(--accent-color) 45%, transparent);
  color: var(--accent-color);
}

.share-filter-count {
  font-variant-numeric: tabular-nums;
  opacity: 0.75;
}

/* ── Body ── */
.share-body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: var(--panel-body-pad, var(--space-5, 10px));
  /* Column flex so the shared empty state can take the body height. The list
     is a single auto-height child, so it still starts at the top. */
  display: flex;
  flex-direction: column;
}

.share-skeleton {
  padding: var(--space-2) 0;
}

.share-hint {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-5);
  padding: calc(32 * var(--dp)) var(--space-6);
  text-align: center;
  color: var(--text-muted);
  font-size: var(--font-size-md);
}

.share-hint--error {
  color: var(--color-red);
}

.share-retry {
  padding: var(--space-3) calc(14 * var(--dp));
  border-radius: var(--radius-sm);
  border: 1px solid var(--border-color, #dee2e6);
  background: var(--bg-tertiary, #f0f0f0);
  color: var(--text-secondary, #666);
  font-size: var(--font-size-md);
  cursor: pointer;
}

.share-list {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

/* ── Row ── */
.share-row {
  border: 1px solid var(--border-color, rgba(128, 128, 128, 0.2));
  border-radius: var(--radius-md);
  /* The card step above the page surface, like every other panel's cards
     (notifications, knowledge base, tasks). Painting it with the page colour
     made the cards disappear into the background. */
  background: var(--bg-secondary);
  overflow: hidden;
  transition: border-color var(--duration-fast);
}

.share-row.is-open {
  border-color: color-mix(in srgb, var(--accent-color) 45%, transparent);
}

.share-row-main {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  width: 100%;
  padding: var(--space-5) var(--space-5);
  border: none;
  background: transparent;
  text-align: left;
  cursor: pointer;
  color: inherit;
  font: inherit;
}

@media (hover: hover) {
  .share-row-main:hover {
    background: color-mix(in srgb, var(--text-primary) 4%, transparent);
  }
}

/* One colour per kind, so the four sources are told apart at a glance.
   All four come from the status palette, NOT from `--accent-color`: the accent
   is a different colour in each of the 36 themes, and on several of them it
   sits close to one of the status hues — the folder and the conversation would
   then read as the same colour in some themes and not others. The status
   palette is defined identically across every theme, so the mapping holds
   everywhere.
   File is green rather than grey on purpose: leaving one kind grey would make
   it read as "no type" instead of "the file kind". */
.share-kind-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  border-radius: var(--radius-sm);
  color: var(--kind-color);
  background: color-mix(in srgb, var(--kind-color) 12%, transparent);
}

.share-kind-icon.kind-dir { --kind-color: var(--color-info); }
.share-kind-icon.kind-file { --kind-color: var(--color-green); }
.share-kind-icon.kind-session { --kind-color: var(--color-purple); }
.share-kind-icon.kind-meeting { --kind-color: var(--color-orange); }

.share-row-text {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
  flex: 1;
}

.share-row-name-line {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-width: 0;
}

.share-row-name {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* A row whose source is gone is dimmed but still fully actionable: the link
   works, which is exactly why it must stay reachable to revoke. */
.share-row.is-gone .share-row-name {
  opacity: var(--opacity-muted);
}

.share-badge {
  flex-shrink: 0;
  font-size: var(--font-size-2xs);
  padding: 1px calc(5 * var(--dp));
  border-radius: var(--radius-xs);
}

/* Kept identical to SessionSearchDrawer's archived badge: same server state,
   same look, in both lists. */
.share-badge--warn {
  font-size: var(--font-size-2xs);
  padding: 1px calc(5 * var(--dp));
  border-radius: var(--radius-xs);
  background: rgba(230, 162, 60, 0.12);
  color: var(--color-orange);
}

.share-badge--live {
  background: color-mix(in srgb, var(--color-green) 14%, transparent);
  color: var(--color-green);
}

.share-badge--muted {
  background: color-mix(in srgb, var(--text-muted) 14%, transparent);
  color: var(--text-muted);
}

.share-badge--danger {
  background: color-mix(in srgb, var(--color-red) 14%, transparent);
  color: var(--color-red);
}

.share-row-meta {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

/* 第三层：有效期 / 访问次数 / 最近访问。
   桌面一行放得下，窄屏自动折行 —— 它们之前和「分享于…」挤在同一条里，
   手机上要么被截断要么挤成一团。 */
.share-row-facts {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2) var(--space-5);
  min-width: 0;
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.share-fact {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  white-space: nowrap;
}

.share-fact__label {
  color: var(--text-muted);
}

.share-fact__value {
  font-variant-numeric: tabular-nums;
}

.share-fact--danger .share-fact__value {
  color: var(--color-red);
}

.share-row-kind {
  flex-shrink: 0;
}

.share-row-sep {
  opacity: 0.6;
}

.share-row-detail {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-family: var(--font-mono);
}

.share-row-chevron {
  flex-shrink: 0;
  color: var(--text-muted);
  transition: transform var(--duration-fast);
}

.share-row.is-open .share-row-chevron {
  transform: rotate(180deg);
}

/* ── Expanded panel ── */
.share-row-panel {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  padding: 0 var(--space-5) var(--space-5);
  border-top: 1px solid color-mix(in srgb, var(--border-color) 60%, transparent);
  padding-top: var(--space-4);
}

.share-panel-hint {
  display: flex;
  align-items: flex-start;
  gap: var(--space-2);
  margin: 0;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  line-height: var(--line-height-normal);
}

.share-actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-3);
  width: 100%;
}

/* The shared .fbtn pill, sized for an inline action row rather than a footer.
   Height is NOT restated: it is the shared control height (24dp), and a local
   copy would silently keep the old size after the next density change. */
.share-actions .fbtn {
  font-size: var(--font-size-sm);
}

.share-badge--muted {
  display: inline-flex;
  align-items: center;
  gap: 2px;
}

/* 图标式小按钮：只有一个动作、不需要文字（复制、刷新、打开来源、直链、分享到其他应用）。
   与文字按钮区分：文字按钮是 .fbtn，两者高度一致，混排在同一行不会跳。 */
.icon-btn {
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(24 * var(--dp));
  height: calc(24 * var(--dp));
  padding: 0;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
}

.icon-btn:hover:not(:disabled) {
  border-color: var(--accent-color);
  color: var(--text-primary);
}

.icon-btn:disabled {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
}

.share-row-views {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-4) var(--space-5);
  border: 1px solid color-mix(in srgb, var(--border-color) 70%, transparent);
  border-radius: var(--radius-md);
  background: var(--bg-tertiary);
}

.share-row-section-title {
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  color: var(--text-secondary);
}

/* ── 访问设置弹框（密码与过期天数不再常驻展开面板） ── */
.share-security-dialog {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  padding: var(--space-6) var(--space-7);
}

.share-security-dialog__sub {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.share-security-dialog__state {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2) var(--space-6);
  padding: var(--space-4) var(--space-5);
  border-radius: var(--radius-sm);
  background: var(--bg-tertiary);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.share-state-dot {
  color: var(--color-green);
}

.share-state-dot.is-off {
  color: var(--text-hint);
}

.share-row-views-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-2);
}

.share-row-views-empty,
.share-row-views-error {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.share-row-views-error {
  color: var(--color-red);
}

.share-row-views-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  max-height: calc(180 * var(--dp));
  overflow-y: auto;
}

.share-row-view-item {
  display: grid;
  grid-template-columns: auto auto minmax(0, 1fr);
  gap: var(--space-3);
  align-items: baseline;
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.share-row-view-time {
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}

.share-row-view-ip {
  white-space: nowrap;
  font-family: var(--font-mono);
}

.share-row-view-ua {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--text-muted);
}
</style>
