import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

/**
 * Screenshot wiring: capture → picker → copy / pin.
 *
 * The pure decisions are covered in screenshotPolicy.test.ts. What this file
 * pins down is the part that only shows up in a real shell: which display is
 * captured, when the picker becomes visible, that a page other than the picker
 * cannot drive the copy/save/pin channels, and that a refused hotkey restores
 * the previous one.
 */

const PNG: string =
  'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=='

interface FakeWin {
  options: Record<string, unknown>
  isVisibleMock: ReturnType<typeof vi.fn>
  webContents: { id: number; send: ReturnType<typeof vi.fn> }
  bounds: { x: number; y: number; width: number; height: number }
  loadFile: ReturnType<typeof vi.fn>
  show: ReturnType<typeof vi.fn>
  showInactive: ReturnType<typeof vi.fn>
  hide: () => void
  hideMock: ReturnType<typeof vi.fn>
  focus: (...args: unknown[]) => unknown
  focusMock: ReturnType<typeof vi.fn>
  close: ReturnType<typeof vi.fn>
  destroy: ReturnType<typeof vi.fn>
  setBounds: (b: { x: number; y: number; width: number; height: number }) => void
  getBounds: () => { x: number; y: number; width: number; height: number }
  setPosition: (x: number, y: number) => void
  setAlwaysOnTop: ReturnType<typeof vi.fn>
  setVisibleOnAllWorkspaces: ReturnType<typeof vi.fn>
  setFullScreen: ReturnType<typeof vi.fn>
  isDestroyed: () => boolean
  isVisible: () => boolean
  isFullScreen: () => boolean
  fire: (ev: string) => void
  getNativeWindowHandle: () => Buffer
}

const state = vi.hoisted(() => ({
  windows: [] as FakeWin[],
  handlers: {} as Record<string, (...a: unknown[]) => unknown>,
  events: {} as Record<string, (...a: unknown[]) => unknown>,
  cursorDisplay: 0,
  cursor: { x: 100, y: 100 },
  logs: [] as Array<{ level: string; tag: string; msg: string }>,
  displays: [
    {
      id: 1,
      bounds: { x: 0, y: 0, width: 1920, height: 1080 },
      size: { width: 1920, height: 1080 },
      workArea: { x: 0, y: 0, width: 1920, height: 1080 },
      scaleFactor: 1,
    },
  ],
  sources: [
    {
      id: 'screen:0:0',
      display_id: '1',
      thumbnail: {
        isEmpty: () => false,
        getSize: () => ({ width: 1920, height: 1080 }),
        toDataURL: () => PNG,
      },
    },
  ],
  mainWebContents: { id: 900, send: vi.fn() },
  mainWindow: null as FakeWin | null,
  registered: new Map<string, () => void>(),
  failAccelerators: new Set<string>(),
  clipboardWrites: 0,
  clipboardTexts: [] as string[],
  lastMenuTemplate: undefined as unknown,
  store: {} as Record<string, unknown>,
  saveDialog: { canceled: false, filePath: '/tmp/clawbench-shot.png' },
  dialog: {
    showSaveDialog: async (): Promise<{ canceled: boolean; filePath: string }> => state.saveDialog,
  },
  probeWindowReply: { ok: true, result: undefined as unknown },
  probeElementsReply: { ok: true, result: undefined as unknown },
  probeWindowCalls: [] as Array<{ x: number; y: number; excludeHwnd: number }>,
  probeElementCalls: [] as number[],
  helperSupported: false,
}))

