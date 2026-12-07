import { describe, expect, it } from 'vitest'
import { normalizeFileEntry, isUploadPath, isImageFile, dedupeFiles, buildSendChannels, buildSendPayload, buildRetryPayload, folderRelPath, isDirUploadFile, isUrlEntry, isQuoteEntry, isSafeExternalUrl } from '@/utils/fileAttachmentUtils.ts'

describe('normalizeFileEntry', () => {
  it('normalizes string to { path, isDir: false } object', () => {
    expect(normalizeFileEntry('/foo/bar.txt')).toEqual({ path: '/foo/bar.txt', isDir: false })
  })
  it('normalizes object with path only', () => {
    expect(normalizeFileEntry({ path: '/baz/qux.go' })).toEqual({ path: '/baz/qux.go', isDir: false })
  })
  it('normalizes object with path and isDir true', () => {
    expect(normalizeFileEntry({ path: '/src', isDir: true })).toEqual({ path: '/src', isDir: true })
  })
  it('normalizes object with path and isDir false', () => {
    expect(normalizeFileEntry({ path: '/main.go', isDir: false })).toEqual({ path: '/main.go', isDir: false })
  })
  it('preserves startLine and endLine', () => {
    expect(normalizeFileEntry({ path: '/foo.ts', isDir: false, startLine: 10, endLine: 20 })).toEqual({ path: '/foo.ts', isDir: false, startLine: 10, endLine: 20 })
  })
  it('preserves startLine only', () => {
    expect(normalizeFileEntry({ path: '/bar.go', isDir: false, startLine: 5 })).toEqual({ path: '/bar.go', isDir: false, startLine: 5 })
  })
  it('string input has no line info', () => {
    const result = normalizeFileEntry('/foo.ts')
    expect(result.startLine).toBeUndefined()
    expect(result.endLine).toBeUndefined()
  })
  it('handles object with empty path', () => {
    expect(normalizeFileEntry({ path: '' })).toEqual({ path: '', isDir: false })
  })
  it('handles object with undefined path', () => {
    expect(normalizeFileEntry({ path: undefined as any })).toEqual({ path: '', isDir: false })
  })

  // This function rebuilds the entry field-by-field on EVERY render and dedupe
  // pass, so any quote field it forgets is silently lost. sourceKind decides
  // how the drawer labels the quote, and it cannot be re-derived — a terminal
  // quote ('selection') has no path and no url, exactly like a chat quote.
  it('preserves a quote sourceKind through normalization', () => {
    const normalized = normalizeFileEntry({
      path: '', kind: 'quote', id: 'q1', text: 'npm run build', sourceKind: 'selection',
    })

    expect(normalized.sourceKind).toBe('selection')
    expect(normalized.text).toBe('npm run build')
  })

  it('omits sourceKind when absent rather than writing undefined', () => {
    const normalized = normalizeFileEntry({ path: '/a.ts' })

    expect('sourceKind' in normalized).toBe(false)
  })

  // Same silent-loss hazard as sourceKind above, one step worse: these are the
  // only route back to the origin, so dropping one here makes the quote
  // unjumpable with no visible symptom.
  //
  // The bag is copied WHOLE, so the property that matters is that an ARBITRARY
  // key survives — including one this build has never heard of. Enumerating
  // today's eight names would let the next source regress exactly the way
  // `mailId`/`sourceDir` did.
  it('preserves the whole locator bag through normalization', () => {
    const normalized = normalizeFileEntry({
      path: '每日构建 (#12)', kind: 'quote', id: 'q1', text: '构建失败',
      locators: {
        commit: 'a1b2c3d', task: '12', session: 'sess-abc',
        message: '42', execution: 'exec-7', deploy: 'd-42',
      },
    })

    expect(normalized.locators).toEqual({
      commit: 'a1b2c3d', task: '12', session: 'sess-abc',
      message: '42', execution: 'exec-7', deploy: 'd-42',
    })
  })

  it('omits an absent locator bag rather than writing an empty object', () => {
    const normalized = normalizeFileEntry({ path: '/a.ts' })

    expect('locators' in normalized).toBe(false)
  })
})

