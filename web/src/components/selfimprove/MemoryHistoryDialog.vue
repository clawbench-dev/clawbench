<template>
  <ModalDialog :open="visible" :title="t('selfImprove.memory.history.title')" :z-index="2400" size="wide" @close="close">
    <div class="mh-body">
      <p class="mh-note">{{ t('selfImprove.memory.history.note') }}</p>

      <div v-if="loading" class="mh-loading">
        <PanelSkeleton variant="list" :rows="4" :label="t('selfImprove.loading')" />
      </div>

      <div v-else-if="loadError" class="mh-error">{{ loadError }}</div>

      <ul v-else-if="!groups.length" class="mh-empty">
        <li>{{ t('selfImprove.memory.history.empty') }}</li>
      </ul>

      <div v-for="g in groups" v-else :key="g.scope" class="mh-group" :data-history-scope="g.scope">
        <h3 class="mh-group__title">
          <component :is="g.scope === 'global' ? Globe : Folder" :size="12" />
          {{ t(memoryScopeKey(g.scope)) }}
          <span class="mh-group__n">{{ g.versions.length }}</span>
        </h3>

        <p v-if="!g.versions.length" class="mh-group__empty">{{ t('selfImprove.memory.history.noVersions') }}</p>

        <ul v-else class="mh-list">
          <li
            v-for="v in g.versions"
            :key="g.scope + '/' + v.id"
            class="mh-row"
            :data-version-id="v.id"
            :data-version-scope="g.scope"
          >
            <div class="mh-row__head" @click="toggle(g, v)">
              <span class="mh-row__at">{{ formatDateTime(v.at) }}</span>
              <span class="mh-row__summary">{{ v.summary || '—' }}</span>
              <span v-if="v.current" class="mh-badge is-current">{{ t('selfImprove.memory.history.current') }}</span>
              <ChevronDown :size="13" class="mh-row__chevron" :class="{ 'is-open': openKey === g.scope + '/' + v.id }" />
              <button
                class="fbtn mh-row__revert"
                type="button"
                :disabled="reverting !== '' || v.current"
                :title="v.current ? t('selfImprove.memory.history.currentHint') : ''"
                data-action="revert-memory"
                @click.stop="revert(g.scope, v)"
              >
                <RotateCcw :size="13" :class="{ 'si-spin': reverting === g.scope + '/' + v.id }" />
                {{ t('selfImprove.memory.history.revert') }}
              </button>
            </div>

            <div v-if="openKey === g.scope + '/' + v.id" class="mh-preview">
              <div v-if="previewLoading" class="mh-preview__loading">
                <LoaderCircle :size="14" class="si-spin" /> {{ t('selfImprove.loading') }}
              </div>
              <div v-else-if="previewError" class="mh-error">{{ previewError }}</div>
  
              <ul v-else-if="!previewEntries.length" class="mh-empty"><li>{{ t('selfImprove.memory.history.emptyVersion') }}</li></ul>
              <!-- 只读：一行一条，按主题 + 内容；不做 diff（v1 只整份回退）。 -->
              <ul v-else class="mh-preview__list">
                <li v-for="e in previewEntries" :key="e.id" class="mh-preview__row" :data-preview-id="e.id">
                  <span class="mh-badge">{{ t(memoryKindKey(e.kind)) }}</span>
                  <span class="mh-preview__subject">{{ e.subject }}</span>
                  <span class="mh-preview__content">{{ e.content }}</span>
                </li>
              </ul>
            </div>


          </li>
        </ul>
      </div>

      <!-- Revert failures live OUTSIDE the rows: a failed revert must be visible
           without scrolling back to the row the user clicked (and the rows
           re-render on reload). -->
      <div v-if="revertError" class="mh-error" data-revert-error>{{ revertError }}</div>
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
import { appLog } from '@/utils/appLog'
import { formatDateTime } from '@/utils/format'
import {
  fetchMemoryHistory,
  fetchMemorySnapshot,
  revertMemory,
} from '@/plugins/selfimprove/store'
import type {
  MemoryEntry,
  MemoryHistoryGroup,
  MemoryHistoryVersion,
  MemoryScope,
} from '@/plugins/selfimprove/types'
import { memoryKindKey, memoryScopeKey } from '@/plugins/selfimprove/helpers'

/**
 * 记忆的版本历史 + 整份回退（设计 7.10 / 8.6）。
 *
 * v1 只回退「整个作用域」，没有逐条 diff：快照行显示时间和条数，点开只看那一版
 * 有哪些条目。回退前二次确认说明「整份替换」，因为用户在这里最容易误以为只会
 * 改一条。失败就地显示原因且不关弹窗——关掉再让用户自己找原因是最糟的处理。
 */
const props = defineProps<{ open: boolean }>()
const emit = defineEmits<{ close: []; reverted: [] }>()

const { t } = useI18n()
const toast = useToast()
const dialog = useDialog()
const TAG = 'SelfImproveMemoryHistory'

const visible = computed(() => props.open)

const groups = ref<MemoryHistoryGroup[]>([])
const loading = ref(false)
const loadError = ref('')

const openKey = ref('')
const previewEntries = ref<MemoryEntry[]>([])
const previewLoading = ref(false)
const previewError = ref('')

const reverting = ref('')
const revertError = ref('')

async function load(): Promise<void> {
  loading.value = true
  loadError.value = ''
  openKey.value = ''
  revertError.value = ''
  try {
    // The wire has no `current` flag; the newest snapshot of each scope is the
    // live one (server order: newest first). Marking it keeps "回退到此版"
    // off the version that is already in effect.
    groups.value = (await fetchMemoryHistory()).map((g) => ({
      ...g,
      versions: g.versions.map((v, i) => ({ ...v, current: v.current ?? i === 0 })),
    }))
  } catch (e) {
    appLog.w(TAG, 'history load failed', e)
    loadError.value = e instanceof Error ? e.message : String(e)
  } finally {
    loading.value = false
  }
}

