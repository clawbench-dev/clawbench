/**
 * Enterprise login ("企业登录") client helpers.
 *
 * The decisions themselves live in `enterpriseLoginPure.ts` so they can be
 * tested without Vue/i18n; this module re-exports them for the login page.
 */

export {
  enterpriseErrorKey,
  initialLoginMode,
  ssoErrorKey,
} from './enterpriseLoginPure'
export type {
  EnterpriseErrorCode,
  SsoErrorCode,
} from './enterpriseLoginPure'