describe('isUploadPath', () => {
  it('returns true for .clawbench/uploads/ path', () => {
    expect(isUploadPath('.clawbench/uploads/image.png')).toBe(true)
  })
  it('returns true for .clawbench\\uploads\\ path (Windows)', () => {
    expect(isUploadPath('.clawbench\\uploads\\image.png')).toBe(true)
  })
  it('returns false for regular path', () => {
    expect(isUploadPath('/src/main.go')).toBe(false)
  })
  it('returns false for path that contains uploads but does not start with it', () => {
    expect(isUploadPath('project/.clawbench/uploads/image.png')).toBe(false)
  })
  it('returns false for empty string', () => {
    expect(isUploadPath('')).toBe(false)
  })
})

describe('isImageFile', () => {
  it('detects .png', () => { expect(isImageFile('photo.png')).toBe(true) })
  it('detects .jpg', () => { expect(isImageFile('photo.jpg')).toBe(true) })
  it('detects .jpeg', () => { expect(isImageFile('photo.jpeg')).toBe(true) })
  it('detects .gif', () => { expect(isImageFile('anim.gif')).toBe(true) })
  it('detects .webp', () => { expect(isImageFile('photo.webp')).toBe(true) })
  it('detects .svg', () => { expect(isImageFile('icon.svg')).toBe(true) })
  it('detects .bmp', () => { expect(isImageFile('image.bmp')).toBe(true) })
  it('detects .avif', () => { expect(isImageFile('photo.avif')).toBe(true) })
  it('detects uppercase extension', () => { expect(isImageFile('photo.PNG')).toBe(true) })
  it('detects mixed case extension', () => { expect(isImageFile('photo.JpG')).toBe(true) })
  it('returns false for non-image extension', () => { expect(isImageFile('main.go')).toBe(false) })
  it('returns false for .txt', () => { expect(isImageFile('readme.txt')).toBe(false) })
  it('returns false for null', () => { expect(isImageFile(null)).toBe(false) })
  it('returns false for undefined', () => { expect(isImageFile(undefined)).toBe(false) })
  it('returns false for empty string', () => { expect(isImageFile('')).toBe(false) })
  it('returns false for path without extension', () => { expect(isImageFile('/path/to/file')).toBe(false) })
  it('handles .ico', () => { expect(isImageFile('favicon.ico')).toBe(true) })
  it('handles .tiff', () => { expect(isImageFile('scan.tiff')).toBe(true) })
  it('handles .tif', () => { expect(isImageFile('scan.tif')).toBe(true) })
})

describe('dedupeFiles', () => {
  it('returns empty array for empty input', () => {
    expect(dedupeFiles([])).toEqual([])
  })

  it('returns same array when no duplicates', () => {
    const files = [
      { path: '/a.go', isDir: false },
      { path: '/b.go', isDir: false },
    ]
    expect(dedupeFiles(files)).toEqual(files)
  })

  it('removes duplicate paths keeping first occurrence', () => {
    const files = [
      { path: '/a.go', isDir: false },
      { path: '/b.go', isDir: false },
      { path: '/a.go', isDir: false },
    ]
    expect(dedupeFiles(files)).toEqual([
      { path: '/a.go', isDir: false },
      { path: '/b.go', isDir: false },
    ])
  })

  it('keeps distinct line ranges of one file separate', () => {
    const files = [
      { path: '/a.go', isDir: false },
      { path: '/a.go', isDir: false, startLine: 5, endLine: 15 },
      { path: '/a.go', isDir: false, startLine: 20, endLine: 30 },
    ]
    expect(dedupeFiles(files)).toEqual([
      { path: '/a.go', isDir: false },
      { path: '/a.go', isDir: false, startLine: 5, endLine: 15 },
      { path: '/a.go', isDir: false, startLine: 20, endLine: 30 },
    ])
  })

  it('collapses exact duplicates (same path and range)', () => {
    const files = [
      { path: '/a.go', isDir: false, startLine: 10, endLine: 20 },
      { path: '/a.go', isDir: false, startLine: 10, endLine: 20 },
    ]
    expect(dedupeFiles(files)).toEqual([
      { path: '/a.go', isDir: false, startLine: 10, endLine: 20 },
    ])
  })

  it('normalizes string entries', () => {
    expect(dedupeFiles(['/a.go' as unknown as { path: string }])).toEqual([
      { path: '/a.go', isDir: false },
    ])
  })
})

