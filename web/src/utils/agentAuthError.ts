/**
 * Recognise "this agent is not signed in" from an error message.
 *
 * Why this exists: creating a session spawns the agent's own CLI, and a CLI that
 * has never been signed in answers with its own English prose — "Authentication
 * required: Run `mcode login` and try again.", "Not authenticated. Run `cmd
 * login` in a terminal first." Handing that to the user verbatim says WHAT broke
 * but not what to DO about it, and the fix is always the same single action:
 * sign that agent in.
 *
 * So the chat surface swaps the raw text for "X is not signed in — sign it in
 * first" when the message is recognisably about auth, and keeps the original
 * message for every other failure (a crashed CLI, a missing binary, a timeout)
 * where the prose IS the actionable part.
 *
 * Matching is deliberately GENEROUS — a false positive here costs one slightly
 * less precise sentence, while a false negative puts English stack prose in front
 * of someone who just wants to know they have to log in.
 */
export function looksLikeAgentAuthError(message: string): boolean {
  const text = (message || '').trim()
  if (!text) return false

  // English / protocol-level markers. Word boundaries everywhere: "author" must
  // not match `auth`, and `cess_token` must not match `token`.
  const englishMarkers: RegExp[] = [
    /\bunauthenticated\b/i,
    /\bun(?:authori[sz]ed|authorised)\b/i,
    /\bauthenticat(?:e|ed|ion)\b/i,
    /\bauthori[sz](?:e|ed|ation|ing)\b/i,
    // "missing credentials" is a CONFIG gap, not a login one: aiming the user at
    // "sign this agent in" would be the wrong fix. Only count it when the wording
    // is about the credential being rejected.
    /\b(?:invalid|expired|rejected|bad)\s+credentials?\b/i,
    // "the access token is expired", "session expired — sign in again": the other
    // half of the expired-credential family, and the one a signed-in user hits.
    /\b(?:token|credentials?|session|auth)\b[^.]{0,24}\bexpired\b/i,
    /\bexpired\s+(?:token|credentials?|session)\b/i,
    // "not logged in", "not signed in", "not authenticated"
    /\bnot\s+(?:logged|signed)\s*in\b/i,
    /\bnot\s+authenticated\b/i,
    /\blog\s*-?\s*in\s+(?:is\s+)?required\b/i,
    /\bsign\s*-?\s*in\b/i,
    // "Run `kiro-cli login` first", "please log in again"
    /\brun\s+`?[\w./-]+\s+log\s*-?\s*in\b/i,
    /\bplease\s+log\s*-?\s*in\b/i,
    // ACP/runtime code, e.g. {"code":-32000,...,"errorName":"AUTH_REQUIRED"}
    /\bauth[_\s-]?required\b/i,
    /\bauth[_\s-]?unavailable\b/i,
    /\bAUTH_REQUIRED\b/,
  ]
  if (englishMarkers.some(re => re.test(text))) return true

  // A bare HTTP status only counts when it is unmistakable: a lone "403" inside
  // an unrelated message (a token count, an id) must not trigger the login hint.
  if (/\b(?:http|status|code|error)?[^\d]{0,12}\b40[13]\b/i.test(text) &&
      /(?:unauthori[sz]ed|forbidden|authenticat|token|credential)/i.test(text)) {
    return true
  }

  // Chinese localisations, for a backend or proxy that answers in Chinese.
  //
  // The second branch covers the EXPIRED-credential family ("登录已过期", "请重新
  // 登录", "凭证失效", "令牌过期"), which the first one misses on purpose-built
  // wording: 「请重新登录」is 「请」+「重新登录」, with no 「请先」/「未」/「需要」
  // prefix to hang off. That family is the most common one a signed-in user
  // actually sees.
  if (/(?:需要|请先|未|没有)(?:登录|认证|授权)|鉴权|登录后|账号未登录/.test(text)) return true
  if (/(?:重新|再次).{0,2}(?:登录|认证|授权)/.test(text)) return true
  if (/(?:运行|执行).{0,24}(?:登录|log\s*-?\s*in)/i.test(text)) return true
  if (/(?:登录|认证|授权|凭证|令牌|会话|token).{0,4}(?:已?过期|失效|无效)/i.test(text)) return true

  return false
}
