import fs from 'node:fs'
import path from 'node:path'

/**
 * One-time copy of an older appData profile into an install's own folder.
 *
 * Before the portable layout every install kept its data in appData (the shared
 * folder for the main install, a hashed `ClawBench-<id>` folder for a copy).
 * The new layout puts it next to the install, so the first launch after the
 * switch copies the old folder over — otherwise upgrading would look like a
 * fresh install: layout, theme, saved servers and the login cookie all gone.
 *
 * Pure filesystem helpers, no Electron imports, so this is unit-testable.
 */

/** File electron-store writes (`new Store({ name: 'clawbench' })`). */
const SETTINGS_FILE = 'clawbench.json'

/**
 * Marker written beside the profile once the one-time legacy migration for
 * this install has been decided (whether or not anything was copied).
 *
 * It sits OUTSIDE the profile folder on purpose: deleting `profile` must mean
 * "start fresh", not "copy the old install's settings back". The settings file
 * inside `profile` cannot do this job — electron-store writes it with defaults
 * on the very first launch, so "has a clawbench.json" would always look like a
 * migration had already happened (that is what made a failed migration
 * permanent).
 */
export function migrationMarkerFor(profileDir: string): string {
  return `${profileDir}.migrated`
}

/** Whether this install already made its migration decision. */
export function isMigrationDecided(profileDir: string): boolean {
  try {
    return fs.existsSync(migrationMarkerFor(profileDir))
  } catch {
    return false
  }
}

/** Record that this install made its migration decision. */
export function markMigrationDecided(profileDir: string, migratedFrom = ''): void {
  try {
    fs.mkdirSync(path.dirname(profileDir), { recursive: true })
    fs.writeFileSync(
      migrationMarkerFor(profileDir),
      JSON.stringify({ migrated: migratedFrom }),
      'utf8',
    )
  } catch {
    // A read-only install directory: migration is retried next launch, which
    // is harmless because a profile that already has settings is never touched.
  }
}

/**
 * Whether this install should still look for an old profile to copy.
 *
 * Never decided yet → yes. The marker records what happened: a copy from an
 * old profile is final (deleting `profile` afterwards means "start fresh"), an
 * attempt that found nothing is retried only while the profile is still
 * unconfigured (electron-store defaults) — so a failed or empty first attempt
 * is not permanent, and an install that already ran once on a blank profile
 * still adopts old data once it exists.
 */
export function shouldAttemptMigration(profileDir: string): boolean {
  const raw = readText(migrationMarkerFor(profileDir))
  if (raw === null) return true
  try {
    const parsed = JSON.parse(raw) as { migrated?: unknown }
    if (typeof parsed.migrated === 'string' && parsed.migrated) return false
  } catch {
    // Empty/legacy marker from an older build: treated as "attempted, nothing".
  }
  return isPristineProfile(profileDir)
}

/** Read a small text file, or null when it is missing/unreadable. */
function readText(file: string): string | null {
  try {
    return fs.readFileSync(file, 'utf8')
  } catch {
    return null
  }
}

/**
 * Whether a profile folder has never been configured: no settings file, or one
 * holding only the defaults electron-store writes on first launch (no server,
 * no saved server list, no login/device id, no accepted certificates).
 *
 * This is what lets an install that already started once on an empty default
 * profile still adopt the old install's data — its `clawbench.json` exists but
 * carries nothing the user chose. The migration marker still stops a second
 * adoption after the profile was actually used.
 */
export function isPristineProfile(dir: string): boolean {
  const raw = readText(path.join(dir, SETTINGS_FILE))
  if (raw === null) return true
  try {
    const parsed = JSON.parse(raw) as Record<string, unknown>
    if (parsed === null || typeof parsed !== 'object') return false
    const servers = Array.isArray(parsed.servers) ? parsed.servers : []
    const certs = parsed.trustedCertificates
    const hasCerts = !!certs && typeof certs === 'object' && Object.keys(certs).length > 0
    return (
      !parsed.serverUrl &&
      !parsed.embeddedServerUrl &&
      !parsed.deviceLocalId &&
      servers.length === 0 &&
      !hasCerts
    )
  } catch {
    return false
  }
}

