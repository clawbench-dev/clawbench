import { describe, expect, it } from 'vitest'
import { normalizeDp } from '@/testUtils/designLength'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

/**
 * Guard for the project-history split view.
 *
 * When the history panel is wide enough, the changed-file tree (left) and the
 * selected file's diff (right) must sit side by side. The switch is driven by a
 * CSS container query on the PANEL's own width — not a viewport media query —
 * because in the wide-screen dock the history panel is only ~40% of the window.
 * A viewport query would claim two columns fit when they do not.
 *
 * jsdom has no CSS engine, so these are source-sniffing checks. cwd differs
 * between a bare `vitest` run (web/) and scripts/vitest-run.sh (repo root).
 */
function readWebFile(relPath: string): string {
  for (const base of [process.cwd(), join(process.cwd(), 'web')]) {
    try {
      return normalizeDp(readFileSync(join(base, relPath), 'utf8'))
    } catch {
      // try the next candidate root
    }
  }
  throw new Error(`${relPath} not found from cwd: ` + process.cwd())
}

const src = readWebFile('src/components/git/GitHistoryContent.vue')
const treeSrc = readWebFile('src/components/git/GitFileTree.vue')
const rowSrc = readWebFile('src/components/git/GitFileRow.vue')

function stripComments(s: string): string {
  return s.replace(/\/\*[\s\S]*?\*\//g, '')
}

describe('project history split view', () => {
  it('renders both panes in one container for project mode', () => {
    // Both panes must mount together, otherwise the diff cannot update in
    // place as the user clicks files in the tree.
    expect(src).toMatch(/v-else-if="currentView === 'files' \|\| currentView === 'diff'"/)
    expect(src).toMatch(/class="git-history-detail"/)
    expect(src).toMatch(/class="ghs-files drilldown-page"/)
    expect(src).toMatch(/class="ghs-diff drilldown-page"/)
  })

  it('switches panes with a container query on the panel, not the viewport', () => {
    const css = stripComments(src)
    // A CSS element cannot query the container ITSELF establishes. The size
    // container must live on an outer wrapper and the queried element must be
    // its descendant, otherwise flex-direction:row silently never applies.
    expect(css).toMatch(/\.git-history-detail-container\s*\{[^}]*container-type:\s*inline-size/)
    expect(css).toMatch(/\.git-history-detail-container\s*\{[^}]*container-name:\s*git-history-detail/)
    expect(css, 'container must NOT be declared on the queried element itself')
      .not.toMatch(/\.git-history-detail\s*\{[^}]*container-type/)
    expect(css, 'a viewport media query would mis-measure the docked panel').toMatch(
      /@container\s+git-history-detail\s*\(min-width:/,
    )
    expect(css, 'must not use a viewport media query for the split').not.toMatch(
      /@media[^{]*\{[^}]*flex-direction:\s*row/,
    )
  })

  it('derives the split threshold from the two panes minimum widths plus slack', () => {
    const css = stripComments(src)
    // Not a magic number: the threshold must equal files-min + diff-min + the
    // documented slack, so a change to either pane's readable floor (or to the
    // breathing room that stops the pair from sitting at its floor) forces an
    // explicit decision here.
    const filesMin = css.match(/--ghs-files-min:\s*(\d+(?:\.\d+)?)rem/)
    const diffMin = css.match(/--ghs-diff-min:\s*(\d+(?:\.\d+)?)rem/)
    const slack = css.match(/--ghs-split-slack:\s*(\d+(?:\.\d+)?)rem/)
    expect(filesMin, 'files pane declares a minimum readable width').not.toBeNull()
    expect(diffMin, 'diff pane declares a minimum readable width').not.toBeNull()
    expect(slack, 'the split keeps slack above the bare minimums').not.toBeNull()
    const threshold = css.match(/@container\s+git-history-detail\s*\(min-width:\s*(\d+(?:\.\d+)?)rem\)/)
    expect(threshold, 'split condition must be in rem').not.toBeNull()
    expect(Number(threshold![1])).toBe(Number(filesMin![1]) + Number(diffMin![1]) + Number(slack![1]))
    expect(Number(slack![1])).toBeGreaterThanOrEqual(4)
  })

  it('shows one pane narrow and both wide, keeping the file list on the left', () => {
    const css = stripComments(src)
    // Narrow: exactly one pane, driven by the current drill-down view.
    expect(css).toMatch(/\.git-history-detail\.show-files \.ghs-diff[\s\S]*?display:\s*none/)
    expect(css).toMatch(/\.git-history-detail\.show-diff \.ghs-files[\s\S]*?display:\s*none/)

    // Wide: row direction with the file list fixed and the diff flexible.
    const container = css.match(/@container\s+git-history-detail[\s\S]*?\n\}/)
    expect(container, 'the container-query block must exist').not.toBeNull()
    const block = container![0]
    expect(block).toMatch(/flex-direction:\s*row/)
    expect(block, 'file list width is draggable via the ratio variable, not a fixed percentage')
      .toMatch(/\.ghs-files[\s\S]*?flex:\s*0 0 var\(--ghs-files-ratio, 38%\)/)
    expect(block, 'file list keeps its readable minimum while dragging')
      .toMatch(/\.ghs-files[\s\S]*?min-width:\s*var\(--ghs-files-min\)/)
    expect(block, 'diff takes the rest but never below its own minimum')
      .toMatch(/\.ghs-diff[\s\S]*?flex:\s*1 1 var\(--ghs-diff-min\)/)
    expect(block, 'both panes must be visible in wide mode').toMatch(/show-files \.ghs-diff[\s\S]*?display:\s*flex/)
  })

  it('marks the selected file in the tree so the right pane has a visible source', () => {
    expect(treeSrc).toMatch(/:selected-path="selectedPath"/)
    // Selection styling now lives in the row shared by tree and flat modes.
    expect(rowSrc).toMatch(/selectedPath/)
    expect(rowSrc).toMatch(/'is-selected':\s*!!selectedPath/)
    const css = stripComments(rowSrc)
    expect(css).toMatch(/\.git-file-row\.is-selected\s*\{/)
  })

  it('passes the selected path from the host to every file tree', () => {
    // Without this the tree cannot highlight the file whose diff is shown.
    const trees = src.match(/<GitFileTree[\s\S]*?\/>/g) || []
    expect(trees.length, 'staged + unstaged + merge group trees').toBeGreaterThanOrEqual(2)
    for (const t of trees) {
      expect(t, 'each tree needs the selected path').toMatch(/:selected-path="selectedFilePath \|\| ''"/)
    }
  })

  it('hides the empty diff pane until a file is picked', () => {
    // Before a file is clicked there is nothing to show on the right; an empty
    // column would just be dead space. The list takes the full width instead.
    expect(src).toMatch(/mode === 'project' && !selectedFilePath \? 'no-diff-selected'/)
    const css = stripComments(src)
    expect(css).toMatch(/\.is-project-mode\.no-diff-selected \.ghs-diff[^{]*\{[^}]*display:\s*none/)
    expect(css).toMatch(/\.is-project-mode\.no-diff-selected \.ghs-files\s*\{[^}]*flex:\s*1 1 auto/)
  })

  it('reserves the window-control corner only while the file list is the whole panel', () => {
    // Regression, round 2 (reported with a screenshot each time):
    //  - first report: the shared chrome rule reserves the controls' width on
    //    EVERY `.drilldown-header`, so in the two-pane layout the file list's
    //    header stopped ~54dp short of the divider — a strip of bare header.
    //  - second report: cancelling it unconditionally made the buttons render
    //    UNDER the translucent cluster when the list is the only pane (no
    //    file picked yet, or a narrow panel) — the cluster sits over the
    //    LIST's header in exactly that state.
    //
    // So the override must be scoped to the two-pane layout, and that layout
    // is decided by the container query, not by view state: picking a file
    // keeps `currentView === 'files'` while two columns are on screen.
    const css = stripComments(src)
    const queryStart = css.indexOf('@container git-history-detail (min-width:')
    expect(queryStart, 'the split container query must exist').toBeGreaterThan(-1)
    const query = css.slice(queryStart)

    const override = query.match(/\.ghs-files\s*>\s*\.drilldown-header\s*\{([^}]*)\}/)
    expect(
      override,
      'the file-list header must reclaim its right edge INSIDE the split query',
    ).not.toBeNull()
    expect(override![1]).toMatch(/padding-right:\s*var\(--panel-header-pad-x\)/)
    expect(override![1], 'no control reservation may survive here').not.toMatch(/52|53/)

    // …and there must be NO unconditional rule outside the query. That was
    // the actual round-2 regression: a bare `.ghs-files > .drilldown-header`
    // rule survived outside the query, so in the full-bleed states (no file
    // picked yet → the diff column is hidden and the list fills the panel,
    // which is exactly the reported screenshot) it cancelled the shared
    // reservation and the refresh button rendered UNDER the window-control
    // cluster. The full-bleed states must inherit the shared reservation
    // untouched.
    const before = css.slice(0, queryStart)
    expect(
      before,
      'no unconditional override may cancel the reservation outside the split query',
    ).not.toMatch(/\.ghs-files\s*>\s*\.drilldown-header\s*\{/)
  })

  it('uses the shared draggable divider between the panes', () => {
    // Same SplitDivider the file manager / mail split uses — one drag feel,
    // hit area and hover highlight across the app.
    expect(src).toMatch(/import SplitDivider from '@\/components\/common\/SplitDivider\.vue'/)
    expect(src).toMatch(/<SplitDivider[\s\S]*?@dragmove="onSplitMove"/)
    expect(src).toMatch(/readPanelState\('gitSplitRatio'\)/)
    expect(src).toMatch(/writePanelState\('gitSplitRatio'/)
    const css = stripComments(src)
    // Hidden in the narrow drill-down; shown only in the wide two-pane layout.
    expect(css).toMatch(/\.ghs-divider\s*\{[^}]*display:\s*none/)
    expect(css).toMatch(/\.is-project-mode \.ghs-divider\s*\{[^}]*display:\s*block/)
  })
})
