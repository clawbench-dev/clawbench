import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount, shallowMount } from '@vue/test-utils'
import { nextTick, reactive } from 'vue'
import { createI18n } from 'vue-i18n'
import FileManagerContent from '@/components/file/FileManagerContent.vue'
import { cancelTarget, usePendingTarget } from '@/composables/useConversationTarget.ts'

// ── Mocks ────────────────────────────────────────────────────
// `vi.mock` factories are hoisted above these declarations, so referencing a
// plain `const` from inside one throws "Cannot access … before initialization"
// at module load (the whole file then reports "no tests"). `vi.hoisted` puts the
// spies in the same hoisted scope as the factories.
const { mockAddAttachedFile, mockHasAttachedFile, mockRemoveAttachedFileByPath, mockToggleAttachedFile } = vi.hoisted(() => ({
  mockAddAttachedFile: vi.fn(),
  mockHasAttachedFile: vi.fn(() => false),
  mockRemoveAttachedFileByPath: vi.fn(),
  mockToggleAttachedFile: vi.fn(),
}))

vi.mock('@/composables/useChatContext', () => ({
  useChatContext: () => ({
    addAttachedFile: mockAddAttachedFile,
    hasAttachedFile: mockHasAttachedFile,
    removeAttachedFileByPath: mockRemoveAttachedFileByPath,
    toggleAttachedFile: mockToggleAttachedFile,
    attachedFiles: { value: [] },
    quoteData: { value: null },
    setQuoteData: vi.fn(),
    removeAttachedFile: vi.fn(),
    clearAll: vi.fn(),
  }),
}))

const { mockToastShow } = vi.hoisted(() => ({ mockToastShow: vi.fn() }))
vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: mockToastShow }),
}))

vi.mock('@/composables/useAppMode', () => ({
  useAppMode: () => ({ isAppMode: { value: false }, isDesktopApp: { value: false } }),
}))

// The download/archive primitives stream via XHR and drive the progress bar.
// Mocking them keeps these tests on FileManagerContent's own wiring (which
// path/name it hands over) rather than on the transport.
const { mockDownloadFileByPath, mockPostForBlobWithProgress } = vi.hoisted(() => ({
  mockDownloadFileByPath: vi.fn(),
  mockPostForBlobWithProgress: vi.fn(() => Promise.resolve({ blob: new Blob() })),
}))
vi.mock('@/utils/download.ts', () => ({
  downloadFileByPath: mockDownloadFileByPath,
  postForBlobWithProgress: mockPostForBlobWithProgress,
}))

vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({
    confirm: vi.fn(() => Promise.resolve(true)),
    prompt: vi.fn(() => Promise.resolve('newfile.txt')),
  }),
}))

vi.mock('@/composables/useTerminalStatus', () => ({
  useTerminalStatus: () => ({ terminalRuntimeEnabled: { value: false }, platformSupported: { value: true } }),
}))

vi.mock('@/composables/useBackHandler', () => ({
  usePanelBack: vi.fn(),
  registerBackHandler: vi.fn(() => () => {}),
}))

vi.mock('@/composables/useFileUpload', () => ({
  useFileUpload: () => ({
    dirUploading: { value: false },
    dirUploadProgress: { value: 0 },
    dirUploadTotal: { value: 0 },
    dirUploadDone: { value: 0 },
    handleFileSelectToDir: vi.fn(),
  }),
}))

vi.mock('@/composables/useFileNavStack', () => ({
  useFileNavStack: () => ({
    overlayOpen: { value: false },
  }),
}))

vi.mock('@/composables/useSettingsConfig', () => ({
  localConfig: { fileView: 'list' },
  setLocalConfig: vi.fn(),
  useSettingsConfig: () => ({}),
  getZoomedViewport: () => ({ width: 1024, height: 768 }),
  toFixedCSS: (v: number) => Math.round(v * 100) / 100,
}))

vi.mock('@/stores/app', () => ({
  store: { state: { projectRoot: '/project' } },
}))

vi.mock('@/utils/fileType', () => ({
  getFileType: (name: string) => ({
    isMarkdown: name.endsWith('.md'),
    isHtml: false,
    isImage: false,
    isAudio: false,
    isVideo: false,
    isPdf: false,
    color: '#000',
  }),
}))

