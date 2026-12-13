<template>
  <div class="si-panel">
    <ActionBar class="list-header" mode="menu" size="header">
      <div class="si-breadcrumb">
        <Sparkles :size="14" class="panel-header-icon" />
        <span>{{ t('nav.selfImprove') }}</span>
      </div>
      <RefreshButton
        :size="16"
        class="header-btn"
        :loading="loading"
        :disabled="loading"
        :title="t('selfImprove.refresh')"
        @click="refreshAll"
      />
    </ActionBar>

    <div class="si-body">
      <!-- Disabled: the panel still has an entry, so it must say why it is empty
           and offer the one action that fixes it. -->
      <div v-if="!statusLoaded && loading" class="si-skeleton">
        <PanelSkeleton variant="list" :rows="6" :meta="true" :label="t('selfImprove.loading')" />
      </div>

      <template v-else>
        <div v-if="loadError" class="si-banner is-error">
          <AlertCircle :size="14" />
          <span class="si-banner__text">{{ loadError }}</span>
          <button class="fbtn si-banner__action" type="button" @click="refreshAll">
            {{ t('selfImprove.retry') }}
          </button>
        </div>

        <div v-if="!status.enabled" class="si-banner">
          <Sparkles :size="14" />
          <span class="si-banner__text">{{ t('selfImprove.disabledHint') }}</span>
          <button class="fbtn si-banner__action" type="button" data-open-settings @click="openSettings">
            {{ t('selfImprove.goSettings') }}
          </button>
        </div>

        <LastRunLine :run="status.lastRun" />

        <!-- Four status capsules. `.seg` is the shared segmented control, the
             same one the drawer toolbars use — no bespoke button row. -->
        <div class="si-tabs" role="tablist">
          <div class="seg si-seg">
            <button
              v-for="tab in tabs"
              :key="tab.id"
              type="button"
              class="seg-btn"
              :class="{ active: activeTab === tab.id }"
              role="tab"
              :aria-selected="activeTab === tab.id"
              :data-tab="tab.id"
              @click="activeTab = tab.id"
            >{{ tab.label }}</button>
          </div>
        </div>

        <!-- ── 待审 ── -->
        <section v-if="activeTab === 'pending'" class="si-section">
          <div v-if="pendingItems.length" class="si-bulkbar">
            <label class="si-check-all">
              <input
                type="checkbox"
                :checked="allBulkChecked"
                :indeterminate.prop="someBulkChecked"
                @change="toggleAll($event)"
              />
              <span>{{ t('selfImprove.pending.selectAll') }}</span>
            </label>
            <span class="si-bulkbar__count">{{ t('selfImprove.pending.selected', { n: checked.size }) }}</span>
            <button
              class="fbtn fbtn-primary si-bulkbar__action"
              type="button"
              :disabled="!status.enabled || checked.size === 0 || deciding.length > 0"
              data-action="accept-all"
              @click="acceptChecked"
            >
              <Check :size="14" />
              {{ t('selfImprove.pending.acceptAll') }}
            </button>
          </div>

          <PanelSkeleton v-if="loading && !pendingItems.length" variant="list" :rows="5" :meta="true" :label="t('selfImprove.loading')" />

          <EmptyState
            v-else-if="!pendingItems.length"
            :icon="CheckCircle2"
            :title="t('selfImprove.pending.empty')"
            :desc="t('selfImprove.pending.emptyHint')"
          />

          <ul v-else class="si-list">
            <li
              v-for="s in pendingItems"
              :key="s.id"
              class="si-card"
              :class="{ 'is-open': expanded.has(s.id) }"
              :data-suggestion-id="s.id"
            >
              <div class="si-card__head" @click="toggleExpand(s.id)">
                <input
                  v-if="s.status === 'pending'"
                  type="checkbox"
                  class="si-card__check"
                  :checked="checked.has(s.id)"
                  @click.stop
                  @change="toggleCheck(s.id)"
                />
                <span v-else class="si-card__check-placeholder"></span>
                <span class="si-card__title">
                  <span class="si-card__skill">{{ s.skill }}</span>
                  <span class="si-card__brief">{{ s.section }} · {{ s.problem }}</span>
                </span>
                <span v-if="s.confidence === 'guess'" class="si-badge is-warn" :title="t('selfImprove.guessHint')">
                  {{ t('selfImprove.guess') }}
                </span>
                <span class="si-badge si-badge--scope">
                  <component :is="s.scope === 'global' ? Globe : Folder" :size="11" />
                  {{ s.scope === 'global' ? t('selfImprove.scope.global') : t('selfImprove.scope.project') }}
                </span>
                <span class="si-card__date">{{ formatRelativeTime(s.createdAt) }}</span>
                <ChevronDown :size="14" class="si-card__chevron" />
              </div>

              <div v-if="expanded.has(s.id)" class="si-card__detail">
                <dl class="si-detail">
                  <dt>{{ t('selfImprove.field.section') }}</dt>
                  <dd>{{ s.section }}</dd>
                  <dt>{{ t('selfImprove.field.problem') }}</dt>
                  <dd>{{ s.problem }}</dd>
                  <dt>{{ t('selfImprove.field.desired') }}</dt>
                  <dd>{{ s.desired }}</dd>
                  <template v-if="s.evidence">
                    <dt>{{ t('selfImprove.field.evidence') }}</dt>
                    <dd class="si-detail__evidence">{{ s.evidence }}</dd>
                  </template>
                </dl>
                <p class="si-detail__note">{{ t('selfImprove.field.writeNote') }}</p>
                <div v-if="s.error" class="si-error-line">{{ s.error }}</div>

                <div v-if="s.status === 'pending'" class="si-card__actions">
                  <button
                    class="fbtn fbtn-primary"
                    type="button"
                    :disabled="!status.enabled || deciding.includes(s.id)"
                    data-action="accept"
                    @click="decide(s, 'accept')"
                  >
                    <Check :size="13" /> {{ t('selfImprove.accept') }}
                  </button>
                  <button
                    class="fbtn"
                    type="button"
                    :disabled="!status.enabled || deciding.includes(s.id)"
                    data-action="reject"
                    @click="decide(s, 'reject')"
                  >
                    <X :size="13" /> {{ t('selfImprove.reject') }}
                  </button>
                </div>
              </div>
            </li>
          </ul>
        </section>

        <!-- ── 已同意 ── -->
        <section v-else-if="activeTab === 'agreed'" class="si-section">
          <div class="si-applybar">
            <div class="si-applybar__text">
              <span class="si-applybar__count">{{ t('selfImprove.agreed.count', { n: agreedItems.length }) }}</span>
              <span class="si-applybar__hint">{{ t('selfImprove.agreed.hint') }}</span>
            </div>
            <button
              class="fbtn fbtn-primary si-applybar__btn"
              type="button"
              :disabled="!status.enabled || applying || agreedItems.length === 0"
              data-action="apply"
              @click="applyNow"
            >
              <component :is="applying ? LoaderCircle : UploadCloud" :size="14" :class="{ 'si-spin': applying }" />
              {{ applying ? t('selfImprove.agreed.applying') : t('selfImprove.agreed.apply') }}
            </button>
          </div>

          <div v-if="applyResult && applyResult.failed?.length" class="si-banner is-error">
            <AlertCircle :size="14" />
            <span class="si-banner__text">{{ t('selfImprove.agreed.partialFailed', { n: applyResult.failed.length }) }}</span>
          </div>

          <EmptyState
            v-if="!agreedItems.length && !(loading && !statusLoaded)"
            :icon="Inbox"
            :title="t('selfImprove.agreed.empty')"
            :desc="t('selfImprove.agreed.emptyHint')"
          />

          <ul v-else class="si-list">
            <li v-for="s in agreedItems" :key="s.id" class="si-card is-flat" :data-suggestion-id="s.id">
              <div class="si-card__head is-static">
                <span class="si-card__title">
                  <span class="si-card__skill">{{ s.skill }}</span>
                  <span class="si-card__brief">{{ s.section }} · {{ s.problem }}</span>
                </span>
                <span class="si-badge is-ok">
                  <Check :size="11" />
                  {{ s.status === 'writing' ? t('selfImprove.agreed.writing') : t('selfImprove.agreed.badge') }}
                </span>
                <button
                  class="fbtn si-card__inline-btn"
                  type="button"
                  :disabled="!status.enabled || s.status === 'writing' || deciding.includes(s.id)"
                  data-action="cancel"
                  @click="decide(s, 'cancel')"
                >
                  {{ t('selfImprove.agreed.cancel') }}
                </button>
              </div>
              <div v-if="s.error" class="si-error-line">{{ s.error }}</div>
              <div v-else-if="failedFor(s.id)" class="si-error-line">{{ failedFor(s.id) }}</div>
            </li>
          </ul>

          <!-- 应用结果逐条列出：只 toast 一句「N 条失败」，用户不知道是哪几条、
               为什么失败。失败条目仍留在「已同意」里（服务端已退回），这里把
               各自的错误贴出来，可稍后重试。 -->
          <div v-if="applyResult && applyResult.failed?.length" class="si-failed">
            <div class="si-failed__title">{{ t('selfImprove.agreed.failedTitle') }}</div>
            <ul class="si-failed__list">
              <li v-for="f in applyResult.failed" :key="f.id" :data-failed-id="f.id">
                <span class="si-failed__skill">{{ failedLabel(f.id) }}</span>
                <span class="si-failed__error">{{ f.error }}</span>
              </li>
            </ul>
          </div>
        </section>

        <!-- ── 已拒绝 ── -->
        <section v-else-if="activeTab === 'rejected'" class="si-section">
          <p class="si-note">{{ t('selfImprove.rejected.note') }}</p>

          <EmptyState
            v-if="!rejectedItems.length && !(loading && !statusLoaded)"
            :icon="Trash2"
            :title="t('selfImprove.rejected.empty')"
            :desc="t('selfImprove.rejected.emptyHint')"
          />

          <ul v-else class="si-list">
            <li v-for="s in rejectedItems" :key="s.id" class="si-card is-flat" :data-suggestion-id="s.id">
              <div class="si-card__head is-static">
                <span class="si-card__title">
                  <span class="si-card__skill">{{ s.skill }}</span>
                  <span class="si-card__brief">{{ s.section }} · {{ s.problem }}</span>
                </span>
                <span class="si-card__date">{{ formatRelativeTime(s.createdAt) }}</span>
              </div>
              <div v-if="s.rejectReason" class="si-reason">{{ t('selfImprove.rejected.reason', { reason: s.rejectReason }) }}</div>
              <div class="si-card__actions">
                <button
                  class="fbtn"
                  type="button"
                  :disabled="!status.enabled || deciding.includes(s.id)"
                  data-action="unreject"
                  @click="decide(s, 'unreject')"
                >
                  <Undo2 :size="13" /> {{ t('selfImprove.rejected.unreject') }}
                </button>
                <button
                  class="fbtn"
                  type="button"
                  :disabled="!status.enabled || deciding.includes(s.id)"
                  data-action="delete"
                  @click="deleteForever(s)"
                >
                  <Trash2 :size="13" /> {{ t('selfImprove.rejected.delete') }}
                </button>
              </div>
            </li>
          </ul>
        </section>

        <!-- ── 历史 ── -->
        <section v-else class="si-section">
          <EmptyState
            v-if="!historyGroups.length && !(loading && !statusLoaded)"
            :icon="History"
            :title="t('selfImprove.history.empty')"
            :desc="t('selfImprove.history.emptyHint')"
          />

          <div v-else class="si-history">
            <article
              v-for="g in historyGroups"
              :key="g.key"
              class="si-hgroup"
              :data-skill="g.name"
            >
              <header class="si-hgroup__head">
                <span class="si-hgroup__name">{{ g.name }}</span>
                <span class="si-badge si-badge--scope">
                  <component :is="g.scope === 'global' ? Globe : Folder" :size="11" />
                  {{ g.scope === 'global' ? t('selfImprove.scope.global') : t('selfImprove.scope.project') }}
                </span>
                <span class="si-hgroup__at">{{ t('selfImprove.history.latest', { at: formatRelativeTime(g.latestAt) }) }}</span>
                <button
                  v-if="previousVersionOf(g.versions)"
                  class="fbtn si-hgroup__revert"
                  type="button"
                  :disabled="!status.enabled || reverting === g.name"
                  data-action="revert-latest"
                  @click="revertLatest(g)"
                >
                  <RotateCcw :size="13" :class="{ 'si-spin': reverting === g.name }" />
                  {{ t('selfImprove.history.revertLatest') }}
                </button>
              </header>

              <ul class="si-timeline">
                <li
                  v-for="v in g.versions"
                  :key="v.id"
                  class="si-timeline__row"
                  :data-version-id="v.id"
                >
                  <div class="si-timeline__line" @click="toggleVersion(g, v)">
                    <span class="si-timeline__dot" :class="`is-${v.kind}`"></span>
                    <span class="si-timeline__at">{{ formatRelativeTime(v.at) }}</span>
                    <span class="si-timeline__summary">{{ v.summary || '—' }}</span>
                    <span class="si-badge" :class="v.kind === 'revert' ? 'is-warn' : 'is-ok'">
                      {{ t(versionBadgeKey(v.kind)) }}
                    </span>
                    <span v-if="v.current" class="si-badge is-current">{{ t('selfImprove.history.current') }}</span>
                    <ChevronDown :size="13" class="si-card__chevron" :class="{ 'is-open': openVersion === g.name + '/' + v.id }" />
                  </div>

                  <div v-if="openVersion === g.name + '/' + v.id" class="si-version">
                    <div v-if="versionLoading && versionKey === g.name + '/' + v.id" class="si-version__loading">
                      <LoaderCircle :size="14" class="si-spin" /> {{ t('selfImprove.loading') }}
                    </div>
                    <template v-else-if="versionDetail && versionKey === g.name + '/' + v.id">
                      <div class="si-version__head">
                        <span class="si-version__title">
                          {{ versionDetail.previousVersion
                            ? t('selfImprove.history.compareTitle', { current: formatDateTime(v.at), previous: formatDateTime(versionDetail.previousVersion.at) })
                            : t('selfImprove.history.earliestTitle', { at: formatDateTime(v.at) }) }}
                        </span>
                        <div v-if="versionDetail.diff.length" class="seg si-version__toggle">
                          <button
                            type="button"
                            class="seg-btn"
                            :class="{ active: versionView === 'diff' }"
                            data-view="diff"
                            @click="versionView = 'diff'"
                          >{{ t('selfImprove.history.viewDiff') }}</button>
                          <button
                            type="button"
                            class="seg-btn"
                            :class="{ active: versionView === 'full' }"
                            data-view="full"
                            @click="versionView = 'full'"
                          >{{ t('selfImprove.history.viewFull') }}</button>
                        </div>
                      </div>

                      <p v-if="versionDetail.diff.length && versionView === 'diff'" class="si-version__legend">
                        {{ t('selfImprove.history.diffLegend') }}
                      </p>
                      <p v-else-if="!versionDetail.diff.length" class="si-version__legend">
                        {{ t('selfImprove.history.earliestHint') }}
                      </p>

                      <pre v-if="versionDetail.diff.length && versionView === 'diff'" class="si-diff"><code><span
                        v-for="(line, i) in versionDetail.diff"
                        :key="i"
                        :class="diffLineClass(line.type)"
                      >{{ line.type === 'add' ? '+ ' : line.type === 'del' ? '- ' : '  ' }}{{ line.text }}
