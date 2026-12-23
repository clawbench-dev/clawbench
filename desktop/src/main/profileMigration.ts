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
export function migrateLegacyProfile(target: string, legacy: string): boolean {
  if (!legacy) return false
  try {
    if (path.resolve(legacy) === path.resolve(target)) return false
    if (!fs.existsSync(legacy)) return false
    if (fs.existsSync(path.join(target, SETTINGS_FILE))) return false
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
