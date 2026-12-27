import { createHash } from 'node:crypto'
import path from 'node:path'

/**
 * Where a desktop install keeps its own data.
 *
 * The install directory IS the identity. Every install owns a data folder next
 * to itself (`<dir>/profile` on Windows/Linux, `<name>.profile` beside the
 * `.app` on macOS), and Electron is pointed at it as both `userData` (the
 * electron-store settings file, the shell log) and `sessionData` (the Chromium
 * profile: cookies, localStorage where every per-device preference — theme,
 * panel layout, the single-tab lock — lives).
 *
 * Why: the previous design kept everything in the shared `appData` directory
 * and decided per launch whether a directory was "the primary install" or "a
 * copy" from a recorded marker (`~/.clawbench-desktop/primary-install.json`).
 * That guess was wrong in both directions:
 *
 *   - two installs downloaded side by side fought over the default profile —
 *     the second one to launch either raised the first window or came up on a
 *     blank profile;
 *   - when the recorded primary directory was momentarily absent (renamed,
 *     reinstalled, a different download folder), the OTHER directory was read
 *     as "the primary moved here" and took the default profile; the original
 *     then looked like a copy with an empty profile — the user's layout was
 *     gone.
 *
 * With the data inside the install directory there is nothing to guess: copy
 * the folder and its profile comes along, move it and the profile follows,
 * delete one and the other is untouched. The legacy profile directories in
 * appData are only read once, to migrate an older install's data into its new
 * home (see `instance.ts`).
 *
 * The rule lives here, with no Electron imports, so it can be unit-tested;
 * `instance.ts` is the glue that reads argv and calls `app.setPath`.
 */

/** Flag carrying the install directory across a self-upgrade handoff. */
export const INSTANCE_ROOT_FLAG = '--instance-root'

/**
 * Old flag naming a profile id (`--instance <id>`). Understood only so a shell
 * from before the portable layout can hand off to this version without losing
 * a copy's data; this version never writes it any more.
 */
export const INSTANCE_FLAG = '--instance'

export const DEFAULT_INSTANCE = 'default'

/** Name of the data folder inside a Windows / Linux install directory. */
export const PROFILE_DIR_NAME = 'profile'

/**
 * Instance ids end up in a directory name, so they are restricted to a safe
 * alphabet. A hand-edited command line must not be able to point userData at
 * `..` or an absolute path.
 */
const SAFE_ID = /^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$/

type PathApi = typeof path.posix

/** Paths are parsed with the rules of the platform being described. */
function apiFor(platform: string): PathApi {
  return platform === 'win32' ? path.win32 : path.posix
}

/** Value after `--flag <value>` or `--flag=<value>` in argv, or ''. */
function flagValue(argv: readonly string[], flag: string): string {
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i]
    if (arg === flag) return argv[i + 1] ?? ''
    if (arg.startsWith(`${flag}=`)) return arg.slice(flag.length + 1)
  }
  return ''
}

/**
 * The install directory given on the command line, or ''.
 *
 * Only the app itself passes this (self-upgrade handoff). Both spellings are
 * accepted; an empty value is ignored.
 */
export function parseInstanceRootFlag(argv: readonly string[]): string {
  const value = flagValue(argv, INSTANCE_ROOT_FLAG).trim()
  return value || ''
}

/**
 * The legacy profile id given on the command line, or ''.
 *
 * Both spellings are accepted (`--instance work` and `--instance=work`). An
 * invalid value is ignored rather than sanitized: a malformed id is a mistake,
 * and falling back to the default instance is the safe reading.
 */
export function parseInstanceFlag(argv: readonly string[]): string {
  const value = flagValue(argv, INSTANCE_FLAG)
  return SAFE_ID.test(value) ? value : ''
}

/**
 * Directory that identifies the installation, given the executable path.
 *
 * On macOS that is the `ClawBench.app` bundle itself — two copies usually sit
 * side by side in `/Applications`, so the directory holding them is the same
 * and cannot be the identity. For every other platform it is the directory the
 * executable sits in.
 */
