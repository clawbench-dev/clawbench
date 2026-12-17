import { describe, expect, it } from 'vitest'
import { splitPath, baseName, tailPath, dirName, toRelativePath, joinPath, isWindowsAbsolutePath, normalizeSlashes, isAbsolutePath, toProjectRelative, normalizeForCompare, sameFilePath } from '@/utils/path.ts'

describe('splitPath', () => {
  it('splits on forward slashes', () => {
    expect(splitPath('/home/user/project')).toEqual(['', 'home', 'user', 'project'])
  })

  it('splits on backslashes', () => {
    expect(splitPath('C:\\Users\\dev')).toEqual(['C:', 'Users', 'dev'])
  })

  it('splits on mixed separators', () => {
    expect(splitPath('C:/Users\\dev')).toEqual(['C:', 'Users', 'dev'])
  })
})

describe('baseName', () => {
  it('returns the last segment', () => {
    expect(baseName('/home/user/file.txt')).toBe('file.txt')
  })

  it('handles trailing slash', () => {
    // /home/user/ splits to ['', 'home', 'user', ''], pop removes '', rejoin → '/home/user'
    expect(dirName('/home/user/')).toBe('/home/user')
  })

  it('returns the path itself for a single segment', () => {
    expect(baseName('file.txt')).toBe('file.txt')
  })

  it('handles Windows paths', () => {
    expect(baseName('C:\\Users\\dev\\project')).toBe('project')
  })

  it('handles root path', () => {
    expect(baseName('/')).toBe('/')
  })
})

describe('dirName', () => {
  it('returns parent directory', () => {
    expect(dirName('/home/user/file.txt')).toBe('/home/user')
  })

  it('handles trailing slash', () => {
    // /home/user/ splits to ['', 'home', 'user', ''], pop removes '', rejoin → '/home/user'
    expect(dirName('/home/user/')).toBe('/home/user')
  })

  it('returns empty for single segment', () => {
    expect(dirName('file.txt')).toBe('')
  })

  it('handles Windows drive root', () => {
    expect(dirName('C:\\Users')).toBe('C:\\')
  })

  it('handles Windows paths with backslash', () => {
    expect(dirName('C:\\Users\\dev')).toBe('C:\\Users')
  })

  it('returns forward-slash drive root for forward-slash input', () => {
    // When the path has been normalized to forward slashes (as navToFileInManager
    // does), the drive root must come back with "/" so joinPath produces a
    // consistent separator style that DOM data-path matching relies on.
    expect(dirName('C:/Users/dev')).toBe('C:/Users')
    expect(dirName('C:/dev')).toBe('C:/')
  })

  it('returns the filesystem root for a depth-1 absolute path', () => {
    // "/tmp" pops down to a single EMPTY segment. Returning "" would be read by
    // callers as the PROJECT root, so browsing an external directory would
    // silently jump back inside the project. POSIX dirname("/tmp") === "/".
    expect(dirName('/tmp')).toBe('/')
    expect(dirName('/etc')).toBe('/')
  })

  it('keeps returning empty for a depth-1 relative path', () => {
    expect(dirName('src')).toBe('')
  })

  // ── UNC shares ──
  // A share root is its own top, like "/" and "C:\": the network neighbourhood
  // above it cannot be listed. Without this the rejoin below yields "/server",
  // a POSIX path that silently escapes the share.
  it('treats a UNC share root as its own top', () => {
    expect(dirName('//nas/media')).toBe('//nas/media')
    expect(dirName('\\\\nas\\media')).toBe('\\\\nas\\media')
  })

  it('walks up inside a UNC share without losing the share', () => {
    expect(dirName('//nas/media/photos')).toBe('//nas/media')
    expect(dirName('//nas/media/photos/2024')).toBe('//nas/media/photos')
  })

  it('returns the share root when walking up from its only child', () => {
    expect(dirName('//nas/media/photos')).toBe('//nas/media')
  })
})