</span></code></pre>
                      <pre v-else class="si-diff is-plain"><code>{{ versionDetail.content }}</code></pre>

                      <div class="si-version__actions">
                        <button
                          class="fbtn"
                          type="button"
                          :disabled="!status.enabled || reverting === g.name || v.current"
                          :title="v.current ? t('selfImprove.history.currentHint') : ''"
                          data-action="revert-version"
                          @click="revertTo(g, v)"
                        >
                          <RotateCcw :size="13" /> {{ t('selfImprove.history.revertThis') }}
                        </button>
                      </div>
                    </template>
                    <div v-else-if="versionError" class="si-error-line">{{ versionError }}</div>
                  </div>
                </li>
              </ul>
            </article>
          </div>

          <p class="si-note si-note--foot">{{ t('selfImprove.history.retention') }}</p>
        </section>
      </template>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  Sparkles, Check, X, CheckCircle2, Inbox, Trash2, Undo2, History, ChevronDown,
  Folder, Globe, RotateCcw, LoaderCircle, UploadCloud, AlertCircle,
} from 'lucide-vue-next'
import ActionBar from '@/components/common/ActionBar.vue'
import RefreshButton from '@/components/common/RefreshButton.vue'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import LastRunLine from './LastRunLine.vue'
import { useToast } from '@/composables/useToast'
import { useDialog } from '@/composables/useDialog'
import { store } from '@/stores/app'
import { appLog } from '@/utils/appLog'
import { formatDateTime, formatRelativeTime } from '@/utils/format'
import {
  applyAgreed,
  decideSuggestion,
  fetchHistory,
  fetchSuggestions,
  fetchVersion,
  refreshStatus,
  revertSkill,
  setSelfImproveProjectRoot,
  useSelfImprove,
} from '@/plugins/selfimprove/store'
import type {
  ApplyResult,
  DecisionKind,
  SkillHistory,
  Suggestion,
  VersionDetail,
} from '@/plugins/selfimprove/types'
import {
  bulkAcceptIds,
  defaultChecked,
  diffLineClass,
  previousVersionOf,
  versionBadgeKey,
  type PanelTab,
  type RevertTarget,
} from '@/plugins/selfimprove/helpers'

