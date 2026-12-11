import { ref, type Ref } from 'vue'
import { joinPath } from '@/utils/path'

/**
 * One node of a lazily-loaded file tree.
 *
 * Unlike `buildFilePathTree` (which folds a full path list at once), a lazy
 * tree only knows a directory's contents AFTER that directory is expanded.
 * Directories therefore start `loaded: false` with empty `children`; expanding
 * one fetches just its direct children (one `/api/dir` call) instead of pulling
 * the whole project tree up front.
 */
export interface LazyTreeNode {
  /** Path relative to the tree root (the directory the tree was opened at). */
  path: string
  /** Bare name shown in the row. */
  name: string
  isDir: boolean
  children: LazyTreeNode[]
  /** Directories only: children have been fetched. Files start `true`. */
  loaded: boolean
  /** Directories only: a fetch is in flight. */
  loading: boolean
  /** Present on file nodes. */
  file?: { path: string; size?: number; type?: string }
}

/** Noise directories that never help browsing and can make a tree huge. */
const PRUNED_DIRS = new Set(['node_modules', '.git', 'dist', 'coverage', '.clawbench-web'])

function pruneName(name: string, showHidden: boolean): boolean {
  if (PRUNED_DIRS.has(name)) return true
  if (!showHidden && name.startsWith('.')) return true
  return false
}

interface DirItem {
  name?: string
  type?: string
  size?: number
}

export interface LazyFileTree {
  roots: Ref<LazyTreeNode[]>
  loading: Ref<boolean>
  error: Ref<string>
  /** Load the first level under `rootDir` (relative to the project root). */
  loadRoot: (rootDir: string) => Promise<void>
  /** Fetch a directory's direct children once (no-op if already loaded). */
  ensureLoaded: (node: LazyTreeNode) => Promise<void>
  clear: () => void
}

/**
 * Lazy, directory-at-a-time file tree loader.
 *
 * `ensureLoaded` is idempotent and re-entrant-safe: a second expand while a
 * fetch is in flight is ignored (the first fills `children`). A failed fetch
 * leaves the node unloaded so collapsing then expanding retries it.
 */
export function useLazyFileTree(showHidden: Ref<boolean>): LazyFileTree {
  const roots = ref<LazyTreeNode[]>([]) as Ref<LazyTreeNode[]>
  const loading = ref(false)
  const error = ref('')
  let rootDir = ''
  let requestSeq = 0

  async function fetchLevel(dirPath: string, basePath: string): Promise<LazyTreeNode[]> {
    const resp = await fetch('/api/dir?path=' + encodeURIComponent(dirPath))
    if (!resp.ok) throw new Error('list failed')
    const data = await resp.json()
    const items: DirItem[] = Array.isArray(data.items) ? data.items : []
    const out: LazyTreeNode[] = []
    for (const it of items) {
      const name = it?.name
      if (!name || pruneName(name, showHidden.value)) continue
      const isDir = it.type === 'dir'
      const path = basePath ? joinPath(basePath, name) : name
      out.push({
        path,
        name,
        isDir,
        children: [],
        loaded: !isDir,
        loading: false,
        file: isDir ? undefined : { path, size: it.size, type: it.type },
      })
    }
    return out
  }

  async function loadRoot(dir: string): Promise<void> {
    const seq = ++requestSeq
    rootDir = dir || ''
    loading.value = true
    error.value = ''
    roots.value = []
    try {
      const nodes = await fetchLevel(rootDir, '')
      if (seq !== requestSeq) return
      roots.value = nodes
    } catch {
      if (seq === requestSeq) error.value = 'loadError'
    } finally {
      if (seq === requestSeq) loading.value = false
    }
  }

  async function ensureLoaded(node: LazyTreeNode): Promise<void> {
    // Only directories explicitly marked unloaded (lazy nodes) are fetched.
    // `loaded === undefined` marks a non-lazy tree (e.g. git change list) and
    // is left alone.
    if (!node.isDir || node.loaded !== false || node.loading) return
    node.loading = true
    try {
      const abs = rootDir ? joinPath(rootDir, node.path) : node.path
      node.children = await fetchLevel(abs, node.path)
      node.loaded = true
    } catch {
      // Leave unloaded; collapsing then expanding retries the fetch.
    } finally {
      node.loading = false
    }
  }

  function clear(): void {
    requestSeq++
    roots.value = []
    loading.value = false
    error.value = ''
    rootDir = ''
  }

  return { roots, loading, error, loadRoot, ensureLoaded, clear }
}