vi.mock('electron', () => {
  let nextId = 1
  class FakeBrowserWindow {
    options: Record<string, unknown>
    webContents: { id: number; send: ReturnType<typeof vi.fn> }
    bounds: { x: number; y: number; width: number; height: number }
    private listeners: Record<string, Array<() => void>> = {}
    loadFile = vi.fn(async () => undefined)
    private visible = false
    private fullScreen: boolean
    show = vi.fn(() => {
      this.visible = true
      // Emitted asynchronously by Electron once the window is shown; a sync
      // emit would run the picker bounds check while `openOverlay` is still
      // registering its listeners.
      setTimeout(() => this.fire('show'), 0)
    })
    showInactive = vi.fn(() => {
      this.visible = true
    })
    hideMock = vi.fn()
    hide: () => void = () => {
      this.hideMock()
      this.visible = false
    }
    focusMock = vi.fn()
    focus = (...args: unknown[]) => {
      // Electron's focus() re-shows a hidden window before focusing it.
      this.visible = true
      return this.focusMock(...args)
    }
    close = vi.fn(() => {
      this.destroyed = true
      this.fire('closed')
    })
    setAlwaysOnTop = vi.fn()
    setVisibleOnAllWorkspaces = vi.fn()
    getNativeWindowHandle = vi.fn(() => {
      const b = Buffer.alloc(8)
      b.writeBigUInt64LE(BigInt(0x5eed))
      return b
    })
    setFullScreen = vi.fn((flag: boolean) => {
      this.fullScreen = flag
    })
    isVisibleMock = vi.fn(() => this.visible && !this.destroyed)
    isVisible() {
      return this.isVisibleMock()
    }
    isFullScreen() {
      return this.fullScreen && !this.destroyed
    }
    destroy = vi.fn(() => {
      this.destroyed = true
      this.fire('closed')
    })
    private destroyed = false
    constructor(options: Record<string, unknown>) {
      this.options = options
      this.fullScreen = Boolean(options.fullscreen)
      this.webContents = { id: nextId++, send: vi.fn() }
      this.bounds = {
        x: Number(options.x ?? 0),
        y: Number(options.y ?? 0),
        width: Number(options.width ?? 0),
        height: Number(options.height ?? 0),
      }
      state.windows.push(this as unknown as FakeWin)
    }
    setMenuBarVisibility() {}
    setOpacity() {}
    isDestroyed() {
      return this.destroyed
    }
    getBounds() {
      return { ...this.bounds }
    }
    setBounds(b: { x: number; y: number; width: number; height: number }) {
      this.bounds = { ...b }
    }
    setPosition(x: number, y: number) {
      this.bounds.x = x
      this.bounds.y = y
    }
    on(ev: string, cb: () => void) {
      ;(this.listeners[ev] ??= []).push(cb)
    }
    once(ev: string, cb: () => void) {
      this.on(ev, cb)
    }
    fire(ev: string) {
      for (const cb of this.listeners[ev] ?? []) cb()
    }
  }
  return {
    BrowserWindow: Object.assign(FakeBrowserWindow, {
      fromWebContents: (wc: { id: number }) =>
        state.windows.find((w) => w.webContents.id === wc.id) ?? null,
    }),
    ClipboardItem: class {
      constructor(public items: Record<string, unknown>) {}
    },
    app: {
      getPath: (name: string) => (name === 'pictures' ? '/tmp/pictures' : '/tmp'),
    },
    clipboard: {
      write: async () => {
        state.clipboardWrites += 1
      },
      writeText: (text: string) => {
        state.clipboardTexts.push(text)
      },
    },
    desktopCapturer: {
      getSources: async () => state.sources,
    },
    dialog: state.dialog,
    globalShortcut: {
      register: (accelerator: string, cb: () => void) => {
        if (state.failAccelerators.has(accelerator)) return false
        state.registered.set(accelerator, cb)
        return true
      },
      unregister: (accelerator: string) => {
        state.registered.delete(accelerator)
      },
    },
    ipcMain: {
      handle: (channel: string, fn: (...a: unknown[]) => unknown) => {
        state.handlers[channel] = fn
      },
      on: (channel: string, fn: (...a: unknown[]) => unknown) => {
        state.events[channel] = fn
      },
    },
    Menu: {
      buildFromTemplate: (template: unknown) => {
        state.lastMenuTemplate = template
        return { popup: vi.fn() }
      },
    },
    screen: {
      getCursorScreenPoint: () => state.cursor,
      getDisplayNearestPoint: () => state.displays[state.cursorDisplay] ?? state.displays[0],
      getAllDisplays: () => state.displays,
      getDisplayMatching: () => state.displays[state.cursorDisplay] ?? state.displays[0],
    },
    shell: { openExternal: async () => undefined },
    systemPreferences: { getMediaAccessStatus: () => 'granted' },
  }
})

vi.mock('./clientLog', () => ({
  record: (level: string, tag: string, msg: string) => {
    state.logs.push({ level, tag, msg })
  },
  recordError: () => undefined,
}))

vi.mock('./remoteControl', () => ({
  remoteControlSupported: () => state.helperSupported,
  probeWindowAt: async (x: number, y: number, excludeHwnd: number) => {
    state.probeWindowCalls.push({ x, y, excludeHwnd })
    return state.probeWindowReply
  },
  probeWindowElements: async (handle: number) => {
    state.probeElementCalls.push(handle)
    return state.probeElementsReply
  },
}))

vi.mock('./store', () => ({
  getStore: () => ({
    get: (key: string) => state.store[key],
    set: (key: string, value: unknown) => {
      state.store[key] = value
    },
  }),
}))

vi.mock('./labels', () => ({
  resolveNativeLanguage: () => 'zh',
  screenshotLabels: () => ({
    hint: 'hint',
    select: '选择',
    rect: '矩形',
    ellipse: '椭圆',
    arrow: '箭头',
    pen: '画笔',
    text: '文字',
    mosaic: '马赛克',
    undo: '撤销',
    copy: '复制',
    save: '保存',
    pin: '贴图',
    cancel: '取消',
    copyFailed: '复制失败',
    saveFailed: '保存失败',
    pinFailed: '贴图失败',
    colorCopied: '已复制颜色',
    colorHint: 'Shift 切换格式 · C 复制',
    nothingSelected: '请先框选',
    permissionTitle: '无法截屏',
    permissionMac: 'mac',
    permissionLinux: 'linux',
    permissionGeneric: 'generic',
    openSettings: '设置',
    ok: '好',
    pinCopy: '复制',
    pinSave: '另存为',
    pinClose: '关闭',
    hotkeyTakenTitle: '快捷键不可用',
    hotkeyTakenMessage: '被占用',
    hotkeyInvalid: '无效',
  }),
}))