export function appRootFor(execPath: string, platform: string): string {
  const p = apiFor(platform)
  const normalized = p.normalize(execPath)
  if (platform === 'darwin') {
    const parts = normalized.split(p.sep)
    // .../<name>.app/Contents/MacOS/<exe> → the <name>.app bundle
    const macos = parts.length - 2
    if (parts[macos] === 'MacOS' && parts[macos - 1] === 'Contents' && parts[macos - 2]?.endsWith('.app')) {
      return parts.slice(0, macos - 1).join(p.sep) || p.sep
    }
  }
  return p.dirname(normalized)
}

/**
 * Canonical form used for comparisons and hashing.
 *
 * Windows and macOS file systems are case-insensitive by default, so the same
 * folder reached with a different case must not look like a second copy.
 */
export function normalizeRoot(root: string, platform: string): string {
  const p = apiFor(platform)
  let out = p.normalize(root)
  if (platform === 'win32' || platform === 'darwin') out = out.toLowerCase()
  if (out.length > 1 && out.endsWith(p.sep)) out = out.slice(0, -1)
  return out
}

/** Whether `child` is `parent` itself or lies below it. */
export function isInsideDir(child: string, parent: string, platform: string): boolean {
  const p = apiFor(platform)
  const c = normalizeRoot(child, platform)
  const d = normalizeRoot(parent, platform)
  return c === d || c.startsWith(d.endsWith(p.sep) ? d : d + p.sep)
}

/** Stable, filesystem-safe id for an install directory (legacy profile names). */
export function instanceIdFor(root: string, platform: string): string {
  return createHash('sha256').update(normalizeRoot(root, platform)).digest('hex').slice(0, 8)
}

/** userData directory for a legacy profile id. The default one is untouched. */
export function profileUserData(defaultUserData: string, id: string): string {
  return id === DEFAULT_INSTANCE ? defaultUserData : `${defaultUserData}-${id}`
}

/**
 * The data folder belonging to an install directory.
 *
 * Windows / Linux: a `profile` folder inside the install directory.
 * macOS: the `.app` is a signed bundle, so the folder sits beside it —
 * `ClawBench.profile` next to `ClawBench.app` — which keeps copies apart and
 * still travels with the folder the user actually copies.
 */
export function profileDirFor(root: string, platform: string): string {
  const p = apiFor(platform)
  if (platform === 'darwin') {
    const trimmed = root.replace(/\.app$/i, '')
    return `${trimmed}.profile`
  }
  return p.join(root, PROFILE_DIR_NAME)
}

export interface InstanceInput {
  /** Install directory from `--instance-root`, or '' when the launch has none. */
  rootFlag: string
  /** Legacy id from `--instance`, or '' when the launch has none. */
  legacyIdFlag: string
  /** False for a development run (`electron .`), which is never an install. */
  isPackaged: boolean
  execPath: string
  platform: string
  /** `app.getPath('userData')` BEFORE any override (the shared appData dir). */
  defaultUserData: string
  /** Shared version store (`~/.clawbench-desktop`). */
  installRoot: string
  /** Recorded pre-portable primary install root, or '' when nothing was recorded. */
  primaryRoot: string
  /** Whether that recorded root still exists on disk. */
  primaryRootExists: boolean
}

export interface InstanceProfile {
  /** Installation directory this launch belongs to ('' for a legacy id run). */
  root: string
  /** Where this profile's data lives. */
  userData: string
  /** True when `userData` is the install directory's own folder. */
  portable: boolean
  /**
   * Display name for a second install (its folder basename), or '' for the
   * main one — the original download keeps the plain window title and tray
   * tooltip.
   */
  label: string
  /** Non-empty when this launch should record itself as the primary install. */
  claimPrimaryRoot: string
  /**
   * Where this directory's data lived before the portable layout (an older
   * version's appData folder), or '' when there is nothing to migrate from.
   */
  legacyUserData: string
}