describe('buildSendChannels', () => {
  it('sends plain files through filePaths', () => {
    const { filePaths, entries } = buildSendChannels([
      { path: '/a.go', isDir: false },
      { path: '/b.go', isDir: false },
    ])
    expect(filePaths).toEqual(['/a.go', '/b.go'])
    expect(entries).toEqual([])
  })

  it('routes every entry of a ranged path through entries and excludes the path from filePaths', () => {
    const { filePaths, entries } = buildSendChannels([
      { path: '/md/guide.md', isDir: false },                               // whole-file attach
      { path: '/md/guide.md', isDir: false, startLine: 5, endLine: 15 },    // diagram range
      { path: '/md/other.md', isDir: false },
    ])
    // guide.md carries a range → ALL its entries go through entries channel,
    // and guide.md never appears in filePaths (backend would strip the ranged
    // entry otherwise).
    expect(filePaths).toEqual(['/md/other.md'])
    expect(entries).toEqual([
      { path: '/md/guide.md', isDir: false },
      { path: '/md/guide.md', isDir: false, startLine: 5, endLine: 15 },
    ])
  })

  it('sends an app item through entries only — it has no path at all', () => {
    // An item's path is '' — putting it in filePaths would hand the backend an
    // empty path to resolve, which 404s the whole send.
    const item = {
      path: '',
      kind: 'item' as const,
      title: '把导出功能补上',
      subtitle: '待办 · 未完成',
      text: '待办 #12',
      images: ['.clawbench/uploads/' + 'a'.repeat(64) + '.png'],
    }
    const { filePaths, entries } = buildSendChannels([item, { path: '/a.go', isDir: false }])
    expect(filePaths).toEqual(['/a.go'])
    // normalizeFileEntry adds isDir/line placeholders; the payload survives as-is.
    expect(entries).toHaveLength(1)
    expect(entries[0]).toMatchObject(item)
  })

  it('keeps multiple distinct ranges of one path together in entries', () => {
    const { filePaths, entries } = buildSendChannels([
      { path: '/md/guide.md', isDir: false, startLine: 5, endLine: 15 },
      { path: '/md/guide.md', isDir: false, startLine: 30, endLine: 40 },
    ])
    expect(filePaths).toEqual([])
    expect(entries).toHaveLength(2)
  })
})

describe('folderRelPath', () => {
  it('returns the full directory portion including top-level folder', () => {
    expect(folderRelPath({ webkitRelativePath: 'src/utils/helper.ts' })).toBe('src/utils')
  })
  it('returns the single top-level folder for a file at folder root', () => {
    expect(folderRelPath({ webkitRelativePath: 'src/helper.ts' })).toBe('src')
  })
  it('handles deeply nested paths', () => {
    expect(folderRelPath({ webkitRelativePath: 'a/b/c/d/file.txt' })).toBe('a/b/c/d')
  })
  it('normalizes backslash separators (Windows)', () => {
    expect(folderRelPath({ webkitRelativePath: 'src\\utils\\helper.ts' })).toBe('src/utils')
  })
  it('returns empty string for a file without webkitRelativePath (loose drop)', () => {
    expect(folderRelPath({ name: 'file.txt' })).toBe('')
  })
  it('returns empty string for empty webkitRelativePath', () => {
    expect(folderRelPath({ webkitRelativePath: '' })).toBe('')
  })
  it('returns empty string for missing webkitRelativePath', () => {
    expect(folderRelPath({})).toBe('')
  })
  it('returns empty string for null/undefined file', () => {
    expect(folderRelPath(null as any)).toBe('')
    expect(folderRelPath(undefined as any)).toBe('')
  })
})

