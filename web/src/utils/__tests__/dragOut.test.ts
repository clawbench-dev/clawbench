import { describe, expect, it } from 'vitest'
import { buildDragOutUrl, guessMimeForName, setDownloadUrlDragData, dragOutMode, DOWNLOAD_URL_MIME } from '../dragOut'

describe('guessMimeForName', () => {
  it('maps common extensions and falls back to octet-stream', () => {
    expect(guessMimeForName('a.png')).toBe('image/png')
    expect(guessMimeForName('a.PDF')).toBe('application/pdf')
    expect(guessMimeForName('a.zip')).toBe('application/zip')
    expect(guessMimeForName('a.unknown')).toBe('application/octet-stream')
    expect(guessMimeForName('noext')).toBe('application/octet-stream')
  })
})

describe('buildDragOutUrl', () => {
  it('returns null for an empty list', () => {
    expect(buildDragOutUrl([])).toBeNull()
  })

  it('returns null when any item is a directory', () => {
    expect(buildDragOutUrl([{ path: 'src', name: 'src', isDir: true }])).toBeNull()
    expect(buildDragOutUrl([
      { path: 'a.txt', name: 'a.txt' },
      { path: 'src', name: 'src', isDir: true },
    ])).toBeNull()
  })

  it('uses the raw download URL for a single file', () => {
    const out = buildDragOutUrl([{ path: 'docs/readme.md', name: 'readme.md' }])
    expect(out).not.toBeNull()
    expect(out!.name).toBe('readme.md')
    expect(out!.mime).toBe('text/plain')
    expect(out!.url).toContain('/api/fs/raw/docs/readme.md?download=1')
    expect(out!.url.startsWith('http')).toBe(true)
  })

  it('uses an absolute target for an absolute path', () => {
    const out = buildDragOutUrl([{ path: '/tmp/a.txt', name: 'a.txt' }])
    expect(out!.url).toContain('/api/fs/raw/?download=1&target=')
    expect(out!.url).toContain(encodeURIComponent('/tmp/a.txt'))
  })

  it('packs several files into one zip archive URL', () => {
    const out = buildDragOutUrl([
      { path: 'a.txt', name: 'a.txt' },
      { path: 'b c.txt', name: 'b c.txt' },
    ])
    expect(out!.mime).toBe('application/zip')
    expect(out!.name).toBe('clawbench-2-files.zip')
    expect(out!.url).toBe(`${location.origin}/api/file/archive?path=a.txt&path=b%20c.txt`)
  })
})

describe('setDownloadUrlDragData', () => {
  function makeDT() {
    const store: Record<string, string> = {}
    return {
      setData: (k: string, v: string) => { store[k] = v },
      getData: (k: string) => store[k] ?? '',
    }
  }

  it('writes mime:name:url and escapes colons in the name', () => {
    const dt = makeDT()
    expect(setDownloadUrlDragData(dt, { url: 'http://x/a', name: 'a:b.txt', mime: 'text/plain' })).toBe(true)
    expect(dt.getData(DOWNLOAD_URL_MIME)).toBe('text/plain:a_b.txt:http://x/a')
  })

  it('returns false when there is no dataTransfer or target', () => {
    expect(setDownloadUrlDragData(null, { url: 'http://x/a', name: 'a', mime: 'text/plain' })).toBe(false)
    expect(setDownloadUrlDragData(makeDT(), null)).toBe(false)
  })
})

describe('dragOutMode', () => {
  it('uses DownloadURL everywhere except a Linux desktop shell', () => {
    expect(dragOutMode({ isElectron: false, isLinux: false, altKey: false })).toBe('downloadurl')
    expect(dragOutMode({ isElectron: false, isLinux: true, altKey: false })).toBe('downloadurl')
    expect(dragOutMode({ isElectron: true, isLinux: false, altKey: false })).toBe('downloadurl')
    expect(dragOutMode({ isElectron: true, isLinux: true, altKey: false })).toBe('none')
    expect(dragOutMode({ isElectron: true, isLinux: true, altKey: true })).toBe('native')
  })
})
