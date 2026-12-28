import { describe, it, expect } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import {
  carryAcrossOrigin,
  entriesToRestore,
  mirrorFor,
  originOf,
  shouldTransferOriginState,
  stringEntries,
  withMirrorEntry,
  type LocalStorageMirror,
} from './localStorageMirror'

/**
 * The per-origin localStorage mirror: one mechanism covering both ways the
 * page's preferences have gone missing — a scheme change (new origin starts
 * empty) and a lost Chromium profile (whole store empties while the shell's
 * settings file survives).
 *
 * Pure decisions are covered here; the Electron wiring is pinned in
 * `localStorageMirrorWiring.test.ts`.
 */

describe('originOf', () => {
  it('returns the origin, or empty for garbage', () => {
    expect(originOf('http://192.168.1.5:20000/login')).toBe('http://192.168.1.5:20000')
    expect(originOf('not a url')).toBe('')
  })
})

describe('shouldTransferOriginState', () => {
  it('transfers on a scheme change of the same host', () => {
    // The certificate flow turns the listener into HTTPS: same server, new
    // origin, so localStorage (theme, dock layout, dismissed welcome) would
    // otherwise read as a fresh install.
    expect(shouldTransferOriginState('http://192.168.1.5:20000/', 'https://192.168.1.5:20000/')).toBe(true)
    expect(shouldTransferOriginState('https://192.168.1.5:20000', 'http://192.168.1.5:20000')).toBe(true)
    expect(shouldTransferOriginState('http://localhost:20000', 'https://localhost:20000')).toBe(true)
  })

  it('does not transfer between different hosts', () => {
    // Two machines are two servers; their preferences are not each other's.
    expect(shouldTransferOriginState('http://192.168.1.5:20000', 'https://192.168.1.6:20000')).toBe(false)
    expect(shouldTransferOriginState('http://192.168.1.5:20000', 'https://127.0.0.1:20000')).toBe(false)
  })

  it('does not transfer when the origin is unchanged or unparseable', () => {
    expect(shouldTransferOriginState('http://192.168.1.5:20000', 'http://192.168.1.5:20000')).toBe(false)
    expect(shouldTransferOriginState('', 'https://192.168.1.5:20000')).toBe(false)
    expect(shouldTransferOriginState('about:blank', 'https://192.168.1.5:20000')).toBe(false)
    expect(shouldTransferOriginState('file:///tmp/login.html', 'https://192.168.1.5:20000')).toBe(false)
  })
})

describe('stringEntries', () => {
  it('keeps only string values from an untrusted payload', () => {
    expect(stringEntries({ a: '1', b: 2, c: null, d: { x: 1 } })).toEqual({ a: '1' })
    expect(stringEntries(null)).toEqual({})
    expect(stringEntries('nope')).toEqual({})
  })
})

describe('entriesToRestore', () => {
  it('fills only the keys the target is missing', () => {
    const snapshot = { theme: 'nord', 'clawbench_welcome_dismissed': 'true' }
    const existing = new Set(['theme'])
    expect(entriesToRestore(snapshot, (k) => existing.has(k))).toEqual({
      'clawbench_welcome_dismissed': 'true',
    })
  })

  it('ignores non-string values', () => {
    expect(entriesToRestore({ a: '1', b: 2 }, () => false)).toEqual({ a: '1' })
  })
})

describe('mirrorFor / withMirrorEntry', () => {
  const mirror: LocalStorageMirror = { 'https://a:1': { theme: 'nord' } }

  it('reads the entry for an origin, or an empty map', () => {
    expect(mirrorFor(mirror, 'https://a:1')).toEqual({ theme: 'nord' })
    expect(mirrorFor(mirror, 'https://b:1')).toEqual({})
    expect(mirrorFor(null, 'https://a:1')).toEqual({})
    expect(mirrorFor(mirror, '')).toEqual({})
  })

  it('replaces an entry without touching other origins', () => {
    const next = withMirrorEntry(mirror, 'https://b:1', { theme: 'dracula' })
    expect(next['https://a:1']).toEqual({ theme: 'nord' })
    expect(next['https://b:1']).toEqual({ theme: 'dracula' })
    // Does not mutate the input.
    expect(mirror['https://b:1']).toBeUndefined()
  })

  it('drops the entry when the page has no keys left', () => {
    expect(withMirrorEntry(mirror, 'https://a:1', {})).toEqual({})
  })

  it('is a no-op for an empty origin', () => {
    expect(withMirrorEntry(mirror, '', { theme: 'x' })).toEqual(mirror)
  })
})

describe('carryAcrossOrigin', () => {
  it('copies the old origin entry to the new origin on a scheme change', () => {
    const mirror: LocalStorageMirror = { 'http://192.168.1.5:20000': { theme: 'nord' } }
    const next = carryAcrossOrigin(mirror, 'http://192.168.1.5:20000/login', 'https://192.168.1.5:20000/')
    expect(next['https://192.168.1.5:20000']).toEqual({ theme: 'nord' })
    // The old slot stays — the user can still go back to http.
    expect(next['http://192.168.1.5:20000']).toEqual({ theme: 'nord' })
  })

  it('never overwrites a key the new origin already has', () => {
    const mirror: LocalStorageMirror = {
      'http://192.168.1.5:20000': { theme: 'nord', split: '0.6' },
      'https://192.168.1.5:20000': { theme: 'dracula' },
    }
    const next = carryAcrossOrigin(mirror, 'http://192.168.1.5:20000', 'https://192.168.1.5:20000')
    expect(next['https://192.168.1.5:20000']).toEqual({ theme: 'dracula', split: '0.6' })
  })

  it('returns the same object when nothing is carried', () => {
    const mirror: LocalStorageMirror = { 'http://192.168.1.5:20000': { theme: 'nord' } }
    // Different host: no transfer.
    expect(carryAcrossOrigin(mirror, 'http://192.168.1.5:20000', 'https://192.168.1.6:20000')).toBe(mirror)
    // Same origin: nothing to do.
    expect(carryAcrossOrigin(mirror, 'http://192.168.1.5:20000', 'http://192.168.1.5:20000')).toBe(mirror)
    // No source entry.
    expect(carryAcrossOrigin({}, 'http://192.168.1.5:20000', 'https://192.168.1.5:20000')).toEqual({})
  })
})
