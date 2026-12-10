<template>
  <div class="git-browse-tree">
    <template v-for="node in displayed" :key="node.path">
      <div v-if="node.isDir" class="gbt-dir">
        <button
          class="gbt-dir-row"
          :style="{ paddingLeft: `calc(${depth * 14 + 14} * var(--dp))` }"
          :aria-expanded="isExpanded(node)"
          @click="toggle(node)"
        >
          <ChevronRight class="gbt-chevron" :class="{ expanded: isExpanded(node) }" :size="14" />
          <Folder :size="14" class="gbt-dir-icon" />
          <span class="gbt-dir-name" :title="node.path">{{ node.name }}</span>
          <span class="gbt-dir-count">{{ node.count }}</span>
        </button>
        <GitFileBrowseTree
          v-if="isExpanded(node)"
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
import { computed, reactive } from 'vue'
import { ChevronRight, Folder } from 'lucide-vue-next'
import FileIcon from '@/components/common/FileIcon.vue'
import { buildFilePathTree, isDirCollapsedByDefault } from '@/utils/gitFileTree'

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
  buildFilePathTree((props.files || []).map(f => ({ path: f.rel, type: 'M' }))),
)
const displayed = computed(() => props.nodes?.length ? props.nodes : rootNodes.value)

const expanded = reactive(new Map())
function isExpanded(node) {
  if (!expanded.has(node.path)) expanded.set(node.path, !isDirCollapsedByDefault(props.depth))
  return expanded.get(node.path)
}
function toggle(node) { expanded.set(node.path, !isExpanded(node)) }
</script>

<style scoped>
.git-browse-tree { display: flex; flex-direction: column; }

.gbt-dir-row,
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
  .gbt-dir-row:hover, .gbt-file:hover { background: var(--bg-secondary, #f8f9fa); }
}
.gbt-file.selected { background: var(--bg-tertiary, #e9ecef); }

.gbt-chevron { flex-shrink: 0; color: var(--text-muted, #999); transition: transform var(--duration-base); }
.gbt-chevron.expanded { transform: rotate(90deg); }
.gbt-dir-icon { flex-shrink: 0; color: var(--text-muted, #999); }
.gbt-dir-name, .gbt-file-name {
  flex: 1; min-width: 0; font-size: var(--font-size-md);
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.gbt-dir-count {
  flex-shrink: 0; font-size: var(--font-size-2xs); color: var(--text-muted, #999);
  background: var(--bg-tertiary, #f0f0f0); border-radius: var(--radius-xs);
  padding: var(--space-1) calc(5 * var(--dp));
}
</style>
