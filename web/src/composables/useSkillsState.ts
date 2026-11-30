import { ref, computed } from 'vue'
import { appLog } from '@/utils/appLog'
import { REF_TOKEN_END_RE } from '@/utils/completionMatch.ts'

const TAG = 'SkillsState'

/** One discovered skill, as reported by GET /api/skills. */
export interface SkillRow {
  name: string
  description: string
  path: string
  source_kind: 'own' | 'project' | 'user' | 'git' | 'other'
  source_label: string
  agent_id?: string
  /**
   * AI backend IDs whose native directory holds this skill (e.g. ['claude']).
   * `agent_id` is an AGENT id (a custom agent's id may differ from its backend),
   * so the UI renders these instead — one icon+name chip per backend. Empty for
   * non-native sources (user dir, git repo, shared dir), which keep their label.
   */
  backends?: string[]
  /** Frontmatter name disagrees with the directory name (spec violation). */
  name_mismatch?: boolean
  /**
   * SKILL.md path of the same-named skill that actually wins, when this row is
   * not the winner. The listing shows every copy; only one of them is what
   * `#name` resolves to.
   */
  shadowed_by?: string
  /**
   * The skill lives in the cross-tool shared directory (.agents/skills). Such a
   * skill is "generic": it belongs to no single agent, and the server reports it
   * as own/other depending on who is asking, so the UI must not name an agent.
   * The server also omits `agent_id` for these.
   */
  shared?: boolean
}

/**
 * A directory that looks like a skill (it contains SKILL.md) but could not be
 * loaded. `reason` is a stable code; the UI localizes it.
 */
export interface SkippedRow {
  path: string
  reason: 'invalid_frontmatter' | 'missing_name' | 'missing_description' | 'unreadable' | string
}

/** One configured git skill source. */
export interface RepoRow {
  url: string
  slug: string
  has_token: boolean
  last_error?: string
}

/**
 * One row of the skill-directory list: the path plus its scope. `projectOnly`
 * true means the entry lives in `skills.project_dirs` (this project only);
 * false means it is a global entry in `skills.dirs`.
 */
export interface SkillDirRow {
  dir: string
  projectOnly: boolean
}
// ── Module-level singleton ──
//
// The skills page renders the settings card and the discovered-skills card as
// two sibling components (they are deliberately separate cards), but they read
// the SAME GET /api/skills response. Keeping the fetch and the refs here means:
//   - one request per refresh instead of one per card,
//   - a sync triggered in the settings card updates the list card too (a
//     per-component fetch would leave the list stale until the page reopened).
// Mirrors the server default (skills.enabled defaults to false — auto-injection
// is opt-in). Overwritten by loadSkills() with the server's actual value; this
// only avoids showing "on" for the instant before the first load resolves.
const enabled = ref(false)
/**
 * Whether the session project's `.agents/skills` are injected automatically.
 * Off by default: those skills come from the working tree, which may be a
 * repository the user never read.
 */
const projectAutoInject = ref(false)
/** Canonical names the user switched off (automatic injection only). */
const disabled = ref<string[]>([])
const dirs = ref<string[]>([])
/**
 * Skill directories scoped to the CURRENT project. Kept apart from `dirs` for
 * the same reason as `projectRepos`: they are written through their own
 * endpoint (which scopes by the project cookie) and mean nothing without a
 * project.
 */
const projectDirs = ref<string[]>([])
/** Global git sources: visible to every project. */
const repos = ref<RepoRow[]>([])
/**
 * Git sources scoped to the CURRENT project. Kept apart from `repos` because
 * they are written through their own endpoint (which scopes by project cookie)
 * and are meaningless without a selected project.
 */
const projectRepos = ref<RepoRow[]>([])
/** Id of the project the response is scoped to; 0 = no project selected. */
const projectID = ref(0)
const projectPath = ref('')
const skills = ref<SkillRow[]>([])
const skipped = ref<SkippedRow[]>([])
const lastSyncAt = ref(0)
const refreshing = ref(false)
// Pure-local rescan (no git IO) — separate from `refreshing` so the two buttons
// in the two cards spin independently.
const rescanning = ref(false)
// Per-project sync. Separate from `refreshing` so the global card's button does
// not spin while a project sync runs (and vice versa).
const projectRefreshing = ref(false)
// Sync (the button lives in the git-repos card, so its error belongs there).
const syncError = ref('')
// Project sync errors stay in the project section: a failure on one project's
// remote must not appear under the global list.
const projectSyncError = ref('')
const loaded = ref(false)

