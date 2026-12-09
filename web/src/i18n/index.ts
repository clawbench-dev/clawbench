import { createI18n } from 'vue-i18n'
import zh from './locales/zh'
import en from './locales/en'
import { mergePluginMessages } from './pluginMessages'
import { storageGet } from '@/utils/safeStorage'
import { SUPPORTED_LOCALES } from './locales'

const STORAGE_KEY = 'clawbench-locale'
const BASE_COOKIE_KEY = 'clawbench-locale'

/** Returns the port-scoped cookie name: cb{port}_clawbench-locale for non-default ports,
 *  or plain clawbench-locale for port 20000 / empty (backward compatible). */
function scopedCookieKey(): string {
  const port = window.location.port ? parseInt(window.location.port, 10) : 0
  if (port && port !== 20000) return `cb${port}_${BASE_COOKIE_KEY}`
  return BASE_COOKIE_KEY
}

function detectLocale(): string {
  const saved = storageGet(STORAGE_KEY)
  if (saved && SUPPORTED_LOCALES.some((l) => l.code === saved)) return saved
  const nav = navigator.language || ''
  return nav.startsWith('zh') ? 'zh' : 'en'
}

/** Sync locale to cookie so SSE (EventSource) can send it to backend */
export function setLocaleCookie(lang: string) {
  const key = scopedCookieKey()
  document.cookie = `${key}=${lang};path=/;max-age=31536000;samesite=strict`
}

// Fold in the copy each dock plugin owns (its manager description and the
// "this host cannot run it" reason). Runs BEFORE `createI18n` so the very first
// rendered string already has it — a plugin's row must not read `undefined` for
// one frame. The base tables are plain data; the plugin modules are globbed in
// `pluginMessages.ts`, deliberately not imported by `zh.ts` / `en.ts` themselves.
mergePluginMessages({ zh, en })

const i18n = createI18n({
  legacy: false,
  locale: detectLocale(),
  fallbackLocale: 'zh',
  messages: { zh, en },
})

// Set cookie on initial load so SSE connections pick up the locale.
//
// `locale` is reached defensively because tests stub `vue-i18n` with a minimal
// `createI18n` (only `t`), and this line runs at import time: a missing
// `locale` would otherwise throw while importing ANY module that transitively
// touches i18n — a whole test file failing to load, with an error pointing at
// i18n rather than at the stub that caused it.
const initialLocale = i18n.global.locale?.value as string | undefined
if (initialLocale) setLocaleCookie(initialLocale)

export default i18n
export { STORAGE_KEY }
