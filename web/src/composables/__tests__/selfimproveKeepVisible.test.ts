import { describe, expect, it } from 'vitest'
import plugin from '@/plugins/selfimprove/plugin'

// The self-improvement tab stays when the feature is off: its panel is the
// place that explains how to turn it back on. cmd/server's frontend-contract
// test pins the backend half (KeepVisibleWhenDisabled); this pins the front
// half so a refactor cannot silently drop either.
describe('selfimprove plugin keeps its tab when the switch is off', () => {
  it('declares the server switch and opts out of hiding', () => {
    expect(plugin.feature).toBe('self_improve.enabled')
    expect(plugin.keepVisibleWhenDisabled).toBe(true)
  })
})