// Per-card error state. These used to be one shared `error` ref, but the cards
// persist different keys (skills.dirs vs skills.repos) — a validation failure in
// one must not paint an error inside the other.
const dirsError = ref('')
const reposError = ref('')
const dirsSaving = ref(false)
const reposSaving = ref(false)
const projectReposError = ref('')
const projectReposSaving = ref(false)
const projectDirsError = ref('')
const projectDirsSaving = ref(false)
/** When the list was last loaded, for the `#` menu's staleness check. */
let loadedAt = 0
/**
 * How long a `#` menu list is considered fresh. The server rescans a changed
 * source directory on its own (directory stamps), so re-fetching is cheap; the
 * window only avoids a request per keystroke.
 */
const SKILLS_CACHE_TTL_MS = 30_000

/**
 * Canonical skill name — the identity the backend compares (lowercased, one
 * leading "/" stripped). Mirrors model.CanonicalSkillName; used for the
 * disabled list and for the `#` menu's dedupe key.
 */
export function canonicalSkillName(name: string): string {
  return name.trim().replace(/^\//, '').toLowerCase()
}

/**
 * Human-readable origin for a discovered skill.
 *
 * A shared (.agents/skills) skill is labelled "generic" rather than by agent:
 * the directory is read by several backends, so naming whichever one happens to
 * be installed would be misleading.
 */
export function skillSourceLabel(
  s: Pick<SkillRow, 'shared' | 'source_kind' | 'source_label' | 'agent_id'>,
  t: (key: string, named?: Record<string, unknown>) => string,
): string {
  if (s.shared) return t('settings.items.skillsSourceShared')
  switch (s.source_kind) {
    case 'own':
      return t('settings.items.skillsSourceOwn')
    case 'project':
      return t('settings.items.skillsSourceProject')
    case 'user':
      return t('settings.items.skillsSourceUser')
    case 'git':
      return t('settings.items.skillsSourceGit', { name: s.source_label })
    case 'other':
      // No agent id (a shared source, or a directory no agent declared) — fall
      // back to the server's label rather than rendering an empty "Agent ".
      return t('settings.items.skillsSourceOther', { agent: s.agent_id || s.source_label })
    default:
      return s.source_label
  }
}

/**
 * Load the skills state. `enabled` comes from the shared settings store so a
 * PATCH elsewhere is reflected here; the directories, repos and discovered
 * skills come from GET /api/skills, which reports RESOLVED directories
 * (including the default fallback).
 *
 * `enabledFallback` is passed in by the caller because the settings store is a
 * composable bound to the component, not module state.
 */
export async function loadSkills(enabledFallback: boolean): Promise<void> {
  try {
    enabled.value = enabledFallback
    const res = await fetch('/api/skills')
    if (!res.ok) return
    const data = await res.json()
    projectAutoInject.value = data?.project_auto_inject === true
    disabled.value = Array.isArray(data?.disabled) ? data.disabled.map(String) : []
    dirs.value = Array.isArray(data?.dirs) ? data.dirs : []
    projectDirs.value = Array.isArray(data?.project_dirs) ? data.project_dirs : []
    repos.value = Array.isArray(data?.repos) ? data.repos : []
    projectRepos.value = Array.isArray(data?.project_repos) ? data.project_repos : []
    projectID.value = Number(data?.project_id) || 0
    projectPath.value = typeof data?.project_path === 'string' ? data.project_path : ''
    skills.value = Array.isArray(data?.skills) ? data.skills : []
    skipped.value = Array.isArray(data?.skipped) ? data.skipped : []
    lastSyncAt.value = Number(data?.last_sync_at) || 0
    loaded.value = true
    loadedAt = Date.now()
  } catch (err) {
    appLog.w(TAG, 'load failed', err)
  }
}

/**
 * Turn automatic injection on or off for ONE skill name.
 *
 * The switch governs the system-prompt table only: an explicit `#name`
 * reference keeps working, which is why the label says "自动注入" rather than
 * "启用". The server canonicalizes and stores the list; this function mirrors
 * the result locally so the row updates without a round-trip reload.
 */
export async function setSkillInjected(name: string, injected: boolean): Promise<void> {
  const key = canonicalSkillName(name)
  if (!key) return
  const prev = disabled.value
  const next = injected ? prev.filter((n) => n !== key) : [...new Set([...prev, key])]
  disabled.value = next
  try {
    const res = await fetch('/api/config', {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ skills: { disabled: next } }),
    })
    if (!res.ok) {
      disabled.value = prev
      appLog.w(TAG, 'set skill injection failed', res.status)
    }
  } catch (err) {
    disabled.value = prev
    appLog.w(TAG, 'set skill injection failed', err)
  }
}

