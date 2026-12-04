import { watch, onUnmounted, type Ref } from 'vue'
import { store } from '@/stores/app.ts'
import { refreshCurrentFile, wasRecentlySaved } from '@/composables/useFileRefresh.ts'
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
 * Fingerprint of a listing: each entry's kind and name, order-independent.
 * Mirrors service.DirSignature — the server answers a check-in only when its
 * own fingerprint differs from this one, so the two must agree.
 */
export function listingSignature(items: ReadonlyArray<{ name: string; type?: string }>): string {
  return items
    .map((e) => `${e.type === 'dir' ? 'd' : 'f'}${e.name}`)
    .sort()
    .join('\n')
}

/**
 * No message (ping or event) for this long means the socket is silently dead —
 * the TCP connection can stay open while nothing flows, which Android WebView
 * does routinely. Mirrors EVENT_STALE_MS in useGlobalEvents.
 */
const EVENT_STALE_MS = 60000

/** Staleness check cadence. */
const STALE_CHECK_MS = 15000

/**
 * Delay before confirming a listing with the server. Long enough that a burst
 * of filesystem events (a clone writing thousands of files) becomes one check.
 */
const RESCAN_DELAY_MS = 500

/**
 * Check-ins per listing before giving up. Survives a dropped frame; a truly
 * dead socket is still caught by the stale check underneath.
 */
const RESCAN_MAX_ATTEMPTS = 3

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

  /** The listing on screen, or null when it is not a plain read of currentDir. */
  let shownListingSig: string | null = null
  /**
   * Answering the same listing twice would loop: reload, identical listing,
   * answered again. A signature the server already called stale is therefore
   * not sent again; only a genuinely different listing is.
   */
  let settledSig: string | null = null
  let lastSentSig: string | null = null
  let rescanTimer: ReturnType<typeof setTimeout> | null = null
  /** Bumped per listing, so a retry cannot resurrect a superseded one. */
  let listings = 0
  let rescanAttempts = 0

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

  /**
   * Record the listing on screen and ask the server to confirm it.
   *
   * The filesystem channel has no replay: an event lost while the socket was
   * down, or one the OS never reported (some network mounts), leaves the panel
   * stale until a manual refresh. Confirming costs one read of the directory's
   * names, and the server stays silent when it agrees.
   *
   * `sig === null` means the listing on screen is not a plain read of
   * `currentDir` (the file picker, a project-wide search), so it must not be
   * used as the yardstick.
   */
  function noteListing(sig: string | null) {
    listings += 1
    rescanAttempts = 0
    shownListingSig = sig
    if (rescanTimer !== null) {
      clearTimeout(rescanTimer)
      rescanTimer = null
    }
    if (sig === null) {
      settledSig = null
      return
    }
    if (!connected || sig === settledSig) return
    rescanTimer = setTimeout(() => scheduleRescan(sig, listings), RESCAN_DELAY_MS)
  }

  /** Send the check-in, retrying a bounded number of times. */
  function scheduleRescan(sig: string, generation: number) {
    if (!connected || generation !== listings) return
    rescanAttempts += 1
    lastSentSig = sig
    send({ type: 'rescan', dir: currentDir.value || '', sig })
    if (rescanAttempts < RESCAN_MAX_ATTEMPTS) {
      rescanTimer = setTimeout(() => scheduleRescan(sig, generation), RESCAN_DELAY_MS)
    }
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
        // A listing can be read before the socket finishes dialling. Dropping
        // that check-in would leave it unconfirmed forever, so it goes now —
        // on the first connect and on every reconnect alike.
        if (shownListingSig !== null) noteListing(shownListingSig)
        // A re-target only tells the server WHAT to watch — it never replays
        // what happened while the socket was down. Every disconnect (the app
        // backgrounded, a half-open socket, a proxy dropping the connection)
        // therefore loses changes until the user hits refresh, unless we
        // re-read the surface once the channel is back.
        if (hasConnectedBefore) catchUpAfterReconnect()
        hasConnectedBefore = true
        break

      case 'dir_change':
        // This is either the answer we were waiting for or a fresh event; in
        // both cases the listing is about to be replaced, so the pending
        // check-in is settled. Remember the signature the server rejected so
        // an identical reload is not answered again.
        settledSig = lastSentSig
        rescanAttempts = 0
        if (rescanTimer !== null) {
          clearTimeout(rescanTimer)
          rescanTimer = null
        }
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
  function resyncOnResume() {
    if (!shouldWatch()) return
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

  // Report every listing the panel shows, so it can be confirmed with the
  // server. While the panel is closed a project-wide search or the file picker
  // also fills dirEntries; those are not "the current directory" and must not
  // be used as the yardstick. Entering the panel reports what is already on
  // screen, which is how a listing read before the panel opened still gets
  // confirmed.
  watch([fileManagerOpen, () => store.state.dirEntries], ([open]) => {
    if (!open) {
      noteListing(null)
      return
    }
    noteListing(listingSignature(store.state.dirEntries || []))
  }, { immediate: true })

  // Update watched paths on navigation
  watch([currentDir, () => currentFile.value?.path], () => {
    // The signature described the previous directory; it means nothing here.
    noteListing(null)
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
    if (rescanTimer !== null) clearTimeout(rescanTimer)
    disconnect()
  })

  return { connect, disconnect, noteListing }
}
