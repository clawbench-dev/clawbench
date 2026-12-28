/**
 * The one table of places a jump can come from (and go back to).
 *
 * Before this file the same concept lived in five places: a `SURFACE_TAB` map
 * and a `PANEL_TABS` set in useNavigationContext, a 13-branch `surfaceLabel()`
 * if-chain in useNavigationCoordinator, an 8-branch inference chain in
 * `handleOpenFileOverlay`, and a hand-written whitelist in
 * `handleOpenDirectoryFromContext`. Adding one jumpable surface meant editing
 * all five, and missing one silently sent Back to an unrelated panel.
 *
 * One row per surface now carries everything: which tab it activates, the i18n
 * key for its "Back to …" label, whether an *un-named* jump may infer it from
 * the current tab, and whether an explicit source may be recorded as a jump
 * origin at all.
 *
 * The table is a Map on purpose — a plain object would answer `constructor` /
 * `toString` from the prototype and turn an unknown surface into a bogus hit
 * (surfaceToTab must return null for anything it does not know).
 */

export type NavigationSurface =
  | 'chat'
  | 'task'
  | 'file'
  | 'browse'
  | 'history'
  | 'forge'
  | 'terminal'
  | 'settings'
  | 'proxy'
  | 'notifications'
  | 'live'
  | 'share'
  | 'app'
  | 'selfimprove'
  | 'stats'

export interface NavigationSurfaceSpec {
  /**
   * The tab to activate when returning. `null` for a surface whose tab id is
   * dynamic and known only to the caller (`app:<id>` for a hosted app).
   */
  tab: string | null
  /** i18n key of the "Back to …" label. */
  labelKey: string
  /**
   * How an *un-named* jump may infer this surface from the current layout.
   *   - `chatPane` — the chat column (wide: right pane, narrow: chat tab)
   *   - `panel`    — the left column's active tab
   * Absent = only an explicit `source` counts. That is deliberate for
   * surfaces whose tab cannot be inferred safely (a hosted app's `app:<id>`,
   * the self-improvement panel, port mapping) — inferring there would steal
   * the origin from the tab that actually jumped.
   */
  infer?: 'chatPane' | 'panel'
  /**
   * Tie-break among inferable surfaces: lower wins. `live`/`share` outrank
   * `chat`, which outranks `task`/`history`/`forge` — the order the old
   * if-chain used, kept so an un-named jump lands where it always did. (It
   * matters on a wide screen: the meeting and share panels are left-column
   * tabs while the chat column may be the one in focus, and the panel with a
   * record to return to must win over "the chat pane was the last thing
   * touched".)
   */
  inferRank?: number
  /**
   * Whether an explicit `source` naming this surface may be recorded as a jump
   * origin. False for surfaces that are not jump origins: `file` is the file
   * stack's own business, `browse` opens files as a file-stack push (not a
   * cross-surface jump), and `stats`/`proxy` never open anything.
   */
  jumpOrigin?: boolean
  /** Older / alternative spellings of this surface. */
  alias?: string[]
}