// Spread the real module: FileManagerContent now reads favourite helpers too,
// and a hand-written whitelist silently turns every new export into a runtime
// "No X export is defined on the mock" failure.
vi.mock('@/utils/fileManager', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/utils/fileManager')>()),
  buildThumbUrl: (dir: string, name: string) => `/api/fs/thumb?target=${dir}/${name}`,
  isImage: () => false,
  isAudio: () => false,
  isVideo: () => false,
  isThumbable: () => false,
  formatSize: (s: number) => `${s} B`,
  THUMBABLE_EXTS: [],
  createMultiSelect: () => ({
    state: reactive({ active: false, selected: new Set() }),
    enterMultiSelect: vi.fn(),
    enterMultiSelectKeepSelection: vi.fn(),
    exitMultiSelect: vi.fn(),
    toggleSelect: vi.fn(),
  }),
  createClipboard: () => ({
    clipboard: reactive({ entries: [], isCut: false }),
    clear: vi.fn(),
  }),
  resolveClickAction: vi.fn(),
  numberedName: (baseName: string, index: number) => {
    const lastDot = baseName.lastIndexOf('.')
    if (lastDot <= 0) return `${baseName}_${index}`
    return `${baseName.slice(0, lastDot)}_${index}${baseName.slice(lastDot)}`
  },
}))

vi.mock('@/components/common/SearchInput.vue', () => ({
  default: { template: '<div class="search-input-stub"><slot /></div>' },
}))

vi.mock('@/components/file/DirBreadcrumb.vue', () => ({
  default: { template: '<div class="dir-breadcrumb-stub" />' },
}))

// ── i18n ─────────────────────────────────────────────────────
const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      file: {
        context: { newFile: '新建文件', newFolder: '新建文件夹', paste: '粘贴', pasteIntoDir: '粘贴到「{name}」', rename: '重命名', delete: '删除', archiveDir: '归档', openAsProject: '打开为项目' },
        pasteBar: { count: '{n} 个项目', pasteTo: '粘贴到「{name}」', moveTo: '移动到「{name}」', paste: '粘贴', move: '移动', cancel: '取消复制', cancelCut: '取消剪切', currentDir: '当前目录' },
        uploadHere: '上传到此处',
        sortDefault: '排序',
        prompt: { fileName: '文件名', folderName: '文件夹名', newName: '新名称' },
        toast: { fileCreated: '已创建', folderCreated: '已创建', cutDone: '已剪切', moved: '已移动', createFailed: '创建失败', createFailedDetail: '创建失败', archiving: '归档中', archiveDone: '归档完成', archiveFailed: '归档失败', archiveFailedDetail: '归档失败', switchProjectFailed: '切换失败', switchProjectFailedShort: '切换失败' },
        multiSelect: { allCopied: '已复制', allCut: '已剪切', confirmDelete: '确认删除' },
      },
      chat: {
        actions: { attachToChat: '附加到聊天' },
        attach: { alreadyAttached: '已附加', addedToChat: '已添加到聊天', removedFromChat: '已从聊天移除' },
      },
      common: { remove: '移除', copied: '已复制', delete: '删除', operationFailed: '操作失败' },
      nav: { refresh: '刷新' },
    },
  },
})

const TeleportStub = { template: '<div><slot /></div>' }

const sampleEntries = [
  { name: 'src', type: 'dir', modified: '2025-01-01T00:00:00Z', size: 0 },
  { name: 'test.ts', type: 'file', modified: '2025-01-01T00:00:00Z', size: 100 },
]

function mountContent(props = {}, { deep = false }: { deep?: boolean } = {}) {
  const mountFn = deep ? mount : shallowMount
  return mountFn(FileManagerContent, {
    props: {
      entries: sampleEntries,
      currentDir: '',
      currentFile: null,
      showHidden: false,
      sortField: null,
      sortDir: 'asc',
      dirLoading: false,
      ...props,
    },
    global: {
      stubs: { Teleport: TeleportStub },
      plugins: [i18n],
      provide: {
        activeTab: { value: 'browse' },
        toast: { show: mockToastShow },
      },
    },
  })
}

beforeEach(() => {
  mockAddAttachedFile.mockReset()
  mockHasAttachedFile.mockReset()
  mockHasAttachedFile.mockReturnValue(false)
  mockToastShow.mockReset()
})

// ── Tests ─────────────────────────────────────────────────────

