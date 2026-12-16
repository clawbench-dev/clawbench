/**
 * Shared file icon helpers.
 * Centralised here so file pickers, attachment lists, and meeting resources
 * all resolve thumbnails the same way.
 */

/** Build a thumbnail URL for an absolute file path. */
export function buildPathThumbUrl(path: string, width = 80): string {
  return `/api/fs/thumb?target=${encodeURIComponent(path)}&w=${width}`
}
