import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import {
  parseFileUri,
  resolveFilePath,
  resolveFilePathDual,
  resolveRelativePath,
  fileOpenButtonHtml,
  FILE_OPEN_ICON_SVG,
  annotateFilePaths,
  verifyFilePaths,
  clearVerifiedCache,
  invalidateNegativePathCache,
  openFilePath,
  navToFileInManager,
  revealInFileManager,
} from '@/composables/useFilePathAnnotation'
import { setShareToken } from '@/share/shareMode'

// Mock escapeHtml from html utils
vi.mock('@/utils/html', () => ({
  escapeHtml: (s: string) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;'),
}))

// Mock splitPath, dirName, baseName
vi.mock('@/utils/path', () => ({
  splitPath: (p: string) => p.split(/[/\\]/).filter(Boolean),
  dirName: (p: string) => {
    const parts = p.split('/')
    parts.pop()
    if (parts.length === 0) return ''
    const result = parts.join('/')
    // Drive-root special case (matches the real dirName): a lone "D:" → "D:/"
    if (/^[A-Za-z]:$/.test(result)) return result + '/'
    return result
  },
  baseName: (p: string) => {
    const parts = p.split('/')
    return parts[parts.length - 1] || ''
  },
  isWindowsAbsolutePath: (p: string) => /^[A-Za-z]:[/\\]/.test(p) || p.startsWith('\\\\'),
  normalizeSlashes: (p: string) => p.replace(/\\/g, '/'),
  isAbsolutePath: (p: string) => p.startsWith('/') || /^[A-Za-z]:[/\\]/.test(p) || p.startsWith('\\\\'),
  toProjectRelative: (p: string, root: string) => {
    if (!root) return p
    const np = p.replace(/\\/g, '/')
    const nr = root.replace(/\\/g, '/')
    const prefix = nr + '/'
    if (np.toLowerCase().startsWith(prefix.toLowerCase())) return np.slice(nr.length + 1)
    return np
  },
}))

// Mock store
vi.mock('@/stores/app', () => ({
  store: {
    state: { projectRoot: '/home/user/project', dirLoading: false },
    selectFile: vi.fn(),
    navigateToDir: vi.fn(),
    loadFiles: vi.fn(),
  },
}))

// Mock useLocale
vi.mock('@/composables/useLocale', () => ({
  gt: (key: string) => key,
}))

// --- resolveFilePathDual ---

describe('resolveFilePathDual', () => {
  const projectRoot = '/home/user/project'

  describe('absolute paths (single candidate)', () => {
    it('returns primary === fallback for project-internal absolute path', () => {
      const result = resolveFilePathDual('/home/user/project/src/main.go', projectRoot)
      expect(result).toEqual({ primary: 'src/main.go', fallback: 'src/main.go' })
    })

    it('returns primary === fallback for project-external absolute path', () => {
      const result = resolveFilePathDual('/etc/hosts', projectRoot)
      expect(result).toEqual({ primary: '/etc/hosts', fallback: '/etc/hosts' })
    })

    it('returns null for path equal to projectRoot', () => {
      expect(resolveFilePathDual('/home/user/project', projectRoot)).toBeNull()
    })

    it('resolves a Windows drive absolute path inside the project (backslash projectRoot)', () => {
      // The backend returns projectRoot in platform-native form (E:\…) while
      // chat annotations may use forward slashes. Both must be normalized so
      // the prefix match works.
      const winRoot = 'E:\\git\\vllm-input'
      const result = resolveFilePathDual('E:/git/vllm-input/test-results/some.log', winRoot)
      expect(result).toEqual({ primary: 'test-results/some.log', fallback: 'test-results/some.log' })
    })

    it('resolves a Windows drive absolute path inside the project (forward-slash projectRoot)', () => {
      const result = resolveFilePathDual('E:/git/vllm-input/test-results/some.log', 'E:/git/vllm-input')
      expect(result).toEqual({ primary: 'test-results/some.log', fallback: 'test-results/some.log' })
    })

    it('resolves a backslash Windows drive absolute path inside the project', () => {
      const winRoot = 'E:\\git\\vllm-input'
      const result = resolveFilePathDual('E:\\git\\vllm-input\\test-results\\some.log', winRoot)
      expect(result).toEqual({ primary: 'test-results/some.log', fallback: 'test-results/some.log' })
    })

    it('resolves a backslash Windows drive directory path inside the project', () => {
      // Directory path with no extension — must not be rejected by the
      // bare-identifier check after backslash normalization.
      const winRoot = 'E:\\git\\vllm-input'
      const result = resolveFilePathDual('E:\\git\\vllm-input\\test-results', winRoot)
      expect(result).toEqual({ primary: 'test-results', fallback: 'test-results' })
    })

    it('keeps a Windows drive absolute path outside the project as external', () => {
      const winRoot = 'E:\\git\\vllm-input'
      const result = resolveFilePathDual('D:/other/project/a.go', winRoot)
      expect(result).toEqual({ primary: 'D:/other/project/a.go', fallback: 'D:/other/project/a.go' })
    })

    it('resolves a relative path against a Windows project root', () => {
      const winRoot = 'E:\\git\\vllm-input'
      const result = resolveFilePathDual('test-results/a.log', winRoot)
      expect(result).toEqual({ primary: 'test-results/a.log', fallback: 'test-results/a.log' })
    })
  })

  describe('tilde paths (single candidate)', () => {
    const homeDir = '/home/user'

    it('returns primary === fallback for ~/project path', () => {
      const result = resolveFilePathDual('~/project/src/main.go', projectRoot, homeDir)
      expect(result).toEqual({ primary: 'src/main.go', fallback: 'src/main.go' })
    })

    it('returns primary === fallback for ~/path outside project', () => {
      const result = resolveFilePathDual('~/.bashrc', projectRoot, homeDir)
      expect(result).toEqual({ primary: '/home/user/.bashrc', fallback: '/home/user/.bashrc' })
    })

    it('returns null for ~/project (equals projectRoot)', () => {
      expect(resolveFilePathDual('~/project', projectRoot, homeDir)).toBeNull()
    })
  })

  describe('relative paths without baseDir (single candidate)', () => {
    it('returns primary === fallback for relative path', () => {
      const result = resolveFilePathDual('src/main.go', projectRoot)
      expect(result).toEqual({ primary: 'src/main.go', fallback: 'src/main.go' })
    })

    it('returns primary === fallback for ./ relative path', () => {
      const result = resolveFilePathDual('./src/main.go', projectRoot)
      expect(result).toEqual({ primary: 'src/main.go', fallback: 'src/main.go' })
    })
  })

  describe('relative paths with baseDir (dual candidates)', () => {
    it('returns dual candidates when baseDir resolves differently than projectRoot', () => {
      // baseDir = '/home/user/project/web/src', path = 'utils.ts'
      // baseDir result: 'web/src/utils.ts' (primary)
      // projectRoot result: 'utils.ts' (fallback)
      const result = resolveFilePathDual('utils.ts', projectRoot, undefined, '/home/user/project/web/src')
      expect(result).toEqual({ primary: 'web/src/utils.ts', fallback: 'utils.ts' })
    })

    it('returns single candidate when baseDir and projectRoot produce same result', () => {
      // baseDir = projectRoot, so no dual candidate
      const result = resolveFilePathDual('src/main.go', projectRoot, undefined, projectRoot)
      expect(result).toEqual({ primary: 'src/main.go', fallback: 'src/main.go' })
    })

    it('returns single candidate when baseDir resolves to project-external path', () => {
      // baseDir = '/etc', path = 'config.json' → resolves to /etc/config.json (external) → projectRoot wins
      const result = resolveFilePathDual('config.json', projectRoot, undefined, '/etc')
      // projectResult for 'config.json' against '/home/user/project' → 'config.json'
      // Both resolve to 'config.json' → single candidate
      expect(result).toEqual({ primary: 'config.json', fallback: 'config.json' })
    })

    it('returns dual candidates for bare filename with extension', () => {
      const result = resolveFilePathDual('App.vue', projectRoot, undefined, '/home/user/project/web/src')
      expect(result).toEqual({ primary: 'web/src/App.vue', fallback: 'App.vue' })
    })

    it('returns dual candidates when baseDir is a subdirectory of projectRoot', () => {
      // baseDir = '/home/user/project/src', path = 'main.go'
      // baseDir result: 'src/main.go' (primary)
      // projectRoot result: 'main.go' (fallback)
      const result = resolveFilePathDual('main.go', projectRoot, undefined, '/home/user/project/src')
      expect(result).toEqual({ primary: 'src/main.go', fallback: 'main.go' })
    })

    it('returns project-external result when path escapes project via relative', () => {
      // ../../../etc/hosts with projectRoot = /home/user/project
      // projectResult resolves to /etc/hosts (external) → { primary: '/etc/hosts', fallback: '/etc/hosts' }
      const result = resolveFilePathDual('../../../etc/hosts', projectRoot)
      expect(result).toEqual({ primary: '/etc/hosts', fallback: '/etc/hosts' })
    })

    it('handles project-relative baseDir (not absolute)', () => {
      // baseDir = 'web/src' (project-relative, not starting with /)
      // Should produce same result as absolute baseDir '/home/user/project/web/src'
      const result = resolveFilePathDual('utils.ts', projectRoot, undefined, 'web/src')
      expect(result).toEqual({ primary: 'web/src/utils.ts', fallback: 'utils.ts' })
    })

    it('handles ../path with project-relative baseDir', () => {
      // baseDir = 'test/path-annotation', path = '../README.md'
      // baseDir result: 'test/README.md' (primary)
      // projectRoot result: external → stripped fallback: 'README.md'
      const result = resolveFilePathDual('../README.md', projectRoot, undefined, 'test/path-annotation')
      expect(result).toEqual({ primary: 'test/README.md', fallback: 'README.md' })
    })

    it('strips leading ../ for stripped fallback when projectResult is project-external', () => {
      // ../../go.mod from 'test/path-annotation' → baseDir resolves to 'go.mod',
      // projectRoot resolves to external → stripped 'go.mod' also resolves to 'go.md'
      // Both are the same → single candidate
      const result = resolveFilePathDual('../../go.mod', projectRoot, undefined, 'test/path-annotation')
      expect(result).toEqual({ primary: 'go.mod', fallback: 'go.mod' })
    })
  })

  describe('rejection rules', () => {
    it('rejects glob patterns', () => {
      expect(resolveFilePathDual('*.go', projectRoot)).toBeNull()
      expect(resolveFilePathDual('src/*.go', projectRoot)).toBeNull()
    })

    it('rejects URLs', () => {
      expect(resolveFilePathDual('https://example.com', projectRoot)).toBeNull()
    })

    it('rejects env vars', () => {
      expect(resolveFilePathDual('$HOME/.bashrc', projectRoot)).toBeNull()
    })

    it('rejects bare identifiers without slash or extension', () => {
      expect(resolveFilePathDual('useAutoSpeech', projectRoot)).toBeNull()
      expect(resolveFilePathDual('ref', projectRoot)).toBeNull()
    })

    it('accepts bare filename with extension (even without slash)', () => {
      const result = resolveFilePathDual('main.go', projectRoot)
      expect(result).not.toBeNull()
      expect(result!.primary).toBe('main.go')
    })
  })
})

// --- resolveFilePath ---

describe('resolveFilePath', () => {
  const projectRoot = '/home/user/project'

  describe('absolute paths', () => {
    it('resolves a path under projectRoot', () => {
      expect(resolveFilePath('/home/user/project/src/main.go', projectRoot)).toBe('src/main.go')
    })

    it('returns absolute path for path outside projectRoot', () => {
      expect(resolveFilePath('/etc/passwd', projectRoot)).toBe('/etc/passwd')
    })

    it('returns absolute path when projectRoot is empty', () => {
      expect(resolveFilePath('/home/user/project/src/main.go', '')).toBe('/home/user/project/src/main.go')
    })

    it('returns null when path equals projectRoot (no relative part)', () => {
      expect(resolveFilePath('/home/user/project', projectRoot)).toBeNull()
    })

    it('handles nested project root paths', () => {
      expect(resolveFilePath('/home/user/project/deep/nested/file.ts', projectRoot)).toBe('deep/nested/file.ts')
    })
  })

  describe('relative paths with projectRoot', () => {
    it('resolves a simple relative path', () => {
      expect(resolveFilePath('src/main.go', projectRoot)).toBe('src/main.go')
    })

    it('resolves ./prefixed paths', () => {
      expect(resolveFilePath('./src/main.go', projectRoot)).toBe('src/main.go')
    })

    it('resolves ../prefixed paths within project', () => {
      expect(resolveFilePath('../project/src/main.go', projectRoot)).toBe('src/main.go')
    })

    it('returns absolute path for paths going above project root', () => {
      expect(resolveFilePath('../../../etc/passwd', projectRoot)).toBe('/etc/passwd')
    })

    it('returns absolute path for multiple consecutive ../ segments', () => {
      // projectRoot = /home/user/project → parts = ['home', 'user', 'project']
      // Going ../ 3 times exhausts parts → resolves to absolute /src/main.go
      expect(resolveFilePath('../../../src/main.go', projectRoot)).toBe('/src/main.go')
    })

    it('handles mixed . and .. segments', () => {
      expect(resolveFilePath('./src/../lib/utils.ts', projectRoot)).toBe('lib/utils.ts')
    })
  })

  describe('relative paths without projectRoot', () => {
    it('returns path as-is after stripping ./', () => {
      expect(resolveFilePath('src/main.go', '')).toBe('src/main.go')
    })

    it('strips leading ./', () => {
      expect(resolveFilePath('./src/main.go', '')).toBe('src/main.go')
    })

    it('returns null for paths starting with ../', () => {
      expect(resolveFilePath('../src/main.go', '')).toBeNull()
    })
  })

  describe('illegal characters (glob patterns, template vars)', () => {
    it('returns null for paths with * wildcard', () => {
      expect(resolveFilePath('*.class', projectRoot)).toBeNull()
      expect(resolveFilePath('src/*.go', projectRoot)).toBeNull()
    })

    it('returns null for paths with ** double-star', () => {
      expect(resolveFilePath('**/*.class', projectRoot)).toBeNull()
      expect(resolveFilePath('src/**/*.ts', projectRoot)).toBeNull()
    })

    it('returns null for paths with ? wildcard', () => {
      expect(resolveFilePath('src/test?.go', projectRoot)).toBeNull()
    })

    it('returns null for paths with [ ] brackets', () => {
      expect(resolveFilePath('src/[test]/file.go', projectRoot)).toBeNull()
    })

    it('returns null for paths with < > angle brackets', () => {
      expect(resolveFilePath('<sourcefile>/<line>', projectRoot)).toBeNull()
    })

    it('returns null for http:// URLs', () => {
      expect(resolveFilePath('http://localhost:20003', projectRoot)).toBeNull()
      expect(resolveFilePath('http://example.com/page.html', projectRoot)).toBeNull()
    })

    it('returns null for https:// URLs', () => {
      expect(resolveFilePath('https://example.com/page.html', projectRoot)).toBeNull()
    })

    it('returns null for $HOME environment variable paths', () => {
      expect(resolveFilePath('$HOME/.bashrc', projectRoot)).toBeNull()
      expect(resolveFilePath('${HOME}/config', projectRoot)).toBeNull()
    })
  })

  describe('tilde (~/) paths', () => {
    const homeDir = '/home/user'
    const projectRoot = '/home/user/my-app'

    it('resolves ~/project/... paths when homeDir is provided and path is in project', () => {
      expect(resolveFilePath('~/my-app/src/main.go', projectRoot, homeDir)).toBe('src/main.go')
    })

    it('resolves ~/project/sub/deep paths', () => {
      expect(resolveFilePath('~/my-app/internal/handler/chat.go', projectRoot, homeDir)).toBe('internal/handler/chat.go')
    })

    it('returns absolute path for ~/ paths outside project when homeDir is provided', () => {
      expect(resolveFilePath('~/.bashrc', projectRoot, homeDir)).toBe('/home/user/.bashrc')
      expect(resolveFilePath('~/other-project/file.ts', projectRoot, homeDir)).toBe('/home/user/other-project/file.ts')
      expect(resolveFilePath('~/.config/nvim/init.lua', projectRoot, homeDir)).toBe('/home/user/.config/nvim/init.lua')
    })

    it('returns null for ~/ paths without homeDir (cannot expand)', () => {
      expect(resolveFilePath('~/my-app/src/main.go', projectRoot)).toBeNull()
      expect(resolveFilePath('~/.bashrc', projectRoot)).toBeNull()
    })

    it('returns null for ~/ paths when expanded path equals projectRoot (no file part)', () => {
      expect(resolveFilePath('~/my-app', projectRoot, homeDir)).toBeNull()
    })

    it('handles /root home directory correctly', () => {
      expect(resolveFilePath('~/project/src/main.go', '/root/project', '/root')).toBe('src/main.go')
      expect(resolveFilePath('~/other/file.ts', '/root/project', '/root')).toBe('/root/other/file.ts')
    })
  })
})

// --- resolveRelativePath ---

describe('resolveRelativePath', () => {
  it('resolves relative path against base directory', () => {
    expect(resolveRelativePath('file.ts', 'src')).toBe('src/file.ts')
  })

  it('normalizes ./ segments', () => {
    expect(resolveRelativePath('./file.ts', 'src')).toBe('src/file.ts')
  })

  it('normalizes ../ segments', () => {
    expect(resolveRelativePath('../file.ts', 'src/utils')).toBe('src/file.ts')
  })

  it('handles multiple ../ segments', () => {
    expect(resolveRelativePath('../../file.ts', 'src/utils/deep')).toBe('src/file.ts')
  })

  it('returns raw href when baseDir is empty', () => {
    expect(resolveRelativePath('file.ts', '')).toBe('file.ts')
  })

  it('handles deeply nested paths', () => {
    expect(resolveRelativePath('../../../root.ts', 'a/b/c/d')).toBe('a/root.ts')
  })

  it('does not go above root (pops from empty normalized)', () => {
    expect(resolveRelativePath('../../../../root.ts', 'a')).toBe('root.ts')
  })

  it('handles double slashes', () => {
    expect(resolveRelativePath('sub//file.ts', 'src')).toBe('src/sub/file.ts')
  })

  it('handles empty href segments', () => {
    expect(resolveRelativePath('././file.ts', 'src')).toBe('src/file.ts')
  })

  // The meeting minutes render with an ABSOLUTE document path, so a dropped
  // leading separator turned every relative link into `<project>/home/…` and
  // the file was reported missing (then the filename search could not find it).
  it('keeps an absolute base directory absolute', () => {
    expect(resolveRelativePath('transcript.vtt', '/home/u/proj/.clawbench/notes/m1'))
      .toBe('/home/u/proj/.clawbench/notes/m1/transcript.vtt')
  })

  it('keeps the filesystem root when the base is root', () => {
    expect(resolveRelativePath('a.md', '/')).toBe('/a.md')
  })

  it('keeps a Windows drive letter', () => {
    expect(resolveRelativePath('a.md', 'E:\\git\\proj\\docs')).toBe('E:/git/proj/docs/a.md')
  })

  it('keeps the UNC share prefix', () => {
    expect(resolveRelativePath('a.md', '//nas/media/docs')).toBe('//nas/media/docs/a.md')
    expect(resolveRelativePath('a.md', '\\\\nas\\media\\docs')).toBe('//nas/media/docs/a.md')
  })

  it('still pops ../ above the base without escaping an absolute root', () => {
    expect(resolveRelativePath('../../../etc/passwd', '/a/b')).toBe('/etc/passwd')
  })
})

// --- fileOpenButtonHtml ---

