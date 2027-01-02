/**
 * The desktop shell's half of the in-app browser tab.
 *
 * The tab itself is an Electron `<webview>` rendered by the Vue app (the renderer
 * owns it, drives it and takes screenshots). What the MAIN process owns is the
 * part a page must not be able to decide for itself:
 *
 *  1. turning on `webviewTag` in the main window (without it the tag does
 *     nothing at all);
 *  2. rewriting EVERY webview's webPreferences in `will-attach-webview` — the
 *     event cannot tell which script created the tag, so the rewrite is
 *     unconditional (see browserPolicy.ts for why that matters);
 *  3. installing the browser partition's permission and navigation rules, on the
 *     PARTITION rather than on one tag: a webview a user-written app created
 *     with a different `partition` attribute would otherwise bypass them.
 *
 * The last point is why this module exists even though the renderer already
 * enforces the same rules on its own tag: the renderer's checks are the first
 * line, not the only one.
 */
import { app, clipboard, ipcMain, Menu, MenuItem, session, shell, type Session, type WebContents } from 'electron'
import {
  BROWSER_PARTITION,
  applyForcedGuestPreferences,
  isAllowedBrowserSrc,
  isAllowedBrowserUrl,
  isGuestPermissionAllowed,
} from './browserPolicy'
import { contextMenuLabels } from './contextMenu'
import { resolveNativeLanguage } from './labels'
import { record } from './clientLog'
import { getStore } from './store'
import { setBrowserNetworkMode } from './browserProxy'

const TAG = 'Browser'

/**
 * Install the partition-level rules. Safe to call more than once (Electron's
 * setters replace the previous handler).
 *
 * Called once at startup, after `app.whenReady()`: `session.fromPartition` does
 * not exist before then.
 */