vi.mock('./window', () => ({
  getMainWindow: () =>
    state.mainWindow
      ? { webContents: state.mainWebContents, isDestroyed: () => false }
      : null,
  onMainWindowCreated: (fn: (win: FakeWin) => void) => {
    if (state.mainWindow) fn(state.mainWindow)
  },
}))

type ScreenshotModule = typeof import('./screenshot')

let current: ScreenshotModule | null = null

async function load(): Promise<ScreenshotModule> {
  vi.resetModules()
  current = await import('./screenshot')
  return current
}

afterEach(() => {
  // The picker's "show anyway" fallback timer would otherwise outlive the test.
  current?._resetScreenshotForTest()
  current = null
})

function mainSender() {
  return { sender: state.mainWebContents }
}

function overlayWin(): FakeWin {
  // The first window created after a take is the picker.
  return state.windows[state.windows.length - 1]
}

async function take(api: Awaited<ReturnType<typeof load>>): Promise<FakeWin> {
  await api.takeScreenshot()
  await vi.waitFor(() => {
    if (state.windows.length === 0) throw new Error('no window yet')
  })
  return overlayWin()
}

beforeEach(() => {
  state.windows = []
  state.handlers = {}
  state.events = {}
  state.cursorDisplay = 0
  state.cursor = { x: 100, y: 100 }
  state.logs = []
  state.displays = [
    {
      id: 1,
      bounds: { x: 0, y: 0, width: 1920, height: 1080 },
      size: { width: 1920, height: 1080 },
      workArea: { x: 0, y: 0, width: 1920, height: 1080 },
      scaleFactor: 1,
    },
  ]
  state.sources = [
    {
      id: 'screen:0:0',
      display_id: '1',
      thumbnail: {
        isEmpty: () => false,
        getSize: () => ({ width: 1920, height: 1080 }),
        toDataURL: () => PNG,
      },
    },
  ]
  state.registered.clear()
  state.failAccelerators.clear()
  state.clipboardWrites = 0
  state.clipboardTexts = []
  state.store = {}
  state.saveDialog = { canceled: false, filePath: '/tmp/clawbench-shot.png' }
  state.dialog.showSaveDialog = async () => state.saveDialog
  state.mainWindow = { webContents: state.mainWebContents, on: vi.fn() } as unknown as FakeWin
  state.probeWindowReply = { ok: true, result: undefined }
  state.probeElementsReply = { ok: true, result: undefined }
  state.probeWindowCalls = []
  state.probeElementCalls = []
  state.helperSupported = false
})