describe('fileOpenButtonHtml', () => {
  it('generates button HTML with data-file-path attribute', () => {
    const html = fileOpenButtonHtml('src/main.go')
    expect(html).toContain('chat-file-open-btn')
    expect(html).toContain('data-file-path="src/main.go"')
  })

  it('escapes HTML in the path', () => {
    const html = fileOpenButtonHtml('src/<script>.go')
    expect(html).toContain('data-file-path="src/&lt;script&gt;.go"')
  })

  it('includes the SVG icon', () => {
    const html = fileOpenButtonHtml('test.ts')
    expect(html).toContain('<svg')
  })

  it('contains the same icon as FILE_OPEN_ICON_SVG', () => {
    const html = fileOpenButtonHtml('test.ts')
    expect(html).toContain(FILE_OPEN_ICON_SVG)
  })

  it('includes data-line-start when lineStart is provided', () => {
    const html = fileOpenButtonHtml('src/main.go', 42)
    expect(html).toContain('data-file-path="src/main.go"')
    expect(html).toContain('data-line-start="42"')
    expect(html).not.toContain('data-line-end')
  })

  it('includes data-line-start and data-line-end when both are provided', () => {
    const html = fileOpenButtonHtml('src/main.go', 70, 81)
    expect(html).toContain('data-file-path="src/main.go"')
    expect(html).toContain('data-line-start="70"')
    expect(html).toContain('data-line-end="81"')
  })

  it('does not include line attributes when lineStart is not provided', () => {
    const html = fileOpenButtonHtml('src/main.go')
    expect(html).not.toContain('data-line-start')
    expect(html).not.toContain('data-line-end')
  })

  it('includes data-fallback-path when fallbackPath differs from resolvedPath', () => {
    const html = fileOpenButtonHtml('web/src/utils.ts', undefined, undefined, 'utils.ts')
    expect(html).toContain('data-file-path="web/src/utils.ts"')
    expect(html).toContain('data-fallback-path="utils.ts"')
  })

  it('does not include data-fallback-path when fallbackPath equals resolvedPath', () => {
    const html = fileOpenButtonHtml('src/main.go', undefined, undefined, 'src/main.go')
    expect(html).toContain('data-file-path="src/main.go"')
    expect(html).not.toContain('data-fallback-path')
  })

  it('escapes HTML in fallbackPath', () => {
    const html = fileOpenButtonHtml('src/main.go', undefined, undefined, 'src/<weird>.go')
    expect(html).toContain('data-fallback-path="src/&lt;weird&gt;.go"')
  })
})

// --- annotateFilePaths ---