describe('isWindowsAbsolutePath', () => {
  it('detects drive-letter absolute paths with forward slashes', () => {
    expect(isWindowsAbsolutePath('C:/Users/foo/a.go')).toBe(true)
  })

  it('detects drive-letter absolute paths with backslashes', () => {
    expect(isWindowsAbsolutePath('C:\\Users\\foo\\a.go')).toBe(true)
  })

  it('detects bare drive roots', () => {
    expect(isWindowsAbsolutePath('C:\\')).toBe(true)
    expect(isWindowsAbsolutePath('C:/')).toBe(true)
  })

  it('detects UNC paths', () => {
    expect(isWindowsAbsolutePath('\\\\server\\share\\a.go')).toBe(true)
  })

  // The backend returns filepath.ToSlash output, so the frontend sees
  // "//server/share" — that spelling must be recognized too, or every UNC
  // directory would be read as a project-relative path.
  it('detects UNC paths in the backend forward-slash form', () => {
    expect(isWindowsAbsolutePath('//server/share/a.go')).toBe(true)
    expect(isWindowsAbsolutePath('//server/share')).toBe(true)
  })

  it('rejects the device namespaces and a bare server', () => {
    // \\.\ and \\?\ address devices, not shares; the backend refuses them, so
    // treating them as absolute would offer a folder the picker cannot open.
    expect(isWindowsAbsolutePath('\\\\.\\C:')).toBe(false)
    expect(isWindowsAbsolutePath('\\\\?\\C:\\x')).toBe(false)
    // A bare server is the network neighbourhood, which cannot be listed.
    expect(isWindowsAbsolutePath('\\\\server')).toBe(false)
  })

  it('does not match relative paths or bare drive letters', () => {
    expect(isWindowsAbsolutePath('src/main.go')).toBe(false)
    expect(isWindowsAbsolutePath('C:')).toBe(false)
  })

  it('does not match Unix absolute paths', () => {
    expect(isWindowsAbsolutePath('/home/user/a.go')).toBe(false)
  })
})

describe('normalizeSlashes', () => {
  it('converts backslashes to forward slashes', () => {
    expect(normalizeSlashes('E:\\git\\vllm-input\\test-results')).toBe('E:/git/vllm-input/test-results')
  })

  it('leaves forward-slash paths unchanged', () => {
    expect(normalizeSlashes('/home/user/a.go')).toBe('/home/user/a.go')
  })

  it('handles mixed separators', () => {
    expect(normalizeSlashes('C:/Users\\dev')).toBe('C:/Users/dev')
  })
})

describe('isAbsolutePath', () => {
  it('matches Unix absolute paths', () => {
    expect(isAbsolutePath('/home/user/a.go')).toBe(true)
  })

  it('matches Windows drive absolute paths', () => {
    expect(isAbsolutePath('E:/git/a.go')).toBe(true)
    expect(isAbsolutePath('E:\\git\\a.go')).toBe(true)
  })

  it('matches UNC paths', () => {
    expect(isAbsolutePath('\\\\server\\share\\a.go')).toBe(true)
  })

  it('matches UNC paths in the backend forward-slash form', () => {
    expect(isAbsolutePath('//server/share/a.go')).toBe(true)
  })

  it('does not match relative paths', () => {
    expect(isAbsolutePath('src/main.go')).toBe(false)
    expect(isAbsolutePath('a.go')).toBe(false)
  })
})

describe('toProjectRelative', () => {
  it('relativizes an absolute path under the root', () => {
    expect(toProjectRelative('E:/git/vllm-input/internal/app', 'E:/git/vllm-input')).toBe('internal/app')
  })

  it('handles backslash root and path', () => {
    expect(toProjectRelative('E:\\git\\vllm-input\\internal\\app', 'E:\\git\\vllm-input')).toBe('internal/app')
  })

  it('is case-insensitive for drive letters', () => {
    expect(toProjectRelative('e:/git/vllm-input/internal/app', 'E:/git/vllm-input')).toBe('internal/app')
  })

  it('returns the path unchanged when not under the root', () => {
    expect(toProjectRelative('D:/other/dir', 'E:/git/vllm-input')).toBe('D:/other/dir')
  })

  it('returns the path unchanged when root is empty', () => {
    expect(toProjectRelative('E:/git/a.go', '')).toBe('E:/git/a.go')
  })

  it('relativizes Unix absolute paths under the root', () => {
    expect(toProjectRelative('/home/user/project/src/main.go', '/home/user/project')).toBe('src/main.go')
  })

  it('returns empty string when path equals root with or without trailing slash', () => {
    expect(toProjectRelative('/home/user/project', '/home/user/project')).toBe('')
    expect(toProjectRelative('/home/user/project/', '/home/user/project')).toBe('')
    expect(toProjectRelative('/home/user/project', '/home/user/project/')).toBe('')
    expect(toProjectRelative('E:/git/vllm-input/', 'E:/git/vllm-input')).toBe('')
    expect(toProjectRelative('e:/git/vllm-input', 'E:/git/vllm-input/')).toBe('')
  })
})

