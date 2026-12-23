import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * Source-level guards for root-level teleported overlays (they have no
 * TabPanel provide scope). App.vue is too large to mount in a unit test, so
 * this pins the wiring the same way the other App.vue regression guards do.
 */

function stripComments(src: string): string {
  return src
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .replace(/\/\/.*$/gm, '')
}

function functionBody(src: string, name: string): string {
  const at = src.indexOf(`function ${name}(`)
  if (at === -1) throw new Error(`${name} not found in App.vue`)
  const open = src.indexOf('{', at)
  let depth = 0
  for (let i = open; i < src.length; i++) {
    if (src[i] === '{') depth++
    else if (src[i] === '}') {
      depth--
      if (depth === 0) return src.slice(open, i + 1)
    }
  }
  throw new Error(`unbalanced braces in ${name}`)
}

const code = stripComments(readWebFile('src/App.vue'))

describe('root-level transient overlays are dismissed on real tab switches', () => {
  it('dismisses every root transient overlay, including the commit detail card', () => {
    const body = functionBody(code, 'dismissRootTransientOverlays')
    expect(body).toContain('cancelTarget()')
    expect(body).toContain('quoteQuestion.nativeTranslateText.value = ')
    expect(body).toContain('closeInertPathPicker()')
    expect(body).toContain('closeCommitDetailPopover()')
  })

  it('does not dismiss them from a currentPanelTab watcher (layout changes are not tab switches)', () => {
    const watchers = [...code.matchAll(/watch\(currentPanelTab[\s\S]*?\}\)/g)].map((m) => m[0])
    // The one watcher on currentPanelTab is project-panel persistence; none of
    // the overlay cleanup may live there.
    for (const watcher of watchers) {
      expect(watcher).not.toContain('dismissRootTransientOverlays')
      expect(watcher).not.toContain('cancelTarget')
      expect(watcher).not.toContain('closeInertPathPicker')
      expect(watcher).not.toContain('closeCommitDetailPopover')
      expect(watcher).not.toContain('nativeTranslateText')
    }
  })

  it('dismisses them in the narrow-screen branch after the real activeTab change', () => {
    const body = functionBody(code, 'switchTab')
    const narrowAt = body.indexOf('activeTab.value = tab')
    const dismissAt = body.indexOf('dismissRootTransientOverlays()', narrowAt)
    const enterAt = body.indexOf('dockLifecycle.enter(tab)', narrowAt)
    expect(narrowAt).toBeGreaterThan(-1)
    expect(dismissAt).toBeGreaterThan(narrowAt)
    expect(dismissAt).toBeLessThan(enterAt)
  })

  it('dismisses them in the wide branch only when leftTab actually changed', () => {
    const body = functionBody(code, 'switchTab')
    const wideAt = body.indexOf('if (isWideScreen.value)')
    const wideBlock = body.slice(wideAt, body.indexOf('activeTab.value = tab', wideAt))
    expect(wideBlock).toContain('const previous = leftTab.value')
    expect(wideBlock).toContain('switchLeftTab(tab)')
    expect(wideBlock).toMatch(/if \(leftTab\.value !== previous\) dismissRootTransientOverlays\(\)/)
  })

  it('does not run overlay cleanup in the wide-screen layout side-effect callback', () => {
    const at = code.indexOf('registerWideScreenCallbacks({')
    expect(at).toBeGreaterThan(-1)
    const block = code.slice(at, code.indexOf('})', at) + 2)
    expect(block).toContain('dockLifecycle.enter')
    expect(block).not.toContain('dismissRootTransientOverlays')
  })

  it('keeps ShareLinkDialog inside the view TabPanel scope', () => {
    const viewAt = code.indexOf('<TabPanel tabId="view"')
    const shareAt = code.indexOf('<ShareLinkDialog', viewAt)
    const viewCloseAt = code.indexOf('</TabPanel>', viewAt)
    expect(viewAt).toBeGreaterThan(-1)
    expect(shareAt).toBeGreaterThan(viewAt)
    expect(shareAt).toBeLessThan(viewCloseAt)
  })
})
