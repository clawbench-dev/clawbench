import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * The tool pill's TITLE is one line.
 *
 * `toolDisplayName` falls through to the raw wire name for anything the
 * built-in table does not know — MCP tools (`mcp__acme__deploy`), custom ACP
 * tools, and sub-agent type names — and those can be arbitrarily long. The
 * name had no single-line rule at all, so a long one WRAPPED: the pill grew to
 * two lines tall, and its height jumped as a streaming run moved from step to
 * step.
 *
 * jsdom applies no SFC styles, so this is a source contract: the declaration
 * that does the work (`nowrap` + `overflow: hidden` + `text-overflow:
 * ellipsis`) plus the flex condition without which it never fires
 * (`min-width: 0`, or the flex item refuses to shrink below its text).
 */

const BLOCKS = 'src/components/chat/ContentBlocks.vue'

/** The single rule whose selector is exactly `selector` (anchored on `{`). */
function rule(src: string, selector: string): string | undefined {
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  for (const block of src.matchAll(/<style([^>]*)>([\s\S]*?)<\/style>/g)) {
    const m = block[2].match(new RegExp(`${escaped}\\s*\\{([^}]*)\\}`))
    if (m) return m[1]
  }
  return undefined
}

const source = readWebFile(BLOCKS)

const SELECTORS = [
  '.chat-tool-call .tool-name',
  '.content-blocks .tool-detail.chat-inline-card .chat-card-strip .tool-name',
]

describe('tool pill title truncates instead of wrapping', () => {
  for (const selector of SELECTORS) {
    it(`${selector} stays on one line`, () => {
      const body = rule(source, selector)
      expect(body, `missing "${selector}"`).toBeDefined()
      expect(body, 'a long name must not wrap').toMatch(/white-space:\s*nowrap/)
      expect(body, 'the clipped text needs an ellipsis').toMatch(/text-overflow:\s*ellipsis/)
      expect(body).toMatch(/overflow:\s*hidden/)
    })

    it(`${selector} is allowed to shrink`, () => {
      const body = rule(source, selector)!
      // Without min-width: 0 a flex item refuses to go below its content, so
      // the ellipsis never fires and the name pushes the row's tail out.
      expect(body).toMatch(/min-width:\s*0/)
      expect(body, 'a fixed flex-shrink: 0 defeats the truncation').not.toMatch(
        /flex-shrink:\s*0\s*[;}]/,
      )
    })
  }
})
