import { describe, it, expect } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

/**
 * Every list-shaped popup must carry a height ceiling of its own.
 *
 * PopupMenu/MenuSelect already do: `computeMenuStyle` writes
 * `max-height: min(cap, space available)` plus `overflow-y: auto`. The popups
 * that get their styling BY HAND do not, and each one that forgot overflowed off
 * the screen instead of scrolling:
 *
 *   - the shared `.context-menu` (18+ rows for a folder in the file manager)
 *   - the bottom dock's "more" menu (every plugin + hosted app stacked upward)
 *   - `.branch-menu` (however many branches the repo has)
 *   - `.toolbar-dropdown` (placed below its trigger with no flip)
 *
 * jsdom has no CSS engine and these rules are plain stylesheets, so — like the
 * sibling *.css.test.ts files — this sniffs the source.
 */

const ROOT = resolve(__dirname, '../..')

function read(rel: string): string {
  // Strip comments: several of the rules above are documented with prose that
  // mentions the very properties being asserted, and comment text must not be
  // able to satisfy a check.
  return readFileSync(resolve(ROOT, rel), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '')
}

/** The declarations of the FIRST rule whose selector is exactly `sel`. */
function ruleBody(css: string, sel: string): string {
  const escaped = sel.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  const m = new RegExp(`(?:^|\\n)\\s*${escaped}\\s*\\{([^}]*)\\}`).exec(css)
  expect(m, `expected a rule for ${sel}`).not.toBeNull()
  return m![1]
}

describe('hand-styled popups cap their own height', () => {
  it('the shared context menu scrolls instead of running off the screen', () => {
    const css = read('css/components.css')
    const body = ruleBody(css, '.context-menu')
    expect(body).toMatch(/max-height:/)
    expect(body).toMatch(/overflow-y:\s*auto/)
    // Cap against the viewport, not a fixed pixel height: the menu is placed at
    // an arbitrary point and must fit whatever screen opens it.
    expect(body).toMatch(/max-height:\s*calc\(100vh/)
  })

  it('the bottom dock overflow menu caps the body, not the arrow-bearing root', () => {
    const app = read('src/App.vue')
    expect(ruleBody(app, '.dock-overflow-popup--stack')).toMatch(/display:\s*flex/)
    const body = ruleBody(app, '.dock-overflow-popup-body')
    expect(body).toMatch(/overflow-y:\s*auto/)
    // `flex: 1 1 auto` + `min-height: 0` is what lets the rows shrink below
    // their content height; without the min-height the body refuses to shrink
    // and the menu overflows its capped root anyway.
    expect(body).toMatch(/min-height:\s*0/)
    // The root must NOT scroll: it carries the ::after pointer arrow, which
    // would scroll away from the dock button it points at.
    expect(ruleBody(app, '.dock-overflow-popup')).not.toMatch(/overflow-y:\s*auto/)
  })

  it('the dock overflow popup positions itself with a viewport cap', () => {
    const app = read('src/App.vue')
    const m = /const overflowPopupStyle\s*=\s*computed<CSSProperties>\(\(\) => \{[\s\S]*?\n\}\)/.exec(app)
    expect(m, 'overflowPopupStyle must still be a computed').not.toBeNull()
    expect(m![0]).toMatch(/maxHeight:/)
  })

  it('the git branch / repo picker scrolls its rows and pins its heading', () => {
    const src = read('src/components/git/GitCommitList.vue')
    const menu = ruleBody(src, '.branch-menu')
    expect(menu).toMatch(/max-height:/)
    expect(menu).toMatch(/overflow-y:\s*auto/)
    // The "N branches" heading must not scroll away with the rows.
    expect(ruleBody(src, '.branch-menu-label')).toMatch(/position:\s*sticky/)
  })

  it('the file-manager sort dropdown scrolls and flips above its trigger', () => {
    const src = read('src/components/file/FileManagerContent.vue')
    const menu = ruleBody(src, '.toolbar-dropdown')
    expect(menu).toMatch(/max-height:/)
    expect(menu).toMatch(/overflow-y:\s*auto/)
    // Placement has to be able to choose a side, not hard-code `top`.
    const place = /function updateSortMenuStyle\(\)[\s\S]*?\n\}/.exec(src)
    expect(place, 'updateSortMenuStyle must exist').not.toBeNull()
    expect(place![0]).toMatch(/openAbove/)
    expect(place![0]).toMatch(/bottom:/)
  })

  it('the usage meter popup lets the popup root scroll (no app-surface)', () => {
    // `app-surface` means "a pinned header/footer plus a scrollable
    // .app-menu-scroll middle". This panel provides neither, so the flag turned
    // the root into `overflow: hidden` over a fixed cap: content past it was
    // clipped with nothing to scroll.
    const src = read('src/components/common/UsageMeterPopover.vue')
    expect(src).not.toMatch(/<PopupMenu[\s\S]*?\sapp-surface[\s\S]*?>/)
  })
})
