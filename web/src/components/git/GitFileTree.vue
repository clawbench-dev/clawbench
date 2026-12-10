<template>
  <div class="git-file-tree">
    <template v-for="node in displayed" :key="node.path + (node.file?.staged ? '-s' : '')">
      <!-- Directory node -->
      <div v-if="node.isDir" class="gft-dir">
        <button
          class="gft-dir-row"
          :style="{ paddingLeft: `calc(${depth * 14 + 14} * var(--dp))` }"
          :aria-expanded="isExpanded(node)"
          @click="toggle(node)"
        >
          <ChevronRight
            class="gft-chevron"
            :class="{ expanded: isExpanded(node) }"
            :size="14"
          />
          <Folder :size="14" class="gft-dir-icon" />
          <span class="gft-dir-name" :title="node.path">{{ node.name }}</span>
          <span class="gft-dir-count">{{ node.count }}</span>
        </button>
        <GitFileTree
          v-if="isExpanded(node)"
          :nodes="node.children"
          :depth="depth + 1"
          :selected-path="selectedPath"
          :file-type-label="fileTypeLabel"
          :badge-class="badgeClass"
          @select="(f) => $emit('select', f)"
        />
      </div>
      <!-- File node: render the SAME row component as flat mode so the icon,
           badge, font sizes and spacing cannot drift between the two views.
           Only the left indent (depth) is tree-specific. -->
      <GitFileRow
        v-else
        :file="node.file"
        :file-type-label="fileTypeLabel"
        :badge-class="badgeClass"
        :selected-path="selectedPath"
        :display-name="node.name"
        :show-dir="false"
        :style="{ paddingLeft: `calc(${depth * 14 + 28} * var(--dp))` }"
        @select="(f) => $emit('select', f)"
      />
    </template>
  </div>
</template>

<script setup>
import { computed, reactive, watch } from 'vue'
import { ChevronRight, Folder } from 'lucide-vue-next'
import GitFileRow from './GitFileRow.vue'
import { buildFilePathTree, isDirCollapsedByDefault } from '@/utils/gitFileTree'

defineOptions({ name: 'GitFileTree' })

const props = defineProps({
  /** Flat git change list (root instance) — converted to a tree once here. */
  files: { type: Array, default: null },
  /** Pre-built nodes (recursive instances) — takes precedence over `files`. */
  nodes: { type: Array, default: null },
  depth: { type: Number, default: 0 },
  /** Currently selected file path — highlighted in split view. */
  selectedPath: { type: String, default: '' },
  fileTypeLabel: { type: Function, required: true },
  badgeClass: { type: Function, required: true },
})

defineEmits(['select'])

// Build once at the root; recursion passes `nodes` directly so directories
// are never re-fed into buildFilePathTree as if they were file paths.
const rootNodes = computed(() => buildFilePathTree(props.files || []))
const displayed = computed(() => props.nodes?.length ? props.nodes : rootNodes.value)

// Directory expansion state keyed by full path. Top-level starts open, deeper
// directories start folded (isDirCollapsedByDefault). A collapsed state change
// is local UI state and survives data refreshes while the path exists.
const expanded = reactive(new Map())

function isExpanded(node) {
  if (!expanded.has(node.path)) {
    expanded.set(node.path, !isDirCollapsedByDefault(props.depth))
  }
  return expanded.get(node.path)
}

function toggle(node) {
  expanded.set(node.path, !isExpanded(node))
}

// A file list swap (drilling into another commit) should re-fold to defaults.
watch(() => props.files, () => expanded.clear())
</script>

<style scoped>
.git-file-tree {
  display: flex;
  flex-direction: column;
}

/* Directory rows mirror the shared GitFileRow geometry (same height, gap,
   font and border) so dirs and files read as one list. File-row internals live
   entirely in GitFileRow.vue — both tree and flat modes render that component. */
.gft-dir-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  width: 100%;
  min-height: calc(36 * var(--dp));
  padding-top: calc(9 * var(--dp));
  padding-bottom: calc(9 * var(--dp));
  padding-right: calc(14 * var(--dp));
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
  .gft-dir-row:hover {
    background: var(--bg-secondary, #f8f9fa);
  }
}

.gft-dir-row:active {
  background: var(--bg-tertiary, #e9ecef);
}

.gft-chevron {
  flex-shrink: 0;
  color: var(--text-muted, #999);
  transition: transform var(--duration-base);
}

.gft-chevron.expanded {
  transform: rotate(90deg);
}

.gft-dir-icon {
  flex-shrink: 0;
  color: var(--text-muted, #999);
}

.gft-dir-name {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-md);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.gft-dir-count {
  flex-shrink: 0;
  font-size: var(--font-size-2xs);
  color: var(--text-muted, #999);
  background: var(--bg-tertiary, #f0f0f0);
  border-radius: var(--radius-xs);
  padding: var(--space-1) calc(5 * var(--dp));
}

</style>