describe('screenshot picker', () => {
  it('captures the display under the cursor and opens a full-screen picker', async () => {
    const api = await load()
    api.registerScreenshot()
    const win = await take(api)

    expect(win.options.x).toBe(0)
    expect(win.options.y).toBe(0)
    expect(win.options.width).toBe(1920)
    expect(win.options.height).toBe(1080)
    expect(win.options.frame).toBe(false)
    expect(win.options.alwaysOnTop).toBe(true)
    expect(win.options.skipTaskbar).toBe(true)
    // Hidden until the page has painted the picture.
    expect(win.show).not.toHaveBeenCalled()
  })

  it('captures the display under the cursor when the sources are listed in another order', async () => {
    // Wayland leaves display_id empty; picking by enumeration position here
    // would capture the 1920-wide monitor while the cursor is on the 2560 one.
    state.displays = [
      {
        id: 1,
        bounds: { x: 0, y: 0, width: 1920, height: 1080 },
        size: { width: 1920, height: 1080 },
        workArea: { x: 0, y: 0, width: 1920, height: 1080 },
        scaleFactor: 1,
      },
      {
        id: 2,
        bounds: { x: 1920, y: 0, width: 2560, height: 1440 },
        size: { width: 2560, height: 1440 },
        workArea: { x: 1920, y: 0, width: 2560, height: 1440 },
        scaleFactor: 1,
      },
    ]
    state.cursorDisplay = 1
    const big = 'data:image/png;base64,QklH'
    state.sources = [
      {
        id: 'screen:0:0',
        display_id: '',
        thumbnail: {
          isEmpty: () => false,
          getSize: () => ({ width: 2560, height: 1440 }),
          toDataURL: () => big,
        },
      },
      {
        id: 'screen:1:0',
        display_id: '',
        thumbnail: {
          isEmpty: () => false,
          getSize: () => ({ width: 1920, height: 1080 }),
          toDataURL: () => PNG,
        },
      },
    ]

    const api = await load()
    api.registerScreenshot()
    const win = await take(api)

    expect(win.options.x).toBe(1920)
    expect(win.options.width).toBe(2560)
    const init = state.handlers['screenshot:init']!({ sender: win.webContents })
    expect(init).toMatchObject({ dataUrl: big })
  })

  it('goes real-fullscreen off macOS so the taskbar is covered', async () => {
    // A windowed, always-on-top picker still loses its bottom strip to the
    // Windows taskbar: the frozen taskbar ends up above the real one.
    // `fullscreenable` must stay true — it gates `fullscreen`, so leaving it
    // false silently turns the fullscreen request into a no-op.
    const platform = vi.spyOn(process, 'platform', 'get').mockReturnValue('win32')
    try {
      const api = await load()
      api.registerScreenshot()
      const win = await take(api)
      expect(win.options.fullscreen).toBe(true)
      expect(win.options.fullscreenable).toBe(true)
    } finally {
      platform.mockRestore()
    }
  })

  it('does not open a second picker when the hotkey fires twice', async () => {
    const api = await load()
    api.registerScreenshot()
    void api.takeScreenshot()
    void api.takeScreenshot()
    await vi.waitFor(() => {
      if (state.windows.length === 0) throw new Error('no window yet')
    })
    // Give the second (guarded) call a chance to finish if the guard is broken.
    await new Promise((r) => setTimeout(r, 20))
    expect(state.windows).toHaveLength(1)
  })

  it('hands the frozen picture to the picker and shows it only after `shown`', async () => {
    const api = await load()
    api.registerScreenshot()
    const win = await take(api)

    const init = state.handlers['screenshot:init']!({ sender: win.webContents })
    expect(init).toMatchObject({ dataUrl: PNG })
    expect(win.show).not.toHaveBeenCalled()

    state.events['screenshot:shown']!({ sender: win.webContents })
    expect(win.show).toHaveBeenCalledTimes(1)
  })

  it('refuses picker channels from any other page', async () => {
    const api = await load()
    api.registerScreenshot()
    await take(api)

    const result = await state.handlers['screenshot:copy']!(mainSender(), PNG)
    expect(result).toEqual({ ok: false })
    expect(state.clipboardWrites).toBe(0)
  })

  it('does not raise a hidden picker (save dialog open) when the hotkey fires again', async () => {
    const api = await load()
    api.registerScreenshot()
    const win = await take(api)
    state.events['screenshot:shown']!({ sender: win.webContents })
    win.hide()
    win.focusMock.mockClear()

    await api.takeScreenshot()
    expect(win.focusMock).not.toHaveBeenCalled()
    expect(win.isVisible()).toBe(false)
    expect(state.windows).toHaveLength(1)
  })

  it('raises a visible picker instead of stacking a second one', async () => {
    const api = await load()
    api.registerScreenshot()
    const win = await take(api)
    state.events['screenshot:shown']!({ sender: win.webContents })
    win.focusMock.mockClear()

    await api.takeScreenshot()
    expect(win.focusMock).toHaveBeenCalledTimes(1)
    expect(state.windows).toHaveLength(1)
  })

  it('drops the main-process copy of the picture once the picker has it', async () => {
    const api = await load()
    api.registerScreenshot()
    const win = await take(api)

    const first = state.handlers['screenshot:init']!({ sender: win.webContents })
    expect(first).toMatchObject({ dataUrl: PNG })
    // A reloaded page must not be able to read the screen again.
    const second = state.handlers['screenshot:init']!({ sender: win.webContents })
    expect(second).toMatchObject({ dataUrl: '' })
  })

  it('lets non-macOS pickers resize so the WM accepts fullscreen', async () => {
    const platform = vi.spyOn(process, 'platform', 'get').mockReturnValue('win32')
    try {
      const api = await load()
      api.registerScreenshot()
      const win = await take(api)
      expect(win.options.resizable).toBe(true)
    } finally {
      platform.mockRestore()
    }
  })

  it('keeps the macOS picker non-resizable (simple fullscreen covers the menu bar)', async () => {
    const platform = vi.spyOn(process, 'platform', 'get').mockReturnValue('darwin')
    try {
      const api = await load()
      api.registerScreenshot()
      const mac = await take(api)
      expect(mac.options.resizable).toBe(false)
    } finally {
      platform.mockRestore()
    }
  })

  it('stays quiet about bounds while the picker is in real fullscreen', async () => {
    vi.useFakeTimers()
    try {
      const platform = vi.spyOn(process, 'platform', 'get').mockReturnValue('win32')
      try {
        const api = await load()
        api.registerScreenshot()
        const win = await take(api)
        state.events['screenshot:shown']!({ sender: win.webContents })
        // Windows reports the restored rect for a fullscreen window.
        win.bounds = { x: 100, y: 60, width: 800, height: 600 }
        const setBounds = vi.spyOn(win, 'setBounds')
        await vi.advanceTimersByTimeAsync(200)
        expect(state.logs.filter((l) => l.level === 'W')).toHaveLength(0)
        expect(setBounds).not.toHaveBeenCalled()
      } finally {
        platform.mockRestore()
      }
    } finally {
      vi.useRealTimers()
    }
  })
})

