import { describe, expect, it } from 'vitest'
import {
  archiveEntryPreviewKind,
  buildArchiveEntryUrl,
  buildArchiveListUrl,
} from '../archivePreview'

describe('archivePreview utils', () => {
  it('encodes archive paths in list URLs', () => {
    expect(buildArchiveListUrl('a b/bundle.zip')).toBe('/api/file/archive/list?path=a%20b%2Fbundle.zip')
    expect(buildArchiveListUrl('/abs/x.rar')).toBe('/api/file/archive/list?path=%2Fabs%2Fx.rar')
  })

  it('builds entry URLs with optional raw/download flags', () => {
    expect(buildArchiveEntryUrl('a.zip', 3)).toBe('/api/file/archive/entry?path=a.zip&index=3')
    expect(buildArchiveEntryUrl('a b.zip', 0, { raw: true })).toBe(
      '/api/file/archive/entry?path=a+b.zip&index=0&raw=1',
    )
    expect(buildArchiveEntryUrl('a.zip', 7, { raw: true, download: true })).toBe(
      '/api/file/archive/entry?path=a.zip&index=7&raw=1&download=1',
    )
  })

  it('classifies entry preview kinds', () => {
    expect(archiveEntryPreviewKind('photo.png')).toBe('image')
    expect(archiveEntryPreviewKind('photo.JPG')).toBe('image')
    expect(archiveEntryPreviewKind('icon.svg')).toBe('text')
    expect(archiveEntryPreviewKind('song.mp3')).toBe('audio')
    expect(archiveEntryPreviewKind('clip.mp4')).toBe('video')
    expect(archiveEntryPreviewKind('readme.md')).toBe('text')
    expect(archiveEntryPreviewKind('data.bin')).toBe('text')
    expect(archiveEntryPreviewKind('')).toBe('text')
  })
})
