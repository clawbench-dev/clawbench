/**
 * Enterprise login ("企业登录") client helpers.
 *
 * The decisions themselves live in `enterpriseLoginPure.ts` so they can be
 * tested without Vue/i18n; this module re-exports them next to the response
 * shape the login page reads.
 */

export {
  enterpriseErrorKey,
  initialLoginMode,
  ssoErrorFromURL,
  ssoErrorKey,
  ssoStartURL,
  urlWithoutSSOError,
} from './enterpriseLoginPure'
export type {
  EnterpriseErrorCode,
  EnterpriseKind,
  SsoErrorCode,
} from './enterpriseLoginPure'

import type { EnterpriseKind } from './enterpriseLoginPure'

export interface AuthMethods {
  local: boolean
  local_password_set: boolean
  enterprise: {
    enabled: boolean
    kind: EnterpriseKind
    default: boolean
    display_name: string
  }
}
