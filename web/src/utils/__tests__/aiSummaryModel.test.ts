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
})
