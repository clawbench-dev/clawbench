/**
 * Generic path-to-tree primitives shared by every file tree in the app:
 * the git history change list AND the file manager's filesystem listing.
 *
 * A tree only needs `{ path }` on each leaf. Git callers additionally carry
 * `type`/`staged` (kept on the leaf via the optional generic fields) so
 * GitFileRow can render its status badge; filesystem callers just supply
 * paths and ignore those fields.
 */

export interface TreeFile {
  /** Full repo-relative path, e.g. `web/src/foo.ts`. */
  path: string
  /** Optional git status letter (A/M/D/R/U/?). Git-specific. */
  type?: string
  /** Optional staged flag. Git-specific. */
  staged?: boolean
  /** Directory-only entry (no file leaf); used for empty branches. */
  isDir?: boolean
  /** Any extra payload the caller wants to keep on the leaf. */
  [key: string]: unknown
}

export interface FileTreeNode<T extends TreeFile = TreeFile> {
  /** Full repo-relative path of this node (dirs have no trailing slash). */
  path: string
  /** Bare name shown in the UI (last path segment). */
  name: string
  /** True for directory nodes. */
  isDir: boolean
  /** Number of file leaves under a directory (1 for a file node). */
  count: number
  /** Child nodes directly under this directory. */
  children: FileTreeNode<T>[]
  /** The underlying item, present on file nodes only. */
  file?: T
}

/**
 * Build a nested directory tree from a flat list of paths.
 *
 * Full paths (`web/src/foo.ts`) are folded into directory nodes so the user
 * can collapse noise. Directories sort before files, each group by name.
 *
 * A path may appear twice (e.g. git's staged + unstaged rows). Both instances
 * are kept as distinct leaves so their badges stay accurate; callers pass one
 * list per group when they want them separated.
 */
export function buildFilePathTree<T extends TreeFile>(
  files: T[],
  /** Optional comparator for siblings; defaults to dirs-first then name. */
  compare?: (a: FileTreeNode<T>, b: FileTreeNode<T>) => number,
): FileTreeNode<T>[] {
  const roots: FileTreeNode<T>[] = []
  const dirIndex = new Map<string, FileTreeNode<T>>()

  function ensureDir(fullPath: string, name: string): FileTreeNode<T> {
    const existing = dirIndex.get(fullPath)
    if (existing) return existing
    const node: FileTreeNode<T> = {
      path: fullPath,
      name,
      isDir: true,
      count: 0,
      children: [],
    }
    dirIndex.set(fullPath, node)
    const slash = fullPath.lastIndexOf('/')
    if (slash < 0) {
      roots.push(node)
    } else {
      const parentPath = fullPath.slice(0, slash)
      const parentName = parentPath.slice(parentPath.lastIndexOf('/') + 1)
      ensureDir(parentPath, parentName).children.push(node)
    }
    return node
  }

  for (const file of files) {
    const parts = file.path.split('/').filter(Boolean)
    if (parts.length === 0) continue
    // A directory-only entry creates the branch even when it has no file
    // leaves, so an empty (or only-empty-subdirectories) folder stays visible.
    if (file.isDir) {
      ensureDir(parts.join('/'), parts[parts.length - 1])
      continue
    }
    const leafName = parts[parts.length - 1]
    const leaf: FileTreeNode<T> = {
      path: file.path,
      name: leafName,
      isDir: false,
      count: 1,
      children: [],
      file,
    }
    if (parts.length === 1) {
      roots.push(leaf)
    } else {
      const parent = ensureDir(
        parts.slice(0, -1).join('/'),
        parts[parts.length - 2],
      )
      parent.children.push(leaf)
    }
  }

  // count = number of file leaves under a directory. Increment every ancestor
  // by one per leaf so the badge matches what the user sees when expanding.
  function computeCount(node: FileTreeNode<T>): number {
    if (!node.isDir) return node.count
    node.count = node.children.reduce((sum, child) => sum + computeCount(child), 0)
    return node.count
  }
  roots.forEach(computeCount)

  const compareNodes = compare ?? ((a, b) => {
    if (a.isDir !== b.isDir) return a.isDir ? -1 : 1
    return a.name.localeCompare(b.name)
  })

  function sortNodes(nodes: FileTreeNode<T>[]) {
    nodes.sort(compareNodes)
    nodes.forEach(n => sortNodes(n.children))
  }
  sortNodes(roots)

  return roots
}

/**
 * Whether a directory node starts collapsed under the "deep folders folded"
 * policy: top-level directories are open, deeper ones start closed.
 */
/**
 * Every directory starts folded, regardless of depth. Users open the folders
 * they care about; nothing is expanded behind their back (this also keeps the
 * lazy tree from fetching child levels until the user actually asks).
 */
export function isDirCollapsedByDefault(_depth: number): boolean {
  return true
}

/** Horizontal step (in design px) applied for each nesting level. */
export const TREE_INDENT_STEP = 14

/**
 * Left padding for a tree row at `depth`, as a CSS `calc()` string. The
 * directory row, the leaf slot and every host derive their indent from this
 * one helper so the levels never drift apart.
 */
export function treeIndent(depth: number, extra = 0): string {
  return `calc(${depth * TREE_INDENT_STEP + extra} * var(--dp))`
}