describe('toRelativePath', () => {
  it('returns relative path from base', () => {
    expect(toRelativePath('/home/user/project/file.txt', '/home/user/project')).toBe('file.txt')
  })

  it('returns slash when path equals base', () => {
    expect(toRelativePath('/home/user/project', '/home/user/project')).toBe('/')
  })

  it('returns original if not starting with base', () => {
    expect(toRelativePath('/other/path', '/home/user')).toBe('/other/path')
  })

  it('returns original if base is empty', () => {
    expect(toRelativePath('/home/user', '')).toBe('/home/user')
  })

  it('handles Windows-style paths', () => {
    expect(toRelativePath('C:\\Users\\dev\\file.txt', 'C:\\Users\\dev')).toBe('file.txt')
  })

  it('strips leading slash from relative part', () => {
    expect(toRelativePath('/home/user/project/sub/file.txt', '/home/user/project')).toBe('sub/file.txt')
  })

  it('handles base with trailing slash', () => {
    expect(toRelativePath('/home/user/project/src/file.ts', '/home/user/project/')).toBe('src/file.ts')
  })

  it('returns "/" when path equals base with a trailing slash', () => {
    expect(toRelativePath('/home/user/', '/home/user')).toBe('/')
  })

  it('returns the input unchanged for empty path or empty base', () => {
    expect(toRelativePath('', '/home')).toBe('')
    expect(toRelativePath('', '')).toBe('')
  })

  it('does not treat a prefix of the base as inside the base', () => {
    expect(toRelativePath('/home', '/home/user')).toBe('/home')
  })
})

describe('joinPath', () => {
  it('joins dir and name', () => {
    expect(joinPath('docs', 'file.txt')).toBe('docs/file.txt')
  })

  it('returns name only when dir is empty', () => {
    expect(joinPath('', 'file.txt')).toBe('file.txt')
  })

  it('handles subdirectory paths', () => {
    expect(joinPath('.clawbench/tmp', 'data.json')).toBe('.clawbench/tmp/data.json')
  })

  it('strips trailing slash from dir', () => {
    expect(joinPath('src/', 'file.ts')).toBe('src/file.ts')
  })

  // ── Absolute dirs keep their root ──
  // The file manager browses project-external directories, where currentDir is
  // an absolute path. Stripping the leading "/" there produced a bogus
  // project-relative path that resolved against the project root instead.
  it('keeps the root of a POSIX absolute dir', () => {
    expect(joinPath('/tmp', 'file.txt')).toBe('/tmp/file.txt')
    expect(joinPath('/home/user/project', 'a.ts')).toBe('/home/user/project/a.ts')
  })

  it('keeps the filesystem root when dir is "/"', () => {
    expect(joinPath('/', 'file.txt')).toBe('/file.txt')
  })

  it('collapses redundant and trailing slashes in an absolute dir', () => {
    expect(joinPath('/src/', 'file.ts')).toBe('/src/file.ts')
    expect(joinPath('///deep', 'file.ts')).toBe('/deep/file.ts')
    expect(joinPath('/a//b', 'file.ts')).toBe('/a/b/file.ts')
  })

  it('keeps a Windows drive root', () => {
    expect(joinPath('C:/', 'file.ts')).toBe('C:/file.ts')
    expect(joinPath('C:/Users/dev', 'file.ts')).toBe('C:/Users/dev/file.ts')
  })

  it('normalizes backslashes in an absolute dir', () => {
    expect(joinPath('C:\\Users\\dev', 'file.ts')).toBe('C:/Users/dev/file.ts')
  })

  // ── UNC shares ──
  // A UNC path's leading "//" is its root marker, not a duplicated slash. The
  // generic absolute branch collapses it, which would turn a share into a
  // POSIX path ("//nas/media" → "/nas/media") and lose the share entirely.
  it('keeps the UNC share prefix when joining', () => {
    expect(joinPath('//nas/media', 'file.ts')).toBe('//nas/media/file.ts')
    expect(joinPath('//nas/media/photos', 'file.ts')).toBe('//nas/media/photos/file.ts')
  })

  it('keeps the UNC share prefix for backslash input', () => {
    expect(joinPath('\\\\nas\\media', 'file.ts')).toBe('//nas/media/file.ts')
  })

  it('does not double the separator when joining at a UNC share root', () => {
    expect(joinPath('//nas/media/', 'file.ts')).toBe('//nas/media/file.ts')
  })
})

