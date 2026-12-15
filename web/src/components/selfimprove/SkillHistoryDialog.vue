<template>
  <ModalDialog :open="visible" :title="title" :z-index="2400" size="wide" @close="close">
    <div class="sh-body">
      <p class="sh-note">{{ t('selfImprove.skill.history.note') }}</p>

      <div v-if="loading" class="sh-loading">
        <PanelSkeleton variant="list" :rows="4" :label="t('selfImprove.loading')" />
      </div>

      <div v-else-if="loadError" class="sh-error">{{ loadError }}</div>

      <ul v-else-if="!group" class="sh-empty">
        <li>{{ t('selfImprove.skill.history.empty') }}</li>
      </ul>

      <template v-else>
        <header class="sh-head">
          <span class="sh-head__name">{{ group.name }}</span>
          <span class="sh-badge">
            <component :is="group.scope === 'global' ? Globe : Folder" :size="11" />
            {{ t(group.scope === 'global' ? 'selfImprove.scope.global' : 'selfImprove.scope.project') }}
          </span>
          <span class="sh-head__at">
            {{ t('selfImprove.skill.history.latest', { at: formatRelativeTime(group.latestAt) }) }}
          </span>
          <button
            v-if="previousVersionOf(group.versions)"
            class="shbtn sh-head__revert"
            type="button"
            :disabled="!enabled || reverting === group.name"
            data-action="revert-latest"
            @click="revertLatest"
          >
            <RotateCcw :size="13" :class="{ 'si-spin': reverting === group.name }" />
            {{ t('selfImprove.skill.history.revertLatest') }}
          </button>
        </header>

        <ul v-if="!group.versions.length" class="sh-empty">
          <li>{{ t('selfImprove.skill.history.noVersions') }}</li>
        </ul>

        <ul v-else class="sh-list">
          <li
            v-for="v in group.versions"
            :key="v.id"
            class="sh-row"
            :data-version-id="v.id"
          >
            <div class="sh-row__head" @click="toggle(v)">
              <span class="sh-row__at">{{ formatRelativeTime(v.at) }}</span>
              <span class="sh-row__summary">{{ v.summary || '—' }}</span>
              <span class="sh-badge" :class="v.kind === 'revert' ? 'is-warn' : 'is-ok'">
                {{ t(versionBadgeKey(v.kind)) }}
              </span>
              <span v-if="isCurrent(v)" class="sh-badge is-current">{{ t('selfImprove.skill.history.current') }}</span>
              <!-- 这次改动来自哪个会话：点过去跳回那段对话（设计 2026-12-15）。 -->
              <button
                v-if="v.sessionId"
                class="shbtn sh-row__source"
                type="button"
                data-action="open-source"
                @click.stop="openSource(v.sessionId)"
              >{{ t('selfImprove.evidence.openSession') }}</button>
              <ChevronDown :size="13" class="sh-row__chevron" :class="{ 'is-open': openKey === v.id }" />
              <button
                class="shbtn sh-row__revert"
                type="button"
                :disabled="!enabled || reverting !== '' || isCurrent(v)"
                :title="isCurrent(v) ? t('selfImprove.skill.history.currentHint') : ''"
                data-action="revert-version"
                @click.stop="revertTo(v)"
              >
                <RotateCcw :size="13" :class="{ 'si-spin': reverting === group.name + '/' + v.id }" />
                {{ t('selfImprove.skill.history.revertThis') }}
              </button>
            </div>

            <div v-if="openKey === v.id" class="sh-preview">
              <div v-if="detailLoading" class="sh-preview__loading">
                <LoaderCircle :size="14" class="si-spin" /> {{ t('selfImprove.loading') }}
              </div>
              <template v-else-if="detail && detailKey === v.id">
                <div class="sh-preview__head">
                  <span class="sh-preview__title">
                    {{ detail.previousVersion
                      ? t('selfImprove.skill.history.compareTitle', { current: formatDateTime(v.at), previous: formatDateTime(detail.previousVersion.at) })
                      : t('selfImprove.skill.history.earliestTitle', { at: formatDateTime(v.at) }) }}
                  </span>
                  <div v-if="detail.diff.length" class="seg sh-preview__toggle">
                    <button
                      type="button"
                      class="seg-btn"
                      :class="{ active: view === 'diff' }"
                      data-view="diff"
                      @click="view = 'diff'"
                    >{{ t('selfImprove.skill.history.viewDiff') }}</button>
                    <button
                      type="button"
                      class="seg-btn"
                      :class="{ active: view === 'full' }"
                      data-view="full"
                      @click="view = 'full'"
                    >{{ t('selfImprove.skill.history.viewFull') }}</button>
                  </div>
                </div>

                <p v-if="detail.diff.length && view === 'diff'" class="sh-preview__legend">
                  {{ t('selfImprove.skill.history.diffLegend') }}
                </p>
                <p v-else-if="!detail.diff.length" class="sh-preview__legend">
                  {{ t('selfImprove.skill.history.earliestHint') }}
                </p>

                <pre v-if="detail.diff.length && view === 'diff'" class="sh-diff"><code><span
                  v-for="(line, i) in detail.diff"
                  :key="i"
                  :class="diffLineClass(line.type)"
                >{{ line.type === 'add' ? '+ ' : line.type === 'del' ? '- ' : '  ' }}{{ line.text }}
