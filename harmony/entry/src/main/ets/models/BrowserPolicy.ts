import { externalHttpUrl } from './NativeActions.ts';

export interface BrowserFrame {
  id: string;
  x: number;
  y: number;
  w: number;
  h: number;
}

interface ViewRect {
  x: number;
  y: number;
  w: number;
  h: number;
  dpr: number;
}

export function hiddenFrame(): BrowserFrame {
  return { id: '', x: 0, y: 0, w: 1, h: 1 };
}

// The workbench reports CSS pixels. Both Web components are inside the same safe area.
export function browserFrame(id: string, json: string): BrowserFrame {
  try {
    const r = JSON.parse(json) as ViewRect;
    if (![r.x, r.y, r.w, r.h, r.dpr].every((n) => Number.isFinite(n)) ||
      r.x < 0 || r.y < 0 || r.dpr <= 0 || r.w <= 0 || r.h <= 0 ||
      (r.w + r.x) * r.dpr > 16384 || (r.h + r.y) * r.dpr > 16384) {
      return hiddenFrame();
    }
    return { id, x: Math.round(r.x * r.dpr), y: Math.round(r.y * r.dpr),
      w: Math.round(r.w * r.dpr), h: Math.round(r.h * r.dpr) };
  } catch (_) {
    return hiddenFrame();
  }
}

export function browserUrl(value: string): string {
  try {
    return externalHttpUrl(value);
  } catch (_) {
    return '';
  }
}

export function loopbackUrl(url: string): boolean {
  return /^https?:\/\/(localhost|127\.0\.0\.1|\[::1\])(:\d+)?\//i.test(browserUrl(url));
}
