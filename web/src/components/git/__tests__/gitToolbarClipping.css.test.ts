import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

/**
 * Regression guard: the git history toolbar must never clip its buttons.
 *
 * Why this exists: on a phone the header row is narrow, and the two pickers
 * (project, branch) used to be unsquashable (`flex: none`), so a long branch
 * name claimed its full 190dp and left the ActionBar about 20px. The bar's own
 * `overflow: hidden` then cut the row's FIRST button — the search icon — in
 * half at the START edge, because a right-aligned overflowing row spills
 * outwards on the start side, where the clip is.
 *
 * Two rules make it impossible:
 *   1. the pickers may shrink (their text ellipsizes inside the chip);
 *   2. the ActionBar keeps a floor of one button + the "more" button, so it
 *      can never be narrower than what it must be able to show.
 *
 * jsdom has no CSS engine, so these are source checks — the same pattern as
 * actionBarVisualContract.test.ts / gitHistoryChrome.css.test.ts.
 */

function readWebFile(relPath: string): string {
  for (const base of [process.cwd(), join(process.cwd(), 'web')]) {
    try {
      return readFileSync(join(base, relPath), 'utf8')
    } catch {
      // try the next candidate root
    }
  }
  throw new Error(`${relPath} not found from cwd: ` + process.cwd())
}

/** Strip comments so a commented-out rule can never satisfy an assertion. */
function stripComments(css: string): string {
  return css.replace(/\/\*[\s\S]*?\*\//g, '')
}

/** The declaration block of the first rule whose selector is exactly `.cls`. */
function baseRule(css: string, cls: string): string | null {
  const m = stripComments(css).match(
    new RegExp(`(?:^|[\\n},])\\s*\\.${cls}\\s*\\{([^}]*)\\}`),
  )
  return m ? m[1] : null
}

const commitList = readWebFile('src/components/git/GitCommitList.vue')
const actionBar = readWebFile('src/components/common/ActionBar.vue')
const componentsCss = readWebFile('css/components.css')

describe('the git toolbar gives way instead of clipping its buttons', () => {
  it('lets the pickers shrink so their names ellipsize', () => {
    for (const cls of ['branch-picker', 'branch-chip']) {
      const decls = baseRule(commitList, cls)
      expect(decls, `.${cls} rule must exist`).not.toBeNull()
      expect(decls, `.${cls} must be allowed to shrink`).toMatch(/flex:\s*0 1 auto/)
      expect(decls, `.${cls} must not be pinned to its content width`).not.toMatch(
        /flex:\s*none/,
      )
    }
    // A shrinking chip needs a floor of its own, or it collapses to nothing.
    // It is a SMALL floor, not `min-width: 0`: the branch name is one unbroken
    // token, so with `0` the chip still froze at its max-width and the buttons
    // were painted over the count badge (measured, 390px wide, multi-repo +
    // long branch: the ActionBar got 7px).
    const chip = baseRule(commitList, 'branch-chip')
    expect(chip, '.branch-chip must declare a floor').toMatch(
      /min-width:\s*calc\(64 \* var\(--dp\)\)/,
    )
    // Exactly one `min-width` in that rule — a second one later in the block
    // silently wins (it did: `min-width: 0` cancelled the floor above it).
    expect(
      (chip!.match(/min-width\s*:/g) ?? []).length,
      '.branch-chip must declare min-width once',
    ).toBe(1)
    // The name is what absorbs the shrink.
    const name = baseRule(commitList, 'branch-chip-name')
    expect(name).toMatch(/text-overflow:\s*ellipsis/)
    expect(name).toMatch(/min-width:\s*0/)
  })

  it('keeps the toolbar on one row', () => {
    expect(baseRule(commitList, 'git-toolbar')).toMatch(/flex-wrap:\s*nowrap/)
  })
})

describe('the toolbar reads as two groups, not four islands', () => {
  it('lets the buttons claim the remainder so only one gap is left over', () => {
    // `.drilldown-header` is `justify-content: space-between`. A bar that does
    // not grow claims only its buttons' width, so the free space is split into
    // three equal gaps: repo→branch, branch→count, count→buttons. Measured on a
    // 1200px panel that is ~200px of air in a 36px header.
    const decls = baseRule(commitList, 'git-actions')
    expect(decls, '.git-actions rule must exist').not.toBeNull()
    expect(decls, 'the bar must fill the remainder of the row').toMatch(/flex:\s*1 1 auto/)
    expect(decls, 'the pickers already own their own spacing').not.toMatch(
      /justify-content/,
    )
  })

  it('keeps the wide-screen window controls from covering the buttons', () => {
    // The controls are an overlay (App.vue `.panel-head`), so the header has to
    // reserve their corner itself; there is no flow to push against.
    const scoped = stripComments(commitList)
    const m = scoped.match(
      /:global\(\.col-left--chrome\)\s+\.git-actions\s*\{([^}]*)\}/,
    )
    expect(m, 'the chrome-scoped reservation must exist').not.toBeNull()
    expect(m![1], 'reservation must cover the two control cells').toMatch(
      /padding-right:\s*calc\(53 \* var\(--dp\) \+ var\(--space-2\)\)/,
    )
  })

  it('reserves nothing when there are no window controls', () => {
    // Narrow / single-column layouts never get `.col-left--chrome`, and the
    // reservation must not leak into them: it would shift the buttons away
    // from an edge that is free.
    const decls = baseRule(commitList, 'git-actions')!
    expect(decls, 'the unscoped rule must not reserve the corner').toMatch(
      /padding-right:\s*0/,
    )
  })
})

describe('an ActionBar is never narrower than what it must show', () => {
  it('does not cancel the shared floor with a scoped min-width', () => {
    // The shared floor lives in css/components.css (`.ab--header` /
    // `.ab--bar`). A scoped `min-width: 0` on `.ab` outranked it, so the row
    // could shrink below one button and clip it.
    const decls = baseRule(actionBar, 'ab')
    expect(decls, '.ab rule must exist').not.toBeNull()
    expect(decls, '.ab must not declare a min-width (it would outrank the shared floors)').not.toMatch(
      /min-width\s*:/,
    )
  })

  it('still declares the floor on both size rows', () => {
    for (const cls of ['ab--header', 'ab--bar']) {
      expect(baseRule(componentsCss, cls), `.${cls} must declare a floor`).toMatch(
        /min-width:\s*calc\(2 \* var\(--ab-btn-size\) \+ 8 \* var\(--dp\)\)/,
      )
    }
  })
})
