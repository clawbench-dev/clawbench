import { describe, expect, it } from 'vitest'
import { isSummaryModelConfigured } from '@/utils/aiSummaryModel'

describe('isSummaryModelConfigured', () => {
  it('is false when there is no server config at all', () => {
    expect(isSummaryModelConfigured(undefined)).toBe(false)
  })

  it('is false when the config has no helper_model block', () => {
    expect(isSummaryModelConfigured({ chat: { recommend_enabled: true } })).toBe(false)
  })

  it('is false when helper_model has no provider binding', () => {
    expect(isSummaryModelConfigured({ helper_model: { model: 'gpt-4o-mini' } })).toBe(false)
  })

  it('is false when provider_id is 0 or missing', () => {
    expect(isSummaryModelConfigured({ helper_model: { provider_id: 0 } })).toBe(false)
    expect(isSummaryModelConfigured({ helper_model: { provider_id: null } })).toBe(false)
  })

  it('is true when a provider is bound', () => {
    expect(isSummaryModelConfigured({ helper_model: { provider_id: 7 } })).toBe(true)
  })

  it('accepts a scene-specific binding when the general model is empty', () => {
    const cfg = { helper_model: { tasks: { auto_rename: { provider_id: 7, model: 'm' } } } }
    expect(isSummaryModelConfigured(cfg)).toBe(false)
    expect(isSummaryModelConfigured(cfg, 'auto_rename')).toBe(true)
    expect(isSummaryModelConfigured(cfg, 'translate')).toBe(false)
  })

  it('ignores a cleared or invalid scene entry', () => {
    expect(isSummaryModelConfigured({ helper_model: { tasks: { app_ask: null } } }, 'app_ask')).toBe(false)
    expect(
      isSummaryModelConfigured({ helper_model: { tasks: { app_ask: { provider_id: 0 } } } }, 'app_ask'),
    ).toBe(false)
  })
})
