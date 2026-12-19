<template>
  <div class="git-breadcrumb" data-horizontal-scroll="true" @wheel="onHorizontalWheel">
    <!-- Root crumb: the project history's dock label, or 文件历史 in the file
         drawer. The glyph is the section's own dock icon, so the drill-down
         header still reads as the git tab. -->
    <span
      class="git-crumb"
      :class="{ current: currentView === 'commits' }"
      @click="currentView !== 'commits' && $emit('navigate', 'commits')"
    >
      <span class="panel-header-icon" aria-hidden="true"><GitBranch :size="16" /></span>
      <span>{{ mode === 'file' ? t('git.breadcrumb.fileHistory') : t('git.history.projectHistory') }}</span>
    </span>

    <!-- Manage crumb -->
    <template v-if="currentView === 'manage'">
      <span class="git-crumb-sep">›</span>
      <span class="git-crumb current">{{ t('git.manage.title') }}</span>
    </template>

    <!-- Commit crumb (shown when a commit is selected) -->
    <template v-if="selectedCommit">
      <span class="git-crumb-sep">›</span>
      <span
        class="git-crumb"
        :class="{ current: currentView === 'files' || (mode === 'file' && currentView === 'diff') }"
        @click="canNavigateCommit && $emit('navigate', commitTarget)"
      >{{ commitLabel }}</span>
    </template>

    <!-- File crumb (project mode only, in diff view) -->
    <template v-if="selectedFilePath && mode === 'project' && currentView === 'diff'">
      <span class="git-crumb-sep">›</span>
      <span class="git-crumb current">{{ fileName }}</span>
      <button class="git-file-open-btn" @click.stop="$emit('open-file', selectedFilePath)" :title="t('git.breadcrumb.openFile')" v-html="FILE_OPEN_ICON_SVG"></button>
    </template>
  </div>
</template>

<script setup>
import { computed } from 'vue'
import { GitBranch } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import { baseName } from '@/utils/path.ts'
import { FILE_OPEN_ICON_SVG } from '@/composables/useFilePathAnnotation.ts'
import { onHorizontalWheel } from '@/utils/horizontalWheelScroll'
const { t } = useI18n()

const props = defineProps({
  mode: { type: String, default: 'project' },
  currentView: { type: String, default: 'commits' },
  selectedCommit: Object,
  selectedFilePath: String,
})

defineEmits(['navigate', 'open-file'])

const commitLabel = computed(() => {
  if (!props.selectedCommit) return ''
  if (props.selectedCommit.isWT) return t('git.breadcrumb.workingTree')
  return props.selectedCommit.sha.slice(0, 7)
})

const fileName = computed(() => {
  if (!props.selectedFilePath) return ''
  return baseName(props.selectedFilePath)
})

// In project mode: can navigate back to files from diff
// In file mode: can navigate back to commits from diff
const canNavigateCommit = computed(() => {
  if (props.mode === 'project') return props.currentView === 'diff'
  return props.currentView === 'diff'
})

const commitTarget = computed(() => {
  return props.mode === 'project' ? 'files' : 'commits'
})
</script>

<style scoped>
.git-breadcrumb {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  overflow-x: auto;
  font-size: var(--font-size-md);
  color: var(--text-muted, #999);
  scrollbar-width: none;
  flex: 1;
  min-width: 0;
}
.git-breadcrumb::-webkit-scrollbar {
  display: none;
}
.git-crumb {
  display: inline-flex;
  align-items: center;
  gap: var(--space-3);
  padding: calc(3 * var(--dp)) var(--space-3);
  border-radius: var(--radius-xs);
  cursor: pointer;
  white-space: nowrap;
  transition: background var(--duration-base);
}
.git-crumb.current {
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary, #1a1a1a);
  cursor: default;
}
@media (hover: hover) {
  .git-crumb:hover {
    background: var(--bg-secondary, #e0e0e0);
    color: var(--accent-color, #4a90d9);
  }
  .git-crumb.current:hover {
    background: none;
    color: var(--text-primary, #1a1a1a);
  }
}
.git-crumb-sep {
  color: var(--text-muted, #999);
  font-size: var(--font-size-xs);
}
.git-file-open-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(18 * var(--dp));
  height: calc(18 * var(--dp));
  border-radius: 50%;
  border: none;
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
  padding: 0;
  line-height: 1;
  opacity: var(--opacity-muted);
  transition: opacity var(--duration-base), color var(--duration-base), background var(--duration-base);
  outline: none;
  flex-shrink: 0;
}
@media (hover: hover) {
  .git-file-open-btn:hover {
    opacity: 1;
    color: var(--accent-color, #4a90d9);
    background: var(--bg-secondary, #e0e0e0);
  }
}
.git-file-open-btn svg {
  display: block;
}
</style>