describe('FileManagerContent — doAttachToChat', () => {
  // The attach action always routes through the session picker: the destination
  // is the user's choice, so nothing is staged locally. `confirmTarget` (tested
  // in useConversationTarget.test.ts) attaches for the session picked.
  beforeEach(() => {
    cancelTarget()
  })

  it('opens the session picker with the file from the context menu', async () => {
    const wrapper = mountContent()

    // Set up context menu state via component internals
    wrapper.vm.ctxMenu.visible = true
    wrapper.vm.ctxMenu.entry = { type: 'file', name: 'test.ts', path: 'test.ts' }
    await nextTick()

    await wrapper.vm.doAttachToChat()

    const { pickerOpen, pending } = usePendingTarget()
    expect(pickerOpen.value).toBe(true)
    expect(pending.value?.attachments).toEqual([{ path: 'test.ts', isDir: false }])
    // Nothing attached locally — the picker owns the add.
    expect(mockAddAttachedFile).not.toHaveBeenCalled()
    // Menu should close
    expect(wrapper.vm.ctxMenu.visible).toBe(false)
    cancelTarget()
  })

  it('opens the picker with isDir=true for a directory entry', async () => {
    const wrapper = mountContent()

    wrapper.vm.ctxMenu.visible = true
    wrapper.vm.ctxMenu.entry = { type: 'dir', name: 'src', path: 'src' }
    await nextTick()

    await wrapper.vm.doAttachToChat()

    // The backend resolves directories differently, so the flag must be set.
    const { pending } = usePendingTarget()
    expect(pending.value?.attachments).toEqual([{ path: 'src', isDir: true }])
    cancelTarget()
  })

  it('is add-only: an already-attached file still offers to add, never removes', async () => {
    // The per-file paperclip badge and its toggle were removed — with an
    // arbitrary target session no single icon could represent "attached", so the
    // context menu no longer doubles as a remove.
    mockHasAttachedFile.mockReturnValue(true)
    const wrapper = mountContent()

    wrapper.vm.ctxMenu.visible = true
    wrapper.vm.ctxMenu.entry = { type: 'file', name: 'test.ts', path: 'test.ts' }
    await nextTick()

    await wrapper.vm.doAttachToChat()

    const { pickerOpen, pending } = usePendingTarget()
    expect(pickerOpen.value).toBe(true)
    expect(pending.value?.attachments).toEqual([{ path: 'test.ts', isDir: false }])
    expect(mockRemoveAttachedFileByPath).not.toHaveBeenCalled()
    cancelTarget()
  })
})

describe('FileManagerContent — closeCtxMenu', () => {
  it('closes menu and clears entry', async () => {
    const wrapper = mountContent()

    wrapper.vm.ctxMenu.visible = true
    wrapper.vm.ctxMenu.entry = { type: 'file', name: 'test.ts', path: 'test.ts' }
    wrapper.vm.ctxMenu.x = 100
    wrapper.vm.ctxMenu.y = 200

    wrapper.vm.closeCtxMenu()

    expect(wrapper.vm.ctxMenu.visible).toBe(false)
    expect(wrapper.vm.ctxMenu.entry).toBeNull()
  })
})

describe('FileManagerContent — handleCtxMenu', () => {
  it('sets context menu position and visibility from event', async () => {
    const wrapper = mountContent()

    const item = document.createElement('div')
    item.classList.add('file-item')
    item.dataset.action = 'file'
    item.dataset.path = 'test.ts'

    const nameEl = document.createElement('span')
    nameEl.classList.add('file-name')
    nameEl.textContent = 'test.ts'
    item.appendChild(nameEl)

    // Right-click the name zone — only the icon and the name open the entry menu.
    const e = { clientX: 150, clientY: 250, target: nameEl }

    await wrapper.vm.handleCtxMenu(e)
    await nextTick()

    expect(wrapper.vm.ctxMenu.x).toBe(150)
    expect(wrapper.vm.ctxMenu.y).toBe(250)
    expect(wrapper.vm.ctxMenu.visible).toBe(true)
    expect(wrapper.vm.ctxMenu.entry).toEqual({ type: 'file', name: 'test.ts', path: 'test.ts' })
  })

  it('opens the empty-area menu when the right-click lands outside the name zone', async () => {
    const wrapper = mountContent()

    const item = document.createElement('div')
    item.classList.add('file-item')
    item.dataset.action = 'file'
    item.dataset.path = 'test.ts'

    const nameEl = document.createElement('span')
    nameEl.classList.add('file-name')
    nameEl.textContent = 'test.ts'
    item.appendChild(nameEl)

    // The row itself is padding / gap around the name zone.
    const e = { clientX: 150, clientY: 250, target: item }

    await wrapper.vm.handleCtxMenu(e)
    await nextTick()

    expect(wrapper.vm.ctxMenu.visible).toBe(true)
    expect(wrapper.vm.ctxMenu.entry).toBeNull()
  })
})

describe('FileManagerContent — doCopy/doCut with closeCtxMenu', () => {
  it('doCopy closes context menu', async () => {
    const wrapper = mountContent()
    wrapper.vm.ctxMenu.visible = true
    wrapper.vm.ctxMenu.entry = { type: 'file', name: 'test.ts', path: 'test.ts' }
    await nextTick()

    await wrapper.vm.doCopy()

    expect(wrapper.vm.ctxMenu.visible).toBe(false)
    expect(wrapper.vm.ctxMenu.entry).toBeNull()
  })

  it('doCut closes context menu', async () => {
    const wrapper = mountContent()
    wrapper.vm.ctxMenu.visible = true
    wrapper.vm.ctxMenu.entry = { type: 'file', name: 'test.ts', path: 'test.ts' }
    await nextTick()

    await wrapper.vm.doCut()

    expect(wrapper.vm.ctxMenu.visible).toBe(false)
    expect(wrapper.vm.ctxMenu.entry).toBeNull()
  })
})

