import { describe, it, expect } from 'vitest'
import {
  SEARCH_BASE_URL,
  browserErrorReason,
  normalizeAddressInput,
} from '@/utils/browserAddress'

/**
 * The address bar's two pure decisions: what a typed string turns into, and what
 * a failed load is called in words a user understands.
 */

describe('normalizeAddressInput', () => {
  it('leaves a full URL alone', () => {
    expect(normalizeAddressInput('https://example.com/a?b=c')).toBe('https://example.com/a?b=c')
    expect(normalizeAddressInput('http://localhost:3000/')).toBe('http://localhost:3000/')
  })

  it('adds https:// to a bare domain', () => {
    expect(normalizeAddressInput('example.com')).toBe('https://example.com')
    expect(normalizeAddressInput('docs.python.org/3/')).toBe('https://docs.python.org/3/')
  })

  it('uses http for local and private addresses', () => {
    // These machines almost never have a certificate; https would just fail.
    expect(normalizeAddressInput('localhost:3000')).toBe('http://localhost:3000')
    expect(normalizeAddressInput('localhost:8080/api/x')).toBe('http://localhost:8080/api/x')
    expect(normalizeAddressInput('127.0.0.1:5173')).toBe('http://127.0.0.1:5173')
    expect(normalizeAddressInput('192.168.1.20:80')).toBe('http://192.168.1.20:80')
    expect(normalizeAddressInput('10.0.0.5')).toBe('http://10.0.0.5')
  })

  it('treats anything with a space as a search', () => {
    expect(normalizeAddressInput('天气 预报')).toBe(
      SEARCH_BASE_URL + encodeURIComponent('天气 预报'),
    )
  })

  it('treats a bare word as a search', () => {
    // Before this, "天气" became https://天气 and simply failed to open.
    expect(normalizeAddressInput('天气')).toBe(SEARCH_BASE_URL + encodeURIComponent('天气'))
    expect(normalizeAddressInput('vitest')).toBe(SEARCH_BASE_URL + 'vitest')
  })

  it('returns an empty string for an empty input', () => {
    expect(normalizeAddressInput('')).toBe('')
    expect(normalizeAddressInput('   ')).toBe('')
  })

  it('trims surrounding whitespace', () => {
    expect(normalizeAddressInput('  example.com  ')).toBe('https://example.com')
  })
})

describe('browserErrorReason', () => {
  it('maps the common Chromium codes to a readable reason', () => {
    expect(browserErrorReason(-105)).toBe('nameNotResolved')
    expect(browserErrorReason(-106)).toBe('offline')
    expect(browserErrorReason(-7)).toBe('timeout')
    expect(browserErrorReason(-102)).toBe('refused')
    expect(browserErrorReason(-200)).toBe('certificate')
  })

  it('falls back to unknown rather than guessing', () => {
    expect(browserErrorReason(0)).toBe('unknown')
    expect(browserErrorReason(-999)).toBe('unknown')
  })
})
