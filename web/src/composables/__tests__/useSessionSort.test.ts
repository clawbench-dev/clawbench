import { describe, expect, it, vi, beforeEach } from 'vitest'
import { reactive } from 'vue'

const setLocalConfigMock = vi.hoisted(() => vi.fn())
const holder = vi.hoisted(() => ({ localConfig: null as null | Record<string, unknown> }))
vi.mock('@/composables/useSettingsConfig', () => {
  holder.localConfig = reactive({ sessionSortMode: 'recent', sessionSortEmptyLast: true })
  return { localConfig: holder.localConfig, setLocalConfig: setLocalConfigMock }
})

import {
  currentSessionSortMode,
  emptyLastEnabled,
  setSessionSortMode,
  setEmptyLast,
  useSessionSort,
} from '@/composables/useSessionSort'

function cfg() {
  return holder.localConfig as Record<string, unknown>
}

describe('useSessionSort', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    cfg().sessionSortMode = 'recent'
    cfg().sessionSortEmptyLast = true
  })

  it('defaults to recent with empty-last on', () => {
    expect(currentSessionSortMode()).toBe('recent')
    expect(emptyLastEnabled()).toBe(true)
  })

  it('falls back to recent for an unknown stored value', () => {
    cfg().sessionSortMode = 'bogus'
    expect(currentSessionSortMode()).toBe('recent')
  })

  it('keeps created / manual', () => {
    cfg().sessionSortMode = 'created'
    expect(currentSessionSortMode()).toBe('created')
    cfg().sessionSortMode = 'manual'
    expect(currentSessionSortMode()).toBe('manual')
  })

  it('builds the query params for the list endpoints', () => {
    const { params } = useSessionSort()
    expect(params.value).toEqual({ sort: 'recent', empty_last: '1' })

    cfg().sessionSortMode = 'created'
    cfg().sessionSortEmptyLast = false
    expect(params.value).toEqual({ sort: 'created' })
  })

  it('writes through setLocalConfig', () => {
    setSessionSortMode('manual')
    expect(setLocalConfigMock).toHaveBeenCalledWith('sessionSortMode', 'manual')
    setEmptyLast(false)
    expect(setLocalConfigMock).toHaveBeenCalledWith('sessionSortEmptyLast', false)
  })
})
