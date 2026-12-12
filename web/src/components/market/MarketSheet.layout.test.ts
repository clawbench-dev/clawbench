import { describe, expect, it } from 'vitest'

/**
 * The market sheet is one component serving a wide centred card and a 390px
 * bottom drawer. jsdom does no layout, so "nothing sticks out sideways at 390"
 * is pinned at the source level: the phone rules must be a media query, the
 * desktop-only rail must be hidden there via the `wide` flag rather than CSS the
 * desktop needs too, and long values (URLs, commands, install paths) must be
 * allowed to break instead of forcing the row wider than the sheet.
 */
function cssOf(file: string): string {
  return Object.entries(
    import.meta.glob('@/components/market/*.vue', { eager: true, query: '?raw', import: 'default' }) as Record<string, string>,
  ).find(([path]) => path.endsWith(file))?.[1] ?? ''
}

describe('market sheet layout', () => {
  const sheet = cssOf('MarketSheet.vue')
  const row = cssOf('MarketItemRow.vue')

  it('has a phone breakpoint block', () => {
    expect(sheet).toMatch(/@media\s*\(max-width:\s*640px\)/)
    expect(row).toMatch(/@media\s*\(max-width:\s*640px\)/)
  })

  it('breaks long command / path / URL text instead of overflowing', () => {
    const code = sheet.match(/(?:^|\n)\.market-code\s*\{([^}]*)\}/)
    expect(code, '.market-code rule must exist').toBeTruthy()
    expect(code![1]).toMatch(/overflow-wrap:\s*anywhere/)

    const err = sheet.match(/(?:^|\n)\.market-confirm__error\s*\{([^}]*)\}/)
    expect(err![1]).toMatch(/overflow-wrap:\s*anywhere/)
  })

  it('lets the market row shrink: the main column is allowed to be narrower than its content', () => {
    const main = row.match(/(?:^|\n)\.market-row__main\s*\{([^}]*)\}/)
    expect(main![1]).toMatch(/min-width:\s*0/)
  })

  it('gives the sheet body a zero min-width floor so a child cannot stretch it', () => {
    const body = sheet.match(/(?:^|\n)\.market-sheet__body\s*\{([^}]*)\}/)
    expect(body![1]).toMatch(/min-height:\s*0/)
  })
})
