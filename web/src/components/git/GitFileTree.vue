<template>
  <div class="git-file-tree">
    <template v-for="(node, idx) in displayed" :key="`${node.path}-${idx}${node.file?.staged ? '-s' : ''}`">
      <!-- Directory node: shared chrome, host-specific alias classes keep
           existing selectors and scoped styles working after extraction. -->
      <div v-if="node.isDir" class="gft-dir">
        <FileTreeDirRow
          :node="node"
          :depth="depth"
          :expanded="isExpanded(node, depth)"
          prefix="gft"
          @toggle="toggle(node, depth)"
        />
        <GitFileTree
          v-if="isExpanded(node, depth)"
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
import { computed } from 'vue'
import FileTreeDirRow from '@/components/common/FileTreeDirRow.vue'
import GitFileRow from './GitFileRow.vue'
import { useTreeExpansion } from '@/composables/useTreeExpansion'
import { buildFilePathTree, isDirCollapsedByDefault } from '@/utils/fileTree'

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

// Shared expansion state: top-level open, deeper folders folded, and re-fold
// to defaults whenever the file list is swapped (drilling into another commit).
const { isExpanded, toggle } = useTreeExpansion(
  () => props.files,
  { isCollapsedByDefault: isDirCollapsedByDefault },
)
</script>

<style scoped>
.git-file-tree {
  display: flex;
  flex-direction: column;
}
/* Directory row geometry now lives in the shared FileTreeDirRow.vue; the
   `gft-*` alias classes are applied there so this host needs no overrides. */
</style>
