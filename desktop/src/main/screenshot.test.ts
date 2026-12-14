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
  webContents: { id: number; send: ReturnType<typeof vi.fn> }
  bounds: { x: number; y: number; width: number; height: number }
  loadFile: ReturnType<typeof vi.fn>
  show: ReturnType<typeof vi.fn>
  showInactive: ReturnType<typeof vi.fn>
  hide: ReturnType<typeof vi.fn>
  focus: ReturnType<typeof vi.fn>
  close: ReturnType<typeof vi.fn>
  destroy: ReturnType<typeof vi.fn>
  setBounds: (b: { x: number; y: number; width: number; height: number }) => void
  getBounds: () => { x: number; y: number; width: number; height: number }
  setPosition: (x: number, y: number) => void
  isDestroyed: () => boolean
  fire: (ev: string) => void
}

const state = vi.hoisted(() => ({
  windows: [] as FakeWin[],
  handlers: {} as Record<string, (...a: unknown[]) => unknown>,
  events: {} as Record<string, (...a: unknown[]) => unknown>,
  cursorDisplay: 0,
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
  store: {} as Record<string, unknown>,
  saveDialog: { canceled: false, filePath: '/tmp/clawbench-shot.png' },
}))

vi.mock('electron', () => {
  let nextId = 1
  class FakeBrowserWindow {
    options: Record<string, unknown>
    webContents: { id: number; send: ReturnType<typeof vi.fn> }
    bounds: { x: number; y: number; width: number; height: number }
    private listeners: Record<string, Array<() => void>> = {}
    loadFile = vi.fn(async () => undefined)
    show = vi.fn()
    showInactive = vi.fn()
    hide = vi.fn()
    focus = vi.fn()
    close = vi.fn(() => {
      this.destroyed = true
      this.fire('closed')
    })
    destroy = vi.fn(() => {
      this.destroyed = true
      this.fire('closed')
    })
    private destroyed = false
    constructor(options: Record<string, unknown>) {
      this.options = options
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
    setAlwaysOnTop() {}
    setVisibleOnAllWorkspaces() {}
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
    },
    desktopCapturer: {
      getSources: async () => state.sources,
    },
    dialog: {
      showMessageBox: async () => ({ response: 1 }),
      showSaveDialog: async () => state.saveDialog,
    },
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
      buildFromTemplate: () => ({ popup: vi.fn() }),
    },
    screen: {
      getCursorScreenPoint: () => ({ x: 100, y: 100 }),
      getDisplayNearestPoint: () => state.displays[state.cursorDisplay] ?? state.displays[0],
      getAllDisplays: () => state.displays,
      getDisplayMatching: () => state.displays[state.cursorDisplay] ?? state.displays[0],
    },
    shell: { openExternal: async () => undefined },
    systemPreferences: { getMediaAccessStatus: () => 'granted' },
  }
})

vi.mock('./clientLog', () => ({ record: () => undefined, recordError: () => undefined }))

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
  state.store = {}
  state.saveDialog = { canceled: false, filePath: '/tmp/clawbench-shot.png' }
  state.mainWindow = { webContents: state.mainWebContents, on: vi.fn() } as unknown as FakeWin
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

  it('hides the picker while the save dialog is open and restores it on cancel', async () => {
    const api = await load()
    api.registerScreenshot()
    const win = await take(api)
    state.saveDialog = { canceled: true, filePath: '' }

    const result = await state.handlers['screenshot:save']!({ sender: win.webContents }, PNG)
    expect(result).toEqual({ ok: false, canceled: true })
    expect(win.hide).toHaveBeenCalled()
    expect(win.show).toHaveBeenCalled()
    expect(win.close).not.toHaveBeenCalled()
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
    expect(api._activeScreenshotHotkeyForTest()).toEqual({ hotkey: 'F1', accelerator: 'F1' })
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
})
