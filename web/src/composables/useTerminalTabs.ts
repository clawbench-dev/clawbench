import { ref, reactive, computed, markRaw, type Ref } from 'vue'
import { useTerminalSession, type TerminalErrorMessages } from './useTerminalSession'
import { useTerminalCommandLine, type CommandLineTracker } from './useTerminalCommandLine'
import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import { WebLinksAddon } from '@xterm/addon-web-links'
import type { Terminal as TerminalType } from '@xterm/xterm'
import { stripSyncOutput } from '@/utils/terminalSessionUtils'
import { confirmAndOpenExternalLink } from '@/utils/externalLinkClick'
import { DEFAULT_TERMINAL_MONO_STACK } from '@/utils/fontConfig'
import type { SavedTerminalTabs } from '@/utils/terminalProjectTabs'

export interface TerminalTab {
  id: string
  sessionId: string
  cwd: string
  title: string
  /** "local" (shell on the server), "ssh" (shell on another machine) or
   *  "serial" (a serial port on a device, raw bytes). */
  kind: 'local' | 'ssh' | 'serial'
  /** For SSH tabs: `user@host` as shown in the title; empty for local tabs. */
  sshTarget: string
  /** True when this tab received output while not being the active tab. */
  hasUnread: boolean
  session: ReturnType<typeof useTerminalSession>
  xterm: TerminalType | null
  fitAddon: FitAddon | null
  container: HTMLElement | null
  /** Reconstructs the line being typed, so a submitted command can be recorded.
   *  Per-tab because each shell has its own input buffer. */
  commandLine: CommandLineTracker
}

let tabCounter = 0

function generateTabId(): string {
  return `tab-${++tabCounter}-${Date.now()}`
}

/** Extract last directory segment from a path for tab title. */
function cwdToTitle(cwd: string): string {
  if (!cwd) return 'Terminal'
  const cleaned = cwd.replace(/\/+$/, '')
  const last = cleaned.split('/').pop() || ''
  return last || 'Terminal'
}

