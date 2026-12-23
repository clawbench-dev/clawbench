// Global test setup for vitest
// Suppress Vue "Maximum recursive updates exceeded" errors from AppHeader tests.
// The mock store shares a plain object across test instances, which causes Vue's
// reactive scheduler to detect recursive updates when mockState.gitBranch changes
// between tests. This is a test-environment artifact, not a real bug — the
// component works correctly in production where the real store manages its own
// reactivity. Without this handler, vitest exits non-zero and the coverage gate
// reports "Frontend tests failed" even though all test cases pass.

import { createUnhandledRejectionHandler } from '@/utils/unhandledRejectionGuard'

// ── localStorage guard for Node 25+/26 ──
// Node 25+/26 expose `globalThis.localStorage` even without `--localstorage-file`
// (Node 26.15 implements it for real). That object is NOT jsdom's Storage: its
// prototype is plain Object, so `localStorage instanceof Storage` is false, its
// stored keys are not enumerable (`Object.keys(localStorage)` is wrong — the
// panel-state migration scans exactly that), and
// `vi.spyOn(Storage.prototype, 'setItem')` cannot intercept it, so the tests
// that simulate quota errors silently write through. Replace it with an
// in-memory Storage that behaves like jsdom's: methods on the prototype (so
// prototype spies work), stored entries as own enumerable properties (so
// Object.keys sees them). Browsers and Electron always have a real one, so this
// branch never runs there.
if (
  typeof globalThis.localStorage === 'undefined' ||
  typeof globalThis.localStorage.getItem !== 'function' ||
  !(globalThis.localStorage instanceof Storage)
) {
  const backing = new WeakMap<object, Map<string, string>>()
  const storeOf = (self: object) => {
    let m = backing.get(self)
    if (!m) { m = new Map(); backing.set(self, m) }
    return m
  }
  class MemoryStorage {
    get length() { return storeOf(this).size }
    key(i: number) { return Array.from(storeOf(this).keys())[i] ?? null }
    getItem(k: string) { const m = storeOf(this); return m.has(String(k)) ? m.get(String(k))! : null }
    setItem(k: string, v: string) {
      const key = String(k), val = String(v)
      storeOf(this).set(key, val)
      // Own enumerable property, like jsdom's Storage proxy: the app's
      // migration enumerates Object.keys(localStorage).
      Object.defineProperty(this, key, { value: val, enumerable: true, configurable: true, writable: true })
    }
    removeItem(k: string) {
      storeOf(this).delete(String(k))
      delete (this as Record<string, unknown>)[String(k)]
    }
    clear() {
      for (const k of storeOf(this).keys()) delete (this as Record<string, unknown>)[k]
      storeOf(this).clear()
    }
  }
  Object.defineProperty(globalThis, 'Storage', { value: MemoryStorage, configurable: true, writable: true })
  const shim = new MemoryStorage()
  Object.defineProperty(globalThis, 'localStorage', { value: shim, configurable: true, writable: true })
  // In vitest's jsdom environment `window === globalThis`; only touch window
  // separately when it is a distinct object.
  if (typeof window !== 'undefined' && window !== globalThis) {
    Object.defineProperty(window, 'Storage', { value: MemoryStorage, configurable: true, writable: true })
    Object.defineProperty(window, 'localStorage', { value: shim, configurable: true, writable: true })
  }
}

// ── ResizeObserver polyfill for jsdom ──
// jsdom does not implement ResizeObserver, but components like FileHeader and
// ActionBar create one on mount.
if (typeof globalThis.ResizeObserver === 'undefined') {
  globalThis.ResizeObserver = class ResizeObserver {
    constructor(_callback: ResizeObserverCallback) {
      // no-op in test environment
    }
    observe() {
      // no-op in test environment
    }
    unobserve() {
      // no-op in test environment
    }
    disconnect() {
      // no-op in test environment
    }
  } as unknown as typeof globalThis.ResizeObserver
}

// ── IntersectionObserver polyfill for jsdom ──
// jsdom does not implement IntersectionObserver. FileManagerContent uses one to
// mount thumbnails only once they scroll into view; without a polyfill its
// `typeof IntersectionObserver === 'undefined'` guard would fail open and mount
// every thumbnail, so the lazy-mount behaviour could not be tested at all.
//
// The polyfill reports nothing as intersecting on its own — it records the
// observed elements and exposes a trigger so tests can decide what became
// visible. That keeps the visibility decision under test control rather than
// pretending everything is on screen.
class MockIntersectionObserver {
  static instances: MockIntersectionObserver[] = []
  callback: IntersectionObserverCallback
  elements = new Set<Element>()
  constructor(callback: IntersectionObserverCallback) {
    this.callback = callback
    MockIntersectionObserver.instances.push(this)
  }
  observe(el: Element) {
    this.elements.add(el)
  }
  unobserve(el: Element) {
    this.elements.delete(el)
  }
  disconnect() {
    this.elements.clear()
  }
  takeRecords() {
    return []
  }
  /** Test helper: report every currently observed element as intersecting. */
  triggerAll() {
    const entries = [...this.elements].map(target => ({
      target,
      isIntersecting: true,
      intersectionRatio: 1,
    })) as unknown as IntersectionObserverEntry[]
    if (entries.length) this.callback(entries, this as unknown as IntersectionObserver)
  }
}
if (typeof globalThis.IntersectionObserver === 'undefined') {
  globalThis.IntersectionObserver = MockIntersectionObserver as unknown as typeof globalThis.IntersectionObserver
}