describe('FileManagerContent — doDelete emits correct path after closeCtxMenu', () => {
  it('emits delete with path even though closeCtxMenu nulls entry', async () => {
    const wrapper = mountContent()
    wrapper.vm.ctxMenu.visible = true
    wrapper.vm.ctxMenu.entry = { type: 'file', name: 'test.ts', path: 'src/test.ts' }
    await nextTick()

    wrapper.vm.doDelete()

    // closeCtxMenu sets entry to null, but delete event should still fire with correct path
    expect(wrapper.emitted('delete')).toBeTruthy()
    expect(wrapper.emitted('delete')[0]).toEqual(['src/test.ts'])
    expect(wrapper.vm.ctxMenu.visible).toBe(false)
    expect(wrapper.vm.ctxMenu.entry).toBeNull()
  })
})

describe('FileManagerContent — doDownload uses saved path/name after closeCtxMenu', () => {
  it('passes the saved path/name to downloadFileByPath after closeCtxMenu nulls entry', async () => {
    mockDownloadFileByPath.mockClear()
    const wrapper = mountContent()
    wrapper.vm.ctxMenu.visible = true
    wrapper.vm.ctxMenu.entry = { type: 'file', name: 'readme.md', path: 'docs/readme.md' }
    await nextTick()

    wrapper.vm.doDownload()

    expect(wrapper.vm.ctxMenu.entry).toBeNull()
    expect(mockDownloadFileByPath).toHaveBeenCalledWith('docs/readme.md', 'readme.md')
  })
})

describe('FileManagerContent — doArchiveDir uses saved entry after closeCtxMenu', () => {
  it('posts the saved path to /api/file/archive after closeCtxMenu nulls entry', async () => {
    mockPostForBlobWithProgress.mockClear()
    const wrapper = mountContent()
    wrapper.vm.ctxMenu.visible = true
    wrapper.vm.ctxMenu.entry = { type: 'dir', name: 'src', path: 'src' }
    await nextTick()

    wrapper.vm.doArchiveDir()

    expect(wrapper.vm.ctxMenu.entry).toBeNull()
    expect(mockPostForBlobWithProgress).toHaveBeenCalledWith(
      '/api/file/archive', { paths: ['src'] }, 'src.zip'
    )
  })

  it('does nothing for file entries', async () => {
    mockPostForBlobWithProgress.mockClear()
    const wrapper = mountContent()
    wrapper.vm.ctxMenu.visible = true
    wrapper.vm.ctxMenu.entry = { type: 'file', name: 'test.ts', path: 'test.ts' }
    await nextTick()

    wrapper.vm.doArchiveDir()

    expect(mockPostForBlobWithProgress).not.toHaveBeenCalled()
  })

  it('does nothing when no entry in context menu', () => {
    const fetchSpy = vi.fn()
    vi.stubGlobal('fetch', fetchSpy)

    const wrapper = mountContent()
    wrapper.vm.ctxMenu.visible = true
    wrapper.vm.ctxMenu.entry = null

    wrapper.vm.doArchiveDir()

    expect(fetchSpy).not.toHaveBeenCalled()
    vi.unstubAllGlobals()
  })
})

describe('FileManagerContent — doOpenAsProject uses saved path after closeCtxMenu', () => {
  it('fetches /api/project with correct absPath after closeCtxMenu nulls entry', async () => {
    const fetchSpy = vi.fn().mockResolvedValue({ ok: true })
    vi.stubGlobal('fetch', fetchSpy)

    const wrapper = mountContent()
    wrapper.vm.ctxMenu.visible = true
    wrapper.vm.ctxMenu.entry = { type: 'dir', name: 'subproject', path: 'subproject' }
    await nextTick()

    wrapper.vm.doOpenAsProject()

    expect(wrapper.vm.ctxMenu.entry).toBeNull()
    expect(fetchSpy).toHaveBeenCalledWith('/api/project', expect.objectContaining({
      method: 'POST',
      body: JSON.stringify({ path: '/project/subproject' }),
    }))

    fetchSpy.mockRestore()
    vi.unstubAllGlobals()
  })

  it('does nothing for file entries', async () => {
    const fetchSpy = vi.fn()
    vi.stubGlobal('fetch', fetchSpy)

    const wrapper = mountContent()
    wrapper.vm.ctxMenu.visible = true
    wrapper.vm.ctxMenu.entry = { type: 'file', name: 'test.ts', path: 'test.ts' }
    await nextTick()

    wrapper.vm.doOpenAsProject()

    expect(fetchSpy).not.toHaveBeenCalled()
    vi.unstubAllGlobals()
  })
})