export function useTerminalTabs(
  getWsUrl: (cwd?: string, cols?: number, rows?: number, kind?: 'local' | 'ssh' | 'serial') => string,
  opts: {
    fontSize: Ref<number>
    /** CSS font-family stack for xterm. Defaults to a JetBrains-centric stack. */
    fontFamily?: Readonly<Ref<string>>
    getXtermTheme: () => Record<string, unknown>
    /** xterm 实例创建后回调（用于订阅选区变化等）。 */
    onTermCreated?: (term: TerminalType) => void
    errorMessages: TerminalErrorMessages
    /** Called when a tab is closed but the WS was already disconnected.
     *  The backend PTY session needs to be killed via HTTP API. */
    onCloseSessionViaHttp?: (sessionId: string) => void
    onExit?: (tabId: string) => void
    onError?: (tabId: string, message: string, code: string) => void
    /** Quick command marked auto_execute, fired on every PTY connect/reconnect. */
    autoExecCommand?: Readonly<Ref<{ command: string } | null>>
    onAutoExec?: (tabId: string, command: string) => void
    toast?: (msg: string, opts?: Record<string, unknown>) => void
    /** Transform keyboard input through modifier key processing (Ctrl/Alt/Shift combos) */
    processInput?: (data: string) => string
    /** Whether submitted commands should be reported for the history panel.
     *  The tracker keeps running regardless: feeding it is what keeps the
     *  line state consistent, only the report is gated. */
    shouldRecordHistory?: () => boolean
    /**
     * Returns a reason id when this line is destructive enough to confirm
     * before running, or null. Called at submit time, on the exact line the
     * shell is about to receive.
     */
    detectDanger?: (line: string) => string | null
    /** Invoked instead of executing a line `detectDanger` flagged. */
    onDangerousCommand?: (tabId: string, command: string, reason: string) => void
    /**
     * Tabs to rebuild instead of starting a fresh one (see
     * utils/terminalProjectTabs). Each entry reattaches to the backend session
     * it names — the shell kept running while the user was in another project.
     *
     * `null`/omitted means "this project has no snapshot" and an EMPTY `tabs`
     * array means "the user had closed every tab". Both start with NO tabs, so
     * the panel shows its empty state: opening the terminal never spawns a
     * shell the user did not ask for.
     */
    restore?: SavedTerminalTabs | null
  },
) {
  const tabs: Ref<TerminalTab[]> = ref([])
  const activeTabId = ref('')

  const activeTab = computed(() =>
    tabs.value.find((t) => t.id === activeTabId.value) || null,
  )

  function createXtermInstance(): { term: TerminalType; fit: FitAddon } {
    const term = new Terminal({
      theme: opts.getXtermTheme(),
      fontSize: opts.fontSize.value,
      fontFamily: opts.fontFamily?.value || DEFAULT_TERMINAL_MONO_STACK,
      cursorBlink: true,
      convertEol: false,
      scrollback: 5000,
      rightClickSelectsWord: true,
      // OSC 8 hyperlinks (`ls --hyperlink`, gh, cargo) never reach the
      // web-links addon — xterm's core link provider owns them and defaults to
      // its own confirm + `window.open`, i.e. the same dead click. Both paths
      // must end in the app's confirm-then-open dialog.
      linkHandler: {
        activate: (_event, text) => {
          void confirmAndOpenExternalLink(text)
        },
      },
    })
    const fit = new FitAddon()
    term.loadAddon(fit)
    // The addon's default handler is `window.open()`, which is a dead click in
    // both shells: the desktop window-open handler denies popups and the
    // Android WebView never calls setSupportMultipleWindows, so `window.open`
    // returns null and the tap does nothing (the hover underline still shows,
    // which is what makes it look broken rather than unsupported). Route
    // through the same confirm-then-open path as rendered markdown links.
    term.loadAddon(new WebLinksAddon((_event, uri) => {
      void confirmAndOpenExternalLink(uri)
    }))
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    ;(term as any).fitAddon = fit
    return { term, fit }
  }

  /**
   * Create a tab.
   *
   * `seed.sessionId` makes the tab reattach to an existing backend PTY instead
   * of opening a new shell — that is how a project switch brings its terminals
   * back. `seed.title` keeps the label the tab had (the cwd-derived fallback
   * would be the LAUNCH directory, which is not where the shell may be now).
   */
  function createTab(cwd?: string, seed?: {
    sessionId?: string
    title?: string
    kind?: 'local' | 'ssh' | 'serial'
    sshTarget?: string
  }): TerminalTab {
    const id = generateTabId()
    const resolvedCwd = cwd || ''
    const kind = seed?.kind === 'ssh' ? 'ssh' : seed?.kind === 'serial' ? 'serial' : 'local'
    const title = seed?.title || cwdToTitle(resolvedCwd)
    // The WS URL carries kind=ssh for an SSH tab so a reconnect to a session
    // that is GONE is refused by the server (ssh_session_ended) instead of
    // starting a local shell in its place.
    const session = useTerminalSession(
      () => getWsUrl(resolvedCwd, term.cols, term.rows, kind),
      opts.errorMessages,
    )
    // Seed the id BEFORE anything can connect: `connect()` builds the WS URL
    // from it, so a late assignment would open a second shell instead.
    if (seed?.sessionId) session.sessionId.value = seed.sessionId
    const { term, fit } = createXtermInstance()

    // Mark xterm/addon instances as raw so Vue's reactive() does NOT wrap
    // them in a Proxy.  xterm.js accesses internal services (coreService,
    // bufferService, renderService…) via `this` — a Proxy intercepts every
    // property access, which can break the rendering pipeline for TUI apps
    // that use alternate screen buffers and rapid updates (e.g. OpenCode).
    const tab = reactive<TerminalTab>({
      id,
      sessionId: seed?.sessionId || '',
      cwd: resolvedCwd,
      title,
      kind,
      sshTarget: seed?.sshTarget || '',
      hasUnread: false,
      session,
      xterm: markRaw(term),
      fitAddon: markRaw(fit),
      container: null,
      // markRaw: this is a plain closure object, nothing in it is reactive, and
      // proxying it would only add overhead on every keystroke.
      commandLine: markRaw(useTerminalCommandLine()),
    })

    opts.onTermCreated?.(term)

    // Wire session callbacks
    // On reconnect, the backend sends a replay buffer and suppresses output
    // until the first HandleResize (triggered by fit()). This prevents the
    // duplicate prompt from SIGWINCH overwriting the replay data.
    // Strip DEC mode 2026 (Synchronized Output) from PTY output before
    // writing to xterm.js. TUI apps (vim, OpenCode/Bubble Tea) send
    // \x1b[?2026h before each rendered frame and \x1b[?2026l after.
    // xterm.js buffers all rendering while mode 2026 is active, only
    // flushing on mode-off or a 1-second safety timeout.  In a remote
    // terminal the round-trip latency and WriteBuffer's 12 ms time-slicing
    // can cause the safety timeout to fire while the next \x1b[?2026h is
    // already queued — the renderer sees sync-on again and skips the
    // frame, leaving the alternate screen frozen (key input reaches the
    // PTY but the response is never rendered).  Stripping the sequences
    // is safe: the local xterm.js renderer has no perceptible benefit
    // from batched updates since we are streaming data over a WebSocket.
    session.setCallbacks({
      onOutput: (data: string) => {
        // Mark tab as having unread output when it's not the active tab.
        if (tab.id !== activeTabId.value) {
          tab.hasUnread = true
        }
        term.write(stripSyncOutput(data))
      },
      onReplay: (data: string) => {
        // Fit FIRST to establish correct dimensions before writing replay.
        // If we write replay data at old dimensions then fit(), xterm
        // reflows the content to new dimensions, breaking cursor positions
        // and line alignment from the replay data → misalignment & offset.
        try { fit.fit() } catch { /* ignore */ }
        // Now reset and write replay at the correct dimensions
        term.reset()
        term.write(stripSyncOutput(data))
        // Delay replay_done to ensure the SIGWINCH-induced prompt redraw
        // (triggered by the fit() above → resize → SIGWINCH) has been
        // fully processed and suppressed by the backend before we tell it
        // to stop suppressing. Without this delay, replay_done can arrive
        // before the shell's SIGWINCH response, causing suppressOutput to
        // be cleared too early and the redraw to leak through as duplicate
        // content.
        setTimeout(() => {
          session.sendReplayDone()
        }, 50)
      },
      onStatus: (status: { running: boolean; cwd: string; sessionId?: string }) => {
        // `tab.sessionId` is a separate copy of `session.sessionId` and was only
        // ever written by explicit syncTabSessionId() calls. On the FIRST
        // connect those run before the server's status message arrives
        // (connect() resolves on socket open, while the session id only comes
        // with this message), so the copy was left empty and stayed that way
        // until some unrelated path happened to re-sync it. Consumers like the
        // drag-drop upload and the "open current directory" button read this
        // copy, so a stale empty value silently broke them. The status message
        // is the authoritative source — take it here.
        if (status.sessionId) tab.sessionId = status.sessionId
        if (status.cwd) {
          tab.cwd = status.cwd
          // Only a local shell's title follows its cwd; SSH/serial tabs were
          // seeded with a meaningful title (host / mapping name) and the
          // status cwd is just the backend process's directory.
          if (kind === 'local') tab.title = cwdToTitle(status.cwd)
        }
        // Auto-execute the configured quick command on every connect/reconnect.
        // The backend sends one 'status' message per Connect(), so firing here
        // re-runs the command both on the initial connect and on reconnects.
        const cmd = opts.autoExecCommand?.value
        if (cmd) {
          opts.onAutoExec?.(id, cmd.command)
        }
      },
      onExit: () => {
        opts.onExit?.(id)
      },
      onError: (message: string, code: string) => {
        opts.onError?.(id, message, code)
      },
    })

    // Handle terminal input — transform through modifier key processing
    term.onData((data) => {
      const transformed = opts.processInput ? opts.processInput(data) : data
      if (!transformed) return
      // The submitted command goes BEFORE the newline reaches the PTY: the
      // backend checks that the foreground process is still the shell, and once
      // the shell starts the command it no longer is.
      const submitted = tab.commandLine.feed(transformed)
      if (submitted) {
        // Destructive commands are held back: the newline never reaches the PTY,
        // so the line stays on the shell's input line while the user decides.
        // The tracker is restored to the same line for the same reason.
        const danger = opts.detectDanger?.(submitted) ?? null
        if (danger) {
          tab.commandLine.setLine(submitted)
          opts.onDangerousCommand?.(id, submitted, danger)
          return
        }
        if (opts.shouldRecordHistory?.() !== false) session.sendCommand(submitted)
      }
      session.sendInput(transformed)
    })

    // Send resize to backend
    term.onResize(({ cols, rows }) => {
      session.sendResize(cols, rows)
    })

    // Watch session ID updates — synced manually via syncTabSessionId()

    tabs.value.push(tab as unknown as TerminalTab)
    activeTabId.value = id
    return tab as unknown as TerminalTab
  }

  function closeTab(id: string): { switchToId: string | null } {
    const idx = tabs.value.findIndex((t) => t.id === id)
    if (idx === -1) return { switchToId: null }

    const tab = tabs.value[idx]

    // Save sessionId and wsOpen before sendClose clears them
    const sessionId = tab.session.sessionId as unknown as string
    const wasOpen = tab.session.wsOpen as unknown as boolean

    // Kill PTY: send WS close message, or fall back to HTTP API if WS is disconnected
    tab.session.sendClose()
    if (sessionId && !wasOpen) {
      // WS was already closed — sendClose couldn't reach the backend.
      // Use HTTP API to kill the orphaned PTY session.
      opts.onCloseSessionViaHttp?.(sessionId)
    }

    // Dispose xterm
    if (tab.xterm) {
      tab.xterm.dispose()
    }

    // Remove from array
    tabs.value.splice(idx, 1)

    // If we closed the active tab, switch to adjacent
    if (tabs.value.length > 0 && activeTabId.value === id) {
      const newIdx = Math.min(idx, tabs.value.length - 1)
      activeTabId.value = tabs.value[newIdx].id
      tabs.value[newIdx].hasUnread = false
    }

    return { switchToId: tabs.value.length > 0 ? activeTabId.value : null }
  }

  function switchTab(id: string, options?: { focus?: boolean }) {
    const tab = tabs.value.find((t) => t.id === id)
    if (!tab) return

    activeTabId.value = id
    tab.hasUnread = false

    // Fit the newly active terminal after a tick (DOM needs to be visible)
    if (tab.fitAddon && tab.container) {
      requestAnimationFrame(() => {
        try {
          tab.fitAddon?.fit()
        } catch {
          // May fail if container is not yet visible
        }
      })
    }

    // Focus the terminal unless the caller opted out (e.g. mobile tab switch).
    if (options?.focus !== false) {
      tab.xterm?.focus()
    }
  }

  /** Update tab CWD and title (called when session status reports new cwd). */
  function updateTabCwd(id: string, cwd: string) {
    const tab = tabs.value.find((t) => t.id === id)
    if (tab) {
      tab.cwd = cwd
      tab.title = cwdToTitle(cwd)
    }
  }

  /** Sync session ID from session composable to tab record. */
  function syncTabSessionId(id: string) {
    const tab = tabs.value.find((t) => t.id === id)
    if (tab) {
      tab.sessionId = tab.session.sessionId as unknown as string
    }
  }

  /** Mount an xterm instance to its container element. */
  function mountTabXterm(tab: TerminalTab, container: HTMLElement) {
    if (!tab.xterm) return

    // Always record the container, even if xterm is already open
    tab.container = container

    if (tab.xterm.element) return // Already mounted

    tab.xterm.open(container)
    // Note: wheel/contextmenu handlers are added by TerminalPanelContent.mountTabToContainer()
  }

  /** Disconnect all tabs (called when terminal panel becomes inactive). */
  function disconnectAll() {
    for (const tab of tabs.value) {
      tab.session.disconnect()
      // Sync session ID after disconnect (it's preserved for reconnect)
      syncTabSessionId(tab.id)
    }
  }

  /** Connect a specific tab (called when switching to it or panel becomes active). */
  async function connectTab(id: string) {
    const tab = tabs.value.find((t) => t.id === id)
    if (!tab) return

    syncTabSessionId(tab.id)

    if ((tab.session.connectionState as unknown as string) === 'disconnected') {
      try {
        await tab.session.connect()
        syncTabSessionId(tab.id)
      } catch {
        // Error will be shown via overlay
      }
    }
  }

  /** Connect the active tab (called when panel becomes active). */
  async function connectActiveTab() {
    if (activeTab.value) {
      await connectTab(activeTab.value.id)
    }
  }

  /** Dispose all tabs (called on component unmount). */
  function disposeAll() {
    for (const tab of tabs.value) {
      const sessionId = tab.session.sessionId as unknown as string
      const wasOpen = tab.session.wsOpen as unknown as boolean
      tab.session.sendClose()
      // If WS was disconnected, sendClose couldn't reach the backend.
      // Use HTTP API to kill the PTY session.
      if (sessionId && !wasOpen) {
        opts.onCloseSessionViaHttp?.(sessionId)
      }
      if (tab.xterm) {
        tab.xterm.dispose()
      }
    }
    tabs.value = []
    activeTabId.value = ''
  }

  /**
   * Tear down the local view but KEEP the shells alive (project switch).
   *
   * The component is about to be destroyed by the keyed project subtree, but
   * the PTYs live on the server and the user expects them still running when
   * they come back. So every client is detached (never closed) and the xterm
   * instances are disposed; the session ids survive in the snapshot taken
   * immediately before this call.
   */
  function suspendAll() {
    for (const tab of tabs.value) {
      tab.session.disconnect()
      if (tab.xterm) {
        tab.xterm.dispose()
      }
    }
    tabs.value = []
    activeTabId.value = ''
  }

  /** What a project snapshot needs to rebuild these tabs later. */
  function snapshotTabs(): SavedTerminalTabs {
    const index = tabs.value.findIndex((t) => t.id === activeTabId.value)
    return {
      tabs: tabs.value.map((t) => {
        const base = {
          // `tab.session.sessionId` is the authoritative copy (the tab's own
          // field is only synced at a few points); reactive() unwraps the Ref
          // for us.
          sessionId: (t.session.sessionId as unknown as string) || t.sessionId || '',
          cwd: t.cwd,
          title: t.title,
        }
        // Only SSH tabs carry the extra fields: a local tab's record keeps the
        // shape it has always had, so nothing else that reads it has to change.
        if (t.kind !== 'ssh') return base
        return { ...base, kind: 'ssh' as const, sshTarget: t.sshTarget || undefined }
      }),
      activeIndex: index < 0 ? 0 : index,
    }
  }

  /** Update font size on all xterm instances. */
  function updateFontSize(size: number) {
    for (const tab of tabs.value) {
      if (tab.xterm) {
        tab.xterm.options.fontSize = size
      }
    }
  }

  /** Update font family on all xterm instances. */
  function updateFontFamily(family: string) {
    for (const tab of tabs.value) {
      if (tab.xterm) {
        tab.xterm.options.fontFamily = family
      }
    }
  }

  /** Update theme on all xterm instances. */
  function updateTheme(theme: Record<string, unknown>) {
    for (const tab of tabs.value) {
      if (tab.xterm) {
        tab.xterm.options.theme = theme
      }
    }
  }

  /** Get a tab by its local ID. */
  function getTab(id: string): TerminalTab | undefined {
    return tabs.value.find((t) => t.id === id)
  }

  // Initialize from the project's snapshot when there is one (a project switch
  // brings its tabs back). No snapshot means no tabs — the panel shows its
  // empty state instead of starting a shell nobody asked for.
  if (opts.restore) {
    for (const saved of opts.restore.tabs) {
      createTab(saved.cwd, {
        sessionId: saved.sessionId,
        title: saved.title,
        kind: saved.kind,
        sshTarget: saved.sshTarget,
      })
    }
    if (tabs.value.length > 0) {
      const idx = Math.min(Math.max(opts.restore.activeIndex, 0), tabs.value.length - 1)
      activeTabId.value = tabs.value[idx].id
    }
  }

  /**
   * Put a command on the tab's input line WITHOUT running it, and remember it
   * as the tracked line so pressing Enter submits it normally (which is what
   * records it in history).
   *
   * Used when the user taps a remembered command: the context it was written in
   * may be gone, so executing it straight away would be a trap.
   */
  function insertCommandLine(id: string, command: string) {
    const tab = tabs.value.find((t) => t.id === id)
    if (!tab) return
    tab.commandLine.setLine(command)
    tab.session.sendInput(command)
  }

  /**
   * Send a command to the tab and execute it immediately.
   *
   * Reports the command to the backend explicitly: this path bypasses
   * `onData`, so without it the history panel would miss every quick command
   * the user ran.
   */
  function runCommandLine(id: string, command: string) {
    const tab = tabs.value.find((t) => t.id === id)
    if (!tab) return
    tab.commandLine.reset()
    tab.session.sendCommand(command)
    tab.session.sendInput(command + '\r')
  }

  return {
    tabs,
    activeTabId,
    activeTab,
    createTab,
    closeTab,
    switchTab,
    updateTabCwd,
    syncTabSessionId,
    mountTabXterm,
    disconnectAll,
    connectTab,
    connectActiveTab,
    disposeAll,
    suspendAll,
    snapshotTabs,
    updateFontSize,
    updateFontFamily,
    updateTheme,
    getTab,
    insertCommandLine,
    runCommandLine,
  }
}