</span></code></pre>
                <pre v-else class="sh-diff is-plain"><code>{{ detail.content }}</code></pre>
              </template>
              <div v-else-if="detailError" class="sh-error">{{ detailError }}</div>
            </div>
          </li>
        </ul>
      </template>

      <!-- Revert failures live OUTSIDE the rows: a failed revert must be visible
           without scrolling back to the row the user clicked. -->
      <div v-if="revertError" class="sh-error" data-revert-error>{{ revertError }}</div>
    </div>
  </ModalDialog>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronDown, Folder, Globe, LoaderCircle, RotateCcw } from 'lucide-vue-next'
import ModalDialog from '@/components/common/ModalDialog.vue'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import { useToast } from '@/composables/useToast'
import { useDialog } from '@/composables/useDialog'
import { useSessionIdentity } from '@/composables/useSessionIdentity'
import { appLog } from '@/utils/appLog'
import { formatDateTime, formatRelativeTime } from '@/utils/format'
import { fetchHistory, fetchVersion, revertSkill } from '@/plugins/selfimprove/store'
import type { HistoryVersion, SkillHistory, VersionDetail } from '@/plugins/selfimprove/types'
import { diffLineClass, previousVersionOf, versionBadgeKey } from '@/plugins/selfimprove/helpers'

/**
 * 某个技能的版本历史 + 回退。
 *
 * 和记忆那边的历史弹窗是同一件事的两个面：记忆按「作用域」分组给整份快照，
 * 技能按「哪个技能」给一条版本时间线。把技能历史从内联展开挪到弹窗，是为了
 * 让两个页签对等——「记忆」页签列出记忆、「技能」页签列出技能，两边都是
 * 「列表 + 一个看历史的地方」，而不是一边列表一边时间线。
 */
const props = defineProps<{
  open: boolean
  /** The skill whose history is shown. '' while nothing is selected. */
  skill: string
  /** Mirrors the feature switch: reverting is a write, so it is gated. */
  enabled: boolean
}>()
const emit = defineEmits<{ close: []; reverted: [] }>()

const { t } = useI18n()
const toast = useToast()
const dialog = useDialog()
const identity = useSessionIdentity()
const TAG = 'SelfImproveSkillHistory'

/** Jump to the conversation this version came from (the change came out of it). */
function openSource(sessionId: string): void {
  if (!sessionId) return
  void identity.switchSession(sessionId)
  identity.openChatPanel()
  emit('close')
}

const visible = computed(() => props.open)

const group = ref<SkillHistory | null>(null)
const loading = ref(false)
const loadError = ref('')