describe('FileManagerContent — doOpenTerminal uses saved cwd after closeCtxMenu', () => {
  it('emits openTerminal with dir path after closeCtxMenu nulls entry', async () => {
    const wrapper = mountContent()
    wrapper.vm.ctxMenu.visible = true
    wrapper.vm.ctxMenu.entry = { type: 'dir', name: 'src', path: 'src' }
    await nextTick()

    wrapper.vm.doOpenTerminal()

    expect(wrapper.vm.ctxMenu.entry).toBeNull()
    expect(wrapper.emitted('openTerminal')).toBeTruthy()
    expect(wrapper.emitted('openTerminal')[0]).toEqual(['src'])
  })

  it('falls back to currentDir when entry is a file', async () => {
    const wrapper = mountContent({ currentDir: 'docs' })
    wrapper.vm.ctxMenu.visible = true
    wrapper.vm.ctxMenu.entry = { type: 'file', name: 'readme.md', path: 'docs/readme.md' }
    await nextTick()

    wrapper.vm.doOpenTerminal()

    expect(wrapper.emitted('openTerminal')).toBeTruthy()
    expect(wrapper.emitted('openTerminal')[0]).toEqual(['docs'])
  })

  it('falls back to currentDir when no entry in context menu', async () => {
    const wrapper = mountContent({ currentDir: 'docs' })
    wrapper.vm.ctxMenu.visible = true
    wrapper.vm.ctxMenu.entry = null
    await nextTick()

    wrapper.vm.doOpenTerminal()

    expect(wrapper.emitted('openTerminal')).toBeTruthy()
    expect(wrapper.emitted('openTerminal')[0]).toEqual(['docs'])
  })
})

describe('FileManagerContent — onSortSelect', () => {
  it('emits toggleSort and closes sort menu', async () => {
    const wrapper = mountContent()
    wrapper.vm.sortMenuOpen = true
    await nextTick()

    wrapper.vm.onSortSelect('name')

    expect(wrapper.emitted('toggleSort')).toBeTruthy()
    expect(wrapper.emitted('toggleSort')[0]).toEqual(['name'])
    expect(wrapper.vm.sortMenuOpen).toBe(false)
  })
})

describe('FileManagerContent — handleItemClick', () => {
  // Desktop (jsdom = fine pointer): single click selects, double-click opens.
  it('PC: single click selects a dir item but does not navigate', async () => {
    const wrapper = mountContent()
    const dirItem = document.createElement('div')
    dirItem.classList.add('file-item')
    dirItem.dataset.action = 'dir'
    dirItem.dataset.path = 'src'

    const event = { target: dirItem, ...new MouseEvent('click') }
    Object.defineProperty(event, 'target', { value: dirItem, writable: false })

    wrapper.vm.handleItemClick(event)

    expect(wrapper.vm.selectedPath).toBe('src')
    expect(wrapper.emitted('navigateDir')).toBeFalsy()
  })

  it('PC: double-click emits navigateDir for a dir item', async () => {
    const wrapper = mountContent()
    const dirItem = document.createElement('div')
    dirItem.classList.add('file-item')
    dirItem.dataset.action = 'dir'
    dirItem.dataset.path = 'src'

    const event = { target: dirItem, ...new MouseEvent('dblclick') }
    Object.defineProperty(event, 'target', { value: dirItem, writable: false })

    wrapper.vm.handleItemDblClick(event)

    expect(wrapper.emitted('navigateDir')).toBeTruthy()
    expect(wrapper.emitted('navigateDir')[0]).toEqual(['src'])
  })

  it('PC: single click selects a file item but does not open it', async () => {
    const wrapper = mountContent()
    const fileItem = document.createElement('div')
    fileItem.classList.add('file-item')
    fileItem.dataset.action = 'file'
    fileItem.dataset.path = 'test.ts'

    const event = { target: fileItem, ...new MouseEvent('click') }
    Object.defineProperty(event, 'target', { value: fileItem, writable: false })

    wrapper.vm.handleItemClick(event)

    expect(wrapper.vm.selectedPath).toBe('test.ts')
    expect(wrapper.emitted('selectFile')).toBeFalsy()
  })

  it('PC: double-click emits selectFile for a file item', async () => {
    const wrapper = mountContent()
    const fileItem = document.createElement('div')
    fileItem.classList.add('file-item')
    fileItem.dataset.action = 'file'
    fileItem.dataset.path = 'test.ts'

    const event = { target: fileItem, ...new MouseEvent('dblclick') }
    Object.defineProperty(event, 'target', { value: fileItem, writable: false })

    wrapper.vm.handleItemDblClick(event)

    expect(wrapper.emitted('selectFile')).toBeTruthy()
    expect(wrapper.emitted('selectFile')[0]).toEqual(['test.ts'])
  })

  it('does nothing when loading', async () => {
    const wrapper = mountContent({ dirLoading: true })
    const fileItem = document.createElement('div')
    fileItem.classList.add('file-item')
    fileItem.dataset.action = 'file'
    fileItem.dataset.path = 'test.ts'

    const event = { target: fileItem, ...new MouseEvent('click') }
    Object.defineProperty(event, 'target', { value: fileItem, writable: false })

    wrapper.vm.handleItemClick(event)

    expect(wrapper.emitted('selectFile')).toBeFalsy()
  })
})