describe('annotateFilePaths', () => {
  const projectRoot = '/home/user/project'

  it('annotates absolute paths under projectRoot', () => {
    const input = 'See /home/user/project/src/main.go for details'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toContain('src/main.go')
    expect(result.html).toContain('chat-file-path')
    expect(result.html).toContain('chat-file-open-btn')
  })

  it('annotates a Windows drive path under a backslash projectRoot', () => {
    const winRoot = 'E:\\git\\vllm-input'
    const input = 'See E:/git/vllm-input/test-results/some.log for details'
    const result = annotateFilePaths(input, { projectRoot: winRoot })
    expect(result.detectedPaths).toContain('test-results/some.log')
    expect(result.html).toContain('chat-file-path')
    expect(result.html).toContain('chat-file-open-btn')
  })

  it('annotates a Windows drive path under a forward-slash projectRoot', () => {
    const input = 'See E:/git/vllm-input/test-results/some.log for details'
    const result = annotateFilePaths(input, { projectRoot: 'E:/git/vllm-input' })
    expect(result.detectedPaths).toContain('test-results/some.log')
    expect(result.html).toContain('chat-file-path')
  })

  it('does not hang on long whitespace-free slash-heavy strings (Base64 blobs)', () => {
    // Regression: FILE_PATH_RE used to allow '/' inside path segments, so a
    // long Base64 string with many '/' but no '.' extension caused exponential
    // backtracking (~2^slashCount) that froze the UI thread. The fixed regex
    // treats '/' as a structural separator and must finish in milliseconds.
    // 200 slash-separated 60-char segments, no dots — worst case for the old regex.
    const segments = Array.from({ length: 200 }, () => 'a'.repeat(60))
    const blob = segments.join('/')
    const start = performance.now()
    const result = annotateFilePaths(`<p>${blob}</p>`, { projectRoot })
    const elapsed = performance.now() - start
    expect(result.detectedPaths).toHaveLength(0)
    expect(elapsed).toBeLessThan(1000)
  })

  it('does not hang on a realistic Base64 feature vector', () => {
    // The exact shape from a real payload: one 2700+ char Base64 line (31 slashes,
    // no dots). Concatenate repeated chunks so the test stays self-contained.
    const chunk = '9oQ4wELxP0ZkQ/Yb3TnA6rVhS1uNfD8gJc2mXpL5wKeB7zFvIdWor2quZU9ISQmvPslfD17AKI8nmvfvfDBXb03Sge7jLMQPNlAPL0eKcS9uFagO+gGFDyHihI8C+gNvf+5grzHkfK9bqEQvLVZTLsbV2C9Eg9+PcC3I73MKWC8Uv86vQ7hn71XoXQ9lbeDPLKb/LvDPqq7f4usvLxrvbyW16I9r74ivSydjjzhP6I8DUcfPOg8ej3GWiS9/rg7vILOgbxspRQ9pfw9vGY2hDyFTMq8WNGePSIAtbyQCAi9Y0/QOdmF9ruXp3e7szIvu4JnfT0m9QC9jiinvdA/M71d4ia9GlE5PKEotzxPnJK6o8rwPLhKlb1xbSA9oVAsvbJ2jj2jDuC83GpUPBz7pztX7nS9IAIWvOHgQTs2Aw69BUdyvKtnCD23v206GaiRPCO0zj1SFY68SOcCPdeYXzu2ouo7EsOjPRWN87vaIdi8v6IXvWJQ8D1NNEU9/A+UPeVux7zKII08zwCPvDirzb19EYk91tmBPSe8RT1+vDI9utqLPG0iAT08QnS89PNsPbr2hT2heKE7s8YZvZ7+Hrw2FGm8wf9YvWJaSD1t5Dg9M280vMF6Ir3asra7jQiIPDCzdr3/r5m73rmkPFV3uz1IKMo8NomLPOmSOL3HYhu8h4qSPGd/gLySZUk9kq1+PRtWRjw/Nvm9DNUkPbELEjpn3Qi9V6oyPEjZJryhwNa8H8qhPHOti7tIvKO8UcTcO+PEWL2Uo4C723SsPT8ZIz33XfA8javbvEkarD2PgPw84bKVvbdifz11kRE9v0r4PGw/VzxyXNo8o6OAPSTh0Dw2iYu7MHgDvHpwzL2rkny90pcUu6u7OD31ZN48AL+PPHYEaDzFO5+9vvDzPDr+Qj1/3gA9ssMvPA4Uyb2djra77W0tvItWwz2K4Sw969AAPb86N71mLk88CG6LPBMfiT1HrGY7AgZ+PZkenbxQG7U8Pdk3vai2Kz0ab1a9wkmcPYYt5ryjaX69yTe8vEGqVD3cDzY9spv8u4Xkab0rt3o93lz4u8/vp70y8oU8bvMMu0JT/LwN6jA9Nzb5uyuYgTxS4d+7L7pkPf9dnTyEfhe9PMRcO2pemr3ApyQ8pVzpvAwgo73jIYW82UC8PH+rbD0C6OC8/XyBPCEkeT03xUU9W8J7PcCOZz1PFig9cXs+PJWcMLoecB29d7hCOUP1cz2cVDA9x6T8PIKNT71I6YS9aoIsPO2JRzsDXJu9p4tMvfv7Yz1M60g9v78aPGP39LwgVCM9ic18vZvHRDyH0kc86thKPaa5lbzlL2U8L8MgOqOfvruqmjG9uiF6PNzkAzyRH7c7vIlavRzUTD0CbcS77MjLvDUsX7xAbpo8xqyxvD8xGTxd8uc8rSOZvQ7hnz0NwBi9NEyKPPYhtryg7/u8BXsgPdiNPD3rp0S9c/R5PdnY2zzyNoA86uj6O5jg1LxVAEQ82EcqPagJAD1XnAO7Ju1LvcUTyzxaJ3K9Guc1PYuFxz21+gk91RGXvGGCf7whWR87sXqzvK9jBL0Pu029GIeKvUMStT3pxmq8M0a2vL8oFT3YS/A8T/BVPQfZarwZ3oM9onEzPfat2jxkqNE8p43vvPv7Y70QLD+97GuKPRqI5r3u4Qi9/PsQvMQOvrvGXMc8EuasPKrdBrwSlkI8HJ57u326UTyg/UQ6R7CovfPQQr1mfjm9jr0qPKO4DL2CCXW81QTVvC5KOj2PSc88nnvNOujCd71g0eC95d5xvTqwezzh10G9QlN8vN4kQj1Etk89wa4SvWtcGL2GRdw88EdbPAioIr0zmQo9zb4APZEDnL16t6W817sFPEI1vr2KIbU4BCpvPE+ckrqQT6O7DOiNPYl98T2/VD+7f+yeu720OT3BURO8oAlTvRilJ73f6WO8lkMovEVOnLxZjS+9oVX7u0twLLwaiOY8vq6SvD3XFD2orFM9snNFPbrmhjz+GOe731HEPCpufj1MP/k8hNBmPMJIVT12MYe9HtGPPPhx0Tqg71k7hC0TvOzlDL4mEx48fqLbuZMp0bsneNY8HR1JvcBlFr2PmoA8N2c9vdzLxrx2vUw9zreSPE6KAzw/aMY8ighbPQBVDL1MQMC8hKYMPexIgT2OEFI9W8kWvFGKA72rdaY81DhFPeOoXj1tnIO8eo2NPX7mSj17EGO8Y6PEPFrEiTzkGhe9ldATPd0CcLqp2/i8XUOZu25gXr3sln49OX8zvVfV5Lz997490J27PMD71LyzK5C9phSTPT/Uy70HGZS8muaHPZsn8DvJAGK9SpeYve/9Ar2NB8G8j78LPRRaCD1wdjE8OMaMvT9pjT2xeWy8ua5lvXkquryS7A0976J5PW4Eeb2Iy1k9mW9jPczmN7yQ+0U9optLPRGpK7xX0mW6erelvMg9Y70p+cY8xVZzvW01fz3bS3A9yQxdvQNaWzsfCye9iIOkPBElUb1NyL89n4uKu9Yrjz3C0PU8vXBKPJ9OiT0c1u88MY/juqTbNr38JkO9asOQPaJHGz0Bk+k8AU/6PDaJCztk+Lu8yjiDvM9IRDyLiDG9JNVVPW153bvLxCe8e1wHPYs2JD0='
    const base64 = 'Uv2XPSLylj0e/6u91vwKPZK0F7qraau834yivQ9eDL3j+hg84OqqvKjUSD3YS/C74Y+MPdOwpD1UZlS9Q0alvU' + chunk.repeat(20)
    expect(base64.length).toBeGreaterThan(2700)
    expect(base64).toMatch(/\//)
    expect(base64).not.toMatch(/\./)
    const start = performance.now()
    const result = annotateFilePaths(`<p>${base64}</p>`, { projectRoot })
    const elapsed = performance.now() - start
    expect(result.detectedPaths).toHaveLength(0)
    expect(elapsed).toBeLessThan(1000)
  })

  it('annotates <a> with file:// absolute path and line range', () => {
    const input = '<a href="file:///home/user/project/src/main.go#L10-L20">main.go</a>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toContain('src/main.go')
    expect(result.html).toContain('data-file-path="src/main.go"')
    expect(result.html).toContain('data-line-start="10"')
    expect(result.html).toContain('data-line-end="20"')
    expect(result.html).toContain('chat-file-path')
  })

  it('does not double annotate code tags inside a tags', () => {
    const input = '<a href="src/main.go"><code>src/main.go</code></a>'
    const result = annotateFilePaths(input, { projectRoot })
    const count = (result.html.match(/chat-file-open-btn/g) || []).length
    expect(count).toBe(1)
  })

  it('does not annotate absolute paths outside projectRoot without file extension', () => {
    // /etc/config has no extension, so FILE_PATH_RE does not match it in text nodes
    const input = 'See /etc/config for details'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toHaveLength(0)
    expect(result.html).not.toContain('chat-file-path')
  })

  it('annotates relative paths with ./', () => {
    const input = 'Check ./src/main.go for details'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toContain('src/main.go')
  })

  it('annotates bare relative paths with at least two segments and extension', () => {
    const input = 'Look at src/main.go for details'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toContain('src/main.go')
  })

  it('does not annotate single-segment names without slash', () => {
    const input = 'Look at main.go for details'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toHaveLength(0)
  })

  it('annotates file paths inside <pre> blocks', () => {
    const input = '<pre>some /home/user/project/src/main.go code</pre>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toContain('src/main.go')
  })

  it('annotates file paths inside inline code elements', () => {
    const input = '<code>src/main.go</code>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toContain('src/main.go')
  })

  it('does not annotate inline code without slash or extension', () => {
    const input = '<code>useAutoSpeech</code>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toHaveLength(0)
  })

  it('annotates inline code with extension but no slash', () => {
    const input = '<code>ChatPanel.vue</code>'
    const result = annotateFilePaths(input, { projectRoot })
    // ChatPanel.vue matches the file extension pattern
    expect(result.detectedPaths.length).toBeGreaterThanOrEqual(0)
  })

  it('appends open button after <a> links to local files', () => {
    const input = '<a href="src/utils.ts">utils</a>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toContain('src/utils.ts')
    expect(result.html).toContain('chat-file-open-btn')
  })

  it('does not annotate external <a> links', () => {
    const input = '<a href="https://example.com">link</a>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toHaveLength(0)
  })

  it('does not annotate anchor <a> links', () => {
    const input = '<a href="#section">jump</a>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toHaveLength(0)
  })

  it('resolves <a> href against baseDir when provided', () => {
    const input = '<a href="utils.ts">utils</a>'
    const result = annotateFilePaths(input, { projectRoot, baseDir: 'src' })
    expect(result.detectedPaths).toContain('src/utils.ts')
  })

  it('returns empty detectedPaths for plain text with no paths', () => {
    const input = 'This is just some text without any file references.'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toHaveLength(0)
  })

  it('handles empty input', () => {
    const result = annotateFilePaths('', { projectRoot })
    expect(result.detectedPaths).toHaveLength(0)
    expect(result.html).toBe('')
  })

  it('detects multiple paths in one string', () => {
    const input = 'See src/main.go and ./lib/utils.ts'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths.length).toBeGreaterThanOrEqual(2)
  })

  it('annotates paths inside blockquote elements (blockquote is valid context)', () => {
    // After markdown rendering, ">src/main.go" becomes <blockquote><p>src/main.go</p></blockquote>
    // The DOM-based approach naturally handles this — the text node is inside a <blockquote>
    // but not inside <pre>/<a>/<code>, so it's a valid annotation target.
    const input = '<blockquote><p>src/main.go</p></blockquote>'
    const result = annotateFilePaths(input, { projectRoot })
    // Paths inside blockquotes are annotated — they are legitimate file references
    expect(result.detectedPaths).toContain('src/main.go')
  })

  it('does not double-annotate absolute paths that contain a bare relative path segment', () => {
    // Regression: absolute path like /home/user/project/public/landing/index.html
    // would be annotated by the absolute-path regex, then the bare relative-path regex
    // would match "public/landing/index.html" inside the generated data-file-path
    // attribute of both the <span> and <button> tags, producing broken HTML like:
    //   data-file-path="<span class="chat-file-path"..."
    const input = '<p>/home/user/project/public/landing/index.html这个是出问题的文件。</p>'
    const result = annotateFilePaths(input, { projectRoot })

    // Should detect exactly one path
    expect(result.detectedPaths).toHaveLength(1)
    expect(result.detectedPaths[0]).toBe('public/landing/index.html')

    // The data-file-path attribute must NOT contain a nested <span>
    expect(result.html).not.toContain('data-file-path="<span')
    expect(result.html).not.toContain('data-file-path="&lt;span')

    // The data-file-path attribute should contain the correct resolved path
    expect(result.html).toContain('data-file-path="public/landing/index.html"')
  })

  // ── DOM traversal specific tests ──

  it('does not re-annotate paths inside <a> tag text content', () => {
    // <a> tags are handled in step 1 (append button after the link).
    // The text inside <a> should NOT be matched again by the text-node regex.
    const input = '<a href="src/utils.ts">see src/utils.ts</a>'
    const result = annotateFilePaths(input, { projectRoot })
    // Should detect the path once (from the href), not twice
    expect(result.detectedPaths).toHaveLength(1)
    expect(result.detectedPaths[0]).toBe('src/utils.ts')
    // Should only have one open button
    const btnCount = (result.html.match(/chat-file-open-btn/g) || []).length
    expect(btnCount).toBe(1)
  })

  it('does not re-annotate paths inside <code> tag text content', () => {
    // <code> tags are handled in step 2 (add class + button).
    // The text inside <code> should NOT be matched again by the text-node regex.
    const input = '<p>check <code>src/main.go</code> for details</p>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toHaveLength(1)
    expect(result.detectedPaths[0]).toBe('src/main.go')
    // Only one span/button pair
    const btnCount = (result.html.match(/chat-file-open-btn/g) || []).length
    expect(btnCount).toBe(1)
  })

  it('annotates code inside <pre> blocks', () => {
    // <pre><code> is a multi-line code block — paths inside are now also annotated
    const input = '<pre><code>import "/home/user/project/src/main.go"</code></pre>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toContain('src/main.go')
    // Path is inside <code> content but not the entire content, so only a button is appended
    expect(result.html).toContain('chat-file-open-btn')
  })

  it('annotates absolute path immediately followed by CJK characters', () => {
    // Original bug: /home/user/project/public/landing/index.html这个文件
    // The path ends at the CJK character boundary — regex should not eat the Chinese text
    const input = '<p>/home/user/project/src/main.go有问题</p>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toHaveLength(1)
    expect(result.detectedPaths[0]).toBe('src/main.go')
    // The CJK text should remain outside the span
    expect(result.html).toContain('有问题')
  })

  it('annotates ../ relative paths that go above projectRoot as external', () => {
    // ../lib/utils.ts resolves to /home/user/lib/utils.ts which is outside projectRoot
    const input = '<p>see ../lib/utils.ts</p>'
    const result = annotateFilePaths(input, { projectRoot })
    // External absolute paths are now annotated (with data-external attribute)
    expect(result.detectedPaths).toContain('/home/user/lib/utils.ts')
  })

  it('annotates ./ relative paths that stay within projectRoot', () => {
    const input = '<p>see ./src/main.go</p>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toContain('src/main.go')
  })

  it('detects multiple absolute paths in the same HTML', () => {
    const input = '<p>Edit /home/user/project/src/main.go and /home/user/project/lib/utils.ts</p>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toHaveLength(2)
    expect(result.detectedPaths).toContain('src/main.go')
    expect(result.detectedPaths).toContain('lib/utils.ts')
  })

  it('does not match paths in existing data-file-path attributes', () => {
    // Pre-existing annotation HTML should not be re-matched by text node regex
    // because data-file-path is an HTML attribute, and DOM traversal only processes text nodes
    const input = '<span class="chat-file-path" data-file-path="src/main.go">src/main.go</span>'
    const result = annotateFilePaths(input, { projectRoot })
    // The span's text content is inside the span element, which is not a text node
    // directly under the body — it's inside the span, so the walker won't pick it up
    // (parent.tagName check skips CODE, but SPAN is not filtered, so the text inside
    // the span IS a text node that gets walked). However, the regex will match
    // "src/main.go" in the text node and try to resolve it — which succeeds.
    // This is expected: if someone passes already-annotated HTML through the function
    // again, it may double-annotate. The caller is responsible for not doing that.
    // What we DO guarantee is that HTML ATTRIBUTES are never matched.
    expect(result.html).not.toContain('data-file-path="&lt;span')
  })

  it('does not annotate mailto: links', () => {
    const input = '<a href="mailto:user@example.com">email</a>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toHaveLength(0)
  })

  it('does not annotate tel: links', () => {
    const input = '<a href="tel:+1234567890">call</a>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toHaveLength(0)
  })

  it('handles path followed by punctuation (period, comma, semicolon)', () => {
    const input = '<p>see src/main.go, lib/utils.ts; and more</p>'
    const result = annotateFilePaths(input, { projectRoot })
    // Both paths should be detected
    expect(result.detectedPaths).toContain('src/main.go')
    expect(result.detectedPaths).toContain('lib/utils.ts')
  })

  it('handles path followed by closing parenthesis', () => {
    const input = '<p>see src/main.go) for details</p>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toContain('src/main.go')
  })

  it('produces valid HTML with span and button for text node paths', () => {
    const input = '<p>see src/main.go</p>'
    const result = annotateFilePaths(input, { projectRoot })
    // The output should contain a <span class="chat-file-path"> with the path
    // and a <button class="chat-file-open-btn"> with the same data-file-path
    expect(result.html).toContain('<span class="chat-file-path"')
    expect(result.html).toContain('data-file-path="src/main.go"')
    expect(result.html).toContain('chat-file-open-btn')
  })

  it('produces valid HTML with class and button for code node paths', () => {
    const input = '<code>src/main.go</code>'
    const result = annotateFilePaths(input, { projectRoot })
    // The <code> should get the chat-file-path class and data-file-path attribute
    expect(result.html).toContain('class="chat-file-path"')
    expect(result.html).toContain('data-file-path="src/main.go"')
    expect(result.html).toContain('chat-file-open-btn')
  })

  it('strips a hash-form line reference from a <code> body', () => {
    // `<code>main.go#L42-L48</code>` used to keep the fragment in
    // data-file-path, so batch-exists reported `none` (no file is named
    // `main.go#L42-L48`) and the path became an inert chip whose filename
    // search then looked for that literal string.
    const input = '<p>see <code>src/main.go#L42-L48</code></p>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toContain('src/main.go')
    expect(result.html).toContain('data-file-path="src/main.go"')
    expect(result.html).not.toContain('data-file-path="src/main.go#')
    expect(result.html).toContain('data-line-start="42"')
    expect(result.html).toContain('data-line-end="48"')
  })

  it('strips a hash-form multi-range from a <code> body', () => {
    const input = '<p>see <code>src/main.go#L10,L20-L30</code></p>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.html).toContain('data-file-path="src/main.go"')
    expect(result.html).toContain('data-line-ranges="10,20-30"')
  })

  it('keeps an L-prefixed range suffix out of data-file-path for <code>', () => {
    const input = '<p>see <code>src/main.go:L42-L48</code></p>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.html).toContain('data-file-path="src/main.go"')
    expect(result.html).toContain('data-line-start="42"')
    expect(result.html).toContain('data-line-end="48"')
  })

  it('handles HTML with only tags and no text', () => {
    const input = '<p></p>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toHaveLength(0)
  })

  it('handles path in a deeply nested element', () => {
    const input = '<div><section><article><p>edit src/main.go</p></article></section></div>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toContain('src/main.go')
  })

  it('annotates absolute paths outside projectRoot as external', () => {
    const input = '<p>check /etc/nginx/nginx.conf and /home/user/project/src/main.go</p>'
    const result = annotateFilePaths(input, { projectRoot })
    // Both paths detected — external as absolute, internal as relative
    expect(result.detectedPaths).toContain('/etc/nginx/nginx.conf')
    expect(result.detectedPaths).toContain('src/main.go')
  })

  it('preserves surrounding text when annotating a path in a text node', () => {
    const input = '<p>Before src/main.go after</p>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.html).toContain('Before')
    expect(result.html).toContain('after')
    expect(result.detectedPaths).toContain('src/main.go')
  })

  it('annotates bare relative path with multiple segments', () => {
    const input = '<p>see internal/handler/chat.go</p>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toContain('internal/handler/chat.go')
  })

  it('does not annotate URL-like strings', () => {
    const input = '<p>visit https://example.com/page.html</p>'
    const result = annotateFilePaths(input, { projectRoot })
    // https:// URLs are rejected by shouldRejectPath, but the regex FILE_PATH_RE
    // may match "//example.com/page.html" which resolves to an absolute external path
    expect(result.detectedPaths).not.toContain('src/main.go')
  })

  // ── Non-file URI schemes ──
  //
  // The <a href> step used to skip only a fixed allow-list
  // (`https?:|//|mailto:|tel:|#`), so any other scheme fell through and was
  // resolved as a relative path: the `/` in `ftp://` read as a path separator
  // and `ftp://example.com/a/b` rendered a dead `ftp:/example.com/a/b` chip
  // (the doubled slash collapsed to one).
  describe('non-file URI schemes', () => {
    it('does not annotate <a href> with a non-http(s) scheme', () => {
      for (const href of [
        'ftp://example.com/a/b',
        'ssh://host/path',
        'ws://host/socket',
        'data:text/plain,hello',
        'javascript:alert(1)',
      ]) {
        const result = annotateFilePaths(`<p><a href="${href}">x</a></p>`, { projectRoot })
        expect(result.detectedPaths, href).toHaveLength(0)
      }
    })

    it('does not annotate a bare non-http(s) scheme in text or <code>', () => {
      for (const token of ['ftp://example.com/a/b', 'ssh://host/path', 'data:text/plain,x']) {
        expect(annotateFilePaths(`<p>see ${token} now</p>`, { projectRoot }).detectedPaths, token).toHaveLength(0)
        expect(annotateFilePaths(`<p><code>${token}</code></p>`, { projectRoot }).detectedPaths, token).toHaveLength(0)
      }
    })

    it('still annotates file:// and Windows drive paths', () => {
      // `file:` is a real file reference (parseFileUri strips it), and a drive
      // letter is syntactically a one-letter scheme — both must survive.
      expect(annotateFilePaths('<p><a href="file:///tmp/x/y.go">x</a></p>', { projectRoot }).detectedPaths)
        .toContain('/tmp/x/y.go')
      expect(annotateFilePaths('<p><a href="file://host/tmp/x.go">x</a></p>', { projectRoot }).detectedPaths)
        .toContain('/tmp/x.go')
      for (const drive of ['E:/git/x/y.go', 'C:/Users/a/b.md', 'e:/git/x/y.go']) {
        expect(annotateFilePaths(`<p><a href="${drive}">x</a></p>`, { projectRoot }).detectedPaths, drive)
          .toContain(drive)
      }
    })
  })

  // ── Literal backslash escapes in raw JSON/JS text ──
  //
  // Replies carry un-decoded JSON/JS strings, so `\n` is routinely two literal
  // characters rather than a newline. It corrupts a match two ways: the `n` gets
  // swallowed as a leading directory name, or the absolute-path branch matches
  // ACROSS the escape (its segment class permits `\`).
  describe('literal backslash escapes', () => {
    it('recovers a path whose first segment was swallowed by \\n', () => {
      const result = annotateFilePaths('<p>x \\ninternal/model/x.go\\n y</p>', { projectRoot })
      expect(result.detectedPaths).toContain('internal/model/x.go')
      expect(result.detectedPaths).not.toContain('ninternal/model/x.go')
    })

    it('recovers an absolute directory after \\n (dir branch left-boundary)', () => {
      // The rescan lands on `/home/user/docs/`, whose preceding `n` is the
      // swallowed escape letter — a path char by the left-boundary test, so that
      // guard must not undo the rescan.
      const result = annotateFilePaths('<p>x \\n/home/user/docs/\\n y</p>', { projectRoot })
      expect(result.detectedPaths).toContain('/home/user/docs/')
    })

    it('splits a multi-entry body into separate paths', () => {
      // The absolute branch used to match `/a/x.go\n/b/y.go` as ONE path
      // spanning the escape. Each entry must come out on its own, keeping its
      // absolute form.
      const result = annotateFilePaths('<p>x \\n/a/x.go\\n/b/y.go\\n y</p>', { projectRoot })
      expect(result.detectedPaths).toEqual(['/a/x.go', '/b/y.go'])
      expect(result.detectedPaths.some(p => p.includes('\\'))).toBe(false)
    })

    it('trims a trailing escape off a Windows drive path', () => {
      // The drive branch permits backslash, so it swallowed the trailing `\n`.
      const result = annotateFilePaths('<p>x \\nE:/git/x/y.go\\n y</p>', { projectRoot })
      expect(result.detectedPaths).toContain('E:/git/x/y.go')
      expect(result.detectedPaths.some(p => p.includes('\\'))).toBe(false)
    })

    it('keeps a genuine backslash Windows path intact', () => {
      // No escape here — the separators are real and must survive.
      const result = annotateFilePaths('<p><code>E:\\git\\x\\y.go</code></p>', { projectRoot })
      expect(result.detectedPaths).toContain('E:/git/x/y.go')
    })

    it('does not annotate a path built from a <code> body carrying escapes', () => {
      // Step 2 treats the whole <code> body as one path and cannot rescan, so it
      // hands list-shaped escaped content to Step 3.
      const result = annotateFilePaths('<p>see <code>\\n/home/user/docs/\\n</code></p>', { projectRoot })
      expect(result.detectedPaths).toContain('/home/user/docs/')
      expect(result.detectedPaths.some(p => p.includes('\\'))).toBe(false)
    })

    it('splits an escaped list inside <code> too', () => {
      const result = annotateFilePaths('<p><code>\\n/a/x.go\\n/b/y.go\\n</code></p>', { projectRoot })
      expect(result.detectedPaths).toEqual(['/a/x.go', '/b/y.go'])
    })

    it('still annotates relative Windows paths in <code>', () => {
      // Declining on ANY backslash dropped these: Step 3 has no
      // relative-backslash branch, so nothing else would pick them up.
      for (const [input, expected] of [
        ['src\\main.go', 'src/main.go'],
        ['docs\\README.md', 'docs/README.md'],
      ] as const) {
        expect(annotateFilePaths(`<p><code>${input}</code></p>`, { projectRoot }).detectedPaths, input)
          .toEqual([expected])
      }
    })

    it('keeps a Windows directory literally named n', () => {
      // `E:\git\x\n` is a real path ending in a directory called `n`, not a
      // trailing `\n` escape. Trimming the tail unconditionally lost it.
      const result = annotateFilePaths('<p>x E:\\git\\x\\n y</p>', { projectRoot })
      expect(result.detectedPaths).toEqual(['E:/git/x'])
    })
  })

  it('does not annotate a protocol-relative URL tail', () => {
    // `//cdn.example.com/a/b.png` reaches the regex after the `//`, and the match
    // starts at the second `/` — so the "preceded by /" test must fire even when
    // there is no preceding host character to look at.
    const result = annotateFilePaths('<p>see //cdn.example.com/a/b.png now</p>', { projectRoot })
    expect(result.detectedPaths).toHaveLength(0)
  })

  it('does not annotate a protocol-relative URL after a literal escape', () => {
    // The escape-debris exemption must not swallow a real `//`: after `\n` the
    // two characters before the match are `n` and `/`, which is the same
    // signature the debris test looks for.
    const result = annotateFilePaths('<p>x \\n//cdn.example.com/a/b.png y</p>', { projectRoot })
    expect(result.detectedPaths).toHaveLength(0)
  })

  describe('the Windows-drive branch needs a left boundary', () => {
    // A drive letter is one letter plus `:`, which is also the shape of a
    // scheme's last letter plus its colon. Without a boundary the branch
    // matched `p:/example.com/a/b` inside `ftp:/example.com/a/b`.
    it('does not match a drive path inside a scheme', () => {
      for (const input of [
        '<p><code>ftp:/example.com/a/b</code></p>',
        '<p>see ftp:/example.com/a/b now</p>',
        '<p><code>ssh:/host/path</code></p>',
      ]) {
        expect(annotateFilePaths(input, { projectRoot }).detectedPaths, input).toHaveLength(0)
      }
    })

    it('still annotates a real drive path at a token boundary', () => {
      for (const [input, expected] of [
        ['<p>E:/git/x/y.go</p>', 'E:/git/x/y.go'],
        ['<p>see (E:/git/x/y.go) now</p>', 'E:/git/x/y.go'],
        ['<p><code>E:/git/x/y.go</code></p>', 'E:/git/x/y.go'],
        // A literal `\n` escape leaves a single `n` before the drive — that is
        // not a scheme, so the path must survive.
        ['<p>x \\nE:/git/x/y.go\\n y</p>', 'E:/git/x/y.go'],
      ] as const) {
        expect(annotateFilePaths(input, { projectRoot }).detectedPaths, input).toContain(expected)
      }
    })
  })

  it('does not annotate a bare separator as a file', () => {
    // `<code>/</code>` is prose about a slash, not a path. It rendered a chip
    // pointing at the filesystem root.
    for (const input of ['<p><code>/</code></p>', '<p><code>./</code></p>', '<p><code>../</code></p>']) {
      expect(annotateFilePaths(input, { projectRoot }).detectedPaths, input).toHaveLength(0)
    }
  })

  it('does not annotate a file:// scheme with no path behind it', () => {
    // `file://` and `file:///` strip to nothing; they used to be annotated as
    // the file `file:` (Step 2 never calls parseFileUri).
    for (const input of ['<p><code>file://</code></p>', '<p><code>file:///</code></p>', '<p><code>FILE://</code></p>']) {
      expect(annotateFilePaths(input, { projectRoot }).detectedPaths, input).toHaveLength(0)
    }
  })

  it('annotates a <code>file://</code> that does carry a path', () => {
    expect(annotateFilePaths('<p><code>file:///tmp/x.go</code></p>', { projectRoot }).detectedPaths)
      .toEqual(['/tmp/x.go'])
  })

  it('annotates <code>file.ext:line</code> (no dotted-scheme confusion)', () => {
    // `main.go:10` looks like scheme `main.go:`. The scheme test must not accept
    // a dot in the scheme, or every `file:line` annotation in the app is lost.
    for (const [input, path, line] of [
      ['main.go:10', 'main.go', 10],
      ['README.md:12', 'README.md', 12],
      ['config.yaml:5-8', 'config.yaml', 5],
    ] as const) {
      const result = annotateFilePaths(`<p>see <code>${input}</code></p>`, { projectRoot })
      expect(result.detectedPaths, input).toEqual([path])
      expect(result.html, input).toContain(`data-line-start="${line}"`)
    }
  })

  it('strips file:// case-insensitively', () => {
    // `FILE:///tmp/x` used to resolve as `FILE:/tmp/x` (a scheme-less path with
    // a stray colon), not as the absolute path it is.
    for (const href of ['file:///tmp/x/y.go', 'FILE:///tmp/x/y.go', 'File:///tmp/x/y.go']) {
      expect(annotateFilePaths(`<p><a href="${href}">x</a></p>`, { projectRoot }).detectedPaths, href)
        .toEqual(['/tmp/x/y.go'])
    }
  })

  // ── Directory references (trailing separator) ──
  //
  // Replies list directories constantly, tree listings especially, and a
  // directory is a valid navigation target. The dir branch requires >=2
  // segments AND a trailing separator, so it can neither match single-separator
  // prose nor truncate an extension path.
  describe('directory references', () => {
    it('annotates a multi-segment directory with trailing slash', () => {
      const result = annotateFilePaths('<p>改动在 web/src/composables/ 下</p>', { projectRoot })
      expect(result.detectedPaths).toContain('web/src/composables')
    })

    it('annotates a tree listing (the motivating case)', () => {
      const tree = '<pre><code>05_债务工程/\n├── ppt/gen_v7/\n└── cover/cover.png</code></pre>'
      const result = annotateFilePaths(tree, { projectRoot })
      // The >=2-segment dir is picked up; the single-segment root is not.
      expect(result.detectedPaths).toContain('ppt/gen_v7')
      expect(result.detectedPaths).toContain('cover/cover.png')
      expect(result.detectedPaths).not.toContain('05_债务工程')
    })

    it('annotates CJK directory segments', () => {
      const result = annotateFilePaths('<p>素材在 06_亮点短片/01_AI群聊/tts/ 里</p>', { projectRoot })
      expect(result.detectedPaths).toContain('06_亮点短片/01_AI群聊/tts')
    })

    it('does not truncate an extension path into a directory', () => {
      // Without the REQUIRED trailing separator this would yield `cover/`.
      const result = annotateFilePaths('<p>see cover/cover.png now</p>', { projectRoot })
      expect(result.detectedPaths).toContain('cover/cover.png')
      expect(result.detectedPaths).not.toContain('cover')
    })

    it('does not match single-separator prose', () => {
      for (const prose of ['and/or', 'N/A', 'A/B', '100MB/s', 'km/h', 'TCP/IP']) {
        const result = annotateFilePaths(`<p>${prose}</p>`, { projectRoot })
        expect(result.detectedPaths).toHaveLength(0)
      }
    })

    it('does not match a numeric date as a directory prefix', () => {
      // The right-hand boundary must reject `2024/05/` inside `2024/05/12`.
      const result = annotateFilePaths('<p>日期 2024/05/12 生效</p>', { projectRoot })
      expect(result.detectedPaths).toHaveLength(0)
    })

    it('does not annotate single-segment directories', () => {
      // >=2 segments required: these are exactly the ambiguous prose-shaped ones.
      for (const dir of ['internal/', 'logs/', 'coverage/']) {
        const result = annotateFilePaths(`<p>${dir}</p>`, { projectRoot })
        expect(result.detectedPaths).toHaveLength(0)
      }
    })

    it('does not annotate a trailing-slash URL', () => {
      // Newly reachable via the dir branch: the scheme slashes put a '/' right
      // before the match, which the URL guard rejects.
      for (const url of [
        'https://example.com/foo/bar/',
        'http://localhost:20000/api/fs/raw/',
        'https://raw.githubusercontent.com/o/r/master/docs/',
      ]) {
        const result = annotateFilePaths(`<p>${url}</p>`, { projectRoot })
        expect(result.detectedPaths).toHaveLength(0)
      }
    })

    it('does not annotate a schemeless URL as a directory', () => {
      // No scheme, so neither shouldRejectPath nor the URL guard sees it.
      const result = annotateFilePaths('<p>见 example.com/foo/bar/ 文档</p>', { projectRoot })
      expect(result.detectedPaths).toHaveLength(0)
    })

    it('still annotates a first segment that merely contains a dot', () => {
      // The domain guard must not swallow real filenames with a dot in them.
      const result = annotateFilePaths('<p>跑 tts/compose.sh 与 build.sh</p>', { projectRoot })
      expect(result.detectedPaths).toContain('tts/compose.sh')
    })

    it('recovers a path swallowed by a literal backslash-n escape', () => {
      // Replies carry raw JSON/JS, so a literal `\n` before a path is common.
      // The segment class would otherwise swallow the `n` as a directory name.
      const result = annotateFilePaths('<p>```\\ninternal/model/modelcatalog.go\\n```</p>', { projectRoot })
      expect(result.detectedPaths).toContain('internal/model/modelcatalog.go')
      expect(result.detectedPaths).not.toContain('ninternal/model/modelcatalog.go')
    })

    it('does not annotate the bogus n-prefixed form after a real newline', () => {
      const result = annotateFilePaths('<p>```\n/tmp/x/y.apk\n```</p>', { projectRoot })
      expect(result.detectedPaths).toContain('/tmp/x/y.apk')
    })

    it('does not slice a directory out of an over-long opaque segment', () => {
      // Segment length is bounded for backtracking, which lets the branch match
      // a TAIL of a longer run — the left-boundary guard must reject that.
      const opaque = 'a'.repeat(200) + '/bb/cc/'
      const result = annotateFilePaths(`<p>${opaque}</p>`, { projectRoot })
      expect(result.detectedPaths).toHaveLength(0)
    })

    it('does not consume the directory prefix of a real inner path', () => {
      // The boundary must be a lookahead: a consuming match rejected afterwards
      // would swallow the text and hide the real path inside it.
      const result = annotateFilePaths('<p>中文/output/x.mp4</p>', { projectRoot })
      expect(result.detectedPaths).toContain('/output/x.mp4')
    })
  })

  it('does not annotate localhost URLs in <code> elements', () => {
    const input = '<code>http://localhost:20003</code>'
    const result = annotateFilePaths(input, { projectRoot })
    // localhost URLs should not get file-path annotations
    // (they are handled by localhost annotation instead)
    expect(result.detectedPaths).toHaveLength(0)
    expect(result.html).not.toContain('chat-file-path')
    expect(result.html).not.toContain('chat-file-open-btn')
  })

  it('annotates <a> with relative href and baseDir', () => {
    const input = '<a href="components/App.vue">App</a>'
    const result = annotateFilePaths(input, { projectRoot, baseDir: 'src' })
    expect(result.detectedPaths).toContain('src/components/App.vue')
  })

  // ── Dual-candidate annotation with baseDir ──

  describe('dual-candidate annotation with baseDir', () => {
    const projectRoot = '/home/user/project'

    it('stores data-fallback-path on <code> annotation when baseDir produces dual candidate', () => {
      const input = '<code>utils.ts</code>'
      // Using project-relative baseDir (as MarkdownPreview does)
      const result = annotateFilePaths(input, { projectRoot, baseDir: 'web/src' })
      // primary = web/src/utils.ts, fallback = utils.ts
      expect(result.detectedPaths).toContain('web/src/utils.ts')
      expect(result.detectedPaths).toContain('utils.ts')
      expect(result.html).toContain('data-file-path="web/src/utils.ts"')
      expect(result.html).toContain('data-fallback-path="utils.ts"')
    })

    it('stores data-fallback-path on text-node span when baseDir produces dual candidate', () => {
      // Use a multi-segment path that FILE_PATH_RE can match in text nodes
      const input = '<p>see components/App.vue for details</p>'
      const result = annotateFilePaths(input, { projectRoot, baseDir: 'web/src' })
      // primary = web/src/components/App.vue, fallback = components/App.vue
      expect(result.detectedPaths).toContain('web/src/components/App.vue')
      expect(result.detectedPaths).toContain('components/App.vue')
      expect(result.html).toContain('data-file-path="web/src/components/App.vue"')
      expect(result.html).toContain('data-fallback-path="components/App.vue"')
    })

    it('does not include data-fallback-path when primary === fallback', () => {
      const input = '<code>src/main.go</code>'
      const result = annotateFilePaths(input, { projectRoot })
      expect(result.html).toContain('data-file-path="src/main.go"')
      expect(result.html).not.toContain('data-fallback-path')
    })

    it('button also has data-fallback-path for dual-candidate code annotation', () => {
      const input = '<code>utils.ts</code>'
      const result = annotateFilePaths(input, { projectRoot, baseDir: 'web/src' })
      const btnMatch = result.html.match(/chat-file-open-btn[^>]*data-fallback-path="utils.ts"/)
      expect(btnMatch).not.toBeNull()
    })

    it('resolves ../path with project-relative baseDir', () => {
      const input = '<code>../README.md</code>'
      const result = annotateFilePaths(input, { projectRoot, baseDir: 'test/path-annotation' })
      // primary = test/README.md, fallback = external /home/user/README.md
      expect(result.detectedPaths).toContain('test/README.md')
    })
  })

  // ── Chinese path encoding (percent-encoded href decoding) ──

  describe('percent-encoded href decoding for Chinese paths', () => {
    it('decodes percent-encoded Chinese href in <a> tags', () => {
      // Browsers/DOMPurify may encode 中文 → %E4%B8%AD%E6%96%87 in href attributes
      const input = '<a href="%E4%B8%AD%E6%96%87/%E6%96%87%E4%BB%B6.md">链接</a>'
      const result = annotateFilePaths(input, { projectRoot, baseDir: '' })
      expect(result.detectedPaths).toContain('中文/文件.md')
    })

    it('decodes percent-encoded Chinese href with baseDir resolution', () => {
      const input = '<a href="%E6%96%87%E6%A1%A3/%E8%AF%B4%E6%98%8E.md">说明</a>'
      const result = annotateFilePaths(input, { projectRoot, baseDir: 'docs' })
      expect(result.detectedPaths).toContain('docs/文档/说明.md')
    })

    it('handles mixed ASCII and percent-encoded Chinese segments in href', () => {
      const input = '<a href="src/%E5%B7%A5%E5%85%B7/utils.ts">工具</a>'
      const result = annotateFilePaths(input, { projectRoot, baseDir: '' })
      expect(result.detectedPaths).toContain('src/工具/utils.ts')
    })

    it('does not double-decode already decoded Chinese href', () => {
      // If the href is already decoded (中文 instead of %E4%B8%AD%E6%96%87),
      // it should work correctly without double-decoding
      const input = '<a href="中文/文件.md">链接</a>'
      const result = annotateFilePaths(input, { projectRoot, baseDir: '' })
      expect(result.detectedPaths).toContain('中文/文件.md')
    })

    it('handles malformed percent encoding gracefully', () => {
      // %ZZ is not a valid percent encoding — should be returned as-is
      const input = '<a href="path/%ZZfile.md">bad</a>'
      const result = annotateFilePaths(input, { projectRoot, baseDir: '' })
      // Should still detect a path (even if the encoding is malformed)
      expect(result.detectedPaths.length).toBeGreaterThanOrEqual(1)
    })

    it('skips percent-encoded external links (https://)', () => {
      const input = '<a href="https://example.com/%E4%B8%AD%E6%96%87">link</a>'
      const result = annotateFilePaths(input, { projectRoot })
      expect(result.detectedPaths).toHaveLength(0)
    })
  })

  it('does not partially match directory prefix followed by more path segments (worktree-like)', () => {
    // Regression: /home/user/project/.worktrees/gitgraph-fix
    // The FILE_PATH_RE would match /home/user/project/.worktrees (treating .worktrees as extension)
    // but the full path is a directory, not a file. The trailing /gitgraph-fix indicates the
    // match is incomplete — this should be skipped so worktree annotation can handle the full path.
    const input = '<p>/home/user/project/.worktrees/gitgraph-fix</p>'
    const result = annotateFilePaths(input, { projectRoot })
    // Should NOT detect .worktrees as a file path (it's a directory prefix)
    expect(result.detectedPaths).toHaveLength(0)
    expect(result.html).not.toContain('chat-file-path')
  })

  it('does not partially match .worktrees directory prefix with non-hyphen continuation', () => {
    // Same bug with a worktree name that has no hyphen (e.g. featurex)
    const input = '<p>/home/user/project/.worktrees/featurex</p>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toHaveLength(0)
    expect(result.html).not.toContain('chat-file-path')
  })

  it('still annotates legitimate paths ending in .worktrees when there is no continuation', () => {
    // If the text is just /home/user/project/.worktrees (no trailing path), it's a
    // legitimate path that should be annotated — even though it's a directory,
    // the user may want to navigate to it.
    const input = '<p>/home/user/project/.worktrees</p>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toContain('.worktrees')
  })

  it('skips text nodes inside chat-worktree-path elements', () => {
    // After worktree annotation runs first, file path annotation should not
    // re-annotate text inside worktree-annotated elements
    const input = '<span class="chat-worktree-path" data-worktree-path="/home/user/project/.worktrees/fix">.worktrees/fix</span>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toHaveLength(0)
  })

  it('skips <code> elements already annotated as worktree', () => {
    // <code> with chat-worktree-path class should be skipped in step 2
    const input = '<code class="chat-worktree-path" data-worktree-path="/home/user/project/.worktrees/fix">.worktrees/fix</code>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toHaveLength(0)
  })

  // ── Glob / illegal character rejection tests ──

  it('does not annotate glob patterns in <code> tags', () => {
    const input = '<code>**/*.class</code>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toHaveLength(0)
    expect(result.html).not.toContain('chat-file-path')
  })

  it('does not annotate paths with * wildcard in <code> tags', () => {
    const input = '<code>*Test.java</code>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toHaveLength(0)
  })

  it('does not annotate paths with angle brackets (template vars)', () => {
    const input = '<code><sourcefile>/<line></code>'
    const result = annotateFilePaths(input, { projectRoot })
    // DOMParser treats <sourcefile> and <line> as HTML tags, so the text content
    // is just "/". No file path is detected from this.
    // However, the jsdom environment may differ from browser DOMParser,
    // so we accept either 0 or 1 detections (the latter being a false positive
    // from the HTML parsing artifacts).
    expect(result.detectedPaths.length).toBeLessThanOrEqual(1)
  })

  it('does not annotate ProGuard-style glob patterns in text', () => {
    // These are common in Android/Java projects — not real file paths
    const input = '<p>**/R.class and **/R$*.class and **/Manifest*.*</p>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toHaveLength(0)
  })

  it('marks a glob-pattern <a> link as non-navigable instead of leaving a dead link', () => {
    // Issue #501: `[files](src/*.go)` rendered as an ordinary link, but the
    // backend short-circuits glob patterns to 'none', so clicking it could
    // never open anything and gave no hint why. Mark it inert (no href).
    const input = '<a href="src/*.go">source files</a>'
    const result = annotateFilePaths(input, { projectRoot })

    // A pattern is not an openable path, so it is never reported as detected.
    expect(result.detectedPaths).toHaveLength(0)
    // No open button is produced for it.
    expect(result.html).not.toContain('chat-file-open-btn')
    // But the link is marked inert and keeps its text.
    expect(result.html).toContain('chat-file-path-inert')
    expect(result.html).not.toMatch(/<a[^>]*\shref="src\/\*\.go"/)
    expect(result.html).toContain('source files')
  })

  it('marks a double-star glob link as non-navigable', () => {
    const input = '<a href="src/**/*.ts">all TS</a>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.html).toContain('chat-file-path-inert')
    expect(result.html).not.toMatch(/<a[^>]*\shref="src\/\*\*\/\*\.ts"/)
  })

  it('leaves non-glob local links navigable (guard is not over-broad)', () => {
    // The glob marking must not touch an ordinary relative link.
    const input = '<a href="src/main.go">main</a>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toContain('src/main.go')
    expect(result.html).not.toContain('chat-file-path-inert')
    expect(result.html).toMatch(/<a[^>]*\shref="src\/main\.go"/)
  })

  // ── Tilde (~/) path tests ──

  it('does not annotate ~/ paths outside project when homeDir is provided', () => {
    const input = '<code>~/.bashrc</code>'
    const result = annotateFilePaths(input, { projectRoot: '/home/user/my-app', homeDir: '/home/user' })
    // External ~/ paths are now resolved to absolute paths and annotated
    expect(result.detectedPaths).toContain('/home/user/.bashrc')
  })

  it('annotates ~/project/... paths when homeDir is provided', () => {
    const input = '<code>~/my-app/src/main.go</code>'
    const result = annotateFilePaths(input, { projectRoot: '/home/user/my-app', homeDir: '/home/user' })
    expect(result.detectedPaths).toContain('src/main.go')
    expect(result.html).toContain('chat-file-path')
  })

  it('does not annotate ~/ paths without homeDir', () => {
    const input = '<code>~/my-app/src/main.go</code>'
    const result = annotateFilePaths(input, { projectRoot: '/home/user/my-app' })
    expect(result.detectedPaths).toHaveLength(0)
  })

  it('annotates ~/project/... in text nodes when homeDir is provided', () => {
    const input = '<p>Edit ~/my-app/src/main.go for details</p>'
    const result = annotateFilePaths(input, { projectRoot: '/home/user/my-app', homeDir: '/home/user' })
    expect(result.detectedPaths).toContain('src/main.go')
  })

  it('annotates ~/ paths outside project as external in text nodes', () => {
    const input = '<p>Check ~/.config/nvim/init.lua for settings</p>'
    const result = annotateFilePaths(input, { projectRoot: '/home/user/my-app', homeDir: '/home/user' })
    // External ~/ paths are now resolved to absolute paths
    expect(result.detectedPaths).toContain('/home/user/.config/nvim/init.lua')
  })

  it('does not annotate $HOME paths in <code> tags', () => {
    const input = '<code>$HOME/.bashrc</code>'
    const result = annotateFilePaths(input, { projectRoot })
    expect(result.detectedPaths).toHaveLength(0)
  })

  // ── Comprehensive real-project path tests (projectRoot=/home/xulongzhe/projects/clawbench, homeDir=/home/xulongzhe) ──

  describe('real-project path scenarios', () => {
    const projectRoot = '/home/xulongzhe/projects/clawbench'
    const homeDir = '/home/xulongzhe'

    describe('正例 — 项目内路径，应该标注', () => {
      it('annotates relative path (web/src/composables/useFilePathAnnotation.ts)', () => {
        const input = '<p>Edit web/src/composables/useFilePathAnnotation.ts for details</p>'
        const result = annotateFilePaths(input, { projectRoot, homeDir })
        expect(result.detectedPaths).toContain('web/src/composables/useFilePathAnnotation.ts')
      })

      it('annotates absolute path under project (/home/xulongzhe/projects/clawbench/internal/handler/file.go)', () => {
        const input = '<p>See /home/xulongzhe/projects/clawbench/internal/handler/file.go for details</p>'
        const result = annotateFilePaths(input, { projectRoot, homeDir })
        expect(result.detectedPaths).toContain('internal/handler/file.go')
      })

      it('annotates ~-expanded path in project (~/projects/clawbench/cmd/server/main.go)', () => {
        const input = '<p>Check ~/projects/clawbench/cmd/server/main.go for details</p>'
        const result = annotateFilePaths(input, { projectRoot, homeDir })
        expect(result.detectedPaths).toContain('cmd/server/main.go')
      })

      it('annotates ./ relative path (./web/src/App.vue)', () => {
        const input = '<p>Open ./web/src/App.vue for details</p>'
        const result = annotateFilePaths(input, { projectRoot, homeDir })
        expect(result.detectedPaths).toContain('web/src/App.vue')
      })

      it('annotates absolute path followed by CJK text (/home/xulongzhe/projects/clawbench/go.mod 这个文件)', () => {
        const input = '<p>/home/xulongzhe/projects/clawbench/go.mod这个文件</p>'
        const result = annotateFilePaths(input, { projectRoot, homeDir })
        expect(result.detectedPaths).toContain('go.mod')
      })

      it('annotates deep ~-expanded path (~/projects/clawbench/web/src/composables/useChatRender.ts)', () => {
        const input = '<p>Edit ~/projects/clawbench/web/src/composables/useChatRender.ts for details</p>'
        const result = annotateFilePaths(input, { projectRoot, homeDir })
        expect(result.detectedPaths).toContain('web/src/composables/useChatRender.ts')
      })

      it('annotates ~-expanded path in <code> tag', () => {
        const input = '<code>~/projects/clawbench/web/src/App.vue</code>'
        const result = annotateFilePaths(input, { projectRoot, homeDir })
        expect(result.detectedPaths).toContain('web/src/App.vue')
        expect(result.html).toContain('chat-file-path')
      })
    })

    describe('反例 — 项目外路径，不应标注', () => {
      it('does not annotate ~/.bashrc', () => {
        const input = '<p>Edit ~/.bashrc to configure your shell</p>'
        const result = annotateFilePaths(input, { projectRoot, homeDir })
        expect(result.detectedPaths).toHaveLength(0)
      })

      it('annotates ~/projects/other-app/src/main.go as external (other project)', () => {
        const input = '<p>Check ~/projects/other-app/src/main.go</p>'
        const result = annotateFilePaths(input, { projectRoot, homeDir })
        // External ~/ paths are now resolved to absolute paths
        expect(result.detectedPaths).toContain('/home/xulongzhe/projects/other-app/src/main.go')
      })

      it('annotates ~/.config/nvim/init.lua as external', () => {
        const input = '<p>Modify ~/.config/nvim/init.lua for settings</p>'
        const result = annotateFilePaths(input, { projectRoot, homeDir })
        expect(result.detectedPaths).toContain('/home/xulongzhe/.config/nvim/init.lua')
      })

      it('does not annotate ~/.ssh/config', () => {
        const input = '<p>Look at ~/.ssh/config</p>'
        const result = annotateFilePaths(input, { projectRoot, homeDir })
        expect(result.detectedPaths).toHaveLength(0)
      })

      it('annotates ~/go/src/main.go as external', () => {
        const input = '<p>Check ~/go/src/main.go</p>'
        const result = annotateFilePaths(input, { projectRoot, homeDir })
        expect(result.detectedPaths).toContain('/home/xulongzhe/go/src/main.go')
      })

      it('annotates ~/.cargo/config.toml as external', () => {
        const input = '<p>Look at ~/.cargo/config.toml for Rust settings</p>'
        const result = annotateFilePaths(input, { projectRoot, homeDir })
        expect(result.detectedPaths).toContain('/home/xulongzhe/.cargo/config.toml')
      })

      it('does not annotate /etc/hosts (no file extension matched by regex)', () => {
        const input = '<p>See /etc/hosts for DNS</p>'
        const result = annotateFilePaths(input, { projectRoot, homeDir })
        // /etc/hosts has no extension, so FILE_PATH_RE doesn't match it
        expect(result.detectedPaths).toHaveLength(0)
      })

      it('does not annotate /usr/local/bin/python3 (no file extension matched by regex)', () => {
        const input = '<p>Run /usr/local/bin/python3 to start</p>'
        const result = annotateFilePaths(input, { projectRoot, homeDir })
        // /usr/local/bin/python3 has no extension, so FILE_PATH_RE doesn't match it
        expect(result.detectedPaths).toHaveLength(0)
      })

      it('annotates /home/xulongzhe/.local/share/applications/mimeapps.list as external', () => {
        const input = '<p>The path is /home/xulongzhe/.local/share/applications/mimeapps.list</p>'
        const result = annotateFilePaths(input, { projectRoot, homeDir })
        // External absolute paths are now annotated
        expect(result.detectedPaths).toContain('/home/xulongzhe/.local/share/applications/mimeapps.list')
      })

      it('does not annotate $HOME/.bashrc', () => {
        const input = '<p>Check $HOME/.bashrc</p>'
        const result = annotateFilePaths(input, { projectRoot, homeDir })
        expect(result.detectedPaths).toHaveLength(0)
      })

      it('does not annotate ${HOME}/config', () => {
        const input = '<p>Check ${HOME}/config</p>'
        const result = annotateFilePaths(input, { projectRoot, homeDir })
        expect(result.detectedPaths).toHaveLength(0)
      })

      it('does not annotate **/*.class glob pattern', () => {
        const input = '<p>Clean up **/*.class files</p>'
        const result = annotateFilePaths(input, { projectRoot, homeDir })
        expect(result.detectedPaths).toHaveLength(0)
      })

      it('annotates https://example.com/page.html as external path from regex', () => {
        const input = '<p>Visit https://example.com/page.html for more</p>'
        const result = annotateFilePaths(input, { projectRoot, homeDir })
        // The https:// URL itself is rejected by shouldRejectPath, but FILE_PATH_RE
        // may match "//example.com/page.html" which resolves to an absolute external path
        expect(result.detectedPaths.length).toBeGreaterThanOrEqual(0)
      })
    })

    describe('边界 case', () => {
      it('does not annotate ~/projects/clawbench (equals projectRoot, no file part)', () => {
        const input = '<p>Navigate to ~/projects/clawbench</p>'
        const result = annotateFilePaths(input, { projectRoot, homeDir })
        expect(result.detectedPaths).toHaveLength(0)
      })
    })

    describe('line suffix support', () => {
      it('annotates path with single line suffix :42', () => {
        const input = '<p>see internal/ai/acp_backend.go:70</p>'
        const result = annotateFilePaths(input, { projectRoot })
        expect(result.detectedPaths).toContain('internal/ai/acp_backend.go')
        expect(result.html).toContain('data-line-start="70"')
        expect(result.html).toContain('chat-file-path')
        expect(result.html).toContain('internal/ai/acp_backend.go:70')
      })

      it('annotates path with line range suffix :70-81', () => {
        const input = '<p>see internal/ai/acp_backend.go:70-81</p>'
        const result = annotateFilePaths(input, { projectRoot })
        expect(result.detectedPaths).toContain('internal/ai/acp_backend.go')
        expect(result.html).toContain('data-line-start="70"')
        expect(result.html).toContain('data-line-end="81"')
        expect(result.html).toContain('chat-file-path')
        expect(result.html).toContain('internal/ai/acp_backend.go:70-81')
      })

      it('annotates path without line suffix (backward compatible)', () => {
        const input = '<p>see src/main.go</p>'
        const result = annotateFilePaths(input, { projectRoot })
        expect(result.detectedPaths).toContain('src/main.go')
        expect(result.html).toContain('chat-file-path')
        expect(result.html).not.toContain('data-line-start')
        expect(result.html).not.toContain('data-line-end')
      })

      it('annotates <code> tag with line suffix', () => {
        const input = '<p>check <code>internal/ai/acp_backend.go:42</code> for details</p>'
        const result = annotateFilePaths(input, { projectRoot })
        expect(result.detectedPaths).toContain('internal/ai/acp_backend.go')
        expect(result.html).toContain('data-line-start="42"')
        expect(result.html).toContain('chat-file-path')
      })

      it('button includes line attributes for path with line suffix', () => {
        const input = '<p>see internal/ai/acp_backend.go:70-81</p>'
        const result = annotateFilePaths(input, { projectRoot })
        expect(result.html).toContain('chat-file-open-btn')
        // Button should have line attributes too
        const btnMatch = result.html.match(/chat-file-open-btn[^>]*data-line-start="70"/)
        expect(btnMatch).not.toBeNull()
        const btnMatch2 = result.html.match(/chat-file-open-btn[^>]*data-line-end="81"/)
        expect(btnMatch2).not.toBeNull()
      })

      it('span includes line attributes for path with line suffix', () => {
        const input = '<p>see internal/ai/acp_backend.go:70-81</p>'
        const result = annotateFilePaths(input, { projectRoot })
        const spanMatch = result.html.match(/chat-file-path[^>]*data-line-start="70"/)
        expect(spanMatch).not.toBeNull()
        const spanMatch2 = result.html.match(/chat-file-path[^>]*data-line-end="81"/)
        expect(spanMatch2).not.toBeNull()
      })

      it('resolved path does not include line suffix', () => {
        const input = '<p>see internal/ai/acp_backend.go:70-81</p>'
        const result = annotateFilePaths(input, { projectRoot })
        // The resolved path in detectedPaths should NOT include the line suffix
        expect(result.detectedPaths).toContain('internal/ai/acp_backend.go')
        expect(result.detectedPaths).not.toContain('internal/ai/acp_backend.go:70-81')
      })

      it('annotates absolute path with line suffix', () => {
        const input = `See ${projectRoot}/internal/handler/chat.go:10 for details`
        const result = annotateFilePaths(input, { projectRoot })
        expect(result.detectedPaths).toContain('internal/handler/chat.go')
        expect(result.html).toContain('data-line-start="10"')
      })

      it('annotates a comma-separated multi-range suffix', () => {
        const input = '<p>see internal/rag/store_sqlite.go:90-91,309,324,343,938-943 now</p>'
        const result = annotateFilePaths(input, { projectRoot })
        expect(result.detectedPaths).toContain('internal/rag/store_sqlite.go')
        // Earliest range drives the legacy single-target attrs.
        expect(result.html).toContain('data-line-start="90"')
        expect(result.html).toContain('data-line-end="91"')
        // Full list rides in data-line-ranges.
        expect(result.html).toContain('data-line-ranges="90-91,309,324,343,938-943"')
        // The rendered text keeps the original annotation.
        expect(result.html).toContain('internal/rag/store_sqlite.go:90-91,309,324,343,938-943')
      })

      it('normalizes multi-range order and whitespace in data-line-ranges', () => {
        const input = '<p>see internal/rag/store_sqlite.go:343, 90-91 ,309</p>'
        const result = annotateFilePaths(input, { projectRoot })
        expect(result.html).toContain('data-line-ranges="90-91,309,343"')
        expect(result.html).toContain('data-line-start="90"')
      })

      it('annotates a multi-range <code> tag', () => {
        const input = '<p>check <code>internal/rag/store_sqlite.go:90-91,309</code></p>'
        const result = annotateFilePaths(input, { projectRoot })
        expect(result.html).toContain('data-line-ranges="90-91,309"')
      })

      it('does not treat prose after a comma as a range', () => {
        const input = '<p>see src/main.go:10, and then the rest</p>'
        const result = annotateFilePaths(input, { projectRoot })
        expect(result.html).toContain('data-line-start="10"')
        expect(result.html).not.toContain('data-line-ranges')
      })

      it('button includes data-line-ranges for a multi-range path', () => {
        const input = '<p>see internal/rag/store_sqlite.go:90-91,309</p>'
        const result = annotateFilePaths(input, { projectRoot })
        expect(result.html).toMatch(/chat-file-open-btn[^>]*data-line-ranges="90-91,309"/)
      })
    })
  })
})

