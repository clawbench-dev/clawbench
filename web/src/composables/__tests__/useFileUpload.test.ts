import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { useFileUpload } from '@/composables/useFileUpload'
import { useChatContext } from '@/composables/useChatContext'
import { useUploadConflict, _resetUploadConflict } from '@/composables/useUploadConflict'

// Mock dependencies
const mockToastShow = vi.fn()
vi.mock('@/composables/useToast.ts', () => ({
  useToast: () => ({
    show: mockToastShow,
  }),
}))

vi.mock('@/composables/useLocale', () => ({
  gt: (key: string, params?: Record<string, any>) => params ? `${key}:${JSON.stringify(params)}` : key,
}))

vi.mock('@/stores/app.ts', () => ({
  store: {
    state: {
      uploadMaxFiles: 5,
      uploadMaxSizeMB: 2,
    },
  },
}))

// ── XMLHttpRequest mock ──
// We intercept XMLHttpRequest so tests can simulate responses.
// The mock XHR auto-resolves on send() based on a configurable handler.
let xhrSendHandler: ((xhr: any, formData: FormData) => void) | null = null

function setupXHRMock() {
  const OrigXHR = globalThis.XMLHttpRequest

  // @ts-expect-error mock
  globalThis.XMLHttpRequest = function () {
    const xhr = {
      open: vi.fn(),
      send: vi.fn((formData: FormData) => {
        // Auto-fire response using handler
        if (xhrSendHandler) {
          xhrSendHandler(xhr, formData)
        }
      }),
      abort: vi.fn(() => {
        if (xhr.onabort) xhr.onabort()
      }),
      timeout: 0,
      upload: { onprogress: null as ((e: any) => void) | null },
      onload: null as (() => void) | null,
      onerror: null as (() => void) | null,
      ontimeout: null as (() => void) | null,
      onabort: null as (() => void) | null,
      responseText: '',
      status: 200,
    }
    return xhr
  }

  return () => {
    globalThis.XMLHttpRequest = OrigXHR
  }
}

// Helper: simulate a successful XHR response
function respondSuccess(xhr: any, path: string) {
  xhr.responseText = JSON.stringify({ ok: true, path })
  if (xhr.onload) xhr.onload()
}

// Helper: simulate a failed XHR response
function respondError(xhr: any, error: string) {
  xhr.responseText = JSON.stringify({ ok: false, error })
  if (xhr.onload) xhr.onload()
}

// Helper: simulate a network error
function triggerNetworkError(xhr: any) {
  if (xhr.onerror) xhr.onerror()
}

// Helper: simulate a timeout
function triggerTimeout(xhr: any) {
  if (xhr.ontimeout) xhr.ontimeout()
}

// Helper: create a fake File object
function makeFile(name: string, size = 100, type = 'text/plain') {
  return { name, size, type } as File
}

// Helper: create a fake File that belongs to a picked folder (has webkitRelativePath)
function makeDirFile(name: string, relPath: string, size = 100) {
  return { name, size, type: 'text/plain', webkitRelativePath: relPath } as unknown as File
}

// ── Fake FileSystemEntry helpers (folder drops) ──
function makeFileEntry(fullPath: string, content = 'x') {
  const name = fullPath.split('/').pop() || 'file'
  return {
    isFile: true,
    isDirectory: false,
    name,
    fullPath,
    file: (cb: (f: File) => void) => cb(new File([content], name, { type: 'text/plain' })),
  }
}

function makeDirEntry(name: string, fullPath: string, children: any[]) {
  let done = false
  return {
    isFile: false,
    isDirectory: true,
    name,
    fullPath,
    createReader: () => ({
      readEntries: (cb: (e: any[]) => void) => {
        if (done) { cb([]); return }
        done = true
        cb(children)
      },
    }),
  }
}

function dropEventWith(entries: any[]) {
  return {
    dataTransfer: {
      items: entries.map((e) => ({ webkitGetAsEntry: () => e })),
      files: [] as any[],
    },
  }
}