/** Whether a skill name is currently excluded from automatic injection. */
export function isSkillInjected(name: string): boolean {
  return !disabled.value.includes(canonicalSkillName(name))
}

/**
 * Force a git sync, then reload. Per-repo failures surface as `last_error`.
 *
 * `scope: 'project'` adds the current project's repos to the pass; without it
 * only the global repos are pulled (the global card must not report failures
 * from repos that belong to some project).
 */
export async function refreshSkills(scope?: 'project'): Promise<void> {
  const spinner = scope === 'project' ? projectRefreshing : refreshing
  const errorRef = scope === 'project' ? projectSyncError : syncError
  spinner.value = true
  errorRef.value = ''
  try {
    const url = scope === 'project' ? '/api/skills/refresh?scope=project' : '/api/skills/refresh'
    const res = await fetch(url, { method: 'POST' })
    if (!res.ok) {
      errorRef.value = `HTTP ${res.status}`
      return
    }
    const data = await res.json().catch(() => null)
    // A per-repo failure is reported as a slug→message map and is deliberately
    // NOT an HTTP error (the request succeeded; some remotes did not). Surface
    // it so the user can tell a partial sync from a clean one.
    const errs = data?.errors && typeof data.errors === 'object' ? Object.values(data.errors) : []
    if (errs.length > 0) {
      errorRef.value = errs.map(String).join('; ')
    }
  } catch (err) {
    errorRef.value = err instanceof Error ? err.message : String(err)
  } finally {
    spinner.value = false
  }
}

/**
 * Replace the CURRENT project's repository list.
 *
 * The endpoint scopes by the project cookie, so a wholesale replacement can
 * only ever rewrite this project's slice — global repos and other projects'
 * repos are untouched. Tokens are write-only, so an empty one keeps the stored
 * value (the server matches it by URL within the same project).
 */
export async function saveProjectRepos(next: RepoRow[], tokens: Record<number, string>): Promise<boolean> {
  projectReposSaving.value = true
  projectReposError.value = ''
  try {
    const payload = next.map((r, idx) => ({
      url: r.url,
      slug: r.slug,
      token: tokens[idx] || '',
    }))
    const res = await fetch('/api/skills/project-repos', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ repos: payload }),
    })
    if (!res.ok) {
      const body = await res.json().catch(() => null)
      throw new Error(body?.error || `HTTP ${res.status}`)
    }
    // The caller reloads the shared state (see SkillsReposSetting): reloading
    // here would need `enabledFallback`, which only the component knows.
    return true
  } catch (err) {
    projectReposError.value = err instanceof Error ? err.message : String(err)
    return false
  } finally {
    projectReposSaving.value = false
  }
}

/**
 * Replace the CURRENT project's skill directory list.
 *
 * Mirrors saveProjectRepos: the endpoint scopes by the project cookie, so a
 * wholesale replacement can only ever rewrite this project's entries. Paths are
 * validated server-side (absolute, non-blank).
 */
export async function saveProjectDirs(next: string[]): Promise<boolean> {
  projectDirsSaving.value = true
  projectDirsError.value = ''
  try {
    const res = await fetch('/api/skills/project-dirs', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ dirs: next }),
    })
    if (!res.ok) {
      const body = await res.json().catch(() => null)
      throw new Error(body?.error || `HTTP ${res.status}`)
    }
    return true
  } catch (err) {
    projectDirsError.value = err instanceof Error ? err.message : String(err)
    return false
  } finally {
    projectDirsSaving.value = false
  }
}

/**
 * Re-read every local source WITHOUT any network IO, then reload the list.
 * Backed by POST /api/skills/rescan; use `refreshSkills` to also pull git
 * remotes. Returns normally on failure — the reload keeps the last good list.
 */
export async function rescanSkills(enabledFallback: boolean): Promise<void> {
  rescanning.value = true
  try {
    await fetch('/api/skills/rescan', { method: 'POST' })
  } catch (err) {
    appLog.w(TAG, 'rescan failed', err)
  } finally {
    rescanning.value = false
  }
  await loadSkills(enabledFallback)
}

/**
 * Drop the cached list so the next `#` menu fetch re-reads it.
 *
 * GET /api/skills is scoped by the project cookie and includes
 * `<projectPath>/.agents/skills`, so the response belongs to ONE project.
 * `loaded` is a module-level flag shared by every project, hence the cache must
 * be invalidated on project switch — otherwise the menu keeps offering the
 * previous project's project-level skills and inserts a `#name` the new project
 * cannot resolve.
 *
 * Clearing `skills` too (not just the flag) matters because the menu renders
 * `skillMenuRows()` directly: a stale list would stay visible for the keystroke
 * that triggers the refetch.
 */