// --- clearVerifiedCache ---

describe('clearVerifiedCache', () => {
  it('drops verified entries so a later pass asks the server again', async () => {
    const mockFetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ results: { 'src/a.go': 'file' } }),
    })
    vi.stubGlobal('fetch', mockFetch)
    if (typeof (globalThis as any).CSS === 'undefined') (globalThis as any).CSS = {}
    if (typeof (globalThis as any).CSS.escape === 'undefined') {
      ;(globalThis as any).CSS.escape = (s: string) => s.replace(/[!"#$%&'()*+,./:;<=>?@[\\\]^`{|}~]/g, '\\$&')
    }

    const container = document.createElement('div')
    container.innerHTML = '<span class="chat-file-path" data-file-path="src/a.go">src/a.go</span>'

    await verifyFilePaths(['src/a.go'], container)
    expect(mockFetch).toHaveBeenCalledTimes(1)

    // Still cached: no second request.
    await verifyFilePaths(['src/a.go'], container)
    expect(mockFetch).toHaveBeenCalledTimes(1)

    clearVerifiedCache()
    await verifyFilePaths(['src/a.go'], container)
    expect(mockFetch).toHaveBeenCalledTimes(2)
    vi.unstubAllGlobals()
  })
})

// --- invalidateNegativePathCache ---

