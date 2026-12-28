<template>
  <!-- Code-inventory (cloc) panel: a snapshot of the current working tree,
       independent of the git-history range and of whether the project is even
       a git repository. Root visibility driven by StatsTabHost through active. -->
  <div v-show="active" class="cloc-stats-panel">
    <div class="cloc-body">
      <section class="stats-card-panel">
        <div class="stats-card-title">
          <Files :size="13" class="stats-card-title-icon" />
          <span>{{ t('gitStats.clocTitle') }}</span>
        </div>

        <div v-if="clocError" class="stats-error">{{ clocErrorText }}</div>
        <!-- Skeleton while the first scan runs (a full directory walk, so this
             is the one stats load that is reliably slow). -->
        <StatsSkeleton
          v-else-if="showSkeleton || !clocLoaded"
          :cards="4"
          :table-rows="6"
          :chart="true"
          :label="t('common.loading')"
        />
        <EmptyState
          v-else-if="clocLanguages.length === 0"
          :icon="FileCode2"
          :title="t('gitStats.clocNoData')"
          :desc="t('gitStats.clocNoDataDesc')"
        />
        <template v-else>
          <div class="cloc-totals">
            <div class="stats-total">
              <span class="stats-total-label">
                <Code2 :size="14" class="stats-total-icon" aria-hidden="true" />
                <span class="stats-total-label-text">{{ t('gitStats.clocColCode') }}</span>
              </span>
              <span class="stats-total-value">{{ formatLineCount(clocTotal.code) }}</span>
            </div>
            <div class="stats-total">
              <span class="stats-total-label">
                <MessageSquare :size="14" class="stats-total-icon" aria-hidden="true" />
                <span class="stats-total-label-text">{{ t('gitStats.clocColComment') }}</span>
              </span>
              <span class="stats-total-value">{{ formatLineCount(clocTotal.comment) }}</span>
            </div>
            <div class="stats-total">
              <span class="stats-total-label">
                <Space :size="14" class="stats-total-icon" aria-hidden="true" />
                <span class="stats-total-label-text">{{ t('gitStats.clocColBlank') }}</span>
              </span>
              <span class="stats-total-value">{{ formatLineCount(clocTotal.blank) }}</span>
            </div>
            <div class="stats-total">
              <span class="stats-total-label">
                <FileStack :size="14" class="stats-total-icon" aria-hidden="true" />
                <span class="stats-total-label-text">{{ t('gitStats.clocColFiles') }}</span>
              </span>
              <span class="stats-total-value">{{ clocTotal.files.toLocaleString() }}</span>
            </div>
          </div>

          <UsageChart :option="clocBarOption" class="cloc-chart" />

          <div class="stats-table-wrap">
            <table class="stats-table">
              <thead>
                <tr>
                  <th class="stats-th-dim stats-th-sortable" @click="cycleSort('name')">
                    <span class="stats-th-inner">
                      {{ t('gitStats.clocColLang') }}
                      <span v-if="sortCol === 'name'" class="stats-sort-arrow">{{ sortDir === 'asc' ? '↑' : '↓' }}</span>
                    </span>
                  </th>
                  <th class="stats-th-num stats-th-sortable" @click="cycleSort('files')">
                    <span class="stats-th-inner">
                      {{ t('gitStats.clocColFiles') }}
                      <span v-if="sortCol === 'files'" class="stats-sort-arrow">{{ sortDir === 'asc' ? '↑' : '↓' }}</span>
                    </span>
                  </th>
                  <th class="stats-th-num stats-th-sortable" @click="cycleSort('code')">
                    <span class="stats-th-inner">
                      {{ t('gitStats.clocColCode') }}
                      <span v-if="sortCol === 'code'" class="stats-sort-arrow">{{ sortDir === 'asc' ? '↑' : '↓' }}</span>
                    </span>
                  </th>
                  <th class="stats-th-num stats-th-sortable" @click="cycleSort('comment')">
                    <span class="stats-th-inner">
                      {{ t('gitStats.clocColComment') }}
                      <span v-if="sortCol === 'comment'" class="stats-sort-arrow">{{ sortDir === 'asc' ? '↑' : '↓' }}</span>
                    </span>
                  </th>
                  <th class="stats-th-num stats-th-sortable" @click="cycleSort('blank')">
                    <span class="stats-th-inner">
                      {{ t('gitStats.clocColBlank') }}
                      <span v-if="sortCol === 'blank'" class="stats-sort-arrow">{{ sortDir === 'asc' ? '↑' : '↓' }}</span>
                    </span>
                  </th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="row in sortedRows" :key="row.name">
                  <td class="stats-td-dim">{{ row.name }}</td>
                  <td class="stats-td-num">{{ row.files.toLocaleString() }}</td>
                  <td class="stats-td-num">{{ formatLineCount(row.code) }}</td>
                  <td class="stats-td-num">{{ formatLineCount(row.comment) }}</td>
                  <td class="stats-td-num">{{ formatLineCount(row.blank) }}</td>
                </tr>
                <tr>
                  <td class="stats-td-dim"><strong>{{ t('gitStats.clocTotalLabel') }}</strong></td>
                  <td class="stats-td-num"><strong>{{ clocTotal.files.toLocaleString() }}</strong></td>
                  <td class="stats-td-num"><strong>{{ formatLineCount(clocTotal.code) }}</strong></td>
                  <td class="stats-td-num"><strong>{{ formatLineCount(clocTotal.comment) }}</strong></td>
                  <td class="stats-td-num"><strong>{{ formatLineCount(clocTotal.blank) }}</strong></td>
                </tr>
              </tbody>
            </table>
          </div>
        </template>
      </section>
    </div>
  </div>
