import { describe, expect, it } from 'vitest'
import { getBackendDisplayName } from '@/utils/backendNames'

describe('getBackendDisplayName', () => {
  it('returns display names for known backends', () => {
    expect(getBackendDisplayName('claude')).toBe('Claude')
    expect(getBackendDisplayName('codebuddy')).toBe('Codebuddy')
    expect(getBackendDisplayName('opencode')).toBe('OpenCode')
    expect(getBackendDisplayName('deepseek')).toBe('CodeWhale')
    expect(getBackendDisplayName('dsh')).toBe('DeepSeek Harness')
    expect(getBackendDisplayName('hermes')).toBe('Hermes Agent')
    expect(getBackendDisplayName('cursor')).toBe('Cursor')
    expect(getBackendDisplayName('commandcode')).toBe('Command Code')
    expect(getBackendDisplayName('openclaw')).toBe('OpenClaw')
    expect(getBackendDisplayName('qodercn')).toBe('Qoder CN')
    expect(getBackendDisplayName('qwen')).toBe('Qwen Code')
    expect(getBackendDisplayName('cline')).toBe('Cline')
    expect(getBackendDisplayName('copilot')).toBe('GitHub Copilot')
    expect(getBackendDisplayName('minimax')).toBe('MiniMax Code')
    expect(getBackendDisplayName('kiro')).toBe('Kiro')
    expect(getBackendDisplayName('trae')).toBe('TRAE')
    expect(getBackendDisplayName('doubao')).toBe('Doubao')
    expect(getBackendDisplayName('builtin')).toBe('ClawBench Agent')
  })

  it('falls back to the backend id for unknown backends', () => {
    expect(getBackendDisplayName('unknown-backend')).toBe('unknown-backend')
    expect(getBackendDisplayName('')).toBe('')
  })
})