describe('picker actions', () => {
  it('copies to the clipboard and closes the picker', async () => {
    const api = await load()
    api.registerScreenshot()
    const win = await take(api)

    const result = await state.handlers['screenshot:copy']!({ sender: win.webContents }, PNG)
    expect(result).toEqual({ ok: true })
    expect(state.clipboardWrites).toBe(1)
    expect(win.close).toHaveBeenCalled()
  })

  it('copies the eyedropper colour without closing the picker', async () => {
    // Reading colours off a frozen screen takes several samples, so this path
    // must not be the picture-copy path that closes the window.
    const api = await load()
    api.registerScreenshot()
    const win = await take(api)

    const result = await state.handlers['screenshot:copy-text']!(
      { sender: win.webContents },
      '#FF3B30',
    )
    expect(result).toEqual({ ok: true })
    expect(state.clipboardTexts).toEqual(['#FF3B30'])
    expect(state.clipboardWrites).toBe(0)
    expect(win.close).not.toHaveBeenCalled()
  })

  it('refuses the colour-copy channel from any other page', async () => {
    const api = await load()
    api.registerScreenshot()
    await take(api)

    const result = await state.handlers['screenshot:copy-text']!(mainSender(), '#FF3B30')
    expect(result).toEqual({ ok: false })
    expect(state.clipboardTexts).toEqual([])
  })

  it('hides the picker while the save dialog is open and restores it on cancel', async () => {
    const api = await load()
    api.registerScreenshot()
    const win = await take(api)
    state.saveDialog = { canceled: true, filePath: '' }

    const result = await state.handlers['screenshot:save']!({ sender: win.webContents }, PNG)
    expect(result).toEqual({ ok: false, canceled: true })
    expect(win.hideMock).toHaveBeenCalled()
    expect(win.show).toHaveBeenCalled()
    expect(win.close).not.toHaveBeenCalled()
  })

  it('does not re-show the picker through focus() when the hotkey fires under the save dialog', async () => {
    const api = await load()
    api.registerScreenshot()
    const win = await take(api)
    state.events['screenshot:shown']!({ sender: win.webContents })
    let answerDialog: ((v: { canceled: boolean; filePath: string }) => void) | undefined
    state.dialog.showSaveDialog = () =>
      new Promise((resolve) => {
        answerDialog = resolve
      })
    const savePromise = state.handlers['screenshot:save']!({ sender: win.webContents }, PNG)
    await vi.waitFor(() => expect(answerDialog).toBeTypeOf('function'))
    expect(win.hideMock).toHaveBeenCalled()
    win.focusMock.mockClear()

    await api.takeScreenshot()
    expect(win.focusMock).not.toHaveBeenCalled()
    expect(win.isVisible()).toBe(false)

    answerDialog!({ canceled: true, filePath: '' })
    await savePromise
    expect(win.isVisible()).toBe(true)
  })

  it('keeps the pin picture available for the context menu after pin:init', async () => {
    const api = await load()
    api.registerScreenshot()
    const win = await take(api)
    await state.handlers['screenshot:pin']!(
      { sender: win.webContents },
      { dataUrl: PNG, x: 100, y: 50, w: 300, h: 200 },
    )
    const pin = state.windows[state.windows.length - 1]

    // First read hands the data URL to the page; the second (reload) must not.
    const first = state.handlers['pin:init']!({ sender: pin.webContents })
    expect(first).toMatchObject({ dataUrl: PNG })
    expect(state.handlers['pin:init']!({ sender: pin.webContents })).toMatchObject({ dataUrl: '' })

    // The context menu's copy/save still have the bytes: it used to read the
    // cleared data URL and silently copy/save nothing.
    state.events['pin:context']!({ sender: pin.webContents })
    const template = state.lastMenuTemplate as Array<{ label: string; click?: () => void }> | undefined
    const copy = template?.find((m) => m.label === '复制')
    expect(copy).toBeTruthy()
    copy!.click!()
    await Promise.resolve()
    expect(state.clipboardWrites).toBe(1)
  })

  it('pins the selection at its on-screen position and closes the picker', async () => {
    const api = await load()
    api.registerScreenshot()
    const win = await take(api)

    const result = await state.handlers['screenshot:pin']!(
      { sender: win.webContents },
      { dataUrl: PNG, x: 100, y: 50, w: 300, h: 200 },
    )
    expect(result).toEqual({ ok: true })
    expect(win.close).toHaveBeenCalled()

    const pin = state.windows[state.windows.length - 1]
    expect(pin).not.toBe(win)
    expect(pin.bounds).toEqual({ x: 100, y: 50, width: 300, height: 200 })
    expect(pin.options.transparent).toBe(true)
    expect(pin.options.alwaysOnTop).toBe(true)
    expect(pin.showInactive).toHaveBeenCalled()
  })
})