describe('FileManagerContent — filteredEntries', () => {
  it('returns all entries when no search filter (search is a fused view state)', async () => {
    const wrapper = mountContent()

    const filtered = wrapper.vm._getFilteredEntries()
    expect(filtered.length).toBe(sampleEntries.length)
  })

  it('hides hidden files when showHidden is false', async () => {
    const entries = [
      { name: '.git', type: 'dir', modified: '2025-01-01T00:00:00Z', size: 0 },
      { name: 'src', type: 'dir', modified: '2025-01-01T00:00:00Z', size: 0 },
    ]
    const wrapper = mountContent({ entries, showHidden: false })

    const filtered = wrapper.vm._getFilteredEntries()
    expect(filtered.length).toBe(1)
    expect(filtered[0].name).toBe('src')
  })

  it('shows hidden files when showHidden is true', async () => {
    const entries = [
      { name: '.git', type: 'dir', modified: '2025-01-01T00:00:00Z', size: 0 },
      { name: 'src', type: 'dir', modified: '2025-01-01T00:00:00Z', size: 0 },
    ]
    const wrapper = mountContent({ entries, showHidden: true })

    const filtered = wrapper.vm._getFilteredEntries()
    expect(filtered.length).toBe(2)
  })
})

describe('FileManagerContent — viewMode', () => {
  it('switches to grid view', async () => {
    const wrapper = mountContent()
    wrapper.vm._setViewMode('grid')
    await nextTick()

    expect(wrapper.vm.viewMode).toBe('grid')
  })

  it('defaults to list view', async () => {
    const wrapper = mountContent({}, { deep: true })
    expect(wrapper.vm.viewMode).toBe('list')
    expect(wrapper.find('.file-list').exists()).toBe(true)
  })
})

describe('FileManagerContent — doRename', () => {
  it('emits rename event with path and new name', async () => {
    const wrapper = mountContent()
    wrapper.vm.ctxMenu.visible = true
    wrapper.vm.ctxMenu.entry = { type: 'file', name: 'old.txt', path: 'old.txt' }
    await nextTick()

    await wrapper.vm.doRename()

    expect(wrapper.emitted('rename')).toBeTruthy()
  })
})

describe('FileManagerContent — formatDate', () => {
  it('returns formatted date for today', () => {
    const wrapper = mountContent()
    const today = new Date().toISOString()
    const result = wrapper.vm.formatDate(today)
    expect(result).toBeTruthy()
  })

  it('returns formatted date for past dates', () => {
    const wrapper = mountContent()
    const result = wrapper.vm.formatDate('2024-06-01T00:00:00Z')
    expect(result).toBeTruthy()
  })

  it('returns empty string for null modified', () => {
    const wrapper = mountContent()
    const result = wrapper.vm.formatDate(null)
    expect(result).toBe('')
  })
})

describe('FileManagerContent — onLongPress', () => {
  it('sets context menu from long press event', async () => {
    const wrapper = mountContent()

    const entry = { type: 'file', name: 'test.ts' }
    const touchEvent = { touches: [{ clientX: 100, clientY: 200 }] }

    wrapper.vm.onLongPress(entry, touchEvent)
    await nextTick()

    expect(wrapper.vm.ctxMenu.visible).toBe(true)
    expect(wrapper.vm.ctxMenu.entry.path).toBe('test.ts')
  })
})

describe('FileManagerContent — doBatchCopy/doBatchCut/doBatchDelete', () => {
  it('doBatchCopy copies selected entries to clipboard', async () => {
    const wrapper = mountContent()
    wrapper.vm.multiSelectState.active = true
    wrapper.vm.multiSelectState.selected.add('test.ts')
    await nextTick()

    wrapper.vm.doBatchCopy()

    expect(mockToastShow).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ type: 'success' }),
    )
  })

  it('doBatchCut cuts selected entries', async () => {
    const wrapper = mountContent()
    wrapper.vm.multiSelectState.active = true
    wrapper.vm.multiSelectState.selected.add('test.ts')
    await nextTick()

    wrapper.vm.doBatchCut()

    expect(mockToastShow).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ type: 'success' }),
    )
  })

  it('doBatchDelete emits batchDelete with paths', async () => {
    const wrapper = mountContent()
    wrapper.vm.multiSelectState.active = true
    wrapper.vm.multiSelectState.selected.add('test.ts')
    await nextTick()

    await wrapper.vm.doBatchDelete()

    expect(wrapper.emitted('batchDelete')).toBeTruthy()
  })
})