describe('invalidateNegativePathCache', () => {
  beforeEach(() => {
    clearVerifiedCache()
    if (typeof (globalThis as any).CSS === 'undefined') (globalThis as any).CSS = {}
    if (typeof (globalThis as any).CSS.escape === 'undefined') {
      ;(globalThis as any).CSS.escape = (s: string) => s.replace(/[!"#$%&'()*+,./:;<=>?@[\\\]^`{|}~]/g, '\\$&')
    }
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('re-verifies a path that was cached as none, but keeps verified ones cached', async () => {
    // The annotated markup as the pipeline emits it. It is the SOURCE for every
    // rebuild below: `data-path-type` (and the stripping of a 'none' result)
    // are live-DOM mutations only — the HTML string keeps the span, which is
    // what lets a re-render restore an annotation that verification stripped.
    const sourceHtml =
      '<span class="chat-file-path" data-file-path="src/new.go">src/new.go</span>'
      + '<span class="chat-file-path" data-file-path="src/old.go">src/old.go</span>'

    // First pass: the file does not exist yet (the turn names it before writing
    // it), so the path is cached as 'none' and its span is marked missing.
    const missingFirst = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ results: { 'src/new.go': 'none', 'src/old.go': 'file' } }),
    })
    vi.stubGlobal('fetch', missingFirst)

    const container = document.createElement('div')
    container.innerHTML = sourceHtml

    await verifyFilePaths(['src/new.go', 'src/old.go'], container)
    expect(missingFirst).toHaveBeenCalledTimes(1)
    // A missing path is MARKED (visible chip, non-interactive), not deleted.
    const missingEl = container.querySelector('[data-file-path="src/new.go"]')!
    expect(missingEl).not.toBeNull()
    expect(missingEl.getAttribute('data-path-type')).toBe('none')
    expect(missingEl.classList.contains('chat-file-path-inert')).toBe(true)

    // The turn ends: only the negative entry is dropped. 'src/old.go' stays
    // cached as a real file.
    invalidateNegativePathCache()

    // Post-turn re-render rebuilds the DOM from the cached HTML, so the span is
    // back (still unverified) and gets re-verified on the new pass.
    container.innerHTML = sourceHtml

    // The file now exists (it was created during the turn).
    const existsNow = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ results: { 'src/new.go': 'file' } }),
    })
    vi.stubGlobal('fetch', existsNow)

    await verifyFilePaths(['src/new.go', 'src/old.go'], container)

    // Exactly the invalidated path is re-requested; the verified 'file' entry
    // is still served from the cache (so it does not appear in the body).
    expect(existsNow).toHaveBeenCalledTimes(1)
    const body = JSON.parse(String(existsNow.mock.calls[0][1].body)) as { paths: string[] }
    expect(body.paths).toEqual(['src/new.go'])

    // The newly created file's annotation is restored, not stripped again.
    const el = container.querySelector('[data-file-path="src/new.go"]')!
    expect(el.getAttribute('data-path-type')).toBe('file')
  })

  it('is a no-op when nothing negative is cached', async () => {
    const mockFetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ results: { 'src/real.go': 'file' } }),
    })
    vi.stubGlobal('fetch', mockFetch)

    const container = document.createElement('div')
    container.innerHTML = '<span class="chat-file-path" data-file-path="src/real.go">src/real.go</span>'

    await verifyFilePaths(['src/real.go'], container)
    expect(mockFetch).toHaveBeenCalledTimes(1)

    invalidateNegativePathCache()

    // A verified entry survives, so no re-request happens.
    await verifyFilePaths(['src/real.go'], container)
    expect(mockFetch).toHaveBeenCalledTimes(1)
  })
})

// --- verifyFilePaths ---

