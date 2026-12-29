/**
 * Deterministic colour + label for a project tag in the global session list.
 *
 * The colour comes from a fixed palette keyed by a hash of the project path, so
 * the same project keeps the same colour across sessions/refreshes while two
 * different projects read as distinct colours. Projects whose basename collides
 * with another project's get their abbreviated path appended to the label so
 * the tag is still unambiguous.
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
export function projectTagStyle(path: string): Record<string, string> {
  const color = PROJECT_PALETTE[hashPath(path) % PROJECT_PALETTE.length]
  return {
    color,
    background: `${color}1f`,
    borderColor: `${color}47`,
  }
}

/**
 * Labels for project tags: `name` normally, or `name · ~/path` when another
 * project shares the same basename. Returns a map keyed by project path.
 */
export function projectTagLabels(sessions: Array<{ projectPath?: string; projectName?: string; projectDisplayPath?: string }>): Map<string, string> {
  const pathsByName = new Map<string, Set<string>>()
  for (const s of sessions) {
    if (!s.projectPath || !s.projectName) continue
    let set = pathsByName.get(s.projectName)
    if (!set) { set = new Set(); pathsByName.set(s.projectName, set) }
    set.add(s.projectPath)
  }
  const labels = new Map<string, string>()
  for (const s of sessions) {
    if (!s.projectPath) continue
    const dup = (pathsByName.get(s.projectName || '')?.size || 0) > 1
    labels.set(
      s.projectPath,
      dup && s.projectDisplayPath ? `${s.projectName} · ${s.projectDisplayPath}` : (s.projectName || s.projectPath),
    )
  }
  return labels
}
