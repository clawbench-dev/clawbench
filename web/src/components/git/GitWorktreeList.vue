<template>
  <div class="git-worktree-list" :class="{ collapsed, 'no-header': hideHeader }">
    <div v-if="!hideHeader" class="section-header" @click="toggleCollapse">
      <div class="section-left">
        <span class="section-title">{{ t('git.manage.worktrees') }}</span>
        <span v-if="worktrees.length > 0" class="section-count count-badge">{{ worktrees.length }}</span>
      </div>
      <ChevronDown v-if="!collapsed" :size="16" class="section-chevron" />
      <ChevronRight v-else :size="16" class="section-chevron" />
    </div>
    <div v-if="hideHeader || !collapsed" class="section-body">
      <div v-if="loading && worktrees.length === 0" class="section-skeleton">
        <PanelSkeleton variant="list" :rows="3" :meta="true" :label="t('common.loading')" />
      </div>
      <div v-else-if="error" class="section-error section-error--flush">
        <span>{{ t('git.manage.loadError') }}</span>
        <button class="retry-btn" @click="$emit('retry')">{{ t('git.manage.retry') }}</button>
      </div>
      <EmptyState
        v-else-if="worktrees.length === 0"
        :icon="GitFork"
        :title="t('git.manage.noWorktrees')"
        :desc="t('git.manage.noWorktreesDesc')"
      />
      <div v-else class="wt-list-body">
        <GitWorktreeCard
          v-for="wt in worktrees"
          :key="wt.path"
          :worktree="wt"
          @switch="$emit('switch-worktree', $event)"
          @delete="$emit('delete-worktree', $event)"
        />
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, onMounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronDown, ChevronRight, GitFork } from 'lucide-vue-next'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import GitWorktreeCard from './GitWorktreeCard.vue'
import { layoutEpoch, readPanelState, writePanelState } from '@/utils/panelState'
import '@/assets/git-lists.css'

const { t } = useI18n()

const props = withDefaults(defineProps<{
  worktrees: Array<Record<string, unknown> & { path: string }>
  loading?: boolean
  error?: boolean
  initialCollapsed?: boolean
  hideHeader?: boolean
}>(), {
  worktrees: () => [],
  loading: false,
  error: false,
  initialCollapsed: false,
  hideHeader: false,
})

defineEmits(['switch-worktree', 'delete-worktree', 'retry'])

const collapsed = ref(false)

/** `null` = the user has never chosen, so the component's own default applies. */
function loadCollapsed() {
  const stored = readPanelState<boolean | null>('gitWorktreeCollapsed')
  collapsed.value = stored === null ? props.initialCollapsed : stored
}

onMounted(loadCollapsed)
// Layout-memory scope / project root changed → the stored value now comes from
// a different key.
watch(layoutEpoch, loadCollapsed)

function toggleCollapse() {
  collapsed.value = !collapsed.value
  writePanelState('gitWorktreeCollapsed', collapsed.value)
}
</script>

<style scoped>
.git-worktree-list {
  flex: 1;
  min-height: 0;
  border-bottom: 1px solid var(--border-color, #dee2e6);
  overflow-y: auto;
  -webkit-overflow-scrolling: touch;
  /* Column flex so the body can take the pane height and centre the shared
     empty state. */
  display: flex;
  flex-direction: column;
}

.git-worktree-list.no-header {
  border-bottom: none;
}

/* Section header, count badge, skeleton base, error row and retry button are
   the shared list primitives — see assets/git-lists.css. */

/* 12dp is the row card's inset (GitWorktreeCard). */
.section-skeleton {
  --panel-skeleton-inset: calc(12 * var(--dp));
}

.wt-list-body {
  display: flex;
  flex-direction: column;
}

</style>
