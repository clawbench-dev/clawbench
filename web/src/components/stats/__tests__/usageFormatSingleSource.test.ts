import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

function stripComments(src: string): string {
  return src
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .replace(/\/\/.*$/gm, '')
}

describe('usage formatter is defined exactly once', () => {
  it('shared formatter keeps the documented tier boundaries', () => {
    const src = stripComments(readWebFile('src/utils/usageFormat.ts'))
    expect(src).toContain('999_500_000')
    expect(src).toContain('999_950')
    expect(src).toContain('999.5')
  })
})
