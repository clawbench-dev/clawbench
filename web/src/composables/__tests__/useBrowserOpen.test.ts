import { describe, it, expect, beforeEach } from 'vitest'
import {
  _resetBrowserOpenForTest,
  parkBrowserUrl,
  takeBrowserRequest,
} from '@/composables/useBrowserOpen'

/**
 * The parked request: a forwarded port (or a target="_blank" link inside the
 * page) asks the browser tab to open something, and the tab may not be mounted
 * yet (it is lazily loaded). Same pattern as `useMailOpen` — park it, the mount
 * takes it once.
 */

beforeEach(() => {
  _resetBrowserOpenForTest()
})

describe('useBrowserOpen', () => {
  it('takes back exactly what was parked', () => {
    parkBrowserUrl('http://localhost:3000/')
    expect(takeBrowserRequest()).toEqual({ url: 'http://localhost:3000/', newTab: false })
  })

  it('carries the "open in a new tab" flag through', () => {
    parkBrowserUrl('https://example.com/x', true)
    expect(takeBrowserRequest()).toEqual({ url: 'https://example.com/x', newTab: true })
  })

  it('is consumed once', () => {
    parkBrowserUrl('http://localhost:3000/')
    expect(takeBrowserRequest()).not.toBeNull()
    expect(takeBrowserRequest()).toBeNull()
  })

  it('returns null when nothing was parked', () => {
    expect(takeBrowserRequest()).toBeNull()
  })

  it('ignores an empty url', () => {
    parkBrowserUrl('')
    expect(takeBrowserRequest()).toBeNull()
  })

  it('the later request wins', () => {
    parkBrowserUrl('http://localhost:3000/')
    parkBrowserUrl('http://localhost:4000/x')
    expect(takeBrowserRequest()?.url).toBe('http://localhost:4000/x')
  })
})