describe('isDirUploadFile', () => {
  it('returns true for a file that belongs to a folder', () => {
    expect(isDirUploadFile({ webkitRelativePath: 'src/main.go' })).toBe(true)
  })
  it('returns false for a loose file', () => {
    expect(isDirUploadFile({ name: 'main.go' })).toBe(false)
  })
})

// ── URL attachments (GitHub issue / PR references) ──

describe('URL attachments', () => {
  it('normalizeFileEntry preserves kind and url', () => {
    const entry = { path: 'acme/widgets#123', kind: 'url' as const, url: 'https://github.com/acme/widgets/issues/123' }
    const norm = normalizeFileEntry(entry)
    expect(norm.kind).toBe('url')
    expect(norm.url).toBe('https://github.com/acme/widgets/issues/123')
    expect(norm.path).toBe('acme/widgets#123')
  })

  it('isUrlEntry is true only for url kind with an address', () => {
    expect(isUrlEntry({ path: 'x', kind: 'url', url: 'https://x' })).toBe(true)
    expect(isUrlEntry({ path: 'x', kind: 'url' })).toBe(false)
    expect(isUrlEntry({ path: '/local/file.ts' })).toBe(false)
  })

  it('isSafeExternalUrl allows only http(s) and rejects executable schemes', () => {
    // URL entries are persisted then re-rendered into an anchor href, so the
    // address is data: a javascript:/data: URL must never become a live link.
    expect(isSafeExternalUrl('https://github.com/o/r/issues/1')).toBe(true)
    expect(isSafeExternalUrl('http://example.com/x')).toBe(true)
    expect(isSafeExternalUrl('javascript:alert(1)')).toBe(false)
    expect(isSafeExternalUrl('data:text/html,<script>alert(1)</script>')).toBe(false)
    expect(isSafeExternalUrl('file:///etc/passwd')).toBe(false)
    expect(isSafeExternalUrl('')).toBe(false)
    expect(isSafeExternalUrl(undefined)).toBe(false)
  })

  it('dedupeFiles dedupes URLs by address, not label', () => {
    const a = { path: 'label-a', kind: 'url' as const, url: 'https://github.com/o/r/issues/1' }
    const b = { path: 'label-b', kind: 'url' as const, url: 'https://github.com/o/r/issues/1' }
    const result = dedupeFiles([a, b])
    expect(result).toHaveLength(1)
    expect(result[0].url).toBe('https://github.com/o/r/issues/1')
  })

  it('dedupeFiles keeps distinct URLs', () => {
    const a = { path: 'a', kind: 'url' as const, url: 'https://github.com/o/r/issues/1' }
    const b = { path: 'b', kind: 'url' as const, url: 'https://github.com/o/r/issues/2' }
    expect(dedupeFiles([a, b])).toHaveLength(2)
  })

  it('buildSendChannels routes URL entries through entries, never filePaths', () => {
    const url = { path: 'acme/widgets#9', kind: 'url' as const, url: 'https://github.com/acme/widgets/pull/9' }
    const file = { path: '/src/main.go' }
    const { filePaths, entries } = buildSendChannels([url, file])
    // A URL must never be treated as a filesystem path.
    expect(filePaths).toEqual(['/src/main.go'])
    expect(entries).toHaveLength(1)
    expect(entries[0].kind).toBe('url')
    expect(entries[0].url).toBe('https://github.com/acme/widgets/pull/9')
  })
})

