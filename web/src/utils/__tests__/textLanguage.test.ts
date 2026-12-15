import { describe, expect, it } from 'vitest'
import { guessTextLang, translationTargets } from '@/utils/textLanguage'

/**
 * The selection toolbar's "which languages should this be translated into"
 * decision.
 *
 * The rule it encodes: normally the interface language (the one the reader is
 * already reading), but a selection that is ALREADY in that language becomes a
 * request for the other supported languages instead — translating Chinese into
 * Chinese would hand the same words back.
 */
describe('guessTextLang', () => {
  it('reads Han text as Chinese', () => {
    expect(guessTextLang('把这段文字翻译一下')).toBe('zh')
  })

  it('reads Han + Kana as Japanese, not Chinese', () => {
    // Kana is what separates the two scripts; a bare Han string is Chinese.
    expect(guessTextLang('これを翻訳してください')).toBe('ja')
  })

  it('reads Hangul as Korean', () => {
    expect(guessTextLang('이 문장을 번역해 주세요')).toBe('ko')
  })

  it('reads Latin text as English', () => {
    expect(guessTextLang('translate this sentence')).toBe('en')
  })

  it('keeps a Chinese sentence Chinese even when it quotes English words', () => {
    // The common real case: 中文里夹着标识符/文件名.
    expect(guessTextLang('用 getUserById 查一下，返回 ProviderRegistry')).toBe('zh')
  })

  it('answers nothing for text with no language signal', () => {
    // These must NOT be mistaken for "already Chinese" — that would turn one
    // click into a seven-language round for a number.
    expect(guessTextLang('')).toBe('')
    expect(guessTextLang('   ')).toBe('')
    expect(guessTextLang('12345')).toBe('')
    expect(guessTextLang('—— · ——')).toBe('')
  })

  it('does not call code with one stray Han character Chinese', () => {
    // Share + prose-run gate: a single Han character inside Latin code is not
    // Chinese prose. Without it a Chinese UI fired 7 translation requests for
    // "// 获取用户 getUsers".
    expect(guessTextLang('// err 表 getUsersById return value')).toBe('en')
    expect(guessTextLang('const x = 1 // 表')).toBe('en')
  })

  it('still reads a Chinese sentence that quotes English identifiers as Chinese', () => {
    // 6 Han vs 27 Latin letters (18%) — below the share threshold, but the
    // contiguous Han run is prose, so it stays Chinese.
    expect(guessTextLang('用 getUserById 查一下，返回 ProviderRegistry')).toBe('zh')
    expect(guessTextLang('把这段文字翻译一下')).toBe('zh')
  })

  it('reads Latin characters inside a URL as English (they are letters)', () => {
    // Documented rather than wished away: a URL is Latin characters, so the
    // guess is "en". `translationTargets` still lands on the interface language
    // for an English UI, and a URL is not a translation candidate anyway.
    expect(guessTextLang('https://example.com/a/b')).toBe('en')
  })
})

describe('translationTargets', () => {
  const SUPPORTED = ['zh', 'en', 'ja', 'ko', 'de', 'fr', 'es', 'ru']

  it('translates into the interface language when the text is in another one', () => {
    expect(translationTargets('translate this sentence', 'zh', SUPPORTED)).toEqual(['zh'])
  })

  it('translates into every OTHER supported language when the text is already in the UI language', () => {
    // Chinese UI + Chinese selection ⇒ 7 targets, the interface language itself
    // excluded (it would be a no-op).
    const targets = translationTargets('把这段文字翻译一下', 'zh', SUPPORTED)
    expect(targets).toEqual(['en', 'ja', 'ko', 'de', 'fr', 'es', 'ru'])
    expect(targets).not.toContain('zh')
  })

  it('does the same the other way round: English UI + English selection', () => {
    const targets = translationTargets('translate this sentence', 'en', SUPPORTED)
    expect(targets).toEqual(['zh', 'ja', 'ko', 'de', 'fr', 'es', 'ru'])
    expect(targets).not.toContain('en')
  })

  it('falls back to the interface language when the text gives no signal', () => {
    // Nothing to glean ⇒ no evidence it is already the UI language, so the old
    // behaviour (one request) stands.
    expect(translationTargets('12345', 'zh', SUPPORTED)).toEqual(['zh'])
  })

  it('never asks for a language the server does not accept', () => {
    // An interface language outside the supported list would be rejected by the
    // server; answer "nothing to do" instead of firing a doomed request.
    expect(translationTargets('hello', 'xx', SUPPORTED)).toEqual([])
  })

  it('uses the Latin guess for code with an isolated Chinese word (targets the UI language only)', () => {
    // "already in the UI language" must not be triggered by one Han character.
    expect(translationTargets('// err 表 getUsersById return value', 'zh', SUPPORTED)).toEqual(['zh'])
  })

  it('returns nothing when the only supported language is the interface language', () => {
    // With a single-language server there is no "other" to translate into.
    expect(translationTargets('把这段文字翻译一下', 'zh', ['zh'])).toEqual([])
  })
})