const NAV_SURFACES = new Map<string, NavigationSurfaceSpec>([
  ['chat', { tab: 'chat', labelKey: 'file.nav.backToChat', infer: 'chatPane', inferRank: 3, jumpOrigin: true }],
  ['task', { tab: 'tasks', labelKey: 'file.nav.backToTask', infer: 'panel', inferRank: 4, jumpOrigin: true, alias: ['tasks'] }],
  // The file view is a tab, not a jump origin: opening a file from inside the
  // viewer is a push on the file history stack, which Back unwinds first.
  ['file', { tab: 'view', labelKey: 'common.back', alias: ['view'] }],
  // Opening a file or a folder from the file manager is a file-stack push, so
  // `browse` is neither a jump origin nor inferable — the old inference chain
  // never produced it either.
  ['browse', { tab: 'browse', labelKey: 'file.nav.back' }],
  ['history', { tab: 'history', labelKey: 'git.history.projectHistory', infer: 'panel', inferRank: 5, jumpOrigin: true }],
  ['forge', { tab: 'forge', labelKey: 'file.nav.backToForge', infer: 'panel', inferRank: 6, jumpOrigin: true }],
  ['terminal', { tab: 'terminal', labelKey: 'file.nav.backToTerminal', jumpOrigin: true }],
  ['settings', { tab: 'settings', labelKey: 'file.nav.backToSettings', jumpOrigin: true }],
  ['proxy', { tab: 'proxy', labelKey: 'file.nav.backToPortForward' }],
  ['notifications', { tab: 'notifications', labelKey: 'file.nav.backToNotifications', jumpOrigin: true }],
  ['live', { tab: 'live', labelKey: 'file.nav.backToMeeting', infer: 'panel', inferRank: 1, jumpOrigin: true }],
  ['share', { tab: 'share', labelKey: 'file.nav.backToShare', infer: 'panel', inferRank: 2, jumpOrigin: true }],
  // A hosted app's tab id is `app:<id>`, known only to the caller — there is no
  // static tab to record here, and no `panelIsActive` recognises it.
  ['app', { tab: null, labelKey: 'file.nav.backToApp', jumpOrigin: true }],
  ['selfimprove', { tab: 'selfimprove', labelKey: 'file.nav.backToSelfImprove', jumpOrigin: true }],
  ['stats', { tab: 'stats', labelKey: 'common.back' }],
])

/** Reverse index: alias (and canonical name) → canonical surface. */
const ALIASES = new Map<string, NavigationSurface>()
for (const [name, spec] of NAV_SURFACES) {
  ALIASES.set(name, name as NavigationSurface)
  for (const alias of spec.alias ?? []) ALIASES.set(alias, name as NavigationSurface)
}

/** The canonical surface for a name or alias; `null` when unknown. */
export function normalizeSurface(name: string): NavigationSurface | null {
  return ALIASES.get(name) ?? null
}

/** The tab a surface (or tab id) activates; `null` when unknown. */
export function surfaceToTab(surface: string): string | null {
  const canonical = normalizeSurface(surface)
  if (!canonical) return null
  return NAV_SURFACES.get(canonical)?.tab ?? null
}

/** i18n key of the "Back to …" label; the generic one when unknown. */
export function surfaceLabelKey(surface: string): string {
  const canonical = normalizeSurface(surface)
  return (canonical && NAV_SURFACES.get(canonical)?.labelKey) || 'common.back'
}

export interface SourceSurfaceContext {
  /** The chat column is the one in front: wide → right pane, narrow → chat tab. */
  chatPaneActive: boolean
  /** The left column's active tab (wide: left tab, narrow: the active tab). */
  leftPanelActive: string
}/**
 * Which surface a jump came from.
 *
 * Two rules, in this order:
 *  1. an explicit, known `source` wins — always. (It used to lose: the old
 *     inference chain OR-ed the current tab in, so a file opened from the
 *     history panel while the tasks tab happened to be open recorded *tasks*
 *     as the return target and dropped the caller's explicit answer.)
 *  2. no source: whichever inferable surface matches the layout best, by
 *     `inferRank` — the same preference order the old if-chain had.
 *
 * `null` means "no origin to record" — the caller falls through to whatever it
 * does for a jump that has nowhere to return to.
 */
export function resolveSourceSurface(
  source: string | undefined | null,
  ctx?: SourceSurfaceContext,
): NavigationSurface | null {
  if (source) {
    const explicit = normalizeSurface(source)
    return explicit && NAV_SURFACES.get(explicit)?.jumpOrigin ? explicit : null
  }
  if (!ctx) return null
  let best: { surface: NavigationSurface; rank: number } | null = null
  for (const [name, spec] of NAV_SURFACES) {
    if (!spec.infer) continue
    const matches = spec.infer === 'chatPane'
      ? ctx.chatPaneActive
      : spec.tab !== null && spec.tab === ctx.leftPanelActive
    if (!matches) continue
    const rank = spec.inferRank ?? 0
    if (!best || rank < best.rank) best = { surface: name as NavigationSurface, rank }
  }
  return best?.surface ?? null
}
