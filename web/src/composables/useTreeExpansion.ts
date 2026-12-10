import { reactive, watch, type Ref } from 'vue'

/**
 * Shared directory-expansion state for file trees.
 *
 * Both the git history tree and the file manager tree need the same thing:
 * a per-path open/closed map, top-level open and deeper folders folded, and a
 * reset when the underlying file list is swapped (e.g. drilling into another
 * commit). Keeping it here means the two trees cannot drift in behavior.
 */
export function useTreeExpansion(
  /** The flat file/entry list; changing it resets expansion to defaults. */
  source: Ref<readonly unknown[]> | (() => unknown),
  options: {
    /** Whether a directory at `depth` starts folded. Defaults to the shared policy. */
    isCollapsedByDefault?: (depth: number) => boolean
    /** Optional persistence: read/write the set of expanded paths. */
    storage?: {
      read: () => string[]
      write: (paths: string[]) => void
    }
  } = {},
) {
  const isCollapsed = options.isCollapsedByDefault ?? (() => false)
  const storage = options.storage
  // Seed from persisted paths when available; a fresh visit starts empty and
  // falls back to the injected per-depth policy.
  const expanded = reactive(new Map<string, boolean>(
    storage ? storage.read().map(p => [p, true]) : [],
  ))

  function isExpanded(node: { path: string }, depth: number): boolean {
    if (!expanded.has(node.path)) expanded.set(node.path, !isCollapsed(depth))
    return expanded.get(node.path)!
  }

  function toggle(node: { path: string }, depth: number): void {
    expanded.set(node.path, !isExpanded(node, depth))
    persist()
  }

  function reset(): void {
    // A data swap re-folds to defaults. Persisted paths are kept as the seed
    // so a refresh or directory switch restores what the user had open.
    expanded.clear()
    if (storage) for (const p of storage.read()) expanded.set(p, true)
  }

  function expandAll(nodes: { path: string; isDir?: boolean; children: unknown[] }[]): void {
    for (const n of nodes) {
      // Only directories can be expanded; storing file paths as "open" would
      // pollute the persisted set without affecting rendering.
      if (n.isDir) expanded.set(n.path, true)
      expandAll((n.children || []) as { path: string; isDir?: boolean; children: unknown[] }[])
    }
    persist()
  }

  function collapseAll(): void {
    expanded.clear()
    persist()
  }

  function persist(): void {
    if (!storage) return
    // The map is the single source of truth for its scope. Writing the exact
    // set of open paths (instead of merging with whatever is already stored)
    // is what makes "collapse all" stick across refreshes and data swaps.
    storage.write([...expanded.entries()].filter(([, v]) => v).map(([p]) => p))
  }

  /** Open the given paths (used by reveal commands) and persist the result. */
  function reveal(paths: string[]): void {
    for (const p of paths) expanded.set(p, true)
    persist()
  }

  // A data swap should re-fold to defaults. Watching a getter keeps the
  // composable agnostic of the caller's reactive shape.
  watch(source, reset)

  return { expanded, isExpanded, toggle, reset, expandAll, collapseAll, reveal, persist }
}
