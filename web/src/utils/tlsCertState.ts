/**
 * What a TLS certificate's state reads as.
 *
 * Two readers ask the same question: the 安全 page's "HTTPS 证书" row (its
 * right-hand value) and the certificate panel inside that row's drawer (the
 * "当前状态" line). The rule lives here so the two can never disagree — an
 * expired certificate that read as "已启用" on one of them is exactly the bug
 * this prevents.
 */

/** The fields the state depends on (a subset of the API's TLS status). */
export interface TlsCertStateFlags {
  active?: boolean
  expired?: boolean
  notYetValid?: boolean
  unreadable?: boolean
  selfSigned?: boolean
}

/**
 * A certificate that exists but cannot be used. The files are still there, so
 * `active` is true (HTTPS will be attempted) — but browsers reject it, and it
 * must not be presented as a working setup.
 */
export function isTlsCertInvalid(status: TlsCertStateFlags | null | undefined): boolean {
  return (
    status?.active === true &&
    (status.expired === true || status.notYetValid === true || status.unreadable === true)
  )
}

/** True only when the certificate is actually usable. */
export function isTlsCertUsable(status: TlsCertStateFlags | null | undefined): boolean {
  return status?.active === true && !isTlsCertInvalid(status)
}

/** i18n key of the state label ("未配置（当前是 HTTP）", "已启用（自签名）" …). */
export function tlsCertStateKey(status: TlsCertStateFlags | null | undefined): string {
  if (!status?.active) return 'settings.items.tlsStateNone'
  if (status.expired) return 'settings.items.tlsStateExpired'
  if (status.notYetValid) return 'settings.items.tlsStateNotYetValid'
  if (status.unreadable) return 'settings.items.tlsStateUnreadable'
  return status.selfSigned ? 'settings.items.tlsStateSelfSigned' : 'settings.items.tlsStateCA'
}
