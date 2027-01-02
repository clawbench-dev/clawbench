import { describe, expect, it, beforeEach } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import {
  applyContentFontScales,
  resolveContentFontScale,
  CONTENT_FONT_SCALE_MIN,
  CONTENT_FONT_SCALE_MAX,
  CONTENT_FONT_SCALE_STEP,
  CONTENT_FONT_SCALE_DEFAULT,
} from '@/utils/contentFontScale'

describe('resolveContentFontScale', () => {
  it('keeps values on the 10% grid', () => {
    expect(resolveContentFontScale(1)).toBe(1)
    expect(resolveContentFontScale(1.5)).toBe(1.5)
    expect(resolveContentFontScale(0.5)).toBe(0.5)
    expect(resolveContentFontScale(2)).toBe(2)
  })

  it('clamps out-of-range values to the slider bounds', () => {
    expect(resolveContentFontScale(0.1)).toBe(CONTENT_FONT_SCALE_MIN)
    expect(resolveContentFontScale(9)).toBe(CONTENT_FONT_SCALE_MAX)
  })

  it('snaps off-grid values to the nearest step', () => {
    expect(resolveContentFontScale(1.24)).toBe(1.2)
    expect(resolveContentFontScale(1.26)).toBe(1.3)
  })

  it('falls back to 100% for unusable values', () => {
    expect(resolveContentFontScale(undefined)).toBe(CONTENT_FONT_SCALE_DEFAULT)
    expect(resolveContentFontScale(null)).toBe(CONTENT_FONT_SCALE_DEFAULT)
    expect(resolveContentFontScale('abc')).toBe(CONTENT_FONT_SCALE_DEFAULT)
    expect(resolveContentFontScale(0)).toBe(CONTENT_FONT_SCALE_DEFAULT)
    expect(resolveContentFontScale(-1)).toBe(CONTENT_FONT_SCALE_DEFAULT)
  })

  it('exports a slider grid that reaches both bounds', () => {
    expect((CONTENT_FONT_SCALE_MAX - CONTENT_FONT_SCALE_MIN) / CONTENT_FONT_SCALE_STEP)
      .toBeCloseTo(Math.round((CONTENT_FONT_SCALE_MAX - CONTENT_FONT_SCALE_MIN) / CONTENT_FONT_SCALE_STEP))
  })
})

describe('applyContentFontScales', () => {
  beforeEach(() => {
    document.documentElement.style.removeProperty('--chat-font-scale')
    document.documentElement.style.removeProperty('--file-font-scale')
  })

  it('writes both scales onto the root element', () => {
    applyContentFontScales(1.4, 0.8)
    expect(document.documentElement.style.getPropertyValue('--chat-font-scale')).toBe('1.4')
    expect(document.documentElement.style.getPropertyValue('--file-font-scale')).toBe('0.8')
  })

  it('normalises invalid values to 100%', () => {
    applyContentFontScales('bad', 5)
    expect(document.documentElement.style.getPropertyValue('--chat-font-scale')).toBe('1')
    expect(document.documentElement.style.getPropertyValue('--file-font-scale')).toBe('2')
  })
})

describe('content font scale CSS scoping', () => {
  const css = readFileSync(join(__dirname, '../../../css/content.css'), 'utf8')

  it('scales chat reading content with --chat-font-scale', () => {
    expect(css).toMatch(/\.chat-message \.md-seg[\s\S]*?--chat-font-scale/)
    expect(css).toMatch(/\.chat-message \.md-seg\s*\{[^}]*font-size:\s*var\(--font-size-md\)/)
  })

  it('scales file preview content with --file-font-scale', () => {
    for (const selector of ['.markdown-preview', '.md-preview-content', '.code-preview-content', '.cm-viewer .cm-scroller', '.table-preview .dt-scroll', '.git-diff-scroll']) {
      expect(css).toContain(selector)
    }
    expect(css).toMatch(/\.markdown-preview,[\s\S]*?--file-font-scale/)
  })

  it('scales quick code preview line height with the file font preference', () => {
    const codeCss = readFileSync(join(__dirname, '../../../src/assets/code-link-preview.css'), 'utf8')
    expect(codeCss).toContain('line-height: calc(20 * var(--dp) * var(--file-font-scale, 1))')
  })
})