describe('buildSendPayload', () => {
  it('preserves kind/url on a URL attachment end-to-end', () => {
    // Regression: the send path used to rebuild entries as
    // {path,isDir,startLine,endLine}, dropping kind/url. The backend then
    // treated the URL as a local path and rejected the send with 404.
    const url = { path: 'acme/widgets#9', kind: 'url' as const, url: 'https://github.com/acme/widgets/pull/9' }
    const { allFiles, filePaths } = buildSendPayload([], [url])

    const urlEntry = allFiles.find(f => f.url === 'https://github.com/acme/widgets/pull/9')
    expect(urlEntry).toBeDefined()
    expect(urlEntry?.kind).toBe('url')
    // A URL must never be sent as a filesystem path.
    expect(filePaths).not.toContain('acme/widgets#9')
    expect(filePaths).toHaveLength(0)
  })

  it('keeps a line-range attachment on the entries channel only', () => {
    const ranged = { path: '/src/main.go', startLine: 10, endLine: 20 }
    const { allFiles, filePaths } = buildSendPayload([], [ranged])

    expect(filePaths).not.toContain('/src/main.go')
    expect(allFiles.some(f => f.path === '/src/main.go' && f.startLine === 10)).toBe(true)
  })

  it('sends a plain project file through filePaths', () => {
    const plain = { path: '/src/app.go' }
    const { filePaths } = buildSendPayload([], [plain])
    expect(filePaths).toEqual(['/src/app.go'])
  })

  it('merges uploads and attachments, deduping by entry key', () => {
    const uploaded = [{ path: '/src/dup.go' }]
    const attached = [{ path: '/src/dup.go' }]
    const { allFiles, filePaths } = buildSendPayload(uploaded, attached)
    expect(filePaths).toEqual(['/src/dup.go'])
    expect(allFiles).toHaveLength(1)
  })
})

describe('quote entries', () => {
  const quote = { path: '', kind: 'quote' as const, id: 'q1', text: 'x := 1', note: 'why?', language: 'go', startLine: 3, endLine: 3 }

  it('normalizeFileEntry preserves the quote payload', () => {
    // This function runs on every render and dedupe pass, so dropping these
    // fields would silently blank the card and starve the AI prompt.
    // isDir is added by normalization (same as for URL entries) — the backend
    // rebuilds quote entries and drops it.
    expect(normalizeFileEntry(quote)).toEqual({ ...quote, isDir: false })
  })

  it('normalizeFileEntry keeps an empty quote text as a real value', () => {
    const got = normalizeFileEntry({ path: '', kind: 'quote', id: 'q2', text: '', note: '' })
    expect(got.text).toBe('')
    expect(got.note).toBe('')
  })

  it('buildSendChannels routes a quote to entries, never filePaths', () => {
    // A chat-message quote has path === '' and no line range, so without an
    // explicit branch it would be pushed as '' into filePaths and the backend
    // would reject the whole send resolving "" as a path.
    const { entries, filePaths } = buildSendChannels([quote])

    expect(filePaths).toEqual([])
    expect(filePaths).not.toContain('')
    expect(entries).toHaveLength(1)
    expect(entries[0].kind).toBe('quote')
    expect(entries[0].text).toBe('x := 1')
  })

  it('buildSendChannels keeps a file quote out of filePaths too', () => {
    const fileQuote = { path: 'src/a.go', kind: 'quote' as const, id: 'q3', text: 'body' }
    const { entries, filePaths } = buildSendChannels([fileQuote])

    expect(filePaths).toEqual([])
    expect(entries).toHaveLength(1)
  })

  it('buildSendPayload carries a quote alongside a plain file', () => {
    const { allFiles, filePaths } = buildSendPayload([], [{ path: '/src/app.go' }, quote])

    expect(filePaths).toEqual(['/src/app.go'])
    expect(allFiles.some(f => f.kind === 'quote' && f.text === 'x := 1')).toBe(true)
  })

  it('dedupeFiles keeps two quotes of the same range with different text', () => {
    // Two distinct annotations of the same lines are genuinely different
    // attachments; collapsing them would silently drop one.
    const a = { path: 'src/a.go', kind: 'quote' as const, id: 'qa', text: 'first', startLine: 1, endLine: 2 }
    const b = { path: 'src/a.go', kind: 'quote' as const, id: 'qb', text: 'second', startLine: 1, endLine: 2 }

    expect(dedupeFiles([a, b])).toHaveLength(2)
  })

  it('dedupeFiles collapses an exact duplicate quote', () => {
    const a = { path: 'src/a.go', kind: 'quote' as const, id: 'qa', text: 'same', startLine: 1, endLine: 2 }
    expect(dedupeFiles([a, { ...a }])).toHaveLength(1)
  })

  it('isQuoteEntry distinguishes a quote from a url and a file', () => {
    expect(isQuoteEntry({ path: '', kind: 'quote' })).toBe(true)
    expect(isQuoteEntry({ path: 'x', kind: 'url', url: 'https://e.com' })).toBe(false)
    expect(isQuoteEntry({ path: '/a.go' })).toBe(false)
  })
})