/** Pre-portable appData folder this directory would have been assigned. */
function legacyUserDataFor(input: InstanceInput, root: string): string {
  const primary = input.primaryRoot
  if (!primary) return input.defaultUserData
  if (normalizeRoot(primary, input.platform) === normalizeRoot(root, input.platform)) {
    return input.defaultUserData
  }
  // The recorded install is still on disk, so this directory was a copy under
  // the old rules and its data lives in the hashed folder. A vanished primary
  // means it was read as "moved", i.e. the default folder.
  return input.primaryRootExists
    ? profileUserData(input.defaultUserData, instanceIdFor(root, input.platform))
    : input.defaultUserData
}

/**
 * Decide where this launch keeps its data.
 *
 * Order: an explicit install directory (a self-upgrade handoff runs from the
 * shared version store, where the path no longer says which install it is)
 * wins; a legacy id keeps using the old appData folder; a development run and
 * a binary started directly from the shared store stay on the default profile;
 * everything else is portable.
 */
export function resolveInstanceProfile(input: InstanceInput): InstanceProfile {
  const platform = input.platform
  const plain = (userData: string): InstanceProfile => ({
    root: '',
    userData,
    portable: false,
    label: '',
    claimPrimaryRoot: '',
    legacyUserData: '',
  })

  if (input.legacyIdFlag) return plain(profileUserData(input.defaultUserData, input.legacyIdFlag))

  const root = input.rootFlag
    ? normalizeRoot(input.rootFlag, platform)
    : appRootFor(input.execPath, platform)

  // A development run is not an installation: it must never create a data
  // folder in the repo or fork a profile between launches.
  if (!input.isPackaged) return plain(input.defaultUserData)

  // A version started directly from the shared version store (instead of
  // through the install that handed off) cannot say which install it belongs
  // to. It must NOT fall back to the shared appData profile: since the portable
  // layout that folder is the pre-migration copy and no longer the one the
  // install writes to, so the same install would see two different data sets
  // (localStorage on one, empty on the other) and the layout would appear to
  // reset on every launch. Use the recorded primary install's own profile when
  // there is one, and only fall back to appData when nothing is recorded.
  const fromVersionStore = !input.rootFlag && isInsideDir(root, input.installRoot, platform)
  if (fromVersionStore && !input.primaryRoot) return plain(input.defaultUserData)

  const installRootDir = fromVersionStore ? normalizeRoot(input.primaryRoot, platform) : root

  const samePrimary =
    !!input.primaryRoot && normalizeRoot(input.primaryRoot, platform) === installRootDir
  const claimPrimaryRoot =
    samePrimary || fromVersionStore ? '' : input.primaryRoot === '' || !input.primaryRootExists ? installRootDir : ''
  const displayName =
    apiFor(platform).basename(installRootDir).replace(/\.app$/i, '') || instanceIdFor(installRootDir, platform)

  return {
    root: installRootDir,
    userData: profileDirFor(installRootDir, platform),
    portable: true,
    label: claimPrimaryRoot || samePrimary || fromVersionStore ? '' : displayName,
    claimPrimaryRoot,
    legacyUserData: legacyUserDataFor(input, installRootDir),
  }
}

/**
 * State carried across a self-upgrade handoff.
 *
 * Read by `install.ts` when it starts the next version: that process lives in
 * the shared version store, so it must be told which install directory it
 * belongs to or it cannot find the profile.
 */
let activeRoot = ''
let activeId: string = DEFAULT_INSTANCE

export function setActiveRoot(root: string): void {
  activeRoot = root
}

export function activeInstanceRoot(): string {
  return activeRoot
}

/** Legacy seam, kept for the pre-portable `--instance` path. */
export function setActiveInstanceId(id: string): void {
  activeId = id
}

export function activeInstanceId(): string {
  return activeId
}

/** Arguments to add when starting another copy of this executable. */
export function currentInstanceArgs(): string[] {
  if (activeRoot) return [INSTANCE_ROOT_FLAG, activeRoot]
  if (activeId !== DEFAULT_INSTANCE) return [INSTANCE_FLAG, activeId]
  return []
}

/** Test seam: forget the id a previous test set. */
export function _resetInstanceForTests(): void {
  activeRoot = ''
  activeId = DEFAULT_INSTANCE
}
