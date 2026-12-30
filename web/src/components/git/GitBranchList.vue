<template>
  <div class="git-branch-list" :class="{ collapsed, 'no-header': hideHeader }">
    <div v-if="!hideHeader" class="section-header" @click="toggleCollapse">
      <div class="section-left">
        <span class="section-title">{{ t('git.manage.branches') }}</span>
        <span v-if="branches.length > 0" class="section-count count-badge">{{ branches.length }}</span>
        <span v-if="stashCount > 0" class="stash-badge">📦 {{ stashCount }}</span>
      </div>
      <ChevronDown v-if="!collapsed" :size="16" class="section-chevron" />
      <ChevronRight v-else :size="16" class="section-chevron" />
    </div>
    <div v-if="hideHeader || !collapsed" class="section-body">
      <div v-if="loading && branches.length === 0" class="section-skeleton">
        <PanelSkeleton variant="list" :rows="4" :meta="true" :label="t('common.loading')" />
      </div>
      <div v-else-if="error" class="section-error">
        <span>{{ t('git.manage.loadError') }}</span>
        <button class="retry-btn" @click="$emit('retry')">{{ t('git.manage.retry') }}</button>
      </div>
      <EmptyState
        v-else-if="branches.length === 0"
        :icon="GitBranch"
        :title="t('git.manage.noBranches')"
        :desc="t('git.manage.noBranchesDesc')"
      />
      <template v-else>
        <GitBranchRow
          v-for="b in sortedBranches"
          :key="b.name"
          :branch="b"
          :disabled="checkoutInProgress"
          @switch="$emit('switch-branch', $event)"
          @delete="$emit('delete-branch', $event)"
        />
      </template>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, onMounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronDown, ChevronRight, GitBranch } from 'lucide-vue-next'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import GitBranchRow from './GitBranchRow.vue'
import { layoutEpoch, readPanelState, writePanelState } from '@/utils/panelState'
import '@/assets/git-lists.css'

const { t } = useI18n()

type BranchItem = Record<string, unknown> & { name: string }

const props = withDefaults(defineProps<{
  branches: BranchItem[]
  stashCount?: number
  loading?: boolean
  error?: boolean
  checkoutInProgress?: boolean
  initialCollapsed?: boolean
  hideHeader?: boolean
}>(), {
  branches: () => [],
  stashCount: 0,
  loading: false,
  error: false,
  checkoutInProgress: false,
  initialCollapsed: false,
  hideHeader: false,
})

defineEmits(['switch-branch', 'delete-branch', 'retry'])

const collapsed = ref(false)

/** `null` = the user has never chosen, so the component's own default applies. */
function loadCollapsed() {
  const stored = readPanelState<boolean | null>('gitBranchCollapsed')
  collapsed.value = stored === null ? props.initialCollapsed : stored
}

onMounted(loadCollapsed)
// Layout-memory scope / project root changed → the stored value now comes from
// a different key.
watch(layoutEpoch, loadCollapsed)

function toggleCollapse() {
  collapsed.value = !collapsed.value
  writePanelState('gitBranchCollapsed', collapsed.value)
}

const sortedBranches = computed(() => {
  return [...props.branches].sort((a, b) => {
    if (a.isDefault && !b.isDefault) return -1
    if (!a.isDefault && b.isDefault) return 1
    if (a.isCurrent && !b.isCurrent) return -1
    if (!a.isCurrent && b.isCurrent) return 1
    return a.name.localeCompare(b.name)
  })
})
</script>

<style scoped>
.git-branch-list {
  flex: 0 1 auto;
  min-height: 0;
  overflow: hidden;
  border-bottom: 1px solid var(--border-color, #dee2e6);
  /* Column flex so the body can take the pane height and centre the shared
     empty state; rows stay at the top because they do not grow. */
  display: flex;
  flex-direction: column;
}

.git-branch-list.no-header {
  border-bottom: none;
  flex: 1;
  overflow-y: auto;
}

/* Section header, count badge, skeleton base, error row and retry button are
   the shared list primitives — see assets/git-lists.css. */

.stash-badge {
  font-size: var(--font-size-xs);
  color: var(--text-muted, #999);
}

/* The branch list is the whole pane, so its body scrolls (the shared
   .section-body only lays it out as a column). */
.section-body {
  overflow-y: auto;
  -webkit-overflow-scrolling: touch;
}

/* 12dp is the row's inset (GitBranchRow). */
.section-skeleton {
  --panel-skeleton-inset: calc(12 * var(--dp));
}

</style>
