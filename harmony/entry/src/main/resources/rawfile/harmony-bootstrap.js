(() => {
  'use strict';
  const config = __HARMONY_CONFIG__;
  if (window !== window.top || location.origin !== config.origin ||
      !['/', '/login'].includes(location.pathname)) return;
  // The shared workbench copy still says "Android app version" on every native
  // host. Only the About page's app-version description is rewritten: chat
  // messages, code previews, editors, textareas and script/JSON payloads must
  // stay byte-for-byte intact.
  const appVersionSetting = '[data-settings-key="appVersion"]';
  const appVersionDescription = appVersionSetting + ' .settings-item__desc';
  const settingsContainer = '.settings-page, .settings-category';
  const platformCopyRules = [
    ['Android 应用版本号', 'HarmonyOS 应用版本号'],
    ['Android app version number', 'HarmonyOS app version number']
  ];
  function rewritePlatformCopy(text) {
    if (typeof text !== 'string' || !text) return text;
    let next = text;
    for (const [from, to] of platformCopyRules) {
      if (next.includes(from)) next = next.split(from).join(to);
    }
    return next;
  }
  function rewriteAppVersionText(node) {
    if (!node || node.nodeType !== 3) return;
    const next = rewritePlatformCopy(node.nodeValue);
    if (next !== node.nodeValue) node.nodeValue = next;
  }
  function rewriteAppVersionCopy() {
    if (typeof document === 'undefined' || typeof document.querySelectorAll !== 'function') return;
    const hosts = document.querySelectorAll(appVersionDescription);
    for (const host of hosts) {
      for (const child of host.childNodes) rewriteAppVersionText(child);
    }
  }
  function isAppVersionDescription(node) {
    if (!node || node.nodeType !== 1 || typeof node.matches !== 'function' ||
        typeof node.closest !== 'function') return false;
    return node.matches('.settings-item__desc') &&
      node.closest('[data-settings-key="appVersion"]') !== null;
  }
  function installPlatformCopy() {
    if (typeof document === 'undefined' || typeof MutationObserver !== 'function') return;
    const root = document.documentElement;
    if (!root) return;
    rewriteAppVersionCopy();
    // The workbench is a Vue SPA: the About page is inserted after bootstrap.
    // Only inspect a newly mounted settings container once. Mutations inside
    // unrelated settings rows, chat, and previews do not trigger a document query.
    new MutationObserver(records => {
      let dirty = false;
      for (const record of records) {
        if (record.type === 'characterData') {
          if (isAppVersionDescription(record.target.parentElement)) dirty = true;
          continue;
        }
        for (const node of record.addedNodes) {
          // Vue updates a text-only element by assigning textContent, which
          // replaces the old text node with a NEW one. A childList record for
          // that new text node must not be mistaken for an unrelated addition.
          if (node.nodeType === 3) {
            if (isAppVersionDescription(node.parentElement)) dirty = true;
            continue;
          }
          if (node.nodeType !== 1) continue;
          const isVersionSetting = node.matches(appVersionSetting) ||
            (typeof node.closest === 'function' && node.closest(appVersionSetting) !== null);
          const mountsSettings = node.matches(settingsContainer) &&
            typeof node.querySelector === 'function' &&
            node.querySelector(appVersionDescription) !== null;
          if (isVersionSetting || mountsSettings) {
            dirty = true;
          }
        }
      }
      if (dirty) rewriteAppVersionCopy();
    }).observe(root, { subtree: true, childList: true, characterData: true });
  }
  if (typeof document !== 'undefined') {
    if (document.readyState === 'loading') {
      document.addEventListener('DOMContentLoaded', installPlatformCopy, { once: true });
    } else {
      installPlatformCopy();
    }
  }
  let port;
  let closed = false;
  let nextId = 0;
  const pending = new Map();
  const queue = new Map();
  // The mobile panel reads browserState synchronously when switching tabs.
  const browserStates = new Map();
  const nativeEvents = new Set(['clawbench-download-progress', 'clawbench-native-notification-status',
    'clawbench-open-session', 'clawbench-open-task', 'clawbench-open-forge',
    'clawbench-open-usage-meter', 'clawbench-open-meeting', 'clawbench-open-mail', 'clawbench-native-error',
    'clawbench-selection-action', 'clawbench-volume-key', 'clawbench-share-imported',
    'clawbench-port-rebound', 'browser_state']);
  function invoke(method, ...args) {
    return new Promise((resolve, reject) => {
      if (closed || pending.size >= 64) {
        reject(new Error(closed ? 'HarmonyOS page closed' : 'Too many native operations'));
        return;
      }
      const id = ++nextId;
      const timer = setTimeout(() => {
        pending.delete(id);
        queue.delete(id);
        reject(new Error('HarmonyOS bridge timed out: ' + method));
      }, ['downloadBlob', 'shareFile', 'shareFiles', 'shareText', 'readClipboardText',
        'readClipboardImage', 'writeClipboardImage', 'showSelectionMenu', 'setNativePushEnabled',
        'reconnectTunnel', 'reconnectTunnelAsync',
        'addForwardedPort', 'addReverseForwardedPort', 'openExternalUrl', 'openInBrowser',
        'openInSandbox', 'scanLanDevices', 'devicePair'].includes(method) ? 300000 : 20000);
      pending.set(id, { resolve, reject, timer });
      const message = JSON.stringify({ id, method, args: args.map(arg => JSON.stringify(arg)) });
      if (port) port.postMessage(message);
      else queue.set(id, message);
    });
  }
  function fire(method, ...args) {
    void invoke(method, ...args).catch(error => {
      if (!closed) window.dispatchEvent(new CustomEvent('clawbench-native-error', {
        detail: { method, message: error.message }
      }));
    });
  }
  window.addEventListener('message', event => {
    if (closed || event.data !== '__clawbench_harmony_port__:' + config.channel || !event.ports[0] || port) return;
    port = event.ports[0];
    port.onmessage = message => {
      if (closed) return;
      let response;
      try { response = JSON.parse(message.data); } catch { return; }
      if (!response || typeof response !== 'object' || Array.isArray(response)) return;
      if (response.event) {
        if (!nativeEvents.has(response.event) || !response.detail ||
            typeof response.detail !== 'object' || Array.isArray(response.detail)) return;
        if (response.event === 'browser_state') {
          const id = response.detail.tabId;
          if (!browserStates.has(id)) return;
          browserStates.set(id, JSON.stringify(response.detail));
          window.dispatchEvent(new CustomEvent(response.event, { detail: response.detail }));
        } else if (response.event === 'clawbench-selection-action') {
          window.__clawbenchSelectionAction?.(response.detail.action);
        } else if (response.event === 'clawbench-volume-key') {
          window.__onVolumeKey?.(response.detail.direction);
        } else {
          window.dispatchEvent(new CustomEvent(response.event, { detail: response.detail }));
        }
        return;
      }
      const request = pending.get(response.id);
      if (!request) return;
      clearTimeout(request.timer);
      pending.delete(response.id);
      if (response.error) request.reject(new Error(response.error));
      else {
        try { request.resolve(JSON.parse(response.result)); }
        catch { request.reject(new Error('Invalid native response')); }
      }
    };
    port.start();
    queue.forEach(message => port.postMessage(message));
    queue.clear();
  });
  function browserResult(method, tabId, reqId, ...args) {
    const finish = result => {
      if (!closed) window.__clawbenchBrowserResult?.(reqId, result);
    };
    void invoke(method, tabId, ...args).then(finish, error => finish({ ok: false, error: error.message }));
  }
  const bridge = {
    isNativeApp: () => true,
    isDesktopApp: () => false,
    getHostPlatform: () => 'harmonyos',
    getCapabilities: () => ({
      serverManagement: true,
      appearance: true,
      keepScreenOn: true,
      fileChooser: true,
      nativeDownload: true,
      nativeShare: true,
      nativePush: true,
      floatingStatus: false,
      liveUpdate: false,
      tunnel: true,
      screenCapture: typeof navigator !== 'undefined' && typeof navigator.mediaDevices?.getDisplayMedia === 'function',
      mediaCapture: typeof navigator !== 'undefined' && typeof navigator.mediaDevices?.getUserMedia === 'function',
      selectionMenu: true,
      clipboard: true,
      systemBrowser: true,
      volumeKeys: true,
      lanScan: true,
      backgroundDelivery: 'while-process-running'
    }),
    // The workbench reads this synchronously when it claims the browser for this device.
    getDeviceName: () => config.deviceName || '',
    getLanguage: () => config.language,
    getTheme: () => config.theme,
    setSystemBarAppearance: (top, bottom) => invoke('setSystemBarAppearance', top, bottom),
    setLanguage: language => {
      config.language = language === 'en' ? 'en' : 'zh';
      void invoke('setAppearance', config.language, config.theme).catch(() => {});
    },
    setTheme: theme => {
      config.theme = theme;
      void invoke('setAppearance', config.language, config.theme).catch(() => {});
    },
    getAppVersion: async () => config.version,
    browserLoad: (tabId, url) => {
      if (!browserStates.has(tabId)) browserStates.set(tabId, '{}');
      fire('browserLoad', tabId, url);
    },
    browserCloseTab: tabId => {
      browserStates.delete(tabId);
      fire('browserCloseTab', tabId);
    },
    browserState: tabId => browserStates.get(tabId) || '{}',
    browserEval: (tabId, reqId, code) => browserResult('browserEval', tabId, reqId, code),
    browserCapture: (tabId, reqId) => browserResult('browserCapture', tabId, reqId),
    // Authentication remains in the native host; remote pages never receive saved passwords.
    getPassword: async () => '',
    setSSHPassword: password => {
      const operation = invoke('setSSHPassword', password);
      // Shared login callers may fire and forget; awaited callers still receive rejection.
      void operation.catch(error => {
        if (!closed) window.dispatchEvent(new CustomEvent('clawbench-native-error', {
          detail: { method: 'setSSHPassword', message: error.message }
        }));
      });
      return operation;
    },
    isScreenCaptureSupported: async () => bridge.getCapabilities().screenCapture,
    isFloatingWindowEnabled: () => false,
    canPostPromotedNotifications: () => false,
    isChineseOem: () => false,
    getOemName: () => '',
    isOemAutoStartPrompted: () => true,
    openOemAutoStartSettings: () => false,
    openOemBatterySettings: () => false,
    setNativePushEnabled: enabled => fire('setNativePushEnabled', enabled),
    setFloatingWindowEnabled: enabled => {
      if (enabled) throw new Error('HarmonyOS floating status is not implemented');
    },
    setLiveUpdateEnabled: enabled => {
      if (enabled) throw new Error('Android Live Updates are unavailable on HarmonyOS');
    },
    updateLastSeenEventId: id => fire('updateLastSeenEventId', id),
    stopBackgroundService: () => fire('stopBackgroundService'),
    setVolumeKeyMode: enabled => fire('setVolumeKeyMode', enabled),
    setTerminalSessionCount: () => {},
    setOemAutoStartPrompted: () => {},
    log: (level, tag, message) => fire('log', level, tag, message),
    // This method acknowledges acceptance through RPC; completion is exclusively an event.
    // Returning its Promise would make the shared download bar finish before the save picker.
    downloadFileWithProgress: (path, name, id) => {
      void invoke('downloadFileWithProgress', path, name, id).catch(() => {
        if (!closed) window.dispatchEvent(new CustomEvent('clawbench-download-progress', {
          detail: { id, received: 0, total: 0, done: true, error: true }
        }));
      });
    },
    enableSelectionTranslation: () => fire('enableSelectionTranslation'),
    showSelectionMenu: (...args) => fire('showSelectionMenu', ...args),
    openSession: sessionId => fire('openSession', sessionId),
    dismissEventNotification: (taskId, sessionId) => fire('dismissEventNotification', taskId, sessionId)
  };
  for (const method of ['browserShow', 'browserHide', 'browserGoBack', 'browserGoForward',
    'browserReload', 'browserStop']) {
    bridge[method] = (...args) => fire(method, ...args);
  }
  // The argument list is fixed by the shared panel (tabId, query, backwards,
  // repeat); omit absent optional flags so the native side keeps its defaults.
  bridge.browserFind = (tabId, query, backwards, repeat) => {
    const args = [tabId, query];
    if (typeof backwards === 'boolean') args.push(backwards);
    if (typeof repeat === 'boolean') args.push(repeat);
    fire('browserFind', ...args);
  };
  for (const method of ['getServerList', 'getSavedServerConfig', 'getServerUrl',
    'saveServer', 'saveServerNamed', 'removeServer', 'connectToServer',
    'setKeepScreenOn', 'reloadApp', 'getPendingNavigation',
    'getNativePushStatus', 'cancelDownload', 'downloadFile', 'downloadUrl', 'downloadBlob',
    'shareText', 'shareFile', 'shareFiles', 'readClipboardText', 'writeClipboardText',
    'readClipboardImage',
    'openInBrowser', 'openInSandbox', 'startLogCapture', 'stopLogCapture',
    'getForwardedPorts', 'isTunnelConnected', 'testPortReachable', 'getTunnelError', 'getTunnelErrorType',
    'getTunnelTransport', 'getActiveTunnelTransport', 'getTunnelTransportH2Enabled',
    'setTunnelTransportH2Enabled', 'reconnectTunnel', 'reconnectTunnelAsync', 'addForwardedPort',
    'addReverseForwardedPort', 'removeForwardedPort', 'removeReverseForwardedPort', 'forgetForwardedPorts',
    'listLanInterfaces', 'scanLanDevices', 'devicePair', 'deviceStatus', 'deviceUnpair',
    'deviceReconnect']) {
    bridge[method] = (...args) => invoke(method, ...args);
  }
  // Matches ClipboardService.MAX_IMAGE_BASE64 and the native message cap.
  // Checked here so an oversized image rejects at once instead of being
  // dropped by the native side and waiting for the bridge timeout.
  const MAX_CLIPBOARD_IMAGE_BASE64 = 12 * 1024 * 1024 - 1024;
  bridge.writeClipboardImage = base64 => {
    if (typeof base64 === 'string' && base64.length > MAX_CLIPBOARD_IMAGE_BASE64) {
      return Promise.reject(new Error('Clipboard image is too large'));
    }
    return invoke('writeClipboardImage', base64);
  };
  // Report every external-app/browser failure once, including rejected links;
  // shared callers may only log a rejected Promise, leaving no visible feedback.
  for (const method of ['openExternalUrl', 'openInBrowser', 'openInSandbox']) {
    bridge[method] = (...args) => invoke(method, ...args).catch(error => {
      if (!closed) window.dispatchEvent(new CustomEvent('clawbench-native-error', {
        detail: { method, message: error.message }
      }));
      throw error;
    });
  }
  for (const method of ['dismissSplash', 'rendererReady', 'showServerDialog']) {
    bridge[method] = (...args) => { void invoke(method, ...args).catch(() => {}); };
  }
  window.addEventListener('pagehide', () => {
    closed = true;
    for (const request of pending.values()) {
      clearTimeout(request.timer);
      request.reject(new Error('HarmonyOS page closed'));
    }
    pending.clear();
    queue.clear();
    browserStates.clear();
    port?.close();
  }, { once: true });
  Object.defineProperty(window, 'ClawBenchHarmony', { value: bridge, configurable: false });
  // Released browser plugins check this name directly, even though the panel
  // itself uses getNative(). v0.156.0 needs it to offer the browser at all;
  // v0.157.0 and v0.158.0 take any mobile host found here for Android and swap
  // the tab for a native page HarmonyOS does not have. Answering "desktop" on
  // this probe alone satisfies all of them. Keep everything else on the real bridge.
  if (!('ClawBenchNative' in window)) {
    Object.defineProperty(window, 'ClawBenchNative', {
      value: Object.freeze({
        isNativeApp: bridge.isNativeApp,
        isDesktopApp: () => true,
        getHostPlatform: bridge.getHostPlatform,
        browserShow: bridge.browserShow
      })
    });
  }
})();