const props = defineProps<{ active?: boolean }>()
const emit = defineEmits<{ 'open-settings': [] }>()

const { t } = useI18n()
const toast = useToast()
const dialog = useDialog()
const { status, statusLoaded } = useSelfImprove()
const TAG = 'SelfImprove'

const activeTab = ref<PanelTab>('pending')
const loading = ref(false)
const loadError = ref('')

// Three lists are kept side by side: the segmented tabs switch instantly and
// the badge/status counts come from the same response, so re-fetching on every
// tab click would make the panel flicker for no reason.
const pendingItems = ref<Suggestion[]>([])
const agreedItems = ref<Suggestion[]>([])
const rejectedItems = ref<Suggestion[]>([])
const historyList = ref<SkillHistory[]>([])

const checked = reactive(new Set<string>())
const expanded = reactive(new Set<string>())
const deciding = ref<string[]>([])
const applying = ref(false)
const applyResult = ref<ApplyResult | null>(null)
const reverting = ref('')

const openVersion = ref('')
const versionKey = ref('')
const versionDetail = ref<VersionDetail | null>(null)
const versionLoading = ref(false)
const versionError = ref('')
const versionView = ref<'diff' | 'full'>('diff')

const tabs = computed<{ id: PanelTab; label: string }[]>(() => [
  { id: 'pending', label: t('selfImprove.tab.pending', { n: status.value.pending }) },
  { id: 'agreed', label: t('selfImprove.tab.agreed', { n: status.value.agreed }) },
  { id: 'rejected', label: t('selfImprove.tab.rejected', { n: status.value.rejected }) },
  { id: 'history', label: t('selfImprove.tab.history') },
])