export function resetSkillsCache(): void {
  skills.value = []
  skipped.value = []
  // Project scope travels with the listing: a stale project id would make the
  // settings card offer to write the PREVIOUS project's repos or dirs.
  projectRepos.value = []
  projectDirs.value = []
  projectID.value = 0
  projectPath.value = ''
  loaded.value = false
  loadedAt = 0
}

/**
 * Load the discovered skills if the cached list is missing or stale. This is
 * the chat input's lazy path for the `#` skill menu.
 *
 * The TTL matters because a skill can be installed outside ClawBench (by hand,
 * or by another tool writing the shared directory). The server notices a
 * changed source directory on its own; without re-fetching here the menu would
 * keep showing the list captured when the page opened.
 *
 * It deliberately does NOT touch `enabled`. The master switch governs AUTOMATIC
 * injection (the system-prompt table); an explicit `#name` reference works
 * either way, so the menu must list skills even when the switch is off.
 */
export async function ensureSkillsLoaded(): Promise<void> {
  if (loaded.value && Date.now() - loadedAt < SKILLS_CACHE_TTL_MS) return
  try {
    const res = await fetch('/api/skills')
    if (!res.ok) return
    const data = await res.json()
    skills.value = Array.isArray(data?.skills) ? data.skills : []
    skipped.value = Array.isArray(data?.skipped) ? data.skipped : []
    // Mark loaded even on an empty list: otherwise every keystroke after "#"
    // would re-fetch. A later rescan/refresh still repopulates it.
    loaded.value = true
    loadedAt = Date.now()
  } catch (err) {
    appLog.w(TAG, 'ensure load failed', err)
  }
}

/**
 * Source priority for the `#` menu's dedupe, mirroring the backend's
 * SourceKind ordering (internal/skill/types.go): a lower index wins.
 *
 * It must match the server's `sourceLess`, or the row the menu shows could be
 * a different skill than the one the backend resolves for the same name.
 * Exported so a parity test can pin it against the Go SourceKind values — a
 * comment cannot catch a reorder.
 *
 * Only the CROSS-kind order is mirrored. For two entries of the SAME kind, the
 * backend breaks the tie by directory path while this keeps the first seen;
 * since the menu only inserts the name (the server re-resolves it on send), the
 * difference is limited to which description is displayed.
 */
export const SOURCE_KIND_PRIORITY: SkillRow['source_kind'][] = [
  'own',
  'user',
  'project',
  'git',
  'other',
]

function sourceRank(kind: SkillRow['source_kind']): number {
  const i = SOURCE_KIND_PRIORITY.indexOf(kind)
  return i < 0 ? SOURCE_KIND_PRIORITY.length : i
}

/**
 * The rows the `#` menu offers: every discovered skill, deduped by canonical
 * name (case-insensitive, leading "/" stripped — the server's identity rule),
 * keeping the highest-priority source.
 *
 * Skills whose frontmatter name disagrees with their directory are dropped, the
 * same way the backend refuses to advertise them: an agent resolves a skill by
 * directory, so such an entry would do nothing when picked.
 *
 * A name containing whitespace, "#" or a reference terminator is also dropped:
 * the reference grammar is `#<name>` with the name running to the next
 * whitespace or punctuation (see `skillRefPunct` in
 * internal/handler/skill_command.go), so such a name cannot be expressed —
 * offering it would insert a reference that resolves to nothing.
 */
export function skillMenuRows(): SkillRow[] {
  const best = new Map<string, SkillRow>()
  for (const s of skills.value) {
    if (s.name_mismatch) continue
    if (s.name.includes('#') || REF_TOKEN_END_RE.test(s.name)) continue
    const key = canonicalSkillName(s.name)
    if (!key) continue
    const cur = best.get(key)
    if (!cur || sourceRank(s.source_kind) < sourceRank(cur.source_kind)) {
      best.set(key, s)
    }
  }
  return [...best.values()].sort((a, b) => a.name.localeCompare(b.name))
}

/** Shared, read-only view of the skills state for both cards. */
export function useSkillsState() {
  return {
    enabled,
    projectAutoInject,
    disabled,
    dirs,
    projectDirs,
    repos,
    projectRepos,
    projectID,
    projectPath,
    skills,
    skipped,
    lastSyncAt,
    refreshing,
    projectRefreshing,
    rescanning,
    syncError,
    projectSyncError,
    dirsError,
    reposError,
    dirsSaving,
    reposSaving,
    projectReposError,
    projectReposSaving,
    projectDirsError,
    projectDirsSaving,
    loaded,
    resetSkillsCache,
    skillCount: computed(() => skills.value.length),
  }
}
