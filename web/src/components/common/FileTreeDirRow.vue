<template>
  <div
    class="file-tree-dir-row file-item"
    :class="[
      `file-tree-dir-row--${variant}`,
      prefix && `${prefix}-dir-row`,
      { 'drag-target': isDropTarget },
    ]"
    role="button"
    tabindex="0"
    :style="{ paddingLeft: treeIndent(depth, TREE_INDENT_STEP) }"
    :aria-expanded="expanded"
    :data-action="'dir'"
    :data-path="nodePath || node.path"
    :draggable="draggable"
    @dragstart="$emit('dragstart', $event)"
    @click="onClick"
    @keydown.enter.prevent="onClick"
    @keydown.space.prevent="onClick"
  >
    <ChevronRight
      class="ftdr-chevron"
      :class="[prefix && `${prefix}-chevron`, { expanded }]"
      :size="14"
    />
    <FileIcon
      class="ftdr-dir-icon"
      :class="prefix && `${prefix}-dir-icon`"
      :path="node.name"
      :is-dir="true"
      :is-dir-open="expanded"
      :size="iconSize"
    />
    <span class="ftdr-dir-name" :class="prefix && `${prefix}-dir-name`" :title="node.path">{{ node.name }}</span>
    <span v-if="node.count != null" class="ftdr-dir-count" :class="prefix && `${prefix}-dir-count`">{{ node.count }}</span>
    <slot name="trailing" />
  </div>
</template>

<script setup>
import { ChevronRight } from 'lucide-vue-next'
import FileIcon from '@/components/common/FileIcon.vue'
import { TREE_INDENT_STEP, treeIndent } from '@/utils/fileTree'

/**
 * The directory row of a file tree, shared by the git history trees and the
 * file manager tree. Geometry matches GitFileRow (same height, gap, font and
 * border) so directories and files read as one list.
 *
 * `variant` picks the host's row density: `default` has a bottom border and
 * 36dp min-height (change list), `compact` drops them (browse picker).
 * `prefix` re-exposes the host's historic class names (e.g. `gft` -> .gft-dir-name)
 * so existing tests and scoped styles keep working after the extraction.
 * File rows stay host-specific — only this directory chrome is common.
 *
 * The root is a `div` with role="button", not a real `<button>`: hosts put
 * their own per-row controls in the `trailing` slot (the file manager's
 * bookmark star), and interactive content inside a button is invalid. Click
 * and Enter/Space keep the button behaviour.
 *
 * The folder glyph is the SAME material icon the list/grid views use
 * (FileIcon with isDir), sized to match the host's file rows, so a folder
 * looks identical whether it appears flat or inside a tree. It is keyed by
 * the folder NAME (not the full path): the material-icon manifest maps folder
 * names (`android`, `src`, `api`, …) to bespoke glyphs, so a nested folder
 * must be looked up by its basename or it falls back to the generic folder.
 */
defineProps({
  node: { type: Object, required: true },
  depth: { type: Number, default: 0 },
  expanded: { type: Boolean, default: false },
  variant: { type: String, default: 'default' },
  prefix: { type: String, default: '' },
  /** Folder glyph size — must match the host's file-row icon size. */
  iconSize: { type: Number, default: 14 },
  /** Full path for drop-target identity (tree nodes are relative to rootDir). */
  nodePath: { type: String, default: '' },
  /** Whether this directory is the current internal-move drop target. */
  isDropTarget: { type: Boolean, default: false },
  /** Allow dragging a directory itself as a move source. */
  draggable: { type: Boolean, default: false },
})

const emit = defineEmits(['toggle', 'dragstart'])

// A double-click would otherwise fire two click events and toggle the folder
// open then closed again, making the double-click look like a no-op. Ignore
// the second click of a double-click sequence (detail >= 2).
function onClick(e) {
  // The row doubles as a drop target (`.file-item` + data-action=dir), so it
  // must not let click bubble to the host's item handler — that would select
  // the directory and navigate into it instead of just expanding in place.
  e.stopPropagation()
  if (e.detail > 1) return
  emit('toggle')
}
</script>

<style scoped>
.file-tree-dir-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  width: 100%;
  padding-top: calc(9 * var(--dp));
  padding-bottom: calc(9 * var(--dp));
  padding-right: calc(14 * var(--dp));
  border: none;
  background: transparent;
  cursor: pointer;
  text-align: left;
  color: var(--text-primary, #212529);
  font-size: var(--font-size-md);
  font-family: inherit;
  transition: background var(--duration-base);
  /* A big expanded tree is thousands of rows; without this the browser lays
     out and paints every one of them on each scroll and each expansion.
     `auto <size>` remembers the real height once a row has been painted, so
     the scrollbar and scrollIntoView stay honest for rows never shown yet. */
  content-visibility: auto;
  contain-intrinsic-size: auto calc(36 * var(--dp));
}

.file-tree-dir-row--default {
  min-height: calc(36 * var(--dp));
  border-bottom: 1px solid var(--border-color, #dee2e6);
}

@media (hover: hover) {
  .file-tree-dir-row:hover {
    background: var(--bg-secondary, #f8f9fa);
  }
}

.file-tree-dir-row:active {
  background: var(--bg-tertiary, #e9ecef);
}

.ftdr-chevron {
  flex-shrink: 0;
  color: var(--text-muted, #999);
  transition: transform var(--duration-base);
}

.ftdr-chevron.expanded {
  transform: rotate(90deg);
}

.ftdr-dir-icon {
  flex-shrink: 0;
  color: var(--text-muted, #999);
}

.ftdr-dir-name {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-md);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.ftdr-dir-count {
  flex-shrink: 0;
  font-size: var(--font-size-2xs);
  color: var(--text-muted, #999);
  background: var(--bg-tertiary, #f0f0f0);
  border-radius: var(--radius-xs);
  padding: var(--space-1) calc(5 * var(--dp));
}
</style>