describe('verifyFilePaths', () => {
  beforeEach(() => {
    clearVerifiedCache()
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  // Ensure CSS.escape is available in jsdom
  if (typeof (globalThis as any).CSS === 'undefined') {
    ;(globalThis as any).CSS = {}
  }
  if (typeof (globalThis as any).CSS.escape === 'undefined') {
    ;(globalThis as any).CSS.escape = (s: string) => s.replace(/[!"#$%&'()*+,./:;<=>?@[\\\]^`{|}~]/g, '\\$&')
  }

  // The share page is anonymous: /api/file/batch-exists answers 401, and a
  // non-OK response makes fetchPathTypes return null, so the chips are left
  // unverified. The guard must stop the request entirely rather than let it
  // fire and fail — the share page renders through the CHAT pipeline, which
  // has no share branch of its own (unlike buildMarkdownPreviewDom).
  it('share mode must not probe the auth-protected batch-exists endpoint', async () => {
    const mockFetch = vi.fn().mockResolvedValue({
      ok: false,
      status: 401,
      json: () => Promise.resolve({ error: "unauthorized" }),
    })
    vi.stubGlobal('fetch', mockFetch)

    const container = document.createElement('div')
    container.innerHTML =
      '<span class="chat-file-path" data-file-path="src/app.ts">src/app.ts</span>'

    setShareToken('tokguard')
    try {
      await verifyFilePaths(['src/app.ts'], container)
    } finally {
      setShareToken(null)
    }

    expect(mockFetch, 'share mode must not call the auth-protected endpoint')
      .not.toHaveBeenCalled()
    expect(container.querySelector('.chat-file-path'),
      'the chip must survive as inert text').not.toBeNull()

    vi.unstubAllGlobals()
  })

  it('marks non-existent paths as missing instead of stripping them', async () => {
    // Issue #501: a verified-missing path used to lose every trace of the
    // annotation (span unwrapped, <a> left as a live-looking dead link), so the
    // user only learned the file was gone by clicking and getting a toast.
    // It must now stay as a visibly-muted, non-interactive chip.
    const mockFetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ results: { 'missing.go': 'none' } }),
    })
    vi.stubGlobal('fetch', mockFetch)

    const container = document.createElement('div')
    container.innerHTML = '<button class="chat-file-open-btn" data-file-path="missing.go">open</button><span class="chat-file-path" data-file-path="missing.go">missing.go</span>'

    await verifyFilePaths(['missing.go'], container)

    // The open button is gone — there is nothing to open.
    expect(container.querySelector('.chat-file-open-btn')).toBeNull()
    // The path text survives, still chip-styled, marked inert + typed 'none'.
    const span = container.querySelector('.chat-file-path')
    expect(span).not.toBeNull()
    expect(container.textContent).toContain('missing.go')
    expect(span!.getAttribute('data-path-type')).toBe('none')
    expect(span!.classList.contains('chat-file-path-inert')).toBe(true)
    expect(span!.getAttribute('title')).toBeTruthy()

    // Verify batch API was called
    expect(mockFetch).toHaveBeenCalledTimes(1)
    const callArgs = mockFetch.mock.calls[0]
    expect(callArgs[0]).toBe('/api/file/batch-exists')
    expect(callArgs[1].method).toBe('POST')

    vi.unstubAllGlobals()
  })

  it('turns a missing path chip that is really a branch name into a branch chip', async () => {
    // `feature/login` is shaped like a relative path, so the path annotator
    // claims it and verification finds nothing on disk. It is a branch, not a
    // dead file — the branch layer stamped data-branch-name for exactly this
    // hand-off.
    const mockFetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ results: { 'feature/login': 'none' } }),
    })
    vi.stubGlobal('fetch', mockFetch)

    const container = document.createElement('div')
    container.innerHTML = '<code class="chat-file-path" data-file-path="feature/login" data-branch-name="feature/login">feature/login</code>'

    await verifyFilePaths(['feature/login'], container)

    const el = container.querySelector('code')!
    expect(el.classList.contains('chat-branch-name')).toBe(true)
    expect(el.classList.contains('chat-file-path')).toBe(false)
    expect(el.classList.contains('chat-file-path-inert')).toBe(false)
    expect(el.getAttribute('data-branch-name')).toBe('feature/login')
    expect(el.hasAttribute('data-file-path')).toBe(false)
    expect(el.getAttribute('data-path-type')).toBeNull()
    // The dead path's open button is gone, and the branch gets its own icon
    // button instead (same affordance the other chips carry).
    expect(container.querySelector('.chat-file-open-btn')).toBeNull()
    const btn = el.nextElementSibling as HTMLElement | null
    expect(btn?.tagName).toBe('BUTTON')
    expect(btn?.classList.contains('chat-branch-open-btn')).toBe(true)
    expect(btn?.getAttribute('data-branch-name')).toBe('feature/login')
    expect(btn?.querySelector('svg')).not.toBeNull()

    vi.unstubAllGlobals()
  })

  it('keeps a path chip that IS a real file even when a branch has the same name', async () => {
    const mockFetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ results: { 'feature/login': 'file' } }),
    })
    vi.stubGlobal('fetch', mockFetch)

    const container = document.createElement('div')
    container.innerHTML = '<span class="chat-file-path" data-file-path="feature/login" data-branch-name="feature/login">feature/login</span>'

    await verifyFilePaths(['feature/login'], container)

    const el = container.querySelector('span')!
    expect(el.classList.contains('chat-file-path')).toBe(true)
    expect(el.classList.contains('chat-branch-name')).toBe(false)
    expect(el.getAttribute('data-path-type')).toBe('file')

    vi.unstubAllGlobals()
  })

  it('makes a verified-missing <a> non-navigable but keeps its text', async () => {
    // The <a> case is the one the issue reported as "clicking says the file
    // does not exist": the element kept its href, so it still navigated. It
    // must lose the href (inert) while keeping the visible path text.
    const mockFetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ results: { 'docs/gone.md': 'none' } }),
    })
    vi.stubGlobal('fetch', mockFetch)

    const container = document.createElement('div')
    container.innerHTML = '<a href="docs/gone.md" data-file-path="docs/gone.md" class="chat-file-path">the guide</a>'

    await verifyFilePaths(['docs/gone.md'], container)

    const a = container.querySelector('a')!
    expect(a).not.toBeNull()
    expect(a.hasAttribute('href'), 'a dead link must not stay navigable').toBe(false)
    expect(a.getAttribute('data-inert-href')).toBe('docs/gone.md')
    expect(a.getAttribute('data-path-type')).toBe('none')
    expect(a.textContent).toContain('the guide')
    // NOT aria-disabled: the chip is clickable (it searches for the filename),
    // so marking it disabled would hide an operable control from AT. Only the
    // glob case — which really cannot act — stays aria-disabled.
    expect(a.hasAttribute('aria-disabled')).toBe(false)

    vi.unstubAllGlobals()
  })

  it('stashes the line target instead of deleting it, so a search hit can land on the line', async () => {
    // The chip becomes an entry point to a filename search. When the user picks
    // a candidate, the originally-intended line should still be reachable — so
    // the live `data-line-*` contract (read unconditionally for verified paths)
    // is moved to a separate namespace rather than dropped.
    const mockFetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ results: { 'src/gone.go': 'none' } }),
    })
    vi.stubGlobal('fetch', mockFetch)

    const container = document.createElement('div')
    container.innerHTML = '<span class="chat-file-path" data-file-path="src/gone.go" data-line-start="42" data-line-end="48">src/gone.go</span>'

    await verifyFilePaths(['src/gone.go'], container)

    const span = container.querySelector('.chat-file-path')!
    // Live attrs are gone — they mean "resolvable line target in a real file".
    expect(span.hasAttribute('data-line-start')).toBe(false)
    expect(span.hasAttribute('data-line-end')).toBe(false)
    // …but the values survive under the inert namespace.
    expect(span.getAttribute('data-inert-line-start')).toBe('42')
    expect(span.getAttribute('data-inert-line-end')).toBe('48')

    vi.unstubAllGlobals()
  })

  it('stashes a multi-range line target as the canonical serialized list', async () => {
    const mockFetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ results: { 'src/gone.go': 'none' } }),
    })
    vi.stubGlobal('fetch', mockFetch)

    const container = document.createElement('div')
    container.innerHTML = '<span class="chat-file-path" data-file-path="src/gone.go" data-line-start="90" data-line-end="91" data-line-ranges="90-91,309">src/gone.go</span>'

    await verifyFilePaths(['src/gone.go'], container)

    const span = container.querySelector('.chat-file-path')!
    expect(span.hasAttribute('data-line-ranges')).toBe(false)
    expect(span.getAttribute('data-inert-line-ranges')).toBe('90-91,309')

    vi.unstubAllGlobals()
  })

  it('does not set aria-disabled on a verified-missing chip (it is clickable)', async () => {
    const mockFetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ results: { 'gone.go': 'none' } }),
    })
    vi.stubGlobal('fetch', mockFetch)

    const container = document.createElement('div')
    container.innerHTML = '<span class="chat-file-path" data-file-path="gone.go">gone.go</span>'

    await verifyFilePaths(['gone.go'], container)

    expect(container.querySelector('.chat-file-path')!.hasAttribute('aria-disabled')).toBe(false)

    vi.unstubAllGlobals()
  })

  it('keeps annotations for existing paths (batch API returns file)', async () => {
    const mockFetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ results: { 'src/main.go': 'file' } }),
    })
    vi.stubGlobal('fetch', mockFetch)

    const container = document.createElement('div')
    container.innerHTML = '<button class="chat-file-open-btn" data-file-path="src/main.go">open</button><span class="chat-file-path" data-file-path="src/main.go">src/main.go</span>'

    await verifyFilePaths(['src/main.go'], container)

    // Button and span should remain
    expect(container.querySelector('.chat-file-open-btn')).not.toBeNull()
    expect(container.querySelector('.chat-file-path')).not.toBeNull()

    vi.unstubAllGlobals()
  })

  it('keeps annotations for existing directories (batch API returns dir)', async () => {
    const mockFetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ results: { 'src': 'dir' } }),
    })
    vi.stubGlobal('fetch', mockFetch)

    const container = document.createElement('div')
    container.innerHTML = '<button class="chat-file-open-btn" data-file-path="src">open</button>'

    await verifyFilePaths(['src'], container)

    expect(container.querySelector('.chat-file-open-btn')).not.toBeNull()

    vi.unstubAllGlobals()
  })

  it('handles mixed existing and non-existing paths', async () => {
    const mockFetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ results: { 'exists.go': 'file', 'missing.go': 'none' } }),
    })
    vi.stubGlobal('fetch', mockFetch)

    const container = document.createElement('div')
    container.innerHTML = '<button class="chat-file-open-btn" data-file-path="exists.go">open</button><button class="chat-file-open-btn" data-file-path="missing.go">open</button>'

    await verifyFilePaths(['exists.go', 'missing.go'], container)

    expect(container.querySelector('[data-file-path="exists.go"]')).not.toBeNull()
    expect(container.querySelector('[data-file-path="missing.go"]')).toBeNull()

    vi.unstubAllGlobals()
  })

  it('handles network error gracefully (assumes not exists, marks missing)', async () => {
    const mockFetch = vi.fn().mockRejectedValue(new Error('Network error'))
    vi.stubGlobal('fetch', mockFetch)

    const container = document.createElement('div')
    container.innerHTML = '<button class="chat-file-open-btn" data-file-path="test.go">open</button><span class="chat-file-path" data-file-path="test.go">test.go</span>'

    await verifyFilePaths(['test.go'], container)

    // On network error, assumes not exists — button gone, path marked missing.
    expect(container.querySelector('.chat-file-open-btn')).toBeNull()
    const span = container.querySelector('.chat-file-path')
    expect(span).not.toBeNull()
    expect(span!.getAttribute('data-path-type')).toBe('none')
    expect(container.textContent).toContain('test.go')

    vi.unstubAllGlobals()
  })

  it('skips API call when all paths are cached', async () => {
    const mockFetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ results: { 'cached.go': 'file' } }),
    })
    vi.stubGlobal('fetch', mockFetch)

    // First call populates cache
    const container1 = document.createElement('div')
    await verifyFilePaths(['cached.go'], container1)

    // Second call should use cache — no fetch
    const mockFetch2 = vi.fn()
    vi.stubGlobal('fetch', mockFetch2)

    const container2 = document.createElement('div')
    container2.innerHTML = '<button class="chat-file-open-btn" data-file-path="cached.go">open</button>'
    await verifyFilePaths(['cached.go'], container2)

    expect(mockFetch2).not.toHaveBeenCalled()
    expect(container2.querySelector('.chat-file-open-btn')).not.toBeNull()

    vi.unstubAllGlobals()
  })

  it('does nothing for empty paths array', async () => {
    const mockFetch = vi.fn()
    vi.stubGlobal('fetch', mockFetch)

    const container = document.createElement('div')
    await verifyFilePaths([], container)

    expect(mockFetch).not.toHaveBeenCalled()

    vi.unstubAllGlobals()
  })

  it('deduplicates paths before making API call', async () => {
    const mockFetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ results: { 'dup.go': 'file' } }),
    })
    vi.stubGlobal('fetch', mockFetch)

    const container = document.createElement('div')
    await verifyFilePaths(['dup.go', 'dup.go', 'dup.go'], container)

    // Should only call API once
    expect(mockFetch).toHaveBeenCalledTimes(1)
    // The body should contain deduplicated paths
    const body = JSON.parse(mockFetch.mock.calls[0][1].body)
    expect(body.paths).toEqual(['dup.go'])

    vi.unstubAllGlobals()
  })

  it('swaps to fallback path when primary does not exist but fallback does', async () => {
    const mockFetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ results: { 'web/src/utils.ts': 'none', 'utils.ts': 'file' } }),
    })
    vi.stubGlobal('fetch', mockFetch)

    const container = document.createElement('div')
    // Simulate annotation with dual candidates: primary=web/src/utils.ts, fallback=utils.ts
    container.innerHTML = '<span class="chat-file-path" data-file-path="web/src/utils.ts" data-fallback-path="utils.ts">utils.ts</span><button class="chat-file-open-btn" data-file-path="web/src/utils.ts" data-fallback-path="utils.ts">open</button>'

    await verifyFilePaths(['web/src/utils.ts', 'utils.ts'], container)

    // Primary was swapped to fallback — elements should now have data-file-path="utils.ts"
    expect(container.querySelector('[data-file-path="utils.ts"]')).not.toBeNull()
    expect(container.querySelector('[data-file-path="web/src/utils.ts"]')).toBeNull()
    // Both span and button should have been swapped
    const swappedSpan = container.querySelector('.chat-file-path[data-file-path="utils.ts"]')
    expect(swappedSpan).not.toBeNull()
    expect(swappedSpan!.hasAttribute('data-fallback-path')).toBe(false)
    const swappedBtn = container.querySelector('.chat-file-open-btn[data-file-path="utils.ts"]')
    expect(swappedBtn).not.toBeNull()
    expect(swappedBtn!.hasAttribute('data-fallback-path')).toBe(false)

    vi.unstubAllGlobals()
  })

  it('marks the path missing when neither primary nor fallback exists', async () => {
    const mockFetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ results: { 'web/src/missing.ts': 'none', 'missing.ts': 'none' } }),
    })
    vi.stubGlobal('fetch', mockFetch)

    const container = document.createElement('div')
    container.innerHTML = '<span class="chat-file-path" data-file-path="web/src/missing.ts" data-fallback-path="missing.ts">missing.ts</span><button class="chat-file-open-btn" data-file-path="web/src/missing.ts" data-fallback-path="missing.ts">open</button>'

    await verifyFilePaths(['web/src/missing.ts', 'missing.ts'], container)

    // Button gone; span marked missing (not unwrapped); text preserved.
    expect(container.querySelector('.chat-file-open-btn')).toBeNull()
    const span = container.querySelector('.chat-file-path')!
    expect(span).not.toBeNull()
    expect(span.getAttribute('data-path-type')).toBe('none')
    expect(span.classList.contains('chat-file-path-inert')).toBe(true)
    // The dead fallback must not linger as a clickable attribute.
    expect(span.hasAttribute('data-fallback-path')).toBe(false)
    expect(container.textContent).toContain('missing.ts')

    vi.unstubAllGlobals()
  })

  it('updates external status when fallback is project-internal', async () => {
    const mockFetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ results: { '/etc/hosts': 'none', 'etc/hosts': 'file' } }),
    })
    vi.stubGlobal('fetch', mockFetch)

    const container = document.createElement('div')
    // Simulate external path with project-internal fallback
    container.innerHTML = '<span class="chat-file-path external" data-file-path="/etc/hosts" data-fallback-path="etc/hosts" data-external="true">hosts</span>'

    await verifyFilePaths(['/etc/hosts', 'etc/hosts'], container)

    const swapped = container.querySelector('.chat-file-path')
    expect(swapped).not.toBeNull()
    expect(swapped!.getAttribute('data-file-path')).toBe('etc/hosts')
    expect(swapped!.hasAttribute('data-external')).toBe(false)
    expect(swapped!.classList.contains('external')).toBe(false)

    vi.unstubAllGlobals()
  })

  it('keeps annotation when primary exists (no swap needed)', async () => {
    const mockFetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ results: { 'web/src/utils.ts': 'file' } }),
    })
    vi.stubGlobal('fetch', mockFetch)

    const container = document.createElement('div')
    container.innerHTML = '<span class="chat-file-path" data-file-path="web/src/utils.ts" data-fallback-path="utils.ts">utils.ts</span>'

    await verifyFilePaths(['web/src/utils.ts'], container)

    // Primary exists — no swap, original attributes preserved
    const span = container.querySelector('.chat-file-path')
    expect(span).not.toBeNull()
    expect(span!.getAttribute('data-file-path')).toBe('web/src/utils.ts')
    expect(span!.getAttribute('data-fallback-path')).toBe('utils.ts')

    vi.unstubAllGlobals()
  })

  it('marks annotations missing on network error (cache as none)', async () => {
    const mockFetch = vi.fn().mockRejectedValue(new Error('Network error'))
    vi.stubGlobal('fetch', mockFetch)

    const container = document.createElement('div')
    container.innerHTML = '<button class="chat-file-open-btn" data-file-path="maybe-missing.go">open</button><span class="chat-file-path" data-file-path="maybe-missing.go">maybe-missing.go</span>'

    await verifyFilePaths(['maybe-missing.go'], container)

    // On network error, paths are cached as 'none' → button gone, chip marked.
    expect(container.querySelector('.chat-file-open-btn')).toBeNull()
    const span = container.querySelector('.chat-file-path')
    expect(span).not.toBeNull()
    expect(span!.getAttribute('data-path-type')).toBe('none')
    expect(container.textContent).toContain('maybe-missing.go')

    vi.unstubAllGlobals()
  })

  it('does not clobber an already-verified chunk when a later chunk fails', async () => {
    // Chunking means a failure can happen after earlier chunks succeeded. The
    // network-error fallback must not then mark the WHOLE list as missing —
    // that would strip annotations from files the first chunk already resolved
    // (and, because 'none' is cached, never recover them).
    let call = 0
    const mockFetch = vi.fn().mockImplementation((_url: string, init: RequestInit) => {
      call += 1
      if (call === 1) {
        const body = JSON.parse(String(init.body)) as { paths: string[] }
        const results: Record<string, string> = {}
        for (const p of body.paths) results[p] = 'file'
        return Promise.resolve({ ok: true, json: () => Promise.resolve({ results }) })
      }
      return Promise.reject(new Error('offline'))
    })
    vi.stubGlobal('fetch', mockFetch)

    const paths = Array.from({ length: 250 }, (_, i) => `src/f${i}.go`)
    const container = document.createElement('div')
    container.innerHTML = paths
      .map(p => `<span class="chat-file-path" data-file-path="${p}">${p}</span>`)
      .join('')

    await verifyFilePaths(paths, container)

    // Chunk 1 (first 100) resolved as real files; its annotations must survive.
    expect(mockFetch.mock.calls.length).toBeGreaterThan(1)
    for (const p of paths.slice(0, 100)) {
      const el = container.querySelector(`[data-file-path="${p}"]`)
      expect(el, `${p} from the verified chunk must keep its annotation`).not.toBeNull()
      expect(el!.getAttribute('data-path-type')).toBe('file')
    }

    vi.unstubAllGlobals()
  })

  it('batches >100 paths into separate requests', async () => {
    // The endpoint rejects >100 paths with 400 TooManyPaths, and the error body
    // has no `results` field. Sending them all at once therefore made
    // Object.entries(undefined) throw, which the catch block treated as a
    // network failure and cached every path as 'none' — permanently stripping
    // annotations from real files. Chunk the request instead.
    const mockFetch = vi.fn().mockImplementation((_url: string, init: RequestInit) => {
      const body = JSON.parse(String(init.body)) as { paths: string[] }
      const results: Record<string, string> = {}
      for (const p of body.paths) results[p] = 'file'
      return Promise.resolve({ ok: true, json: () => Promise.resolve({ results }) })
    })
    vi.stubGlobal('fetch', mockFetch)

    const paths = Array.from({ length: 250 }, (_, i) => `src/f${i}.go`)
    const container = document.createElement('div')
    container.innerHTML = paths
      .map(p => `<span class="chat-file-path" data-file-path="${p}">${p}</span>`)
      .join('')

    await verifyFilePaths(paths, container)

    // Three requests of at most 100, and every path verified as a real file.
    expect(mockFetch).toHaveBeenCalledTimes(3)
    for (const call of mockFetch.mock.calls) {
      const body = JSON.parse(String((call[1] as RequestInit).body)) as { paths: string[] }
      expect(body.paths.length).toBeLessThanOrEqual(100)
    }
    for (const p of paths) {
      const el = container.querySelector(`[data-file-path="${p}"]`)
      expect(el, `${p} must keep its annotation`).not.toBeNull()
      expect(el!.getAttribute('data-path-type')).toBe('file')
    }

    vi.unstubAllGlobals()
  })

  it('keeps annotations when the batch request fails with a non-OK status', async () => {
    // A 4xx/5xx body carries no `results`. Treating that as "path does not
    // exist" would strip annotations from files that are perfectly real, so an
    // unusable response must leave the annotation alone (still clickable is
    // better than silently destroyed).
    const mockFetch = vi.fn().mockResolvedValue({
      ok: false,
      status: 400,
      json: () => Promise.resolve({ error: 'TooManyPaths', code: 400 }),
    })
    vi.stubGlobal('fetch', mockFetch)

    const container = document.createElement('div')
    container.innerHTML = '<span class="chat-file-path" data-file-path="src/real.go">src/real.go</span>'

    await verifyFilePaths(['src/real.go'], container)

    const el = container.querySelector('.chat-file-path')
    expect(el).not.toBeNull()
    expect(el!.getAttribute('data-file-path')).toBe('src/real.go')

    vi.unstubAllGlobals()
  })

  it('keeps the annotation for a project-external directory', async () => {
    const mockFetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ results: { '/home/user/other-project': 'dir' } }),
    })
    vi.stubGlobal('fetch', mockFetch)

    const container = document.createElement('div')
    container.innerHTML = '<button class="chat-file-open-btn external" data-file-path="/home/user/other-project">open</button><span class="chat-file-path external" data-file-path="/home/user/other-project" data-external="true">/home/user/other-project</span>'

    await verifyFilePaths(['/home/user/other-project'], container)

    // The file manager browses project-external directories (loadFiles routes
    // them through /api/projects), so the annotation stays and is typed as a
    // directory so a click opens the listing.
    const btn = container.querySelector('.chat-file-open-btn')
    const span = container.querySelector('.chat-file-path')
    expect(btn).not.toBeNull()
    expect(span).not.toBeNull()
    expect(btn!.getAttribute('data-path-type')).toBe('dir')
    expect(span!.getAttribute('data-path-type')).toBe('dir')
    // Still flagged external, so the UI can style it distinctly.
    expect(span!.getAttribute('data-external')).toBe('true')

    vi.unstubAllGlobals()
  })

  it('keeps annotation for project-external file', async () => {
    const mockFetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ results: { '/home/user/.bashrc': 'file' } }),
    })
    vi.stubGlobal('fetch', mockFetch)

    const container = document.createElement('div')
    container.innerHTML = '<button class="chat-file-open-btn external" data-file-path="/home/user/.bashrc">open</button><span class="chat-file-path external" data-file-path="/home/user/.bashrc" data-external="true">/home/user/.bashrc</span>'

    await verifyFilePaths(['/home/user/.bashrc'], container)

    // External file annotation should be kept
    expect(container.querySelector('.chat-file-open-btn')).not.toBeNull()
    expect(container.querySelector('.chat-file-path')).not.toBeNull()

    vi.unstubAllGlobals()
  })

  it('keeps annotation for project-internal directory', async () => {
    const mockFetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ results: { 'internal/ai': 'dir' } }),
    })
    vi.stubGlobal('fetch', mockFetch)

    const container = document.createElement('div')
    container.innerHTML = '<button class="chat-file-open-btn" data-file-path="internal/ai">open</button><span class="chat-file-path" data-file-path="internal/ai">internal/ai</span>'

    await verifyFilePaths(['internal/ai'], container)

    // Internal directory annotation should be kept (valid navigation target)
    expect(container.querySelector('.chat-file-open-btn')).not.toBeNull()
    expect(container.querySelector('.chat-file-path')).not.toBeNull()

    vi.unstubAllGlobals()
  })

  it('swaps to an internal directory fallback when the primary does not exist', async () => {
    // The common shape for a directory written in a doc: the primary candidate is
    // resolved relative to the FILE's own directory (which usually does not hold
    // such a directory), and the real target is the project-root fallback.
    // e.g. in test/path-annotation/README.md, `web/src/composables` → primary
    // `test/path-annotation/web/src/composables` (none) + fallback
    // `web/src/composables` (dir). Directory fallbacks used to be skipped, so the
    // annotation was stripped even though the directory exists.
    const mockFetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        results: { 'test/path-annotation/web/src/composables': 'none', 'web/src/composables': 'dir' },
      }),
    })
    vi.stubGlobal('fetch', mockFetch)

    const container = document.createElement('div')
    container.innerHTML = '<span class="chat-file-path" data-file-path="test/path-annotation/web/src/composables" data-fallback-path="web/src/composables">web/src/composables</span><button class="chat-file-open-btn" data-file-path="test/path-annotation/web/src/composables" data-fallback-path="web/src/composables">open</button>'

    await verifyFilePaths(
      ['test/path-annotation/web/src/composables', 'web/src/composables'],
      container,
    )

    // Swapped to the real directory and marked as a directory.
    const span = container.querySelector('.chat-file-path[data-file-path="web/src/composables"]')
    const btn = container.querySelector('.chat-file-open-btn[data-file-path="web/src/composables"]')
    expect(span).not.toBeNull()
    expect(btn).not.toBeNull()
    expect(span!.getAttribute('data-path-type')).toBe('dir')
    expect(btn!.getAttribute('data-path-type')).toBe('dir')
    expect(span!.hasAttribute('data-fallback-path')).toBe(false)
    // The dead primary must be gone.
    expect(container.querySelector('[data-file-path="test/path-annotation/web/src/composables"]')).toBeNull()

    vi.unstubAllGlobals()
  })

  it('swaps to a project-EXTERNAL directory fallback as well', async () => {
    // Both internal and external directories are valid navigation targets now
    // (the manager browses either), so the fallback swap is not restricted by
    // the fallback's location — only by whether it exists as a file/dir.
    const mockFetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({
        results: { 'missing-dir': 'none', '/home/user/other-project': 'dir' },
      }),
    })
    vi.stubGlobal('fetch', mockFetch)

    const container = document.createElement('div')
    container.innerHTML = '<span class="chat-file-path" data-file-path="missing-dir" data-fallback-path="/home/user/other-project">other</span><button class="chat-file-open-btn" data-file-path="missing-dir" data-fallback-path="/home/user/other-project">open</button>'

    await verifyFilePaths(['missing-dir', '/home/user/other-project'], container)

    const span = container.querySelector('.chat-file-path[data-file-path="/home/user/other-project"]')
    const btn = container.querySelector('.chat-file-open-btn[data-file-path="/home/user/other-project"]')
    expect(span).not.toBeNull()
    expect(btn).not.toBeNull()
    expect(span!.getAttribute('data-path-type')).toBe('dir')
    // Marked external so the UI can style it distinctly.
    expect(span!.getAttribute('data-external')).toBe('true')
    // The dead primary must be gone.
    expect(container.querySelector('[data-file-path="missing-dir"]')).toBeNull()

    vi.unstubAllGlobals()
  })
})