const pendingCount = computed(() => pendingItems.value.filter((s) => s.status === 'pending').length)
const allBulkChecked = computed(
  () => pendingCount.value > 0 && bulkAcceptIds(pendingItems.value, checked).length === pendingCount.value,
)
const someBulkChecked = computed(
  () => !allBulkChecked.value && bulkAcceptIds(pendingItems.value, checked).length > 0,
)

interface HistoryGroup extends SkillHistory {
  key: string
}
const historyGroups = computed<HistoryGroup[]>(() =>
  historyList.value.map((g) => ({ ...g, key: g.name })),
)

/**
 * Fetch one status + all four lists. `silent` keeps the skeleton out of a
 * background refresh (the panel polls status, but a list refresh should not
 * blank the pane the user is reading).
 */
async function loadAll(silent = false): Promise<void> {
  if (!silent) loading.value = true
  loadError.value = ''
  try {
    if (!statusLoaded.value) await refreshStatus()
    const [p, a, r, h] = await Promise.all([
      fetchSuggestions('pending'),
      fetchSuggestions('agreed'),
      fetchSuggestions('rejected'),
      fetchHistory(),
    ])
    pendingItems.value = p
    agreedItems.value = a
    rejectedItems.value = r
    historyList.value = h
    // New pending rows default to "fact ticked, guess not".
    checked.clear()
    for (const s of p) if (defaultChecked(s)) checked.add(s.id)
  } catch (e) {
    appLog.w(TAG, 'load failed', e)
    loadError.value = e instanceof Error ? e.message : String(e)
  } finally {
    loading.value = false
  }
}