const openKey = ref('')
const detail = ref<VersionDetail | null>(null)
const detailKey = ref('')
const detailLoading = ref(false)
const detailError = ref('')
const view = ref<'diff' | 'full'>('diff')

const reverting = ref('')
const revertError = ref('')

const title = computed(() =>
  props.skill ? t('selfImprove.skill.history.title', { skill: props.skill }) : t('selfImprove.skill.history.titlePlain'),
)

/** The newest snapshot of a skill is the one in effect (server order: newest first). */
function isCurrent(v: HistoryVersion): boolean {
  if (v.current !== undefined) return v.current
  const list = group.value?.versions ?? []
  return v.id === list[0]?.id
}

async function load(): Promise<void> {
  loading.value = true
  loadError.value = ''
  openKey.value = ''
  revertError.value = ''
  group.value = null
  try {
    const all = await fetchHistory()
    const found = all.find((g) => g.name === props.skill) ?? null
    group.value = found
      ? {
          ...found,
          // The wire carries no `current` flag for skills; the newest snapshot
          // is the one in effect, and marking it keeps "退回这一版" off it.
          versions: found.versions.map((v, i) => ({ ...v, current: i === 0 })),
        }
      : null
  } catch (e) {
    appLog.w(TAG, 'history load failed', e)
    loadError.value = e instanceof Error ? e.message : String(e)
  } finally {
    loading.value = false
  }
}

async function toggle(v: HistoryVersion): Promise<void> {
  if (openKey.value === v.id) {
    openKey.value = ''
    return
  }
  openKey.value = v.id
  detailKey.value = v.id
  detail.value = null
  detailError.value = ''
  detailLoading.value = true
  view.value = 'diff'
  try {
    const got = await fetchVersion(props.skill, v.id)
    if (detailKey.value !== v.id) return
    detail.value = got
    // No previous version / nothing to diff ⇒ the full text is the only view.
    view.value = got.diff.length ? 'diff' : 'full'
  } catch (e) {
    appLog.w(TAG, 'version fetch failed', e)
    if (detailKey.value === v.id) detailError.value = t('selfImprove.operationFailed')
  } finally {
    if (detailKey.value === v.id) detailLoading.value = false
  }
}

async function doRevert(version: string, confirmMsg: string): Promise<void> {
  const ok = await dialog.confirm(confirmMsg, {
    title: t('selfImprove.skill.history.revert'),
    confirmText: t('selfImprove.skill.history.revert'),
    dangerous: true,
  })
  if (!ok) return
  reverting.value = props.skill + '/' + version
  revertError.value = ''
  try {
    await revertSkill(props.skill, version)
    toast.show(t('selfImprove.skill.history.reverted'), { icon: 'success', type: 'success' })
    emit('reverted')
    // Clear `reverting` before closing: `close()` refuses while a revert is in
    // flight (a modal that vanishes mid-request loses the failure message).
    reverting.value = ''
    close()
  } catch (e) {
    appLog.w(TAG, 'revert failed', e)
    // Stay open and say why (404 = snapshot pruned, 409 = e.g. locked).
    revertError.value = t('selfImprove.skill.history.revertFailed', {
      error: e instanceof Error ? e.message : String(e),
    })
  } finally {
    reverting.value = ''
  }
}

async function revertTo(v: HistoryVersion): Promise<void> {
  if (reverting.value) return
  await doRevert(v.id, t('selfImprove.skill.history.revertConfirm', {
    skill: props.skill,
    at: formatDateTime(v.at),
  }))
}

async function revertLatest(): Promise<void> {
  const g = group.value
  if (!g || reverting.value) return
  const target = previousVersionOf(g.versions)
  if (!target) return
  await doRevert(target.versionId, t('selfImprove.skill.history.revertLatestConfirm', { skill: g.name }))
}

function close(): void {
  if (reverting.value) return
  emit('close')
}

// Reload every time the dialog opens (or the selected skill changes): history
// changes under it and a stale list would offer reverting to the wrong snapshot.
watch(
  () => [props.open, props.skill] as const,
  ([open]) => {
    if (open) void load()
  },
  { immediate: true },
)
</script>

