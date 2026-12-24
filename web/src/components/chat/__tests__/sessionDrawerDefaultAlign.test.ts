import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * The "默认" badge / set-default star must sit flush against the row's right
 * edge in EVERY tab of the session settings drawer — not directly after the
 * option label.
 *
 * Measured in a real browser (Chrome, 800px panel, row padding 14px):
 *
 *   tab    non-default star right   default badge right   row right
 *   模型   786                      786                   786   ✓
 *   思考    84                      132                   786   ✗
 *   模式   126                      211                   786   ✗
 *   协议   110                      141                   786   ✗
 *
 * The model tab happened to be correct by accident: its label lives inside a
 * `flex: 1` wrapper (now the shared ModelRow component), which absorbs the free
 * space and shoves the trailing slot to the right. The thinking / mode /
 * transport tabs render a bare `.model-item-name` with no growth, so the
 * badge/star just trails the text wherever it ends.
 *
 * The fix right-aligns the trailing slot itself (`margin-left: auto`), which is
 * independent of what precedes it — so it holds for all four tabs.
 *
 * jsdom has no CSS engine, so check the rules here. SessionDrawer.test.ts
 * checks the rendered badge and star are direct siblings of ModelRow.
 */
describe('session settings drawer: default badge is right-aligned in every tab', () => {
  const source = readWebFile('src/components/chat/SessionDrawer.vue')

  /** Extract the declaration block of a single class rule. */
  function ruleBlock(selector: string): string {
    const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
    const m = source.match(new RegExp(`(?:^|\\n)\\s*${escaped}\\s*\\{([\\s\\S]*?)\\}`))
    expect(m, `rule ${selector} should exist`).not.toBeNull()
    return m![1]
  }

  it.each([
    ['default badge', '.default-label'],
    ['set-default star', '.set-default-btn'],
  ])('%s right-aligns itself in the row', (_name, selector) => {
    const block = ruleBlock(selector)
    // `margin-left: auto` is what pushes the trailing slot to the right edge
    // regardless of the label width. Without it the badge trails the text.
    expect(block, `${selector} must right-align via auto margin`).toMatch(
      /margin-left:\s*auto/,
    )
    // It must also never shrink, or a long label would squeeze it and break the
    // shared right edge.
    expect(block, `${selector} must not shrink`).toMatch(/flex-shrink:\s*0/)
  })
})