describe('buildRetryPayload', () => {
  it('replays the attachments of the message being retried', () => {
    // Regression: the retry path used to replay ONLY `content`, so an uploaded
    // image was silently dropped and the model received bare text.
    const retry = buildRetryPayload('看看这张图', [{ path: '.clawbench/uploads/1000008097.jpg', isDir: false }])

    expect(retry).not.toBeNull()
    expect(retry!.text).toBe('看看这张图')
    expect(retry!.allFiles.some(f => f.path === '.clawbench/uploads/1000008097.jpg')).toBe(true)
    expect(retry!.filePaths).toContain('.clawbench/uploads/1000008097.jpg')
  })

  it('retries an image-only message that has no text', () => {
    // The truthiness guard on content used to skip these entirely, so clicking
    // retry looked like a no-op on an image sent on its own.
    const retry = buildRetryPayload('', [{ path: '.clawbench/uploads/pic.png', isDir: false }])

    expect(retry).not.toBeNull()
    expect(retry!.text).toBe('')
    expect(retry!.filePaths).toEqual(['.clawbench/uploads/pic.png'])
  })

  it('handles legacy string entries from the backend', () => {
    const retry = buildRetryPayload('hi', ['.clawbench/uploads/legacy.jpg'])
    expect(retry!.filePaths).toEqual(['.clawbench/uploads/legacy.jpg'])
  })

  it('returns null when there is neither text nor attachments', () => {
    // Nothing to resend — the caller must not fire an empty request.
    expect(buildRetryPayload('', [])).toBeNull()
    expect(buildRetryPayload(null, null)).toBeNull()
    expect(buildRetryPayload(undefined, undefined)).toBeNull()
  })

  it('keeps a URL attachment off the filePaths channel', () => {
    // Same routing as a first send: a URL is not a filesystem path.
    const retry = buildRetryPayload('look', [
      { path: 'acme/widgets#9', kind: 'url', url: 'https://github.com/acme/widgets/pull/9' },
    ])
    expect(retry!.filePaths).toHaveLength(0)
    expect(retry!.allFiles.some(f => f.url === 'https://github.com/acme/widgets/pull/9')).toBe(true)
  })

  it('keeps a line-range entry on the entries channel only', () => {
    const retry = buildRetryPayload('see', [{ path: '/src/main.go', startLine: 10, endLine: 20 }])
    expect(retry!.filePaths).not.toContain('/src/main.go')
    expect(retry!.allFiles.some(f => f.path === '/src/main.go' && f.startLine === 10)).toBe(true)
  })
})
