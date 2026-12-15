import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * The single-count `×1` badge drops the ×'s left margin so glyph and count
 * read as one unit. jsdom does not compute the cascade, so guard the source
 * order: the override must come after the base `.verdict-x` rule and carry a
 * selector at least as specific (same specificity → later wins).
 */
const contentBlocks = readWebFile('src/components/chat/ContentBlocks.vue')

describe('ContentBlocks — single-count verdict badge drops the × margin', () => {
  it('declares the override after `.verdict-x` with a winning selector', () => {
    const base = contentBlocks.search(/\.tool-group-verdict\s+\.verdict-x\s*\{/)
    const override = contentBlocks.search(/\.tool-group-verdict\s+\.verdict-x\.verdict-x-one\s*\{/)
    expect(base, 'base .verdict-x rule must exist').toBeGreaterThan(-1)
    expect(override, 'override rule must exist').toBeGreaterThan(-1)
    expect(override, 'override must follow the base rule').toBeGreaterThan(base)
    const body = contentBlocks.slice(override, contentBlocks.indexOf('}', override))
    expect(body).toMatch(/margin-left:\s*0\b/)
  })
})
