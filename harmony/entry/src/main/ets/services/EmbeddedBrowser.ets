import { webview } from '@kit.ArkWeb';
import { image } from '@kit.ImageKit';
import { util } from '@kit.ArkTS';
import { BrowserFrame, browserFrame, browserUrl, hiddenFrame } from '../models/BrowserPolicy';

export class BrowserTab {
  id: string;
  key: string;
  controller: webview.WebviewController = new webview.WebviewController();
  attached: boolean = false;
  initialUrl: string;
  url: string;
  title: string = '';
  loading: boolean = true;
  error: string = '';
  query: string = '';
  findCount: string = '';
  favicon: string = '';
  navigation: number = 0;

  constructor(id: string, key: string, url: string) {
    this.id = id;
    this.key = key;
    this.initialUrl = url;
    this.url = url;
  }
}

async function encodeImage(pixels: image.PixelMap, format: string): Promise<string> {
  const packer = image.createImagePacker();
  try {
    const data = await packer.packToData(pixels, { format, quality: 60 });
    return new util.Base64Helper().encodeToStringSync(new Uint8Array(data));
  } finally {
    await packer.release();
  }
}

interface BrowserEvaluation {
  ok: boolean;
  value?: Object | null;
  error?: string;
}

async function evaluate(view: webview.WebviewController, script: string): Promise<BrowserEvaluation> {
  let raw: string;
  try {
    raw = await view.runJavaScript(script);
  } catch (error) {
    return { ok: false, error: String(error) };
  }
  if (raw === undefined || raw === 'undefined') return { ok: true, value: null };
  try {
    return { ok: true, value: JSON.parse(raw) as Object | null };
  } catch (_) {
    // ArkWeb may resolve with an unquoted plain string; pass it through as the value.
    return { ok: true, value: raw };
  }
}

export class EmbeddedBrowser {
  private tabs: Map<string, BrowserTab> = new Map();
  private frame: BrowserFrame = hiddenFrame();
  private serial: number = 0;
  private tabsChanged: (tabs: BrowserTab[]) => void;
  private layout: (frame: BrowserFrame) => void;
  private send: (state: string) => void;
  private snapshot: (key: string, scale: number) => Promise<image.PixelMap>;

  constructor(tabsChanged: (tabs: BrowserTab[]) => void, layout: (frame: BrowserFrame) => void,
    send: (state: string) => void, snapshot: (key: string, scale: number) => Promise<image.PixelMap>) {
    this.tabsChanged = tabsChanged;
    this.layout = layout;
    this.send = send;
    this.snapshot = snapshot;
  }

  private current(tab: BrowserTab): boolean {
    return this.tabs.get(tab.id)?.key === tab.key;
  }

  private show(frame: BrowserFrame): void {
    this.frame = frame;
    this.layout(frame);
  }

  dispose(): void {
    this.tabs.clear();
    this.tabsChanged([]);
    this.show(hiddenFrame());
  }

  foreground(active: boolean): void {
    this.tabs.forEach((tab: BrowserTab) => {
      if (!tab.attached) return;
      if (active) tab.controller.onActive();
      else tab.controller.onInactive();
    });
  }

  back(): boolean {
    const tab = this.tabs.get(this.frame.id);
    if (!tab?.attached || !tab.controller.accessBackward()) return false;
    tab.controller.backward();
    return true;
  }

  publish(tab: BrowserTab): void {
    if (!this.current(tab)) return;
    this.send(JSON.stringify({
      tabId: tab.id, url: tab.url, title: tab.title, loading: tab.loading, error: tab.error,
      canGoBack: tab.attached && tab.controller.accessBackward(),
      canGoForward: tab.attached && tab.controller.accessForward(),
      findCount: tab.findCount, favicon: tab.favicon
    }));
  }

  started(tab: BrowserTab, url: string): void {
    tab.navigation++;
    tab.url = url;
    tab.title = '';
    tab.favicon = '';
    tab.error = '';
    tab.query = '';
    tab.findCount = '';
    tab.loading = true;
    this.publish(tab);
  }

  failed(tab: BrowserTab, reason: string): void {
    tab.error = reason;
    tab.loading = false;
    this.publish(tab);
  }