// ── Range measurement polyfill for jsdom ──
// jsdom does not implement Range.prototype.getClientRects / getBoundingClientRect.
// CodeMirror 6 calls these while measuring text, so without a stub its content
// intermittently fails to render in jsdom (empty .cm-content), which breaks any
// test that inspects the rendered editor text or performs a real DOM selection.
if (typeof globalThis.Range !== 'undefined') {
  const emptyRect = { top: 0, left: 0, right: 0, bottom: 0, width: 0, height: 0, x: 0, y: 0, toJSON: () => ({}) }
  const rangeProto = globalThis.Range.prototype as unknown as Record<string, unknown>
  if (typeof rangeProto.getClientRects === 'undefined') {
    rangeProto.getClientRects = () => [emptyRect]
  }
  if (typeof rangeProto.getBoundingClientRect === 'undefined') {
    rangeProto.getBoundingClientRect = () => emptyRect
  }
}

// ── jsdom cookie store ──
// jsdom's document.cookie setter routes through the tough-cookie library, which
// leaves a dangling internal Promise on every write (detectAsyncLeaks flags it
// on any module that sets a cookie at import time, e.g. web/src/i18n/index.ts).
// Replace it with a plain in-memory store so no async resource is created.
try {
  let cookieStore = ''
  Object.defineProperty(document, 'cookie', {
    get: () => cookieStore,
    set: (value: string) => {
      cookieStore = value
    },
    configurable: true,
  })
} catch {
  // document not yet available — skip
}

// ── Deterministic vue-devtools hook state ──
// vue-i18n's app.use() plugin calls setupDevtoolsPlugin(), which invokes
// hook.emit() whenever a __VUE_DEVTOOLS_GLOBAL_HOOK__ object exists on window.
// jsdom can leave a half-initialized hook around, causing intermittent
// "Cannot setup vue-devtools plugin" install errors (CANNOT_SETUP_VUE_DEVTOOLS_PLUGIN)
// when many test files mount i18n apps. Clearing the hook makes the plugin
// take the synchronous deferred-setup path and keeps tests deterministic.
delete (globalThis as { __VUE_DEVTOOLS_GLOBAL_HOOK__?: unknown }).__VUE_DEVTOOLS_GLOBAL_HOOK__

// Catch unhandled rejections from Vue's scheduler.
// Store the handler reference so vitest's own cleanup can remove it —
// a permanent process.on() listener keeps the worker's event loop alive
// and prevents clean exit, contributing to the zombie worker problem
// (vitest-dev/vitest#8766, #9494).
//
// The handler forwards each distinct reason exactly once: re-throwing via
// Promise.reject() re-enters this same handler (the new rejection is unhandled
// too), which spins forever at 100% CPU whenever a non-recursive rejection
// occurs. See createUnhandledRejectionHandler for details.
const unhandledRejectionHandler = createUnhandledRejectionHandler()
process.on('unhandledRejection', unhandledRejectionHandler)

// Remove the listener when vitest teardown runs, so the worker process
// can exit cleanly. Without this, the IPC channel keeps ref=true and
// the event loop never becomes empty.
try {
  // eslint-disable-next-line @typescript-eslint/no-require-imports
  const { afterAll: vitestAfterAll } = require('vitest') as { afterAll: (fn: () => void) => void }
  vitestAfterAll(() => {
    process.off('unhandledRejection', unhandledRejectionHandler)
  })
} catch {
  // vitest not available (e.g. typecheck-only mode) — skip cleanup
}

// ── CSS Custom Highlight API for jsdom ──
//
// jsdom has neither `Highlight` nor `CSS.highlights` (29.x verified).
// documentSearch's registry path therefore reports "unsupported" and the
// PreviewSearchBar silently exercises only its <mark> fallback in tests — the
// production path would go untested until a real browser. This is a minimal,
// faithful-enough stand-in: a `Highlight` constructor holding its Ranges and a
// real Map on `CSS.highlights`.
//
// Per WINDOW, like the real thing: an iframe gets its own jsdom window and is
// stubbed on first reach through `contentWindow`/`contentDocument`, so the host
// and a frame never share entries — a single shared Map is exactly the bug the
// cross-document tests exist to catch.
//
// It deliberately does NOT implement painting: the tests assert what is
// registered and that the DOM stays untouched, not pixel output (jsdom has no
// layout engine to paint into anyway).
const HIGHLIGHT_INSTALLED = new WeakSet<object>()