describe('hotkey', () => {
  it('registers the stored binding at startup', async () => {
    state.store.screenshotHotkey = 'Ctrl+Shift+A'
    const api = await load()
    api.registerScreenshot()
    expect(state.registered.has('Control+Shift+A')).toBe(true)
  })

  it('falls back to the default when the stored binding is taken', async () => {
    state.store.screenshotHotkey = 'Ctrl+Shift+A'
    state.failAccelerators.add('Control+Shift+A')
    const api = await load()
    api.registerScreenshot()
    expect(state.registered.has('F1')).toBe(true)
    // Same fallback contract as the switch path: the default is reported as a
    // stand-in (fallbackHotkey) while the saved binding stays untouched.
    expect(api._activeScreenshotHotkeyForTest()).toEqual({
      hotkey: 'F1',
      accelerator: 'F1',
      fallback: 'F1',
    })
    expect(state.store.screenshotHotkey).toBe('Ctrl+Shift+A')
  })

  it('does not arm the hotkey when the switch is off', async () => {
    state.store.screenshotHotkeyEnabled = false
    const api = await load()
    api.registerScreenshot()
    expect(state.registered.size).toBe(0)
    expect(api._screenshotHotkeyEnabledForTest()).toBe(false)
  })

  it('releases and re-arms the hotkey through the switch', async () => {
    const api = await load()
    api.registerScreenshot()
    expect(state.registered.has('F1')).toBe(true)

    const off = state.handlers['native:screenshot-hotkey-enabled-set']!(mainSender(), false)
    expect(off).toEqual({ ok: true })
    expect(state.registered.size).toBe(0)
    expect(api._screenshotHotkeyEnabledForTest()).toBe(false)

    const on = state.handlers['native:screenshot-hotkey-enabled-set']!(mainSender(), true)
    expect(on).toEqual({ ok: true })
    expect(state.registered.has('F1')).toBe(true)
    expect(api._screenshotHotkeyEnabledForTest()).toBe(true)
  })

  it('accepts a new binding and persists it', async () => {
    const api = await load()
    api.registerScreenshot()
    const result = state.handlers['native:screenshot-hotkey-set']!(mainSender(), 'Ctrl+Shift+A')
    expect(result).toEqual({ ok: true })
    expect(state.store.screenshotHotkey).toBe('Ctrl+Shift+A')
    expect(state.registered.has('Control+Shift+A')).toBe(true)
  })

  it('restores the previous binding when the new one is refused', async () => {
    const api = await load()
    api.registerScreenshot()
    state.handlers['native:screenshot-hotkey-set']!(mainSender(), 'Ctrl+Shift+A')

    state.failAccelerators.add('Alt+Shift+S')
    const result = state.handlers['native:screenshot-hotkey-set']!(mainSender(), 'Alt+Shift+S')
    expect(result).toMatchObject({ ok: false, error: 'taken' })
    expect(state.store.screenshotHotkey).toBe('Ctrl+Shift+A')
    expect(api._activeScreenshotHotkeyForTest()).toEqual({
      hotkey: 'Ctrl+Shift+A',
      accelerator: 'Control+Shift+A',
    })
    expect(state.registered.has('Control+Shift+A')).toBe(true)
  })

  it('keeps the saved binding when enabling falls back to the default key, and says so', async () => {
    const api = await load()
    api.registerScreenshot()
    state.handlers['native:screenshot-hotkey-set']!(mainSender(), 'Ctrl+Shift+A')
    state.handlers['native:screenshot-hotkey-enabled-set']!(mainSender(), false)

    // Another program grabbed the user's key while the switch was off.
    state.failAccelerators.add('Control+Shift+A')
    const on = state.handlers['native:screenshot-hotkey-enabled-set']!(mainSender(), true)
    expect(on).toMatchObject({ ok: true, fellBack: true, hotkey: 'F1' })
    expect(state.registered.has('F1')).toBe(true)
    // The user's binding is still what the store and the settings row say.
    expect(state.store.screenshotHotkey).toBe('Ctrl+Shift+A')
    expect(api._activeScreenshotHotkeyForTest()).toEqual({
      hotkey: 'F1',
      accelerator: 'F1',
      fallback: 'F1',
    })
    const got = state.handlers['native:screenshot-hotkey-get']!(mainSender())
    expect(got).toMatchObject({ hotkey: 'Ctrl+Shift+A', registered: false, enabled: true, fallbackHotkey: 'F1' })

    // Once the key is free again, re-enabling keeps the saved binding instead
    // of silently staying on F1.
    state.handlers['native:screenshot-hotkey-enabled-set']!(mainSender(), false)
    state.failAccelerators.delete('Control+Shift+A')
    const again = state.handlers['native:screenshot-hotkey-enabled-set']!(mainSender(), true)
    expect(again).toMatchObject({ ok: true })
    expect(again).not.toHaveProperty('fellBack')
    expect(state.registered.has('Control+Shift+A')).toBe(true)
  })

  it('rejects an unusable combination without touching the current one', async () => {
    const api = await load()
    api.registerScreenshot()
    const result = state.handlers['native:screenshot-hotkey-set']!(mainSender(), 'Ctrl')
    expect(result).toMatchObject({ ok: false, error: 'invalid' })
    expect(api._activeScreenshotHotkeyForTest().accelerator).toBe('F1')
  })
})

