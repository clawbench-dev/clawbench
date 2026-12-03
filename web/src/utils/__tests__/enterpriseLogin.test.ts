import { describe, it, expect } from 'vitest'
import {
  enterpriseErrorKey,
  initialLoginMode,
  ssoErrorFromURL,
  ssoErrorKey,
  ssoStartURL,
  urlWithoutSSOError,
} from '../enterpriseLoginPure'

describe('enterpriseErrorKey', () => {
  it('maps every known code to its own message', () => {
    expect(enterpriseErrorKey('invalid_credentials')).toBe('login.wrongPassword')
    expect(enterpriseErrorKey('password_expired')).toBe('login.passwordExpired')
    expect(enterpriseErrorKey('password_must_change')).toBe('login.passwordMustChange')
    expect(enterpriseErrorKey('account_locked')).toBe('login.accountLocked')
    expect(enterpriseErrorKey('account_disabled')).toBe('login.accountDisabled')
    expect(enterpriseErrorKey('too_many_attempts')).toBe('login.tooManyAttempts')
    expect(enterpriseErrorKey('directory_unavailable')).toBe('login.directoryUnavailable')
  })

  it('does not report an outage as a wrong password', () => {
    expect(enterpriseErrorKey('directory_unavailable')).not.toBe('login.wrongPassword')
    expect(enterpriseErrorKey('directory_timeout')).not.toBe('login.wrongPassword')
  })

  it('falls back for unknown or non-string input', () => {
    expect(enterpriseErrorKey(undefined)).toBe('login.serverError')
    expect(enterpriseErrorKey('toString')).toBe('login.serverError')
    expect(enterpriseErrorKey({})).toBe('login.serverError')
  })
})

describe('ssoErrorKey', () => {
  it('maps known reasons', () => {
    expect(ssoErrorKey('sso_denied')).toBe('login.ssoDenied')
    expect(ssoErrorKey('sso_expired')).toBe('login.ssoExpired')
  })

  it('returns empty for an unknown reason so no stray text is shown', () => {
    expect(ssoErrorKey('pwned')).toBe('')
    expect(ssoErrorKey('toString')).toBe('')
    expect(ssoErrorKey(null)).toBe('')
    expect(ssoErrorKey('')).toBe('')
  })
})

describe('ssoErrorFromURL', () => {
  it('reads the parameter from a full URL', () => {
    expect(ssoErrorFromURL('http://h:20000/login?sso_error=sso_denied')).toBe('sso_denied')
    expect(ssoErrorFromURL('/login?sso_error=sso_expired&x=1#frag')).toBe('sso_expired')
  })

  it('returns empty when absent or empty', () => {
    expect(ssoErrorFromURL('')).toBe('')
    expect(ssoErrorFromURL('/login')).toBe('')
    expect(ssoErrorFromURL('?foo=1')).toBe('')
    expect(ssoErrorFromURL('/login?sso_error=')).toBe('')
  })

  it('decodes the value and survives a broken escape', () => {
    expect(ssoErrorFromURL('/login?sso_error=a%20b')).toBe('a b')
    expect(ssoErrorFromURL('/login?sso_error=%E0%A4%A')).toBe('')
  })
})

describe('urlWithoutSSOError', () => {
  it('removes only the sso_error parameter', () => {
    expect(urlWithoutSSOError('http://h/login?sso_error=x&a=1')).toBe('http://h/login?a=1')
    expect(urlWithoutSSOError('http://h/login?a=1&sso_error=x')).toBe('http://h/login?a=1')
    expect(urlWithoutSSOError('http://h/login?sso_error=x')).toBe('http://h/login')
  })

  it('keeps the hash', () => {
    expect(urlWithoutSSOError('http://h/login?sso_error=x#top')).toBe('http://h/login#top')
  })

  it('leaves a URL alone when there is nothing to strip', () => {
    expect(urlWithoutSSOError('http://h/login?a=1')).toBe('http://h/login?a=1')
    expect(urlWithoutSSOError('')).toBe('')
  })
})

describe('ssoStartURL', () => {
  it('is absolute so native shells do not stay in the shell origin', () => {
    expect(ssoStartURL('http://h:20000')).toBe('http://h:20000/api/auth/enterprise/start')
  })
})

describe('initialLoginMode', () => {
  it('opens on local when enterprise is off', () => {
    expect(initialLoginMode(null)).toBe('local')
    expect(initialLoginMode({ enterprise: { enabled: false, default: true } })).toBe('local')
  })

  it('opens on enterprise only when it is both enabled and default', () => {
    expect(initialLoginMode({ enterprise: { enabled: true, default: true } })).toBe('enterprise')
    expect(initialLoginMode({ enterprise: { enabled: true, default: false } })).toBe('local')
  })
})
