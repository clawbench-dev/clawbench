import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

/**
 * The skills and MCP settings pages are single-card lists: the list must take
 * the remaining height of the page and scroll itself, instead of stopping at a
 * fixed 560dp cap and leaving the bottom of the screen empty.
 *
 * jsdom has no layout engine, so this is a source-sniffing contract: the
 * category opts into the fill mode, and both list components drop the cap.
 */
function readSource(relPath: string): string {
  for (const base of [process.cwd(), join(process.cwd(), 'web')]) {
    try {
      return readFileSync(join(base, relPath), 'utf8')
    } catch {
      // try the next candidate root
    }
  }
  throw new Error(`${relPath} not found from cwd: ` + process.cwd())
}

const CATEGORY = 'src/components/settings/SettingsCategory.vue'
const MCP = 'src/components/settings/MCPSetting.vue'
const SKILLS = 'src/components/settings/SkillsDiscoveredSetting.vue'

describe('skills / MCP settings pages fill the available height', () => {
  it('marks both categories as fill mode and lets the card flex down', () => {
    const src = readSource(CATEGORY)
    expect(src).toContain("props.categoryId === 'skills' || props.categoryId === 'mcp'")
    expect(src).toContain("'settings-category--fill': fillsHeight")
    expect(src).toContain("'settings-card--fill': fillsHeight")
    // The fill chain: category → card → card body → panel → list.
    expect(src).toMatch(/\.settings-category--fill\s*\{[^}]*height: 100%/s)
    expect(src).toMatch(/:deep\(\.settings-card--fill\)\s*\{[^}]*flex: 1 1 auto/s)
  })

  it('MCP list has no fixed height cap and grows into the slack', () => {
    const src = readSource(MCP)
    const block = src.match(/\.mcp-list\s*\{([^}]*)\}/)![1]
    expect(block).toContain('flex: 1 1 auto')
    expect(block).toContain('max-height: none')
    expect(src).not.toContain('max-height: calc(560 * var(--dp))')
    // Rows must not be squashed when the list is longer than the screen.
    expect(src).toMatch(/\.mcp-list > \*\s*\{[^}]*flex-shrink: 0/s)
  })

  it('skills list has no fixed height cap and grows into the slack', () => {
    const src = readSource(SKILLS)
    const block = src.match(/\.skills-discovered__list\s*\{([^}]*)\}/)![1]
    expect(block).toContain('flex: 1 1 auto')
    expect(block).toContain('max-height: none')
    expect(src).not.toContain('max-height: calc(560 * var(--dp))')
    expect(src).toMatch(/\.skills-discovered__list > \*\s*\{[^}]*flex-shrink: 0/s)
  })
})
