<template>
  <div class="file-tree-view">
    <template v-for="(node, idx) in sortedNodes" :key="`${node.path}#${idx}`">
      <div v-if="node.isDir" class="ftv-dir" :class="prefix && `${prefix}-dir`">
        <FileTreeDirRow
          :node="node"
          :node-path="leafPath(node)"
          :depth="depth"
          :expanded="isExpanded(node, depth)"
          :prefix="prefix"
          :variant="variant"
          :icon-size="iconSize"
          :is-drop-target="dropTargetPath === leafPath(node)"
          :draggable="draggable"
          @dragstart="$emit('dragstart', { node, path: leafPath(node) }, $event)"
          @toggle="toggle(node, depth)"
        >
          <template #trailing>
            <slot name="dir-trailing" :node="node" :path="leafPath(node)" :depth="depth" />
          </template>
        </FileTreeDirRow>
        <FileTreeView
          v-if="isExpanded(node, depth)"
          :nodes="node.children"
          :depth="depth + 1"
          :root-dir="rootDir"
          :prefix="prefix"
          :variant="variant"
          :icon-size="iconSize"
          :persist="persist"
          :load-children="loadChildren"
          :drop-target-path="dropTargetPath"
          :draggable="draggable"
          :sort-field="sortField"
          :sort-dir="sortDir"
          :search-mode="searchMode"
          @dragstart="(payload, ev) => $emit('dragstart', payload, ev)"
          @dir-focus="(path) => $emit('dir-focus', path)"
        >
          <template #leaf="slotProps">
            <slot name="leaf" v-bind="slotProps" />
          </template>
          <template #dir-trailing="slotProps">
            <slot name="dir-trailing" v-bind="slotProps" />
          </template>
        </FileTreeView>
      </div>
      <div
        v-else
        class="ftv-leaf-slot"
        :style="{ paddingLeft: treeIndent(depth, TREE_INDENT_STEP) }"
      >
        <slot name="leaf" :node="node" :path="leafPath(node)" :depth="depth" />
      </div>
    </template>
  </div>
</template>

<script setup>
import { computed, inject, onMounted, provide, ref, watch, watchEffect } from 'vue'
import FileTreeDirRow from '@/components/common/FileTreeDirRow.vue'
import { useTreeExpansion } from '@/composables/useTreeExpansion'
import { readPanelState, writePanelState } from '@/utils/panelState'
import { isDirCollapsedByDefault, TREE_INDENT_STEP, treeIndent } from '@/utils/fileTree'
import { joinPath } from '@/utils/path'

defineOptions({ name: 'FileTreeView' })

const props = defineProps({
  /** Pre-built tree nodes (see useLazyFileTree / buildFilePathTree). */
  nodes: { type: Array, required: true },
  depth: { type: Number, default: 0 },
  /** The directory the tree was loaded from, used to build leaf paths. */
  rootDir: { type: String, default: '' },
  /** Host-specific alias class prefix (e.g. `gft` -> .gft-dir-name). */
  prefix: { type: String, default: 'ftv' },
  /** Row density: `default` (bordered) or `compact` (browse picker). */
  variant: { type: String, default: 'default' },
  /** Folder glyph size — must match the host's file-row icon size. */
  iconSize: { type: Number, default: 14 },
  /** Persist expansion state to panel storage (file manager) or keep it
   *  in-memory only (git trees, whose roots share the default scope). */
  persist: { type: Boolean, default: true },
  /** Default expansion policy override: true opens every folder up front.
   *  For trees whose whole content is already known and small (a commit's
   *  change list); the file manager stays folded per isDirCollapsedByDefault. */
  defaultExpanded: { type: Boolean, default: false },
  /** Optional lazy loader: called with a directory node the first time it is
   *  expanded, so its children can be fetched on demand. Omit for trees whose
   *  nodes are already fully built (git change list, search results). */
  loadChildren: { type: Function, default: null },
  /** Currently hovered drop target (full path) for internal move drags. */
  dropTargetPath: { type: String, default: '' },
  /** Whether directory rows are draggable (wide screen only). */
  draggable: { type: Boolean, default: false },
  /** Toolbar sort applied to sibling nodes within each directory. */
  sortField: { type: String, default: '' },
  sortDir: { type: String, default: 'asc' },
  /** Search results use a separate persistence scope from browsed directories. */
  searchMode: { type: Boolean, default: false },
})

const emit = defineEmits(['dragstart', 'dir-focus', 'expansion-change'])

// Sort siblings without mutating the shared tree (mutating would change the
// nodes prop identity and re-trigger expansion reset). Directories always
// float to the top; time sort is unavailable because list-tree has no mtime.
const sortedNodes = computed(() => {
  if (!props.sortField || props.sortField === 'time') return props.nodes
  const dir = props.sortDir === 'desc' ? -1 : 1
  const copy = [...props.nodes]
  copy.sort((a, b) => {
    if (a.isDir !== b.isDir) return a.isDir ? -1 : 1
    let cmp
    if (props.sortField === 'size') {
      // Some nodes carry their size on the node itself rather than on `file`.
      cmp = (a.file?.size ?? a.size ?? 0) - (b.file?.size ?? b.size ?? 0)
      if (cmp === 0) cmp = a.name.localeCompare(b.name)
    } else if (props.sortField === 'type') {
      const ea = a.name.includes('.') ? a.name.split('.').pop().toLowerCase() : ''
      const eb = b.name.includes('.') ? b.name.split('.').pop().toLowerCase() : ''
      cmp = ea < eb ? -1 : ea > eb ? 1 : a.name.localeCompare(b.name)
    } else {
      cmp = a.name.localeCompare(b.name)
    }
    return cmp * dir
  })
  return copy
})