describe('normalizeForCompare', () => {
  it('strips leading ./ segment', () => {
    expect(normalizeForCompare('./web/src/x.ts')).toBe('web/src/x.ts')
  })

  it('collapses duplicate slashes and strips trailing slash', () => {
    expect(normalizeForCompare('web//src/x.ts/')).toBe('web/src/x.ts')
  })

  it('normalizes backslashes', () => {
    expect(normalizeForCompare('.\\web\\src\\x.ts')).toBe('web/src/x.ts')
  })
})

describe('sameFilePath', () => {
  const root = '/home/user/project'

  it('matches identical relative paths', () => {
    expect(sameFilePath('web/src/x.ts', 'web/src/x.ts', root)).toBe(true)
  })

  it('matches when tool path has a ./ prefix', () => {
    expect(sameFilePath('./web/src/x.ts', 'web/src/x.ts', root)).toBe(true)
  })

  it('matches an absolute project path against a relative current file', () => {
    expect(sameFilePath('/home/user/project/web/src/x.ts', 'web/src/x.ts', root)).toBe(true)
  })

  it('matches a relative tool path against an absolute current file (external file)', () => {
    expect(sameFilePath('web/src/x.ts', '/home/user/project/web/src/x.ts', root)).toBe(true)
  })

  it('matches backslash-separated tool path on Windows-style root', () => {
    const winRoot = 'E:/git/app'
    expect(sameFilePath('E:\\git\\app\\web\\src\\x.ts', 'web/src/x.ts', winRoot)).toBe(true)
  })

  it('matches via boundary suffix when tool path is relative to a subdirectory', () => {
    expect(sameFilePath('src/x.ts', 'web/src/x.ts', root)).toBe(true)
  })

  it('does NOT match a bare basename against a deeper same-named file', () => {
    // A bare basename (no directory) only matches by full equality — it must
    // not collide with a deeper same-named file via suffix matching.
    expect(sameFilePath('x.ts', 'web/src/x.ts', root)).toBe(false)
    expect(sameFilePath('a.ts', 'web/a.ts', root)).toBe(false)
  })

  it('does not match an unrelated suffix fragment', () => {
    expect(sameFilePath('src/other.ts', 'web/src/x.ts', root)).toBe(false)
    expect(sameFilePath('ther.ts', 'web/src/x.ts', root)).toBe(false)
  })

  it('does not match different files', () => {
    expect(sameFilePath('web/src/y.ts', 'web/src/x.ts', root)).toBe(false)
  })

  it('returns false when either path is empty', () => {
    expect(sameFilePath('', 'web/src/x.ts', root)).toBe(false)
    expect(sameFilePath('web/src/x.ts', '', root)).toBe(false)
  })

  it('matches external absolute paths outside the project root', () => {
    // Both outside the root: remain absolute and compare equal.
    expect(sameFilePath('/etc/hosts', '/etc/hosts', root)).toBe(true)
    expect(sameFilePath('/etc/hosts', '/var/hosts', root)).toBe(false)
  })
})

describe('tailPath', () => {
  it('keeps the last two segments so same-named files differ', () => {
    expect(tailPath('/p/internal/agentcore/run.go')).toBe('agentcore/run.go')
    expect(tailPath('/p/internal/model/run.go')).toBe('model/run.go')
  })

  it('returns short paths unchanged', () => {
    expect(tailPath('config.yaml')).toBe('config.yaml')
    expect(tailPath('/src/main.go')).toBe('src/main.go')
  })

  it('handles backslashes, repeated and trailing separators', () => {
    expect(tailPath('C:\\repo\\web\\src\\a.ts')).toBe('src/a.ts')
    expect(tailPath('/a//b/')).toBe('a/b')
    expect(tailPath('')).toBe('')
  })
})
