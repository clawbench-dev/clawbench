/**
 * Pure decisions for the enterprise login / SSO flow.
 *
 * Kept separate from `enterpriseLogin.ts` so they can be tested without the
 * Vue/i18n runtime: every function here takes plain data and returns a plain
 * value. The returned strings are i18n KEYS, not messages.
 */

export type EnterpriseKind = 'ldap' | 'oidc'

/** Machine-readable reasons the server may answer with. */
export type EnterpriseErrorCode =
  | 'invalid_credentials'
  | 'password_expired'
  | 'password_must_change'
  | 'account_locked'
  | 'account_disabled'
  | 'account_ambiguous'
  | 'directory_unavailable'
  | 'directory_timeout'
  | 'too_many_attempts'
  | 'invalid_request'
  | 'not_enabled'
  | 'invalid_config'
  | 'write_failed'
  | 'test_failed'

/**
 * The reason an SSO round-trip failed. The callback redirects to
 * `/login?sso_error=<reason>`; unknown reasons fall back to the generic one so
 * a hand-crafted URL cannot make the page display arbitrary text.
 */
export type SsoErrorCode =
  | 'sso_denied'
  | 'sso_expired'
  | 'sso_unavailable'
  | 'sso_bad_callback'
  | 'invalid_credentials'
  | 'not_enabled'

const SSO_ERROR_KEYS: Record<SsoErrorCode, string> = {
  sso_denied: 'login.ssoDenied',
  sso_expired: 'login.ssoExpired',
  sso_unavailable: 'login.ssoUnavailable',
  sso_bad_callback: 'login.ssoBadCallback',
  invalid_credentials: 'login.wrongPassword',
  not_enabled: 'login.enterpriseNotEnabled',
}

const ENTERPRISE_ERROR_KEYS: Record<EnterpriseErrorCode, string> = {
  invalid_credentials: 'login.wrongPassword',
  password_expired: 'login.passwordExpired',
  password_must_change: 'login.passwordMustChange',
  account_locked: 'login.accountLocked',
  account_disabled: 'login.accountDisabled',
  account_ambiguous: 'login.accountAmbiguous',
  directory_unavailable: 'login.directoryUnavailable',
  directory_timeout: 'login.directoryUnavailable',
  too_many_attempts: 'login.tooManyAttempts',
  invalid_request: 'login.serverError',
  not_enabled: 'login.enterpriseNotEnabled',
  invalid_config: 'login.enterpriseNotEnabled',
  write_failed: 'login.serverError',
  test_failed: 'login.directoryUnavailable',
}

/** i18n key for an enterprise login failure code. */
export function enterpriseErrorKey(code: unknown): string {
  // Object.hasOwn, not `in`: `in` also matches inherited keys such as
  // toString, which would return a function instead of an i18n key.
  if (typeof code === 'string' && Object.hasOwn(ENTERPRISE_ERROR_KEYS, code)) {
    return ENTERPRISE_ERROR_KEYS[code as EnterpriseErrorCode]
  }
  return 'login.serverError'
}

/** i18n key for an SSO failure reason, or '' when the reason is unknown. */
export function ssoErrorKey(raw: string | null): string {
  if (!raw || !Object.hasOwn(SSO_ERROR_KEYS, raw)) return ''
  return SSO_ERROR_KEYS[raw as SsoErrorCode]
}

export interface AuthMethodsLike {
  enterprise?: { enabled?: boolean; default?: boolean }
}

/**
 * Decide which entry the login page opens with. Enterprise login wins only
 * when it is enabled AND marked default; the local password is always one
 * click away.
 */
export function initialLoginMode(methods: AuthMethodsLike | null): 'enterprise' | 'local' {
  if (!methods?.enterprise?.enabled) return 'local'
  return methods.enterprise.default ? 'enterprise' : 'local'
}

/** Where the browser is sent to start the company sign-in. */
export function ssoStartURL(origin: string): string {
  return `${origin}/api/auth/enterprise/start`
}

/**
 * Read `sso_error` out of a full URL.
 *
 * Written by hand rather than with URLSearchParams: the caller passes
 * `location.href` so it can also strip the parameter from the address bar.
 */
export function ssoErrorFromURL(rawURL: string): string {
  if (!rawURL) return ''
  const q = rawURL.indexOf('?')
  if (q < 0) return ''
  const query = rawURL.slice(q + 1).split('#')[0]
  for (const pair of query.split('&')) {
    const eq = pair.indexOf('=')
    const key = eq < 0 ? pair : pair.slice(0, eq)
    if (key !== 'sso_error') continue
    const value = eq < 0 ? '' : pair.slice(eq + 1)
    if (!value) return ''
    try {
      return decodeURIComponent(value.replace(/\+/g, ' '))
    } catch {
      return ''
    }
  }
  return ''
}

/**
 * The URL that removes `sso_error` from the address bar while keeping the rest
 * (`pathname + hash`), so a refresh does not show the message twice.
 */
export function urlWithoutSSOError(rawURL: string): string {
  if (!rawURL) return rawURL
  const hashAt = rawURL.indexOf('#')
  const hash = hashAt >= 0 ? rawURL.slice(hashAt) : ''
  const noHash = hashAt >= 0 ? rawURL.slice(0, hashAt) : rawURL
  const q = noHash.indexOf('?')
  const base = q >= 0 ? noHash.slice(0, q) : noHash
  if (!ssoErrorFromURL(rawURL)) {
    // Nothing to strip; keep the URL exactly as it was.
    return rawURL
  }
  const query = q >= 0 ? noHash.slice(q + 1) : ''
  const kept = query.split('&').filter(pair => {
    const eq = pair.indexOf('=')
    return (eq < 0 ? pair : pair.slice(0, eq)) !== 'sso_error'
  })
  const rebuilt = kept.length ? `${base}?${kept.join('&')}` : base
  return rebuilt + hash
}
