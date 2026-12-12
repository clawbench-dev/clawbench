<template>
  <FileTreeView
    class="git-file-tree"
    :nodes="treeNodes"
    prefix="gft"
    :icon-size="14"
    :persist="false"
    :default-expanded="true"
  >
    <!-- File node: render the SAME row component as flat mode so the icon,
         badge, font sizes and spacing cannot drift between the two views.
         Indent comes from the shared tree skeleton's leaf slot. -->
    <template #leaf="{ node }">
      <GitFileRow
        :file="node.file"
        :file-type-label="fileTypeLabel"
        :badge-class="badgeClass"
        :selected-path="selectedPath"
        :display-name="node.name"
        :show-dir="false"
        @select="(f) => $emit('select', f)"
      />
    </template>
  </FileTreeView>
</template>

<script setup>
import { computed } from 'vue'
import FileTreeView from '@/components/file/FileTreeView.vue'
import GitFileRow from './GitFileRow.vue'
import { buildFilePathTree } from '@/utils/fileTree'

defineOptions({ name: 'GitFileTree' })

const props = defineProps({
  /** Flat git change list — folded into a tree once, then handed to the
   *  shared skeleton, which owns recursion, expansion and row geometry. */
  files: { type: Array, default: null },
  /** Currently selected file path — highlighted in split view. */
  selectedPath: { type: String, default: '' },
  fileTypeLabel: { type: Function, required: true },
  badgeClass: { type: Function, required: true },
})

defineEmits(['select'])

const treeNodes = computed(() => buildFilePathTree(props.files || []))
</script>

<style scoped>
.git-file-tree {
  display: flex;
  flex-direction: column;
}
</style>
