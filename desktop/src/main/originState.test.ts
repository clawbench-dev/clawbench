import { describe, expect, it } from 'vitest'
import {
  consumePendingOriginState,
  entriesToRestore,
  originOf,
  shouldTransferOriginState,
  stringEntries,
} from './originState'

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
  it('fills only the keys the new origin is missing', () => {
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

describe('consumePendingOriginState', () => {
  it('hands the snapshot to its origin once and clears the slot', () => {
    const pending = { origin: 'https://192.168.1.5:20000', data: { theme: 'nord' } }
    const first = consumePendingOriginState(pending, 'https://192.168.1.5:20000')
    expect(first.data).toEqual({ theme: 'nord' })
    expect(first.rest).toBeNull()
    // A later reload of the same origin must not re-fill keys the user cleared.
    expect(consumePendingOriginState(first.rest, 'https://192.168.1.5:20000').data).toBeNull()
  })

  it('leaves the slot alone for another origin', () => {
    const pending = { origin: 'https://192.168.1.5:20000', data: { theme: 'nord' } }
    const res = consumePendingOriginState(pending, 'http://127.0.0.1:20000')
    expect(res.data).toBeNull()
    expect(res.rest).toBe(pending)
  })

  it('is a no-op when nothing is waiting', () => {
    expect(consumePendingOriginState(null, 'https://192.168.1.5:20000')).toEqual({ data: null, rest: null })
  })
})