function refreshAll(): void {
  void loadAll()
}

function openSettings(): void {
  emit('open-settings')
}

function toggleExpand(id: string): void {
  if (expanded.has(id)) expanded.delete(id)
  else expanded.add(id)
}

function toggleCheck(id: string): void {
  if (checked.has(id)) checked.delete(id)
  else checked.add(id)
}

function toggleAll(e: Event): void {
  const on = (e.target as HTMLInputElement).checked
  checked.clear()
  if (on) {
    for (const s of pendingItems.value) if (defaultChecked(s)) checked.add(s.id)
  }
}

async function decide(s: Suggestion, decision: DecisionKind): Promise<void> {
  deciding.value = [...deciding.value, s.id]
  try {
    await decideSuggestion(s.id, decision)
    await loadAll(true)
  } catch (e) {
    appLog.w(TAG, `decision ${decision} failed`, e)
    toast.show(t('selfImprove.operationFailed'), { type: 'error' })
  } finally {
    deciding.value = deciding.value.filter((x) => x !== s.id)
  }
}

async function acceptChecked(): Promise<void> {
  const ids = bulkAcceptIds(pendingItems.value, checked)
  if (!ids.length) return
  applying.value = true
  try {
    // Serial on purpose: each decision is an independent write and the server
    // applies them one at a time; firing them in parallel only races the
    // status refresh at the end.
    for (const id of ids) await decideSuggestion(id, 'accept')
    toast.show(t('selfImprove.pending.accepted', { n: ids.length }), { icon: 'success', type: 'success' })
    await loadAll(true)
  } catch (e) {
    appLog.w(TAG, 'bulk accept failed', e)
    toast.show(t('selfImprove.operationFailed'), { type: 'error' })
    await loadAll(true)
  } finally {
    applying.value = false
  }
}