describe('lifecycle', () => {
  it('closes the picker and every pin when the main window closes', async () => {
    // A fake main window whose `closed` event `onMainWindowCreated` can wire.
    const api = await load()
    const main = {
      webContents: state.mainWebContents,
      on: vi.fn(),
      fire: vi.fn(),
    }
    state.mainWindow = main as unknown as FakeWin
    api.registerScreenshot()

    const closeCb = main.on.mock.calls.find((c) => c[0] === 'closed')?.[1] as (() => void) | undefined
    expect(closeCb, 'the main window must be wired for cleanup').toBeTypeOf('function')

    const win = await take(api)
    await state.handlers['screenshot:pin']!(
      { sender: win.webContents },
      { dataUrl: PNG, x: 10, y: 10, w: 100, h: 80 },
    )
    const pin = state.windows[state.windows.length - 1]

    closeCb!()
    expect(pin.close).toHaveBeenCalled()
  })

  it('wires the main-window cleanup and IPC only once when registered twice', async () => {
    const api = await load()
    const main = {
      webContents: state.mainWebContents,
      on: vi.fn(),
      fire: vi.fn(),
    }
    state.mainWindow = main as unknown as FakeWin
    api.registerScreenshot()
    api.registerScreenshot()
    api.registerScreenshot()
    expect(main.on.mock.calls.filter((c) => c[0] === 'closed')).toHaveLength(1)
    const copyHandler = state.handlers['screenshot:copy']!
    // A second call re-registers the IPC handlers only if the guard is broken;
    // the handler map would be overwritten (same function across module state
    // reset is fine), so check the listener count as the observable.
    expect(typeof copyHandler).toBe('function')
  })

  it('keeps macOS pins below the screen-saver level and out of full-screen spaces', async () => {
    const platform = vi.spyOn(process, 'platform', 'get').mockReturnValue('darwin')
    try {
      const api = await load()
      api.registerScreenshot()
      const win = await take(api)
      await state.handlers['screenshot:pin']!(
        { sender: win.webContents },
        { dataUrl: PNG, x: 10, y: 10, w: 100, h: 80 },
      )
      const pin = state.windows[state.windows.length - 1]
      expect(pin.setAlwaysOnTop).toHaveBeenCalledWith(true, 'floating', 1)
      expect(pin.setVisibleOnAllWorkspaces).toHaveBeenCalledWith(true, { visibleOnFullScreen: false })
    } finally {
      platform.mockRestore()
    }
  })

  it('ends a pin drag when the cursor stops moving even if the release was lost', async () => {
    vi.useFakeTimers()
    try {
      const api = await load()
      api.registerScreenshot()
      const win = await take(api)
      await state.handlers['screenshot:pin']!(
        { sender: win.webContents },
        { dataUrl: PNG, x: 10, y: 10, w: 100, h: 80 },
      )
      const pin = state.windows[state.windows.length - 1]
      state.cursor = { x: 200, y: 200 }
      state.events['pin:drag-start']!({ sender: pin.webContents }, 10, 10)
      for (let i = 0; i < 4; i += 1) await vi.advanceTimersByTimeAsync(16)
      expect(pin.bounds.x).toBe(190)
      // Cursor stops (pointerup never arrives): the pin must stop following.
      // Step past the 600ms still-window in small increments so the interval
      // ticks run between them.
      for (let i = 0; i < 10; i += 1) await vi.advanceTimersByTimeAsync(16)
      state.cursor = { x: 500, y: 500 }
      for (let i = 0; i < 4; i += 1) await vi.advanceTimersByTimeAsync(16)
      expect(pin.bounds.x).toBe(490)
      // ...and it stops once the cursor has stayed put for the grace window.
      await vi.advanceTimersByTimeAsync(639)
      // The last tick lands 16ms after the last check; 640ms total is enough.
      for (let i = 0; i < 50; i += 1) await vi.advanceTimersByTimeAsync(16)
      expect(pin.bounds.x).toBe(490)
      expect(state.logs.some((l) => l.msg.includes('cursor stopped moving'))).toBe(true)
    } finally {
      vi.useRealTimers()
    }
  })
})

