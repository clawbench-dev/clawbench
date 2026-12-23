import { watch, onUnmounted, type Ref } from 'vue'
import { store } from '@/stores/app.ts'
import { refreshCurrentFile, wasRecentlySaved } from '@/composables/useFileRefresh.ts'
import { useDataRefresh } from '@/composables/useDataRevision'
import { appLog } from '@/utils/appLog'
import { useReconnect } from './useReconnect'
import { onAppResume, useAppForeground } from './useAppForeground'
import { useAppMode } from './useAppMode'
import {
  bumpMediaVersion,
  ensureMediaObserver,
  mediaPaths,
  setMediaProjectRoot,
} from './useMediaWatch.ts'
import { sameFilePath } from '@/utils/path.ts'

interface UseFileWatchOptions {
  fileManagerOpen: Ref<boolean>
  currentDir: Ref<string>
  currentFile: Ref<{ path: string; isImage?: boolean; isAudio?: boolean; isVideo?: boolean } | null>
}

/**
 * No message (ping or event) for this long means the socket is silently dead —
 * the TCP connection can stay open while nothing flows, which Android WebView
 * does routinely. Mirrors EVENT_STALE_MS in useGlobalEvents.
 */
const EVENT_STALE_MS = 60000

/** Staleness check cadence. */
const STALE_CHECK_MS = 15000

function wsUrl(path: string): string {
  const proto = window.location.protocol === 'https:' ? 'wss' : 'ws'
  return `${proto}://${window.location.host}${path}`
}

/**
 * useFileWatch connects to the backend file watch WebSocket, listens for
 * dir_change and file_change events, and auto-refreshes the directory listing
 * or file content accordingly.
 *
 * Only active when FileManager is open or a file is being viewed.
 *
 * Beyond the open file, it also reports every locally-served image currently
 * rendered (useMediaWatch) so a background rewrite of a diagram or screenshot
 * refreshes the preview in place — the markdown source does not change in that
 * case, so nothing else would ever trigger a re-render.
 *
 * This uses a WebSocket rather than the EventSource it replaced: a resident
 * EventSource permanently consumes one of the browser's 6 HTTP/1.1 connections
 * per origin, which starves parallel REST requests on plain-HTTP deployments. A
 * WebSocket leaves that pool once upgraded. The trade-off is that raw
 * WebSocket does NOT auto-reconnect — `onclose` below is the only reconnect
 * trigger, so it must never be suppressed outside disconnect().
 */
