import { describe, expect, it } from 'vitest'
import {
  archiveWatchDir,
  isInsideArchive,
  buildArchiveListUrl,
  isArchiveVirtualPath,
} from '../archivePreview'

describe('archivePreview utils', () => {
  it('encodes archive paths in list URLs', () => {
    expect(buildArchiveListUrl('a b/bundle.zip')).toBe('/api/file/archive/list?path=a%20b%2Fbundle.zip')
    expect(buildArchiveListUrl('/abs/x.rar')).toBe('/api/file/archive/list?path=%2Fabs%2Fx.rar')
  })

})

describe('archive virtual path helpers', () => {
  it('detects paths inside or at an archive', () => {
    expect(isArchiveVirtualPath('test/archives/sample.zip')).toBe(true)
    expect(isArchiveVirtualPath('test/archives/sample.zip/docs/readme.md')).toBe(true)
    expect(isArchiveVirtualPath('/abs/sample.tar.gz/a.txt')).toBe(true)
    expect(isArchiveVirtualPath('src/main.ts')).toBe(false)
    expect(isArchiveVirtualPath('')).toBe(false)
  })

  it('maps virtual archive paths to the archive parent directory for watching', () => {
    expect(archiveWatchDir('test/archives/sample.zip')).toBe('test/archives')
    expect(archiveWatchDir('test/archives/sample.zip/docs')).toBe('test/archives')
    expect(archiveWatchDir('/abs/sample.zip/docs/a.txt')).toBe('/abs')
    expect(archiveWatchDir('/sample.zip')).toBe('/')
    expect(archiveWatchDir('src')).toBe('src')
    expect(archiveWatchDir('')).toBe('')
  })

  it('keeps UNC share and Windows drive prefixes intact', () => {
    expect(archiveWatchDir('//server/share/a.zip/inner')).toBe('//server/share')
    expect(archiveWatchDir('//server/share/dir/a.zip/inner')).toBe('//server/share/dir')
    expect(archiveWatchDir('\\\\server\\share\\dir\\a.zip\\inner')).toBe('//server/share/dir')
    expect(archiveWatchDir('//server/a.zip')).toBe('//server/a.zip')
    expect(archiveWatchDir('C:\\data\\a.zip\\inner')).toBe('C:/data')
    expect(archiveWatchDir('C:/data/a.zip/inner')).toBe('C:/data')
    expect(archiveWatchDir('C:/a.zip')).toBe('C:/')
    expect(archiveWatchDir('C:/a.zip/inner')).toBe('C:/')
    expect(archiveWatchDir('/a/b.zip/c')).toBe('/a')
  })
})

describe('isArchiveFilePath', () => {
  it('is true only for the archive file itself', async () => {
    const { isArchiveFilePath } = await import('../archivePreview')
    expect(isArchiveFilePath('test/archives/sample.zip')).toBe(true)
    expect(isArchiveFilePath('/abs/x.tar.gz')).toBe(true)
    expect(isArchiveFilePath('test/archives/sample.zip/docs/readme.md')).toBe(false)
    expect(isArchiveFilePath('test/archives/sample.zip/')).toBe(false)
    expect(isArchiveFilePath('src/main.ts')).toBe(false)
    expect(isArchiveFilePath('')).toBe(false)
  })
})

describe('isInsideArchive', () => {
  it('is true only for entries inside an archive, not the archive itself', () => {
    expect(isInsideArchive('test/archives/sample.zip/docs/readme.md')).toBe(true)
    expect(isInsideArchive('sample.zip/readme.md')).toBe(true)
    expect(isInsideArchive('/abs/sample.7z/a.txt')).toBe(true)
    expect(isInsideArchive('test/archives/sample.zip')).toBe(false)
    expect(isInsideArchive('src/main.ts')).toBe(false)
    expect(isInsideArchive('')).toBe(false)
  })
})
