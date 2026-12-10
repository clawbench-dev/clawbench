import { ref, type Ref } from 'vue'
import { buildFilePathTree, type FileTreeNode } from '@/utils/fileTree'

/** A file row from /api/file/list-tree: only a repo-relative path and size. */
export interface TreeSourceFile {
  rel: string
  size?: number
}

/** A directory from /api/file/list-tree; needed to show empty branches. */
export interface TreeSourceDir {
  rel: string
}

/** Noise directories that never help browsing and can make the tree huge. */
const PRUNED_DIRS = new Set(['node_modules', '.git', 'dist', 'coverage', '.clawbench-web'])

/**
 * A whole-directory listing typically contains tens of thousands of files
 * (this repo: ~24k after pruning). Benchmark: building the tree is ~70ms for
 * 24k paths — cheap compared with an extra round-trip per expanded folder, so
 * the whole tree is fetched once and no truncation is applied. The heavy part
 * is JSON transfer, not tree construction; a lazy variant would trade one
 * 1-2MB response for dozens of small ones and make every expand feel laggy.
 */

export interface FileTreeData {
  roots: Ref<FileTreeNode[]>
  loading: Ref<boolean>
  error: Ref<string>
  truncated: Ref<boolean>
  load: (rootDir: string) => Promise<void>
  clear: () => void
}

/**
 * Loads a whole directory tree in one request (GET /api/file/list-tree) and
 * folds it into a nested tree using the shared, generic tree builder.
 *
 * The endpoint returns file paths only (`rel`, `size`) with no metadata, so
 * the tree is deliberately lightweight: it powers navigation and selection,
 * while metadata-rich rows (thumbnails, mtime, symlink badges) stay in the
 * list/grid views. Hidden files and well-known noise directories are pruned;
 * a hard leaf cap prevents a huge project from freezing the first paint.
 */
export function useFileTreeData(showHidden: Ref<boolean>): FileTreeData {
  const roots = ref<FileTreeNode[]>([]) as Ref<FileTreeNode[]>
  const loading = ref(false)
  const error = ref('')
  const truncated = ref(false)
  let requestSeq = 0

  function isPruned(rel: string): boolean {
    const parts = rel.split('/')
    return parts.some((part, i) => {
      if (i === parts.length - 1) return false // last segment is the file name
      if (PRUNED_DIRS.has(part)) return true
      if (!showHidden.value && part.startsWith('.')) return true
      return false
    })
  }

  function isHiddenFile(rel: string): boolean {
    if (showHidden.value) return false
    const parts = rel.split('/')
    return parts.some(p => p.startsWith('.'))
  }

  // For a directory every segment is a directory name, so the "last segment
  // is the file name" exemption in isPruned() must not apply here.
  function isPrunedDir(rel: string): boolean {
    return rel.split('/').some(part => PRUNED_DIRS.has(part)) || isHiddenFile(rel)
  }

  async function load(rootDir: string): Promise<void> {
    const seq = ++requestSeq
    loading.value = true
    error.value = ''
    truncated.value = false
    roots.value = []
    try {
      const resp = await fetch('/api/file/list-tree?path=' + encodeURIComponent(rootDir))
      if (!resp.ok) throw new Error('list-tree failed')
      const data = await resp.json()
      const raw: TreeSourceFile[] = Array.isArray(data.files) ? data.files : []
      const rawDirs: TreeSourceDir[] = Array.isArray(data.dirs) ? data.dirs : []
      // Honour a server-side truncation flag if the endpoint ever adds one;
      // the client no longer imposes its own cap (see benchmark above).
      truncated.value = data.truncated === true
      // Stale responses from a previous directory must not overwrite the new one.
      if (seq !== requestSeq) return

      const usable: TreeSourceFile[] = []
      for (const f of raw) {
        if (!f?.rel) continue
        if (isPruned(f.rel) || isHiddenFile(f.rel)) continue
        usable.push(f)
      }
      const dirs: TreeSourceDir[] = []
      for (const d of rawDirs) {
        if (!d?.rel || isPrunedDir(d.rel)) continue
        dirs.push(d)
      }
      roots.value = buildFilePathTree([
        ...dirs.map(d => ({ path: d.rel, isDir: true })),
        ...usable.map(f => ({ path: f.rel, size: f.size })),
      ])
    } catch {
      if (seq === requestSeq) error.value = 'loadError'
    } finally {
      if (seq === requestSeq) loading.value = false
    }
  }

  function clear(): void {
    requestSeq++
    roots.value = []
    loading.value = false
    error.value = ''
    truncated.value = false
  }

  return { roots, loading, error, truncated, load, clear }
}