/**
 * Old pre-portable appData folders that hold an older version's data, newest
 * first.
 *
 * Which folder an old build used depended on its packaging identity and on
 * whether it was the main install or a directory copy (`<name>`,
 * `@scope/<name>`, `<name>-<hash>`, productName…). Rather than reproducing
 * that guesswork, scan appData itself (one level deep inside `@scope` folders)
 * for any folder whose name mentions clawbench and that contains a settings
 * file, then take the most recently written one first.
 */
export function findLegacyProfiles(appDataDir: string, excludeDir = ''): string[] {
  if (!appDataDir) return []
  const excluded = excludeDir ? path.resolve(excludeDir) : ''
  const found: { dir: string; updatedAt: number }[] = []

  const consider = (dir: string, name: string): void => {
    if (!/clawbench/i.test(name)) return
    const resolved = path.resolve(dir)
    if (excluded && resolved === excluded) return
    try {
      if (!fs.statSync(resolved).isDirectory()) return
      const updatedAt = fs.statSync(path.join(resolved, SETTINGS_FILE)).mtimeMs
      found.push({ dir: resolved, updatedAt })
    } catch {
      // No settings file (or unreadable): not a profile.
    }
  }

  let entries: fs.Dirent[] = []
  try {
    entries = fs.readdirSync(appDataDir, { withFileTypes: true })
  } catch {
    return []
  }
  for (const entry of entries) {
    if (!entry.isDirectory()) continue
    const full = path.join(appDataDir, entry.name)
    if (entry.name.startsWith('@')) {
      try {
        for (const child of fs.readdirSync(full, { withFileTypes: true })) {
          if (child.isDirectory()) consider(path.join(full, child.name), child.name)
        }
      } catch {
        // Unreadable scope folder — skip it.
      }
      continue
    }
    consider(full, entry.name)
  }
  return found.sort((a, b) => b.updatedAt - a.updatedAt).map((f) => f.dir)
}

/**
 * Chromium single-instance lock artefacts. Copying one into a second profile
 * would make it think another process holds it, so the copies are skipped.
 */
export function isLockArtefact(name: string): boolean {
  return (
    name === 'SingletonLock' ||
    name === 'SingletonSocket' ||
    name === 'SingletonCookie' ||
    name.endsWith('.lock')
  )
}

/**
 * Copy `legacy` into `target` when `target` has no settings file yet.
 *
 * Returns whether a copy happened. Never throws: a failed migration leaves the
 * caller to decide (it falls back to the legacy folder), and a half-copied
 * folder is not fatal because a fresh copy is retried on the next launch
 * (there is still no settings file to stop it).
 */
export interface MigrateOptions {
  /**
   * Allow overwriting a target that only holds electron-store defaults (it
   * ran once on an empty profile but was never configured). Without this a
   * target with any settings file is left alone.
   */
  overwritePristine?: boolean
}

export function migrateLegacyProfile(
  target: string,
  legacy: string,
  options: MigrateOptions = {},
): boolean {
  if (!legacy) return false
  try {
    if (path.resolve(legacy) === path.resolve(target)) return false
    if (!fs.existsSync(legacy)) return false
    if (fs.existsSync(path.join(target, SETTINGS_FILE))) {
      if (!options.overwritePristine || !isPristineProfile(target)) return false
    }
    fs.mkdirSync(target, { recursive: true })
    copyTree(legacy, target)
    return true
  } catch {
    return false
  }
}

/**
 * Recursive copy of a directory tree, skipping lock artefacts.
 *
 * Hand-rolled rather than `fs.cpSync`: cpSync leaves the directory handle open
 * for the async leak detector in tests, and the filter here needs the entry
 * name anyway. Symbolic links are skipped (a profile has none of its own, and
 * copying a link could pull in something outside the folder).
 */
function copyTree(from: string, to: string): void {
  for (const entry of fs.readdirSync(from, { withFileTypes: true })) {
    if (isLockArtefact(entry.name)) continue
    const src = path.join(from, entry.name)
    const dst = path.join(to, entry.name)
    if (entry.isSymbolicLink()) continue
    if (entry.isDirectory()) {
      fs.mkdirSync(dst, { recursive: true })
      copyTree(src, dst)
    } else if (entry.isFile()) {
      fs.copyFileSync(src, dst)
    }
  }
}
