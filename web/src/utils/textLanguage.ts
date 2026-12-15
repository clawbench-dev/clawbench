/**
 * Which language a piece of text is written in — enough to decide whether a
 * translation has a sensible target.
 *
 * Deliberately a coarse guess, not a language identifier: the only question the
 * selection toolbar asks is "is this text already in the language the user is
 * reading?" (they selected text in a Chinese UI to find out what it says in
 * Chinese). Answering that needs no model, no library and no network call.
 *
 * The rule is a character-class count rather than any dictionary lookup:
 *
 *   - Han / Kana / Hangul ⇒ an East-Asian language. `zh` for Han-only text — the
 *     UI's own Chinese is Simplified, and "中文" is what the user means when
 *     they select it.
 *   - Cyrillic ⇒ ru; Greek ⇒ not supported (falls through to "").
 *   - Anything else ⇒ "" (unknown), which the caller treats as "not the
 *     interface language", i.e. translate into it.
 *
 * A text with almost no letters at all (a number, a symbol, a URL) also
 * answers "" — there is nothing to translate, so it must not be mistaken for
 * "already Chinese" and trigger a 7-language round.
 */

/** Codes this guesser can return. Everything else is "" (unknown). */
export type GuessedLang = 'zh' | 'en' | 'ja' | 'ko' | 'ru' | ''

/**
 * Self-names of the languages the translator accepts (codes from
 * `internal/texttrans`). The language a translation names itself is part of
 * the translation: the server's label is an English name ("Simplified
 * Chinese"), which is exactly wrong on a chip next to Chinese text.
 *
 * A missing code falls back to the server label — this table is display
 * sugar, not the source of truth for what can be translated into.
 */
export const NATIVE_LANG_LABELS: Readonly<Record<string, string>> = {
  zh: '简体中文',
  en: 'English',
  ja: '日本語',
  ko: '한국어',
  de: 'Deutsch',
  fr: 'Français',
  es: 'Español',
  ru: 'Русский',
}

/**
 * Characters that carry a language signal, per script family.
 *
 * The ranges are the Unicode blocks normal prose uses. Compatibility /
 * extension blocks are lumped in on purpose — a CJK extension character is
 * still Chinese to a reader, and splitting hairs over which block it came from
 * would cost more than it buys.
 */
const EAST_ASIAN = /[\u3040-\u30ff\u3400-\u4dbf\u4e00-\u9fff\uf900-\ufaff\uac00-\ud7af]/
const HAN = /[\u3400-\u4dbf\u4e00-\u9fff\uf900-\ufaff]/
const KANA = /[\u3040-\u30ff]/
const HANGUL = /[\uac00-\ud7af]/
const CYRILLIC = /[\u0400-\u04ff]/
const LATIN = /[A-Za-z]/

/**
 * guessTextLang returns a coarse language code for `text`, or '' when the text
 * carries no usable signal.
 *
 * The threshold matters: a Chinese sentence that happens to quote an English
 * identifier ("用 getUserById 查") is still Chinese text. So East-Asian scripts
 * win whenever they make up a meaningful share of the letters, and Latin only
 * decides when there is essentially nothing else.
 */
export function guessTextLang(text: string): GuessedLang {
  const src = (text || '').trim()
  if (!src) return ''

  let han = 0
  let kana = 0
  let hangul = 0
  let cyrillic = 0
  let latin = 0
  for (const ch of src) {
    if (!ch) continue
    if (HAN.test(ch)) han++
    else if (KANA.test(ch)) kana++
    else if (HANGUL.test(ch)) hangul++
    else if (CYRILLIC.test(ch)) cyrillic++
    else if (LATIN.test(ch)) latin++
  }

  // Japanese is Han + Kana; kana is what separates it from Chinese. A bare Han
  // string is Chinese (the UI's own language), not Japanese.
  if (kana > 0 && kana + han > 0) return 'ja'
  if (hangul > 0) return 'ko'
  if (han > 0) return 'zh'
  if (cyrillic > latin * 2 && cyrillic > 0) return 'ru'
  if (latin > 0) return 'en'
  return ''
}

/**
 * translationTargets picks the languages a selection should be translated into.
 *
 * The rule (user's own wording): normally the interface language — the one the
 * reader is demonstrably reading. But when the selection is ALREADY in that
 * language, translating into it would hand back the same words, so it becomes a
 * request for the other supported languages instead, all of them.
 *
 * @param text        the selected text
 * @param uiLang      the interface language code (e.g. 'zh')
 * @param supported   every language the server accepts, in display order
 * @returns the target codes to translate into; empty when there is nothing to do
 */
export function translationTargets(
  text: string,
  uiLang: string,
  supported: readonly string[],
): string[] {
  const ui = (uiLang || '').trim()
  // Never ask the server for a language it does not accept.
  if (ui && !supported.includes(ui)) return []

  const src = guessTextLang(text)
  // Unknown (a number, a URL, an emoji) — translate into the interface language
  // exactly as before; there is no evidence it is already there.
  if (src === '' || src !== ui) return ui ? [ui] : []

  return supported.filter((code) => code !== ui)
}

/** Whether a guess reads as an East-Asian script (used by tests and docs). */
export function isEastAsian(text: string): boolean {
  return EAST_ASIAN.test(text)
}