describe('useFileUpload', () => {
  let teardownXHR: () => void
  const originalFetch = globalThis.fetch

  beforeEach(() => {
    vi.clearAllMocks()
    xhrSendHandler = null
    teardownXHR = setupXHRMock()
    // Directory uploads preflight name collisions against the server. The
    // default stub answers "no conflicts" so the historical tests (which never
    // cared about collisions) keep exercising the upload itself.
    globalThis.fetch = vi.fn(async () => ({
      ok: true,
      json: async () => ({ ok: true, conflicts: [] }),
    })) as unknown as typeof fetch
    // Clear global attachedFiles from useChatContext singleton
    useChatContext().clearAll()
    // Clear module-level pendingFiles singleton
    useFileUpload().clearPendingFiles()
    _resetUploadConflict()
  })

  afterEach(() => {
    teardownXHR()
    globalThis.fetch = originalFetch
    vi.useRealTimers()
  })

  describe('initial state', () => {
    it('exposes all expected refs and functions', () => {
      const upload = useFileUpload()
      expect(upload.pendingFiles).toBeDefined()
      expect(upload.attachedFiles).toBeDefined()
      expect(upload.dirUploading).toBeDefined()
      expect(upload.dirUploadProgress).toBeDefined()
      expect(upload.dirUploadTotal).toBeDefined()
      expect(upload.dirUploadDone).toBeDefined()
      expect(typeof upload.handleFileSelect).toBe('function')
      expect(typeof upload.handleFileDrop).toBe('function')
      expect(typeof upload.uploadAndAttach).toBe('function')
      expect(typeof upload.handleFileSelectToDir).toBe('function')
      expect(typeof upload.handleFileDropToDir).toBe('function')
      expect(typeof upload.handleFolderSelect).toBe('function')
      expect(typeof upload.handleFileDropToDirStructured).toBe('function')
      expect(typeof upload.cancelDirUpload).toBe('function')
      expect(typeof upload.removeFile).toBe('function')
      expect(typeof upload.addAttachedFile).toBe('function')
      expect(typeof upload.removeAttachedFile).toBe('function')
      expect(typeof upload.cleanupPreviewUrls).toBe('function')
      expect(typeof upload.clearPendingFiles).toBe('function')
      expect(typeof upload.uploadFilesToDir).toBe('function')
    })

    it('starts with empty state', () => {
      const upload = useFileUpload()
      expect(upload.dirUploading.value).toBe(false)
      expect(upload.dirUploadProgress.value).toBe(0)
      expect(upload.dirUploadTotal.value).toBe(0)
      expect(upload.dirUploadDone.value).toBe(0)
      expect(upload.pendingFiles.value).toHaveLength(0)
      expect(upload.attachedFiles.value).toHaveLength(0)
    })
  })

  describe('attachedFiles', () => {
    it('addAttachedFile adds a file entry', () => {
      const upload = useFileUpload()
      upload.addAttachedFile('/some/path.txt')
      expect(upload.attachedFiles.value.some(f => f.path === '/some/path.txt')).toBe(true)
    })

    it('addAttachedFile does not add duplicates', () => {
      const upload = useFileUpload()
      upload.addAttachedFile('/some/path.txt')
      upload.addAttachedFile('/some/path.txt')
      expect(upload.attachedFiles.value).toHaveLength(1)
    })

    it('addAttachedFile ignores empty string', () => {
      const upload = useFileUpload()
      upload.addAttachedFile('')
      expect(upload.attachedFiles.value).toHaveLength(0)
    })

    it('removeAttachedFile removes by index', () => {
      const upload = useFileUpload()
      upload.addAttachedFile('/a.txt')
      upload.addAttachedFile('/b.txt')
      upload.removeAttachedFile(0)
      expect(upload.attachedFiles.value).toHaveLength(1)
      expect(upload.attachedFiles.value[0].path).toBe('/b.txt')
    })
  })

  describe('pendingFiles', () => {
    it('clearPendingFiles empties the array', () => {
      const upload = useFileUpload()
      upload.pendingFiles.value.push({ path: '', previewUrl: null, isImage: false, uploading: false, progress: 0, size: 0 })
      expect(upload.pendingFiles.value).toHaveLength(1)
      upload.clearPendingFiles()
      expect(upload.pendingFiles.value).toHaveLength(0)
    })

    it('removeFile removes by index', () => {
      const upload = useFileUpload()
      upload.pendingFiles.value.push({ path: 'a', previewUrl: null, isImage: false, uploading: false, progress: 0, size: 0 })
      upload.pendingFiles.value.push({ path: 'b', previewUrl: null, isImage: false, uploading: false, progress: 0, size: 0 })
      upload.removeFile(0)
      expect(upload.pendingFiles.value).toHaveLength(1)
      expect(upload.pendingFiles.value[0].path).toBe('b')
    })
  })

  describe('removePendingByPath', () => {
    it('removes the completed mirror entry for a path', () => {
      const upload = useFileUpload()
      upload.pendingFiles.value.push({ path: '.clawbench/uploads/a.png', previewUrl: null, isImage: true, uploading: false, progress: 100, size: 10 })
      upload.removePendingByPath('.clawbench/uploads/a.png')
      expect(upload.pendingFiles.value).toHaveLength(0)
    })

    it('leaves other paths untouched', () => {
      const upload = useFileUpload()
      upload.pendingFiles.value.push({ path: '/a.txt', previewUrl: null, isImage: false, uploading: false, progress: 100, size: 0 })
      upload.pendingFiles.value.push({ path: '/b.txt', previewUrl: null, isImage: false, uploading: false, progress: 100, size: 0 })
      upload.removePendingByPath('/a.txt')
      expect(upload.pendingFiles.value).toHaveLength(1)
      expect(upload.pendingFiles.value[0].path).toBe('/b.txt')
    })

    it('does not remove an in-flight upload (cancelled via removeFile instead)', () => {
      const upload = useFileUpload()
      upload.pendingFiles.value.push({ path: '/busy.txt', previewUrl: null, isImage: false, uploading: true, progress: 30, size: 0 })
      upload.removePendingByPath('/busy.txt')
      expect(upload.pendingFiles.value).toHaveLength(1)
    })

    it('ignores empty path and revokes the preview URL', () => {
      if (!URL.revokeObjectURL) URL.revokeObjectURL = vi.fn()
      const revokeSpy = vi.spyOn(URL, 'revokeObjectURL')
      const upload = useFileUpload()
      upload.pendingFiles.value.push({ path: '/img.png', previewUrl: 'blob:img', isImage: true, uploading: false, progress: 100, size: 10 })
      upload.removePendingByPath('')
      expect(upload.pendingFiles.value).toHaveLength(1)
      upload.removePendingByPath('/img.png')
      expect(upload.pendingFiles.value).toHaveLength(0)
      expect(revokeSpy).toHaveBeenCalledWith('blob:img')
      revokeSpy.mockRestore()
    })
  })

  describe('leaveInputDraft', () => {
    it('snapshots staged input under the leaving session and clears the live refs', () => {
      // The project switch uses this: the staged refs are module-level and
      // survive the keyed subtree rebuild, so they must be cleared here or the
      // previous project's quote reappears in the new project's input box.
      const upload = useFileUpload()
      const ctx = useChatContext()
      ctx.addStagedQuote({ text: 'q', filePath: '/a.ts', language: 'ts', startLine: 1, endLine: 1 }, '')
      ctx.addAttachedFile('/attached.txt')

      upload.leaveInputDraft('sess-1')

      expect(ctx.stagedQuotes.value).toHaveLength(0)
      expect(ctx.attachedFiles.value).toHaveLength(0)

      // ...and the snapshot is restorable when the user returns to that session.
      ctx.restoreAttachments('sess-1')
      expect(ctx.stagedQuotes.value).toHaveLength(1)
      expect(ctx.attachedFiles.value.map(f => f.path)).toEqual(['/attached.txt'])
    })

    it('folds a finished pending upload into the snapshot and drops the blob', () => {
      // A completed upload holds a server path but its preview URL is a blob
      // owned by the project being left behind. Keep the path, revoke the blob.
      if (!URL.revokeObjectURL) URL.revokeObjectURL = vi.fn()
      const revokeSpy = vi.spyOn(URL, 'revokeObjectURL')
      const upload = useFileUpload()
      const ctx = useChatContext()
      upload.pendingFiles.value.push({ path: '.clawbench/uploads/done.png', previewUrl: 'blob:done', isImage: true, uploading: false, progress: 100, size: 10 })

      upload.leaveInputDraft('sess-2')

      expect(upload.pendingFiles.value).toHaveLength(0)
      expect(revokeSpy).toHaveBeenCalledWith('blob:done')
      ctx.restoreAttachments('sess-2')
      expect(ctx.attachedFiles.value.map(f => f.path)).toEqual(['.clawbench/uploads/done.png'])
      revokeSpy.mockRestore()
    })

    it('cancels an in-flight upload instead of snapshotting it', () => {
      // An uploading entry has no server path yet and was targeted at the
      // project being left, so it must be dropped rather than carried over.
      // Give it a REAL path: with an empty path the `f.path` clause alone would
      // exclude it and the `!f.uploading` clause under test would never run
      // (a tautological test — mutation-verified).
      const upload = useFileUpload()
      const ctx = useChatContext()
      upload.pendingFiles.value.push({ path: '.clawbench/uploads/live.png', previewUrl: null, isImage: false, uploading: true, progress: 40, size: 10 })

      upload.leaveInputDraft('sess-3')

      expect(upload.pendingFiles.value).toHaveLength(0)
      ctx.restoreAttachments('sess-3')
      expect(ctx.attachedFiles.value).toHaveLength(0)
    })

    it('clears the live refs even when the session id is empty', () => {
      // The very first project switch can run before identity resolves. The
      // leak must still be fixed (clear), even though there is nowhere to
      // snapshot to.
      const upload = useFileUpload()
      const ctx = useChatContext()
      ctx.addStagedQuote({ text: 'q', filePath: '/a.ts', language: 'ts', startLine: 1, endLine: 1 }, '')

      upload.leaveInputDraft('')

      expect(ctx.stagedQuotes.value).toHaveLength(0)
    })
  })

  describe('chat upload (no dir)', () => {
    it('successful upload adds to pendingFiles and updates entry', async () => {
      xhrSendHandler = (xhr) => respondSuccess(xhr, '.clawbench/uploads/test.txt')

      const upload = useFileUpload()
      await upload.handleFileDrop([makeFile('test.txt')])

      expect(upload.pendingFiles.value).toHaveLength(1)
      expect(upload.pendingFiles.value[0].uploading).toBe(false)
      expect(upload.pendingFiles.value[0].progress).toBe(100)
      expect(upload.pendingFiles.value[0].path).toBe('.clawbench/uploads/test.txt')
    })

    it('failed upload removes entry and shows toast', async () => {
      xhrSendHandler = (xhr) => respondError(xhr, 'FileTooLarge')

      const upload = useFileUpload()
      await upload.handleFileDrop([makeFile('bad.txt')])

      expect(upload.pendingFiles.value).toHaveLength(0)
      expect(mockToastShow).toHaveBeenCalled()
    })

    it('network error removes entry and shows toast after the retries are spent', async () => {
      vi.useFakeTimers()
      xhrSendHandler = (xhr) => triggerNetworkError(xhr)

      const upload = useFileUpload()
      const pending = upload.handleFileDrop([makeFile('neterr.txt')])
      await vi.advanceTimersByTimeAsync(5000)
      await pending
      vi.useRealTimers()

      expect(upload.pendingFiles.value).toHaveLength(0)
      expect(mockToastShow).toHaveBeenCalled()
    })

    it('timeout removes entry and shows toast after the retries are spent', async () => {
      vi.useFakeTimers()
      xhrSendHandler = (xhr) => triggerTimeout(xhr)

      const upload = useFileUpload()
      const pending = upload.handleFileDrop([makeFile('timeout.txt')])
      await vi.advanceTimersByTimeAsync(5000)
      await pending
      vi.useRealTimers()

      expect(upload.pendingFiles.value).toHaveLength(0)
      expect(mockToastShow).toHaveBeenCalled()
    })

    it('invalid JSON response removes entry and shows toast after the retries are spent', async () => {
      vi.useFakeTimers()
      xhrSendHandler = (xhr) => {
        xhr.responseText = 'not valid json'
        if (xhr.onload) xhr.onload()
      }

      const upload = useFileUpload()
      const pending = upload.handleFileDrop([makeFile('parseerr.txt')])
      await vi.advanceTimersByTimeAsync(5000)
      await pending
      vi.useRealTimers()

      expect(upload.pendingFiles.value).toHaveLength(0)
      expect(mockToastShow).toHaveBeenCalled()
    })

    it('retries a fully-sent upload whose response is not JSON and succeeds', async () => {
      // The reported failure: the bar reached 100% and then the answer was a
      // proxy error page / truncated body. The file is still in memory, so a
      // resend is the whole fix.
      vi.useFakeTimers()
      let attempts = 0
      xhrSendHandler = (xhr) => {
        attempts += 1
        xhr.upload.onprogress?.({ loaded: 100, total: 100, lengthComputable: true })
        if (attempts === 1) {
          xhr.responseText = '<html>502 Bad Gateway</html>'
          if (xhr.onload) xhr.onload()
          return
        }
        respondSuccess(xhr, '.clawbench/uploads/retry.txt')
      }

      const upload = useFileUpload()
      const pending = upload.handleFileDrop([makeFile('retry.txt')])
      await vi.advanceTimersByTimeAsync(5000)
      const paths = await pending
      vi.useRealTimers()

      expect(attempts).toBe(2)
      expect(paths).toEqual(['.clawbench/uploads/retry.txt'])
      expect(upload.pendingFiles.value).toHaveLength(1)
      expect(upload.pendingFiles.value[0].uploading).toBe(false)
      expect(upload.pendingFiles.value[0].path).toBe('.clawbench/uploads/retry.txt')
    })

    it('does not retry a business error answered by the server', async () => {
      // {ok:false} is a definitive answer (too large / forbidden / no file):
      // resending the same bytes can only produce the same answer.
      let attempts = 0
      xhrSendHandler = (xhr) => { attempts += 1; respondError(xhr, 'FileTooLarge') }

      const upload = useFileUpload()
      await upload.handleFileDrop([makeFile('bad.txt')])

      expect(attempts).toBe(1)
      expect(upload.pendingFiles.value).toHaveLength(0)
    })

    it('stops retrying when the batch is terminated during the backoff', async () => {
      vi.useFakeTimers()
      let attempts = 0
      xhrSendHandler = (xhr) => { attempts += 1; triggerNetworkError(xhr) }

      const upload = useFileUpload()
      const pending = upload.handleFileDrop([makeFile('cancel.txt')])
      expect(attempts).toBe(1)

      upload.cancelChatUpload()
      await vi.advanceTimersByTimeAsync(5000)
      await pending
      vi.useRealTimers()

      expect(attempts).toBe(1)
      expect(upload.pendingFiles.value).toHaveLength(0)
    })

    it('does not resurrect a cancelled batch when a new batch starts during the backoff', async () => {
      // The retry backoff keeps the old batch's promise alive across macro
      // tasks. A new batch resets the shared "cancelled" flag, so without a
      // per-batch token the old batch would resume and upload the files the
      // user just terminated.
      vi.useFakeTimers()
      const attempted: string[] = []
      xhrSendHandler = (xhr, formData) => {
        // Real File objects: a plain object is stringified by FormData.append.
        attempted.push((formData.get('file') as File).name)
        triggerNetworkError(xhr)
      }
      const realFile = (name: string) => new File(['x'], name, { type: 'text/plain' })

      const upload = useFileUpload()
      const first = upload.handleFileDrop([realFile('a.txt'), realFile('b.txt')])
      expect(attempted).toEqual(['a.txt'])

      upload.cancelChatUpload()
      // The user retries with a different file straight away.
      const second = upload.handleFileDrop([realFile('c.txt')])
      await vi.advanceTimersByTimeAsync(5000)
      await Promise.all([first, second])
      vi.useRealTimers()

      // a.txt was attempted once (then cancelled), b.txt never started, and
      // only the new batch retried.
      expect(attempted.filter(n => n === 'a.txt')).toHaveLength(1)
      expect(attempted).not.toContain('b.txt')
      expect(attempted.filter(n => n === 'c.txt')).toHaveLength(3)
    })

    it('sends FormData with file via XHR POST', async () => {
      let capturedFormData: FormData | null = null
      xhrSendHandler = (xhr, formData) => {
        capturedFormData = formData
        respondSuccess(xhr, '.clawbench/uploads/test.txt')
      }

      const upload = useFileUpload()
      await upload.handleFileDrop([makeFile('test.txt')])

      expect(capturedFormData).toBeTruthy()
      expect(capturedFormData!.get('file')).toBeTruthy()
      // No 'dir' field for chat upload
      expect(capturedFormData!.get('dir')).toBeNull()
    })
  })

  describe('dir upload', () => {
    it('successful dir upload updates progress refs', async () => {
      // Hold the transfer open so the "during upload" state can be observed:
      // the collision preflight makes the upload start asynchronously, and an
      // auto-responding handler would finish before the assertion runs.
      let pendingXhr: any = null
      xhrSendHandler = (xhr) => { pendingXhr = xhr }

      const upload = useFileUpload()
      const promise = upload.handleFileDropToDir([makeFile('file.txt')], '/some/dir')

      // Dir upload should not add to pendingFiles
      expect(upload.pendingFiles.value).toHaveLength(0)
      await vi.waitFor(() => expect(upload.dirUploading.value).toBe(true))
      expect(upload.dirUploadTotal.value).toBe(1)
      expect(upload.dirUploadDone.value).toBe(0)

      respondSuccess(pendingXhr, 'some/dir/file.txt')
      await promise

      expect(upload.dirUploadDone.value).toBe(1)
      expect(upload.dirUploading.value).toBe(false)
      expect(upload.dirUploadProgress.value).toBe(0)
    })

    it('dir upload with XHR error completes cycle', async () => {
      vi.useFakeTimers()
      xhrSendHandler = (xhr) => triggerNetworkError(xhr)

      const upload = useFileUpload()
      const pending = upload.handleFileDropToDir([makeFile('err.txt')], '/dir')
      await vi.advanceTimersByTimeAsync(5000)
      await pending
      vi.useRealTimers()

      expect(upload.dirUploading.value).toBe(false)
      expect(upload.dirUploadDone.value).toBe(1)
    })

    it('reports one aggregated failure per file even after retries', async () => {
      // The retries must exhaust first (3 sends) and then produce exactly one
      // summary toast carrying the last attempt's reason.
      vi.useFakeTimers()
      let sends = 0
      xhrSendHandler = (xhr) => { sends += 1; triggerNetworkError(xhr) }

      const upload = useFileUpload()
      const pending = upload.handleFileDropToDir([makeFile('err.txt')], '/dir')
      await vi.advanceTimersByTimeAsync(5000)
      await pending
      vi.useRealTimers()

      expect(sends).toBe(3)
      const failures = mockToastShow.mock.calls
        .filter((call: unknown[]) => typeof call[0] === 'string' && (call[0] as string).startsWith('upload.failed'))
      expect(failures).toHaveLength(1)
      expect(failures[0][0]).toBe('upload.failed:{"error":"upload.networkError"}')
    })

    it('a superseded dir batch does not tear down the new batch progress bar', async () => {
      // Batch A is cancelled mid-backoff and batch B starts. When A finally
      // settles it must not hide B's bar, clear B's cancel handle, or pop A's
      // own summary toast.
      vi.useFakeTimers()
      let sends = 0
      let pendingB: any = null
      xhrSendHandler = (xhr) => {
        sends += 1
        if (sends === 1) triggerNetworkError(xhr)
        else pendingB = xhr
      }

      const upload = useFileUpload()
      const first = upload.handleFileDropToDir([makeFile('a.txt')], '/dir')
      // The collision preflight is async, so the first request starts a tick later.
      await vi.advanceTimersByTimeAsync(0)
      expect(sends).toBe(1)

      upload.cancelDirUpload()
      const second = upload.handleFileDropToDir([makeFile('b.txt')], '/dir')
      await vi.advanceTimersByTimeAsync(0)
      expect(upload.dirUploading.value).toBe(true)

      // A's retry timer expires while B is still transferring.
      await vi.advanceTimersByTimeAsync(2000)
      expect(sends).toBe(2)
      expect(upload.dirUploading.value).toBe(true)

      respondSuccess(pendingB, 'dir/b.txt')
      await second
      await first
      vi.useRealTimers()

      expect(upload.dirUploading.value).toBe(false)
      expect(mockToastShow).toHaveBeenCalledWith(
        expect.stringContaining('upload.completed'),
        expect.any(Object),
      )
    })

    it('sends FormData with dir field for dir upload', async () => {
      let capturedFormData: FormData | null = null
      xhrSendHandler = (xhr, formData) => {
        capturedFormData = formData
        respondSuccess(xhr, 'my/dir/a.txt')
      }

      const upload = useFileUpload()
      await upload.handleFileSelectToDir(
        { target: { files: [makeFile('a.txt')], value: '' } } as any,
        '/my/dir'
      )

      expect(capturedFormData).toBeTruthy()
      expect(capturedFormData!.get('dir')).toBe('/my/dir')
      expect(capturedFormData!.get('file')).toBeTruthy()
    })

    it('dir upload progress tracking with progress event', async () => {
      xhrSendHandler = (xhr) => {
        // Simulate upload progress
        if (xhr.upload.onprogress) {
          xhr.upload.onprogress({ lengthComputable: true, loaded: 50, total: 100 })
        }
        respondSuccess(xhr, 'dir/f.txt')
      }

      const upload = useFileUpload()
      await upload.handleFileDropToDir([makeFile('f.txt')], '/dir')

      // After completion, progress is reset to 0
      expect(upload.dirUploadProgress.value).toBe(0)
      expect(upload.dirUploadDone.value).toBe(1)
    })

    it('batch progress never goes backwards across file boundaries', async () => {
      // Regression: each file's own 0-100 was written straight into the batch
      // ref, so a 3-file upload produced [50,100,50,100,50,100] — the bar
      // restarted at every file and read as "stuck / jumping back".
      const samples: number[] = []

      xhrSendHandler = (xhr) => {
        const emit = (loaded: number, total: number) =>
          xhr.upload.onprogress?.({ lengthComputable: true, loaded, total })
        emit(50, 100)
        emit(100, 100)
        respondSuccess(xhr, 'dir/f.txt')
      }

      const upload = useFileUpload()
      // 'sync' so every assignment is captured, not just the settled value.
      const { watch } = await import('vue')
      const stop = watch(upload.dirUploadProgress, (v) => samples.push(v), { flush: 'sync' })

      const files = [makeFile('a.txt', 100), makeFile('b.txt', 100), makeFile('c.txt', 100)]
      await upload.handleFileDropToDir(files, '/dir')
      stop()

      // Drop the terminal reset (finishDirUpload zeroes the ref to hide the
      // bar); the samples before it are the visible sequence.
      const visible = samples.filter((v, i) => !(i === samples.length - 1 && v === 0))

      // Monotonically non-decreasing: no restart at any file boundary.
      for (let i = 1; i < visible.length; i++) {
        expect(visible[i], `progress went backwards: ${JSON.stringify(samples)}`)
          .toBeGreaterThanOrEqual(visible[i - 1])
      }
      // It advances across the batch and reaches 100% before finishing.
      expect(Math.max(...visible)).toBe(100)
      expect(upload.dirUploadProgress.value).toBe(0) // reset on finish
    })

    it('weights progress by bytes, not by file count', async () => {
      // Two files of 100 and 300 bytes. Completing the small one must move the
      // bar by 25% (100/400), not by 50% as a per-file count would.
      const samples: number[] = []
      let n = 0

      xhrSendHandler = (xhr) => {
        n++
        const size = n === 1 ? 100 : 300
        xhr.upload.onprogress?.({ lengthComputable: true, loaded: size, total: size })
        respondSuccess(xhr, 'dir/f.bin')
      }

      const upload = useFileUpload()
      const { watch } = await import('vue')
      const stop = watch(upload.dirUploadProgress, (v) => samples.push(v), { flush: 'sync' })

      await upload.handleFileDropToDir(
        [makeFile('small.bin', 100), makeFile('big.bin', 300)], '/dir'
      )
      stop()

      expect(samples).toContain(25)
      expect(Math.max(...samples)).toBe(100)
    })

    it('reports the batch transfer rate and resets it when the batch ends', async () => {
      vi.useFakeTimers()
      vi.setSystemTime(0)
      const samples: number[] = []

      xhrSendHandler = (xhr) => {
        vi.setSystemTime(1000)
        xhr.upload.onprogress?.({ lengthComputable: true, loaded: 100, total: 1000 })
        vi.setSystemTime(2000)
        xhr.upload.onprogress?.({ lengthComputable: true, loaded: 150, total: 1000 })
        vi.setSystemTime(5000)
        xhr.upload.onprogress?.({ lengthComputable: true, loaded: 250, total: 1000 })
        respondSuccess(xhr, 'dir/f.bin')
      }

      const upload = useFileUpload()
      const { watch } = await import('vue')
      const stop = watch(upload.dirUploadSpeed, (v) => samples.push(v), { flush: 'sync' })

      try {
        await upload.handleFileDropToDir([makeFile('f.bin', 1000)], '/dir')
      } finally {
        stop()
        vi.useRealTimers()
      }

      // 100 B over 1 s, then the windowed average over 2 s and 4 s. A meter
      // that used only the last event (50 B/s) or a lifetime average would
      // produce different numbers.
      expect(samples.slice(0, 3)).toEqual([100, 75, 37.5])
      // The bar is hidden after the batch, so the rate must reset with it.
      expect(upload.dirUploadSpeed.value).toBe(0)
    })

    it('multiple files in dir upload', async () => {
      let callCount = 0
      xhrSendHandler = (xhr) => {
        callCount++
        respondSuccess(xhr, `dir/file${callCount}.txt`)
      }

      const upload = useFileUpload()
      await upload.handleFileDropToDir([makeFile('a.txt'), makeFile('b.txt')], '/dir')

      expect(upload.dirUploadTotal.value).toBe(2)
      expect(upload.dirUploadDone.value).toBe(2)
      expect(upload.dirUploading.value).toBe(false)
    })

    it('all-failed dir upload shows a single error toast, not a false success', async () => {
      xhrSendHandler = (xhr) => respondError(xhr, 'DirectoryNotFound')

      const upload = useFileUpload()
      await upload.handleFileDropToDir([makeFile('a.txt'), makeFile('b.txt')], '/dir')

      // Failed dir uploads must never report a green success.
      const completedCalls = mockToastShow.mock.calls.filter(
        (call: any[]) => typeof call[0] === 'string' && call[0].includes('upload.completed')
      )
      expect(completedCalls).toHaveLength(0)
      // The final aggregate toast is upload.failed and carries the backend reason.
      expect(mockToastShow).toHaveBeenCalledWith(
        expect.stringContaining('upload.failed'),
        expect.objectContaining({ type: 'warning' }),
      )
      const failedCall = mockToastShow.mock.calls.find((call: any[]) => typeof call[0] === 'string' && call[0].includes('upload.failed'))
      expect(failedCall![0]).toContain('DirectoryNotFound')
      // Per-file errors are not toasted individually — only the summary shows.
      expect(mockToastShow).toHaveBeenCalledTimes(1)
    })

    it('partial dir upload shows a partial toast with ok/failed counts', async () => {
      let callIndex = 0
      xhrSendHandler = (xhr) => {
        callIndex++
        if (callIndex === 1) {
          respondSuccess(xhr, 'dir/ok.txt')
        } else {
          respondError(xhr, 'AccessDenied')
        }
      }

      const upload = useFileUpload()
      await upload.handleFileDropToDir([makeFile('ok.txt'), makeFile('bad.txt')], '/dir')

      expect(mockToastShow).toHaveBeenCalledWith(
        expect.stringContaining('upload.partial'),
        expect.objectContaining({ type: 'warning' }),
      )
      const partialCall = mockToastShow.mock.calls.find((call: any[]) => typeof call[0] === 'string' && call[0].includes('upload.partial'))
      // Mock gt renders params as JSON: {ok:1,failed:1,error:...}
      expect(partialCall![0]).toContain('"ok":1')
      expect(partialCall![0]).toContain('"failed":1')
      expect(partialCall![0]).toContain('AccessDenied')
    })
  })

  describe('uploadFiles — file too large', () => {
    it('skips file larger than max and shows toast', async () => {
      // max size is 2MB, create a 3MB file
      const upload = useFileUpload()
      await upload.handleFileDropToDir([makeFile('big.txt', 3 * 1024 * 1024)], '/dir')

      expect(mockToastShow).toHaveBeenCalledWith(
        expect.stringContaining('upload.fileTooLarge'),
        expect.any(Object)
      )
      // Upload cycle should complete (1 file skipped)
      expect(upload.dirUploadDone.value).toBe(1)
      expect(upload.dirUploading.value).toBe(false)
    })
  })

  describe('uploadFiles — max files reached', () => {
    it('shows toast when no remaining slots', async () => {
      const upload = useFileUpload()
      // Pre-fill pendingFiles to max (5)
      for (let i = 0; i < 5; i++) {
        upload.pendingFiles.value.push({ path: `f${i}.txt`, previewUrl: null, isImage: false, uploading: false, progress: 0, size: 0 })
      }

      await upload.handleFileDrop([makeFile('extra.txt')])

      expect(mockToastShow).toHaveBeenCalledWith(
        expect.stringContaining('upload.maxFiles'),
        expect.any(Object)
      )
    })

    it('truncates file list when too many and shows warning', async () => {
      xhrSendHandler = (xhr) => respondSuccess(xhr, '.clawbench/uploads/f.txt')

      const upload = useFileUpload()
      const files = Array.from({ length: 8 }, (_, i) => makeFile(`file${i}.txt`))

      await upload.handleFileDrop(files)

      // Should have shown too-many-files warning
      const tooManyCalls = mockToastShow.mock.calls.some(
        (call: any[]) => typeof call[0] === 'string' && call[0].includes('upload.tooManyFiles')
      )
      expect(tooManyCalls).toBe(true)
    })
  })

  describe('handleFileSelectToDir', () => {
    it('does nothing when no files selected', async () => {
      const upload = useFileUpload()
      const mockEvent = { target: { files: [], value: 'fake' } }
      await upload.handleFileSelectToDir(mockEvent as any, '/some/dir')
      expect(upload.dirUploading.value).toBe(false)
    })

    it('resets the input value after selection', async () => {
      const upload = useFileUpload()
      const mockEvent = { target: { files: [], value: 'fake' } }
      await upload.handleFileSelectToDir(mockEvent as any, '/some/dir')
      expect(mockEvent.target.value).toBe('')
    })
  })

  describe('handleFileDropToDir', () => {
    it('does nothing when empty file list', async () => {
      const upload = useFileUpload()
      await upload.handleFileDropToDir([], '/some/dir')
      expect(upload.dirUploading.value).toBe(false)
    })
  })

  describe('directory upload (preserve structure)', () => {
    it('handleFolderSelect sends relpath derived from webkitRelativePath', async () => {
      let capturedFormData: FormData | null = null
      xhrSendHandler = (xhr, formData) => {
        capturedFormData = formData
        respondSuccess(xhr, 'dir/src/utils/helper.ts')
      }

      const upload = useFileUpload()
      await upload.handleFolderSelect(
        { target: { files: [makeDirFile('helper.ts', 'src/utils/helper.ts')], value: 'fake' } } as any,
        '/dir'
      )

      expect(capturedFormData).toBeTruthy()
      expect(capturedFormData!.get('dir')).toBe('/dir')
      // relpath preserves the top-level folder + nested structure
      expect(capturedFormData!.get('relpath')).toBe('src/utils')
      expect(capturedFormData!.get('file')).toBeTruthy()
    })

    it('handleFolderSelect resets input value', async () => {
      xhrSendHandler = (xhr) => respondSuccess(xhr, 'dir/f.txt')
      const upload = useFileUpload()
      const ev = { target: { files: [makeDirFile('f.txt', 'top/f.txt')], value: 'fake' } }
      await upload.handleFolderSelect(ev as any, '/dir')
      expect(ev.target.value).toBe('')
    })

    it('handleFileDropToDirStructured sends relpath when dropping a folder', async () => {
      let capturedFormData: FormData | null = null
      xhrSendHandler = (xhr, formData) => {
        capturedFormData = formData
        respondSuccess(xhr, 'dir/proj/Makefile')
      }

      const upload = useFileUpload()
      await upload.handleFileDropToDirStructured([makeDirFile('Makefile', 'proj/Makefile')], '/dir')

      expect(capturedFormData!.get('relpath')).toBe('proj')
    })

    it('handleFileDropToDirStructured omits relpath for loose file drops', async () => {
      let capturedFormData: FormData | null = null
      xhrSendHandler = (xhr, formData) => {
        capturedFormData = formData
        respondSuccess(xhr, 'dir/loose.txt')
      }

      const upload = useFileUpload()
      await upload.handleFileDropToDirStructured([makeFile('loose.txt')], '/dir')

      expect(capturedFormData!.get('relpath')).toBeNull()
    })

    it('handleFileDropToDirStructured does nothing when empty', async () => {
      const upload = useFileUpload()
      await upload.handleFileDropToDirStructured([], '/dir')
      expect(upload.dirUploading.value).toBe(false)
    })
  })

  describe('handleFileSelect', () => {
    it('does nothing when no files', async () => {
      const upload = useFileUpload()
      const mockEvent = { target: { files: [], value: 'x' } }
      await upload.handleFileSelect(mockEvent as any)
    })

    it('resets input value', async () => {
      const upload = useFileUpload()
      const mockEvent = { target: { files: [], value: 'x' } }
      await upload.handleFileSelect(mockEvent as any)
      expect(mockEvent.target.value).toBe('')
    })

    it('returns the server paths of successfully uploaded files, in order', async () => {
      // The chat picker uses this return value to auto-select what was just
      // uploaded — so it must carry the server-assigned path, not a boolean.
      let n = 0
      xhrSendHandler = (xhr) => respondSuccess(xhr, `.clawbench/uploads/f${n++}.png`)

      const upload = useFileUpload()
      const ev = { target: { files: [makeFile('a.png'), makeFile('b.png')], value: 'x' } }
      const paths = await upload.handleFileSelect(ev as any)

      expect(paths).toEqual([
        '.clawbench/uploads/f0.png',
        '.clawbench/uploads/f1.png',
      ])
    })

    it('omits failed uploads from the returned paths', async () => {
      let n = 0
      xhrSendHandler = (xhr) => {
        n++
        if (n === 1) respondSuccess(xhr, '.clawbench/uploads/ok.png')
        else respondError(xhr, 'UploadFailed')
      }

      const upload = useFileUpload()
      const ev = { target: { files: [makeFile('ok.png'), makeFile('bad.png')], value: 'x' } }
      const paths = await upload.handleFileSelect(ev as any)

      expect(paths).toEqual(['.clawbench/uploads/ok.png'])
    })

    it('reports each file through onFileUploaded as it lands, before the batch resolves', async () => {
      // The attachment drawer commits an upload the instant it finishes: the
      // input bar's in-flight card for it unmounts right then, so waiting for
      // the whole batch would leave the file attached to nothing (issue #629).
      // This pins the per-file signal and, crucially, that it arrives while the
      // second transfer is still running.
      let calls = 0
      let finishSecond: (() => void) | null = null
      xhrSendHandler = (xhr) => {
        calls++
        if (calls === 1) {
          respondSuccess(xhr, '.clawbench/uploads/a.png')
          return
        }
        // Second file: hold the response until the test releases it.
        finishSecond = () => respondSuccess(xhr, '.clawbench/uploads/b.png')
      }

      const upload = useFileUpload()
      const seen: string[] = []
      const done = upload.handleFileSelect(
        { target: { files: [makeFile('a.png'), makeFile('b.png')], value: 'x' } } as any,
        (p) => seen.push(p),
      )

      await vi.waitFor(() => { expect(finishSecond).not.toBeNull() })
      // The first file is already reported while the second is in flight.
      expect(seen).toEqual(['.clawbench/uploads/a.png'])

      finishSecond!()
      expect(await done).toEqual(['.clawbench/uploads/a.png', '.clawbench/uploads/b.png'])
      expect(seen).toEqual(['.clawbench/uploads/a.png', '.clawbench/uploads/b.png'])
    })

    it('does not report a failed file through onFileUploaded', async () => {
      let n = 0
      xhrSendHandler = (xhr) => {
        n++
        if (n === 1) respondSuccess(xhr, '.clawbench/uploads/ok.png')
        else respondError(xhr, 'UploadFailed')
      }

      const upload = useFileUpload()
      const seen: string[] = []
      await upload.handleFileSelect(
        { target: { files: [makeFile('ok.png'), makeFile('bad.png')], value: 'x' } } as any,
        (p) => seen.push(p),
      )
      expect(seen).toEqual(['.clawbench/uploads/ok.png'])
    })

    it('returns an empty array when the picker is cancelled (no files)', async () => {
      const upload = useFileUpload()
      const ev = { target: { files: [], value: 'x' } }
      expect(await upload.handleFileSelect(ev as any)).toEqual([])
    })

    it('reads the picked count BEFORE clearing the input (ordering contract)', async () => {
      // The real hazard: clearing `input.value` empties the FileList, so any
      // read after that reports 0 — and the attachment drawer would then never
      // close after a real pick. The drawer gets its count from
      // readPickedCount, which the caller must invoke before handing the event
      // over; this pins the order INSIDE handleFileSelect so a refactor there
      // (an `await` before the clear, or moving the clear into uploadFiles)
      // cannot invalidate that.
      const order: string[] = []
      const files = [makeFile('a.png')]
      const target: Record<string, unknown> = {}
      Object.defineProperty(target, 'files', {
        configurable: true,
        get() {
          order.push('read-files')
          return files
        },
      })
      let stored = 'x'
      Object.defineProperty(target, 'value', {
        configurable: true,
        get: () => stored,
        set: (v: string) => {
          order.push('clear-value')
          stored = v
        },
      })
      xhrSendHandler = (xhr) => respondSuccess(xhr, '.clawbench/uploads/a.png')

      const upload = useFileUpload()
      await upload.handleFileSelect({ target } as any)

      expect(order[0]).toBe('read-files')
      expect(order).toContain('clear-value')
      expect(order.indexOf('read-files')).toBeLessThan(order.indexOf('clear-value'))
    })
  })

  describe('readPickedCount', () => {
    it('reports the FileList length without touching the input', () => {
      // Exported so the picker's "should I close?" answer does not depend on
      // statement order in another module. Reading must not clear anything:
      // handleFileSelect still needs the files.
      const upload = useFileUpload()
      const files = [makeFile('a.png'), makeFile('b.png')]
      const target = { files, value: 'kept' }

      expect(upload.readPickedCount({ target } as any)).toBe(2)
      expect(target.value).toBe('kept')
      expect(target.files).toBe(files)
    })

    it('returns 0 for a cancelled picker and for a missing target', () => {
      const upload = useFileUpload()
      expect(upload.readPickedCount({ target: { files: [], value: '' } } as any)).toBe(0)
      expect(upload.readPickedCount({} as any)).toBe(0)
      // `files` can be null on a cleared input.
      expect(upload.readPickedCount({ target: { files: null } } as any)).toBe(0)
    })
  })

  describe('handleFileDrop', () => {
    it('does nothing when empty', async () => {
      const upload = useFileUpload()
      await upload.handleFileDrop([])
    })
  })

  describe('cancelChatUpload (batch terminate)', () => {
    it('aborts the in-flight transfer, clears rows and returns finished paths', async () => {
      let xhrInstance: any
      let calls = 0
      xhrSendHandler = (xhr) => {
        calls++
        xhrInstance = xhr
        // First file completes immediately; second stays in flight.
        if (calls === 1) respondSuccess(xhr, '.clawbench/uploads/a.png')
      }

      const upload = useFileUpload()
      const p = upload.handleFileDrop([makeFile('a.png'), makeFile('b.png')])
      await vi.waitFor(() => { expect(upload.pendingFiles.value.some(f => f.uploading)).toBe(true) })

      const finished = upload.cancelChatUpload()

      expect(finished).toEqual(['.clawbench/uploads/a.png'])
      expect(xhrInstance.abort).toHaveBeenCalled()
      // No in-flight row is left behind at its last percentage.
      expect(upload.pendingFiles.value.filter(f => f.uploading)).toHaveLength(0)

      // The loop stops: the second file is never sent.
      await p
      expect(upload.pendingFiles.value.some(f => f.path === '.clawbench/uploads/b.png')).toBe(false)
    })

    it('abandons the batch still in flight when a new one starts', async () => {
      // Two picks can overlap: the drawer stays open and its upload entry is
      // still tappable while the first batch runs. The first loop holds the OLD
      // token, so replacing the module-level one left it uploading files the
      // user had already replaced — with no handle left for terminate/cancel,
      // which only know the current token.
      let firstXhr: any = null
      let sends = 0
      xhrSendHandler = (xhr) => {
        sends++
        if (sends === 1) { firstXhr = xhr; return } // hold the first batch
        respondSuccess(xhr, '.clawbench/uploads/second.png')
      }

      const upload = useFileUpload()
      const first = upload.handleFileDrop([makeFile('a.png')])
      await vi.waitFor(() => { expect(sends).toBe(1) })

      const second = upload.handleFileDrop([makeFile('b.png')])
      await vi.waitFor(() => { expect(sends).toBe(2) })
      await second

      // The superseded transfer is aborted rather than left running…
      expect(firstXhr.abort).toHaveBeenCalled()
      // …and its row is gone instead of hanging at its last percentage.
      expect(upload.pendingFiles.value.filter(f => f.uploading)).toHaveLength(0)
      await first
      expect(upload.pendingFiles.value.some(f => f.path === '.clawbench/uploads/a.png')).toBe(false)
    })

    it('stops a queued batch before the next file starts', async () => {
      // The real FormData is not introspectable in this mock, so count sends
      // by call order: only the first file should ever be sent.
      let sends = 0
      xhrSendHandler = () => { sends++ }

      const upload = useFileUpload()
      const p = upload.handleFileDrop([makeFile('a.txt'), makeFile('b.txt'), makeFile('c.txt')])
      await vi.waitFor(() => { expect(sends).toBeGreaterThan(0) })

      upload.cancelChatUpload()
      await p

      expect(sends).toBe(1)
    })

    it('is a no-op when nothing is uploading', () => {
      const upload = useFileUpload()
      expect(upload.cancelChatUpload()).toEqual([])
      expect(upload.pendingFiles.value).toHaveLength(0)
    })

    it('a fresh batch clears the previous cancellation flag', async () => {
      xhrSendHandler = (xhr) => respondSuccess(xhr, '.clawbench/uploads/ok.txt')

      const upload = useFileUpload()
      upload.cancelChatUpload()
      expect(upload.chatUploadCancelled.value).toBe(true)

      // Starting a new upload resets the flag so it is not inherited.
      const paths = await upload.handleFileDrop([makeFile('ok.txt')])
      expect(upload.chatUploadCancelled.value).toBe(false)
      expect(paths).toEqual(['.clawbench/uploads/ok.txt'])
    })

    it('a file whose success lands after termination is not reported as finished', async () => {
      let xhrInstance: any
      xhrSendHandler = (xhr) => { xhrInstance = xhr }

      const upload = useFileUpload()
      const p = upload.handleFileDrop([makeFile('late.txt')])
      await vi.waitFor(() => { expect(upload.pendingFiles.value.some(f => f.uploading)).toBe(true) })

      upload.cancelChatUpload()
      // Server response arrives after the user terminated.
      respondSuccess(xhrInstance, '.clawbench/uploads/late.txt')
      const paths = await p

      expect(paths).toEqual([])
      expect(upload.pendingFiles.value).toHaveLength(0)
    })
  })

  describe('terminateChatUploadBatch (shared by drawer + input strip)', () => {
    it('cancels the batch AND detaches the files it had already finished', async () => {
      // The whole point of having ONE implementation: "terminate = clear
      // everything". Both entry points (the drawer's banner and the input
      // strip's pill) must detach the completed files, not just stop the queue.
      let calls = 0
      xhrSendHandler = (xhr) => {
        calls++
        // First file completes; second stays in flight.
        if (calls === 1) respondSuccess(xhr, '.clawbench/uploads/done-a.png')
      }

      const upload = useFileUpload()
      // An attachment from before this batch must survive.
      upload.addAttachedFile('src/main.ts')

      const p = upload.handleFileDrop([makeFile('a.png'), makeFile('b.png')])
      await vi.waitFor(() => {
        expect(upload.pendingFiles.value.some(f => f.uploading)).toBe(true)
      })

      // Mirror the real flow: the completed file is attached as it lands.
      upload.addAttachedFile('.clawbench/uploads/done-a.png')

      const detached = upload.terminateChatUploadBatch()

      expect(detached).toEqual(['.clawbench/uploads/done-a.png'])
      expect(upload.attachedFiles.value.map(f => f.path)).toEqual(['src/main.ts'])
      expect(upload.chatUploadCancelled.value).toBe(true)
      await p
    })

    it('leaves attachments that were never in this batch alone', async () => {
      // A finished path that is NOT attached (auto-attach was off) must not
      // remove some unrelated card.
      let calls = 0
      xhrSendHandler = (xhr) => {
        calls++
        if (calls === 1) respondSuccess(xhr, '.clawbench/uploads/never-attached.png')
      }

      const upload = useFileUpload()
      upload.addAttachedFile('src/other.ts')

      const p = upload.handleFileDrop([makeFile('a.png'), makeFile('b.png')])
      await vi.waitFor(() => {
        expect(upload.pendingFiles.value.some(f => f.uploading)).toBe(true)
      })

      expect(upload.terminateChatUploadBatch()).toEqual([])
      expect(upload.attachedFiles.value.map(f => f.path)).toEqual(['src/other.ts'])
      await p
    })

    it('sets the cancellation flag so the sequential loop stops', () => {
      const upload = useFileUpload()
      upload.terminateChatUploadBatch()
      expect(upload.chatUploadCancelled.value).toBe(true)
    })
  })

  describe('cleanupPreviewUrls', () => {
    it('revokes all preview URLs', () => {
      // Ensure revokeObjectURL exists in jsdom (may not be available in all environments)
      if (!URL.revokeObjectURL) {
        URL.revokeObjectURL = vi.fn()
      }
      const revokeSpy = vi.spyOn(URL, 'revokeObjectURL')
      const upload = useFileUpload()
      upload.pendingFiles.value.push(
        { path: 'a', previewUrl: 'blob:a', isImage: true, uploading: false, progress: 0, size: 100 },
        { path: 'b', previewUrl: null, isImage: false, uploading: false, progress: 0, size: 200 },
        { path: 'c', previewUrl: 'blob:c', isImage: true, uploading: false, progress: 0, size: 300 },
      )
      upload.cleanupPreviewUrls()
      expect(revokeSpy).toHaveBeenCalledTimes(2)
      revokeSpy.mockRestore()
    })
  })

  describe('uploadAndAttach', () => {
    it('does nothing when empty', async () => {
      const upload = useFileUpload()
      await upload.uploadAndAttach([])
      expect(upload.pendingFiles.value).toHaveLength(0)
      expect(upload.attachedFiles.value).toHaveLength(0)
    })

    it('uploads and auto-attaches each file on success', async () => {
      xhrSendHandler = (xhr) => respondSuccess(xhr, '.clawbench/uploads/test.txt')

      const upload = useFileUpload()
      await upload.uploadAndAttach([makeFile('test.txt')])

      expect(upload.pendingFiles.value).toHaveLength(1)
      expect(upload.pendingFiles.value[0].path).toBe('.clawbench/uploads/test.txt')
      expect(upload.pendingFiles.value[0].uploading).toBe(false)
      expect(upload.attachedFiles.value).toHaveLength(1)
      expect(upload.attachedFiles.value[0].path).toBe('.clawbench/uploads/test.txt')
    })

    it('removing the attached card clears the pending mirror used by sendMessage', async () => {
      // Regression: sendMessage builds its upload payload from
      // pendingFiles.filter(f => f.path). A drag-drop upload populates BOTH
      // stores; clicking X removed only the attached card, so the message was
      // still sent with the removed file. removePendingByPath closes the gap.
      xhrSendHandler = (xhr) => respondSuccess(xhr, '.clawbench/uploads/photo.png')

      const upload = useFileUpload()
      await upload.uploadAndAttach([makeFile('photo.png')])

      expect(upload.attachedFiles.value).toHaveLength(1)
      // sendMessage's source still holds it before removal
      expect(upload.pendingFiles.value.filter(f => f.path)).toHaveLength(1)

      // Simulate handleRemoveAttachedEntry: detach + clear the pending mirror
      upload.removeAttachedFile(0)
      upload.removePendingByPath('.clawbench/uploads/photo.png')

      expect(upload.attachedFiles.value).toHaveLength(0)
      // sendMessage's source is now empty → nothing is sent
      expect(upload.pendingFiles.value.filter(f => f.path)).toHaveLength(0)
    })

    it('does not auto-attach on upload failure', async () => {
      xhrSendHandler = (xhr) => respondError(xhr, 'UploadFailed')

      const upload = useFileUpload()
      await upload.uploadAndAttach([makeFile('fail.txt')])

      // Failed entries are removed from pendingFiles
      expect(upload.pendingFiles.value).toHaveLength(0)
      expect(upload.attachedFiles.value).toHaveLength(0)
    })

    it('aborts a removed upload and ignores a late success response', async () => {
      let xhrInstance: any
      xhrSendHandler = (xhr) => { xhrInstance = xhr }

      const upload = useFileUpload()
      const uploadPromise = upload.uploadAndAttach([makeFile('cancel.txt')])

      expect(upload.pendingFiles.value).toHaveLength(1)
      upload.removeFile(0)
      respondSuccess(xhrInstance, '.clawbench/uploads/cancel.txt')
      await uploadPromise

      expect(xhrInstance.abort).toHaveBeenCalledTimes(1)
      expect(upload.pendingFiles.value).toHaveLength(0)
      expect(upload.attachedFiles.value).toHaveLength(0)
    })

    it('aborts outstanding uploads when pending files are cleared', async () => {
      let xhrInstance: any
      xhrSendHandler = (xhr) => { xhrInstance = xhr }

      const upload = useFileUpload()
      const uploadPromise = upload.uploadAndAttach([makeFile('first.txt'), makeFile('second.txt')])

      upload.clearPendingFiles()
      respondSuccess(xhrInstance, '.clawbench/uploads/first.txt')
      await uploadPromise

      expect(xhrInstance.abort).toHaveBeenCalledTimes(1)
      expect(upload.pendingFiles.value).toHaveLength(0)
      expect(upload.attachedFiles.value).toHaveLength(0)
    })

    it('handles multiple files with mixed success', async () => {
      let callIndex = 0
      xhrSendHandler = (xhr) => {
        callIndex++
        if (callIndex === 1) {
          respondSuccess(xhr, '.clawbench/uploads/ok.txt')
        } else {
          respondError(xhr, 'Failed')
        }
      }

      const upload = useFileUpload()
      await upload.uploadAndAttach([makeFile('ok.txt'), makeFile('fail.txt')])

      // One succeeded, one failed
      expect(upload.pendingFiles.value).toHaveLength(1)
      expect(upload.pendingFiles.value[0].path).toBe('.clawbench/uploads/ok.txt')
      expect(upload.attachedFiles.value).toHaveLength(1)
      expect(upload.attachedFiles.value[0].path).toBe('.clawbench/uploads/ok.txt')
    })

    it('shows toast when max files reached', async () => {
      const upload = useFileUpload()
      // Pre-fill pendingFiles to max (5)
      for (let i = 0; i < 5; i++) {
        upload.pendingFiles.value.push({ path: `f${i}.txt`, previewUrl: null, isImage: false, uploading: false, progress: 0, size: 0 })
      }

      await upload.uploadAndAttach([makeFile('extra.txt')])

      expect(mockToastShow).toHaveBeenCalledWith(
        expect.stringContaining('upload.maxFiles'),
        expect.any(Object)
      )
    })

    it('skips oversized files and shows toast', async () => {
      const upload = useFileUpload()
      // max size is 2MB
      await upload.uploadAndAttach([makeFile('big.txt', 3 * 1024 * 1024)])

      expect(mockToastShow).toHaveBeenCalledWith(
        expect.stringContaining('upload.fileTooLarge'),
        expect.any(Object)
      )
      expect(upload.pendingFiles.value).toHaveLength(0)
      expect(upload.attachedFiles.value).toHaveLength(0)
    })
  })

  describe('expanded folder drop (webkitGetAsEntry traversal)', () => {
    it('uploads each folder file with its relPath', async () => {
      const captured: FormData[] = []
      xhrSendHandler = (xhr, formData) => {
        captured.push(formData)
        respondSuccess(xhr, 'dir/proj/src/a.ts')
      }
      const root = makeDirEntry('proj', '/proj', [makeFileEntry('/proj/src/a.ts', 'A')])
      const upload = useFileUpload()
      await upload.handleFolderDropExpanded(dropEventWith([root]) as any, '/dir')

      expect(captured).toHaveLength(1)
      expect(captured[0].get('dir')).toBe('/dir')
      expect(captured[0].get('relpath')).toBe('proj/src')
      expect(upload.dirUploading.value).toBe(false)
    })

    it('creates empty directories via /api/dir/create', async () => {
      const fetchMock = vi.fn().mockResolvedValue({ ok: true })
      vi.stubGlobal('fetch', fetchMock)

      xhrSendHandler = (xhr) => respondSuccess(xhr, 'dir/proj/main.go')
      const root = makeDirEntry('proj', '/proj', [
        makeDirEntry('empty', '/proj/empty', []),
        makeFileEntry('/proj/main.go', 'M'),
      ])
      const upload = useFileUpload()
      await upload.handleFolderDropExpanded(dropEventWith([root]) as any, '/dir')

      const createCalls = fetchMock.mock.calls.filter((c: any[]) => String(c[0]).includes('/api/dir/create'))
      expect(createCalls.length).toBe(1)
      const body = JSON.parse(createCalls[0][1].body)
      expect(body.path).toBe('/dir')
      expect(body.name).toBe('proj/empty')
      // 1 file + 1 empty dir
      expect(upload.dirUploadDone.value).toBe(2)
      expect(upload.dirUploadTotal.value).toBe(2)
      expect(upload.dirUploading.value).toBe(false)
      vi.unstubAllGlobals()
    })

    it('does nothing when the drop has no files or directories', async () => {
      const upload = useFileUpload()
      upload.dirUploadDone.value = 0
      upload.dirUploadTotal.value = 0
      await upload.handleFolderDropExpanded({ dataTransfer: { items: [], files: [] } } as any, '/dir')
      expect(upload.dirUploading.value).toBe(false)
      expect(upload.dirUploadDone.value).toBe(0)
      expect(upload.dirUploadTotal.value).toBe(0)
    })

    it('cancels an in-progress folder upload and shows cancelled toast', async () => {
      let xhrInstance: any
      xhrSendHandler = (xhr) => { xhrInstance = xhr } // never respond → upload stays in-flight
      const root = makeDirEntry('proj', '/proj', [makeFileEntry('/proj/a.ts', 'A')])
      const upload = useFileUpload()
      const p = upload.handleFolderDropExpanded(dropEventWith([root]) as any, '/dir')
      await vi.waitFor(() => { expect(upload.dirUploading.value).toBe(true) })
      upload.cancelDirUpload()
      await p
      expect(xhrInstance.abort).toHaveBeenCalled()
      expect(upload.dirUploading.value).toBe(false)
      expect(mockToastShow).toHaveBeenCalledWith(
        expect.stringContaining('upload.cancelled'),
        expect.any(Object),
      )
    })

    it('shows completed toast when folder upload finishes', async () => {
      xhrSendHandler = (xhr) => respondSuccess(xhr, 'dir/proj/a.ts')
      const root = makeDirEntry('proj', '/proj', [makeFileEntry('/proj/a.ts', 'A')])
      const upload = useFileUpload()
      await upload.handleFolderDropExpanded(dropEventWith([root]) as any, '/dir')
      expect(upload.dirUploadDone.value).toBe(1)
      expect(mockToastShow).toHaveBeenCalledWith(
        expect.stringContaining('upload.completed'),
        expect.any(Object),
      )
    })
  })

  describe('downloadDirAsTree (File System Access API)', () => {
    const originalPicker = (globalThis as any).showDirectoryPicker

    function fakeBody(bytes: number[]) {
      let idx = 0
      return {
        getReader: () => ({
          read: async () => {
            if (idx >= bytes.length) return { done: true, value: undefined }
            const value = new Uint8Array(bytes.slice(idx, idx + 2))
            idx += 2
            return { done: false, value }
          },
        }),
      }
    }

    function fakeRootHandle() {
      const dirs = new Map<string, any>()
      const files = new Map<string, any>()
      const handle: any = {
        dirs,
        files,
        getDirectoryHandle: async (name: string, opts?: any) => {
          if (!dirs.has(name)) {
            if (!opts?.create) throw new Error('not found')
            dirs.set(name, fakeRootHandle())
          }
          return dirs.get(name)
        },
        getFileHandle: async (name: string, opts?: any) => {
          if (!files.has(name)) {
            if (!opts?.create) throw new Error('not found')
            files.set(name, { writes: [], createWritable: async () => ({ write: async () => {}, close: async () => {} }) })
          }
          return files.get(name)
        },
      }
      return handle
    }

    afterEach(() => {
      if (originalPicker) (globalThis as any).showDirectoryPicker = originalPicker
      vi.unstubAllGlobals()
    })

    it('downloads each file under its relative subdirectory', async () => {
      const root = fakeRootHandle()
      ;(globalThis as any).showDirectoryPicker = vi.fn().mockResolvedValue(root)

      const fetchMock = vi.fn().mockImplementation((url: string) => {
        if (url.includes('/api/file/list-tree')) {
          return Promise.resolve({
            ok: true,
            json: async () => ({ files: [{ rel: 'a.txt', size: 4 }, { rel: 'sub/b.txt', size: 4 }] }),
          })
        }
        if (url.includes('/api/fs/raw/')) {
          return Promise.resolve({ ok: true, body: fakeBody([1, 2, 3, 4]) })
        }
        return Promise.resolve({ ok: false })
      })
      vi.stubGlobal('fetch', fetchMock)

      const upload = useFileUpload()
      await upload.downloadDirAsTree('src')

      expect(root.files.has('a.txt')).toBe(true)
      expect(root.dirs.has('sub')).toBe(true)
      expect(root.dirs.get('sub').files.has('b.txt')).toBe(true)
      expect(upload.dirUploading.value).toBe(false)
      expect(upload.dirUploadTotal.value).toBe(2)
      expect(upload.dirUploadDone.value).toBe(2)
    })

    it('tree download progress is monotonic across files', async () => {
      // Same defect as the upload path: each file's own percentage was written
      // into the batch ref, so the bar restarted at every file.
      const root = fakeRootHandle()
      ;(globalThis as any).showDirectoryPicker = vi.fn().mockResolvedValue(root)

      const fetchMock = vi.fn().mockImplementation((url: string) => {
        if (url.includes('/api/file/list-tree')) {
          return Promise.resolve({
            ok: true,
            json: async () => ({
              files: [
                { rel: 'a.txt', size: 4 },
                { rel: 'b.txt', size: 4 },
                { rel: 'c.txt', size: 4 },
              ],
            }),
          })
        }
        if (url.includes('/api/fs/raw/')) {
          return Promise.resolve({ ok: true, body: fakeBody([1, 2, 3, 4]) })
        }
        return Promise.resolve({ ok: false })
      })
      vi.stubGlobal('fetch', fetchMock)

      const samples: number[] = []
      const upload = useFileUpload()
      const { watch } = await import('vue')
      const stop = watch(upload.dirUploadProgress, (v) => samples.push(v), { flush: 'sync' })

      await upload.downloadDirAsTree('src')
      stop()

      const visible = samples.filter((v, i) => !(i === samples.length - 1 && v === 0))
      for (let i = 1; i < visible.length; i++) {
        expect(visible[i], `progress went backwards: ${JSON.stringify(samples)}`)
          .toBeGreaterThanOrEqual(visible[i - 1])
      }
      expect(Math.max(...visible)).toBe(100)
    })

    it('shows an error and does nothing when showDirectoryPicker is unavailable', async () => {
      ;(globalThis as any).showDirectoryPicker = undefined
      const upload = useFileUpload()
      await upload.downloadDirAsTree('src')
      expect(upload.dirUploading.value).toBe(false)
      expect(mockToastShow).toHaveBeenCalledWith(
        expect.stringContaining('upload.dirDownloadUnsupported'),
        expect.any(Object),
      )
    })

    it('does nothing when user cancels the directory picker', async () => {
      ;(globalThis as any).showDirectoryPicker = vi.fn().mockRejectedValue(new DOMException('abort', 'AbortError'))
      const upload = useFileUpload()
      await upload.downloadDirAsTree('src')
      expect(upload.dirUploading.value).toBe(false)
      expect(upload.dirUploadDone.value).toBe(0)
    })
  })

  describe('name collision preflight', () => {
    function conflictFetch(conflicts: { name: string; relpath: string; path: string }[]) {
      return vi.fn(async (url: unknown) => {
        if (String(url).includes('/api/upload/check')) {
          return { ok: true, json: async () => ({ ok: true, conflicts }) } as unknown as Response
        }
        return { ok: true, json: async () => ({ ok: true, conflicts: [] }) } as unknown as Response
      })
    }

    it('asks before overwriting and sends onconflict=overwrite when confirmed', async () => {
      globalThis.fetch = conflictFetch([{ name: 'a.txt', relpath: '', path: 'a.txt' }]) as unknown as typeof fetch
      const captured: FormData[] = []
      xhrSendHandler = (xhr, formData) => {
        captured.push(formData)
        respondSuccess(xhr, 'dir/a.txt')
      }

      const upload = useFileUpload()
      const prompt = useUploadConflict()
      const done = upload.handleFileDropToDir([makeFile('a.txt')], '/dir')

      await vi.waitFor(() => expect(prompt.state.value.visible).toBe(true))
      expect(prompt.state.value.conflicts.map(c => c.path)).toEqual(['a.txt'])
      // Nothing may be uploaded while the question is open.
      expect(captured).toHaveLength(0)

      prompt.resolveUploadConflict('overwrite')
      await done

      expect(captured).toHaveLength(1)
      expect(captured[0].get('onconflict')).toBe('overwrite')
    })

    it('keeps both (default rename) when the user chooses it', async () => {
      globalThis.fetch = conflictFetch([{ name: 'a.txt', relpath: '', path: 'a.txt' }]) as unknown as typeof fetch
      const captured: FormData[] = []
      xhrSendHandler = (xhr, formData) => {
        captured.push(formData)
        respondSuccess(xhr, 'dir/a_1.txt')
      }

      const upload = useFileUpload()
      const prompt = useUploadConflict()
      const done = upload.handleFileDropToDir([makeFile('a.txt')], '/dir')

      await vi.waitFor(() => expect(prompt.state.value.visible).toBe(true))
      prompt.resolveUploadConflict('rename')
      await done

      expect(captured).toHaveLength(1)
      // Absent field == server's historical auto-rename behaviour.
      expect(captured[0].get('onconflict')).toBeNull()
    })

    it('uploads nothing when the user cancels the prompt', async () => {
      globalThis.fetch = conflictFetch([{ name: 'a.txt', relpath: '', path: 'a.txt' }]) as unknown as typeof fetch
      const captured: FormData[] = []
      xhrSendHandler = (xhr, formData) => {
        captured.push(formData)
        respondSuccess(xhr, 'dir/a.txt')
      }

      const upload = useFileUpload()
      const prompt = useUploadConflict()
      upload.dirUploadDone.value = 0
      const done = upload.handleFileDropToDir([makeFile('a.txt')], '/dir')

      await vi.waitFor(() => expect(prompt.state.value.visible).toBe(true))
      prompt.resolveUploadConflict('cancel')
      await done

      expect(captured).toHaveLength(0)
      expect(upload.dirUploading.value).toBe(false)
      expect(upload.dirUploadDone.value).toBe(0)
    })

    it('does not ask when the target has no conflicts', async () => {
      const fetchMock = conflictFetch([])
      globalThis.fetch = fetchMock as unknown as typeof fetch
      xhrSendHandler = (xhr) => respondSuccess(xhr, 'dir/a.txt')

      const upload = useFileUpload()
      const prompt = useUploadConflict()
      await upload.handleFileDropToDir([makeFile('a.txt')], '/dir')

      expect(fetchMock).toHaveBeenCalled()
      expect(prompt.state.value.visible).toBe(false)
    })

    it('proceeds with the default rename when the preflight itself fails', async () => {
      globalThis.fetch = vi.fn(async () => { throw new Error('network down') }) as unknown as typeof fetch
      const captured: FormData[] = []
      xhrSendHandler = (xhr, formData) => {
        captured.push(formData)
        respondSuccess(xhr, 'dir/a.txt')
      }

      const upload = useFileUpload()
      const prompt = useUploadConflict()
      await upload.handleFileDropToDir([makeFile('a.txt')], '/dir')

      expect(prompt.state.value.visible).toBe(false)
      expect(captured).toHaveLength(1)
      expect(captured[0].get('onconflict')).toBeNull()
    })

    it('checks folder drops with their relative paths', async () => {
      const fetchMock = conflictFetch([{ name: 'a.ts', relpath: 'proj/src', path: 'proj/src/a.ts' }])
      globalThis.fetch = fetchMock as unknown as typeof fetch
      const captured: FormData[] = []
      xhrSendHandler = (xhr, formData) => {
        captured.push(formData)
        respondSuccess(xhr, 'dir/proj/src/a.ts')
      }

      const root = makeDirEntry('proj', '/proj', [makeFileEntry('/proj/src/a.ts', 'A')])
      const upload = useFileUpload()
      const prompt = useUploadConflict()
      const done = upload.handleFolderDropExpanded(dropEventWith([root]) as any, '/dir')

      await vi.waitFor(() => expect(prompt.state.value.visible).toBe(true))
      const checkCall = (fetchMock.mock.calls as any[]).find(c => String(c[0]).includes('/api/upload/check'))
      expect(JSON.parse(checkCall![1].body)).toEqual({
        dir: '/dir',
        files: [{ name: 'a.ts', relpath: 'proj/src' }],
      })

      prompt.resolveUploadConflict('overwrite')
      await done
      expect(captured[0].get('onconflict')).toBe('overwrite')
      expect(captured[0].get('relpath')).toBe('proj/src')
    })
  })

  describe('uploadFilesToCollection (desktop drop into a knowledge base)', () => {
    it('uploads each file to the collection endpoint and reports the counts', async () => {
      const urls: string[] = []
      xhrSendHandler = (xhr) => {
        urls.push(xhr.open.mock.calls[0][1])
        xhr.status = 201
        xhr.responseText = JSON.stringify({ id: 1, title: 'a.md' })
        if (xhr.onload) xhr.onload()
      }

      const upload = useFileUpload()
      const res = await upload.uploadFilesToCollection(
        [makeFile('a.md'), makeFile('b.md')],
        7,
      )

      expect(urls).toEqual([
        '/api/kb/documents/upload?collection_id=7',
        '/api/kb/documents/upload?collection_id=7',
      ])
      expect(res).toEqual({ added: 2, failed: 0, errors: [], cancelled: false })
      // The bar is torn down by this batch (no summary toast — the panel words
      // the outcome itself).
      expect(upload.dirUploading.value).toBe(false)
      expect(upload.dirUploadDone.value).toBe(2)
      expect(upload.dirUploadProgress.value).toBe(0)
      expect(mockToastShow).not.toHaveBeenCalled()
    })

    it('does not retry a file the server rejects, and keeps the rest of the batch', async () => {
      let sends = 0
      xhrSendHandler = (xhr) => {
        sends += 1
        if (sends === 1) {
          xhr.status = 400
          xhr.responseText = JSON.stringify({ error: 'already in the collection' })
        } else {
          xhr.status = 201
          xhr.responseText = JSON.stringify({ id: 2 })
        }
        if (xhr.onload) xhr.onload()
      }

      const res = await useFileUpload().uploadFilesToCollection(
        [makeFile('dup.md'), makeFile('ok.md')],
        3,
      )

      expect(sends).toBe(2)
      expect(res.added).toBe(1)
      expect(res.failed).toBe(1)
      expect(res.errors).toEqual(['dup.md: already in the collection'])
    })

    it('rejects an oversized file before sending it', async () => {
      let sends = 0
      xhrSendHandler = (xhr) => {
        sends += 1
        xhr.status = 201
        xhr.responseText = JSON.stringify({ id: 1 })
        if (xhr.onload) xhr.onload()
      }

      const res = await useFileUpload().uploadFilesToCollection(
        [makeFile('huge.pdf', 3 * 1024 * 1024)],
        1,
      )

      expect(sends).toBe(0)
      expect(res.added).toBe(0)
      expect(res.failed).toBe(1)
      expect(res.errors[0]).toContain('huge.pdf')
    })

    it('stops the batch when the progress bar is cancelled', async () => {
      let pendingXhr: any = null
      xhrSendHandler = (xhr) => { pendingXhr = xhr }

      const upload = useFileUpload()
      const pending = upload.uploadFilesToCollection(
        [makeFile('a.md'), makeFile('b.md')],
        9,
      )
      await vi.waitFor(() => expect(pendingXhr).not.toBeNull())

      upload.cancelDirUpload()
      const res = await pending

      expect(res.cancelled).toBe(true)
      expect(res.added).toBe(0)
      expect(res.failed).toBe(0)
      expect(upload.dirUploading.value).toBe(false)
    })
  })
})