describe('FileManagerContent — doBatchArchive', () => {
  it('archives the selected paths through the progress-aware helper', async () => {
    mockPostForBlobWithProgress.mockClear()

    const wrapper = mountContent()
    wrapper.vm.multiSelectState.active = true
    wrapper.vm.multiSelectState.selected.add('test.ts')
    await nextTick()

    wrapper.vm.doBatchArchive()

    expect(mockPostForBlobWithProgress).toHaveBeenCalledWith(
      '/api/file/archive', { paths: ['test.ts'] }, expect.stringContaining('.zip')
    )
  })
})

describe('FileManagerContent — doPaste', () => {
  it('calls copy API for non-cut clipboard', async () => {
    const fetchSpy = vi.fn().mockResolvedValue({ ok: true })
    vi.stubGlobal('fetch', fetchSpy)

    const wrapper = mountContent()
    // Set clipboard entries
    wrapper.vm.clipboard.entries = [{ type: 'file', name: 'file.txt', path: 'file.txt' }]
    wrapper.vm.clipboard.isCut = false
    await nextTick()

    await wrapper.vm.doPaste()

    expect(fetchSpy).toHaveBeenCalledWith('/api/file/copy', expect.objectContaining({
      method: 'POST',
    }))

    vi.unstubAllGlobals()
  })

  it('calls move API for cut clipboard', async () => {
    const fetchSpy = vi.fn().mockResolvedValue({ ok: true })
    vi.stubGlobal('fetch', fetchSpy)

    const wrapper = mountContent()
    wrapper.vm.clipboard.entries = [{ type: 'file', name: 'file.txt', path: 'src/file.txt' }]
    wrapper.vm.clipboard.isCut = true
    await nextTick()

    await wrapper.vm.doPaste()

    expect(fetchSpy).toHaveBeenCalledWith('/api/file/move', expect.objectContaining({
      method: 'POST',
    }))

    vi.unstubAllGlobals()
  })

  it('skips API call for same-path cut (no-op)', async () => {
    const fetchSpy = vi.fn().mockResolvedValue({ ok: true })
    vi.stubGlobal('fetch', fetchSpy)

    const wrapper = mountContent({ currentDir: 'src' })
    wrapper.vm.clipboard.entries = [{ type: 'file', name: 'file.txt', path: 'src/file.txt' }]
    wrapper.vm.clipboard.isCut = true
    wrapper.vm.ctxMenu.entry = null
    await nextTick()

    await wrapper.vm.doPaste()

    expect(fetchSpy).not.toHaveBeenCalled()

    vi.unstubAllGlobals()
  })

  it('preserves clipboard on cut-paste failure', async () => {
    const fetchSpy = vi.fn().mockResolvedValue({ ok: false, status: 500, text: () => Promise.resolve('error') })
    vi.stubGlobal('fetch', fetchSpy)

    const wrapper = mountContent()
    wrapper.vm.clipboard.entries = [{ type: 'file', name: 'file.txt', path: 'src/file.txt' }]
    wrapper.vm.clipboard.isCut = true
    await nextTick()

    await wrapper.vm.doPaste()

    // Clipboard should be preserved on failure so user can retry
    expect(wrapper.vm.clipboard.entries.length).toBe(1)

    vi.unstubAllGlobals()
  })

  it('clears clipboard on successful cut-paste', async () => {
    const fetchSpy = vi.fn().mockResolvedValue({ ok: true })
    vi.stubGlobal('fetch', fetchSpy)

    const wrapper = mountContent()
    wrapper.vm.clipboard.entries = [{ type: 'file', name: 'file.txt', path: 'src/file.txt' }]
    wrapper.vm.clipboard.isCut = true
    await nextTick()

    await wrapper.vm.doPaste()

    expect(wrapper.vm.clipboard.entries.length).toBe(0)

    vi.unstubAllGlobals()
  })

  // A listing that fills the pane leaves no blank background to right-click, so
  // the paste row gets opened on some file. It must land in that file's FOLDER —
  // that is what makes "paste into the directory I am looking at" reachable at
  // all when the list is full.
  it("pastes into the anchored file's folder, not into the file", async () => {
    const fetchSpy = vi.fn().mockResolvedValue({ ok: true })
    vi.stubGlobal('fetch', fetchSpy)

    const wrapper = mountContent({ currentDir: 'src' })
    wrapper.vm.clipboard.entries = [{ type: 'file', name: 'a.txt', path: 'elsewhere/a.txt' }]
    wrapper.vm.ctxMenu.entry = { type: 'file', name: 'b.txt', path: 'src/b.txt' }
    await nextTick()

    await wrapper.vm.doPaste()

    expect(fetchSpy).toHaveBeenCalledWith('/api/file/copy', expect.objectContaining({
      body: JSON.stringify({ path: 'elsewhere/a.txt', dest: 'src/a.txt' }),
    }))

    vi.unstubAllGlobals()
  })

  it('pastes into the browsed directory when nothing is anchored (toolbar / Ctrl+V)', async () => {
    const fetchSpy = vi.fn().mockResolvedValue({ ok: true })
    vi.stubGlobal('fetch', fetchSpy)

    const wrapper = mountContent({ currentDir: 'docs' })
    wrapper.vm.clipboard.entries = [{ type: 'file', name: 'a.txt', path: 'src/a.txt' }]
    // A leftover anchor from the last right-click must not decide the target.
    wrapper.vm.ctxMenu.entry = { type: 'file', name: 'b.txt', path: 'src/b.txt' }
    await nextTick()

    await wrapper.vm.doPaste(null)

    expect(fetchSpy).toHaveBeenCalledWith('/api/file/copy', expect.objectContaining({
      body: JSON.stringify({ path: 'src/a.txt', dest: 'docs/a.txt' }),
    }))

    vi.unstubAllGlobals()
  })

  it('names the destination directory in the paste row', async () => {
    const wrapper = mountContent({ currentDir: 'src' })

    // Empty background: the current directory is obvious, keep the short label.
    wrapper.vm.ctxMenu.entry = null
    await nextTick()
    expect(wrapper.vm.pasteMenuLabel).toBe('粘贴')

    // A folder row pastes into that folder.
    wrapper.vm.ctxMenu.entry = { type: 'dir', name: 'lib', path: 'src/lib' }
    await nextTick()
    expect(wrapper.vm.pasteMenuLabel).toBe('粘贴到「lib」')

    // A file row pastes into the file's folder — say so, or the row reads as
    // "paste over this file".
    wrapper.vm.ctxMenu.entry = { type: 'file', name: 'b.txt', path: 'src/b.txt' }
    await nextTick()
    expect(wrapper.vm.pasteMenuLabel).toBe('粘贴到「src」')
  })

  it('keeps the short label at the project root (no directory name to show)', async () => {
    const wrapper = mountContent({ currentDir: '' })

    wrapper.vm.ctxMenu.entry = { type: 'file', name: 'a.txt', path: 'a.txt' }
    await nextTick()
    expect(wrapper.vm.pasteMenuLabel).toBe('粘贴')
  })
})