async function deleteForever(s: Suggestion): Promise<void> {
  const ok = await dialog.confirm(t('selfImprove.rejected.deleteConfirm'), {
    title: t('selfImprove.rejected.delete'),
    confirmText: t('selfImprove.rejected.delete'),
    dangerous: true,
  })
  if (!ok) return
  await decide(s, 'delete')
}

/** The apply error for a suggestion, if this is one of the rows that failed. */
function failedFor(id: string): string {
  return applyResult.value?.failed?.find((f) => f.id === id)?.error ?? ''
}

/** "skill · section" for a failed id, falling back to the id itself. */
function failedLabel(id: string): string {
  const row = agreedItems.value.find((s) => s.id === id)
  return row ? `${row.skill} · ${row.section}` : id
}

async function applyNow(): Promise<void> {
  if (applying.value) return
  applying.value = true
  applyResult.value = null
  try {
    const result = await applyAgreed()
    applyResult.value = result
    if (result.failed?.length) {
      toast.show(t('selfImprove.agreed.partialFailed', { n: result.failed.length }), { type: 'error' })
    } else {
      toast.show(t('selfImprove.agreed.applied', { n: result.applied }), { icon: 'success', type: 'success' })
    }
    await loadAll(true)
  } catch (e) {
    appLog.w(TAG, 'apply failed', e)
    toast.show(t('selfImprove.operationFailed'), { type: 'error' })
  } finally {
    applying.value = false
  }
}

// ── History ────────────────────────────────────────────────────────────────

async function toggleVersion(g: SkillHistory, v: SkillHistory['versions'][number]): Promise<void> {
  const key = g.name + '/' + v.id
  if (openVersion.value === key) {
    openVersion.value = ''
    return
  }
  openVersion.value = key
  versionKey.value = key
  versionDetail.value = null
  versionError.value = ''
  versionView.value = 'diff'
  versionLoading.value = true
  try {
    const detail = await fetchVersion(g.name, v.id)
    // The user may have collapsed or opened another version while this was in
    // flight; drop the result rather than painting it under a different row.
    if (versionKey.value !== key) return
    versionDetail.value = detail
    // No previous version / nothing to diff ⇒ the full text is the only view.
    versionView.value = detail.diff.length ? 'diff' : 'full'
  } catch (e) {
    appLog.w(TAG, 'version fetch failed', e)
    if (versionKey.value === key) versionError.value = t('selfImprove.operationFailed')
  } finally {
    if (versionKey.value === key) versionLoading.value = false
  }
}

async function doRevert(skill: string, version: string, confirmMsg: string): Promise<void> {
  const ok = await dialog.confirm(confirmMsg, {
    title: t('selfImprove.history.revert'),
    confirmText: t('selfImprove.history.revert'),
    dangerous: true,
  })
  if (!ok) return
  reverting.value = skill
  try {
    await revertSkill(skill, version)
    toast.show(t('selfImprove.history.reverted'), { icon: 'success', type: 'success' })
    openVersion.value = ''
    await loadAll(true)
  } catch (e) {
    appLog.w(TAG, 'revert failed', e)
    toast.show(t('selfImprove.operationFailed'), { type: 'error' })
  } finally {
    reverting.value = ''
  }
}

function revertLatest(g: SkillHistory): void {
  const target: RevertTarget | null = previousVersionOf(g.versions)
  if (!target) return
  void doRevert(g.name, target.versionId, t('selfImprove.history.revertLatestConfirm', { skill: g.name }))
}

function revertTo(g: SkillHistory, v: SkillHistory['versions'][number]): void {
  void doRevert(g.name, v.id, t('selfImprove.history.revertConfirm', { skill: g.name, at: formatDateTime(v.at) }))
}

// ── Lifecycle ──────────────────────────────────────────────────────────────

