import { describe, it, expect } from 'vitest'
import {
  BROWSER_PARTITION,
  SCREENSHOT_JPEG_QUALITY,
  SCREENSHOT_MAX_WIDTH,
  applyForcedGuestPreferences,
  forcedGuestPreferences,
  isAllowedBrowserSrc,
  isAllowedBrowserUrl,
  isGuestPermissionAllowed,
  screenshotScale,
} from './browserPolicy'

describe('isAllowedBrowserUrl', () => {
  it('allows http and https', () => {
    expect(isAllowedBrowserUrl('http://localhost:3000/')).toBe(true)
    expect(isAllowedBrowserUrl('https://example.com/a?b=c')).toBe(true)
  })

  it('refuses everything else', () => {
    // file: reads local files as the user; javascript: executes in the page;
    // custom schemes hand the URL to an OS protocol handler.
    expect(isAllowedBrowserUrl('file:///etc/passwd')).toBe(false)
    expect(isAllowedBrowserUrl('javascript:alert(1)')).toBe(false)
    expect(isAllowedBrowserUrl('data:text/html,hi')).toBe(false)
    expect(isAllowedBrowserUrl('mailto:a@b.c')).toBe(false)
    expect(isAllowedBrowserUrl('clawbench://x')).toBe(false)
  })

  it('refuses an unparseable URL rather than guessing', () => {
    expect(isAllowedBrowserUrl('')).toBe(false)
    expect(isAllowedBrowserUrl('not a url')).toBe(false)
  })
})

describe('isAllowedBrowserSrc', () => {
  // A fresh tab has no page yet, so its <webview> is created with about:blank.
  // Refusing that left the tag UNATTACHED, and loadURL on an unattached webview
  // rejects — typing an address in a new tab did nothing at all.
  it('allows the empty page a fresh tab starts on', () => {
    expect(isAllowedBrowserSrc('about:blank')).toBe(true)
  })

  it('still allows http and https', () => {
    expect(isAllowedBrowserSrc('https://example.com/')).toBe(true)
    expect(isAllowedBrowserSrc('http://localhost:3000/')).toBe(true)
  })

  it('refuses every other scheme, including other about: URLs', () => {
    expect(isAllowedBrowserSrc('about:srcdoc')).toBe(false)
    expect(isAllowedBrowserSrc('file:///etc/passwd')).toBe(false)
    expect(isAllowedBrowserSrc('javascript:alert(1)')).toBe(false)
    expect(isAllowedBrowserSrc('data:text/html,hi')).toBe(false)
  })
})

describe('forcedGuestPreferences', () => {
  it('turns off node and preload, turns on isolation and sandbox', () => {
    const prefs = forcedGuestPreferences()
    expect(prefs.nodeIntegration).toBe(false)
    expect(prefs.nodeIntegrationInSubFrames).toBe(false)
    expect(prefs.contextIsolation).toBe(true)
    expect(prefs.sandbox).toBe(true)
    expect(prefs.webSecurity).toBe(true)
    expect(prefs.allowRunningInsecureContent).toBe(false)
    expect('preload' in prefs).toBe(false)
  })
})

describe('applyForcedGuestPreferences', () => {
  it('overrides whatever the tag asked for and strips its preload', () => {
    // A webview tag — or a user-written app script creating one — asking for
    // node and a preload must end up with neither.
    const prefs: Record<string, unknown> = {
      nodeIntegration: true,
      nodeIntegrationInSubFrames: true,
      contextIsolation: false,
      sandbox: false,
      webSecurity: false,
      preload: '/tmp/evil.js',
    }
    applyForcedGuestPreferences(prefs)
    expect(prefs.nodeIntegration).toBe(false)
    expect(prefs.nodeIntegrationInSubFrames).toBe(false)
    expect(prefs.contextIsolation).toBe(true)
    expect(prefs.sandbox).toBe(true)
    expect(prefs.webSecurity).toBe(true)
    expect('preload' in prefs).toBe(false)
  })

  it('leaves unrelated preferences alone', () => {
    const prefs: Record<string, unknown> = { partition: BROWSER_PARTITION }
    applyForcedGuestPreferences(prefs)
    expect(prefs.partition).toBe(BROWSER_PARTITION)
  })
})

describe('isGuestPermissionAllowed', () => {
  it('denies every permission the guest page asks for', () => {
    for (const p of ['media', 'geolocation', 'notifications', 'clipboard-read', 'display-capture', 'unknown']) {
      expect(isGuestPermissionAllowed(p), p).toBe(false)
    }
  })
})

describe('screenshotScale', () => {
  it('leaves a narrow capture alone', () => {
    expect(screenshotScale(800)).toBe(1)
    expect(screenshotScale(SCREENSHOT_MAX_WIDTH)).toBe(1)
  })

  it('scales a wide capture down to the cap', () => {
    expect(screenshotScale(2560)).toBeCloseTo(SCREENSHOT_MAX_WIDTH / 2560)
    expect(2560 * screenshotScale(2560)).toBeCloseTo(SCREENSHOT_MAX_WIDTH)
  })

  it('does not blow up on a nonsense width', () => {
    expect(screenshotScale(0)).toBe(1)
    expect(screenshotScale(-5)).toBe(1)
    expect(screenshotScale(Number.NaN)).toBe(1)
  })

  it('keeps the quality knob in a sane range', () => {
    expect(SCREENSHOT_JPEG_QUALITY).toBeGreaterThan(0)
    expect(SCREENSHOT_JPEG_QUALITY).toBeLessThanOrEqual(100)
  })
})
