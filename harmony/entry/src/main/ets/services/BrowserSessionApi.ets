import { http } from '@kit.NetworkKit';
import { webview } from '@kit.ArkWeb';
import { nativeCookieHeader } from '../models/NativeCookies';

export interface BrowserLogSession {
  id: string;
  title: string;
  running: boolean;
}

interface SessionList {
  sessions: BrowserLogSession[];
}

export class BrowserSessionApi {
  private origin: string;
  private current: () => boolean;

  constructor(origin: string, current: () => boolean) {
    this.origin = origin;
    this.current = current;
  }

  private async request(path: string, message: string = ''): Promise<string> {
    if (!this.current()) throw new Error('Session changed');
    const url = this.origin + path;
    const cookie = nativeCookieHeader(this.origin, webview.WebCookieManager.fetchCookieSync(url));
    const request = http.createHttp();
    try {
      const response = await request.request(url, {
        method: message ? http.RequestMethod.POST : http.RequestMethod.GET,
        header: { Cookie: cookie, 'Content-Type': 'application/json' },
        extraData: message ? JSON.stringify({ message }) : '',
        maxRedirects: 0, usingCache: false, connectTimeout: 10000, readTimeout: 15000,
        maxLimit: 1048576, expectDataType: http.HttpDataType.STRING
      });
      if (!this.current()) throw new Error('Session changed');
      if (response.responseCode !== 200) throw new Error('HTTP ' + response.responseCode);
      return String(response.result);
    } finally {
      request.destroy();
    }
  }

  async sessions(): Promise<BrowserLogSession[]> {
    const data = JSON.parse(await this.request('/api/ai/sessions?limit=50')) as SessionList;
    if (!Array.isArray(data.sessions)) throw new Error('Invalid session list');
    return data.sessions.filter((session: BrowserLogSession) =>
      typeof session.id === 'string' && session.id.length > 0 && typeof session.title === 'string').slice(0, 50);
  }

  async send(id: string, message: string): Promise<void> {
    if (!id || !message || message.length > 10000) throw new Error('Invalid message');
    await this.request('/api/ai/chat?session_id=' + encodeURIComponent(id), message);
  }
}