// Node paths in the tree are relative to rootDir; the host's row actions need
// the same absolute/project path shape the list view uses.
function leafPath(node) {
  return joinPath(props.rootDir || '', node.path || '')
}

// Recursive instances share ONE expansion map. The previous per-instance maps
// made collapse-all/expand-all impossible to persist and let a later writer
// undo an earlier one. The root owns the map, storage and command handling;
// children just read/toggle through the injected API.
const injectedExpansion = inject('fileTreeExpansion', null)
const isRootTree = !injectedExpansion
let expansion
if (isRootTree) {
  // Computed (not a setup-time snapshot): rootDir changes when the user
  // navigates, and search swaps in a different root with its own scope.
  const scopeKey = computed(() =>
    props.searchMode ? '__search__/' : (props.rootDir ? `${props.rootDir}/` : ''),
  )
  expansion = useTreeExpansion(
    () => props.nodes,
    {
      // Browsed trees fold every folder. Search results and small, fully-known
      // trees (a commit's change list) open fully — collapsing search results
      // hides the matches, and folding a handful of changed files is just noise.
      isCollapsedByDefault: (depth) =>
        props.searchMode || props.defaultExpanded ? false : isDirCollapsedByDefault(depth),
      // Git trees pass persist=false: they share the default scope with the
      // file manager's root tree, so writing here would clobber its state.
      ...(props.persist
        ? {
            storage: {
              read: () => (readPanelState('fileTreeExpanded') || [])
                .filter(p => p.startsWith(scopeKey.value))
                .map(p => p.slice(scopeKey.value.length)),
              write: (paths) => {
                const others = (readPanelState('fileTreeExpanded') || [])
                  .filter(p => !p.startsWith(scopeKey.value))
                writePanelState('fileTreeExpanded', [
                  ...others,
                  ...paths.map(p => scopeKey.value + p),
                ])
              },
            },
          }
        : {}),
    },
  )
  provide('fileTreeExpansion', expansion)
} else {
  expansion = injectedExpansion
}

const { expanded, isExpanded, toggle: expandToggle } = expansion

function toggle(node, depth) {
  const expanding = !isExpanded(node, depth)
  expandToggle(node, depth)
  // Directory rows deliberately stop the host's item-click handler so they
  // can expand in place; publish the focused directory for the breadcrumb.
  emit('dir-focus', leafPath(node))
  // Lazy tree: fetch this directory's children the first time it opens.
  // `loaded === false` marks a lazy node; non-lazy trees leave it undefined.
  if (expanding && props.loadChildren && node.isDir && node.loaded === false) {
    props.loadChildren(node)
  }
}

// A directory that STARTS expanded (top level) never goes through `toggle`, so
// its lazy children must be requested on render or it would stay empty forever.
// Deferred to a microtask so the fetch's synchronous `loading = true` does not
// re-enter this effect while it is running.
watchEffect(() => {
  if (!props.loadChildren) return
  const pending = props.nodes.filter(
    n => n.isDir && n.loaded === false && !n.loading && isExpanded(n, props.depth),
  )
  if (pending.length) queueMicrotask(() => pending.forEach(n => props.loadChildren(n)))
})

if (isRootTree) {
  // Keep the stored scope aligned with the directory the tree now represents.
  watch(() => props.rootDir, () => expansion.reset())

  const treeCommand = inject('fileTreeCommand', ref(null))
  watch(treeCommand, cmd => {
    if (!cmd) return
    if (cmd.type === 'collapse') expansion.collapseAll(props.nodes)
    else if (cmd.type === 'expand') expansion.expandAll(props.nodes)
    else if (cmd.type === 'reveal') expansion.reveal(cmd.paths || [])
  })

  /**
   * Every directory open? Short-circuits on the first closed folder: the naive
   * "collect every path, then every()" walked the whole tree on every expansion
   * change, and the tree can be thousands of rows.
   */
  function dirsAllOpen(nodes) {
    let any = false
    const walk = (list) => {
      for (const n of list || []) {
        if (!n.isDir) continue
        any = true
        if (expanded.get(n.path) !== true) return false
        if (!walk(n.children)) return false
      }
      return true
    }
    // Evaluate the walk BEFORE reading `any` — it is set inside the walk.
    const open = walk(nodes)
    return { any, open }
  }
  const allDirsExpanded = computed(() => {
    const { any, open } = dirsAllOpen(props.nodes)
    return any && open
  })
  watch(allDirsExpanded, v => emit('expansion-change', v))
  onMounted(() => emit('expansion-change', allDirsExpanded.value))
}
</script>

<style scoped>
.file-tree-view {
  display: flex;
  flex-direction: column;
}
.ftv-leaf-slot {
  min-width: 0;
}
</style>