</template>

<script setup lang="ts">
import '@/assets/stats-panel.css'
import { ref, computed, watch, onMounted, onBeforeUnmount } from 'vue'
import { useI18n } from 'vue-i18n'
import { Files, FileCode2, Code2, MessageSquare, Space, FileStack } from 'lucide-vue-next'
import StatsSkeleton from '@/components/stats/StatsSkeleton.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import { useDelayedFlag } from '@/composables/useDelayedFlag'
import UsageChart from '@/components/stats/UsageChart.vue'
import { useGitCodeStats } from '@/composables/useGitCodeStats'
import type { ClocLanguageRow } from '@/composables/useGitCodeStats'
import { formatLineCount } from '@/components/stats/gitStatsFormat'
import { buildClocBarOption } from '@/components/stats/gitStatsChart'
import { store } from '@/stores/app'

const props = defineProps<{
  active: boolean
}>()

const { t } = useI18n()
const stats = useGitCodeStats()

const clocRaw = stats.clocRaw
const clocError = stats.clocError

const clocLoaded = computed(() => clocRaw.value !== null)
const showSkeleton = useDelayedFlag(stats.clocLoading)
const clocLanguages = computed<ClocLanguageRow[]>(() => clocRaw.value?.languages ?? [])
const clocTotal = computed<ClocLanguageRow>(() => clocRaw.value?.total ?? { name: '', files: 0, code: 0, comment: 0, blank: 0 })

const clocErrorText = computed(() => {
  if (!clocError.value) return ''
  if (clocError.value.message) return clocError.value.message
  return clocError.value.status ? `${t('gitStats.clocLoadFailed')} (${clocError.value.status})` : t('gitStats.clocLoadFailed')
})

// Theme tick — chart option is rebuilt from CSS palette vars on theme change.
const themeTick = ref(0)
function onThemeChange() {
  themeTick.value++
}

onMounted(() => {
  window.addEventListener('clawbench-theme-change', onThemeChange)
})
onBeforeUnmount(() => {
  window.removeEventListener('clawbench-theme-change', onThemeChange)
})

const clocBarOption = computed(() => {
  void themeTick.value
  return buildClocBarOption(clocLanguages.value)
})

// --- Table sorting ---
type ClocSortCol = 'name' | 'files' | 'code' | 'comment' | 'blank'
const sortCol = ref<ClocSortCol>('code')
const sortDir = ref<'asc' | 'desc'>('desc')

const sortedRows = computed<ClocLanguageRow[]>(() => {
  const rows = [...clocLanguages.value]
  const col = sortCol.value
  rows.sort((a, b) => {
    const cmp = col === 'name'
      ? a.name.localeCompare(b.name)
      : a[col] - b[col]
    return sortDir.value === 'asc' ? cmp : -cmp
  })
  return rows
})

function cycleSort(col: ClocSortCol) {
  if (sortCol.value === col) {
    sortDir.value = sortDir.value === 'asc' ? 'desc' : 'asc'
  } else {
    sortCol.value = col
    sortDir.value = col === 'name' ? 'asc' : 'desc'
  }
}

// --- Load triggers ---
let projectRoot = store.state.projectRoot
watch(() => store.state.projectRoot, (p) => {
  if (p !== projectRoot && props.active) {
    projectRoot = p
    void stats.loadCloc()
  }
})

watch(() => props.active, (nowActive, was) => {
  if (nowActive && !was) {
    void stats.loadCloc()
  }
})

onMounted(() => {
  if (props.active) {
    void stats.loadCloc()
  }
})
</script>

<style scoped>
.cloc-stats-panel {
  height: 100%;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  background: var(--bg-primary, #fff);
}

/* ── Panel body scrolls under the host's tab bar ── */
.cloc-body {
  flex: 1;
  overflow-y: auto;
  padding: var(--panel-body-pad, var(--space-5, 10px));
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  min-height: 0;
}

/* Shared card/totals/table primitives live in assets/stats-panel.css (global). */
.cloc-totals {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(calc(100 * var(--dp)), 1fr));
  gap: var(--space-4);
  min-width: 0;
}
.cloc-chart {
  width: 100%;
  height: calc(260 * var(--dp));
}

.stats-th-sortable {
  cursor: pointer;
  user-select: none;
}
</style>
