import { describe, expect, it, vi, beforeEach } from 'vitest'
import { ref } from 'vue'

// Mock composables before importing the module
const mockIsAppMode = ref(false)
const mockSshInfo = ref<any>(null)
const mockTransportAllowsH2 = ref(false)
const mockPorts = ref<Array<{ port: number; localPort: number; host?: string; direction?: string; enabled?: boolean }>>([])
const mockLoadPorts = vi.fn().mockResolvedValue(undefined)
const mockOpenPort = vi.fn()
const mockToastShow = vi.fn()
const mockHostTunnel = vi.hoisted(() => ({ supported: true }))

vi.mock('@/utils/clawbenchNative', () => ({
  getNative: () => ({ getCapabilities: () => ({ tunnel: mockHostTunnel.supported }) }),
}))

vi.mock('@/composables/useAppMode', () => ({
  useAppMode: () => ({ isAppMode: mockIsAppMode, isDesktopApp: { value: false } }),
}))

vi.mock('@/composables/usePortForward', () => ({
  usePortForward: () => ({
    sshInfo: mockSshInfo,
    // The SSH answer DID arrive in these fixtures (the composable reports it
    // separately so a failed request is not read as "SSH is off").
    sshInfoResolved: { value: true },
    transportAllowsH2: mockTransportAllowsH2,
    ports: mockPorts,
    loadPorts: mockLoadPorts,
    openPort: mockOpenPort,
  }),
}))

vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: mockToastShow }),
}))

vi.mock('@/composables/useLocale', () => ({
  gt: (key: string) => key,
}))

import {
  isLocalhostUrl,
  parseLocalhostUrl,
  localhostOpenButtonHtml,
  annotateLocalhostUrls,
  useLocalhostUrlClickHandler,
} from '@/composables/useLocalhostAnnotation'

