/** Minimal shape needed from a git change row; structurally matches GitFile. */
export interface TreeFile {
  path: string
  type: string
  staged?: boolean
}

export interface FileTreeNode {
  /** Full repo-relative path of this node (dirs have no trailing slash). */
  path: string
  /** Bare name shown in the UI (last path segment). */
  name: string
  /** True for directory nodes. */
  isDir: boolean
  /** Number of changed files under a directory (1 for a file node). */
  count: number
  /** Changed-file nodes directly under this directory (dirs only). */
  children: FileTreeNode[]
  /** The underlying change, present on file nodes only. */
  file?: TreeFile
}

/**
 * Build a nested directory tree from a flat git change list.
 *
 * Git's change list carries full repo-relative paths (`web/src/foo.ts`). The
 * tree UI folds the shared directory prefixes into nodes so the user can
 * collapse noise; directories are sorted before files, each group by name.
 *
 * A file may appear twice — once staged and once unstaged (git status reports
 * the same path in both columns). Both instances are kept as distinct children
 * so their badges stay accurate; callers pass one list per group when they
 * want them separated.
 */
export function buildFilePathTree(files: TreeFile[]): FileTreeNode[] {
  const roots: FileTreeNode[] = []
  const dirIndex = new Map<string, FileTreeNode>()

  function ensureDir(fullPath: string, name: string): FileTreeNode {
    const existing = dirIndex.get(fullPath)
    if (existing) return existing
    const node: FileTreeNode = {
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
    const leafName = parts[parts.length - 1]
    const leaf: FileTreeNode = {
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
  function computeCount(node: FileTreeNode): number {
    if (!node.isDir) return node.count
    node.count = node.children.reduce((sum, child) => sum + computeCount(child), 0)
    return node.count
  }
  roots.forEach(computeCount)

  function sortNodes(nodes: FileTreeNode[]) {
    nodes.sort((a, b) => {
      if (a.isDir !== b.isDir) return a.isDir ? -1 : 1
      return a.name.localeCompare(b.name)
    })
    nodes.forEach(n => sortNodes(n.children))
  }
  sortNodes(roots)

  return roots
}

/**
 * Whether a directory node starts collapsed under the "deep folders folded"
 * policy: top-level directories are open, deeper ones start closed.
 */
export function isDirCollapsedByDefault(depth: number): boolean {
  return depth >= 1
}