export function useFileWatch(options: UseFileWatchOptions) {
  const { fileManagerOpen, currentDir, currentFile } = options
  const { isAppMode, isDesktopApp } = useAppMode()

  let ws: WebSocket | null = null
  let connected = false
  let lastMessageAt = 0
  let staleTimer: ReturnType<typeof setInterval> | null = null
  /** Last media-path list sent, so navigation-only updates don't re-send it. */
  let lastSentMedia: string[] = []
  /**
   * Whether this watcher has already completed a handshake.
   *
   * Distinguishes the FIRST connect (the panel just opened and everything was
   * loaded from scratch) from a RECONNECT, where the gap may have swallowed
   * changes that nothing will ever replay.
   */
  let hasConnectedBefore = false

  const reconnect = useReconnect({
    baseDelay: 2000,
    maxDelay: 15000,
    onReconnect: connect,
  })

  function send(msg: object) {
    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify(msg))
    }
  }

  /** Re-target the server-side watch. Idempotent, so no de-dup guard is needed. */
  function sendWatch() {
    const paths = mediaPaths.value
    lastSentMedia = paths
    send({
      type: 'watch',
      dir: currentDir.value || '',
      file: currentFile.value?.path || '',
      files: paths,
    })
  }

  function handleMessage(e: MessageEvent) {
    lastMessageAt = Date.now()

    let msg: { type?: string; path?: string; clientId?: string; code?: string }
    try {
      msg = JSON.parse(e.data)
    } catch {
      appLog.w('FileWatch', 'failed to parse WS message')
      return
    }

    switch (msg.type) {
      case 'connected':
        connected = true
        reconnect.reset()
        sendWatch()
        // A re-target only tells the server WHAT to watch — it never replays
        // what happened while the socket was down. Every disconnect (the app
        // backgrounded, a half-open socket, a proxy dropping the connection)
        // therefore loses changes until the user hits refresh, unless we
        // re-read the surface once the channel is back.
        if (hasConnectedBefore) catchUpAfterReconnect()
        hasConnectedBefore = true
        break

      case 'dir_change':
        store.loadFiles(currentDir.value || '', false, 0, true)
        store.loadGitBranch()
        break

      case 'file_change': {
        const changedPath = msg.path || ''
        // A media file changing must repaint the preview even when it is NOT
        // the file open in the viewer (an image referenced by a markdown file).
        // This patches the live <img> elements directly, so v-html surfaces that
        // never re-render still pick up the new bytes.
        if (changedPath) bumpMediaVersion(changedPath)

        const path = currentFile.value?.path
        if (!path) return
        // Only refresh the open file's CONTENT when the event is about it.
        // Before media paths were watched, every file_change implied the open
        // file; now it can be a sibling image, and refreshing would flash the
        // viewer for an unrelated change.
        //
        // The server reports ABSOLUTE paths while currentFile.path is
        // project-relative, so the comparison has to normalize both sides
        // (sameFilePath relativizes under the project root). When the root is
        // not known yet the two cannot be related reliably — refresh rather
        // than risk missing the change, since a needless refresh only flashes
        // while a missed one is the bug this whole path exists to fix.
        if (changedPath && store.state.projectRoot
            && !sameFilePath(changedPath, path, store.state.projectRoot)) return
        // Skip refreshes caused by our own save — saveFile already synced the
        // content in memory via markSaved, so re-fetching only causes a flash.
        if (wasRecentlySaved(path)) return
        refreshCurrentFile({ clearOnError: true, loadDir: true })
        break
      }

      case 'ping':
        send({ type: 'pong' })
        break

      case 'error':
        // A rejected control message (e.g. a path outside the project root).
        // Not fatal — the channel stays open.
        appLog.w('FileWatch', `server rejected control message: ${msg.code ?? 'unknown'}`)
        break

      default:
        break
    }
  }

  function startStaleCheck() {
    stopStaleCheck()
    staleTimer = setInterval(() => {
      if (!ws || ws.readyState !== WebSocket.OPEN) return
      if (Date.now() - lastMessageAt > EVENT_STALE_MS) {
        appLog.w('FileWatch', `no WS message for ${EVENT_STALE_MS}ms — connection silently dead, forcing reconnect`)
        ws.close() // fires onclose → reconnect
      }
    }, STALE_CHECK_MS)
  }

  function stopStaleCheck() {
    if (staleTimer !== null) {
      clearInterval(staleTimer)
      staleTimer = null
    }
  }

  function connect() {
    if (ws) return

    const params = new URLSearchParams()
    // Always pass dir (empty string = project root); backend resolves it
    params.set('dir', currentDir.value || '')
    if (currentFile.value?.path) params.set('file', currentFile.value.path)

    ws = new WebSocket(wsUrl(`/api/file/watch/ws?${params.toString()}`))

    ws.onmessage = handleMessage

    ws.onclose = () => {
      connected = false
      ws = null
      stopStaleCheck()
      // Do NOT reset the reconnect state here — resetting would zero the
      // attempt counter and clear the pending timer, pinning the backoff to
      // its base delay forever.
      if (reconnect.shouldReconnect()) {
        reconnect.scheduleReconnect()
      }
    }

    ws.onerror = () => {
      // onclose always follows; reconnect is handled there.
    }

    lastMessageAt = Date.now()
    startStaleCheck()
  }

  function disconnect() {
    reconnect.reset()
    dropSocket()
  }

  /**
   * Tear the current socket down WITHOUT scheduling a reconnect.
   *
   * `connect()` is always the next step at the call sites that use this
   * (intentional teardown and the resume path), so the close handler must not
   * race in with a second, delayed connection.
   */
  function dropSocket() {
    stopStaleCheck()
    connected = false
    const dead = ws
    ws = null
    if (dead) {
      dead.onclose = null
      dead.onerror = null
      dead.close()
    }
  }

  /**
   * Re-read whatever is on screen after the socket came back.
   *
   * The server keeps no event history for this channel, so anything that
   * happened while it was down is gone. Re-fetching the open file (which also
   * reloads the listing) or the browsed directory is the only way to recover —
   * otherwise the preview sits on stale content until the user hits refresh.
   */
  function catchUpAfterReconnect() {
    if (currentFile.value?.path) {
      // Same options as a file_change: a file deleted in the gap closes the
      // viewer instead of showing an error, and the listing is refreshed too.
      void refreshCurrentFile({ clearOnError: true, loadDir: true })
      return
    }
    if (fileManagerOpen.value) {
      void store.loadFiles(currentDir.value || '', false, 0, true)
      void store.loadGitBranch()
    }
  }

  /**
   * Re-read what the panel shows, the same way opening it or reconnecting does.
   *
   * Used when the panel may have fallen behind for a reason no file event
   * reports: an AI turn that created a directory through a command. fsnotify
   * reports that once and never replays, so a lost event would strand the
   * listing until the user hits refresh.
   */
  function reloadPanel() {
    if (currentFile.value?.path) {
      void refreshCurrentFile({ clearOnError: true, loadDir: true })
      return
    }
    void store.loadFiles(currentDir.value || '', false, 0, true)
  }

  // A finished AI turn is the other moment the panel can fall behind: the turn
  // may have created a directory through a command (git clone, mkdir, unzip)
  // that never produces a listing event the panel can act on — fsnotify reports
  // only once and does not replay. The server's data_changed says "this project
  // may have changed"; the panel re-reads once, the same way it does after a
  // reconnect. Only while the panel is on screen: a refetch it cannot see is
  // wasted.
  useDataRefresh(['project'], () => {
    if (!fileManagerOpen.value) return
    reloadPanel()
  })

  /**
   * On return to the foreground, rebuild the socket.
   *
   * Waiting for the periodic stale check costs up to STALE_CHECK_MS plus the
   * rest of the window, and every change made in that gap is lost for good
   * (the server does not replay events). Android WebView freezes the page while
   * paused, so a backgrounded app routinely comes back to a socket the server
   * has already dropped without the client noticing — and one that still reads
   * OPEN, because a half-open TCP connection cannot be told apart locally.
   *
   * So on a mobile app resume the socket is rebuilt unconditionally rather than
   * tested first: there is nothing on it worth preserving (the gap's events are
   * gone either way, and catchUpAfterReconnect() re-reads what is on screen),
   * while the health test answered "fine" often enough to leave the panel on
   * stale content. Browser/Electron hosts are not frozen, so they keep the
   * cheaper health check.
   */
  function resyncOnResume(info?: { light?: boolean }) {
    if (!shouldWatch()) return
    // 从浏览器页面回来：网页没被冻结、连接还活着，不用把监视通道拆了重连
    // （那是「切回来不跟手」的一部分）。但「还活着」不能只看 readyState——
    // 半开的 TCP 连接本地分辨不出来（见上面那段注释）。所以这里照常按「多久
    // 没收到消息」判断，只是不强制重建。
    if (info?.light && ws && ws.readyState === WebSocket.OPEN
        && Date.now() - lastMessageAt <= EVENT_STALE_MS) return
    const mobileApp = isAppMode.value && !isDesktopApp.value
    if (mobileApp) {
      rebuild()
      return
    }
    const socketGone = !ws || ws.readyState !== WebSocket.OPEN
    const silentMs = Date.now() - lastMessageAt
    if (!socketGone && silentMs <= EVENT_STALE_MS) return

    // A socket that is plainly closed on resume is routine; only the "still
    // looks open but has been silent" case is worth a line.
    if (!socketGone) {
      appLog.w('FileWatch', `resume: no message for ${silentMs}ms, reconnecting`)
    }
    rebuild()
  }

  /** Tear the socket down (no competing retry) and dial a fresh one. */
  function rebuild() {
    dropSocket()
    reconnect.reset()
    connect()
  }

  function shouldWatch(): boolean {
    // Media watching is useful whenever any image may be on screen, not only
    // while the file panel is open — a markdown preview in the chat column and
    // the file-manager grid both render local images.
    return fileManagerOpen.value || currentFile.value !== null || mediaPaths.value.length > 0
  }

  // Connect/disconnect based on activity
  watch(() => shouldWatch(), (active) => {
    if (active) {
      connect()
    } else {
      disconnect()
    }
  }, { immediate: true })

  // Opening the panel or switching back to its tab is handled by the dock
  // lifecycle's `onEnter` (browse reloads the listing, view reloads the open
  // file), so there is no watcher here — keeping both would double-fetch.

  // Update watched paths on navigation
  watch([currentDir, () => currentFile.value?.path], () => {
    if (ws && connected) {
      sendWatch()
    }
  })

  // Re-target when the set of on-screen images changes. The media list is
  // derived from the live DOM, so this fires as previews open/close and as
  // streamed markdown gains or loses images.
  watch(mediaPaths, (paths) => {
    if (!ws || !connected) return
    // Avoid a redundant round-trip when only the open file/dir moved.
    if (paths.length === lastSentMedia.length && paths.every((p, i) => p === lastSentMedia[i])) return
    sendWatch()
  })

  // Discover images already on screen and track later DOM changes.
  ensureMediaObserver()

  // Media paths are stored project-relative, so the root has to be current —
  // it changes on project switch without remounting the watcher.
  watch(() => store.state.projectRoot, (root) => {
    setMediaProjectRoot(root || '')
  }, { immediate: true })

  // Install the foreground bridge (idempotent) and recover the channel on
  // return: the socket may have died while the app was in the background, and
  // the periodic stale check alone leaves a multi-second blind spot in which
  // every change is silently lost.
  useAppForeground()
  const removeResumeListener = onAppResume(resyncOnResume)

  onUnmounted(() => {
    removeResumeListener()
    disconnect()
  })

  return { connect, disconnect }
}
