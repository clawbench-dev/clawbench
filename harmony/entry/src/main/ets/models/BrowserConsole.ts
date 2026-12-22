import { redactLog } from './NativeActions.ts';

export interface BrowserLogEntry {
  id: number;
  time: string;
  level: string;
  text: string;
}

export class BrowserLogBuffer {
  private serial: number = 0;
  private entries: BrowserLogEntry[] = [];

  add(level: string, text: string, source: string): void {
    const now = new Date();
    this.entries.push({
      id: ++this.serial, time: now.toTimeString().slice(0, 8) + '.' + String(now.getMilliseconds()).padStart(3, '0'), level,
      text: redactLog(text + (source ? ' (' + source + ')' : '')).slice(0, 4096)
    });
    if (this.entries.length > 500) this.entries.shift();
  }

  clear(): void {
    this.entries = [];
  }

  list(filter: string): BrowserLogEntry[] {
    return this.entries.filter((entry: BrowserLogEntry) => !filter || entry.level === filter);
  }

  message(filter: string, selected: number[], description: string): string {
    const visible = this.list(filter);
    const chosen = visible.filter((entry: BrowserLogEntry) => selected.includes(entry.id));
    const entries = chosen.length ? chosen : visible;
    const content = entries.map((entry: BrowserLogEntry) =>
      `[${entry.time}] ${entry.level} ${entry.text}`).join('\n');
    return (description.trim() + '\n\n```text\n' + content + '\n```').trim().slice(0, 10000);
  }
}

// Error relay uses the console only. The sandbox receives no native interface.
export const SANDBOX_ERROR_SCRIPT = `(function () {
  if (window.__clawbenchErrors) return;
  window.__clawbenchErrors = true;
  window.addEventListener('error', function (e) {
    var target = e.target;
    console.error('[JS] ' + (e.message || 'Resource failed: ' + (target && (target.src || target.href) || 'unknown')) +
      (e.filename ? ' ' + e.filename + ':' + e.lineno : ''));
  }, true);
  window.addEventListener('unhandledrejection', function (e) {
    console.error('[Promise] ' + String(e.reason && (e.reason.stack || e.reason.message) || e.reason));
  });
})();`;
