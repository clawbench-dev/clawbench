import { describe, expect, it } from 'vitest'
import { defaultMemberName, memberNameError } from './memberNames'

describe('delegation member names', () => {
  it('rejects blank, duplicate, long and multiline names', () => {
    expect(memberNameError('   ', [])).toBe('nameRequired')
    expect(memberNameError('  Reviewer ', ['reviewer'])).toBe('nameDuplicate')
    expect(memberNameError('x'.repeat(33), [])).toBe('nameTooLong')
    expect(memberNameError('one\ntwo', [])).toBe('nameNewline')
    expect(memberNameError('审'.repeat(32), [])).toBe('')
  })

  it('adds an available suffix case-insensitively and keeps the name within 32 characters', () => {
    expect(defaultMemberName('Claude', [])).toBe('Claude')
    expect(defaultMemberName('Claude', [' claude ', 'CLAUDE 2'])).toBe('Claude 3')
    const long = 'x'.repeat(32)
    expect(defaultMemberName(long, [long])).toBe('x'.repeat(30) + ' 2')
  })
})
