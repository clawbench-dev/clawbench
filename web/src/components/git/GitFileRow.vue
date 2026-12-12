<template>
  <div
    class="git-file-row gft-file"
    :class="{
      'is-selected': !!selectedPath && file.path === selectedPath,
    }"
    :title="file.path"
    @click="$emit('select', file)"
  >
    <span class="gfr-icon">
      <Plus v-if="file.type === 'A'" :size="14" :stroke-width="2.5" />
      <Minus v-else-if="file.type === 'D'" :size="14" :stroke-width="2.5" />
      <FileIcon v-else :path="file.path" :size="14" />
    </span>
    <span class="git-file-type-badge" :class="badgeClass(file)">{{ fileTypeLabel(file.type, file.staged) }}</span>
    <span class="gfr-info git-file-info">
      <span class="gfr-name git-file-name">{{ displayName || parts.name }}</span>
      <span v-if="showDir && displayDir" class="gfr-dir git-file-dir">{{ displayDir }}</span>
    </span>
  </div>
</template>

<script setup>
import { computed } from 'vue'
import { Plus, Minus } from 'lucide-vue-next'
import FileIcon from '@/components/common/FileIcon.vue'
import { splitGitFilePath } from '@/utils/gitFileHistory'

/**
 * One row in the changed-file list, shared by BOTH the tree and flat modes so
 * the icon, badge, font sizes and spacing are identical in either view.
 * The host supplies label/badge functions (they need i18n) and, for the tree,
 * a pre-split display name; flat mode falls back to splitting the full path.
 */
const props = defineProps({
  file: { type: Object, required: true },
  fileTypeLabel: { type: Function, required: true },
  badgeClass: { type: Function, required: true },
  selectedPath: { type: String, default: '' },
  /** Tree nodes already carry just the leaf name; flat rows show name + dir. */
  displayName: { type: String, default: '' },
  showDir: { type: Boolean, default: true },
})

defineEmits(['select'])

const parts = computed(() => splitGitFilePath(props.file.path || ''))
const displayDir = computed(() => parts.value.dir)
</script>

<style scoped>
/* Every dimension here is the single source of truth for BOTH the tree and
   flat file lists. Geometry uses --dp and text uses --font-size-* tokens so
   the rows scale with the UI (see docs/spec/client/design-guide.md). */
.git-file-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  width: 100%;
  min-height: calc(36 * var(--dp));
  padding: calc(9 * var(--dp)) calc(14 * var(--dp));
  border: none;
  border-bottom: 1px solid var(--border-color, #dee2e6);
  background: transparent;
  cursor: pointer;
  text-align: left;
  color: var(--text-primary, #212529);
  font-size: var(--font-size-md);
  transition: background var(--duration-base);
}

@media (hover: hover) {
  .git-file-row:hover {
    background: var(--bg-secondary, #f8f9fa);
  }
}

.git-file-row:active {
  background: var(--bg-tertiary, #e9ecef);
}

.gfr-icon {
  flex-shrink: 0;
  width: calc(18 * var(--dp));
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--text-muted, #999);
}

.git-file-type-badge {
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-bold);
  padding: var(--space-1) calc(5 * var(--dp));
  border-radius: var(--radius-xs);
  flex-shrink: 0;
  letter-spacing: 0.02em;
}

.badge-A { background: color-mix(in srgb, var(--color-green, #16a34a) 15%, transparent); color: var(--color-green, #16a34a); }
.badge-M { background: color-mix(in srgb, var(--color-yellow, #a16207) 15%, transparent); color: var(--color-yellow, #a16207); }
.badge-D { background: color-mix(in srgb, var(--color-red, #dc2626) 15%, transparent); color: var(--color-red, #dc2626); }
.badge-R { background: color-mix(in srgb, var(--color-purple, #7c3aed) 15%, transparent); color: var(--color-purple, #7c3aed); }
.badge-U { background: var(--bg-tertiary, #f0f0f0); color: var(--text-muted, #999); }
.badge-staged { border: 1px solid var(--accent-color, #4a90d9); }

.git-file-row.is-selected {
  background: color-mix(in srgb, var(--accent-color, #4a90d9) 12%, transparent);
  box-shadow: inset calc(2 * var(--dp)) 0 0 var(--accent-color, #4a90d9);
}

.gfr-info {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 1px;
}

.gfr-name {
  color: var(--text-primary, #212529);
  font-size: var(--font-size-md);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.gfr-dir {
  color: var(--text-muted, #999);
  font-size: var(--font-size-xs);
  opacity: var(--opacity-hover);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