// The active project root scopes every request (`project_path=`), and tells
// the store to re-poll the badge when the project changes.
function syncProject(): void {
  setSelfImproveProjectRoot(store.state.projectRoot || '')
}

function loadForCurrent(): void {
  syncProject()
  void loadAll()
}

watch(
  () => props.active,
  (now) => {
    if (now) loadForCurrent()
  },
  { immediate: true },
)

// A project switch while the panel is open re-scopes the lists.
watch(
  () => store.state.projectRoot,
  () => {
    if (props.active !== false) loadForCurrent()
  },
)

onMounted(() => {
  if (props.active === undefined) loadForCurrent()
})
</script>

<style scoped>
.si-panel {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}

.si-breadcrumb {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  font-weight: var(--font-weight-medium);
  min-width: 0;
}

/* ActionBar (size="header") provides size / radius / hover; the UA default
   button border is what must be dropped here — without it the refresh button
   renders as a 2px outset white box that reads as an empty placeholder. */
.header-btn {
  border: none;
  cursor: pointer;
  display: flex;
  align-items: center;
  justify-content: center;
  transition: background var(--duration-base) ease, color var(--duration-base) ease;
}
.header-btn:disabled { opacity: var(--opacity-muted); cursor: not-allowed; }

.si-body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: var(--space-3) var(--space-4) var(--space-6);
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.si-skeleton {
  padding: var(--space-2);
}

/* ── Banners ─────────────────────────────────────────────── */
.si-banner {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-sm);
  background: var(--bg-tertiary);
  border: 1px solid var(--border-color);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}

.si-banner.is-error {
  border-color: color-mix(in srgb, var(--color-red) 45%, transparent);
  background: color-mix(in srgb, var(--color-red) 10%, transparent);
  color: var(--color-red);
}

.si-banner__text {
  flex: 1;
  min-width: 0;
}

.si-banner__action {
  flex-shrink: 0;
}

/* ── Segmented capsules ──────────────────────────────────── */
.si-tabs {
  display: flex;
}

.si-seg {
  width: 100%;
}

.si-seg .seg-btn {
  flex: 1 1 0;
  min-width: 0;
}

