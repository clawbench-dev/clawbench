import { describe, it, expect, beforeEach } from 'vitest'
import {
  _resetBrowserOpenForTest,
  parkBrowserUrl,
  takeBrowserUrl,
} from '@/composables/useBrowserOpen'

/**
 * The parked URL: a forwarded port asks the browser tab to open something, and
 * the tab may not be mounted yet (it is lazily loaded). Same pattern as
 * `useMailOpen` — park it, the mount takes it once.
 */

beforeEach(() => {
  _resetBrowserOpenForTest()
})

describe('useBrowserOpen', () => {
  it('takes back exactly what was parked', () => {
    parkBrowserUrl('http://localhost:3000/')
    expect(takeBrowserUrl()).toBe('http://localhost:3000/')
  })

  it('is consumed once', () => {
    parkBrowserUrl('http://localhost:3000/')
    expect(takeBrowserUrl()).toBe('http://localhost:3000/')
    expect(takeBrowserUrl()).toBeNull()
  })

  it('returns null when nothing was parked', () => {
    expect(takeBrowserUrl()).toBeNull()
  })

  it('ignores an empty url', () => {
    parkBrowserUrl('')
    expect(takeBrowserUrl()).toBeNull()
  })

  it('the later request wins', () => {
    parkBrowserUrl('http://localhost:3000/')
    parkBrowserUrl('http://localhost:4000/x')
    expect(takeBrowserUrl()).toBe('http://localhost:4000/x')
  })
})
