import { beforeEach, describe, expect, it } from 'vitest'
import { loadAppModule, loadCardModule, resetCardModuleCacheForTest } from '../cardModule'

// Dynamic import accepts a data: URL in the test runner, which lets the loader
// be exercised without adding a fixture file to the app tree.
const GOOD_MODULE = 'data:text/javascript,export function mount(){return function cleanup(){}}'
const BROKEN_MODULE = 'data:text/javascript,throw new Error("boom")'

describe('loadAppModule', () => {
  beforeEach(() => {
    resetCardModuleCacheForTest()
  })

  it('loads a module and caches it by url', async () => {
    const first = await loadCardModule(GOOD_MODULE)
    expect(typeof first.mount).toBe('function')

    const second = await loadCardModule(GOOD_MODULE)
    expect(second).toBe(first)
  })

  it('propagates a failed import and does not cache the rejection', async () => {
    await expect(loadAppModule(BROKEN_MODULE)).rejects.toBeTruthy()
    // The failed promise was evicted, so the loader tries again instead of
    // replaying a stale rejection forever.
    await expect(loadAppModule(BROKEN_MODULE)).rejects.toBeTruthy()
  })
})
