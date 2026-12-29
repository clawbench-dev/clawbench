/**
 * Deterministic colour + label for a project tag in the global session list.
 *
 * The colour comes from a fixed palette keyed by a hash of the project's full
 * path, so the same project keeps the same colour across sessions/refreshes
 * while two different projects read as distinct colours (even when their
 * directory names match). The tag itself shows only the directory name.
 *
 * `current` marks the row's project as the one the user is currently in: the
 * tag then switches from a tinted background to a solid one (white label), so
 * it stands out by fill alone — no extra "current" wording.
 */
const PROJECT_PALETTE = [
  '#2563eb',
  '#7c3aed',
  '#db2777',
  '#dc2626',
  '#ea580c',
  '#d97706',
  '#16a34a',
  '#0d9488',
  '#0891b2',
  '#4f46e5',
]

function hashPath(path: string): number {
  let hash = 0
  for (let i = 0; i < path.length; i++) {
    hash = (hash * 31 + path.charCodeAt(i)) | 0
  }
  return Math.abs(hash)
}

/** Inline style for a project tag (tinted background + readable foreground). */
export function projectTagStyle(path: string, current = false): Record<string, string> {
  const color = PROJECT_PALETTE[hashPath(path) % PROJECT_PALETTE.length]
  if (current) {
    return {
      color: '#fff',
      background: color,
      borderColor: color,
    }
  }
  return {
    color,
    background: `${color}1f`,
    borderColor: `${color}47`,
  }
}
