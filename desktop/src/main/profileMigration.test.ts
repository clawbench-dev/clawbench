import { describe, it, expect, beforeEach, afterEach } from 'vitest'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import {
  findLegacyProfiles,
  isLockArtefact,
  isMigrationDecided,
  isPristineProfile,
  markMigrationDecided,
  migrateLegacyProfile,
  shouldAttemptMigration,
} from './profileMigration'

let tmp = ''

beforeEach(() => {
  tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'cb-profile-migration-'))
})

afterEach(() => {
  fs.rmSync(tmp, { recursive: true, force: true })
})

function write(dir: string, rel: string, content: string): void {
  const file = path.join(dir, rel)
  fs.mkdirSync(path.dirname(file), { recursive: true })
  fs.writeFileSync(file, content)
}

describe('migrateLegacyProfile', () => {
  it('copies the old appData profile into the install folder', () => {
    const legacy = path.join(tmp, 'ClawBench')
    const target = path.join(tmp, 'install', 'profile')
    write(legacy, 'clawbench.json', '{"serverUrl":"http://x:20000"}')
    write(legacy, 'Local Storage/leveldb/0001.ldb', 'layout')

    expect(migrateLegacyProfile(target, legacy)).toBe(true)
    expect(fs.readFileSync(path.join(target, 'clawbench.json'), 'utf8')).toContain('serverUrl')
    expect(fs.existsSync(path.join(target, 'Local Storage/leveldb/0001.ldb'))).toBe(true)
  })

  it('does nothing when the install folder already has settings', () => {
    const legacy = path.join(tmp, 'ClawBench')
    const target = path.join(tmp, 'install', 'profile')
    write(legacy, 'clawbench.json', '{"old":true}')
    write(target, 'clawbench.json', '{"new":true}')

    expect(migrateLegacyProfile(target, legacy)).toBe(false)
    expect(fs.readFileSync(path.join(target, 'clawbench.json'), 'utf8')).toBe('{"new":true}')
  })

  it('does nothing when there is no old profile to copy', () => {
    const target = path.join(tmp, 'install', 'profile')
    expect(migrateLegacyProfile(target, path.join(tmp, 'missing'))).toBe(false)
    expect(fs.existsSync(target)).toBe(false)
    expect(migrateLegacyProfile(target, '')).toBe(false)
  })

  it('skips Chromium single-instance lock files', () => {
    const legacy = path.join(tmp, 'ClawBench')
    const target = path.join(tmp, 'install', 'profile')
    write(legacy, 'clawbench.json', '{}')
    write(legacy, 'SingletonLock', 'x')
    write(legacy, 'SingletonCookie', 'x')
    write(legacy, 'SingletonSocket', 'x')

    expect(migrateLegacyProfile(target, legacy)).toBe(true)
    expect(fs.existsSync(path.join(target, 'SingletonLock'))).toBe(false)
    expect(fs.existsSync(path.join(target, 'SingletonCookie'))).toBe(false)
    expect(fs.existsSync(path.join(target, 'SingletonSocket'))).toBe(false)
  })

  it('leaves the old folder in place', () => {
    const legacy = path.join(tmp, 'ClawBench')
    const target = path.join(tmp, 'install', 'profile')
    write(legacy, 'clawbench.json', '{}')

    migrateLegacyProfile(target, legacy)
    expect(fs.existsSync(path.join(legacy, 'clawbench.json'))).toBe(true)
  })
})