describe('FileManagerContent — doNewFile / doNewFolder', () => {
  it('emits newFile with the target dir instead of prompting (VSCode-style)', async () => {
    const fetchSpy = vi.fn().mockResolvedValue({ ok: true })
    vi.stubGlobal('fetch', fetchSpy)

    const wrapper = mountContent()
    await wrapper.vm.doNewFile()

    // No filename dialog, no disk write — the parent opens an Untitled editor.
    expect(wrapper.emitted('newFile')).toBeTruthy()
    expect(wrapper.emitted('newFile')![0]).toEqual([''])
    expect(fetchSpy).not.toHaveBeenCalled()

    vi.unstubAllGlobals()
  })

  it('emits newFile targeting the selected directory', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true }))

    const wrapper = mountContent({ currentDir: 'docs' })
    await wrapper.vm.doNewFile()

    expect(wrapper.emitted('newFile')![0]).toEqual(['docs'])

    vi.unstubAllGlobals()
  })

  it('calls create dir API', async () => {
    const fetchSpy = vi.fn().mockResolvedValue({ ok: true })
    vi.stubGlobal('fetch', fetchSpy)

    const wrapper = mountContent()
    await wrapper.vm.doNewFolder()

    expect(fetchSpy).toHaveBeenCalledWith('/api/dir/create', expect.objectContaining({
      method: 'POST',
    }))

    vi.unstubAllGlobals()
  })

  it('scrolls to and selects the new folder after successful creation', async () => {
    const fetchSpy = vi.fn().mockResolvedValue({ ok: true })
    vi.stubGlobal('fetch', fetchSpy)

    const wrapper = mountContent({
      currentDir: 'docs',
      entries: [...sampleEntries, { name: 'newfile.txt', type: 'dir', modified: '2025-01-01T00:00:00Z', size: 0 }],
    })
    await wrapper.vm.doNewFolder()

    expect(wrapper.vm.selectedPath).toBe('docs/newfile.txt')

    vi.unstubAllGlobals()
  })
})

describe('FileManagerContent — isTerminalDisabled', () => {
  it('is true when terminal is not enabled', async () => {
    const wrapper = mountContent()
    expect(wrapper.vm.isTerminalDisabled).toBe(true)
  })
})