/* ── List / cards ────────────────────────────────────────── */
.si-section {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.si-bulkbar,
.si-applybar {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  border: 1px solid var(--border-color);
}

.si-applybar__text {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.si-applybar__count {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}

.si-applybar__hint {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.si-check-all {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  cursor: pointer;
}

.si-bulkbar__count {
  flex: 1;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.si-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.si-card {
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  overflow: hidden;
}

.si-card.is-open {
  border-color: var(--accent-color);
}

.si-card__head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-3) var(--space-4);
  cursor: pointer;
  min-height: calc(40 * var(--dp));
}

.si-card__head.is-static {
  cursor: default;
  flex-wrap: wrap;
}

.si-card__check,
.si-card__check-placeholder {
  flex-shrink: 0;
  width: 16px;
  height: 16px;
}

/* Native checkboxes default to the browser's blue, which clashes with every
   theme accent here. One accent-color declaration covers both the row check
   and the select-all box. */
.si-card__check,
.si-check-all input {
  accent-color: var(--accent-color);
  cursor: pointer;
}

.si-card__title {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.si-card__skill {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}

.si-card__brief {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.si-card__date {
  flex-shrink: 0;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.si-card__chevron {
  flex-shrink: 0;
  color: var(--text-muted);
  transition: transform var(--duration-base);
}

.si-card__chevron.is-open {
  transform: rotate(180deg);
}

.si-card__detail {
  padding: 0 var(--space-4) var(--space-4);
  border-top: 1px solid var(--border-color);
  padding-top: var(--space-3);
}

.si-card__actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
  margin-top: var(--space-3);
  padding: 0 var(--space-4) var(--space-1);
}

.si-card.is-flat .si-card__actions {
  padding-bottom: var(--space-3);
}

.si-card__inline-btn {
  flex-shrink: 0;
}

/* ── Detail rows ─────────────────────────────────────────── */
.si-detail {
  display: grid;
  grid-template-columns: max-content 1fr;
  gap: var(--space-2) var(--space-4);
  margin: 0;
  font-size: var(--font-size-sm);
}

.si-detail dt {
  color: var(--text-muted);
  white-space: nowrap;
}

.si-detail dd {
  margin: 0;
  color: var(--text-primary);
  white-space: pre-wrap;
  word-break: break-word;
}

.si-detail__evidence {
  color: var(--text-secondary);
}

.si-detail__note {
  margin: var(--space-3) 0 0;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

/* ── Badges ──────────────────────────────────────────────── */
.si-badge {
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding: 1px var(--space-2);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-xs);
  line-height: 1.5;
  background: var(--bg-tertiary);
  color: var(--text-secondary);
  white-space: nowrap;
}

.si-badge.is-ok {
  background: color-mix(in srgb, var(--color-green) 14%, transparent);
  color: var(--color-green);
}

.si-badge.is-warn {
  background: color-mix(in srgb, var(--color-yellow) 16%, transparent);
  color: var(--color-yellow);
}

.si-badge.is-current {
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  color: var(--accent-color);
}

.si-error-line {
  margin-top: var(--space-2);
  font-size: var(--font-size-xs);
  color: var(--color-red);
  padding: 0 var(--space-4);
}

.si-reason {
  padding: 0 var(--space-4) var(--space-2);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.si-note {
  margin: 0;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  line-height: 1.5;
}

.si-note--foot {
  margin-top: var(--space-2);
  padding-top: var(--space-3);
  border-top: 1px solid var(--border-color);
}

.si-spin {
  animation: si-spin 1s linear infinite;
}

@keyframes si-spin {
  to { transform: rotate(360deg); }
}

.si-failed {
  margin-top: var(--space-2);
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-sm);
  border: 1px solid color-mix(in srgb, var(--color-red) 45%, transparent);
  background: color-mix(in srgb, var(--color-red) 8%, transparent);
}

.si-failed__title {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--color-red);
  margin-bottom: var(--space-2);
}

.si-failed__list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  font-size: var(--font-size-xs);
}

.si-failed__list > li {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
}

.si-failed__skill {
  color: var(--text-primary);
  font-weight: var(--font-weight-medium);
}

.si-failed__error {
  color: var(--color-red);
  word-break: break-word;
}

/* ── History ─────────────────────────────────────────────── */
.si-history {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.si-hgroup {
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  overflow: hidden;
}

.si-hgroup__head {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-2);
  padding: var(--space-3) var(--space-4);
  border-bottom: 1px solid var(--border-color);
}

.si-hgroup__name {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}

.si-hgroup__at {
  flex: 1;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.si-hgroup__revert {
  flex-shrink: 0;
}

.si-timeline {
  list-style: none;
  margin: 0;
  padding: 0;
}

.si-timeline__row + .si-timeline__row {
  border-top: 1px solid var(--border-color);
}

.si-timeline__line {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-4);
  cursor: pointer;
  min-height: calc(34 * var(--dp));
}

.si-timeline__line:hover {
  background: var(--bg-tertiary);
}

.si-timeline__dot {
  flex-shrink: 0;
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--text-muted);
}

.si-timeline__dot.is-apply {
  background: var(--color-green);
}

.si-timeline__dot.is-revert {
  background: var(--color-yellow);
}

.si-timeline__at {
  flex-shrink: 0;
  /* A fixed 4.5em column wrapped English "3 days ago" onto two lines; grow to
     fit instead and keep the summary as the only flexible column. */
  min-width: 4.5em;
  white-space: nowrap;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.si-timeline__summary {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-sm);
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.si-version {
  padding: var(--space-3) var(--space-4) var(--space-4);
  background: var(--bg-tertiary);
}

.si-version__loading {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}

.si-version__head {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-2);
  margin-bottom: var(--space-2);
}

.si-version__title {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}

.si-version__legend {
  margin: 0 0 var(--space-2);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.si-version__actions {
  margin-top: var(--space-3);
}

.si-diff {
  margin: 0;
  max-height: 360px;
  overflow: auto;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  line-height: 1.5;
}

.si-diff code {
  display: block;
  padding: var(--space-2) 0;
}

.si-diff.is-plain code {
  padding: var(--space-2) var(--space-3);
  white-space: pre-wrap;
  word-break: break-word;
}

.diff-line {
  display: block;
  padding: 0 var(--space-3);
  white-space: pre-wrap;
  word-break: break-word;
  color: var(--text-secondary);
}

.diff-line--add {
  background: var(--diff-add-bg);
  box-shadow: inset 3px 0 0 var(--diff-add-accent);
  color: var(--text-primary);
}

.diff-line--del {
  background: var(--diff-del-bg);
  box-shadow: inset 3px 0 0 var(--diff-del-accent);
  color: var(--text-primary);
}

.diff-line--ctx {
  color: var(--text-muted);
}
</style>
