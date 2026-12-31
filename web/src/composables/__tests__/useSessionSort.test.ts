import { describe, expect, it, vi, beforeEach } from 'vitest'
import { reactive } from 'vue'

const setLocalConfigMock = vi.hoisted(() => vi.fn())
const holder = vi.hoisted(() => ({ localConfig: null as null | Record<string, unknown> }))
vi.mock('@/composables/useSettingsConfig', () => {
  holder.localConfig = reactive({ sessionSortMode: 'recent', sessionHideEmpty: false, sessionGroupByProject: true })
  return { localConfig: holder.localConfig, setLocalConfig: setLocalConfigMock }
})

import {
  currentSessionSortMode,
  hideEmptyEnabled,
  groupByProjectEnabled,
  setSessionSortMode,
  setHideEmpty,
  setGroupByProject,
  useSessionSort,
} from '@/composables/useSessionSort'

function cfg() {
  return holder.localConfig as Record<string, unknown>
}

describe('useSessionSort', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    cfg().sessionSortMode = 'recent'
    cfg().sessionHideEmpty = false
    cfg().sessionGroupByProject = true
  })

  it('defaults to recent with hide-empty off', () => {
    expect(currentSessionSortMode()).toBe('recent')
    expect(hideEmptyEnabled()).toBe(false)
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
    expect(params.value).toEqual({ sort: 'recent' })

    cfg().sessionSortMode = 'created'
    cfg().sessionHideEmpty = true
    expect(params.value).toEqual({ sort: 'created', hide_empty: '1' })
  })

  it('writes through setLocalConfig', () => {
    setSessionSortMode('manual')
    expect(setLocalConfigMock).toHaveBeenCalledWith('sessionSortMode', 'manual')
    setHideEmpty(true)
    expect(setLocalConfigMock).toHaveBeenCalledWith('sessionHideEmpty', true)
  })

  it('defaults group-by-project to on, exposes it, and writes it back', () => {
    expect(groupByProjectEnabled()).toBe(true)
    const { groupByProject } = useSessionSort()
    expect(groupByProject.value).toBe(true)
    setGroupByProject(false)
    expect(setLocalConfigMock).toHaveBeenCalledWith('sessionGroupByProject', false)
    // group_by_project is added by the global list only, never to params.
    expect(useSessionSort().params.value).toEqual({ sort: 'recent' })
  })
})
