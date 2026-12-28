import { ref, type Ref } from 'vue'
import { joinPath } from '@/utils/path'
import { buildDirListUrl } from '@/utils/dirList'
import { appLog } from '@/utils/appLog'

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
  /** Last-modified timestamp, same shape the flat listing shows. Directories
   *  carry it too so a tree row can state when the folder changed. */
  modified?: string
  /** A zip/tar/rar/7z container. Kept on the NODE as well as `file` so the
   *  context menu can offer 解压 for an archive row in tree mode. */
  archive?: boolean
  /** Size in bytes, mirrored from `file.size` for nodes that carry their
   *  metadata on the node. */
  size?: number
  /** An entry inside an archive, not a file on disk. On the node for the same
   *  reason: it hides the mutating menu actions. */
  virtual?: boolean
  /** Present on file nodes. */
  file?: { path: string; size?: number; type?: string; modified?: string; archive?: boolean; virtual?: boolean }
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
  modified?: string
  /** A zip/tar/rar/7z listed as a browsable directory. */
  archive?: boolean
  /** An entry inside an archive, not a file on disk. */
  virtual?: boolean
}

/** One node of the bulk `/api/dir/tree` response (children inlined). */
interface TreeItem extends DirItem {
  children?: TreeItem[]
}

export interface BulkTreeResult {
  /** The whole subtree, every directory already `loaded`. */
  nodes: LazyTreeNode[]
  /** Entries counted (files + directories, after pruning). */
  count: number
  /** True when the server stopped at `max` — the tree is bigger than that. */
  truncated: boolean
}

export interface LazyFileTree {
  roots: Ref<LazyTreeNode[]>
  loading: Ref<boolean>
  error: Ref<string>
  /** Load the first level under `rootDir` (relative to the project root). */
  loadRoot: (rootDir: string) => Promise<void>
  /** Fetch a directory's direct children once (no-op if already loaded). */
  ensureLoaded: (node: LazyTreeNode) => Promise<void>
  /** Resolves when the in-flight (or last) root load finishes. Lets callers
   *  (e.g. reveal) wait for the first level before resolving ancestor paths. */
  whenReady: () => Promise<void>
  /** Monotonic id bumped on every root load / clear. Long-running bulk loads
   *  (expand-all) compare against it to abort when the tree was swapped. */
  currentEpoch: () => number
  /** Whole subtree in one request. Returns `truncated` when it exceeds `max`. */
  fetchFullTree: (max: number) => Promise<BulkTreeResult>
  /** Swap the roots for a fully loaded tree (expand-all's one-shot load). */
  replaceRoots: (nodes: LazyTreeNode[]) => void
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
  let epoch = 0
  let rootTask: Promise<void> = Promise.resolve()

  function currentEpoch(): number {
    return epoch
  }

  function whenReady(): Promise<void> {
    return rootTask
  }

  async function fetchLevel(dirPath: string, basePath: string): Promise<LazyTreeNode[]> {
    // Same endpoint selection as the flat list view (see utils/dirList.ts):
    // an ABSOLUTE path is a project-external directory and must go through
    // /api/projects, which /api/dir refuses (it only resolves inside the
    // project root and answers 400/403 for anything else). Tree mode used to
    // always hit /api/dir, so browsing outside the project loaded fine in
    // list mode and failed in tree mode.
    const resp = await fetch(buildDirListUrl(dirPath))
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
        modified: it.modified,
        archive: it.archive,
        size: it.size,
        virtual: it.virtual,
        file: isDir ? undefined : { path, size: it.size, type: it.type, modified: it.modified, archive: it.archive, virtual: it.virtual },
      })
    }
    return out
  }

  function loadRoot(dir: string): Promise<void> {
    const seq = ++requestSeq
    epoch++
    rootDir = dir || ''
    loading.value = true
    error.value = ''
    roots.value = []
    rootTask = (async () => {
      try {
        const nodes = await fetchLevel(rootDir, '')
        if (seq !== requestSeq) return
        roots.value = nodes
      } catch (e) {
        if (seq === requestSeq) {
          error.value = 'loadError'
          appLog.w('lazyTree', 'load root failed', e)
        }
      } finally {
        if (seq === requestSeq) loading.value = false
      }
    })()
    return rootTask
  }

  // One in-flight fetch per node, shared by every caller. Returning early
  // while `loading` was true made bulk callers (expand-all) believe the folder
  // was ready and walk on, so the late children appeared already collapsed.
  const inflight = new WeakMap<LazyTreeNode, Promise<void>>()

  async function ensureLoaded(node: LazyTreeNode): Promise<void> {
    // Only directories explicitly marked unloaded (lazy nodes) are fetched.
    // `loaded === undefined` marks a non-lazy tree (e.g. git change list) and
    // is left alone.
    if (!node.isDir || node.loaded !== false) return
    const pending = inflight.get(node)
    if (pending) return pending
    node.loading = true
    const task = (async () => {
      try {
        const abs = rootDir ? joinPath(rootDir, node.path) : node.path
        node.children = await fetchLevel(abs, node.path)
        node.loaded = true
      } catch (e) {
        // Leave unloaded; collapsing then expanding retries the fetch.
        appLog.w('lazyTree', `load children failed: ${node.path}`, e)
      } finally {
        node.loading = false
        inflight.delete(node)
      }
    })()
    inflight.set(node, task)
    return task
  }

  function toNodes(items: TreeItem[], base: string): LazyTreeNode[] {
    const out: LazyTreeNode[] = []
    for (const it of items || []) {
      const name = it?.name
      if (!name) continue
      const isDir = it.type === 'dir'
      const path = base ? joinPath(base, name) : name
      out.push({
        path,
        name,
        isDir,
        children: isDir ? toNodes(it.children || [], path) : [],
        // The bulk endpoint already delivered the whole subtree.
        loaded: true,
        loading: false,
        modified: it.modified,
        archive: it.archive,
        size: it.size,
        virtual: it.virtual,
        file: isDir ? undefined : { path, size: it.size, type: it.type, modified: it.modified, archive: it.archive, virtual: it.virtual },
      })
    }
    return out
  }

  async function fetchFullTree(max: number): Promise<BulkTreeResult> {
    const query = `path=${encodeURIComponent(rootDir)}&max=${max}&hidden=${showHidden.value ? 1 : 0}`
    const resp = await fetch('/api/dir/tree?' + query)
    if (!resp.ok) throw new Error('tree fetch failed')
    const data = await resp.json()
    return {
      nodes: toNodes(Array.isArray(data.items) ? data.items : [], ''),
      count: typeof data.count === 'number' ? data.count : 0,
      truncated: data.truncated === true,
    }
  }

  function replaceRoots(nodes: LazyTreeNode[]): void {
    roots.value = nodes
  }

  function clear(): void {
    requestSeq++
    epoch++
    roots.value = []
    loading.value = false
    error.value = ''
    rootDir = ''
  }

  return { roots, loading, error, loadRoot, ensureLoaded, whenReady, currentEpoch, fetchFullTree, replaceRoots, clear }
}
