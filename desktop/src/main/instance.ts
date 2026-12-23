import { app } from 'electron'
import fs from 'node:fs'
import path from 'node:path'
import { installRoot } from './install'
import {
  findLegacyProfiles,
  isMigrationDecided,
  markMigrationDecided,
  migrateLegacyProfile,
  shouldAttemptMigration,
} from './profileMigration'
import { record } from './clientLog'
import {
  parseInstanceFlag,
  parseInstanceRootFlag,
  resolveInstanceProfile,
  setActiveInstanceId,
  setActiveRoot,
  type InstanceProfile,
} from './instanceProfile'

/**
 * Apply the instance profile before anything else runs.
 *
 * The desktop install keeps its own data next to itself (see instanceProfile.ts
 * for why), so this is mostly `app.setPath`. Three things still need glue here:
 *
 *   - `app.setPath('userData')` must happen before `requestSingleInstanceLock`
 *     (the lock is keyed by userData) and before `initStore` (the settings file
 *     lives there), which is why `index.ts` calls this at module scope.
 *   - `sessionData` is set explicitly as well: Electron keeps the Chromium
 *     profile (cookies, localStorage, the single-tab Web Lock) there, and
 *     leaving it on the shared path would let two installs fight over one
 *     `client_id`.
 *   - an install that cannot write next to itself (Program Files, a read-only
 *     USB stick) falls back to the shared appData profile instead of failing to
 *     start, and the log says why.
 *
 * A profile from before the portable layout is copied into the new folder on
 * first launch, so an existing install keeps its layout, servers and login.
 * The one-time decision is recorded BESIDE the profile (`profile.migrated`),
 * so deleting the profile still means "start fresh" instead of re-copying.
 */

const PRIMARY_FILE = 'primary-install.json'

/** Where the profile keeps its own display name (folder basename on first run). */
const PROFILE_FILE = 'instance.json'

let label = ''

function readPrimaryRoot(): string {
  try {
    const raw = fs.readFileSync(path.join(installRoot(), PRIMARY_FILE), 'utf8')
    const parsed = JSON.parse(raw) as { root?: unknown }
    return typeof parsed.root === 'string' ? parsed.root : ''
  } catch {
    return ''
  }
}

/** Record which directory is the primary install (atomic replace). */
function writePrimaryRoot(root: string): void {
  try {
    fs.mkdirSync(installRoot(), { recursive: true })
    const target = path.join(installRoot(), PRIMARY_FILE)
    const tmp = `${target}.tmp-${process.pid}`
    fs.writeFileSync(tmp, JSON.stringify({ root }), 'utf8')
    fs.renameSync(tmp, target)
  } catch (err) {
    record('W', 'Instance', `cannot record the primary install: ${(err as Error).message}`)
  }
}

/**
 * Display name for a second install, persisted in its own profile so a
 * self-upgrade handoff (which runs from the shared version store) keeps it.
 */
function profileLabel(profile: InstanceProfile): string {
  if (!profile.portable || !profile.label) return ''
  const file = path.join(profile.userData, PROFILE_FILE)
  try {
    const parsed = JSON.parse(fs.readFileSync(file, 'utf8')) as { label?: unknown }
    if (typeof parsed.label === 'string' && parsed.label) return parsed.label
  } catch {
    // first launch of this install
  }
  try {
    fs.mkdirSync(profile.userData, { recursive: true })
    fs.writeFileSync(file, JSON.stringify({ label: profile.label }), 'utf8')
  } catch (err) {
    record('W', 'Instance', `cannot record the instance name: ${(err as Error).message}`)
  }
  return profile.label
}

/**
 * Point Electron at the profile's directories, or stay on the shared one.
 *
 * `app.setPath` throws when the directory does not exist, so it is created
 * first. An install whose folder cannot be created or written (a read-only
 * medium, a protected Program Files directory) degrades to the shared appData
 * profile rather than refusing to start.
 */
function useProfile(
  profile: InstanceProfile,
  defaultUserData: string,
  appDataDir: string,
): InstanceProfile {
  if (!profile.portable) return profile
  try {
    fs.mkdirSync(profile.userData, { recursive: true })
    fs.accessSync(profile.userData, fs.constants.W_OK)
  } catch (err) {
    record('E', 'Instance', `cannot use ${profile.userData}: ${(err as Error).message}; staying on the shared profile`)
    return {
      root: profile.root,
      userData: defaultUserData,
      portable: false,
      label: '',
      claimPrimaryRoot: '',
      legacyUserData: '',
    }
  }
  if (shouldAttemptMigration(profile.userData)) {
    // Newest old appData profile whose name mentions clawbench first (the old
    // folder name varied by packaging scope and by copy/hash, so scan instead
    // of guessing), then this directory's own pre-portable folder and the
    // shared default one.
    const candidates: string[] = []
    for (const dir of [
      ...findLegacyProfiles(appDataDir, profile.userData),
      profile.legacyUserData,
      defaultUserData,
    ]) {
      if (!dir) continue
      const resolved = path.resolve(dir)
      if (resolved === path.resolve(profile.userData)) continue
      if (!candidates.includes(resolved)) candidates.push(resolved)
    }
    let migratedFrom = ''
    for (const legacy of candidates) {
      if (migrateLegacyProfile(profile.userData, legacy, { overwritePristine: true })) {
        migratedFrom = legacy
        record('I', 'Instance', `migrated the old profile ${legacy} into ${profile.userData}`)
        break
      }
    }
    markMigrationDecided(profile.userData, migratedFrom)
  }
  app.setPath('userData', profile.userData)
  app.setPath('sessionData', profile.userData)
  return profile
}

export function applyInstanceProfile(): InstanceProfile {
  const defaultUserData = app.getPath('userData')
  const primaryRoot = readPrimaryRoot()
  const legacyIdFlag = parseInstanceFlag(process.argv)
  const resolved = resolveInstanceProfile({
    rootFlag: parseInstanceRootFlag(process.argv),
    legacyIdFlag,
    isPackaged: app.isPackaged,
    execPath: process.execPath,
    platform: process.platform,
    defaultUserData,
    installRoot: installRoot(),
    primaryRoot,
    primaryRootExists: !!primaryRoot && fs.existsSync(primaryRoot),
  })
  const profile = useProfile(resolved, defaultUserData, app.getPath('appData'))

  if (profile.claimPrimaryRoot) writePrimaryRoot(profile.claimPrimaryRoot)
  setActiveRoot(profile.portable ? profile.root : '')
  setActiveInstanceId(legacyIdFlag)
  label = profileLabel(profile)
  record(
    'I',
    'Instance',
    profile.portable
      ? `using ${profile.userData} for install ${profile.root}${label ? ` ("${label}")` : ''}`
      : `running on the shared profile ${profile.userData}`,
  )
  return profile
}

/**
 * Name shown next to the tray counters and in the window title, or '' for the
 * main install. A second install needs this: two identical tray icons and two
 * windows with the same title are indistinguishable.
 */
export function instanceLabel(): string {
  return label
}