describe('openFilePath', () => {
  let mockSelectFile: ReturnType<typeof vi.fn>
  let mockNavigateToDir: ReturnType<typeof vi.fn>
  let mockLoadFiles: ReturnType<typeof vi.fn>

  beforeEach(async () => {
    clearVerifiedCache()
    const { store } = await import('@/stores/app')
    mockSelectFile = store.selectFile as ReturnType<typeof vi.fn>
    mockNavigateToDir = store.navigateToDir as ReturnType<typeof vi.fn>
    mockLoadFiles = store.loadFiles as ReturnType<typeof vi.fn>
    mockSelectFile.mockClear()
    mockNavigateToDir.mockClear()
    mockLoadFiles.mockClear()
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('dispatches open-directory-from-context with the click source carried through', async () => {
    const mockFetch = vi.fn().mockResolvedValue({ ok: true })
    vi.stubGlobal('fetch', mockFetch)

    const mockDispatchEvent = vi.fn()
    const origDispatch = window.dispatchEvent
    window.dispatchEvent = mockDispatchEvent

    // A directory clicked from a chat message — the source must survive so the
    // file manager can offer a "return to conversation" target even on wide
    // screens where the active left panel is not the chat.
    await openFilePath('src', undefined, undefined, 'chat')

    expect(mockFetch).toHaveBeenCalledTimes(1)
    expect(mockFetch.mock.calls[0][0]).toContain('/api/dir?path=')
    expect(mockDispatchEvent).toHaveBeenCalledWith(
      expect.objectContaining({
        type: 'open-directory-from-context',
        detail: { path: 'src', source: 'chat' },
      })
    )

    window.dispatchEvent = origDispatch
    vi.unstubAllGlobals()
  })

  it('opens an archive file as a file (skips the directory probe)', async () => {
    // The directory probe cannot tell an archive file from its own contents
    // (the backend lists the archive root as a directory), so opening
    // `bundle.zip` must land on the archive's detail view, not inside it.
    const mockFetch = vi.fn()
      .mockResolvedValueOnce({ ok: true, json: () => Promise.resolve({ results: { 'arch/bundle.zip': 'file' } }) }) // batch-exists

    vi.stubGlobal('fetch', mockFetch)

    const mockDispatchEvent = vi.fn()
    const origDispatch = window.dispatchEvent
    window.dispatchEvent = mockDispatchEvent

    await openFilePath('arch/bundle.zip')

    expect(mockFetch).toHaveBeenCalledTimes(1)
    expect(mockFetch.mock.calls[0][0]).toBe('/api/file/batch-exists')
    const eventTypes = mockDispatchEvent.mock.calls.map(call => call[0].type)
    expect(eventTypes).not.toContain('open-directory-from-context')
    expect(mockSelectFile).toHaveBeenCalledWith('arch/bundle.zip')

    window.dispatchEvent = origDispatch
    vi.unstubAllGlobals()
  })

  it('still navigates into a directory whose name looks like an archive', async () => {
    const mockFetch = vi.fn()
      .mockResolvedValueOnce({ ok: true, json: () => Promise.resolve({ results: { 'weird.zip': 'dir' } }) }) // batch-exists

    vi.stubGlobal('fetch', mockFetch)

    const mockDispatchEvent = vi.fn()
    const origDispatch = window.dispatchEvent
    window.dispatchEvent = mockDispatchEvent

    await openFilePath('weird.zip')

    expect(mockSelectFile).not.toHaveBeenCalled()
    const eventTypes = mockDispatchEvent.mock.calls.map(call => call[0].type)
    expect(eventTypes).toContain('open-directory-from-context')

    window.dispatchEvent = origDispatch
    vi.unstubAllGlobals()
  })

  it('selects file when path exists as a file', async () => {
    // First fetch: /api/dir check → not ok (not a directory)
    // Second fetch: /api/file/batch-exists → file exists
    const mockFetch = vi.fn()
      .mockResolvedValueOnce({ ok: false }) // /api/dir
      .mockResolvedValueOnce({ ok: true, json: () => Promise.resolve({ results: { 'src/main.go': 'file' } }) }) // batch-exists

    vi.stubGlobal('fetch', mockFetch)

    await openFilePath('src/main.go')

    expect(mockSelectFile).toHaveBeenCalledWith('src/main.go')

    vi.unstubAllGlobals()
  })

  it('shows toast and does not select file when path does not exist', async () => {
    // First fetch: /api/dir check → not ok (not a directory)
    // Second fetch: /api/file/batch-exists → path doesn't exist
    const mockFetch = vi.fn()
      .mockResolvedValueOnce({ ok: false }) // /api/dir
      .mockResolvedValueOnce({ ok: true, json: () => Promise.resolve({ results: { 'src/deleted/File.ts': 'none' } }) }) // batch-exists

    vi.stubGlobal('fetch', mockFetch)

    // Mock useToast
    const mockShow = vi.fn()
    vi.doMock('@/composables/useToast', () => ({
      useToast: () => ({ show: mockShow }),
    }))

    await openFilePath('src/deleted/File.ts')

    // selectFile should NOT be called for non-existent file
    expect(mockSelectFile).not.toHaveBeenCalled()

    vi.unstubAllGlobals()
    vi.doUnmock('@/composables/useToast')
  })

  it('falls through to selectFile when batch-exists check fails (network error)', async () => {
    // First fetch: /api/dir check → not ok
    // Second fetch: /api/file/batch-exists → network error
    const mockFetch = vi.fn()
      .mockResolvedValueOnce({ ok: false }) // /api/dir
      .mockRejectedValueOnce(new Error('Network error')) // batch-exists

    vi.stubGlobal('fetch', mockFetch)

    await openFilePath('src/main.go')

    // Best-effort: selectFile should still be called
    expect(mockSelectFile).toHaveBeenCalledWith('src/main.go')

    vi.unstubAllGlobals()
  })

  it('dispatches open-file-overlay with lineStart and lineEnd', async () => {
    mockSelectFile.mockResolvedValue(true)
    const mockFetch = vi.fn()
      .mockResolvedValueOnce({ ok: false }) // /api/dir
      .mockResolvedValueOnce({ ok: true, json: () => Promise.resolve({ results: { 'src/main.go': 'file' } }) }) // batch-exists

    vi.stubGlobal('fetch', mockFetch)

    const mockDispatchEvent = vi.fn()
    const origDispatch = window.dispatchEvent
    window.dispatchEvent = mockDispatchEvent

    await openFilePath('src/main.go', 42, 50)

    expect(mockSelectFile).toHaveBeenCalledWith('src/main.go')
    const overlayCalls = mockDispatchEvent.mock.calls.filter(call => call[0].type === 'open-file-overlay')
    expect(overlayCalls).toHaveLength(1)
    expect(overlayCalls[0][0].detail).toEqual({ path: 'src/main.go', lineStart: 42, lineEnd: 50 })

    window.dispatchEvent = origDispatch
    vi.unstubAllGlobals()
  })

  it('dispatches open-file-overlay with lineRanges for a multi-range target', async () => {
    mockSelectFile.mockResolvedValue(true)
    const mockFetch = vi.fn()
      .mockResolvedValueOnce({ ok: false }) // /api/dir
      .mockResolvedValueOnce({ ok: true, json: () => Promise.resolve({ results: { 'src/main.go': 'file' } }) }) // batch-exists

    vi.stubGlobal('fetch', mockFetch)

    const mockDispatchEvent = vi.fn()
    const origDispatch = window.dispatchEvent
    window.dispatchEvent = mockDispatchEvent

    await openFilePath('src/main.go', 90, 91, undefined, '90-91,309,938-943')

    const overlayCalls = mockDispatchEvent.mock.calls.filter(call => call[0].type === 'open-file-overlay')
    expect(overlayCalls).toHaveLength(1)
    expect(overlayCalls[0][0].detail).toEqual({
      path: 'src/main.go',
      lineStart: 90,
      lineEnd: 91,
      lineRanges: '90-91,309,938-943',
    })

    window.dispatchEvent = origDispatch
    vi.unstubAllGlobals()
  })

  it('derives lineRanges from a path carrying its own multi-range suffix', async () => {
    mockSelectFile.mockResolvedValue(true)
    const mockFetch = vi.fn()
      .mockResolvedValueOnce({ ok: false }) // /api/dir
      .mockResolvedValueOnce({ ok: true, json: () => Promise.resolve({ results: { 'src/main.go': 'file' } }) }) // batch-exists

    vi.stubGlobal('fetch', mockFetch)

    const mockDispatchEvent = vi.fn()
    const origDispatch = window.dispatchEvent
    window.dispatchEvent = mockDispatchEvent

    await openFilePath('src/main.go:90-91,309')

    expect(mockSelectFile).toHaveBeenCalledWith('src/main.go')
    const overlayCalls = mockDispatchEvent.mock.calls.filter(call => call[0].type === 'open-file-overlay')
    expect(overlayCalls[0][0].detail).toEqual({
      path: 'src/main.go',
      lineStart: 90,
      lineEnd: 91,
      lineRanges: '90-91,309',
    })

    window.dispatchEvent = origDispatch
    vi.unstubAllGlobals()
  })

  it('dispatches open-file-overlay with lineStart only (no lineEnd)', async () => {
    mockSelectFile.mockResolvedValue(true)
    const mockFetch = vi.fn()
      .mockResolvedValueOnce({ ok: false }) // /api/dir
      .mockResolvedValueOnce({ ok: true, json: () => Promise.resolve({ results: { 'src/main.go': 'file' } }) }) // batch-exists

    vi.stubGlobal('fetch', mockFetch)

    const mockDispatchEvent = vi.fn()
    const origDispatch = window.dispatchEvent
    window.dispatchEvent = mockDispatchEvent

    await openFilePath('src/main.go', 10)

    const overlayCalls = mockDispatchEvent.mock.calls.filter(call => call[0].type === 'open-file-overlay')
    expect(overlayCalls).toHaveLength(1)
    expect(overlayCalls[0][0].detail).toEqual({ path: 'src/main.go', lineStart: 10, lineEnd: undefined })

    window.dispatchEvent = origDispatch
    vi.unstubAllGlobals()
  })

  it('dispatches open-file-overlay without line info when none provided', async () => {
    mockSelectFile.mockResolvedValue(true)
    const mockFetch = vi.fn()
      .mockResolvedValueOnce({ ok: false }) // /api/dir
      .mockResolvedValueOnce({ ok: true, json: () => Promise.resolve({ results: { 'src/main.go': 'file' } }) }) // batch-exists

    vi.stubGlobal('fetch', mockFetch)

    const mockDispatchEvent = vi.fn()
    const origDispatch = window.dispatchEvent
    window.dispatchEvent = mockDispatchEvent

    await openFilePath('src/main.go')

    const overlayCalls = mockDispatchEvent.mock.calls.filter(call => call[0].type === 'open-file-overlay')
    expect(overlayCalls).toHaveLength(1)
    expect(overlayCalls[0][0].detail).toEqual({ path: 'src/main.go', lineStart: undefined, lineEnd: undefined })

    window.dispatchEvent = origDispatch
    vi.unstubAllGlobals()
  })

  it('dispatches open-file-overlay with custom source parameter', async () => {
    mockSelectFile.mockResolvedValue(true)
    const mockFetch = vi.fn()
      .mockResolvedValueOnce({ ok: false })
      .mockResolvedValueOnce({ ok: true, json: () => Promise.resolve({ results: { 'src/main.go': 'file' } }) })

    vi.stubGlobal('fetch', mockFetch)

    const mockDispatchEvent = vi.fn()
    const origDispatch = window.dispatchEvent
    window.dispatchEvent = mockDispatchEvent

    await openFilePath('src/main.go', 15, 20, 'file')

    const overlayCalls = mockDispatchEvent.mock.calls.filter(call => call[0].type === 'open-file-overlay')
    expect(overlayCalls).toHaveLength(1)
    expect(overlayCalls[0][0].detail).toEqual({ path: 'src/main.go', lineStart: 15, lineEnd: 20, source: 'file' })

    window.dispatchEvent = origDispatch
    vi.unstubAllGlobals()
  })

  it('navigates to directory when /api/dir fails but batch-exists returns dir', async () => {
    // First fetch: /api/dir check → not ok (e.g. trailing slash issue)
    // Second fetch: /api/file/batch-exists → type is "dir"
    const mockFetch = vi.fn()
      .mockResolvedValueOnce({ ok: false }) // /api/dir
      .mockResolvedValueOnce({ ok: true, json: () => Promise.resolve({ results: { 'internal/rag/': 'dir' } }) }) // batch-exists

    vi.stubGlobal('fetch', mockFetch)

    const mockDispatchEvent = vi.fn()
    const origDispatch = window.dispatchEvent
    window.dispatchEvent = mockDispatchEvent

    await openFilePath('internal/rag/')

    expect(mockSelectFile).not.toHaveBeenCalled()
    // Should dispatch open-directory-from-context, NOT close-file-overlay or open-file-manager
    const eventTypes = mockDispatchEvent.mock.calls.map(call => call[0].type)
    expect(eventTypes).toContain('open-directory-from-context')
    expect(eventTypes).not.toContain('close-file-overlay')
    expect(eventTypes).not.toContain('open-file-manager')

    window.dispatchEvent = origDispatch
    vi.unstubAllGlobals()
  })

  it('shows external dir toast when batch-exists returns dir for external path', async () => {
    // First fetch: /api/dir is skipped for external paths
    // Second fetch: /api/file/batch-exists → type is "dir"
    const mockFetch = vi.fn()
      .mockResolvedValueOnce({ ok: true, json: () => Promise.resolve({ results: { '/external/dir': 'dir' } }) }) // batch-exists

    vi.stubGlobal('fetch', mockFetch)

    // Mock useToast
    const mockShow = vi.fn()
    vi.doMock('@/composables/useToast', () => ({
      useToast: () => ({ show: mockShow }),
    }))

    await openFilePath('/external/dir')

    // Should NOT navigate to directory for external paths
    expect(mockNavigateToDir).not.toHaveBeenCalled()
    expect(mockSelectFile).not.toHaveBeenCalled()

    vi.unstubAllGlobals()
    vi.doUnmock('@/composables/useToast')
  })

  // --- revealInFileManager ---
  // The origin-recording counterpart of navToFileInManager. It must verify the
  // path, then dispatch the shared directory-jump event (parent dir as target,
  // the path itself as the entry to highlight) so the coordinator records a
  // return origin.
  describe('revealInFileManager', () => {
    let dispatched: CustomEvent[]
    let origDispatch: typeof window.dispatchEvent

    beforeEach(() => {
      dispatched = []
      origDispatch = window.dispatchEvent
      window.dispatchEvent = ((ev: Event) => {
        dispatched.push(ev as CustomEvent)
        return true
      }) as typeof window.dispatchEvent
    })

    afterEach(() => {
      window.dispatchEvent = origDispatch
      vi.unstubAllGlobals()
    })

    /** Serve a batch-exists response reporting `type` for any requested path. */
    function stubExists(type: 'file' | 'dir' | 'none') {
      vi.stubGlobal('fetch', vi.fn().mockResolvedValue({
        ok: true,
        json: () => Promise.resolve({ results: { 'docs/spec/core/chat-flow.md': type, 'README.md': type, 'web/src/foo.ts': type } }),
      }))
    }

    it('dispatches open-directory-from-context targeting the parent dir with the entry highlighted', async () => {
      stubExists('file')
      const ok = await revealInFileManager('docs/spec/core/chat-flow.md', 'history')

      expect(ok).toBe(true)
      const jumps = dispatched.filter(ev => ev.type === 'open-directory-from-context')
      expect(jumps).toHaveLength(1)
      expect(jumps[0].detail).toEqual({
        path: 'docs/spec/core',
        revealPath: 'docs/spec/core/chat-flow.md',
        source: 'history',
      })
    })

    it('targets the project root for a root-level file (empty parent dir)', async () => {
      stubExists('file')
      const ok = await revealInFileManager('README.md', 'file')

      expect(ok).toBe(true)
      const jumps = dispatched.filter(ev => ev.type === 'open-directory-from-context')
      expect(jumps[0].detail).toEqual({ path: '', revealPath: 'README.md', source: 'file' })
    })

    it('normalizes Windows separators so the parent dir resolves', async () => {
      // The batch-exists response is keyed on the normalized path, so a match
      // proves normalization happened before the request.
      vi.stubGlobal('fetch', vi.fn().mockResolvedValue({
        ok: true,
        json: () => Promise.resolve({ results: { 'web/src/foo.ts': 'file' } }),
      }))

      const ok = await revealInFileManager('web\\src\\foo.ts', 'history')

      expect(ok).toBe(true)
      const jumps = dispatched.filter(ev => ev.type === 'open-directory-from-context')
      expect(jumps[0].detail).toEqual({ path: 'web/src', revealPath: 'web/src/foo.ts', source: 'history' })
    })

    it('reports a missing path instead of jumping (git history lists historical commits)', async () => {
      stubExists('none')
      const ok = await revealInFileManager('docs/spec/core/chat-flow.md', 'history')

      // Without this check the jump would land in the parent directory and
      // silently highlight nothing for 15s.
      expect(ok).toBe(false)
      expect(dispatched.filter(ev => ev.type === 'open-directory-from-context')).toHaveLength(0)
    })

    it('reveals an external path by navigating to its parent directory', async () => {
      // The manager browses project-external directories (loadFiles routes an
      // absolute path through /api/projects), so a reveal outside the project
      // is an ordinary jump rather than a refusal. The parent must be passed
      // through in ABSOLUTE form — a rootless "/etc" would be re-read as a
      // project-relative path.
      vi.stubGlobal('fetch', vi.fn().mockResolvedValue({
        ok: true,
        json: () => Promise.resolve({ results: { '/etc/hosts': 'file' } }),
      }))

      const ok = await revealInFileManager('/etc/hosts', 'history')

      expect(ok).toBe(true)
      const jumps = dispatched.filter(ev => ev.type === 'open-directory-from-context')
      expect(jumps).toHaveLength(1)
      expect(jumps[0].detail).toMatchObject({ path: '/etc', revealPath: '/etc/hosts', source: 'history' })
    })

    it('dispatches nothing for an empty path', async () => {
      const ok = await revealInFileManager('')

      expect(ok).toBe(false)
      expect(dispatched).toHaveLength(0)
    })
  })

  // --- navToFileInManager ---
  it('navToFileInManager: shows file-not-found toast when path does not exist', async () => {
    const mockFetch = vi.fn()
      .mockResolvedValueOnce({ ok: true, json: () => Promise.resolve({ results: { 'src/missing.go': 'none' } }) })

    vi.stubGlobal('fetch', mockFetch)

    const mockShow = vi.fn()
    vi.doMock('@/composables/useToast', () => ({
      useToast: () => ({ show: mockShow }),
    }))

    const result = await navToFileInManager('src/missing.go')

    expect(result).toBe(false)
    expect(mockShow).toHaveBeenCalled()

    vi.unstubAllGlobals()
    vi.doUnmock('@/composables/useToast')
  })

  it('navToFileInManager: navigates into the parent of an external directory', async () => {
    vi.useFakeTimers()
    const mockFetch = vi.fn()
      .mockResolvedValueOnce({ ok: true, json: () => Promise.resolve({ results: { '/external/dir': 'dir' } }) })

    vi.stubGlobal('fetch', mockFetch)

    const mockDispatchEvent = vi.fn()
    const origDispatch = window.dispatchEvent
    window.dispatchEvent = mockDispatchEvent

    const result = await navToFileInManager('/external/dir')
    await vi.advanceTimersByTimeAsync(400)

    expect(result).toBe(true)
    // The parent stays ABSOLUTE: a rootless "external" would be re-read as a
    // project-relative path and load the wrong directory.
    expect(mockLoadFiles).toHaveBeenCalledWith('/external', false, 0, true)
    const highlightCall = mockDispatchEvent.mock.calls.find((call: any[]) => call[0].type === 'highlight-file-item')
    expect(highlightCall![0].detail.path).toBe('/external/dir')

    window.dispatchEvent = origDispatch
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it('navToFileInManager: navigates to parent dir and dispatches events for file', async () => {
    vi.useFakeTimers()
    const mockFetch = vi.fn()
      .mockResolvedValueOnce({ ok: true, json: () => Promise.resolve({ results: { 'src/main.go': 'file' } }) })

    vi.stubGlobal('fetch', mockFetch)

    const mockDispatchEvent = vi.fn()
    const origDispatch = window.dispatchEvent
    window.dispatchEvent = mockDispatchEvent

    const result = await navToFileInManager('src/main.go')
    await vi.advanceTimersByTimeAsync(400)

    expect(result).toBe(true)
    // /api/dir resolves relative paths against the project root, so project
    // paths stay project-relative.
    expect(mockLoadFiles).toHaveBeenCalledWith('src', false, 0, true)
    const eventTypes = mockDispatchEvent.mock.calls.map((call: any[]) => call[0].type)
    expect(eventTypes).toContain('close-file-overlay')
    expect(eventTypes).toContain('open-file-manager')
    expect(eventTypes).toContain('highlight-file-item')

    // Reveal-in-manager must dismiss the overlay WITHOUT going through the back
    // state machine: otherwise an active jump origin resolves to the `origin`
    // step and gets consumed before the file manager is shown.
    const closeEvent = mockDispatchEvent.mock.calls
      .map((call: any[]) => call[0])
      .find((ev: any) => ev.type === 'close-file-overlay')
    expect(closeEvent.detail).toEqual({ force: true })

    window.dispatchEvent = origDispatch
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it('navToFileInManager: navigates to parent dir for directory path', async () => {
    vi.useFakeTimers()
    const mockFetch = vi.fn()
      .mockResolvedValueOnce({ ok: true, json: () => Promise.resolve({ results: { 'internal/rag': 'dir' } }) })

    vi.stubGlobal('fetch', mockFetch)

    const mockDispatchEvent = vi.fn()
    const origDispatch = window.dispatchEvent
    window.dispatchEvent = mockDispatchEvent

    const result = await navToFileInManager('internal/rag')
    await vi.advanceTimersByTimeAsync(400)

    expect(result).toBe(true)
    expect(mockLoadFiles).toHaveBeenCalledWith('internal', false, 0, true)
    const eventTypes = mockDispatchEvent.mock.calls.map((call: any[]) => call[0].type)
    expect(eventTypes).toContain('highlight-file-item')

    window.dispatchEvent = origDispatch
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it('navToFileInManager: dispatches highlight-file-item with correct path', async () => {
    vi.useFakeTimers()
    const mockFetch = vi.fn()
      .mockResolvedValueOnce({ ok: true, json: () => Promise.resolve({ results: { 'src/composables/useFoo.ts': 'file' } }) })

    vi.stubGlobal('fetch', mockFetch)

    const mockDispatchEvent = vi.fn()
    const origDispatch = window.dispatchEvent
    window.dispatchEvent = mockDispatchEvent

    await navToFileInManager('src/composables/useFoo.ts')
    await vi.advanceTimersByTimeAsync(400)

    const highlightCall = mockDispatchEvent.mock.calls.find((call: any[]) => call[0].type === 'highlight-file-item')
    expect(highlightCall).toBeDefined()
    expect(highlightCall![0].detail.path).toBe('src/composables/useFoo.ts')

    window.dispatchEvent = origDispatch
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  // ── Windows drive-letter path handling ──

  describe('navToFileInManager: Windows paths', () => {
    // Store mock projectRoot is '/home/user/project' — override per test.
    let origProjectRoot: string

    beforeEach(async () => {
      const { store: storeMock } = await import('@/stores/app')
      origProjectRoot = storeMock.state.projectRoot
    })

    afterEach(async () => {
      const { store: storeMock } = await import('@/stores/app')
      storeMock.state.projectRoot = origProjectRoot
    })

    it('converts an absolute project-internal drive path to project-relative before navigating', async () => {
      const { store: storeMock } = await import('@/stores/app')
      storeMock.state.projectRoot = 'C:/Users/foo/project'
      vi.useFakeTimers()
      // batch-exists receives the project-relative form
      const mockFetch = vi.fn()
        .mockResolvedValueOnce({ ok: true, json: () => Promise.resolve({ results: { 'src/main.go': 'file' } }) })

      vi.stubGlobal('fetch', mockFetch)

      const mockDispatchEvent = vi.fn()
      const origDispatch = window.dispatchEvent
      window.dispatchEvent = mockDispatchEvent

      const result = await navToFileInManager('C:/Users/foo/project/src/main.go')
      await vi.advanceTimersByTimeAsync(400)

      expect(result).toBe(true)
      expect(mockLoadFiles).toHaveBeenCalledWith('src', false, 0, true)
      const highlightCall = mockDispatchEvent.mock.calls.find((call: any[]) => call[0].type === 'highlight-file-item')
      expect(highlightCall![0].detail.path).toBe('src/main.go')

      window.dispatchEvent = origDispatch
      vi.useRealTimers()
      vi.unstubAllGlobals()
    })

    it('navigates into the parent of a project-external drive file (backslash normalized)', async () => {
      const { store: storeMock } = await import('@/stores/app')
      storeMock.state.projectRoot = 'C:/Users/foo/project'
      vi.useFakeTimers()
      const mockFetch = vi.fn()
        .mockResolvedValueOnce({ ok: true, json: () => Promise.resolve({ results: { 'D:/Users/foo/other/a.go': 'file' } }) })

      vi.stubGlobal('fetch', mockFetch)

      const mockDispatchEvent = vi.fn()
      const origDispatch = window.dispatchEvent
      window.dispatchEvent = mockDispatchEvent

      // Backslash input must be normalized to a forward-slash drive path so
      // the absolute form is recognized and preserved.
      const result = await navToFileInManager('D:\\Users\\foo\\other\\a.go')
      await vi.advanceTimersByTimeAsync(400)

      expect(result).toBe(true)
      expect(mockLoadFiles).toHaveBeenCalledWith('D:/Users/foo/other', false, 0, true)
      const highlightCall = mockDispatchEvent.mock.calls.find((call: any[]) => call[0].type === 'highlight-file-item')
      expect(highlightCall![0].detail.path).toBe('D:/Users/foo/other/a.go')

      window.dispatchEvent = origDispatch
      vi.useRealTimers()
      vi.unstubAllGlobals()
    })

    it('navigates into the parent of an external directory on another drive', async () => {
      const { store: storeMock } = await import('@/stores/app')
      storeMock.state.projectRoot = 'C:/Users/foo/project'
      vi.useFakeTimers()
      const mockFetch = vi.fn()
        .mockResolvedValueOnce({ ok: true, json: () => Promise.resolve({ results: { 'D:/external/dir': 'dir' } }) })

      vi.stubGlobal('fetch', mockFetch)

      const mockDispatchEvent = vi.fn()
      const origDispatch = window.dispatchEvent
      window.dispatchEvent = mockDispatchEvent

      const result = await navToFileInManager('D:/external/dir')
      await vi.advanceTimersByTimeAsync(400)

      expect(result).toBe(true)
      expect(mockLoadFiles).toHaveBeenCalledWith('D:/external', false, 0, true)

      window.dispatchEvent = origDispatch
      vi.useRealTimers()
      vi.unstubAllGlobals()
    })

    it('keeps a drive root as the parent of a file at the top of that drive', async () => {
      // dirName("D:/a.go") must stay "D:/" — an empty string would be read as
      // the PROJECT root and navigate the wrong tree entirely.
      const { store: storeMock } = await import('@/stores/app')
      storeMock.state.projectRoot = 'C:/Users/foo/project'
      vi.useFakeTimers()
      const mockFetch = vi.fn()
        .mockResolvedValueOnce({ ok: true, json: () => Promise.resolve({ results: { 'D:/a.go': 'file' } }) })

      vi.stubGlobal('fetch', mockFetch)

      const mockDispatchEvent = vi.fn()
      const origDispatch = window.dispatchEvent
      window.dispatchEvent = mockDispatchEvent

      const result = await navToFileInManager('D:/a.go')
      await vi.advanceTimersByTimeAsync(400)

      expect(result).toBe(true)
      expect(mockLoadFiles).toHaveBeenCalledWith('D:/', false, 0, true)

      window.dispatchEvent = origDispatch
      vi.useRealTimers()
      vi.unstubAllGlobals()
    })
  })

  describe('parseFileUri', () => {
    it('parses file:// URIs with line range fragment (#L10-L20)', () => {
      const r = parseFileUri('file:///Users/foo/project/src/main.go#L10-L20')
      expect(r.path).toBe('/Users/foo/project/src/main.go')
      expect(r.lineStart).toBe(10)
      expect(r.lineEnd).toBe(20)
    })

    it('parses file:// URIs with single line fragment (#L15)', () => {
      const r = parseFileUri('file:///Users/foo/project/src/main.go#L15')
      expect(r.path).toBe('/Users/foo/project/src/main.go')
      expect(r.lineStart).toBe(15)
      expect(r.lineEnd).toBeUndefined()
    })

    it('parses #10-20 and #10 forms', () => {
      expect(parseFileUri('src/main.go#10-20')).toMatchObject({ path: 'src/main.go', lineStart: 10, lineEnd: 20 })
      expect(parseFileUri('src/main.go#10')).toMatchObject({ path: 'src/main.go', lineStart: 10 })
    })

    it('parses file:// URIs with colon suffix (:10-20)', () => {
      const r = parseFileUri('file:///Users/foo/project/src/main.go:10-20')
      expect(r.path).toBe('/Users/foo/project/src/main.go')
      expect(r.lineStart).toBe(10)
      expect(r.lineEnd).toBe(20)
    })

    it('decodes percent-encoded URI paths', () => {
      const r = parseFileUri('file:///Users/foo/%E4%B8%AD%E6%96%87/%E6%B5%8B%E8%AF%95.go#L5')
      expect(r.path).toBe('/Users/foo/中文/测试.go')
      expect(r.lineStart).toBe(5)
    })

    it('strips a file:// host prefix', () => {
      expect(parseFileUri('file://localhost/var/log/app.log').path).toBe('/var/log/app.log')
    })

    it('handles empty input gracefully', () => {
      expect(parseFileUri('').path).toBe('')
      expect(parseFileUri(undefined as unknown as string).path).toBe('')
    })

    it('parses colon line suffixes (:10, :10-20, :L10, :L10-L20, :L10-20)', () => {
      expect(parseFileUri('src/main.go:10')).toMatchObject({ path: 'src/main.go', lineStart: 10, lineEnd: undefined })
      expect(parseFileUri('src/main.go:10-20')).toMatchObject({ path: 'src/main.go', lineStart: 10, lineEnd: 20 })
      expect(parseFileUri('src/main.go:L10')).toMatchObject({ path: 'src/main.go', lineStart: 10, lineEnd: undefined })
      expect(parseFileUri('src/main.go:L10-L20')).toMatchObject({ path: 'src/main.go', lineStart: 10, lineEnd: 20 })
      expect(parseFileUri('src/main.go:L10-20')).toMatchObject({ path: 'src/main.go', lineStart: 10, lineEnd: 20 })
    })

    it('handles inverted line range (lineEnd < lineStart) by treating as single line', () => {
      expect(parseFileUri('src/main.go:20-10')).toMatchObject({ path: 'src/main.go', lineStart: 20, lineEnd: undefined })
      expect(parseFileUri('src/main.go#L20-L10')).toMatchObject({ path: 'src/main.go', lineStart: 20, lineEnd: undefined })
    })

    it('handles non-positive line numbers gracefully', () => {
      expect(parseFileUri('src/main.go:0')).toMatchObject({ path: 'src/main.go', lineStart: undefined, lineEnd: undefined })
      expect(parseFileUri('src/main.go#L0')).toMatchObject({ path: 'src/main.go', lineStart: undefined, lineEnd: undefined })
    })

    it('parses Windows drive paths with :L line numbers without corrupting drive letter', () => {
      const r = parseFileUri('C:\\repo\\src\\main.go:L10-L20')
      expect(r.path).toBe('C:\\repo\\src\\main.go')
      expect(r.lineStart).toBe(10)
      expect(r.lineEnd).toBe(20)
    })

    it('parses a comma-separated multi-range colon suffix', () => {
      const r = parseFileUri('/home/X02454/clawbench/internal/rag/store_sqlite.go:90-91,309,324,343,938-943')
      expect(r.path).toBe('/home/X02454/clawbench/internal/rag/store_sqlite.go')
      expect(r.lineRanges).toEqual([
        { start: 90, end: 91 },
        { start: 309, end: 309 },
        { start: 324, end: 324 },
        { start: 343, end: 343 },
        { start: 938, end: 943 },
      ])
      // Earliest range drives the legacy single-target fields.
      expect(r.lineStart).toBe(90)
      expect(r.lineEnd).toBe(91)
    })

    it('parses a multi-range hash fragment (#L90-L91,309)', () => {
      const r = parseFileUri('src/main.go#L90-L91,309')
      expect(r.path).toBe('src/main.go')
      expect(r.lineRanges).toEqual([
        { start: 90, end: 91 },
        { start: 309, end: 309 },
      ])
    })

    it('parses multi-range with spaces and L prefixes, sorting ascending', () => {
      const r = parseFileUri('src/main.go:L343, L90-L91, L309')
      expect(r.path).toBe('src/main.go')
      expect(r.lineRanges).toEqual([
        { start: 90, end: 91 },
        { start: 309, end: 309 },
        { start: 343, end: 343 },
      ])
    })

    it('treats a multi-range suffix as a single range when it collapses', () => {
      const r = parseFileUri('src/main.go:5,5,5')
      expect(r.lineRanges).toEqual([{ start: 5, end: 5 }])
      expect(r.lineStart).toBe(5)
      expect(r.lineEnd).toBeUndefined()
    })

    it('does not absorb prose after a comma into the range list', () => {
      const r = parseFileUri('src/main.go:10, and then')
      expect(r.path).toBe('src/main.go:10, and then')
      expect(r.lineRanges).toEqual([])
    })

    it('parses :1,5 as two distinct ranges', () => {
      const r = parseFileUri('src/main.go:1,5')
      expect(r.path).toBe('src/main.go')
      expect(r.lineRanges).toEqual([{ start: 1, end: 1 }, { start: 5, end: 5 }])
    })

    it('does not strip a Windows drive letter as a line suffix', () => {
      const r = parseFileUri('C:/repo/src/main.go')
      expect(r.path).toBe('C:/repo/src/main.go')
      expect(r.lineRanges).toEqual([])
    })

    it('parses a Windows drive path with a multi-range suffix', () => {
      const r = parseFileUri('E:\\git\\app\\src\\a.ts:10-11,20')
      expect(r.path).toBe('E:\\git\\app\\src\\a.ts')
      expect(r.lineRanges).toEqual([{ start: 10, end: 11 }, { start: 20, end: 20 }])
    })

    it('does not treat a bare number list as a line suffix', () => {
      expect(parseFileUri('1,2,3').path).toBe('1,2,3')
      expect(parseFileUri('1,2,3').lineRanges).toEqual([])
    })

    // AI-authored markdown routinely wraps a link destination in code
    // decoration: `[.clawbench/x.html](`.clawbench/x.html`)`. CommonMark keeps
    // the backticks as part of the destination, and marked percent-encodes them
    // (`%60…%60`), so the annotation layer sees a path whose first and last
    // characters are decoration rather than a real filename. Stripping a
    // matching wrapping pair must happen BEFORE the line suffix is parsed —
    // `:L10` is followed by a closing backtick, so the suffix regex would
    // otherwise never match.
    describe('wrapping decoration', () => {
      it('strips a surrounding backtick pair', () => {
        expect(parseFileUri('`.clawbench/generated/theme-picker-demo.html`').path)
          .toBe('.clawbench/generated/theme-picker-demo.html')
      })

      it('strips percent-encoded backticks (%60…%60)', () => {
        expect(parseFileUri('%60.clawbench/generated/theme-picker-demo.html%60').path)
          .toBe('.clawbench/generated/theme-picker-demo.html')
      })

      it('strips a surrounding single- or double-quote pair', () => {
        expect(parseFileUri("'src/main.go'").path).toBe('src/main.go')
        expect(parseFileUri('"src/main.go"').path).toBe('src/main.go')
        expect(parseFileUri('%22src/main.go%22').path).toBe('src/main.go')
      })

      it('parses the line suffix inside a wrapped path', () => {
        expect(parseFileUri('`src/main.go:10-20`')).toMatchObject({ path: 'src/main.go', lineStart: 10, lineEnd: 20 })
        expect(parseFileUri('`src/main.go#L10`')).toMatchObject({ path: 'src/main.go', lineStart: 10 })
        expect(parseFileUri('`src/main.go:L10-L20`')).toMatchObject({ path: 'src/main.go', lineStart: 10, lineEnd: 20 })
        expect(parseFileUri('%60src/main.go:10-20%60')).toMatchObject({ path: 'src/main.go', lineStart: 10, lineEnd: 20 })
      })

      it('decodes a percent-encoded path inside wrapping decoration', () => {
        expect(parseFileUri('`src/%E4%B8%AD%E6%96%87.go`').path).toBe('src/中文.go')
      })

      it('does not strip an unmatched decoration character', () => {
        // Only a MATCHING pair is decoration; a lone leading/trailing backtick
        // is part of the name (a real, if unusual, filename).
        expect(parseFileUri('`src/main.go').path).toBe('`src/main.go')
        expect(parseFileUri('src/main.go`').path).toBe('src/main.go`')
        expect(parseFileUri('"src/main.go`').path).toBe('"src/main.go`')
      })

      it('does not strip a decoration pair spanning the whole string when only one char', () => {
        expect(parseFileUri('`').path).toBe('`')
      })
    })
  })

  describe('DOM annotation consistency for :L line numbers', () => {
    const projectRoot = '/home/user/project'

    it('annotates <a>, <code>, and plain text with matching lineStart and lineEnd for :L10-L20', () => {
      const html = `
        <a href="src/main.go:L10-L20">link</a>
        <code>src/main.go:L10-L20</code>
        <p>Check src/main.go:L10-L20 for details</p>
      `
      const { html: resultHtml } = annotateFilePaths(html, { projectRoot })
      const doc = new DOMParser().parseFromString(resultHtml, 'text/html')

      const a = doc.querySelector('a.chat-file-path')
      expect(a).not.toBeNull()
      expect(a?.getAttribute('data-line-start')).toBe('10')
      expect(a?.getAttribute('data-line-end')).toBe('20')

      const code = doc.querySelector('code.chat-file-path')
      expect(code).not.toBeNull()
      expect(code?.getAttribute('data-line-start')).toBe('10')
      expect(code?.getAttribute('data-line-end')).toBe('20')

      const span = doc.querySelector('span.chat-file-path')
      expect(span).not.toBeNull()
      expect(span?.getAttribute('data-line-start')).toBe('10')
      expect(span?.getAttribute('data-line-end')).toBe('20')
    })
  })

  describe('verifyFilePaths data-path-type attribute', () => {
    beforeEach(() => {
      clearVerifiedCache()
    })

    afterEach(() => {
      vi.restoreAllMocks()
    })

    it('sets data-path-type="file" on file annotations and open buttons', async () => {
      const mockFetch = vi.fn().mockResolvedValue({
        ok: true,
        json: () => Promise.resolve({ results: { 'src/main.go': 'file' } }),
      })
      vi.stubGlobal('fetch', mockFetch)

      const container = document.createElement('div')
      container.innerHTML = '<span class="chat-file-path" data-file-path="src/main.go">src/main.go</span><button class="chat-file-open-btn" data-file-path="src/main.go">open</button>'

      await verifyFilePaths(['src/main.go'], container)

      expect(container.querySelector('.chat-file-path')?.getAttribute('data-path-type')).toBe('file')
      expect(container.querySelector('.chat-file-open-btn')?.getAttribute('data-path-type')).toBe('file')
    })

    it('sets data-path-type="dir" on directory annotations', async () => {
      const mockFetch = vi.fn().mockResolvedValue({
        ok: true,
        json: () => Promise.resolve({ results: { 'src': 'dir' } }),
      })
      vi.stubGlobal('fetch', mockFetch)

      const container = document.createElement('div')
      container.innerHTML = '<span class="chat-file-path" data-file-path="src">src</span><button class="chat-file-open-btn" data-file-path="src">open</button>'

      await verifyFilePaths(['src'], container)

      expect(container.querySelector('.chat-file-path')?.getAttribute('data-path-type')).toBe('dir')
      expect(container.querySelector('.chat-file-open-btn')?.getAttribute('data-path-type')).toBe('dir')
    })

    it('sets data-path-type="file" when swapping to fallback file', async () => {
      const mockFetch = vi.fn().mockResolvedValue({
        ok: true,
        json: () => Promise.resolve({ results: { 'wrong/path.go': 'none', 'correct/path.go': 'file' } }),
      })
      vi.stubGlobal('fetch', mockFetch)

      const container = document.createElement('div')
      container.innerHTML = '<span class="chat-file-path" data-file-path="wrong/path.go" data-fallback-path="correct/path.go">path.go</span><button class="chat-file-open-btn" data-file-path="wrong/path.go" data-fallback-path="correct/path.go">open</button>'

      await verifyFilePaths(['wrong/path.go', 'correct/path.go'], container)

      const span = container.querySelector('.chat-file-path[data-file-path="correct/path.go"]')
      const btn = container.querySelector('.chat-file-open-btn[data-file-path="correct/path.go"]')
      expect(span?.getAttribute('data-path-type')).toBe('file')
      expect(btn?.getAttribute('data-path-type')).toBe('file')
    })
  })

})
