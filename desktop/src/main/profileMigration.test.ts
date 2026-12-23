import { describe, it, expect, beforeEach, afterEach } from 'vitest'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { isLockArtefact, migrateLegacyProfile } from './profileMigration'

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

describe('isLockArtefact', () => {
  it('matches Chromium lock names and .lock files only', () => {
    expect(isLockArtefact('SingletonLock')).toBe(true)
    expect(isLockArtefact('LOCK')).toBe(false)
    expect(isLockArtefact('clawbench.json')).toBe(false)
    expect(isLockArtefact('v8-compile-cache.lock')).toBe(true)
  })
})