async function toggle(g: MemoryHistoryGroup, v: MemoryHistoryVersion): Promise<void> {
  const key = g.scope + '/' + v.id
  if (openKey.value === key) {
    openKey.value = ''
    return
  }
  openKey.value = key
  previewEntries.value = []
  previewError.value = ''
  previewLoading.value = true
  try {
    const entries = await fetchMemorySnapshot(v.id, g.scope)
    // The user may have collapsed or opened another snapshot while in flight.
    if (openKey.value !== key) return
    previewEntries.value = entries
  } catch (e) {
    appLog.w(TAG, 'snapshot fetch failed', e)
    if (openKey.value === key) previewError.value = e instanceof Error ? e.message : String(e)
  } finally {
    if (openKey.value === key) previewLoading.value = false
  }
}

/**
 * How many entries a snapshot held, for the confirmation text. The server's
 * summary is a human string ("3 条"), so it is shown verbatim when no number
 * can be read out of it.
 */
function countOf(v: MemoryHistoryVersion): string {
  const m = /\d+/.exec(v.summary || '')
  return m ? m[0] : '—'
}

async function revert(scope: MemoryScope, v: MemoryHistoryVersion): Promise<void> {
  if (reverting.value) return
  const ok = await dialog.confirm(
    t('selfImprove.memory.history.revertConfirm', {
      scope: t(memoryScopeKey(scope)),
      at: formatDateTime(v.at),
      n: countOf(v),
    }),
    {
      title: t('selfImprove.memory.history.revert'),
      confirmText: t('selfImprove.memory.history.revert'),
      dangerous: true,
    },
  )
  if (!ok) return
  const key = scope + '/' + v.id
  reverting.value = key
  revertError.value = ''
  try {
    await revertMemory(scope, v.id)
    toast.show(t('selfImprove.memory.history.reverted'), { icon: 'success', type: 'success' })
    emit('reverted')
    close()
  } catch (e) {
    appLog.w(TAG, 'revert failed', e)
    // Stay open and say why (404 = snapshot pruned, 409 = e.g. locked).
    revertError.value = t('selfImprove.memory.history.revertFailed', {
      error: e instanceof Error ? e.message : String(e),
    })
  } finally {
    reverting.value = ''
  }
}

function close(): void {
  if (reverting.value) return
  emit('close')
}

// Reload every time the dialog opens: history changes under it (nightly pass,
// manual edits) and a stale list would offer reverting to the wrong snapshot.
watch(
  () => props.open,
  (now) => {
    if (now) void load()
  },
  { immediate: true },
)
</script>

<style scoped>
.mh-body {
  padding: var(--space-4);
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  max-height: 70vh;
  overflow-y: auto;
}

.mh-note {
  margin: 0;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  line-height: 1.5;
}

.mh-loading {
  padding: var(--space-2);
}

.mh-error {
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-sm);
  border: 1px solid color-mix(in srgb, var(--color-red) 45%, transparent);
  background: color-mix(in srgb, var(--color-red) 8%, transparent);
  color: var(--color-red);
  font-size: var(--font-size-xs);
  overflow-wrap: anywhere;
}

.mh-empty,
.mh-preview__list {
  list-style: none;
  margin: 0;
  padding: 0;
}

.mh-empty {
  padding: var(--space-2);
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}

.mh-group__title {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  margin: 0 0 var(--space-2);
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-medium);
  color: var(--text-muted);
}

.mh-group__n {
  padding: 0 var(--space-1);
  border-radius: var(--radius-sm);
  background: var(--bg-tertiary);
}

.mh-group__empty {
  margin: 0;
  padding: 0 var(--space-2) var(--space-2);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.mh-list {
  list-style: none;
  margin: 0;
  padding: 0;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  overflow: hidden;
}

.mh-row + .mh-row {
  border-top: 1px solid var(--border-color);
}

.mh-row__head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  cursor: pointer;
  min-height: calc(34 * var(--dp));
}

.mh-row__head:hover {
  background: var(--bg-tertiary);
}

.mh-row__at {
  flex-shrink: 0;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.mh-row__summary {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-sm);
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.mh-row__chevron {
  flex-shrink: 0;
  color: var(--text-muted);
  transition: transform var(--duration-base);
}

.mh-row__chevron.is-open {
  transform: rotate(180deg);
}

.mh-row__revert {
  flex-shrink: 0;
}

.mh-badge {
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  padding: 0 var(--space-2);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-xs);
  line-height: 1.6;
  background: var(--bg-tertiary);
  color: var(--text-secondary);
  white-space: nowrap;
}

.mh-badge.is-current {
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  color: var(--accent-color);
}

.mh-preview {
  padding: var(--space-2) var(--space-3) var(--space-3);
  background: var(--bg-tertiary);
}

.mh-preview__loading {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}

.mh-preview__row {
  display: flex;
  align-items: baseline;
  gap: var(--space-2);
  padding: var(--space-1) 0;
  font-size: var(--font-size-sm);
}

.mh-preview__subject {
  flex-shrink: 0;
  color: var(--text-primary);
  font-weight: var(--font-weight-medium);
}

.mh-preview__content {
  min-width: 0;
  color: var(--text-secondary);
  overflow-wrap: anywhere;
}

.si-spin {
  animation: si-spin 1s linear infinite;
}

@keyframes si-spin {
  to { transform: rotate(360deg); }
}
</style>
