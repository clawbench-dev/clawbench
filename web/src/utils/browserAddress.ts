/**
 * 地址栏里输入的东西 → 真正要打开的网址；以及网页加载失败时给用户看的说法。
 *
 * 两个纯函数，单独放一个模块是为了能单测：组件里那段逻辑在 jsdom 里拿不到
 * `<webview>`，而「输 `天气` 会变成 https://天气」这种错恰恰只有单测能钉住。
 */

/**
 * 搜索用的引擎。选 Bing 而不是 Google：国内网络能直接打开，不需要代理。
 */
export const SEARCH_BASE_URL = 'https://www.bing.com/search?q='

/** 本机 / 内网地址：默认走 http（这些机器上一般没有 https 证书）。 */
const LOCAL_HOST_RE =
  /^(localhost|127(?:\.\d{1,3}){3}|0\.0\.0\.0|10(?:\.\d{1,3}){3}|192\.168(?:\.\d{1,3}){2}|172\.(?:1[6-9]|2\d|3[01])(?:\.\d{1,3}){2}|\[::1\])(?::\d+)?(?:[/?#].*)?$/i

/** 带点的域名，可带端口与路径。 */
const HOST_RE = /^[^\s/?#]+\.[^\s/?#]+(?::\d+)?(?:[/?#].*)?$/

/** 只有主机和端口，没有点（`myhost:8080`）。 */
const HOST_PORT_RE = /^[^\s/?#]+:\d+(?:[/?#].*)?$/

/**
 * 把地址栏里的输入变成网址。
 *
 * - 已经写了 http:// 或 https://：原样用；
 * - 带空格、或者根本不像网址：当成搜索词；
 * - 本机 / 内网地址：补 http://；
 * - 看起来像域名（含点）：补 https://。
 *
 * 空输入返回空串（调用方据此跳过）。
 */
export function normalizeAddressInput(raw: string): string {
  const text = raw.trim()
  if (!text) return ''
  if (/^https?:\/\//i.test(text)) return text
  if (/\s/.test(text)) return SEARCH_BASE_URL + encodeURIComponent(text)
  if (LOCAL_HOST_RE.test(text)) return `http://${text}`
  if (HOST_RE.test(text)) return `https://${text}`
  if (HOST_PORT_RE.test(text)) return `http://${text}`
  return SEARCH_BASE_URL + encodeURIComponent(text)
}

/** 网页加载失败的原因分类（界面按这个查文案）。 */
export type BrowserLoadErrorReason =
  | 'nameNotResolved'
  | 'offline'
  | 'refused'
  | 'timeout'
  | 'certificate'
  | 'unknown'

/**
 * Chromium 的错误码 → 一句人话的分类。
 *
 * 直接显示 `ERR_NAME_NOT_RESOLVED (-105)` 只有开发看得懂；用户要的是「这个
 * 网站打不开，是域名解析失败还是网断了」。码表见 Chromium 的 net_error_list。
 */
export function browserErrorReason(code: number): BrowserLoadErrorReason {
  switch (code) {
    case -105: // ERR_NAME_NOT_RESOLVED
    case -106: // ERR_INTERNET_DISCONNECTED
      return code === -106 ? 'offline' : 'nameNotResolved'
    case -7: // ERR_TIMED_OUT
    case -118: // ERR_CONNECTION_TIMED_OUT
      return 'timeout'
    case -102: // ERR_CONNECTION_REFUSED
    case -109: // ERR_ADDRESS_UNREACHABLE
    case -113: // ERR_CONNECTION_FAILED
      return 'refused'
    case -200: // ERR_CERT_COMMON_NAME_INVALID
    case -201: // ERR_CERT_DATE_INVALID
    case -202: // ERR_CERT_AUTHORITY_INVALID
      return 'certificate'
    default:
      return 'unknown'
  }
}