<style scoped>
.sh-body {
  padding: var(--space-4);
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  max-height: 70vh;
  overflow-y: auto;
}

.sh-note {
  margin: 0;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  line-height: 1.5;
}

.sh-loading {
  padding: var(--space-2);
}

.sh-error {
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-sm);
  border: 1px solid color-mix(in srgb, var(--color-red) 45%, transparent);
  background: color-mix(in srgb, var(--color-red) 8%, transparent);
  color: var(--color-red);
  font-size: var(--font-size-xs);
  overflow-wrap: anywhere;
}

.sh-empty {
  list-style: none;
  margin: 0;
  padding: var(--space-2);
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}

.sh-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex-wrap: wrap;
}

.sh-head__name {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}

.sh-head__at {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.sh-head__revert,
.sh-row__revert {
  flex-shrink: 0;
}

/* 轻量按钮：与面板卡片里的操作按钮同一档（无底色无描边，悬停浮浅底）。
   弹窗是 scoped 样式，蹭不到面板里那个 .si-litebtn，所以这里也定义一份。 */
.shbtn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: var(--space-2);
  height: calc(22 * var(--dp));
  padding: 0 var(--space-4);
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
  box-sizing: border-box;
  user-select: none;
  transition: background-color var(--duration-base) ease, color var(--duration-base) ease;
}

.shbtn svg {
  flex-shrink: 0;
}

.shbtn:hover {
  background: var(--bg-tertiary);
  color: var(--text-primary);
}

.shbtn:active {
  transform: scale(0.97);
}

.shbtn:disabled {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
}

.sh-list {
  list-style: none;
  margin: 0;
  padding: 0;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  overflow: hidden;
}

.sh-row + .sh-row {
  border-top: 1px solid var(--border-color);
}

.sh-row__head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  cursor: pointer;
  min-height: calc(34 * var(--dp));
}

.sh-row__head:hover {
  background: var(--bg-tertiary);
}

.sh-row__at {
  flex-shrink: 0;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.sh-row__summary {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-sm);
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sh-row__chevron {
  flex-shrink: 0;
  color: var(--text-muted);
  transition: transform var(--duration-base);
}

.sh-row__chevron.is-open {
  transform: rotate(180deg);
}

.sh-badge {
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  padding: 0 var(--space-2);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-xs);
  line-height: 1.6;
  background: var(--bg-tertiary);
  color: var(--text-secondary);
  white-space: nowrap;
}

.sh-badge.is-ok {
  background: color-mix(in srgb, var(--color-success) 14%, transparent);
  color: var(--color-success);
}

.sh-badge.is-warn {
  background: color-mix(in srgb, var(--color-yellow) 16%, transparent);
  color: var(--color-yellow);
}

.sh-badge.is-current {
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  color: var(--accent-color);
}

.sh-preview {
  padding: var(--space-2) var(--space-3) var(--space-3);
  background: var(--bg-tertiary);
}

.sh-preview__loading {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}

.sh-preview__head {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  margin-bottom: var(--space-2);
}

.sh-preview__title {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.sh-preview__toggle {
  flex-shrink: 0;
}

.sh-preview__legend {
  margin: 0 0 var(--space-2);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.sh-diff {
  margin: 0;
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  font-size: var(--font-size-xs);
  line-height: 1.5;
  overflow-x: auto;
  max-height: 40vh;
  overflow-y: auto;
}

.sh-diff.is-plain {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

/* diffLineClass 产出的是这三条类名（和面板原来那套同名）：绿加、红删、灰上下文。
   样式跟着 diff 一起从面板搬到这里——diff 现在只在这个弹窗里出现。 */
.sh-diff code {
  display: block;
}

.diff-line {
  display: block;
  padding: 0 var(--space-3);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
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

.si-spin {
  animation: si-spin 1s linear infinite;
}

@keyframes si-spin {
  to { transform: rotate(360deg); }
}
</style>
