import { describe, expect, it } from 'vitest'
import { buildRunTrack, MAX_TRACK_DOTS } from '@/components/workflow/runTrack'

describe('buildRunTrack', () => {
  it('maps one dot per node and fills the finished ones', () => {
    const dots = buildRunTrack({ status: 'running', totalNodes: 4, doneNodes: 2 })
    expect(dots.map((d) => d.state)).toEqual(['done', 'done', 'active', 'todo'])
  })

  it('has no active dot once the run finished', () => {
    expect(buildRunTrack({ status: 'succeeded', totalNodes: 3, doneNodes: 3 }).map((d) => d.state))
      .toEqual(['done', 'done', 'done'])
  })

  it('marks the stuck node red', () => {
    expect(buildRunTrack({ status: 'failed', totalNodes: 3, doneNodes: 1 }).map((d) => d.state))
      .toEqual(['done', 'failed', 'todo'])
  })

  it('treats waiting states as still on the current node', () => {
    expect(buildRunTrack({ status: 'waiting_input', totalNodes: 2, doneNodes: 0 }).map((d) => d.state))
      .toEqual(['active', 'todo'])
  })

  it('caps the dot count but keeps the fill proportional', () => {
    const dots = buildRunTrack({ status: 'running', totalNodes: 20, doneNodes: 10 })
    expect(dots).toHaveLength(MAX_TRACK_DOTS)
    // 20 步画 8 个点，前 4 个点代表第 0/2/5/7 步之前的部分 → 已完成的 10 步覆盖它们。
    expect(dots.slice(0, 4).every((d) => d.state === 'done')).toBe(true)
    expect(dots[4].state).toBe('active')
    expect(dots.slice(5).every((d) => d.state === 'todo')).toBe(true)
  })

  it('returns nothing without nodes', () => {
    expect(buildRunTrack(null)).toEqual([])
    expect(buildRunTrack({ status: 'running', totalNodes: 0, doneNodes: 0 })).toEqual([])
  })
})