describe('the migration decision marker', () => {
  it('sits beside the profile, not inside it', () => {
    const target = path.join(tmp, 'install', 'profile')
    expect(isMigrationDecided(target)).toBe(false)
    markMigrationDecided(target)
    expect(isMigrationDecided(target)).toBe(true)
    expect(fs.existsSync(target)).toBe(false)
    expect(fs.existsSync(`${target}.migrated`)).toBe(true)
  })

  it('keeps a deleted profile from re-adopting the old settings', () => {
    const legacy = path.join(tmp, 'ClawBench')
    const target = path.join(tmp, 'install', 'profile')
    write(legacy, 'clawbench.json', '{"serverUrl":"http://x:20000"}')

    // First launch: migrate and record where it came from.
    expect(migrateLegacyProfile(target, legacy)).toBe(true)
    markMigrationDecided(target, legacy)
    expect(isMigrationDecided(target)).toBe(true)

    // User deletes profile to start fresh: the marker still records the copy,
    // so the caller does not migrate again.
    fs.rmSync(target, { recursive: true, force: true })
    expect(shouldAttemptMigration(target)).toBe(false)
  })

  it('retries an attempt that found nothing while the profile is unconfigured', () => {
    const target = path.join(tmp, 'install', 'profile')
    markMigrationDecided(target) // attempted, nothing found
    expect(shouldAttemptMigration(target)).toBe(true)
    // Once the user configured it, no further attempt.
    write(target, 'clawbench.json', '{"serverUrl":"http://mine:20000"}')
    expect(shouldAttemptMigration(target)).toBe(false)
  })
})

describe('findLegacyProfiles', () => {
  it('finds scoped, plain and hashed old folders newest first', () => {
    const appData = path.join(tmp, 'appData')
    const scoped = path.join(appData, '@xulongzhe', 'clawbench-desktop')
    const plain = path.join(appData, 'ClawBench')
    const hashed = path.join(appData, '@xulongzhe', 'clawbench-desktop-13549938')
    write(scoped, 'clawbench.json', '{"serverUrl":"http://a:20000"}')
    write(plain, 'clawbench.json', '{"serverUrl":"http://b:20000"}')
    write(hashed, 'clawbench.json', '{"serverUrl":"http://c:20000"}')
    // Make the scoped folder the newest write.
    const future = new Date(Date.now() + 60_000)
    fs.utimesSync(path.join(scoped, 'clawbench.json'), future, future)
    // Unrelated folders are ignored.
    write(path.join(appData, 'OtherApp'), 'clawbench.json', '{}')

    const dirs = findLegacyProfiles(appData)
    expect(dirs[0]).toBe(scoped)
    expect(dirs).toContain(plain)
    expect(dirs).toContain(hashed)
    expect(dirs.some((d) => d.includes('OtherApp'))).toBe(false)
  })

  it('ignores folders without a settings file and the excluded target', () => {
    const appData = path.join(tmp, 'appData')
    write(path.join(appData, 'ClawBench'), 'clawbench.json', '{}')
    fs.mkdirSync(path.join(appData, 'ClawBench-empty'), { recursive: true })

    expect(findLegacyProfiles(appData, path.join(appData, 'ClawBench'))).toEqual([])
  })
})

describe('isPristineProfile and adopting an unconfigured install', () => {
  it('treats a default settings file as pristine and a used one as not', () => {
    const dir = path.join(tmp, 'profile')
    expect(isPristineProfile(dir)).toBe(true)
    write(dir, 'clawbench.json', '{"serverUrl":"","servers":[],"trustedCertificates":{}}')
    expect(isPristineProfile(dir)).toBe(true)
    write(dir, 'clawbench.json', '{"serverUrl":"http://x:20000","servers":[]}')
    expect(isPristineProfile(dir)).toBe(false)
  })

  it('overwrites a pristine target only when asked', () => {
    const legacy = path.join(tmp, 'ClawBench')
    const target = path.join(tmp, 'install', 'profile')
    write(legacy, 'clawbench.json', '{"serverUrl":"http://old:20000"}')
    write(target, 'clawbench.json', '{"serverUrl":"","servers":[]}')

    expect(migrateLegacyProfile(target, legacy)).toBe(false)
    expect(migrateLegacyProfile(target, legacy, { overwritePristine: true })).toBe(true)
    expect(fs.readFileSync(path.join(target, 'clawbench.json'), 'utf8')).toContain('old')
  })
})

describe('isLockArtefact', () => {
  it('matches Chromium lock names and .lock files only', () => {
    expect(isLockArtefact('SingletonLock')).toBe(true)
    expect(isLockArtefact('LOCK')).toBe(false)
    expect(isLockArtefact('clawbench.json')).toBe(false)
    expect(isLockArtefact('v8-compile-cache.lock')).toBe(true)
  })
})
