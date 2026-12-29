import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * Regression guard for the nested-drawer back gesture.
 *
 * Reported symptom: open the session drawer, tap "+" to open the agent
 * selector inside it, then swipe in from the screen edge. One swipe appeared to
 * do nothing; two swipes closed *both* drawers.
 *
 * Root cause: App.vue kept an overlay-closer list that was consulted before the
 * handlers BottomSheet registers for itself. The list enumerated the session
 * drawer but not the agent selector opened inside it, so the first press closed
 * the *lower* drawer — hidden behind the selector's own scrim, hence "nothing
 * happened" — and the second press then closed the selector. The same shadowing
 * silently disabled every drill-down handler that sits above a listed drawer.
 *
 * The invariant, now that back dispatch is tiered (dialog > drawer > inFlow >
 * page, newest registration first inside a tier):
 *
 *  1. no BottomSheet is enumerated in App.vue — every drawer is dispatched by
 *     its own registration, and within the `drawer` tier registration order IS
 *     open order, so the topmost drawer always wins;
 *  2. the few App-root overlays that have no component of their own are
 *     registered in that same table, carrying the tier that expresses where
 *     they stack (the share dialog is a `dialog`, the two in-flow file panels
 *     are `inFlow` — below the drawers, since a drawer's scrim covers them);
 *  3. BottomSheet itself registers in the `drawer` tier and no longer computes
 *     a per-instance priority number, so its back order cannot drift from the
 *     z-index order it already keeps in utils/drawerStack.
 *
 * This asserts on the source because App.vue is a single large component with
 * no mount-level test (same approach as projectSwitchPanelGuard.test.ts).
 * Comments are stripped so an assertion cannot be satisfied by the prose that
 * documents the rule.
 */

const APP_VUE = readWebFile('src/App.vue')

function stripComments(src: string): string {
  return src
    .replace(/\/\*[\s\S]*?\*\//g, '')   // block comments
    .replace(/\/\/.*$/gm, '')           // line comments, whole-line or trailing
}

/**
 * Extract the array literal assigned to `name`, by bracket matching.
 *
 * The declaration may carry a type annotation that itself contains `=` and
 * `=>` (`const appOverlays: Array<{ open: () => boolean }> = [`), so the
 * assignment is located by walking the declaration at bracket depth 0 instead
 * of matching `= [` textually.
 */
function arrayLiteral(src: string, name: string): string {
  const declAt = src.indexOf(`const ${name}`)
  if (declAt === -1) throw new Error(`${name} not found`)
  let depth = 0
  let open = -1
  for (let i = declAt + `const ${name}`.length; i < src.length; i++) {
    const ch = src[i]
    // `=>` inside the type annotation is not a closing angle bracket.
    const arrow = ch === '>' && src[i - 1] === '='
    if (ch === '{' || ch === '<' || ch === '(') depth++
    else if ((ch === '}' || ch === '>' || ch === ')') && !arrow) depth--
    else if (ch === '[' && depth === 0) { open = i; break }
  }
  if (open === -1) throw new Error(`${name}: no array literal`)
  depth = 0
  for (let i = open; i < src.length; i++) {
    if (src[i] === '[') depth++
    else if (src[i] === ']') {
      depth--
      if (depth === 0) return src.slice(open, i + 1)
    }
  }
  throw new Error(`unbalanced brackets in ${name}`)
}

/** Extract a top-level function body by brace matching. */
function functionBody(src: string, name: string): string {
  const start = src.indexOf(`function ${name}(`)
  if (start === -1) throw new Error(`function ${name} not found`)
  const open = src.indexOf('{', start)
  let depth = 0
  for (let j = open; j < src.length; j++) {
    if (src[j] === '{') depth++
    else if (src[j] === '}') {
      depth--
      if (depth === 0) return src.slice(open, j + 1)
    }
  }
  throw new Error(`unbalanced braces in ${name}`)
}

const code = stripComments(APP_VUE)
const appOverlays = arrayLiteral(code, 'appOverlays')

/**
 * Each entry is a BottomSheet that registers its own handler in BottomSheet.vue.
 * Enumerating any of them reintroduces the bug: the list is consulted first and
 * closes by array position rather than by which drawer is actually on top.
 */
const bottomSheetDrawers: Array<[string, string]> = [
  ['session drawer', 'sessionDrawer'],
  ['session search drawer', 'sessionSearchDrawer'],
  ['ACP session drawer', 'acpSessionDrawer'],
  ['file search drawer', 'searchDrawer'],
  ['file history drawer', 'fileHistoryDrawer'],
  ['file details drawer', 'detailsDrawer'],
]

describe('no BottomSheet drawer is enumerated in App.vue', () => {
  for (const [label, identifier] of bottomSheetDrawers) {
    it(`leaves the ${label} to its own registration`, () => {
      expect(appOverlays, `${identifier} must not be in the app overlay list`).not.toContain(identifier)
    })
  }

  it('does not close the narrow-screen TOC drawer from the list', () => {
    // TocDrawer is a BottomSheet: closing it here would shadow its registration
    // exactly like the reported bug.
    expect(appOverlays).not.toContain('tocDrawer')
  })

  it('does not reference the session drawer through sessionIdentity', () => {
    // The original bug enumerated it as
    // `sessionIdentity.sessionDrawer.effectiveOpen.value`.
    expect(appOverlays).not.toContain('sessionIdentity')
  })
})

describe('what remains carries the tier that expresses where it stacks', () => {
  /** One `{ open, close, tier }` object from the appOverlays literal. */
  function overlayEntry(identifier: string): string {
    // Split on the object braces so a tier assertion cannot be satisfied by a
    // LATER entry (a `[\s\S]*?` match would happily reach the next row).
    const entries = appOverlays.split(/\},\s*\{/)
    const entry = entries.find((e) => e.includes(identifier))
    if (!entry) throw new Error(`no appOverlays entry for ${identifier}`)
    return entry
  }

  it('registers the share modal as a dialog', () => {
    // ShareLinkDialog is a ModalDialog (z-index 2500, over the BottomSheet
    // scrim at 1000), so it must absorb the press before any drawer.
    expect(appOverlays).toContain('shareLinkOpen')
    expect(overlayEntry('shareLinkOpen')).toMatch(/tier:\s*'dialog'/)
  })

  it('registers the in-flow file panels in the inFlow tier', () => {
    // The inline search bar / TOC dock live inside the file view content and
    // are covered by an open drawer's scrim. Closing them first would be the
    // same "swipe once does nothing" symptom.
    expect(appOverlays).toContain('viewSearchActive')
    expect(appOverlays).toContain('tocDockPref')
    expect(overlayEntry('viewSearchActive')).toMatch(/tier:\s*'inFlow'/)
    expect(overlayEntry('tocDockPref')).toMatch(/tier:\s*'inFlow'/)
  })

  it('selects the TOC dock branch only on wide screens', () => {
    // `effectiveTocOpen` is true for both the dock (wide) and the TocDrawer
    // (narrow). Without the isWideScreen guard, closing here would also fire on
    // narrow screens and shadow the TocDrawer's own registration.
    expect(appOverlays).toContain('isWideScreen.value')
  })

  it('registers every entry through the shared back-handler table', () => {
    // One table decides the order — no second dispatch path in App.vue.
    const body = functionBody(code, 'registerAppOverlays')
    expect(body).toContain('registerBackHandler')
    expect(body).toContain('tier:')
  })
})

describe('App.vue no longer dispatches overlays itself', () => {
  it('hands the overlay question to the registry', () => {
    // hasTopmostOverlay / closeTopmostOverlay used to walk the two hand-written
    // arrays. They now answer from the registry alone, so there is one order
    // instead of two that can disagree.
    expect(code).not.toContain('overlayClosersAboveDrawers')
    expect(code).not.toContain('overlayClosersBelowDrawers')
    expect(code).not.toMatch(/function hasTopmostOverlay\(/)
    expect(code).not.toMatch(/function closeTopmostOverlay\(/)
    expect(code).toContain('hasTopmostOverlay: canNavigateBackOverlay')
    expect(code).toContain('closeTopmostOverlay: handleBackNavigationOverlay')
  })

  it('unregisters the app overlays on teardown', () => {
    // The call has to be INSIDE the teardown hook — `toContain` alone was
    // satisfied by the function's own declaration further down the file.
    const teardownAt = code.lastIndexOf('onUnmounted(')
    expect(teardownAt, 'no teardown hook').toBeGreaterThan(-1)
    const hookOpen = code.indexOf('{', teardownAt)
    let depth = 0
    let hookEnd = -1
    for (let i = hookOpen; i < code.length; i++) {
      if (code[i] === '{') depth++
      else if (code[i] === '}') {
        depth--
        if (depth === 0) { hookEnd = i; break }
      }
    }
    expect(hookEnd, 'unbalanced teardown hook').toBeGreaterThan(hookOpen)
    expect(code.slice(hookOpen, hookEnd)).toContain('unregisterAppOverlayHandlers()')
  })
})

describe('the drawers the scope rule assumes really are BottomSheet-backed', () => {
  /**
   * The rule "BottomSheets stay out of these lists" is only correct while these
   * components keep registering their own handler. If one is ever reimplemented
   * without BottomSheet it must be added back, so pin the premise.
   */
  const sources: Array<[string, string]> = [
    ['session/SessionDrawer.vue', 'src/components/session/SessionDrawer.vue'],
    ['session/SessionSearchDrawer.vue', 'src/components/session/SessionSearchDrawer.vue'],
    ['chat/AcpSessionDrawer.vue', 'src/components/chat/AcpSessionDrawer.vue'],
    ['common/SearchDrawer.vue', 'src/components/common/SearchDrawer.vue'],
    ['git/GitHistoryDrawer.vue', 'src/components/git/GitHistoryDrawer.vue'],
    ['file/FileDetailsDrawer.vue', 'src/components/file/FileDetailsDrawer.vue'],
  ]

  for (const [label, rel] of sources) {
    it(`${label} renders a BottomSheet`, () => {
      expect(readWebFile(rel)).toContain('<BottomSheet')
    })
  }

  it('BottomSheet registers in the drawer tier', () => {
    const src = readWebFile('src/components/common/BottomSheet.vue')
    // The ranking is what makes "topmost drawer wins" work; the scope rule
    // depends on it, so guard the mechanism itself.
    expect(src).toContain('registerDrawerBackHandler')
    expect(src).toContain("tier: 'drawer'")
    // The per-instance priority number is gone: registration order (which is
    // open order) decides inside the tier, matching utils/drawerStack.
    expect(src).not.toContain('PRIORITY_OVERLAY')
  })
})
