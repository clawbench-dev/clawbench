<template>
  <div class="git-browse-tree">
    <template v-for="(node, idx) in displayed" :key="`${node.path}-${idx}`">
      <div v-if="node.isDir" class="gbt-dir">
        <FileTreeDirRow
          :node="node"
          :depth="depth"
          :expanded="isExpanded(node, depth)"
          prefix="gbt"
          variant="compact"
          @toggle="toggle(node, depth)"
        />
        <GitFileBrowseTree
          v-if="isExpanded(node, depth)"
          :nodes="node.children"
          :depth="depth + 1"
          :selected-path="selectedPath"
          @select="(p) => $emit('select', p)"
        />
      </div>
      <button
        v-else
        class="gbt-file"
        :class="{ selected: selectedPath === node.path }"
        :style="{ paddingLeft: `calc(${depth * 14 + 28} * var(--dp))` }"
        :title="node.path"
        @click="$emit('select', node.path)"
      >
        <FileIcon :path="node.path" :size="14" />
        <span class="gbt-file-name">{{ node.name }}</span>
      </button>
    </template>
  </div>
</template>

<script setup>
import { computed } from 'vue'
import FileIcon from '@/components/common/FileIcon.vue'
import FileTreeDirRow from '@/components/common/FileTreeDirRow.vue'
import { useTreeExpansion } from '@/composables/useTreeExpansion'
import { buildFilePathTree, isDirCollapsedByDefault } from '@/utils/fileTree'

defineOptions({ name: 'GitFileBrowseTree' })

const props = defineProps({
  /** Flat file list (root instance): [{ rel, size }]. */
  files: { type: Array, default: null },
  /** Pre-built nodes (recursive instances). */
  nodes: { type: Array, default: null },
  depth: { type: Number, default: 0 },
  selectedPath: { type: String, default: '' },
})

defineEmits(['select'])

const rootNodes = computed(() =>
  buildFilePathTree((props.files || [])
    .filter(f => f?.rel)
    .map(f => ({ path: f.rel, type: 'M' }))),
)
const displayed = computed(() => props.nodes?.length ? props.nodes : rootNodes.value)

const { isExpanded, toggle } = useTreeExpansion(
  () => props.files,
  { isCollapsedByDefault: isDirCollapsedByDefault },
)
</script>

<style scoped>
.git-browse-tree { display: flex; flex-direction: column; }

/* Directory row geometry lives in the shared FileTreeDirRow.vue; `gbt-*`
   aliases are applied there. Only the compact file row stays local. */
.gbt-file {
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
  transition: background var(--duration-base);
}
@media (hover: hover) {
  .gbt-file:hover { background: var(--bg-secondary, #f8f9fa); }
}
.gbt-file.selected { background: var(--bg-tertiary, #e9ecef); }

.gbt-file-name {
  flex: 1; min-width: 0; font-size: var(--font-size-md);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
</style>
