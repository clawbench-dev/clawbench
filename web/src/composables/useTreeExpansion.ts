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

  /**
   * Open every directory, except the ones the caller lists in `skip`.
   *
   * The skip set carries the folders that are deliberately left folded (a
   * directory with thousands of entries would blow the page up when rendered),
   * so the host can tell "open everything" apart from "open everything except
   * the unmanageable bits".
   */
  function expandAll(
    nodes: { path: string; isDir?: boolean; children: unknown[] }[],
    skip?: Set<string>,
  ): void {
    for (const n of nodes) {
      // Only directories can be expanded; storing file paths as "open" would
      // pollute the persisted set without affecting rendering.
      if (n.isDir) {
        if (skip?.has(n.path)) continue
        expanded.set(n.path, true)
      }
      expandAll((n.children || []) as { path: string; isDir?: boolean; children: unknown[] }[], skip)
    }
    persist()
  }

  function collapseAll(nodes?: { path: string; isDir?: boolean; children: unknown[] }[]): void {
    // Collapse must record an explicit CLOSED state for the directories the
    // host knows about. Only clearing the map makes every row fall back to its
    // default — and for search trees that default is "open", so the button
    // looked dead there.
    if (!nodes) {
      expanded.clear()
      persist()
      return
    }
    expanded.clear()
    for (const dir of dirPaths(nodes)) expanded.set(dir, false)
    persist()
  }

  function dirPaths(
    nodes: { path: string; isDir?: boolean; children: unknown[] }[],
    out: string[] = [],
  ): string[] {
    for (const n of nodes) {
      if (!n.isDir) continue
      out.push(n.path)
      dirPaths((n.children || []) as { path: string; isDir?: boolean; children: unknown[] }[], out)
    }
    return out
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