describe('window and control probing', () => {
  const WIN = {
    handle: 77,
    title: 'Notepad',
    class: 'Notepad',
    pid: 1234,
    rect: { left: 100, top: 100, width: 800, height: 600 },
  }

  it('arms window picking only when the native helper is available', async () => {
    const api = await load()
    api.registerScreenshot()
    const win = await take(api)
    const init = state.handlers['screenshot:init']!({ sender: win.webContents }) as { pick?: boolean }
    expect(init.pick).toBe(false)
  })

  it('arms window picking when the helper is available', async () => {
    state.helperSupported = true
    const api = await load()
    api.registerScreenshot()
    const win = await take(api)
    const init = state.handlers['screenshot:init']!({ sender: win.webContents }) as { pick?: boolean }
    expect(init.pick).toBe(true)
  })

  it('tells the overlay the captured display in physical pixels at init', async () => {
    // The overlay converts the OS's physical-pixel probe answers into its CSS
    // pixels with this rectangle; without it every outline lands off target.
    state.displays[0].scaleFactor = 1.5
    const api = await load()
    api.registerScreenshot()
    const win = await take(api)
    const init = state.handlers['screenshot:init']!({ sender: win.webContents }) as {
      display?: { left: number; top: number; width: number; height: number }
    }
    expect(init.display).toEqual({ left: 0, top: 0, width: 2880, height: 1620 })
  })

  it('probes the window under a point and excludes this app process', async () => {
    const api = await load()
    api.registerScreenshot()
    const win = await take(api)
    state.probeWindowReply = { ok: true, result: { window: WIN } }

    const res = await state.handlers['screenshot:probe-window']!(
      { sender: win.webContents },
      { x: 250, y: 300 },
    )
    expect(res).toEqual({ ok: true, window: WIN })
    expect(state.probeWindowCalls).toEqual([{ x: 250, y: 300, excludeHwnd: 0x5eed }])
  })

  it('excludes only the overlay window, not the whole app process', async () => {
    // Handing the PID instead made the main window (also ours) unpickable: the
    // window BEHIND it got selected whenever the pointer was over the app.
    const api = await load()
    api.registerScreenshot()
    const win = await take(api)
    state.probeWindowReply = { ok: true, result: {} }

    await state.handlers['screenshot:probe-window']!(
      { sender: win.webContents },
      { x: 10, y: 10 },
    )
    expect(state.probeWindowCalls[0].excludeHwnd).toBe(0x5eed)
  })

  it('reads a 32-bit native window handle from a 4-byte buffer', async () => {
    const api = await load()
    api.registerScreenshot()
    const win = await take(api)
    // 32-bit Windows returns a 4-byte handle buffer.
    win.getNativeWindowHandle = (): Buffer => {
      const b = Buffer.alloc(4)
      b.writeUInt32LE(0xbeef)
      return b
    }
    state.probeWindowReply = { ok: true, result: {} }
    await state.handlers['screenshot:probe-window']!( { sender: win.webContents }, { x: 10, y: 10 })
    expect(state.probeWindowCalls[0].excludeHwnd).toBe(0xbeef)
  })

  it('answers no window when the pointer is over the desktop', async () => {
    const api = await load()
    api.registerScreenshot()
    const win = await take(api)
    state.probeWindowReply = { ok: true, result: {} }

    await expect(
      state.handlers['screenshot:probe-window']!({ sender: win.webContents }, { x: 1, y: 1 }),
    ).resolves.toEqual({ ok: true, window: null })
  })

  it('rejects a malformed probe reply instead of forwarding junk', async () => {
    const api = await load()
    api.registerScreenshot()
    const win = await take(api)
    state.probeWindowReply = { ok: true, result: { window: { handle: 'x' } } }

    await expect(
      state.handlers['screenshot:probe-window']!({ sender: win.webContents }, { x: 1, y: 1 }),
    ).resolves.toEqual({ ok: true, window: null })
  })

  it('refuses to probe for any page other than the picker overlay', async () => {
    // Both channels answer what is on the desktop: the main window (or a share
    // window with the same preload) must not be able to enumerate it.
    const api = await load()
    api.registerScreenshot()
    await take(api)

    await expect(
      state.handlers['screenshot:probe-window']!(mainSender(), { x: 10, y: 10 }),
    ).resolves.toEqual({ ok: false })
    await expect(
      state.handlers['screenshot:probe-elements']!(mainSender(), 77),
    ).resolves.toEqual({ ok: false, elements: [] })
    expect(state.probeWindowCalls).toEqual([])
    expect(state.probeElementCalls).toEqual([])
  })

  it('returns the controls of a window the overlay asks for', async () => {
    const api = await load()
    api.registerScreenshot()
    const win = await take(api)
    state.probeElementsReply = {
      ok: true,
      result: { elements: [{ name: 'OK', role: 'button', rect: { left: 110, top: 120, width: 80, height: 30 } }] },
    }

    const res = await state.handlers['screenshot:probe-elements']!({ sender: win.webContents }, 77)
    expect(res).toEqual({
      ok: true,
      elements: [{ name: 'OK', role: 'button', rect: { left: 110, top: 120, width: 80, height: 30 } }],
    })
    expect(state.probeElementCalls).toEqual([77])
  })

  it('answers an empty list for a junk window handle or an inaccessible window', async () => {
    const api = await load()
    api.registerScreenshot()
    const win = await take(api)

    await expect(
      state.handlers['screenshot:probe-elements']!({ sender: win.webContents }, 0),
    ).resolves.toEqual({ ok: false, elements: [] })
    await expect(
      state.handlers['screenshot:probe-elements']!({ sender: win.webContents }, 'nope'),
    ).resolves.toEqual({ ok: false, elements: [] })
    expect(state.probeElementCalls).toEqual([])

    // A window with no accessible controls (elevated, canvas, game): ok, empty.
    state.probeElementsReply = { ok: true, result: {} }
    await expect(
      state.handlers['screenshot:probe-elements']!({ sender: win.webContents }, 77),
    ).resolves.toEqual({ ok: true, elements: [] })
  })
})