describe('useLocalhostAnnotation', () => {
  beforeEach(() => { mockHostTunnel.supported = true })
  // --- isLocalhostUrl ---

  describe('isLocalhostUrl', () => {
    it('returns true for http://localhost with port', () => {
      expect(isLocalhostUrl('http://localhost:3000')).toBe(true)
    })

    it('returns true for https://localhost with port', () => {
      expect(isLocalhostUrl('https://localhost:3000')).toBe(true)
    })

    it('returns true for http://127.0.0.1 with port', () => {
      expect(isLocalhostUrl('http://127.0.0.1:5173')).toBe(true)
    })

    it('returns false for non-localhost URLs', () => {
      expect(isLocalhostUrl('https://example.com')).toBe(false)
    })

    it('returns false for localhost without port', () => {
      expect(isLocalhostUrl('http://localhost')).toBe(false)
    })

    it('returns false for empty string', () => {
      expect(isLocalhostUrl('')).toBe(false)
    })
  })

  // --- parseLocalhostUrl ---

  describe('parseLocalhostUrl', () => {
    it('parses http://localhost:3000', () => {
      const result = parseLocalhostUrl('http://localhost:3000')
      expect(result).toEqual({
        port: 3000,
        protocol: 'http',
        fullUrl: 'http://localhost:3000',
        path: '',
      })
    })

    it('parses https://127.0.0.1:5173/path', () => {
      const result = parseLocalhostUrl('https://127.0.0.1:5173/path')
      expect(result).toEqual({
        port: 5173,
        protocol: 'https',
        fullUrl: 'https://127.0.0.1:5173/path',
        path: '/path',
      })
    })

    it('parses URL with deep path', () => {
      const result = parseLocalhostUrl('http://localhost:8080/api/v1/status')
      expect(result).toEqual({
        port: 8080,
        protocol: 'http',
        fullUrl: 'http://localhost:8080/api/v1/status',
        path: '/api/v1/status',
      })
    })

    it('parses URL without path', () => {
      const result = parseLocalhostUrl('http://localhost:3000')
      expect(result?.path).toBe('')
      expect(result?.fullUrl).toBe('http://localhost:3000')
    })

    it('preserves query strings and fragments for forwarded pages', () => {
      const result = parseLocalhostUrl('http://localhost:3000/api?key=val&lang=zh#log')
      expect(result?.path).toBe('/api?key=val&lang=zh#log')
      expect(result?.fullUrl).toBe('http://localhost:3000/api?key=val&lang=zh#log')
      expect(parseLocalhostUrl('http://localhost:3000?x=1')?.path).toBe('/?x=1')
    })

    it('refuses a path containing a backslash', () => {
      // The path is pasted onto `protocol://localhost:port` by the native
      // shell; a backslash there is read as a path separator by some URL
      // parsers, so such a URL must not be forwarded.
      expect(parseLocalhostUrl('http://localhost:3000/a\\b')).toBeNull()
    })

    it('rejects an out-of-range port', () => {
      expect(parseLocalhostUrl('http://localhost:0/x')).toBeNull()
      expect(parseLocalhostUrl('http://localhost:65536/x')).toBeNull()
    })

    it('returns null for non-localhost URL', () => {
      expect(parseLocalhostUrl('https://example.com:3000')).toBeNull()
    })

    it('returns null for localhost without port', () => {
      expect(parseLocalhostUrl('http://localhost')).toBeNull()
    })
  })

  // --- localhostOpenButtonHtml ---

  describe('localhostOpenButtonHtml', () => {
    it('generates button HTML with data attributes', () => {
      const html = localhostOpenButtonHtml(3000, 'http', 'http://localhost:3000')
      expect(html).toContain('class="chat-url-open-btn"')
      expect(html).toContain('data-port="3000"')
      expect(html).toContain('data-protocol="http"')
      expect(html).toContain('data-url="http://localhost:3000"')
      expect(html).toContain('title="Open in WebView"')
      expect(html).not.toContain('data-path')
    })

    it('includes data-path attribute when path is provided', () => {
      const html = localhostOpenButtonHtml(3000, 'http', 'http://localhost:3000/api/status', '/api/status')
      expect(html).toContain('data-path="/api/status"')
    })

    it('omits data-path when path is empty string', () => {
      const html = localhostOpenButtonHtml(3000, 'http', 'http://localhost:3000', '')
      expect(html).not.toContain('data-path')
    })

    it('escapes special characters in URL', () => {
      const html = localhostOpenButtonHtml(3000, 'http', 'http://localhost:3000/path?a=1&b=2')
      expect(html).toContain('data-url="http://localhost:3000/path?a=1&amp;b=2"')
    })
  })

  // --- annotateLocalhostUrls ---

  describe('annotateLocalhostUrls', () => {
    beforeEach(() => {
      mockIsAppMode.value = false
      mockSshInfo.value = null
      mockTransportAllowsH2.value = false
    })

    it('returns empty string unchanged', () => {
      expect(annotateLocalhostUrls('')).toBe('')
    })

    it('returns HTML unchanged in web mode (isAppMode=false)', () => {
      mockIsAppMode.value = false
      const html = '<p>Visit http://localhost:3000</p>'
      expect(annotateLocalhostUrls(html)).toBe(html)
    })

    it('returns HTML unchanged when SSH is disabled', () => {
      mockIsAppMode.value = true
      mockSshInfo.value = { enabled: false }
      const html = '<p>Visit http://localhost:3000</p>'
      expect(annotateLocalhostUrls(html)).toBe(html)
    })

    it('does not annotate when the host disables tunnels even with both server transports available', () => {
      mockIsAppMode.value = true
      mockSshInfo.value = { enabled: true }
      mockTransportAllowsH2.value = true
      mockHostTunnel.supported = false
      const html = '<p>Visit http://localhost:3000</p>'
      expect(annotateLocalhostUrls(html)).toBe(html)
    })

    it('annotates when SSH is off but h2 carries the tunnel (h2-only install)', () => {
      // Regression: keying off the SSH listener alone skipped annotation on an
      // h2-only install, whose localhost URLs would render as dead plain text.
      mockIsAppMode.value = true
      mockSshInfo.value = { enabled: false }
      mockTransportAllowsH2.value = true
      const html = '<p>Visit http://localhost:3000</p>'
      const result = annotateLocalhostUrls(html)
      expect(result).toContain('chat-url-open-btn')
      expect(result).toContain('data-port="3000"')
    })

    it('annotates bare localhost URLs when SSH enabled and app mode', () => {
      mockIsAppMode.value = true
      mockSshInfo.value = { enabled: true }
      const html = '<p>Visit http://localhost:3000</p>'
      const result = annotateLocalhostUrls(html)
      expect(result).toContain('chat-url-open-btn')
      expect(result).toContain('data-port="3000"')
    })

    it('preserves path in annotated localhost URL', () => {
      mockIsAppMode.value = true
      mockSshInfo.value = { enabled: true }
      const html = '<p>Visit http://localhost:3000/api/status</p>'
      const result = annotateLocalhostUrls(html)
      expect(result).toContain('chat-url-open-btn')
      expect(result).toContain('data-path="/api/status"')
      // Assert the ATTRIBUTE, not a substring: `href="…"` also matches inside
      // `data-href="…"`, so the old form could not tell an anchor from a span.
      expect(result).toContain('data-href="http://localhost:3000/api/status"')
      expect(result).not.toContain('<a ')
    })

    it('preserves path in <a> tag annotation', () => {
      mockIsAppMode.value = true
      mockSshInfo.value = { enabled: true }
      const html = '<a href="http://localhost:5173/dashboard">link</a>'
      const result = annotateLocalhostUrls(html)
      expect(result).toContain('chat-url-open-btn')
      expect(result).toContain('data-path="/dashboard"')
    })

    it('annotates localhost URLs inside <a> tags', () => {
      mockIsAppMode.value = true
      mockSshInfo.value = { enabled: true }
      const html = '<a href="http://localhost:5173">link</a>'
      const result = annotateLocalhostUrls(html)
      expect(result).toContain('chat-url-open-btn')
      expect(result).toContain('data-port="5173"')
    })

    it('annotates localhost URLs inside <code> tags', () => {
      mockIsAppMode.value = true
      mockSshInfo.value = { enabled: true }
      const html = '<code>http://localhost:8080</code>'
      const result = annotateLocalhostUrls(html)
      expect(result).toContain('chat-url-open-btn')
      expect(result).toContain('data-port="8080"')
    })

    it('annotates inside <pre> blocks', () => {
      mockIsAppMode.value = true
      mockSshInfo.value = { enabled: true }
      const html = '<pre>http://localhost:3000</pre>'
      const result = annotateLocalhostUrls(html)
      expect(result).toContain('chat-url-open-btn')
    })

    it('annotates 127.0.0.1 URLs', () => {
      mockIsAppMode.value = true
      mockSshInfo.value = { enabled: true }
      const html = '<p>http://127.0.0.1:9090</p>'
      const result = annotateLocalhostUrls(html)
      expect(result).toContain('chat-url-open-btn')
      expect(result).toContain('data-port="9090"')
    })

    // The marker is what tells the global external-link click layer (a CAPTURE
    // listener that stops propagation) to step aside. Without it, clicking the
    // TEXT of a localhost URL went to the system browser, which resolves
    // `localhost` against the device and shows a dead page.
    it('marks annotated links with data-localhost', () => {
      mockIsAppMode.value = true
      mockSshInfo.value = { enabled: true }

      for (const html of [
        '<p>Visit http://localhost:3000</p>',
        '<a href="http://localhost:5173">link</a>',
        '<code>http://localhost:8080</code>',
      ]) {
        const result = annotateLocalhostUrls(html)
        expect(result, html).toContain('data-localhost')
        expect(result, html).toContain('md-external-link')
      }
    })

    // A non-localhost URL must NOT get the marker: it belongs to the generic
    // external-link dialog, and marking it would silently disable that.
    it('does not mark non-localhost links', () => {
      mockIsAppMode.value = true
      mockSshInfo.value = { enabled: true }
      const result = annotateLocalhostUrls('<p>https://example.com/x</p>')
      expect(result).not.toContain('data-localhost')
    })

    it('handles null sshInfo (not yet loaded) as enabled', () => {
      mockIsAppMode.value = true
      mockSshInfo.value = null
      const html = '<p>http://localhost:3000</p>'
      const result = annotateLocalhostUrls(html)
      // null = still loading, should annotate (same as enabled)
      expect(result).toContain('chat-url-open-btn')
    })
  })

  // --- useLocalhostUrlClickHandler ---

  describe('useLocalhostUrlClickHandler', () => {
    let handleLocalhostUrlClick: (event: MouseEvent) => boolean
    let openLocalhostUrl: (element: Element, port: number, protocol: string, path?: string) => Promise<boolean>

    beforeEach(() => {
      mockIsAppMode.value = true
      mockSshInfo.value = { enabled: true }
      mockTransportAllowsH2.value = false
      mockPorts.value = [
        { port: 3000, localPort: 3000, host: '', direction: 'forward', enabled: true },
        { port: 5173, localPort: 3000, host: '', direction: 'forward', enabled: true },
      ]
      mockLoadPorts.mockReset().mockResolvedValue(undefined)
      mockOpenPort.mockReset()
      mockToastShow.mockReset()
      const handler = useLocalhostUrlClickHandler()
      handleLocalhostUrlClick = handler.handleLocalhostUrlClick
      openLocalhostUrl = handler.openLocalhostUrl
    })

    function createClickEvent(target: Element): MouseEvent {
      const event = {
        target,
        preventDefault: vi.fn(),
        stopPropagation: vi.fn(),
      } as unknown as MouseEvent
      return event
    }

    it('returns false in web mode', () => {
      mockIsAppMode.value = false
      const btn = document.createElement('button')
      btn.className = 'chat-url-open-btn'
      const event = createClickEvent(btn)
      expect(handleLocalhostUrlClick(event)).toBe(false)
    })

    it('handles click on .chat-url-open-btn icon button', async () => {
      const btn = document.createElement('button')
      btn.className = 'chat-url-open-btn'
      btn.setAttribute('data-port', '3000')
      btn.setAttribute('data-protocol', 'http')
      const event = createClickEvent(btn)
      const result = handleLocalhostUrlClick(event)
      expect(result).toBe(true)
      expect(event.preventDefault).toHaveBeenCalled()
      expect(event.stopPropagation).toHaveBeenCalled()
      // openLocalhostUrl is fire-and-forget, wait for it
      await vi.waitFor(() => {
        expect(mockOpenPort).toHaveBeenCalledWith(3000, 'http', undefined, undefined)
      })
    })

    it('blocks an old localhost anchor when the host disables tunnels without opening the device loopback', async () => {
      mockHostTunnel.supported = false
      mockTransportAllowsH2.value = true
      const anchor = document.createElement('a')
      anchor.href = 'http://localhost:5173'
      const openSpy = vi.spyOn(window, 'open').mockImplementation(() => null)
      try {
        expect(handleLocalhostUrlClick(createClickEvent(anchor))).toBe(true)
        await vi.waitFor(() => { expect(mockToastShow).toHaveBeenCalled() })
        expect(mockOpenPort).not.toHaveBeenCalled()
        expect(openSpy).not.toHaveBeenCalled()
      } finally {
        openSpy.mockRestore()
      }
    })

    it('handles click on .chat-url-open-btn with path', async () => {
      const btn = document.createElement('button')
      btn.className = 'chat-url-open-btn'
      btn.setAttribute('data-port', '3000')
      btn.setAttribute('data-protocol', 'http')
      btn.setAttribute('data-path', '/api/status')
      const event = createClickEvent(btn)
      handleLocalhostUrlClick(event)
      await vi.waitFor(() => {
        expect(mockOpenPort).toHaveBeenCalledWith(3000, 'http', undefined, '/api/status')
      })
    })

    it('ignores icon button with invalid port', () => {
      const btn = document.createElement('button')
      btn.className = 'chat-url-open-btn'
      btn.setAttribute('data-port', '0')
      btn.setAttribute('data-protocol', 'http')
      const event = createClickEvent(btn)
      const result = handleLocalhostUrlClick(event)
      expect(result).toBe(true)
      expect(event.preventDefault).toHaveBeenCalled()
      // Should not call openLocalhostUrl with port <= 0
      expect(mockOpenPort).not.toHaveBeenCalled()
    })

    // The text of a localhost URL is a SPAN now (no <a href>), so the click
    // handler has to recognise the span shape — the icon button alone is not
    // the primary affordance and users tap the URL text.
    it('handles click on a localhost link span', async () => {
      const span = document.createElement('span')
      span.className = 'md-external-link'
      span.setAttribute('data-href', 'http://localhost:5173/dashboard')
      span.setAttribute('data-localhost', '')
      span.textContent = 'http://localhost:5173/dashboard'
      document.body.appendChild(span)
      const event = createClickEvent(span)

      const result = handleLocalhostUrlClick(event)
      expect(result).toBe(true)
      expect(event.preventDefault).toHaveBeenCalled()
      expect(event.stopPropagation).toHaveBeenCalled()
      // openPort receives the LOCAL forwarded port (the mock maps 5173 -> 3000).
      await vi.waitFor(() => {
        expect(mockOpenPort).toHaveBeenCalledWith(3000, 'http', undefined, '/dashboard')
      })
      document.body.removeChild(span)
    })

    // A plain external span must NOT be captured by the localhost handler.
    it('ignores a non-localhost link span', () => {
      const span = document.createElement('span')
      span.className = 'md-external-link'
      span.setAttribute('data-href', 'https://example.com/x')
      const event = createClickEvent(span)
      expect(handleLocalhostUrlClick(event)).toBe(false)
      expect(mockOpenPort).not.toHaveBeenCalled()
    })

    it('handles click on <a> tag with localhost href', async () => {
      const anchor = document.createElement('a')
      anchor.setAttribute('href', 'http://localhost:5173')
      anchor.textContent = 'link'
      const event = createClickEvent(anchor)
      const result = handleLocalhostUrlClick(event)
      expect(result).toBe(true)
      expect(event.preventDefault).toHaveBeenCalled()
    })

    it('handles click on <a> tag with localhost href and path', async () => {
      const anchor = document.createElement('a')
      anchor.setAttribute('href', 'http://localhost:5173/dashboard')
      anchor.textContent = 'link'
      const event = createClickEvent(anchor)
      handleLocalhostUrlClick(event)
      await vi.waitFor(() => {
        expect(mockOpenPort).toHaveBeenCalledWith(3000, 'http', undefined, '/dashboard')
      })
    })

    it('falls back to window.open when SSH disabled (anchor click)', async () => {
      mockSshInfo.value = { enabled: false }
      const anchor = document.createElement('a')
      anchor.setAttribute('href', 'http://localhost:5173')
      anchor.textContent = 'link'
      const openSpy = vi.spyOn(window, 'open').mockImplementation(() => null)
      const event = createClickEvent(anchor)
      handleLocalhostUrlClick(event)
      await vi.waitFor(() => {
        expect(openSpy).toHaveBeenCalledWith('http://localhost:5173', '_blank')
      })
      openSpy.mockRestore()
    })

    it('shows info toast when SSH disabled (anchor click)', async () => {
      mockSshInfo.value = { enabled: false }
      const anchor = document.createElement('a')
      anchor.setAttribute('href', 'http://localhost:5173')
      anchor.textContent = 'link'
      const event = createClickEvent(anchor)
      handleLocalhostUrlClick(event)
      await vi.waitFor(() => {
        expect(mockToastShow).toHaveBeenCalledWith('chat.localhost.sshDisabled', { icon: 'info', type: 'info' })
      })
    })

    it('forwards (not falls back) on an h2-only install despite SSH being off', async () => {
      // SSH listener off, but the h2 path carries the forward: the click must
      // register and open the port instead of falling through to the browser,
      // and must NOT show the "port mapping is not enabled" toast.
      mockSshInfo.value = { enabled: false }
      mockTransportAllowsH2.value = true
      const anchor = document.createElement('a')
      anchor.setAttribute('href', 'http://localhost:5173')
      anchor.textContent = 'link'
      const openSpy = vi.spyOn(window, 'open').mockImplementation(() => null)
      const event = createClickEvent(anchor)
      handleLocalhostUrlClick(event)
      await vi.waitFor(() => {
        expect(mockOpenPort).toHaveBeenCalledWith(3000, 'http', undefined, undefined)
      })
      expect(openSpy).not.toHaveBeenCalled()
      expect(mockToastShow).not.toHaveBeenCalledWith('chat.localhost.sshDisabled', { icon: 'info', type: 'info' })
      openSpy.mockRestore()
    })

    it('returns false for non-localhost anchor click', () => {
      const anchor = document.createElement('a')
      anchor.setAttribute('href', 'https://example.com')
      anchor.textContent = 'link'
      const event = createClickEvent(anchor)
      expect(handleLocalhostUrlClick(event)).toBe(false)
    })

    it('returns false for click on non-special element', () => {
      const div = document.createElement('div')
      const event = createClickEvent(div)
      expect(handleLocalhostUrlClick(event)).toBe(false)
    })

    // --- openLocalhostUrl ---

    it('openLocalhostUrl returns true on success', async () => {
      const btn = document.createElement('button')
      const result = await openLocalhostUrl(btn, 3000, 'http')
      expect(result).toBe(true)
      expect(mockOpenPort).toHaveBeenCalledWith(3000, 'http', undefined, undefined)
      expect(btn.classList.contains('loading')).toBe(false)
    })

    it('openLocalhostUrl opens the original port when no mapping exists (no auto registration)', async () => {
      mockPorts.value = []
      const btn = document.createElement('button')
      const result = await openLocalhostUrl(btn, 9999, 'http')
      expect(result).toBe(true)
      expect(mockOpenPort).toHaveBeenCalledWith(9999, 'http', undefined, undefined)
    })

    it('openLocalhostUrl passes path to openPort', async () => {
      const btn = document.createElement('button')
      const result = await openLocalhostUrl(btn, 3000, 'http', '/api/status')
      expect(result).toBe(true)
      expect(mockOpenPort).toHaveBeenCalledWith(3000, 'http', undefined, '/api/status')
    })

    it('openLocalhostUrl returns false when SSH disabled', async () => {
      mockSshInfo.value = { enabled: false }
      const btn = document.createElement('button')
      const result = await openLocalhostUrl(btn, 3000, 'http')
      expect(result).toBe(false)
      expect(mockToastShow).toHaveBeenCalledWith('chat.localhost.sshDisabled', { icon: 'info', type: 'info' })
    })

    it('openLocalhostUrl opens on an h2-only install (SSH off, h2 allowed)', async () => {
      // Regression: the guard refused whenever the SSH listener was off, so an
      // h2-only install could never open a forwarded localhost URL.
      mockSshInfo.value = { enabled: false }
      mockTransportAllowsH2.value = true
      const btn = document.createElement('button')
      const result = await openLocalhostUrl(btn, 3000, 'http')
      expect(result).toBe(true)
      expect(mockOpenPort).toHaveBeenCalledWith(3000, 'http', undefined, undefined)
      expect(mockToastShow).not.toHaveBeenCalledWith('chat.localhost.sshDisabled', { icon: 'info', type: 'info' })
    })

    it('openLocalhostUrl shows error toast on failure', async () => {
      mockLoadPorts.mockRejectedValueOnce(new Error('fail'))
      const btn = document.createElement('button')
      const result = await openLocalhostUrl(btn, 3000, 'http')
      expect(result).toBe(true)
      expect(mockToastShow).toHaveBeenCalledWith('chat.localhost.openFailed', { icon: 'error', type: 'error' })
      expect(btn.classList.contains('loading')).toBe(false)
    })

    it('openLocalhostUrl prevents double-click while opening', async () => {
      let resolveOpen: () => void
      mockLoadPorts.mockReturnValue(new Promise<void>(r => { resolveOpen = r }))
      const btn = document.createElement('button')
      // First call — starts opening
      const p1 = openLocalhostUrl(btn, 3000, 'http')
      // Second call while first is in progress — should return true (already opening)
      const result2 = await openLocalhostUrl(btn, 3000, 'http')
      expect(result2).toBe(true)
      // Resolve the first call
      resolveOpen!()
      await p1
    })
  })
})
