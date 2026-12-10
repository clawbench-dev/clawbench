/**
 * Backwards-compatible shim. The tree primitives are generic (git was only
 * one consumer) and now live in `@/utils/fileTree`. The file manager reuses
 * the very same builder; keeping this re-export means existing git imports
 * and tests need no changes.
 */
export {
  buildFilePathTree,
  isDirCollapsedByDefault,
  type TreeFile,
  type FileTreeNode,
} from './fileTree'
