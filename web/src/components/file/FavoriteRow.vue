<template>
  <button
    type="button"
    class="fav-row"
    data-menu-item="fav-go"
    :data-fav-path="path"
    :data-fav-type="type"
    :title="path"
    @click="$emit('go')"
  >
    <!-- Same glyph language as the recent-files list (FileIcon picks by
         extension), so the two tabs read as one list of files rather than two
         different widgets. -->
    <FileIcon :path="path" :is-dir="type === 'dir'" :size="16" class="fav-row-icon" />
    <span class="fav-row-text">
      <span class="fav-row-name">{{ label }}</span>
      <!-- Full path under the name: two files can share a name across
           folders, and the path is what tells them apart. -->
      <span class="fav-row-path">{{ path }}</span>
    </span>
    <span
      v-if="removable"
      class="fav-row-remove"
      role="button"
      data-menu-item="fav-remove"
      :title="t('file.favorite.remove')"
      @click.stop="$emit('remove')"
    >
      <X :size="13" />
    </span>
  </button>
</template>

<script setup lang="ts">
/**
 * One bookmark row, shared by the favorites dialog and the empty-directory
 * shortcut list. Extracted rather than copied: the two surfaces must stay
 * identical (same icon rule, same path line, same remove affordance), and a
 * second hand-written copy is how they would drift.
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { X } from 'lucide-vue-next'
import FileIcon from '@/components/common/FileIcon.vue'
import { favoriteLabel, type FavoriteType } from '@/utils/fileManager'

const props = withDefaults(defineProps<{
  path: string
  type: FavoriteType
  /** Show the trailing × (hover on pointer devices, always on touch). */
  removable?: boolean
}>(), { removable: true })

defineEmits<{ go: []; remove: [] }>()

const { t } = useI18n()
const label = computed(() => favoriteLabel(props.path))
</script>

<style scoped>
.fav-row {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  width: 100%;
  padding: var(--space-3) var(--space-4);
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-primary);
  text-align: left;
  cursor: pointer;
  font: inherit;
}

@media (hover: hover) {
  .fav-row:hover {
    background: var(--bg-tertiary);
  }
}

.fav-row-icon {
  flex-shrink: 0;
  color: var(--text-muted);
}

.fav-row-text {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 1px;
}

.fav-row-name,
.fav-row-path {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.fav-row-name {
  font-size: var(--font-size-md);
}

.fav-row-path {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

/* Removal stays in the row: it is the only destructive action, and a separate
   "edit" mode would double the clicks. Hidden until hover on pointer devices
   (the row itself is the primary action); always shown on touch. */
.fav-row-remove {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(24 * var(--dp));
  height: calc(24 * var(--dp));
  border-radius: var(--radius-xs);
  color: var(--text-muted);
  flex-shrink: 0;
  opacity: 0;
  transition: opacity var(--duration-base), background var(--duration-base);
}

.fav-row:hover .fav-row-remove,
.fav-row-remove:focus-visible {
  opacity: 1;
}

@media (hover: hover) {
  .fav-row-remove:hover {
    background: var(--bg-secondary);
    color: var(--text-primary);
  }
}

@media (hover: none) {
  .fav-row-remove {
    opacity: 1;
  }
}
</style>