  async icon(tab: BrowserTab, pixels: image.PixelMap): Promise<void> {
    const navigation = tab.navigation;
    try {
      const icon = await encodeImage(pixels, 'image/png');
      if (navigation === tab.navigation && icon.length <= 131072) {
        tab.favicon = 'data:image/png;base64,' + icon;
        this.publish(tab);
      }
    } catch (_) {}
  }

  private load(id: string, value: string): void {
    const url = browserUrl(value);
    const tab = this.tabs.get(id);
    if (!url || (!tab && this.tabs.size >= 8)) {
      const error = url ? 'loadFailed' : 'schemeNotAllowed';
      if (tab) this.failed(tab, error);
      else this.send(JSON.stringify({ tabId: id, loading: false, error, canGoBack: false, canGoForward: false }));
      return;
    }
    if (tab) {
      if (tab.attached) tab.controller.loadUrl(url);
      else tab.initialUrl = url;
      tab.url = url;
      tab.loading = true;
      tab.error = '';
      this.publish(tab);
      return;
    }
    const next = new BrowserTab(id, 'guest-' + (++this.serial), url);
    this.tabs.set(id, next);
    this.tabsChanged(Array.from(this.tabs.values()));
    this.publish(next);
  }

  private async capture(tab: BrowserTab): Promise<string> {
    if (this.frame.id !== tab.id) return '{"ok":false,"error":"notVisible"}';
    try {
      const pixels = await this.snapshot(tab.key, Math.min(1, 1280 / this.frame.w));
      try {
        const jpeg = await encodeImage(pixels, 'image/jpeg');
        if (this.current(tab) && this.frame.id === tab.id) return JSON.stringify({ ok: true, image: jpeg });
      } finally {
        await pixels.release();
      }
    } catch (_) {}
    return '{"ok":false,"error":"captureFailed"}';
  }

  async invoke(method: string, id: string, value: string, backward: boolean, repeat: boolean = false): Promise<string> {
    if (method === 'browserHide') {
      this.show(hiddenFrame());
      return 'null';
    }
    if (!/^tab-[0-9]{1,12}$/.test(id)) throw new Error('Invalid browser tab');
    const tab = this.tabs.get(id);
    if (method === 'browserShow') {
      this.show(browserFrame(id, value));
    } else if (method === 'browserCloseTab') {
      if (this.frame.id === id) this.show(hiddenFrame());
      if (this.tabs.delete(id)) this.tabsChanged(Array.from(this.tabs.values()));
    } else if (method === 'browserLoad') {
      this.load(id, value);
    } else if (!tab?.attached) {
      return '{"ok":false,"error":"notReady"}';
    } else {
      const view = tab.controller;
      switch (method) {
        case 'browserGoBack':
          if (view.accessBackward()) view.backward();
          break;
        case 'browserGoForward':
          if (view.accessForward()) view.forward();
          break;
        case 'browserReload':
          view.refresh();
          break;
        case 'browserStop':
          view.stop();
          tab.loading = false;
          this.publish(tab);
          break;
        case 'browserFind':
          if (!value) {
            view.clearMatches();
            tab.findCount = '';
          } else if (value === tab.query && repeat) {
            // A repeated find for the same query walks the existing matches
            // (searchNext); a new query — or the first press of "next" after
            // typing it — starts a fresh search (searchAllAsync).
            view.searchNext(!backward);
          } else {
            view.searchAllAsync(value);
          }
          tab.query = value;
          this.publish(tab);
          break;
        case 'browserCapture':
          return this.capture(tab);
        case 'browserEval': {
          // Only a guest controller can be addressed here, never the login or workbench Web.
          // `runJavaScript` resolves to JSON text for any serialisable expression, but a plain
          // string result is not guaranteed to be quoted and a script that throws rejects
          // outright. Map both to the `{ok:false,error}` / `{ok:true,value}` contract shared
          // with the Android bridge so the workbench never sees "Invalid native response".
          const evaluation = await evaluate(view, value);
          if (!this.current(tab)) return '{"ok":false,"error":"notReady"}';
          return JSON.stringify(evaluation);
        }
        default:
          throw new Error('Unsupported browser method');
      }
    }
    return 'null';
  }
}
