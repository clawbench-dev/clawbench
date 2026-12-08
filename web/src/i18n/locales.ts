/**
 * Languages the UI ships with.
 *
 * Locale detection and the mail reader's translation targets read from here, so
 * adding a language cannot leave one of them offering something the app has no
 * copy for.
 *
 * `label` is the native name — it reads the same in every UI language, so it
 * needs no entry in the locale tables.
 */
export const SUPPORTED_LOCALES = [
  { code: 'zh', label: '简体中文' },
  { code: 'en', label: 'English' },
] as const

export type LocaleCode = (typeof SUPPORTED_LOCALES)[number]['code']
