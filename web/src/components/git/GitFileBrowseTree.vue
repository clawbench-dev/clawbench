<template>
  <FileTreeView
    class="git-browse-tree"
    :nodes="treeNodes"
    prefix="gbt"
    variant="compact"
    :icon-size="14"
    :persist="false"
  >
    <template #leaf="{ node }">
      <button
        class="gbt-file"
        :class="{ selected: selectedPath === node.path }"
        :title="node.path"
        @click="$emit('select', node.path)"
      >
        <FileIcon :path="node.path" :size="14" />
        <span class="gbt-file-name">{{ node.name }}</span>
      </button>
    </template>
  </FileTreeView>
</template>

<script setup>
import { computed } from 'vue'
import FileTreeView from '@/components/file/FileTreeView.vue'
import FileIcon from '@/components/common/FileIcon.vue'
import { buildFilePathTree } from '@/utils/fileTree'

defineOptions({ name: 'GitFileBrowseTree' })

const props = defineProps({
  /** Flat file list: [{ rel, size }]. Folded into a tree here; the shared
   *  skeleton owns recursion, expansion and row geometry. */
  files: { type: Array, default: null },
  selectedPath: { type: String, default: '' },
})

defineEmits(['select'])

const treeNodes = computed(() =>
  buildFilePathTree((props.files || [])
    .filter(f => f?.rel)
    .map(f => ({ path: f.rel, type: 'M' }))),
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