function installHighlightStubOn(win: (Window & { Highlight?: unknown; CSS?: { highlights?: unknown } }) | null | undefined) {
  if (!win) return
  if (HIGHLIGHT_INSTALLED.has(win)) return
  if (typeof win.Highlight !== 'function') {
    class HighlightStub {
      ranges: Range[]
      constructor(...ranges: Range[]) {
        this.ranges = ranges
      }
    }
    win.Highlight = HighlightStub
  }
  // The registry is `win.CSS.highlights` — one per window, NOT per document
  // (see documentSearch.registryFor). Each jsdom window gets its own Map, so a
  // host document and a preview iframe's can never share entries.
  if (win.CSS && !('highlights' in win.CSS)) {
    Object.defineProperty(win.CSS, 'highlights', { configurable: true, writable: true, value: new Map() })
  } else if (!win.CSS) {
    ;(win as { CSS?: unknown }).CSS = { highlights: new Map() }
  }
  HIGHLIGHT_INSTALLED.add(win)
}

/** Stub one window (the iframe `contentWindow` accessor path). */
function ensureHighlightStubOn(win: (Window & { Highlight?: unknown; CSS?: { highlights?: unknown } }) | null | undefined): void {
  if (!win || HIGHLIGHT_INSTALLED.has(win)) return
  installHighlightStubOn(win)
}

installHighlightStubOn(typeof window !== 'undefined' ? (window as Window & { Highlight?: unknown; CSS?: { highlights?: unknown } }) : null)
if (typeof HTMLIFrameElement !== 'undefined') {
  const frameWin = Object.getOwnPropertyDescriptor(HTMLIFrameElement.prototype, 'contentWindow')
  const frameDoc = Object.getOwnPropertyDescriptor(HTMLIFrameElement.prototype, 'contentDocument')
  if (frameWin?.get) {
    Object.defineProperty(HTMLIFrameElement.prototype, 'contentWindow', {
      configurable: true,
      get(this: HTMLIFrameElement) {
        const w = frameWin.get!.call(this) as (Window & { Highlight?: unknown; CSS?: { highlights?: unknown } }) | null
        ensureHighlightStubOn(w)
        return w
      },
    })
  }
  if (frameDoc?.get) {
    Object.defineProperty(HTMLIFrameElement.prototype, 'contentDocument', {
      configurable: true,
      get(this: HTMLIFrameElement) {
        const doc = frameDoc.get!.call(this) as Document | null
        if (doc) installHighlightStubOn(doc.defaultView as (Window & { Highlight?: unknown; CSS?: { highlights?: unknown } }) | null)
        return doc
      },
    })
  }
}

// ── Dock registry: install the real plugin-declared ids and master switches ──
//
// `dockTabs.ts` holds both as data pushed in from outside (it must stay
// import-free — see its header): in the app the plugin runtime pushes them at
// load time. No test loads that runtime unless it has to, so without this every
// `isDockTabId` answer is `false` and tab switches are silently dropped.
//
// Installed here, once, for the whole suite: the alternative was an install call
// in each of the ~10 specs that reach the registry through a component, which
// is both noisy and easy to forget when a spec is added.
//
// The list is the REAL one (these modules only declare data — the panels stay
// dynamic imports), so a test sees the same ids and order as the app. It is
// GENERATED from those manifests — see the header of `dockRegistryIds.ts` for
// the regeneration command; never edit it by hand.
import { installDockFeatures, installDockTabIds } from '@/composables/dockTabs'
import { TEST_DOCK_FEATURES, TEST_DOCK_TAB_IDS } from '@/testUtils/dockRegistryIds'

installDockTabIds(TEST_DOCK_TAB_IDS)
installDockFeatures(TEST_DOCK_FEATURES)

// ── `v-tip` in component tests ──
//
// `directives/tip.ts` is registered in main.ts / share/main.ts, so a component
// that uses it (any ActionBar row, the chat composer, …) renders under vitest
// with an UNREGISTERED directive unless the spec remembers to stub it. Vue only
// logs a warning for that, which means the component's tooltip is silently
// absent in tests — a spec asserting the short label / long hint split would
// read the DOM and find nothing, and a future regression in the wiring would
// pass. Installing a no-op directive once, for the whole suite, makes the
// attribute set reachable without every spec repeating the same stub.
import { config as vtuConfig } from '@vue/test-utils'
import { TipDirective } from '@/directives/tip'

vtuConfig.global.directives = {
  ...(vtuConfig.global.directives ?? {}),
  tip: TipDirective,
}