export function installBrowserPartitionRules(): void {
  const ses: Session = session.fromPartition(BROWSER_PARTITION)

  // Every permission is denied. The main window's own whitelist (media /
  // display-capture) is for the app; a web page in this tab gets the answer a
  // browser gives a stranger.
  ses.setPermissionRequestHandler((_wc, permission, callback) => {
    callback(isGuestPermissionAllowed(permission))
  })
  ses.setPermissionCheckHandler((_wc, permission) => isGuestPermissionAllowed(permission))

  // Downloads are refused: the tab is for looking at pages, and a download that
  // silently lands in the default folder is a surprise nobody asked for.
  ses.on('will-download', (event, item) => {
    event.preventDefault()
    record('I', TAG, `download refused: ${item.getURL()}`)
  })

  // 「清除浏览数据」：清掉这个分区自己的 Cookie / 本地存储 / 缓存。
  //
  // 渲染层拿不到 `session`（它在主进程），所以由这里做。**只清浏览器分区**，
  // 不碰 `session.defaultSession`——那里面是 ClawBench 自己的登录 Cookie，
  // 清掉等于把用户踢回登录页。
  ipcMain.handle('native:browser-clear-data', async () => {
    try {
      await ses.clearStorageData({
        storages: ['cookies', 'localstorage', 'indexdb', 'cachestorage', 'serviceworkers'],
      })
      await ses.clearCache()
      await ses.clearAuthCache()
      record('I', TAG, 'browser data cleared')
      return true
    } catch (err) {
      record('W', TAG, `clear data failed: ${String(err)}`)
      return false
    }
  })

  // 「服务端模式」：把浏览器分区切到服务端转发 / 客户端直连。渲染层拿不到
  // session，代理只能由主进程设（见 browserProxy.ts）。
  ipcMain.handle('native:browser-network-mode', async (_e, req: { mode?: string }) => {
    // 只认这两个值：非法值不能静默当成 client 把用户切回直连。
    const mode = req?.mode
    if (mode !== 'server' && mode !== 'client') return false
    const serverUrl = String(getStore().get('serverUrl') || '')
    return setBrowserNetworkMode(mode, serverUrl)
  })

  // Only http/https. This runs for every request in the partition, including
  // ones a page starts on its own (redirects, form posts, sub-resource loads of
  // the main frame).
  ses.webRequest.onBeforeRequest((details, callback) => {
    if (details.resourceType === 'mainFrame' && !isAllowedBrowserUrl(details.url)) {
      record('W', TAG, `blocked navigation: ${details.url}`)
      callback({ cancel: true })
      return
    }
    callback({})
  })

  // `window.open` / a target="_blank" link inside the tab: open it as a NEW tab
  // of the same browser panel. Handing it to the system browser took the page
  // out of the tab the user is watching — and out of the AI's reach. The host
  // renderer owns the tabs, so the request goes back to it over the same nav
  // channel the port-mapping "open in browser" uses; only when there is no host
  // to ask (a window that somehow has none) does it fall back to the system
  // browser, which is what every link did before.
  app.on('web-contents-created', (_event, contents: WebContents) => {
    if (contents.session !== ses) return
    // A web page's right-click menu: without this, right-clicking inside the
    // browser tab did nothing at all (the main window's handler is attached to
    // the app's own webContents, not to a guest page). Same items the app's
    // own pages get — copy / paste in inputs, copy text, copy link, copy image
    // — which is the minimum a page needs to be usable.
    contents.on('context-menu', (_e, params) => {
      const labels = contextMenuLabels(resolveNativeLanguage())
      const menu = new Menu()
      if (params.isEditable) {
        if (params.selectionText.trim().length > 0) {
          menu.append(new MenuItem({ role: 'cut', enabled: params.editFlags.canCut }))
          menu.append(new MenuItem({ role: 'copy', enabled: params.editFlags.canCopy }))
        }
        menu.append(new MenuItem({ role: 'paste', enabled: params.editFlags.canPaste }))
        menu.append(new MenuItem({ role: 'selectAll' }))
        if (params.linkURL && isAllowedBrowserUrl(params.linkURL)) {
          menu.append(new MenuItem({
            label: labels.copyLink,
            click: () => { clipboard.writeText(params.linkURL) },
          }))
        }
      } else {
        if (params.selectionText.trim().length > 0) {
          menu.append(new MenuItem({ role: 'copy', enabled: params.editFlags.canCopy }))
        }
        if (params.linkURL && isAllowedBrowserUrl(params.linkURL)) {
          menu.append(new MenuItem({
            label: labels.copyLink,
            click: () => { clipboard.writeText(params.linkURL) },
          }))
        }
        if ((params.mediaType === 'image' || params.hasImageContents) && !params.selectionText.trim()) {
          menu.append(new MenuItem({
            label: labels.copyImage,
            click: () => { contents.copyImageAt(params.x, params.y) },
          }))
        }
      }
      if (menu.items.length > 0) menu.popup()
    })
    contents.setWindowOpenHandler(({ url }) => {
      if (isAllowedBrowserUrl(url)) {
        const host = contents.hostWebContents
        if (host && !host.isDestroyed()) {
          host.send('clawbench-open-browser-tab', { url, newTab: true })
        } else {
          void shell.openExternal(url)
        }
      }
      return { action: 'deny' }
    })
  })

  record('I', TAG, `partition rules installed for ${BROWSER_PARTITION}`)
}

/**
 * Force every `<webview>` in the window into the safe webPreferences, whatever
 * the tag asked for, and strip its preload.
 *
 * Hooked on the window's own webContents (`will-attach-webview`). It runs for
 * every webview in that window — ours and any a user-written app created —
 * because the event cannot distinguish them.
 */
export function attachWebviewGuard(contents: WebContents): void {
  contents.on('will-attach-webview', (event, webPreferences, params) => {
    // A webview may only load http/https (or the empty `about:blank` a fresh
    // tab starts on). An app that tries to point one at a file: URL is refused
    // outright rather than silently rewritten.
    const src = typeof params.src === 'string' ? params.src : ''
    if (src && !isAllowedBrowserSrc(src)) {
      record('W', TAG, `refused webview attach for ${src}`)
      event.preventDefault()
      return
    }
    applyForcedGuestPreferences(webPreferences as unknown as Record<string, unknown>)
  })
}
