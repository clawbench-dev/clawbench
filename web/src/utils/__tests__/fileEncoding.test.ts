import { describe, expect, it, beforeEach } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import {
  ENCODING_AUTO,
  ENCODING_OPTIONS,
  clearPreferredEncoding,
  getPreferredEncoding,
  reloadEncodingPreferences,
  setEncodingProjectRoot,
  setPreferredEncoding,
} from '@/utils/fileEncoding'

describe('fileEncoding preferences', () => {
  beforeEach(() => {
    localStorage.clear()
    setEncodingProjectRoot('')
    reloadEncodingPreferences()
  })

  it('defaults to auto for unknown files', () => {
    expect(getPreferredEncoding('src/a.txt')).toBe(ENCODING_AUTO)
    expect(getPreferredEncoding(null)).toBe(ENCODING_AUTO)
    expect(getPreferredEncoding('')).toBe(ENCODING_AUTO)
  })

  it('remembers a pick per file and leaves other files alone', () => {
    setPreferredEncoding('a.txt', 'GBK')
    expect(getPreferredEncoding('a.txt')).toBe('GBK')
    expect(getPreferredEncoding('b.txt')).toBe(ENCODING_AUTO)
  })

  it('auto clears the stored pick', () => {
    setPreferredEncoding('a.txt', 'GBK')
    setPreferredEncoding('a.txt', ENCODING_AUTO)
    expect(getPreferredEncoding('a.txt')).toBe(ENCODING_AUTO)
    expect(JSON.parse(localStorage.getItem('clawbench-file-encoding-by-path') || '{}')).toEqual({})
  })

  it('persists across reloads', () => {
    setPreferredEncoding('a.txt', 'Big5')
    reloadEncodingPreferences()
    expect(getPreferredEncoding('a.txt')).toBe('Big5')
  })

  it('clearPreferredEncoding drops one file', () => {
    setPreferredEncoding('a.txt', 'GBK')
    clearPreferredEncoding('a.txt')
    expect(getPreferredEncoding('a.txt')).toBe(ENCODING_AUTO)
  })

  it('exposes the shared option list with auto first', () => {
    expect(ENCODING_OPTIONS[0].value).toBe(ENCODING_AUTO)
    const values = ENCODING_OPTIONS.map(o => o.value)
    for (const v of ['UTF-8', 'GBK', 'GB18030', 'Big5', 'UTF-16LE', 'UTF-16BE', 'Shift_JIS', 'ISO-8859-7', 'Windows-1250']) {
      expect(values).toContain(v)
    }
  })

  it('isolates a project-relative path per project', () => {
    setEncodingProjectRoot('/projA')
    setPreferredEncoding('README.md', 'GBK')
    setEncodingProjectRoot('/projB')
    expect(getPreferredEncoding('README.md')).toBe(ENCODING_AUTO)
    setEncodingProjectRoot('/projA')
    expect(getPreferredEncoding('README.md')).toBe('GBK')
  })

  it('keeps an absolute path global across projects', () => {
    setEncodingProjectRoot('/projA')
    setPreferredEncoding('/etc/hosts', 'GBK')
    setEncodingProjectRoot('/projB')
    expect(getPreferredEncoding('/etc/hosts')).toBe('GBK')
  })

  it('normalizes backslashes in keys', () => {
    setPreferredEncoding('a\\b.txt', 'GBK')
    expect(getPreferredEncoding('a/b.txt')).toBe('GBK')
  })
})

describe('encoding option table mirrors the backend', () => {
  it('every frontend option is a name the backend accepts', () => {
    // Drift guard: the backend table is internal/filex/encoding.go. Adding a
    // frontend option the server rejects would show up as a 400 on pick.
    const goSrc = readFileSync(resolve(__dirname, '../../../../internal/filex/encoding.go'), 'utf8')
    const names = new Set<string>()
    for (const m of goSrc.matchAll(/\{name:\s*"([^"]+)"/g)) names.add(m[1])
    // The UTF labels are declared as constants (EncodingUTF8 = "UTF-8") and
    // referenced from the table by name, so collect those spellings too.
    for (const m of goSrc.matchAll(/\bEncoding\w+\s*=\s*"([^"]+)"/g)) names.add(m[1])
    expect(names.size).toBeGreaterThan(10)
    for (const opt of ENCODING_OPTIONS) {
      if (opt.value === ENCODING_AUTO) continue
      expect(names.has(opt.value), `backend has no encoding "${opt.value}"`).toBe(true)
    }
  })
})
