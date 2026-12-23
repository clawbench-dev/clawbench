import { describe, expect, it } from 'vitest'
import { isActiveRun, runStatusKey, runStatusTone } from '@/components/workflow/api'

describe('workflow paused status', () => {
  it('keeps polling a paused run (it can still be resumed/changed elsewhere)', () => {
    expect(isActiveRun('paused')).toBe(true)
  })

  it('has a label and waiting tone', () => {
    expect(runStatusKey('paused')).toBe('paused')
    expect(runStatusTone('paused')).toBe('waiting')
  })
})
