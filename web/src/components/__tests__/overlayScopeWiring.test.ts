import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * Source-level guards for the App.vue wiring of overlay scopes (App.vue is too
 * large to mount in a unit test). The runtime behaviour of the scope itself is
 * covered by components/common/__tests__/OverlayScope.test.ts.
 */
const app = readWebFile('src/App.vue')

describe('App.vue overlay scope wiring', () => {
  it('marks the right pane as a scope and wraps it in a provider', () => {
    expect(app).toContain('<OverlayScopeProvider :target="rightPaneEl">')
    expect(app).toMatch(/<div class="col-right" ref="rightPaneEl" data-overlay-scope/)
  })

  it('lets the chat TabPanel inherit the right-pane scope instead of providing its own', () => {
    expect(app).toMatch(/<TabPanel class="chat-tab-panel"[^>]*:overlay-scope="false"/)
  })

  it('scopes the root-level chat drawers to the right pane', () => {
    const at = app.lastIndexOf('<OverlayScopeProvider :target="rightPaneEl">')
    const end = app.indexOf('</OverlayScopeProvider>', at)
    expect(at).toBeGreaterThan(-1)
    expect(end).toBeGreaterThan(at)
    const block = app.slice(at, end)
    expect(block).toContain('<SessionDrawer')
    expect(block).toContain('<SessionSearchDrawer')
    expect(block).toContain('<AcpSessionDrawer')
  })

  it('keeps FileDetailsDrawer inside the view TabPanel scope', () => {
    expect(app.match(/<FileDetailsDrawer\b/g)?.length).toBe(1)
    const viewAt = app.indexOf('<TabPanel tabId="view"')
    const detailsAt = app.indexOf('<FileDetailsDrawer', viewAt)
    const viewCloseAt = app.indexOf('</TabPanel>', viewAt)
    expect(viewAt).toBeGreaterThan(-1)
    expect(detailsAt).toBeGreaterThan(viewAt)
    expect(detailsAt).toBeLessThan(viewCloseAt)
  })
})
